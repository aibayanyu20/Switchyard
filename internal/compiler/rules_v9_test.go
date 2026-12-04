package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// singboxCheckClean is singboxCheck that also fails on any deprecation
// warning (download_detour, implicit http client…).
func singboxCheckClean(t *testing.T, cfg []byte) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		if _, e := os.Stat("/opt/homebrew/bin/sing-box"); e == nil {
			bin = "/opt/homebrew/bin/sing-box"
		} else {
			t.Skip("sing-box not installed")
		}
	}
	if runtime.GOOS != "linux" {
		cfg = bytes.ReplaceAll(cfg, []byte(`"auto_redirect": true,`), nil)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "check", "-c", p, "-D", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("sing-box check failed: %v\n%s\nconfig:\n%s", err, out, cfg)
	}
	low := strings.ToLower(string(out))
	if strings.Contains(low, "deprecated") || strings.Contains(low, "download_detour") {
		t.Fatalf("sing-box check warned:\n%s\nconfig:\n%s", out, cfg)
	}
}

// noGeo strips geosite/geoip from every rule (a rule left empty gets a
// domain) — the inputs of the v0.8 no-geo goldens.
func noGeo(in Input) Input {
	fix := func(rs []model.Rule) {
		for j := range rs {
			rs[j].Match.Geosite, rs[j].Match.GeoIP = nil, nil
			if rs[j].Match.IsEmpty() {
				rs[j].Match.Domain = []string{"x.example"}
			}
		}
	}
	for i := range in.Devices {
		fix(in.Devices[i].Rules)
	}
	for i := range in.Nodes {
		fix(in.Nodes[i].Rules)
	}
	fix(in.GlobalRules)
	return in
}

func goldenV08(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden_v08", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func v9Device(id int64, user string, rules ...model.Rule) model.Device {
	return model.Device{ID: id, Name: user, Username: user, Password: "pass-" + user, DefaultOutbound: "direct",
		Enabled: true, Rules: rules}
}

func findRule(rules []sbRule, pred func(sbRule) bool) (sbRule, bool) {
	for _, r := range rules {
		if pred(r) {
			return r, true
		}
	}
	return sbRule{}, false
}

// ---------------------------------------------------------------------------
// model
// ---------------------------------------------------------------------------

func TestRuleMatchPredicates(t *testing.T) {
	lg := &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{{Domain: []string{"a"}}, {Protocol: []string{"bittorrent"}, RuleSet: []string{"x"}}}}
	cases := []struct {
		name               string
		m                  model.RuleMatch
		empty, wrap, sniff bool
		sets               []string
	}{
		{"zero", model.RuleMatch{}, true, false, false, nil},
		{"invert only", model.RuleMatch{Invert: true}, true, true, false, nil},
		{"domain", model.RuleMatch{Domain: []string{"a"}}, false, false, false, nil},
		{"ipIsPrivate", model.RuleMatch{IPIsPrivate: true}, false, false, false, nil},
		{"ipVersion", model.RuleMatch{IPVersion: 6}, false, false, false, nil},
		{"sourceIp", model.RuleMatch{SourceIPCIDR: []string{"1.2.3.4"}}, false, true, false, nil},
		{"sourcePrivate", model.RuleMatch{SourceIPIsPrivate: true}, false, true, false, nil},
		{"sourcePort", model.RuleMatch{SourcePort: []int{1}}, false, true, false, nil},
		{"sourcePortRange", model.RuleMatch{SourcePortRange: []string{"1:2"}}, false, true, false, nil},
		{"protocol", model.RuleMatch{Protocol: []string{"tls"}}, false, false, true, nil},
		{"client", model.RuleMatch{Client: []string{"safari"}}, false, false, true, nil},
		{"ruleSet", model.RuleMatch{RuleSet: []string{"x", "y"}}, false, false, false, []string{"x", "y"}},
		{"invert domain", model.RuleMatch{Domain: []string{"a"}, Invert: true}, false, true, false, nil},
		{"logical", model.RuleMatch{Logical: lg}, false, true, true, []string{"x"}},
		{"empty logical", model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and"}}, false, true, false, nil},
	}
	for _, c := range cases {
		if got := c.m.IsEmpty(); got != c.empty {
			t.Errorf("%s: IsEmpty=%v", c.name, got)
		}
		if got := c.m.NeedsWrap(); got != c.wrap {
			t.Errorf("%s: NeedsWrap=%v", c.name, got)
		}
		if got := c.m.UsesSniff(); got != c.sniff {
			t.Errorf("%s: UsesSniff=%v", c.name, got)
		}
		if got := c.m.RuleSetNames(); !slices.Equal(got, c.sets) && !(len(got) == 0 && len(c.sets) == 0) {
			t.Errorf("%s: RuleSetNames=%v", c.name, got)
		}
	}
	if err := model.OutboundDrop.Validate(); err != nil {
		t.Fatal(err)
	}
	if !model.OutboundDrop.IsReject() || !model.OutboundBlock.IsReject() || model.OutboundDirect.IsReject() {
		t.Fatal("IsReject")
	}
	s := model.Settings{RuleSetDetour: model.NodeRef(1), RuleSets: []model.UserRuleSet{{Name: "a", Detour: model.RelayRef(2)}, {Name: "b"}},
		Gateway: model.GatewaySettings{UnknownOutbound: model.NodeRef(3)}}
	if got := s.RuleSetDownloadRefs(); !slices.Equal(got, []model.OutboundRef{"node:1", "relay:2"}) {
		t.Fatalf("download refs %v", got)
	}
	if got := s.OutboundRefs(); !slices.Equal(got, []model.OutboundRef{"node:1", "relay:2", "node:3"}) {
		t.Fatalf("refs %v", got)
	}
}

