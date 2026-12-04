package compiler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

// A destination IP in a set DNS rules reference makes sing-box ask that
// rule's server for every name first: the IP ranges are a set of their own.

func inlineSet(name string, rules ...model.RuleMatch) model.UserRuleSet {
	return model.UserRuleSet{Name: name, Kind: model.RuleSetInline, Rules: rules}
}

func logical(mode string, rules ...model.RuleMatch) model.RuleMatch {
	return model.RuleMatch{Logical: &model.LogicalMatch{Mode: mode, Rules: rules}}
}

func TestSplitInlineRules(t *testing.T) {
	ip := []string{"203.0.113.0/24"}
	and := logical("and", model.RuleMatch{Domain: []string{"a.test"}}, logical("or", model.RuleMatch{IPCIDR: ip}))
	inverted := model.RuleMatch{Domain: []string{"a.test"}, IPCIDR: ip, Invert: true}
	for _, c := range []struct {
		name       string
		m          model.RuleMatch
		domain, ip string
	}{
		{"domain", model.RuleMatch{Domain: []string{"a.test"}, Port: []int{443}}, `{"domain":["a.test"],"port":[443]}`, ""},
		{"ip", model.RuleMatch{IPCIDR: ip, Port: []int{443}}, "", `{"ip_cidr":["203.0.113.0/24"],"port":[443]}`},
		{"port only", model.RuleMatch{Port: []int{25}}, `{"port":[25]}`, ""},
		{"mixed", model.RuleMatch{Domain: []string{"a.test"}, DomainSuffix: []string{"b.test"}, DomainKeyword: []string{"k"}, DomainRegex: []string{"^r"},
			IPCIDR: ip, Port: []int{443}, Network: "tcp", SourceIPCIDR: []string{"10.0.0.0/8"}},
			`{"source_ip_cidr":["10.0.0.0/8"],"domain":["a.test"],"domain_suffix":["b.test"],"domain_keyword":["k"],"domain_regex":["^r"],"port":[443],"network":"tcp"}`,
			`{"source_ip_cidr":["10.0.0.0/8"],"ip_cidr":["203.0.113.0/24"],"port":[443],"network":"tcp"}`},
		{"inverted", inverted, "", `{"domain":["a.test"],"ip_cidr":["203.0.113.0/24"],"invert":true}`},
		{"logical", and, "", `{"type":"logical","mode":"and","rules":[{"domain":["a.test"]},{"type":"logical","mode":"or","rules":[{"ip_cidr":["203.0.113.0/24"]}]}]}`},
		{"logical without ip", logical("or", model.RuleMatch{Domain: []string{"a.test"}}), `{"type":"logical","mode":"or","rules":[{"domain":["a.test"]}]}`, ""},
	} {
		d, i := splitInline([]model.RuleMatch{c.m})
		js := func(r []sbRule) string {
			if len(r) == 0 {
				return ""
			}
			b, _ := json.Marshal(r)
			return strings.TrimSuffix(strings.TrimPrefix(string(b), "["), "]")
		}
		if js(d) != c.domain || js(i) != c.ip {
			t.Errorf("%s:\n domain %s\n ip     %s", c.name, js(d), js(i))
		}
	}
}

