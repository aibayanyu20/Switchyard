package configcheck

// v0.19 review regressions: D-GW2 only for lossy mirrors, D-GW1 / ip_only
// grading not done on the global subject (no default of its own), D-SUB
// for IP conditions rendered as logical rules, external IP-only lines.

import (
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
)

// An exact mirror (no port / network) sends locally only what routing
// sends direct anyway: no DNS leak finding next to the shadowed warning.
func TestGWMirrorShadowExactMirrorNoLeak(t *testing.T) {
	in := cleanInput()
	in.Devices[0] = gwDevice(1, model.NodeRef(1),
		rule(9, model.OutboundDirect, model.RuleMatch{DomainSuffix: []string{"google.com"}}),
		rule(10, model.NodeRef(2), model.RuleMatch{Domain: []string{"www.google.com"}}))
	in = withGateway(t, in)
	fs := Run(in)
	if got := byKind(fs, KindGWMirrorShadow); len(got) != 0 {
		t.Fatalf("false dns leak: %+v", got)
	}
	if got := byKind(fs, rulecheck.KindShadowed); len(got) != 1 || got[0].Severity != Warn {
		t.Fatalf("shadowed: %+v", got)
	}
	g, _ := Graph(in, GraphDevice, 1)
	for _, r := range g.Rules {
		if r.DNS != nil && r.DNS.Leak {
			t.Fatalf("row %d leak %+v", r.N, r.DNS)
		}
	}
	// a compiled shadow with no lossy local rule to explain it is not
	// reported either (the old unmapped fallback)
	in.GatewayConfig = []byte(`{"dns":{"rules":[
		{"inbound":["in-tun"],"source_ip_cidr":["192.168.1.1/32"],"domain_suffix":["google.com"],"action":"route","server":"dns-direct"},
		{"inbound":["in-tun"],"source_ip_cidr":["192.168.1.1/32"],"domain":["www.google.com"],"action":"route","server":"dns-via-node-2"}]}}`)
	if got := byKind(Run(in), KindGWMirrorShadow); len(got) != 0 {
		t.Fatalf("unmapped exact shadow reported: %+v", got)
	}
}

// D-GW1 is reported with the real fallback of the unknown devices /
// gateway devices, never on the global subject (which has none).
func TestGWIPOnlyNotOnGlobalSubject(t *testing.T) {
	in := cleanInput()
	in.Settings.Gateway.UnknownPolicy = model.UnknownAllow
	in.Settings.Gateway.UnknownOutbound = model.NodeRef(1)
	in.Devices = []model.Device{gwDevice(1, model.NodeRef(1))}
	in.GlobalRules = append(in.GlobalRules, rule(22, model.NodeRef(2), model.RuleMatch{IPCIDR: []string{"91.108.4.0/22"}}))
	in = withGateway(t, in)
	if got := byKind(Run(in), KindGWIPOnlyNode); len(got) != 0 {
		t.Fatalf("every fallback is a node: %+v", got)
	}
	if got := byKind(ForGlobal(in), KindGWIPOnlyNode); len(got) != 0 {
		t.Fatalf("global page: %+v", got)
	}
	// a direct unknown fallback: reported once, for the unknown devices
	in.Settings.Gateway.UnknownOutbound = model.OutboundDirect
	in = withGateway(t, in)
	got := byKind(Run(in), KindGWIPOnlyNode)
	if len(got) != 1 || got[0].Scope.Type != ScopeUnknown {
		t.Fatalf("unknown direct: %+v", got)
	}
}

// ip_only_proxy is graded with a real default: a geoip cn → 直连 global
// rule is a note for a device whose default is 直连.
func TestIPOnlyProxyGlobalGradedByDevice(t *testing.T) {
	in := cleanInput()
	in.Devices = []model.Device{proxyDevice(1, model.OutboundDirect)}
	in.GlobalRules = append(in.GlobalRules, rule(22, model.OutboundDirect, model.RuleMatch{GeoIP: []string{"cn"}}))
	in.Profiles = nil
	if s := serious(Run(in)); len(s) != 0 {
		t.Fatalf("phantom warning: %+v", s)
	}
	for _, f := range byKind(Run(in), rulecheck.KindIPOnlyProxy) {
		if f.Scope.Type == ScopeGlobal {
			t.Fatalf("graded on the global subject: %+v", f)
		}
	}
	// a second device with a node default: the warning is real there and
	// wins the dedupe
	in.Devices = append(in.Devices, proxyDevice(2, model.NodeRef(1)))
	got := byKind(Run(in), rulecheck.KindIPOnlyProxy)
	if len(got) != 1 || got[0].Severity != Warn || got[0].Scope.ID != 2 {
		t.Fatalf("node default: %+v", got)
	}
}