// Rules stored before v0.9 (no new keys) decode unchanged and nested
// logical matches round-trip.
func TestRuleMatchJSONRoundTrip(t *testing.T) {
	old := `{"domainSuffix":["a.com"],"port":[443],"network":"tcp"}`
	var m model.RuleMatch
	if err := json.Unmarshal([]byte(old), &m); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if string(b) != old {
		t.Fatalf("re-encoded %s", b)
	}
	nested := model.RuleMatch{Invert: true, Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{
		{DomainSuffix: []string{"x.com"}},
		{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{{Port: []int{80}}, {Protocol: []string{"quic"}, Invert: true}}}},
	}}}
	b, _ = json.Marshal(nested)
	var back model.RuleMatch
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, nested) {
		t.Fatalf("round trip %s", b)
	}
}

// ---------------------------------------------------------------------------
// backward compatibility
// ---------------------------------------------------------------------------

// Configs without rule sets are byte-identical to v0.8; configs with geo
// sets differ only by download_detour → http_client + http_clients.
func TestV08GoldenCompat(t *testing.T) {
	exact := map[string]Input{
		"snapshot-nogeo": noGeo(snapshot()), "layered-nogeo": noGeo(layered()), "gw-nogeo": noGeo(gwInput()),
	}
	for name, in := range exact {
		got := mustCompile(t, in)
		if name == "gw-nogeo" {
			// v0.19: one DNS rule dropped on purpose (see dropV08AdsMirror);
			// everything else must still match the v0.8 output.
			var want, have map[string]any
			if err := json.Unmarshal(goldenV08(t, name), &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got, &have); err != nil {
				t.Fatal(err)
			}
			dropV08AdsMirror(t, want)
			if !reflect.DeepEqual(want, have) {
				t.Errorf("%s: differs from the v0.8 output (besides the ads.example mirror):\n%s", name, got)
			}
			continue
		}
		if !bytes.Equal(got, goldenV08(t, name)) {
			t.Errorf("%s: differs from the v0.8 output", name)
		}
	}
	det := snapshot()
	det.Settings.RuleSetDetour = model.NodeRef(5)
	geo := map[string]Input{"snapshot": snapshot(), "layered": layered(), "gw": gwInput(), "snapshot-detour": det}
	for name, in := range geo {
		var want, got map[string]any
		if err := json.Unmarshal(goldenV08(t, name), &want); err != nil {
			t.Fatal(err)
		}
		out := mustCompile(t, in)
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if name == "gw" {
			dropV08AdsMirror(t, want)
		}
		route := want["route"].(map[string]any)
		var tag string
		for _, rs := range route["rule_set"].([]any) {
			m := rs.(map[string]any)
			tag = m["download_detour"].(string)
			delete(m, "download_detour")
			m["http_client"] = "dl-" + tag
		}
		route["default_http_client"] = "dl-" + tag
		cl := map[string]any{"tag": "dl-" + tag}
		if tag != "direct" {
			cl["detour"] = tag
		}
		want["http_clients"] = []any{cl}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s: unexpected difference to v0.8:\n%s", name, out)
		}
		if strings.Contains(string(out), "download_detour") {
			t.Errorf("%s: download_detour emitted", name)
		}
		if name == "snapshot" || name == "snapshot-detour" {
			singboxCheckClean(t, out)
		}
	}
}

// dropV08AdsMirror removes the {source_mac 02:42:ac:1f:32:0b, domain
// ads.example → dns-direct} rule from a v0.8 gw golden. v0.19: that mirror
// of "block ads.example port 443" drops the port (lossy) and the MAC
// device's own default is node 1, which resolves every remaining domain
// through the node, so the compiler no longer emits it (a polluted local
// answer would otherwise be used for TCP traffic sent to the node).
func dropV08AdsMirror(t *testing.T, want map[string]any) {
	t.Helper()
	dns := want["dns"].(map[string]any)
	rules := dns["rules"].([]any)
	kept := rules[:0:0]
	dropped := 0
	for _, r := range rules {
		m := r.(map[string]any)
		js, _ := json.Marshal(m)
		if strings.Contains(string(js), `"02:42:ac:1f:32:0b"`) && strings.Contains(string(js), `"ads.example"`) && m["server"] == "dns-direct" {
			dropped++
			continue
		}
		kept = append(kept, r)
	}
	if dropped != 1 {
		t.Fatalf("v0.8 golden: %d ads.example mirrors, want 1", dropped)
	}
	dns["rules"] = kept
}

// ---------------------------------------------------------------------------
// validation
// ---------------------------------------------------------------------------