// `sing-box rule-set decompile` prints one-element lists as scalars; fields
// this version does not know are conditions like any other.
func TestSplitRuleSetSource(t *testing.T) {
	d, i, err := SplitRuleSet([]byte(`{"version":3,"rules":[
		{"domain":"a.test","ip_cidr":"1.1.1.0/24","process_name":"x","new_field":1},
		{"domain_suffix":["b.test"],"ip_cidr":[]},
		{"type":"logical","mode":"or","rules":[{"domain":"c.test"},{"ip_cidr":"2.2.2.2"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"version":3,"rules":[{"domain":"a.test","new_field":1,"process_name":"x"},{"domain_suffix":["b.test"],"ip_cidr":[]}]}`; string(d) != want {
		t.Errorf("domain half\n%s", d)
	}
	if want := `{"version":3,"rules":[{"ip_cidr":"1.1.1.0/24","new_field":1,"process_name":"x"},{"type":"logical","mode":"or","rules":[{"domain":"c.test"},{"ip_cidr":"2.2.2.2"}]}]}`; string(i) != want {
		t.Errorf("ip half\n%s", i)
	}
	if _, i, err := SplitRuleSet([]byte(`{"version":3,"rules":[{"domain":"a.test"}]}`)); err != nil || i != nil {
		t.Errorf("no IPs: %s %v", i, err)
	}
	for _, bad := range []string{`<html>`, `{"version":3,"rules":["x"]}`, `{"version":3,"rules":[{"type":"logical","rules":[1]}]}`} {
		if _, _, err := SplitRuleSet([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// setsInput: the gateway device 10 (192.168.1.10) with the given rules and a
// node as its default exit.
func setsInput(sets []model.UserRuleSet, rules ...model.Rule) Input {
	in := gwInput()
	in.GlobalRules = nil
	in.Settings.RuleSets = sets
	d := in.Devices[len(in.Devices)-3]
	d.Rules, d.DefaultOutbound = rules, model.NodeRef(1)
	in.Devices = []model.Device{d}
	return in
}

func allRuleSetTags(r sbDNSRule) []string {
	out := slices.Clone(r.RuleSet)
	for _, c := range r.Rules {
		out = append(out, allRuleSetTags(c)...)
	}
	return out
}

func TestUserSetHalvesInConfig(t *testing.T) {
	sets := []model.UserRuleSet{
		inlineSet("bank", model.RuleMatch{Domain: []string{"bank.test"}, IPCIDR: []string{"203.0.113.0/24"}}),
		inlineSet("cidr", model.RuleMatch{IPCIDR: []string{"198.51.100.0/24"}}),
		// names that look like the halves of another set or category
		inlineSet("bank-ip", model.RuleMatch{Domain: []string{"other.test"}}),
	}
	in := setsInput(sets,
		rule("direct", model.RuleMatch{RuleSet: []string{"bank", "cidr"}}),
		rule("block", model.RuleMatch{RuleSet: []string{"bank-ip"}}))
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	var tags []string
	for _, rs := range doc.Route.RuleSet {
		tags = append(tags, rs.Tag)
	}
	if !slices.Equal(tags, []string{"user-bank", "user-bank.ip", "user-bank-ip", "user-cidr.ip"}) {
		t.Fatalf("rule sets %v", tags)
	}
	r, ok := findRule(doc.Route.Rules, func(r sbRule) bool {
		return r.Outbound == "direct" && len(r.Rules) == 2 && slices.Contains(r.Rules[1].RuleSet, "user-bank")
	})
	if !ok || !slices.Equal(r.Rules[1].RuleSet, []string{"user-bank", "user-bank.ip", "user-cidr.ip"}) || len(r.Rules[0].SourceIPCIDR) == 0 {
		t.Fatalf("route rule %+v", r)
	}
	for _, d := range doc.DNS.Rules {
		for _, tag := range allRuleSetTags(d) {
			if strings.HasSuffix(tag, ".ip") {
				t.Errorf("DNS rule with IPs %+v", d)
			}
		}
	}
	for tag, want := range map[string]string{"user-bank": "bank", "user-bank.ip": "bank", "user-bank.dns": "bank", "user-bank-ip": "bank-ip", "user-builtin-social-ip": "builtin-social", "user-builtin-social": "builtin-social"} {
		if n, ok := UserRuleSetName(tag); !ok || n != want {
			t.Errorf("%s is %q", tag, n)
		}
	}
	if _, ok := UserRuleSetName("geosite-cn"); ok {
		t.Error("geosite-cn is not a user set")
	}
	if got := IPOnlyRuleSets(in); len(got) != 1 || !got["cidr"] {
		t.Errorf("IP-only sets %v", got)
	}
}

// Sets without IP ranges compile to what they did before: one inline set
// with the rules in order, referenced by the route and the DNS rule.
func TestUserSetWithoutIPUnchanged(t *testing.T) {
	m := []model.RuleMatch{{DomainSuffix: []string{"A.test"}, Port: []int{443}}, logical("and", model.RuleMatch{Domain: []string{"b.test"}}, model.RuleMatch{Network: "udp"})}
	doc, _ := compileDoc(t, setsInput([]model.UserRuleSet{inlineSet("x", m...)}, rule("direct", model.RuleMatch{RuleSet: []string{"x"}})))
	rs := doc.Route.RuleSet
	if b, _ := json.Marshal(rs); string(b) != `[{"type":"inline","tag":"user-x","rules":[{"domain_suffix":["a.test"],"port":[443]},{"type":"logical","mode":"and","rules":[{"domain":["b.test"]},{"network":"udp"}]}]}]` {
		t.Fatalf("%s", b)
	}
	if got := allRuleSetTags(doc.DNS.Rules[0]); !slices.Equal(got, []string{"user-x"}) || doc.DNS.Rules[0].Server != "dns-direct" {
		t.Fatalf("%+v", doc.DNS.Rules)
	}
}

// An IP-only set is in DNS what geoip is: nothing is known about a name
// before it is resolved, whether the rule is inverted or not.
func TestIPOnlySetInDNSLikeGeoIP(t *testing.T) {
	sets := []model.UserRuleSet{inlineSet("cidr", model.RuleMatch{IPCIDR: []string{"198.51.100.0/24"}})}
	for _, out := range []model.OutboundRef{"direct", "block", model.NodeRef(3)} {
		for _, wrap := range []func(model.RuleMatch) model.RuleMatch{
			func(m model.RuleMatch) model.RuleMatch { return m },
			func(m model.RuleMatch) model.RuleMatch { m.Invert = true; return m },
			func(m model.RuleMatch) model.RuleMatch {
				return logical("or", m, model.RuleMatch{Domain: []string{"x.test"}})
			},
			func(m model.RuleMatch) model.RuleMatch {
				return logical("and", m, model.RuleMatch{Domain: []string{"x.test"}})
			},
			func(m model.RuleMatch) model.RuleMatch {
				m.Invert = true
				return logical("and", m, model.RuleMatch{Domain: []string{"x.test"}})
			},
		} {
			set, _ := compileDoc(t, setsInput(sets, rule(out, wrap(model.RuleMatch{RuleSet: []string{"cidr"}}))))
			geo := wrap(model.RuleMatch{GeoIP: []string{"cn"}})
			want, _ := compileDoc(t, setsInput(sets, rule(out, geo)))
			a, _ := json.Marshal(set.DNS)
			b, _ := json.Marshal(want.DNS)
			if !bytes.Equal(a, b) {
				t.Errorf("%s %+v:\n%s\nwant like geoip\n%s", out, geo, a, b)
			}
		}
	}
}

// A remote set with a copy on this machine is two local files; without one
// sing-box downloads it as before.
func TestRemoteSetFiles(t *testing.T) {
	sets := []model.UserRuleSet{
		{Name: "mixed", Kind: model.RuleSetRemote, URL: "https://example.com/l.json?x=1"},
		{Name: "cidr", Kind: model.RuleSetRemote, URL: "https://example.com/ip.srs"},
		{Name: "missing", Kind: model.RuleSetRemote, URL: "https://example.com/m.srs", UpdateInterval: "6h"},
	}
	in := setsInput(sets, rule("direct", model.RuleMatch{RuleSet: []string{"mixed"}}), rule("direct", model.RuleMatch{RuleSet: []string{"cidr"}}),
		rule("direct", model.RuleMatch{RuleSet: []string{"missing"}}), rule("direct", model.RuleMatch{Geosite: []string{"apple"}, GeoIP: []string{"jp"}}))
	dir := t.TempDir()
	var asked []string
	in.RuleSetFile = func(tag, url, format string) (RuleSetFile, bool) {
		asked = append(asked, tag+" "+url+" "+format)
		f := RuleSetFile{Path: filepath.Join(dir, tag+".srs"), IPPath: filepath.Join(dir, tag+".ip.srs"), NoDomain: tag == "user-cidr"}
		_ = os.WriteFile(f.Path, emptySRS, 0o600)
		_ = os.WriteFile(f.IPPath, emptySRS, 0o600)
		return f, tag != "user-missing"
	}
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	var got []string
	for _, rs := range doc.Route.RuleSet {
		got = append(got, rs.Type+" "+rs.Tag+" "+rs.Format+" "+filepath.Base(rs.Path))
	}
	if want := []string{"local geosite-apple binary geosite-apple.srs", "local geoip-jp binary geoip-jp.srs",
		"local user-cidr binary user-cidr.srs", "local user-cidr.ip binary user-cidr.ip.srs", "remote user-missing binary .",
		"local user-mixed binary user-mixed.srs", "local user-mixed.ip binary user-mixed.ip.srs"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if !slices.Contains(asked, "user-mixed https://example.com/l.json?x=1 source") {
		t.Fatalf("%v", asked)
	}
	var dns []string
	for _, d := range doc.DNS.Rules {
		dns = append(dns, allRuleSetTags(d)...)
	}
	if !slices.Equal(dns, []string{"user-mixed", "user-missing", "geosite-apple"}) {
		t.Fatalf("DNS rule sets %v", dns)
	}
	if rs := RemoteRuleSets(out); len(rs) != 1 || rs[0].Tag != "user-missing" || rs[0].URL != "https://example.com/m.srs" || rs[0].Format != "binary" || rs[0].UpdateInterval != "6h" || rs[0].Exit != "" {
		t.Fatalf("%+v", rs)
	}
}

// what `sing-box rule-set compile` makes of a set without rules
var emptySRS = []byte("SRS\x02\x78\xda\x62\x00\x04\x00\x00\xff\xff\x00\x01\x00\x01")

// The download exit of a set, as a config of its own.
func TestRemoteRuleSetExit(t *testing.T) {
	in := setsInput([]model.UserRuleSet{
		{Name: "def", Kind: model.RuleSetRemote, URL: "https://example.com/a.srs"},
		{Name: "own", Kind: model.RuleSetRemote, URL: "https://example.com/b.srs", Detour: model.NodeRef(1)},
		{Name: "plain", Kind: model.RuleSetRemote, URL: "https://example.com/c.srs", Detour: model.OutboundDirect},
	}, rule("direct", model.RuleMatch{RuleSet: []string{"def", "own", "plain"}}))
	in.Relays = []model.Relay{testRelay(7, true)}
	in.Nodes[slices.IndexFunc(in.Nodes, func(n model.Node) bool { return n.ID == 1 })].RelayID = new(int64(7))
	in.Settings.RuleSetDetour = model.RelayRef(7)
	_, out := compileDoc(t, in)
	got := map[string]string{}
	for _, rs := range RemoteRuleSets(out) {
		var c struct {
			Outbounds []struct{ Tag string } `json:"outbounds"`
			Route     struct{ Final string } `json:"route"`
		}
		if rs.Exit != "" {
			cfg, err := ExitProxyConfig(rs.Exit, "127.0.0.1:1234", "u", "p")
			if err != nil || json.Unmarshal(cfg, &c) != nil || !strings.Contains(string(cfg), `"password":"p"`) || strings.Contains(string(cfg), "tun") {
				t.Fatalf("%v %s", err, cfg)
			}
			singboxCheck(t, cfg)
		}
		var tags []string
		for _, o := range c.Outbounds {
			tags = append(tags, o.Tag)
		}
		got[rs.Tag] = strings.Join(append(tags, c.Route.Final), " ")
	}
	if got["user-def"] != "relay-7 relay-7" || got["user-own"] != "node-1 relay-7 node-1" || got["user-plain"] != "" {
		t.Fatalf("%v", got)
	}
}

// A logical rule with a domain and an IP condition: rules that go to a node
// ask the node's DNS for the names that may match, as for the same condition
// in the rule itself; direct and block rules only use what surely matches.
func TestMixedLogicalSetInDNS(t *testing.T) {
	corp := logical("and", model.RuleMatch{DomainSuffix: []string{"corp.test"}}, model.RuleMatch{IPCIDR: []string{"10.0.0.0/8"}, Invert: true})
	run := func(out model.OutboundRef, invert bool, rules ...model.RuleMatch) (dns []string, set string) {
		t.Helper()
		in := setsInput([]model.UserRuleSet{inlineSet("x", rules...)}, rule(out, model.RuleMatch{RuleSet: []string{"x"}, Invert: invert}))
		if out.IsExit() {
			in.Devices[0].DefaultOutbound = "direct"
		}
		doc, cfg := compileDoc(t, in)
		gwSingboxCheck(t, cfg)
		for _, r := range doc.DNS.Rules {
			for _, tag := range allRuleSetTags(r) {
				dns = append(dns, tag+" "+r.Server)
			}
		}
		for _, rs := range doc.Route.RuleSet {
			if rs.Tag == "user-x.dns" {
				b, _ := json.Marshal(rs.Rules)
				set = string(b)
			}
		}
		return dns, set
	}
	plain := model.RuleMatch{Domain: []string{"a.test"}, IPCIDR: []string{"203.0.113.0/24"}}
	if dns, set := run(model.NodeRef(1), false, corp); !slices.Equal(dns, []string{"user-x.dns dns-via-node-1"}) || set != `[{"domain_suffix":["corp.test"]}]` {
		t.Errorf("node: %v %s", dns, set)
	}
	if dns, set := run(model.NodeRef(1), false, plain, corp); !slices.Equal(dns, []string{"user-x.dns dns-via-node-1"}) || set != `[{"domain":["a.test"]},{"domain_suffix":["corp.test"]}]` {
		t.Errorf("node, with a plain rule: %v %s", dns, set)
	}
	if dns, set := run(model.NodeRef(1), false, plain); !slices.Equal(dns, []string{"user-x dns-via-node-1"}) || set != "" {
		t.Errorf("node, only a plain rule: %v %s", dns, set)
	}
	if dns, set := run("block", false, corp); dns != nil || set != "" {
		t.Errorf("block: %v %s", dns, set)
	}
	if dns, set := run("block", false, plain, corp); !slices.Equal(dns, []string{"user-x dns-direct"}) || set != "" {
		t.Errorf("block, with a plain rule: %v %s", dns, set)
	}
	// "everything but the set" to direct: only names that cannot be in it
	if dns, set := run("direct", true, plain, corp); !slices.Equal(dns, []string{"user-x.dns dns-direct"}) || set == "" {
		t.Errorf("direct, inverted: %v %s", dns, set)
	}
	in := setsInput([]model.UserRuleSet{inlineSet("x", corp)})
	if got := IPOnlyRuleSets(in); len(got) != 0 {
		t.Errorf("IP-only: %v", got)
	}
}

// ---------------------------------------------------------------------------
// real sing-box
// ---------------------------------------------------------------------------

func runSingBox(t *testing.T, cfg any) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	dir := t.TempDir()
	b, _ := json.Marshal(cfg)
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	cmd := exec.Command(bin, "run", "-c", p, "-D", dir)
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("config %s\nlog %s", b, log.String())
		}
	})
}

func loopbackPort(t *testing.T, network string) int {
	t.Helper()
	if network == "udp" {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).Port
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// The two halves route exactly what the whole set did, with every other
// condition of the set and of the rule around it.
func TestSplitSetRoutesTheSame(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // an HTTP proxy that opens anything
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	upPort := up.Listener.Addr().(*net.TCPAddr).Port
	ip, dom := []string{"203.0.113.0/24"}, []string{"a.test"}
	sets := map[string][]model.RuleMatch{
		"mixed":     {{Domain: dom, IPCIDR: ip}},
		"port":      {{Domain: dom, IPCIDR: ip, Port: []int{443}}},
		"two":       {{Domain: dom, Port: []int{80}}, {IPCIDR: ip, Port: []int{443}}},
		"inverted":  {{Domain: dom, IPCIDR: ip, Invert: true}},
		"logical":   {logical("and", model.RuleMatch{IPCIDR: ip}, model.RuleMatch{Port: []int{443}}), {DomainSuffix: []string{"b.test"}}},
		"ip":        {{IPCIDR: ip}},
		"source no": {{Domain: dom, IPCIDR: ip, SourceIPCIDR: []string{"10.0.0.0/8"}}},
		"source":    {{Domain: dom, IPCIDR: ip, SourceIPCIDR: []string{"127.0.0.0/8"}}},
	}
	names := make([]string, 0, len(sets))
	for n := range sets {
		names = append(names, n)
	}
	slices.Sort(names)
	var inbounds, rules, ruleSets []any
	type pair struct {
		name        string
		whole, half int
	}
	var pairs []pair
	for k, n := range names {
		var all []sbRule
		for _, m := range sets[n] {
			all = append(all, matchRule(m, nil))
		}
		whole := fmt.Sprintf("whole-%d", k)
		ruleSets = append(ruleSets, sbRuleSet{Type: "inline", Tag: whole, Rules: all})
		rs := inlineSet(fmt.Sprintf("s%d", k), sets[n]...)
		split := newUserSets(Input{Settings: model.Settings{RuleSets: []model.UserRuleSet{rs}}})
		for _, x := range userRuleSets([]model.UserRuleSet{rs}, split, nil, nil, "") {
			ruleSets = append(ruleSets, x)
		}
		for v, outer := range []sbRule{{}, {Invert: true}, {Network: "tcp"}} {
			p := pair{name: fmt.Sprintf("%s/%d", n, v)}
			for h, tags := range [][]string{{whole}, split.routeTags(rs.Name)} {
				port := loopbackPort(t, "tcp")
				tag := fmt.Sprintf("in-%d-%d-%d", k, v, h)
				inbounds = append(inbounds, map[string]any{"type": "mixed", "tag": tag, "listen": "127.0.0.1", "listen_port": port})
				r := outer
				r.RuleSet = tags
				// the device scope is a source address, as in 旁路由
				rules = append(rules, sbRule{Type: "logical", Mode: "and", Action: "reject",
					Rules: []sbRule{{Inbound: []string{tag}, SourceIPCIDR: []string{"127.0.0.1/32"}}, r}})
				if h == 0 {
					p.whole = port
				} else {
					p.half = port
				}
			}
			pairs = append(pairs, p)
		}
	}
	runSingBox(t, map[string]any{"log": map[string]any{"level": "error"}, "inbounds": inbounds,
		"outbounds": []any{map[string]any{"type": "http", "tag": "up", "server": "127.0.0.1", "server_port": upPort}},
		"route":     map[string]any{"rule_set": ruleSets, "rules": rules}})
	passes := func(port int, target string) bool {
		t.Helper()
		var c net.Conn
		var err error
		for range 100 {
			if c, err = net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		pu, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
		tr := &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target+"/", nil)
		res, err := tr.RoundTrip(req)
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	}
	seen := map[bool]int{}
	for _, p := range pairs {
		for _, host := range []string{"a.test", "x.b.test", "c.test", "203.0.113.9", "198.51.100.9"} {
			for _, port := range []string{"80", "443"} {
				w, h := passes(p.whole, host+":"+port), passes(p.half, host+":"+port)
				if w != h {
					t.Errorf("%s: %s:%s passes %v, split %v", p.name, host, port, w, h)
				}
				seen[w]++
			}
		}
	}
	if seen[true] < 20 || seen[false] < 20 {
		t.Fatalf("the test tells nothing: %v", seen)
	}
}

// fakeDNS answers every A query with ip and records the names.
type fakeDNS struct {
	port int
	mu   sync.Mutex
	seen []string
}

func newFakeDNS(t *testing.T, ip string) *fakeDNS {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	f := &fakeDNS{port: c.LocalAddr().(*net.UDPAddr).Port}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			name, end := dnsName(buf[:n])
			f.mu.Lock()
			f.seen = append(f.seen, name)
			f.mu.Unlock()
			_, _ = c.WriteTo(dnsAnswer(buf[:n], end, ip), from)
		}
	}()
	return f
}

func (f *fakeDNS) asked(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.seen, name)
}

func dnsName(q []byte) (string, int) {
	var labels []string
	i := 12
	for i < len(q) && q[i] != 0 {
		l := int(q[i])
		labels = append(labels, string(q[i+1:i+1+l]))
		i += l + 1
	}
	return strings.Join(labels, "."), i + 5
}

func dnsAnswer(q []byte, end int, ip string) []byte {
	a := append([]byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0}, q[12:end]...)
	a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
	return append(a, net.ParseIP(ip).To4()...)
}

