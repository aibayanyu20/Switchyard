package subscribe

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// IPv6 is not taken over by the TUN: mihomo gives the TUN a ULA and routes
// ::/0, a DIRECT dial to an AAAA address then fails after the handshake
// inside the TUN already completed and the app never falls back to IPv4.
// Nodes at an IPv6 address still work: mihomo's top-level ipv6 stays on.
func TestIPv6NotTakenOverByTUN(t *testing.T) {
	body, _, _, err := Render(testProfile(), TargetClash)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		IPv6 *bool `yaml:"ipv6"`
		DNS  struct {
			IPv6        *bool  `yaml:"ipv6"`
			FakeIPRange string `yaml:"fake-ip-range6"`
		} `yaml:"dns"`
		Tun map[string]any `yaml:"tun"`
	}
	if err := yaml.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	if c.IPv6 == nil || !*c.IPv6 || c.DNS.IPv6 == nil || *c.DNS.IPv6 {
		t.Fatalf("clash: ipv6 on (IPv6 node servers), dns.ipv6 off: %+v", c)
	}
	if c.DNS.FakeIPRange != "fdfe:dcba:9877::/64" {
		t.Fatalf("fake-ip-range6 %q", c.DNS.FakeIPRange)
	}
	if _, ok := c.Tun["enable"]; ok {
		t.Fatal("tun.enable must be left to the client")
	}
	ra, _ := c.Tun["route-address"].([]any)
	if len(ra) != 1 || ra[0] != c.DNS.FakeIPRange || len(c.Tun) != 1 {
		t.Fatalf("tun %v", c.Tun)
	}

	body, _, _, err = Render(testProfile(), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		DNS      map[string]any   `json:"dns"`
		Inbounds []map[string]any `json:"inbounds"`
		Route    map[string]any   `json:"route"`
	}
	if err := json.Unmarshal(body, &s); err != nil {
		t.Fatal(err)
	}
	if s.DNS["strategy"] != "ipv4_only" {
		t.Fatalf("sing-box dns strategy %v", s.DNS["strategy"])
	}
	// the servers of the nodes may have AAAA records only
	if dr, _ := s.Route["default_domain_resolver"].(map[string]any); dr["server"] != "dns-local" || dr["strategy"] != "prefer_ipv4" {
		t.Fatalf("default_domain_resolver %v", s.Route["default_domain_resolver"])
	}
	for _, ib := range s.Inbounds {
		if ib["type"] != "tun" {
			continue
		}
		// the TUN takes all of IPv6 (auto_route), the first rule refuses it
		addr, _ := ib["address"].([]any)
		if len(addr) != 2 || addr[0] != "172.19.0.1/30" || addr[1] != singBoxTUN6 {
			t.Fatalf("tun address %v", addr)
		}
		if ib["auto_route"] != true || ib["strict_route"] != true {
			t.Fatalf("tun %v", ib)
		}
	}
	checkSingBoxIPv6Reject(t, s.Route)

	body, _, _, err = Render(testProfile(), TargetShadowrocket)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "\nipv6 = false\n") {
		t.Fatalf("shadowrocket ipv6:\n%s", body)
	}
}

// Shadowrocket keeps IPv6 on while a node is at an IPv6 address.
func TestShadowrocketIPv6Node(t *testing.T) {
	p := testProfile()
	p.Proxies = append(p.Proxies, Proxy{Name: "v6", ServerID: 3, ServerName: "v6",
		Outbound: []byte(`{"type":"trojan","server":"2001:db8::1","server_port":443,"password":"p","tls":{"enabled":true}}`),
		Link:     "trojan://p@[2001:db8::1]:443#v6"})
	body, _, _, err := Render(p, TargetShadowrocket)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "\nipv6 = true\n") {
		t.Fatalf("shadowrocket ipv6:\n%s", body)
	}
	if !ipv6Server(Proxy{Wrapper: []byte(`{"server":"[2001:db8::2]"}`)}) || ipv6Server(Proxy{Outbound: []byte(`{"server":"1.2.3.4"}`)}) || ipv6Server(Proxy{Outbound: []byte(`{"server":"::ffff:1.2.3.4"}`)}) {
		t.Fatal("ipv6Server")
	}
}