func TestValidationV9(t *testing.T) {
	sets := []model.UserRuleSet{
		{Name: "ads", Kind: "inline", Rules: []model.RuleMatch{{DomainSuffix: []string{"ads.example"}}}},
		{Name: "remote1", Kind: "remote", URL: "https://example.com/x.srs"},
	}
	lg := func(mode string, rules ...model.RuleMatch) *model.LogicalMatch {
		return &model.LogicalMatch{Mode: mode, Rules: rules}
	}
	d1 := model.RuleMatch{Domain: []string{"a.com"}}
	deep := model.RuleMatch{Logical: lg("and", model.RuleMatch{Logical: lg("or", model.RuleMatch{Logical: lg("and", d1)})})}
	tooDeep := model.RuleMatch{Logical: lg("and", deep)}
	many := model.RuleMatch{Logical: lg("or")}
	for i := 0; i < 17; i++ {
		many.Logical.Rules = append(many.Logical.Rules, d1)
	}
	leaves := model.RuleMatch{Logical: lg("or")}
	for i := 0; i < 5; i++ {
		inner := model.RuleMatch{Logical: lg("and")}
		for j := 0; j < 14; j++ {
			inner.Logical.Rules = append(inner.Logical.Rules, d1)
		}
		leaves.Logical.Rules = append(leaves.Logical.Rules, inner)
	}
	good := []model.RuleMatch{
		{IPIsPrivate: true}, {SourceIPCIDR: []string{"192.168.1.0/24", "10.0.0.1"}}, {SourceIPIsPrivate: true},
		{SourcePort: []int{1, 65535}}, {SourcePortRange: []string{"1000:2000", ":3", "4:"}}, {IPVersion: 4}, {IPVersion: 6},
		{Protocol: []string{"tls", "http", "quic", "dns", "stun", "bittorrent", "dtls", "ssh", "rdp", "ntp"}},
		{Client: []string{"chromium", "safari", "firefox", "quic-go"}}, {RuleSet: []string{"ads", "remote1"}},
		{RuleSet: []string{"ads"}, Network: "tcp"}, {Domain: []string{"a.com"}, Invert: true}, deep,
		{Logical: lg("or", model.RuleMatch{RuleSet: []string{"ads"}}, d1)},
	}
	for i, m := range good {
		in := snapshot()
		in.Settings.RuleSets = sets
		in.Devices[1].Rules = []model.Rule{rule(model.OutboundDrop, m)}
		out, err := Compile(in)
		if err != nil {
			t.Fatalf("good #%d %+v: %v", i, m, err)
		}
		singboxCheckClean(t, out)
	}
	bad := []struct {
		name string
		m    model.RuleMatch
		want string
	}{
		{"source cidr", model.RuleMatch{SourceIPCIDR: []string{"x"}}, `来源 IP 段 "x" 无效`},
		{"source port", model.RuleMatch{SourcePort: []int{0}}, "来源端口 0 无效"},
		{"source range", model.RuleMatch{SourcePortRange: []string{"9:1"}}, `来源端口范围 "9:1" 无效`},
		{"ip version", model.RuleMatch{IPVersion: 5}, "IP 版本 5 无效"},
		{"protocol", model.RuleMatch{Protocol: []string{"smtp"}}, `流量类型 "smtp" 无效`},
		{"client", model.RuleMatch{Client: []string{"ie"}}, `浏览器类型 "ie" 无效`},
		{"missing set", model.RuleMatch{RuleSet: []string{"nope"}}, `规则集 "nope" 不存在`},
		{"set mixed", model.RuleMatch{RuleSet: []string{"ads"}, DomainSuffix: []string{"a.com"}}, msgRuleSetMixed},
		{"set mixed private", model.RuleMatch{RuleSet: []string{"ads"}, IPIsPrivate: true}, msgRuleSetMixed},
		// sing-box ORs a single-rule set's port / source groups with the outer rule's
		{"set mixed port", model.RuleMatch{RuleSet: []string{"ads"}, Port: []int{443}}, msgRuleSetMixed},
		{"set mixed source", model.RuleMatch{RuleSet: []string{"ads"}, SourceIPCIDR: []string{"10.0.0.0/8"}}, msgRuleSetMixed},
		{"icmp proxy device", model.RuleMatch{Network: "icmp"}, msgICMPProxyOnly},
		{"logical mode", model.RuleMatch{Logical: lg("xor", d1)}, msgLogicalMode},
		{"logical empty", model.RuleMatch{Logical: lg("and")}, msgLogicalEmpty},
		{"logical depth", tooDeep, msgLogicalDepth},
		{"logical siblings", model.RuleMatch{Domain: []string{"a"}, Logical: lg("and", d1)}, msgLogicalSiblings},
		{"logical empty child", model.RuleMatch{Logical: lg("and", d1, model.RuleMatch{Invert: true})}, "第 2 组没有任何条件"},
		{"logical children", many, "最多 16 组"},
		{"leaves", leaves, "条件太多"},
		{"nested bad cidr", model.RuleMatch{Logical: lg("or", model.RuleMatch{IPCIDR: []string{"bad"}})}, `IP 段 "bad" 无效`},
	}
	for _, c := range bad {
		in := snapshot()
		in.Settings.RuleSets = sets
		in.Devices[1].Rules = []model.Rule{rule("direct", c.m)}
		_, err := Compile(in)
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(strings.Join(ve.Problems, "\n"), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	// icmp is fine for gateway-capable devices and in node / global rules.
	in := gwInput()
	in.Devices[len(in.Devices)-3].Rules = []model.Rule{rule("block", model.RuleMatch{Network: "icmp"})}
	in.GlobalRules = append(in.GlobalRules, rule("drop", model.RuleMatch{Network: "icmp", IPCIDR: []string{"8.8.8.8"}}))
	gwSingboxCheck(t, mustCompile(t, in))

	// Rule-set settings.
	setCases := []struct {
		name string
		rs   []model.UserRuleSet
		want string
	}{
		{"name", []model.UserRuleSet{{Name: "Bad Name", Kind: "inline", Rules: []model.RuleMatch{d1}}}, "名称 \"Bad Name\" 无效"},
		{"dup", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{d1}}, {Name: "a", Kind: "inline", Rules: []model.RuleMatch{d1}}}, "名称重复"},
		{"kind", []model.UserRuleSet{{Name: "a", Kind: "local"}}, `类型 "local" 无效`},
		{"remote url", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "ftp://x/y.srs"}}, "下载地址必须是 http(s) 网址"},
		{"remote rules", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", Rules: []model.RuleMatch{d1}}}, "不能同时填写规则"},
		{"remote format", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", Format: "yaml"}}, `格式 "yaml" 无效`},
		{"remote detour drop", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", Detour: "drop"}}, "下载线路不能是 drop"},
		{"remote detour missing", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", Detour: model.NodeRef(99)}}, "节点 #99 不存在"},
		{"interval", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", UpdateInterval: "1w"}}, `更新间隔 "1w" 无效`},
		{"remote http", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "http://example.com/y.srs"}}, msgRuleSetHTTP},
		{"remote loopback", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://127.0.0.1:8080/y.srs"}}, "不能是本机或链路本地地址"},
		{"remote localhost", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://localhost/y.srs"}}, "不能是本机或链路本地地址"},
		{"remote metadata", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://169.254.169.254/y.srs"}}, "不能是本机或链路本地地址"},
		{"remote v6 loopback", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://[::1]/y.srs"}}, "不能是本机或链路本地地址"},
		{"interval minutes", []model.UserRuleSet{{Name: "a", Kind: "remote", URL: "https://x/y.srs", UpdateInterval: "30m"}}, "更新间隔最短 1 小时"},
		{"inline long domain", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{Domain: []string{strings.Repeat("a", 254)}}}}}, "太长"},
		{"inline long regex", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{DomainRegex: []string{strings.Repeat("a", 1025)}}}}}, "正则太长"},
		{"inline items", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{DomainSuffix: manyDomains(maxRuleItems + 1)}}}}, "条件内容太多"},
		{"inline empty", []model.UserRuleSet{{Name: "a", Kind: "inline"}}, "至少要有一条规则"},
		{"inline url", []model.UserRuleSet{{Name: "a", Kind: "inline", URL: "https://x", Rules: []model.RuleMatch{d1}}}, "不能填写下载地址"},
		{"inline headless", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{IPIsPrivate: true, Geosite: []string{"cn"}, Protocol: []string{"tls"}}}}}, "规则集里不能使用这些条件"},
		{"inline nested headless", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{Logical: lg("or", d1, model.RuleMatch{RuleSet: []string{"x"}})}}}}, "规则集里不能使用这些条件：规则集"},
		{"inline icmp", []model.UserRuleSet{{Name: "a", Kind: "inline", Rules: []model.RuleMatch{{Network: "icmp"}}}}, "只能是 tcp 或 udp"},
	}
	for _, c := range setCases {
		in := snapshot()
		in.Settings.RuleSets = c.rs
		_, err := Compile(in)
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(strings.Join(ve.Problems, "\n"), c.want) {
			t.Errorf("rule sets %s: got %v, want %q", c.name, err, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// compile
// ---------------------------------------------------------------------------

func TestCompileV9Conditions(t *testing.T) {
	in := snapshot()
	in.Devices = []model.Device{v9Device(1, "u1",
		rule("direct", model.RuleMatch{IPIsPrivate: true, IPVersion: 4, Network: "udp"}),
		rule(model.NodeRef(1), model.RuleMatch{Domain: []string{"A.com"}, Invert: true}),
		rule(model.NodeRef(3), model.RuleMatch{SourceIPCIDR: []string{"192.168.1.0/24"}, SourcePort: []int{5000}, SourcePortRange: []string{"6000:7000"}}),
		rule("drop", model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{
			{Protocol: []string{"bittorrent"}},
			{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{{Port: []int{443}}, {Client: []string{"chromium"}}}}, Invert: true},
		}}}),
		rule("block", model.RuleMatch{SourceIPIsPrivate: true}),
	), v9Device(2, "u2", rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"b.com"}}))}
	_, out := compileDoc(t, in)
	singboxCheckClean(t, out)
	var doc sbConfig
	_ = json.Unmarshal(out, &doc)
	u1 := doc.Route.Rules
	// Plain rule: merged scope, new fields mapped.
	r, ok := findRule(u1, func(r sbRule) bool { return r.IPIsPrivate })
	if !ok || !slices.Equal(r.AuthUser, []string{"u1"}) || r.IPVersion != 4 || r.Network != "udp" || r.Type != "" || r.Outbound != "direct" {
		t.Fatalf("plain rule %+v", r)
	}
	// Inverted rule: wrapped, the scope is NOT inverted.
	r, ok = findRule(u1, func(r sbRule) bool { return r.Outbound == "node-1" && r.Type == "logical" })
	if !ok || r.Mode != "and" || len(r.Rules) != 2 || !slices.Equal(r.Rules[0].AuthUser, []string{"u1"}) || r.Rules[0].Invert ||
		!r.Rules[1].Invert || !slices.Equal(r.Rules[1].Domain, []string{"a.com"}) || r.Invert || r.Rules[1].Action != "" {
		t.Fatalf("inverted rule %+v", r)
	}
	// Source conditions: wrapped (never merged with the scope).
	r, ok = findRule(u1, func(r sbRule) bool { return r.Outbound == "node-3" && r.Type == "logical" })
	if !ok || !slices.Equal(r.Rules[1].SourceIPCIDR, []string{"192.168.1.0/24"}) || !slices.Equal(r.Rules[1].SourcePort, []int{5000}) ||
		!slices.Equal(r.Rules[1].SourcePortRange, []string{"6000:7000"}) || len(r.Rules[0].SourceIPCIDR) != 0 {
		t.Fatalf("source rule %+v", r)
	}
	// Nested logical + drop.
	r, ok = findRule(u1, func(r sbRule) bool { return r.Method == "drop" })
	if !ok || r.Action != "reject" || r.Type != "logical" || len(r.Rules) != 2 {
		t.Fatalf("drop rule %+v", r)
	}
	inner := r.Rules[1]
	if inner.Type != "logical" || inner.Mode != "or" || len(inner.Rules) != 2 || inner.Rules[1].Type != "logical" ||
		!inner.Rules[1].Invert || inner.Rules[1].Mode != "and" || !slices.Equal(inner.Rules[1].Rules[1].Client, []string{"chromium"}) {
		t.Fatalf("nested %+v", inner)
	}
	// Sniff: one per-device sniff right before u1's first sniff-using rule;
	// u2 is never sniffed beyond the IP-only prelude.
	idxSniff := slices.IndexFunc(u1, func(r sbRule) bool { return r.Action == "sniff" && slices.Equal(r.AuthUser, []string{"u1"}) })
	idxDrop := slices.IndexFunc(u1, func(r sbRule) bool { return r.Method == "drop" })
	if idxSniff < 0 || idxSniff != idxDrop-1 {
		t.Fatalf("sniff at %d, drop at %d", idxSniff, idxDrop)
	}
	if slices.ContainsFunc(u1, func(r sbRule) bool { return r.Action == "sniff" && slices.Equal(r.AuthUser, []string{"u2"}) }) {
		t.Fatal("u2 sniffed")
	}
	// The IP-only prelude is unchanged.
	if pre := u1[1]; pre.Action != "sniff" || !slices.Equal(pre.IPCIDR, []string{"0.0.0.0/0", "::/0"}) {
		t.Fatalf("prelude %+v", pre)
	}
	// No sniff-using rule → no per-device sniff at all.
	plain := snapshot()
	if bytes.Contains(mustCompile(t, plain), []byte(`"auth_user": [`+"\n"+`            "laptop"`+"\n"+`          ],`+"\n"+`          "action": "sniff"`)) {
		t.Fatal("unexpected sniff")
	}
	// drop as default outbound.
	in.Devices[1].DefaultOutbound = "drop"
	doc, out = compileDoc(t, in)
	if r, ok := findRule(doc.Route.Rules, func(r sbRule) bool {
		return slices.Equal(r.AuthUser, []string{"u2"}) && len(r.DomainSuffix) == 0 && r.Action != "sniff"
	}); !ok || r.Action != "reject" || r.Method != "drop" {
		t.Fatalf("drop fallback %+v", r)
	}
	singboxCheckClean(t, out)
}

