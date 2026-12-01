package compiler

// v0.19: the direct / block DNS mirror with dropped port / network
// conditions no longer shadows a later node rule of the same source
// (L3 / dns_gw_mirror_shadow), and 只返回 IPv4 地址 (dnsIPv4Only).

import (
	"encoding/json"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// dnsServersFor returns the servers of the top-level DNS rules mentioning s.
func dnsServersFor(doc sbConfig, s string) []string {
	var out []string
	for _, d := range doc.DNS.Rules {
		js, _ := json.Marshal(d)
		if strings.Contains(string(js), `"`+s+`"`) {
			out = append(out, d.Server)
		}
	}
	return out
}

func TestGatewayDNSMirrorLossyDirectNoShadow(t *testing.T) {
	cases := []struct {
		name  string
		rules []model.Rule
		dom   string
		want  []string
	}{
		{"same domain, port dropped", []model.Rule{
			rule("direct", model.RuleMatch{Domain: []string{"google.com"}, Port: []int{443}}),
			rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"google.com"}}),
		}, "google.com", []string{"dns-via-node-3"}},
		{"suffix covers a later domain, network dropped", []model.Rule{
			rule("block", model.RuleMatch{DomainSuffix: []string{"google.com"}, Network: "udp"}),
			rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"www.google.com"}}),
		}, "google.com", nil},
		{"same geosite, port range dropped", []model.Rule{
			rule("direct", model.RuleMatch{Geosite: []string{"google"}, PortRange: []string{"8000:9000"}}),
			rule(model.NodeRef(3), model.RuleMatch{Geosite: []string{"google"}}),
		}, "geosite-google", []string{"dns-via-node-3"}},
		// unrelated domains: the v0.8 output is kept
		{"no overlap keeps the mirror", []model.Rule{
			rule("direct", model.RuleMatch{Domain: []string{"a.example"}, Port: []int{443}}),
			rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"b.example"}}),
		}, "a.example", []string{"dns-direct"}},
		// without dropped conditions the mirror is exact and stays
		{"exact direct mirror stays", []model.Rule{
			rule("direct", model.RuleMatch{Domain: []string{"google.com"}}),
			rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"google.com"}}),
		}, "google.com", []string{"dns-direct", "dns-via-node-3"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := gwInput()
			tv := len(in.Devices) - 3
			in.Devices[tv].Rules = c.rules
			doc, out := compileDoc(t, in)
			gwSingboxCheck(t, out)
			got := dnsServersFor(doc, c.dom)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("%s resolved by %v, want %v\n%+v", c.dom, got, c.want, doc.DNS.Rules)
			}
		})
	}
}

// Another source's node rule does not affect this source's mirror.
func TestGatewayDNSMirrorLossyOtherSource(t *testing.T) {
	in := gwInput()
	tv := len(in.Devices) - 3
	in.Devices[tv].Rules = []model.Rule{rule("direct", model.RuleMatch{Domain: []string{"google.com"}, Port: []int{443}})}
	in.Devices = append(in.Devices, model.Device{ID: 13, Name: "pc", Username: "pc", Password: "pw-pc", Access: model.AccessGateway,
		DefaultOutbound: "direct", Enabled: true, SourceIPs: []string{"192.168.1.20"},
		Rules: []model.Rule{rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"google.com"}})}})
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	if got := dnsServersFor(doc, "google.com"); strings.Join(got, ",") != "dns-direct,dns-via-node-3" {
		t.Fatalf("got %v", got)
	}
}