// checkSingBoxIPv6Reject: rules[0] refuses public IPv6 from the TUN at once
// (before sniff, no_drop), DNS and private addresses excepted.
func checkSingBoxIPv6Reject(t *testing.T, route map[string]any) {
	t.Helper()
	rules, _ := route["rules"].([]any)
	if len(rules) < 3 {
		t.Fatalf("rules %v", rules)
	}
	got, _ := json.Marshal(rules[0])
	want := `{"action":"reject","mode":"and","no_drop":true,"rules":[{"inbound":["tun-in"]},{"ip_version":6},{"invert":true,"port":53},{"invert":true,"ip_is_private":true}],"type":"logical"}`
	if string(got) != want {
		t.Fatalf("rules[0] %s", got)
	}
	if r1, _ := rules[1].(map[string]any); r1["action"] != "sniff" {
		t.Fatalf("rules[1] %v", rules[1])
	}
}

// 「我的网络有 IPv6」: Clash takes all of IPv6 into the TUN, Shadowrocket
// turns IPv6 on; sing-box is the same either way.
func TestIPv6Proxy(t *testing.T) {
	off := testProfile()
	on := testProfile()
	on.IPv6Proxy = true
	type clash struct {
		IPv6 *bool `yaml:"ipv6"`
		DNS  struct {
			IPv6        *bool  `yaml:"ipv6"`
			FakeIPRange string `yaml:"fake-ip-range6"`
		} `yaml:"dns"`
		Tun     map[string]any `yaml:"tun"`
		Proxies []any          `yaml:"proxies"`
		Rules   []string       `yaml:"rules"`
	}
	render := func(p Profile, tg string) []byte {
		t.Helper()
		b, _, _, err := Render(p, tg)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var a, b clash
	if err := yaml.Unmarshal(render(off, TargetClash), &a); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(render(on, TargetClash), &b); err != nil {
		t.Fatal(err)
	}
	if a.Tun == nil || b.Tun != nil {
		t.Fatalf("tun off %v on %v", a.Tun, b.Tun)
	}
	// AAAA answers stay off: domains keep going over IPv4 (fake-ip)
	if b.IPv6 == nil || !*b.IPv6 || b.DNS.IPv6 == nil || *b.DNS.IPv6 || b.DNS.FakeIPRange != clashFakeIP6 {
		t.Fatalf("on: %+v", b)
	}
	if len(a.Proxies) != len(b.Proxies) || strings.Join(a.Rules, "\n") != strings.Join(b.Rules, "\n") {
		t.Fatal("only the tun section may differ")
	}
	if c := render(on, TargetClash); !strings.Contains(string(c), "\nproxies:") || strings.Contains(string(c), "route-address") {
		t.Fatalf("clash on:\n%s", c)
	}

	if sr := string(render(on, TargetShadowrocket)); !strings.Contains(sr, "\nipv6 = true\nprefer-ipv6 = false\n") {
		t.Fatalf("shadowrocket on:\n%s", sr)
	}
	if sr := string(render(off, TargetShadowrocket)); !strings.Contains(sr, "\nipv6 = false\n") {
		t.Fatalf("shadowrocket off:\n%s", sr)
	}

	if x, y := render(off, TargetSingBox), render(on, TargetSingBox); string(x) != string(y) {
		t.Fatal("sing-box must not depend on IPv6Proxy")
	}
	for _, tg := range []string{TargetQuanX, TargetLinks} {
		if x, y := render(off, tg), render(on, tg); string(x) != string(y) {
			t.Fatalf("%s must not depend on IPv6Proxy", tg)
		}
	}
}