func TestCompileV9Gateway(t *testing.T) {
	in := gwInput()
	tv := len(in.Devices) - 3
	in.Devices[tv].Rules = append(in.Devices[tv].Rules,
		rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"inv.example"}, Invert: true}),
		rule("drop", model.RuleMatch{Network: "icmp"}),
		rule(model.NodeRef(6), model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"lg.example"}}, {Protocol: []string{"quic"}}}}}),
		rule("direct", model.RuleMatch{SourceIPCIDR: []string{"192.168.1.10"}, DomainSuffix: []string{"src.example"}}),
		rule(model.NodeRef(3), model.RuleMatch{DomainSuffix: []string{"plain.example"}, Port: []int{443}}),
		rule("drop", model.RuleMatch{RuleSet: []string{"lanset"}}),
	)
	// A set whose single rule has its own source condition: sing-box would
	// OR it with a merged device scope, so the scope must be a logical AND.
	in.Settings.RuleSets = append(in.Settings.RuleSets, model.UserRuleSet{Name: "lanset", Kind: "inline",
		Rules: []model.RuleMatch{{SourceIPCIDR: []string{"192.168.1.0/24"}}}})
	in.Settings.Gateway.UnknownOutbound = "drop"
	in.GlobalRules = append(in.GlobalRules, rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"ginv.example"}, Invert: true}))
	in.GlobalRules = append(in.GlobalRules, rule("drop", model.RuleMatch{RuleSet: []string{"lanset"}}))
	doc, out := compileDoc(t, in)
	for _, r := range doc.Route.Rules {
		if slices.Contains(r.RuleSet, UserRuleSetTag("lanset")) && len(r.SourceIPCIDR) > 0 {
			t.Fatalf("rule set merged with a source scope: %+v", r)
		}
	}
	nWrapped := 0
	for _, r := range doc.Route.Rules {
		if r.Type == "logical" && r.Mode == model.LogicalAnd && len(r.Rules) == 2 && len(r.Rules[0].SourceIPCIDR) > 0 &&
			slices.Equal(r.Rules[1].RuleSet, []string{UserRuleSetTag("lanset")}) {
			nWrapped++
		}
	}
	if nWrapped < 2 { // the device rule and the unknown-LAN global rule
		t.Fatalf("rule set not wrapped under the source scope (%d)", nWrapped)
	}
	gwSingboxCheck(t, out)
	singboxCheckClean(t, out)
	tun := func(r sbRule) bool { return slices.Equal(r.Inbound, []string{tunTag}) }
	// Inverted device rule: AND(inbound+source, NOT domain).
	r, ok := findRule(doc.Route.Rules, func(r sbRule) bool { return r.Type == "logical" && r.Outbound == "node-1" && r.Rules[1].Invert })
	if !ok || !tun(r.Rules[0]) || !slices.Equal(r.Rules[0].SourceIPCIDR, []string{"192.168.1.10/32", "192.168.1.64/28"}) || r.Rules[0].Invert {
		t.Fatalf("gateway invert %+v", r)
	}
	// Device rule with its own source: wrapped, both CIDR lists intact.
	r, ok = findRule(doc.Route.Rules, func(r sbRule) bool {
		return r.Type == "logical" && len(r.Rules) == 2 && slices.Equal(r.Rules[1].DomainSuffix, []string{"src.example"})
	})
	if !ok || !slices.Equal(r.Rules[1].SourceIPCIDR, []string{"192.168.1.10"}) || len(r.Rules[0].SourceIPCIDR) != 2 {
		t.Fatalf("gateway source %+v", r)
	}
	// icmp drop, merged scope.
	if r, ok := findRule(doc.Route.Rules, func(r sbRule) bool { return r.Network == "icmp" }); !ok || r.Method != "drop" || !tun(r) {
		t.Fatalf("icmp %+v", r)
	}
	// Unknown layer: inverted global rule is wrapped with the LAN scope;
	// the unknown fallback drops.
	r, ok = findRule(doc.Route.Rules, func(r sbRule) bool {
		return r.Type == "logical" && len(r.Rules) == 2 && slices.Equal(r.Rules[1].DomainSuffix, []string{"ginv.example"}) &&
			slices.Equal(r.Rules[0].SourceIPCIDR, []string{"192.168.1.0/24"})
	})
	if !ok {
		t.Fatal("unknown-layer inverted global rule missing")
	}
	if r, ok := findRule(doc.Route.Rules, func(r sbRule) bool {
		return tun(r) && slices.Equal(r.SourceIPCIDR, []string{"192.168.1.0/24"}) && r.Method == "drop" && len(r.DomainSuffix) == 0
	}); !ok || r.Action != "reject" {
		t.Fatalf("unknown drop %+v", r)
	}
	// DNS mirroring: plain rules merged; inverted / logical / own-source
	// rules wrapped as AND(scope, match) (v0.9 finding #5).
	var mirrored []string
	for _, d := range doc.DNS.Rules {
		mirrored = append(mirrored, d.DomainSuffix...)
	}
	for _, want := range []string{"plain.example", "example.com"} {
		if !slices.Contains(mirrored, want) {
			t.Errorf("%s not mirrored: %v", want, mirrored)
		}
	}
	for _, d := range doc.DNS.Rules {
		if d.Type == "logical" && len(d.Inbound) > 0 {
			t.Fatalf("inbound on a logical DNS rule: %+v", d)
		}
	}
	// lg.example is OR-ed with protocol quic (any domain): not mirrorable.
	for _, c := range []struct {
		suffix string
		invert bool
		server string
	}{{"inv.example", true, "dns-via-node-1"}, {"ginv.example", true, "dns-via-node-1"}} {
		found := false
		for _, d := range doc.DNS.Rules {
			if d.Type == "logical" && len(d.Rules) == 2 && slices.Equal(d.Rules[1].DomainSuffix, []string{c.suffix}) {
				found = d.Rules[1].Invert == c.invert && d.Server == c.server && slices.Equal(d.Rules[0].Inbound, []string{tunTag})
			}
		}
		if !found {
			t.Errorf("%s not mirrored as wrapped rule: %+v", c.suffix, doc.DNS.Rules)
		}
	}
}