// IP conditions that render as AND / NOT lose no-resolve in Clash /
// Shadowrocket.
func TestSubGeoIPLogicalForms(t *testing.T) {
	cases := []struct {
		name string
		m    model.RuleMatch
		want string
	}{
		{"geoip + port", model.RuleMatch{GeoIP: []string{"cn"}, Port: []int{443}}, Warn},
		{"inverted geoip", model.RuleMatch{GeoIP: []string{"cn"}, Invert: true}, Warn},
		{"ip-cidr + network", model.RuleMatch{IPCIDR: []string{"1.0.0.0/8"}, Network: "udp"}, Warn},
		{"private + source", model.RuleMatch{IPIsPrivate: true, SourceIPCIDR: []string{"10.0.0.0/8"}}, Warn},
		{"plain geoip", model.RuleMatch{GeoIP: []string{"cn"}}, ""},
		{"plain ip-cidr", model.RuleMatch{IPCIDR: []string{"1.0.0.0/8"}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := cleanInput()
			in.Profiles = []Profile{profile(model.RuleProfile{ID: 2, Name: "p", GeoIPNoResolve: true, FinalTarget: "proxy",
				Rules: []model.ProfileRule{{ID: 1, Enabled: true, Match: c.m, Target: "direct"}}})}
			got := byKind(Run(in), KindSubGeoIPResolve)
			if c.want == "" {
				if len(got) != 0 {
					t.Fatalf("want nothing, got %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Severity != c.want {
				t.Fatalf("want %s, got %+v", c.want, got)
			}
			if strings.Contains(got[0].Detail, "Quantumult") {
				t.Fatalf("Quantumult X has no combined rules: %s", got[0].Detail)
			}
		})
	}
}

// External IP-only lines are a note with a fix that fits provider rules.
func TestDescribeExternalIPOnly(t *testing.T) {
	f := rulecheck.Finding{Kind: rulecheck.KindIPOnlyProxy, Rule: rulecheck.Ref{Effective: 1, Layer: string(model.LayerExternal), Label: "x", Out: "node:2"},
		Items: []string{"geoip:cn"}, Next: "direct"}
	e := []rulecheck.Entry{{Ref: f.Rule, Match: model.RuleMatch{GeoIP: []string{"cn"}}}}
	if d := Describe(f, e, func(s string) string { return s }); d.Severity != Info || d.Fix == "" {
		t.Fatalf("%+v", d)
	}
}

// mirrorShadows limited to some scopes skips the others.
func TestMirrorShadowsKeys(t *testing.T) {
	cfg := []byte(`{"dns":{"rules":[
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.1/32"],"domain_suffix":["google.com"],"server":"dns-direct"},
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.1/32"],"domain":["www.google.com"],"server":"dns-via-node-1"},
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.2/32"],"domain_suffix":["a.com"],"server":"dns-direct"},
		{"inbound":["in-tun"],"source_ip_cidr":["10.0.0.2/32"],"domain":["a.com"],"server":"dns-via-node-1"}]}}`)
	if got := MirrorShadows(cfg, nil); len(got) != 2 {
		t.Fatalf("all: %v", got)
	}
	if got := mirrorShadows(cfg, nil, []string{"ip:10.0.0.2/32"}); len(got) != 1 || len(got["ip:10.0.0.2/32"]) != 1 {
		t.Fatalf("keys: %v", got)
	}
}

// A group filled by name only lists the nodes the rendered group adds.
func TestGraphGroupInclude(t *testing.T) {
	in := cleanInput()
	in.Nodes[0].ExtSubID, in.Nodes[0].ExtSubName = i64(5), "机场"
	in.Nodes[0].Name = "香港 01"
	in.Nodes[1].ExtSubID, in.Nodes[1].ExtSubName = i64(5), "机场"
	in.Nodes = append(in.Nodes, node(3, "香港 IPLC"))
	in.Nodes[2].ExtSubID = i64(5)
	in.Profiles = []Profile{profile(model.RuleProfile{ID: 2, Name: "p", FinalTarget: "group:1",
		Groups: []model.ProfileGroup{{ID: 1, Name: "HK", Kind: model.GroupKindURLTest, Include: []string{"香港"}, Exclude: []string{"iplc"}}}})}
	g, ok := Graph(in, GraphProfile, 2)
	if !ok {
		t.Fatal("no graph")
	}
	if last := g.Rules[len(g.Rules)-1]; last.Label != "兜底" {
		t.Fatalf("final label %q", last.Label)
	}
	for _, e := range g.Exits {
		if e.Ref == "group:1" {
			if !e.Auto || len(e.Members) != 1 || e.Members[0] != "node:1" {
				t.Fatalf("group %+v", e)
			}
			return
		}
	}
	t.Fatal("group exit missing")
}

// 额外中转: a group filled by name never lists the relay variants (nor the
// direct twins) of a server's nodes.
func TestGraphGroupIncludeSkipsTwins(t *testing.T) {
	in := cleanInput()
	in.Nodes[0].ServerID, in.Nodes[0].Name = i64(7), "家宽 · VLESS"
	in.Nodes[1].ServerID, in.Nodes[1].Name, in.Nodes[1].ViaTwin, in.Nodes[1].RelayID = i64(7), "家宽 · VLESS · 经 丽萨", true, i64(4)
	in.Profiles = []Profile{profile(model.RuleProfile{ID: 2, Name: "p", FinalTarget: "group:1",
		Groups: []model.ProfileGroup{{ID: 1, Name: "家宽", Kind: model.GroupKindURLTest, Include: []string{"家宽"}}}})}
	g, ok := Graph(in, GraphProfile, 2)
	if !ok {
		t.Fatal("no graph")
	}
	for _, e := range g.Exits {
		if e.Ref == "group:1" {
			if len(e.Members) != 1 || e.Members[0] != "node:1" {
				t.Fatalf("group %+v", e)
			}
			return
		}
	}
	t.Fatal("group exit missing")
}
