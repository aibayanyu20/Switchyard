package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"switchyard/internal/model"
)

// v0.34 本地解析.

func localDNSInput() Input {
	in := gwInput()
	in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{
		{Domain: "*.b.example.com", IPs: []string{"192.168.2.2"}},
		{Domain: "Git.Lingyu.org.cn.", IPs: []string{"10.10.10.107"}, Note: "Gitea"}, // canonicalised by the compiler
		{Domain: "*.home.example.com", IPs: []string{"192.168.1.20", "192.168.1.21"}},
		{Domain: "*.a.b.example.com", IPs: []string{"192.168.2.3"}},
		{Domain: "git.example.com", IPs: []string{"8.8.8.8"}}, // device 10 routes example.com via node 3
	}
	return in
}

func compact(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLocalDNSRulesJSON(t *testing.T) {
	got := localDNSRules([]model.LocalDNSRecord{
		{Domain: "*.home.example.com", IPs: []string{"192.168.1.20"}},
		{Domain: "git.example.com", IPs: []string{"10.10.10.107"}},
	}, tunTag)
	want := `[` +
		`{"inbound":["in-tun"],"domain":["git.example.com"],"query_type":["A"],"action":"predefined","rcode":"NOERROR","answer":["*. 120 IN A 10.10.10.107"]},` +
		`{"inbound":["in-tun"],"domain":["git.example.com"],"query_type":["AAAA","HTTPS","SVCB"],"action":"predefined","rcode":"NOERROR"},` +
		`{"inbound":["in-tun"],"domain_suffix":[".home.example.com"],"query_type":["A"],"action":"predefined","rcode":"NOERROR","answer":["*. 120 IN A 192.168.1.20"]},` +
		`{"inbound":["in-tun"],"domain_suffix":[".home.example.com"],"query_type":["AAAA","HTTPS","SVCB"],"action":"predefined","rcode":"NOERROR"}` +
		`]`
	if s := compact(t, got); s != want {
		t.Fatalf("rules\n got %s\nwant %s", s, want)
	}
	if localDNSRules(nil, tunTag) != nil {
		t.Fatal("no records → no rules")
	}
}

func TestLocalDNSGatewayActive(t *testing.T) {
	in := localDNSInput()
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	r := doc.DNS.Rules
	if len(r) < 10 {
		t.Fatalf("dns rules: %s", compact(t, r))
	}
	type exp struct {
		domain, suffix string
		answer         []string
	}
	// exact names first (stored order), then wildcards, longest suffix first
	want := []exp{
		{"git.lingyu.org.cn", "", []string{"*. 120 IN A 10.10.10.107"}},
		{"git.example.com", "", []string{"*. 120 IN A 8.8.8.8"}},
		{"", ".a.b.example.com", []string{"*. 120 IN A 192.168.2.3"}},
		{"", ".b.example.com", []string{"*. 120 IN A 192.168.2.2"}}, // same length: by name
		{"", ".home.example.com", []string{"*. 120 IN A 192.168.1.20", "*. 120 IN A 192.168.1.21"}},
	}
	for i, w := range want {
		a, e := r[2*i], r[2*i+1]
		for _, x := range []sbDNSRule{a, e} {
			if !slices.Equal(x.Inbound, []string{tunTag}) || x.Action != "predefined" || x.Rcode != "NOERROR" || x.Server != "" ||
				len(x.SourceIPCIDR) > 0 || len(x.SourceMACAddress) > 0 {
				t.Fatalf("rule %s", compact(t, x))
			}
			if w.domain != "" && (!slices.Equal(x.Domain, []string{w.domain}) || x.DomainSuffix != nil) ||
				w.suffix != "" && (!slices.Equal(x.DomainSuffix, []string{w.suffix}) || x.Domain != nil) {
				t.Fatalf("#%d match %s", i, compact(t, x))
			}
		}
		if !slices.Equal(a.QueryType, []string{"A"}) || !slices.Equal(a.Answer, w.answer) {
			t.Fatalf("#%d A rule %s", i, compact(t, a))
		}
		if !slices.Equal(e.QueryType, []string{"AAAA", "HTTPS", "SVCB"}) || e.Answer != nil {
			t.Fatalf("#%d empty rule %s", i, compact(t, e))
		}
	}
	// The device's example.com → node 3 mirror (which covers git.example.com)
	// comes after every local rule.
	via := slices.IndexFunc(r, func(x sbDNSRule) bool { return strings.HasPrefix(x.Server, "dns-via-") })
	if via < 2*len(want) {
		t.Fatalf("first dns-via rule at %d: %s", via, compact(t, r))
	}
	if n := strings.Count(string(out), `"predefined"`); n != 2*len(want) {
		t.Fatalf("%d predefined rules", n)
	}
	// Never scoped to the proxy inbound, never unscoped.
	for _, x := range r {
		if x.Action == "predefined" && !slices.Equal(x.Inbound, []string{tunTag}) {
			t.Fatalf("predefined rule scoped to %v", x.Inbound)
		}
		if slices.Contains(x.Inbound, inboundTag) {
			t.Fatalf("dns rule for %s: %s", inboundTag, compact(t, x))
		}
	}
	if !slices.ContainsFunc(doc.Inbounds, func(ib sbInbound) bool { return ib.Tag == inboundTag }) {
		t.Fatal("test input has no proxy inbound")
	}
	// v0.34 final decision: no route rule for the record IPs.
	if bytes.Contains(out, []byte("10.10.10.107/32")) || bytes.Contains(out, []byte(`"192.168.1.20/32"`)) {
		t.Fatal("route rule for a record IP")
	}

	// dnsIpv4Only: local rules first, then the AAAA rule.
	in.Settings.Gateway.DNSIPv4Only = true
	doc, out = compileDoc(t, in)
	gwSingboxCheck(t, out)
	n := 2 * len(want)
	if x := doc.DNS.Rules[n]; !slices.Equal(x.QueryType, []string{"AAAA"}) || x.Domain != nil || x.DomainSuffix != nil || x.Action != "predefined" {
		t.Fatalf("rule %d = %s", n, compact(t, x))
	}
	if doc.DNS.Rules[n-1].Answer != nil || doc.DNS.Rules[0].Answer == nil {
		t.Fatal("local rules not first")
	}
	if c := strings.Count(string(out), `"predefined"`); c != n+1 {
		t.Fatalf("%d predefined rules", c)
	}
}

func TestLocalDNSFallbackAndInactive(t *testing.T) {
	in := localDNSInput()
	in.Gateway = GatewayInput{DNSFallback: "192.168.1.5"}
	doc, out := compileDoc(t, in)
	singboxCheck(t, out)
	if len(doc.DNS.Rules) != 10 {
		t.Fatalf("fallback dns rules: %s", compact(t, doc.DNS.Rules))
	}
	for _, x := range doc.DNS.Rules {
		if !slices.Equal(x.Inbound, []string{GatewayDNSFallbackTag}) || x.Action != "predefined" {
			t.Fatalf("fallback rule %s", compact(t, x))
		}
	}
	if bytes.Contains(out, []byte("10.10.10.107/32")) {
		t.Fatal("route rule in fallback mode")
	}

	// Gateway off, no fallback: nothing, and stored records are not
	// re-validated (they are not used).
	in = localDNSInput()
	in.Gateway = GatewayInput{}
	in.Settings.Gateway.LocalDNS = append(in.Settings.Gateway.LocalDNS, model.LocalDNSRecord{Domain: "bad name", IPs: []string{"x"}})
	_, out = compileDoc(t, in)
	if bytes.Contains(out, []byte(`"answer"`)) || bytes.Contains(out, []byte(`"predefined"`)) {
		t.Fatal("local DNS rules without the gateway")
	}
}

func TestLocalDNSValidation(t *testing.T) {
	bad := func() Input {
		in := gwInput()
		in.Settings.Gateway.LocalDNS = []model.LocalDNSRecord{
			{Domain: "nas.local", IPs: []string{"10.0.0.1"}},
			{Domain: "x.lan", IPs: []string{"fd00::1"}},
			{Domain: "nas.home", IPs: []string{"10.0.0.2", "fd00::2"}},
		}
		return in
	}
	// The tun config reports every problem (apply then falls back).
	in := bad()
	in.Gateway = GatewayInput{Active: true, LANCIDRs: []string{"192.168.1.0/24"}}
	_, err := Compile(in)
	var ve *ValidationError
	if !errors.As(err, &ve) || !slices.Contains(ve.Problems, "旁路由: 本地解析「nas.local」：.local 结尾的域名苹果设备不会来这里查，换成 .home 或 .lan") ||
		!slices.Contains(ve.Problems, "旁路由: 本地解析「x.lan」：暂时只支持 IPv4 地址（例如 192.168.1.10）") ||
		!slices.Contains(ve.Problems, "旁路由: 本地解析「nas.home」：暂时只支持 IPv4 地址（例如 192.168.1.10）") {
		t.Fatalf("active: err = %v", err)
	}
	// The DNS fallback config is the fallback itself: stored records that
	// do not validate (a newer version's backup) must not fail it. Only the
	// usable part is emitted.
	in = bad()
	in.Gateway = GatewayInput{DNSFallback: "192.168.1.5"}
	doc, out := compileDoc(t, in)
	singboxCheck(t, out)
	if len(doc.DNS.Rules) != 2 || !slices.Equal(doc.DNS.Rules[0].Domain, []string{"nas.home"}) ||
		!slices.Equal(doc.DNS.Rules[0].Answer, []string{"*. 120 IN A 10.0.0.2"}) || !slices.Equal(doc.DNS.Rules[1].Domain, []string{"nas.home"}) {
		t.Fatalf("fallback dns rules: %s", compact(t, doc.DNS.Rules))
	}
}

// TestLocalDNSSingBoxRuntime runs sing-box with the emitted rules and checks
// the answers on the wire, pinning the "*." owner rewrite (owner = question
// name, case kept) and the domain_suffix leading-dot semantics to the
// installed sing-box version. Skipped without sing-box.
func TestLocalDNSSingBoxRuntime(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		if _, e := os.Stat("/opt/homebrew/bin/sing-box"); e != nil {
			t.Skip("sing-box not installed")
		}
		bin = "/opt/homebrew/bin/sing-box"
	}
	recs, problems := model.NormalizeLocalDNS([]model.LocalDNSRecord{
		{Domain: "git.lingyu.org.cn", IPs: []string{"10.10.10.107"}},
		{Domain: "*.home.example.com", IPs: []string{"192.168.1.20", "192.168.1.21"}},
		{Domain: "*.b.example.com", IPs: []string{"192.168.2.2"}},
		{Domain: "*.a.b.example.com", IPs: []string{"192.168.2.3"}},
	})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	const tag = "in-dns-test"
	port := freeUDPPort(t)
	dead := freeUDPPort(t) // upstream: nothing listens, so non-local names fail
	cfg := map[string]any{
		"log": map[string]any{"level": "warn"},
		"dns": map[string]any{
			"servers": []map[string]any{{"type": "udp", "tag": dnsDirectTag, "server": "127.0.0.1", "server_port": dead}},
			"rules":   localDNSRules(recs, tag),
			"final":   dnsDirectTag,
		},
		"inbounds":  []map[string]any{{"type": "direct", "tag": tag, "listen": "127.0.0.1", "listen_port": port}},
		"outbounds": []map[string]any{{"type": "direct", "tag": "direct"}},
		"route":     map[string]any{"rules": []map[string]any{{"inbound": []string{tag}, "action": "hijack-dns"}}},
	}
	raw, _ := json.MarshalIndent(cfg, "", "  ")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	cmd := exec.Command(bin, "run", "-c", p, "-D", dir)
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	// Wait for the listener.
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := dnsQuery(addr, "git.lingyu.org.cn.", dnsmessage.TypeA); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sing-box did not answer\n%s", logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}

	answered := []struct {
		name string
		ip   string
	}{
		{"GIT.Lingyu.org.cn.", "10.10.10.107"},
		{"git.lingyu.org.cn.", "10.10.10.107"},
		{"a.B.Home.example.com.", "192.168.1.20"},
		{"x.y.home.example.com.", "192.168.1.20"},
		{"z.A.b.example.com.", "192.168.2.3"}, // longer suffix first
		{"z.b.example.com.", "192.168.2.2"},
	}
	for _, c := range answered {
		m, err := dnsQuery(addr, c.name, dnsmessage.TypeA)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) == 0 {
			t.Fatalf("%s: rcode %v answers %v", c.name, m.RCode, m.Answers)
		}
		a := m.Answers[0]
		ar, ok := a.Body.(*dnsmessage.AResource)
		if !ok || a.Header.Name.String() != c.name || netip.AddrFrom4(ar.A).String() != c.ip || a.Header.TTL != localDNSTTL {
			t.Fatalf("%s: answer %s %d %v", c.name, a.Header.Name, a.Header.TTL, a.Body)
		}
	}
	if m, _ := dnsQuery(addr, "a.home.example.com.", dnsmessage.TypeA); len(m.Answers) != 2 {
		t.Fatalf("both IPs: %v", m.Answers)
	}
	for _, qt := range []dnsmessage.Type{dnsmessage.TypeAAAA, dnsmessage.Type(65), dnsmessage.Type(64)} {
		for _, name := range []string{"Git.lingyu.org.cn.", "a.home.example.com."} {
			m, err := dnsQuery(addr, name, qt)
			if err != nil || m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
				t.Fatalf("%s %v: %v rcode %v answers %v", name, qt, err, m.RCode, m.Answers)
			}
		}
	}
	// Not local: the apex of a wildcard, a subdomain of an exact name, other
	// query types → upstream (unreachable here, so no answer).
	for _, q := range []struct {
		name string
		qt   dnsmessage.Type
	}{
		{"home.example.com.", dnsmessage.TypeA},
		{"x.git.lingyu.org.cn.", dnsmessage.TypeA},
		{"git.lingyu.org.cn.", dnsmessage.TypeMX},
		{"other.example.com.", dnsmessage.TypeA},
	} {
		if m, err := dnsQueryWithin(addr, q.name, q.qt, 700*time.Millisecond); err == nil && m.RCode == dnsmessage.RCodeSuccess && len(m.Answers) > 0 {
			t.Fatalf("%s %v answered locally: %v", q.name, q.qt, m.Answers)
		}
	}
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

// dnsQuery sends one UDP query and parses the reply.
func dnsQuery(addr, name string, qt dnsmessage.Type) (dnsmessage.Message, error) {
	return dnsQueryWithin(addr, name, qt, 3*time.Second)
}

func dnsQueryWithin(addr, name string, qt dnsmessage.Type, d time.Duration) (dnsmessage.Message, error) {
	var m dnsmessage.Message
	n, err := dnsmessage.NewName(name)
	if err != nil {
		return m, err
	}
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 0x5359, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: n, Type: qt, Class: dnsmessage.ClassINET}}}
	pkt, err := q.Pack()
	if err != nil {
		return m, err
	}
	c, err := net.Dial("udp", addr)
	if err != nil {
		return m, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(d))
	if _, err := c.Write(pkt); err != nil {
		return m, err
	}
	buf := make([]byte, 4096)
	k, err := c.Read(buf)
	if err != nil {
		return m, err
	}
	err = m.Unpack(buf[:k])
	return m, err
}