func TestCompileUserRuleSets(t *testing.T) {
	in := snapshot()
	in.Settings.RuleSets = []model.UserRuleSet{
		{Name: "mine", Label: "我的", Kind: "inline", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"Mine.example"}, Port: []int{443}},
			{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{{IPCIDR: []string{"9.9.9.0/24"}}, {Network: "udp"}}}, Invert: true},
			{SourceIPCIDR: []string{"10.0.0.0/8"}, SourcePortRange: []string{"1:100"}, DomainRegex: []string{"^x"}},
		}},
		{Name: "r-json", Kind: "remote", URL: "https://example.com/list.json?x=1", Detour: model.NodeRef(3), UpdateInterval: "12h"},
		{Name: "r-srs", Kind: "remote", URL: "https://example.com/list.srs", Detour: model.RelayRef(7)},
		{Name: "unused", Kind: "remote", URL: "https://example.com/unused.srs", Detour: model.NodeRef(5)},
	}
	in.Relays = []model.Relay{testRelay(7, false)}
	in.Devices[1].Rules = append(in.Devices[1].Rules,
		rule("block", model.RuleMatch{RuleSet: []string{"mine", "r-srs"}}),
		rule(model.NodeRef(1), model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{{RuleSet: []string{"r-json"}}, {Domain: []string{"z.example"}}}}}))
	doc, out := compileDoc(t, in)
	singboxCheckClean(t, out)
	var tags []string
	for _, rs := range doc.Route.RuleSet {
		tags = append(tags, rs.Tag)
	}
	if !slices.Equal(tags, []string{"geosite-category-ads-all", "geosite-cn", "geoip-cn", "geoip-private", "user-mine", "user-mine.ip", "user-r-json", "user-r-srs"}) {
		t.Fatalf("rule sets %v", tags)
	}
	byTag := map[string]sbRuleSet{}
	for _, rs := range doc.Route.RuleSet {
		byTag[rs.Tag] = rs
	}
	mine := byTag["user-mine"]
	if mine.Type != "inline" || len(mine.Rules) != 2 || mine.URL != "" || mine.HTTPClient != "" ||
		!slices.Equal(mine.Rules[0].DomainSuffix, []string{"mine.example"}) || !slices.Equal(mine.Rules[1].DomainRegex, []string{"^x"}) {
		t.Fatalf("inline %+v", mine)
	}
	if ip := byTag["user-mine.ip"]; ip.Type != "inline" || len(ip.Rules) != 1 || ip.Rules[0].Type != "logical" || !ip.Rules[0].Invert {
		t.Fatalf("inline, IP half %+v", ip)
	}
	if rj := byTag["user-r-json"]; rj.Format != "source" || rj.HTTPClient != "dl-node-3" || rj.UpdateInterval != "12h" {
		t.Fatalf("r-json %+v", rj)
	}
	if rs := byTag["user-r-srs"]; rs.Format != "binary" || rs.HTTPClient != "dl-relay-7" || rs.UpdateInterval != "1d" {
		t.Fatalf("r-srs %+v", rs)
	}
	if byTag["geosite-cn"].HTTPClient != "dl-direct" || doc.Route.DefaultHTTPClient != "dl-direct" {
		t.Fatalf("geo client %+v / %q", byTag["geosite-cn"], doc.Route.DefaultHTTPClient)
	}
	want := []sbHTTPClient{{Tag: "dl-direct"}, {Tag: "dl-node-3", Detour: "node-3"}, {Tag: "dl-relay-7", Detour: "relay-7"}}
	if !reflect.DeepEqual(doc.HTTPClients, want) {
		t.Fatalf("http_clients %+v", doc.HTTPClients)
	}
	// The disabled relay used only as a download detour is emitted.
	if !strings.Contains(string(out), `"tag":"relay-7"`) && !strings.Contains(string(out), `"tag": "relay-7"`) {
		t.Fatal("relay-7 not emitted")
	}
	r, ok := findRule(doc.Route.Rules, func(r sbRule) bool { return slices.Contains(r.RuleSet, "user-r-srs") })
	if !ok || !slices.Equal(r.RuleSet, []string{"user-mine", "user-mine.ip", "user-r-srs"}) || !slices.Equal(r.AuthUser, []string{"dev-01"}) {
		t.Fatalf("rule_set rule %+v", r)
	}

	// Only user sets, no geo: http_clients still emitted (default included).
	only := Input{Settings: in.Settings, Nodes: in.Nodes, Relays: in.Relays,
		Devices: []model.Device{v9Device(1, "u1", rule("block", model.RuleMatch{RuleSet: []string{"r-json"}}))}}
	doc, out = compileDoc(t, only)
	singboxCheckClean(t, out)
	if !reflect.DeepEqual(doc.HTTPClients, []sbHTTPClient{{Tag: "dl-direct"}, {Tag: "dl-node-3", Detour: "node-3"}}) {
		t.Fatalf("only-user http_clients %+v", doc.HTTPClients)
	}
	// Inline only: no http_clients.
	inl := only
	inl.Devices = []model.Device{v9Device(1, "u1", rule("block", model.RuleMatch{RuleSet: []string{"mine"}}))}
	doc, out = compileDoc(t, inl)
	singboxCheckClean(t, out)
	if doc.HTTPClients != nil || doc.Route.DefaultHTTPClient != "" || strings.Contains(string(out), "http_client") {
		t.Fatalf("inline-only emitted http clients:\n%s", out)
	}
}