func TestDNSDomainsOverlap(t *testing.T) {
	it := func(r sbDNSRule) dnsItems { return domainItemsOf(r) }
	cases := []struct {
		a, b sbDNSRule
		want bool
	}{
		{sbDNSRule{Domain: []string{"a.com"}}, sbDNSRule{Domain: []string{"a.com"}}, true},
		{sbDNSRule{Domain: []string{"a.com"}}, sbDNSRule{Domain: []string{"b.com"}}, false},
		{sbDNSRule{DomainSuffix: []string{"a.com"}}, sbDNSRule{Domain: []string{"x.a.com"}}, true},
		{sbDNSRule{Domain: []string{"x.a.com"}}, sbDNSRule{DomainSuffix: []string{"a.com"}}, true},
		{sbDNSRule{DomainSuffix: []string{"a.com"}}, sbDNSRule{DomainSuffix: []string{"ba.com"}}, false},
		{sbDNSRule{DomainKeyword: []string{"x"}}, sbDNSRule{DomainSuffix: []string{"a.com"}}, true},
		{sbDNSRule{Domain: []string{"a.com"}}, sbDNSRule{DomainRegex: []string{"^b"}}, true},
		{sbDNSRule{RuleSet: []string{"geosite-cn"}}, sbDNSRule{RuleSet: []string{"geosite-cn"}}, true},
		{sbDNSRule{RuleSet: []string{"geosite-cn"}}, sbDNSRule{RuleSet: []string{"geosite-google"}}, false},
		{sbDNSRule{Domain: []string{"a.com"}}, sbDNSRule{Type: "logical", Rules: []sbDNSRule{{Domain: []string{"b.com"}, Invert: true}}}, true},
		{sbDNSRule{Domain: []string{"a.com"}}, sbDNSRule{SourceIPCIDR: []string{"10.0.0.0/8"}}, false},
	}
	for i, c := range cases {
		if got := dnsDomainsOverlap(it(c.a), it(c.b)); got != c.want {
			t.Errorf("#%d: got %v want %v", i, got, c.want)
		}
	}
}

func TestGatewayDNSIPv4Only(t *testing.T) {
	for _, on := range []bool{false, true} {
		in := gwInput()
		in.Settings.Gateway.DNSIPv4Only = on
		doc, out := compileDoc(t, in)
		gwSingboxCheck(t, out)
		first := doc.DNS.Rules[0]
		is := first.Action == "predefined" && first.Rcode == "NOERROR" && len(first.QueryType) == 1 && first.QueryType[0] == "AAAA" &&
			len(first.Inbound) == 1 && first.Inbound[0] == tunTag && first.Server == ""
		if is != on {
			t.Fatalf("on=%v first dns rule %+v", on, first)
		}
		if on && strings.Count(string(out), `"predefined"`) != 1 {
			t.Fatal("one predefined rule only")
		}
	}
	// gateway inactive: no tun, no rule
	in := gwInput()
	in.Settings.Gateway.DNSIPv4Only = true
	in.Gateway.Active = false
	_, out := compileDoc(t, in)
	if strings.Contains(string(out), `"predefined"`) {
		t.Fatal("predefined rule without the tun")
	}
}

// A lossy direct / block mirror must not shadow the source's own node
// default: "block youtube.com network udp" (QUIC block) with default
// node 3 resolves youtube.com through node 3 (its TCP traffic goes there),
// never through dns-direct.
func TestGatewayDNSMirrorLossyOwnNodeFallback(t *testing.T) {
	in := gwInput()
	tv := len(in.Devices) - 3
	in.Devices[tv].DefaultOutbound = model.NodeRef(3)
	in.Devices[tv].Rules = []model.Rule{rule("block", model.RuleMatch{DomainSuffix: []string{"youtube.com"}, Network: "udp"})}
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	if got := dnsServersFor(doc, "youtube.com"); len(got) != 0 {
		t.Fatalf("youtube.com has its own dns rules %v\n%+v", got, doc.DNS.Rules)
	}
	found := false
	for _, r := range doc.DNS.Rules {
		if strings.Join(r.SourceIPCIDR, ",") == "192.168.1.10/32,192.168.1.64/28" && len(r.DomainSuffix)+len(r.Domain) == 0 {
			if r.Server != "dns-via-node-3" {
				t.Fatalf("tv fallback dns = %+v", r)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no tv fallback dns rule\n%+v", doc.DNS.Rules)
	}
	// a direct default keeps the v0.8 mirror (local answer is consistent)
	in.Devices[tv].DefaultOutbound = "direct"
	doc, _ = compileDoc(t, in)
	if got := dnsServersFor(doc, "youtube.com"); strings.Join(got, ",") != "dns-direct" {
		t.Fatalf("direct default: youtube.com resolved by %v", got)
	}
}