func dnsAsk(t *testing.T, port int, name string) string {
	t.Helper()
	q := []byte{0, 7, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range strings.Split(name, ".") {
		q = append(append(q, byte(len(l))), l...)
	}
	q = append(q, 0, 0, 1, 0, 1)
	for range 100 {
		c, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write(q)
		b := make([]byte, 1500)
		n, err := c.Read(b)
		c.Close()
		if err == nil && n > 4 {
			return net.IP(b[n-4 : n]).String()
		}
		time.Sleep(50 * time.Millisecond) // not listening yet
	}
	t.Fatal("no DNS answer")
	return ""
}

// The reported leak: 直连 for a set with an IP range, everything else by a
// node. The local DNS server must not see a name no rule knows.
func TestUserSetWithIPDoesNotLeakDNS(t *testing.T) {
	local, remote := newFakeDNS(t, "192.0.2.1"), newFakeDNS(t, "192.0.2.2")
	doc, _ := compileDoc(t, setsInput([]model.UserRuleSet{
		inlineSet("bank", model.RuleMatch{Domain: []string{"bank.test"}, IPCIDR: []string{"203.0.113.0/24"}}),
		inlineSet("cidr", model.RuleMatch{IPCIDR: []string{"198.51.100.0/24"}}),
	}, rule("direct", model.RuleMatch{RuleSet: []string{"bank"}}), rule("block", model.RuleMatch{RuleSet: []string{"cidr"}})))
	var dnsRules []json.RawMessage
	for _, r := range doc.DNS.Rules {
		b, _ := json.Marshal(r)
		dnsRules = append(dnsRules, bytes.ReplaceAll(b, []byte(`"192.168.1.10/32"`), []byte(`"127.0.0.1/32"`)))
	}
	port := loopbackPort(t, "udp")
	runSingBox(t, map[string]any{"log": map[string]any{"level": "debug"},
		"inbounds":  []any{map[string]any{"type": "direct", "tag": tunTag, "listen": "127.0.0.1", "listen_port": port, "network": "udp"}},
		"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
		"dns": map[string]any{"rules": dnsRules, "final": dnsDirectTag, "servers": []any{
			map[string]any{"type": "udp", "tag": dnsDirectTag, "server": "127.0.0.1", "server_port": local.port},
			map[string]any{"type": "udp", "tag": dnsViaTag(1), "server": "127.0.0.1", "server_port": remote.port}}},
		"route": map[string]any{"default_domain_resolver": dnsDirectTag, "rule_set": doc.Route.RuleSet, "rules": []any{map[string]any{"inbound": tunTag, "action": "hijack-dns"}}}})
	if got := dnsAsk(t, port, "bank.test"); got != "192.0.2.1" || remote.asked("bank.test") {
		t.Errorf("bank.test answered %s", got)
	}
	if got := dnsAsk(t, port, "secret.test"); got != "192.0.2.2" || !remote.asked("secret.test") {
		t.Errorf("secret.test answered %s", got)
	}
	if local.asked("secret.test") {
		t.Error("the local DNS server saw secret.test")
	}
}