// ---------------------------------------------------------------------------
// explain
// ---------------------------------------------------------------------------

func TestKleene(t *testing.T) {
	vals := []tri{triNo, triUnknown, triYes}
	for _, v := range vals {
		if not(not(v)) != v {
			t.Fatalf("not not %v", v)
		}
	}
	if not(triUnknown) != triUnknown {
		t.Fatal("not unknown")
	}
	e := &evaluator{t: parseTarget("8.8.8.8:443")}
	yes := model.RuleMatch{IPCIDR: []string{"8.8.8.0/24"}}
	no := model.RuleMatch{IPCIDR: []string{"1.1.1.1"}}
	unk := model.RuleMatch{GeoIP: []string{"us"}}
	m := map[tri]model.RuleMatch{triYes: yes, triNo: no, triUnknown: unk}
	for _, a := range vals {
		for _, b := range vals {
			and := e.match(model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{m[a], m[b]}}}).v
			or := e.match(model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{m[a], m[b]}}}).v
			wantAnd, wantOr := a, a
			if rank(b) < rank(a) {
				wantAnd = b
			}
			if rank(b) > rank(a) {
				wantOr = b
			}
			if and != wantAnd || or != wantOr {
				t.Errorf("%v,%v: and=%v or=%v", a, b, and, or)
			}
		}
	}
}

func TestExplainV9(t *testing.T) {
	sets := []model.UserRuleSet{
		{Name: "mine", Label: "我的", Kind: "inline", Rules: []model.RuleMatch{{DomainSuffix: []string{"mine.example"}}}},
		{Name: "remote", Kind: "remote", URL: "https://x/y.srs"},
	}
	dev := model.Device{Username: "d", Enabled: true, DefaultOutbound: model.NodeRef(9), Rules: []model.Rule{
		/*0*/ rule("direct", model.RuleMatch{IPIsPrivate: true}),
		/*1*/ rule(model.NodeRef(1), model.RuleMatch{RuleSet: []string{"mine"}}),
		/*2*/ rule(model.NodeRef(2), model.RuleMatch{RuleSet: []string{"remote"}}),
		/*3*/ rule(model.NodeRef(3), model.RuleMatch{Protocol: []string{"bittorrent"}}),
		/*4*/ rule(model.NodeRef(4), model.RuleMatch{SourcePort: []int{5}}),
		/*5*/ rule(model.NodeRef(5), model.RuleMatch{IPVersion: 6}),
		/*6*/ rule("drop", model.RuleMatch{DomainSuffix: []string{"good.example"}, Invert: true}),
		/*7*/ rule(model.NodeRef(7), model.RuleMatch{Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{
			{DomainSuffix: []string{"good.example"}}, {Port: []int{8443}}}}}),
	}}
	cases := []struct {
		target    string
		out       model.OutboundRef
		uncertain []int
		reason    []string
	}{
		{"192.168.1.1", "direct", []int{}, []string{"局域网"}},
		{"a.mine.example", model.NodeRef(1), []int{}, []string{"规则集「我的」", `域名后缀 "mine.example"`}},
		// domain target: private / ip version not decidable / never match
		{"good.example", model.NodeRef(9), []int{2, 3, 4, 5}, []string{"在线规则集", "流量类型", "来源条件", "IP 版本", "局域网地址条件不会匹配"}},
		{"other.example", "drop", []int{2, 3, 4, 5}, []string{"命中规则 #7", "不满足取反"}},
		{"good.example:8443", model.NodeRef(7), []int{2, 3, 4, 5}, []string{"同时满足", "端口 8443"}},
		{"[2001:db8::1]:80", model.NodeRef(9), []int{2, 3, 4, 5}, nil}, // 2001:db8::/32 is public for sing-box; v6 rule... uncertain because earlier unknowns
		{"8.8.8.8", model.NodeRef(9), []int{1, 2, 3, 4, 6}, []string{"含域名条件"}},
	}
	// 2001:db8::1 is IPv6: rule 5 (ipVersion 6) matches on an IP target.
	cases[5].out, cases[5].uncertain = model.NodeRef(5), []int{1, 2, 3, 4}
	for _, c := range cases {
		r := ExplainWithRuleSets(dev, nil, nil, sets, c.target)
		if r.Outbound != c.out || !slices.Equal(r.Uncertain, c.uncertain) {
			t.Errorf("%s: out=%s uncertain=%v reason=%s", c.target, r.Outbound, r.Uncertain, r.Reason)
			continue
		}
		for _, w := range c.reason {
			if !strings.Contains(r.Reason, w) {
				t.Errorf("%s: reason %q missing %q", c.target, r.Reason, w)
			}
		}
	}
	// A gateway-only device with one known IP: source conditions decide.
	gw := model.Device{Username: "g", Enabled: true, Access: model.AccessGateway, SourceIPs: []string{"192.168.1.20"},
		DefaultOutbound: "direct", Rules: []model.Rule{
			rule(model.NodeRef(1), model.RuleMatch{SourceIPCIDR: []string{"192.168.1.0/28"}}),
			rule(model.NodeRef(2), model.RuleMatch{SourceIPIsPrivate: true}),
		}}
	if r := ExplainWithRuleSets(gw, nil, nil, nil, "x.example"); r.Outbound != model.NodeRef(2) || len(r.Uncertain) != 0 ||
		!strings.Contains(r.Reason, "来源是局域网设备") {
		t.Fatalf("gateway source %+v", r)
	}
	// Proxy device: source unknown.
	px := gw
	px.Access, px.SourceIPs = model.AccessSOCKS5, nil
	if r := ExplainWithRuleSets(px, nil, nil, nil, "x.example"); r.Outbound != "direct" || !slices.Equal(r.Uncertain, []int{0, 1}) ||
		!strings.Contains(r.Reason, "取决于是哪台设备") {
		t.Fatalf("proxy source %+v", r)
	}
}

func manyDomains(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("d%d.example", i)
	}
	return out
}
