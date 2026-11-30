package compiler

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func simResolver(calls *int) SetResolver {
	return func(kind SetKind, name string) ([]SetRule, error) {
		if calls != nil {
			*calls++
		}
		switch string(kind) + ":" + name {
		case "geosite:cn":
			return []SetRule{
				{Match: model.RuleMatch{DomainSuffix: []string{"cn", "bilibili.com"}}},
				{Match: model.RuleMatch{DomainRegex: []string{`^cdn\d+\.qq\.com$`}}},
			}, nil
		case "geosite:netflix":
			return []SetRule{{Opaque: true}, {Match: model.RuleMatch{Domain: []string{"netflix.com"}}}}, nil
		case "geoip:cn":
			return []SetRule{{Match: model.RuleMatch{IPCIDR: []string{"1.2.0.0/16"}}}}, nil
		case "user:remote":
			return []SetRule{{Match: model.RuleMatch{DomainKeyword: []string{"corp"}}}}, nil
		}
		return nil, errors.New("下载失败")
	}
}

func TestSimulateExpandsSets(t *testing.T) {
	dev := model.Device{
		Username: "u", DefaultOutbound: model.NodeRef(9), Enabled: true,
		Rules: []model.Rule{
			/*0*/ rule("block", model.RuleMatch{Geosite: []string{"broken"}}),
			/*1*/ rule("direct", model.RuleMatch{Geosite: []string{"cn"}}),
			/*2*/ rule("direct", model.RuleMatch{GeoIP: []string{"cn"}}),
			/*3*/ rule(model.NodeRef(2), model.RuleMatch{Geosite: []string{"netflix"}}),
			/*4*/ rule(model.NodeRef(3), model.RuleMatch{RuleSet: []string{"remote"}}),
		},
	}
	sets := []model.UserRuleSet{{Name: "remote", Label: "公司", Kind: model.RuleSetRemote, URL: "https://x/y.srs"}}
	calls := 0
	sim := func(target string, opts SimulateOptions) ExplainResult {
		opts.RuleSets, opts.Sets, opts.Trace = sets, simResolver(&calls), true
		return Simulate(dev, nil, nil, opts, target)
	}

	r := sim("www.bilibili.com", SimulateOptions{})
	if r.Outbound != "direct" || r.LayerIndex != 1 || !strings.Contains(r.Reason, "geosite:cn") || !strings.Contains(r.Reason, `域名后缀 "bilibili.com"`) {
		t.Fatalf("geosite: %+v", r)
	}
	if len(r.Steps) != 2 || r.Steps[0].Verdict != "unknown" || r.Steps[1].Verdict != "yes" || r.Via != "proxy" {
		t.Fatalf("steps: %+v via %q", r.Steps, r.Via)
	}
	if len(r.RuleSetsUsed) != 2 || r.RuleSetsUsed[0].Name != "broken" || r.RuleSetsUsed[0].Error == "" || r.RuleSetsUsed[1].Rules != 2 {
		t.Fatalf("used: %+v", r.RuleSetsUsed)
	}
	if !slices_contains(r.UncertainEffective, 0) || !strings.Contains(r.Reason, "依赖 geosite") {
		t.Fatalf("broken set must stay uncertain: %+v", r)
	}

	if r := sim("cdn12.qq.com", SimulateOptions{}); r.LayerIndex != 1 {
		t.Fatalf("regex in set: %+v", r)
	}
	// opaque rule in a set: unknown unless another rule matches
	if r := sim("netflix.com", SimulateOptions{}); r.LayerIndex != 3 || r.Outbound != model.NodeRef(2) {
		t.Fatalf("netflix: %+v", r)
	}
	if r := sim("example.org", SimulateOptions{}); r.Outbound != model.NodeRef(9) || !slices_contains(r.UncertainEffective, 3) {
		t.Fatalf("opaque: %+v", r)
	}
	// geoip on an IP target
	if r := sim("1.2.3.4", SimulateOptions{}); r.LayerIndex != 2 || !strings.Contains(r.Reason, "geoip:cn") {
		t.Fatalf("geoip ip: %+v", r)
	}
	// geoip on a domain target via proxy: never matches (no DNS)
	if r := sim("shop.example.org", SimulateOptions{ResolvedIP: netip.MustParseAddr("1.2.9.9")}); r.LayerIndex == 2 || r.ResolvedIP != "" {
		t.Fatalf("proxy must ignore resolved IP: %+v", r)
	}
	// via gateway the resolved IP is matched
	if r := sim("shop.example.org", SimulateOptions{Via: "gateway", ResolvedIP: netip.MustParseAddr("1.2.9.9")}); r.LayerIndex != 2 || r.ResolvedIP != "1.2.9.9" || r.Via != "gateway" {
		t.Fatalf("gateway resolved: %+v", r)
	}
	// remote user set expanded
	if r := sim("intranet.corp.example", SimulateOptions{}); r.LayerIndex != 4 || !strings.Contains(r.Reason, "规则集「公司」") {
		t.Fatalf("remote set: %+v", r)
	}
	// each set is looked up once per evaluation, a failing one too; geoip is
	// not consulted for a domain target via proxy
	calls = 0
	dev.Rules = append(dev.Rules, rule("block", model.RuleMatch{Geosite: []string{"broken", "cn"}}))
	sim("example.org", SimulateOptions{})
	if calls != 4 { // broken, cn, netflix, remote
		t.Fatalf("resolver calls: %d", calls)
	}
}

func TestSimulateWithoutResolverMatchesExplain(t *testing.T) {
	dev := model.Device{Username: "u", DefaultOutbound: "direct", Enabled: true,
		Rules: []model.Rule{rule("block", model.RuleMatch{Geosite: []string{"cn"}}), rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"a.com"}})}}
	for _, tg := range []string{"x.a.com", "1.2.3.4", "b.com"} {
		e := Explain(dev, nil, nil, tg)
		s := Simulate(dev, nil, nil, SimulateOptions{Via: "proxy"}, tg)
		if e.Outbound != s.Outbound || e.Reason != s.Reason || e.EffectiveIndex != s.EffectiveIndex {
			t.Fatalf("%s: explain %+v simulate %+v", tg, e, s)
		}
		if e.Via != "" || e.Steps != nil || e.RuleSetsUsed != nil {
			t.Fatalf("explain grew simulate fields: %+v", e)
		}
	}
}

func TestSimulateTraceCap(t *testing.T) {
	var rules []model.Rule
	for i := 0; i < maxTraceSteps+20; i++ {
		rules = append(rules, rule("block", model.RuleMatch{Domain: []string{"nope.example"}}))
	}
	dev := model.Device{Username: "u", DefaultOutbound: "direct", Enabled: true, Rules: rules}
	r := Simulate(dev, nil, nil, SimulateOptions{Trace: true}, "x.example")
	if len(r.Steps) != maxTraceSteps || !r.StepsTruncated {
		t.Fatalf("steps %d truncated %v", len(r.Steps), r.StepsTruncated)
	}
}

func TestSimulateGatewaySourceIP(t *testing.T) {
	// a proxy device that is also gateway-identified: source IP conditions
	// are decidable only for the gateway path
	dev := model.Device{Username: "u", DefaultOutbound: "direct", Enabled: true, SourceIPs: []string{"192.168.1.9"},
		Rules: []model.Rule{rule(model.NodeRef(1), model.RuleMatch{SourceIPCIDR: []string{"192.168.1.0/24"}})}}
	if r := Simulate(dev, nil, nil, SimulateOptions{Via: "gateway"}, "x.example"); r.Outbound != model.NodeRef(1) {
		t.Fatalf("gateway: %+v", r)
	}
	if r := Simulate(dev, nil, nil, SimulateOptions{Via: "proxy"}, "x.example"); r.Outbound != "direct" || len(r.UncertainEffective) != 1 {
		t.Fatalf("proxy: %+v", r)
	}
}

func slices_contains(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// via gateway, a domain whose resolution failed leaves IP conditions
// uncertain (the client still dials some IP); Explain keeps "never match".
func TestSimulateGatewayDNSFailure(t *testing.T) {
	dev := model.Device{Username: "u", DefaultOutbound: "direct", Enabled: true, Access: model.AccessGateway, SourceIPs: []string{"192.168.1.9"},
		Rules: []model.Rule{rule(model.NodeRef(1), model.RuleMatch{IPCIDR: []string{"1.2.3.0/24"}})}}
	r := Simulate(dev, nil, nil, SimulateOptions{Via: "gateway"}, "x.example")
	if len(r.UncertainEffective) != 1 || !strings.Contains(r.Reason, "没有解析出 IP") || strings.Contains(r.Reason, "服务端不做 DNS 解析") {
		t.Fatalf("gateway dns failure: %+v", r)
	}
	e := Explain(dev, nil, nil, "x.example")
	if len(e.UncertainEffective) != 0 || !strings.Contains(e.Reason, "服务端不做 DNS 解析") {
		t.Fatalf("explain changed: %+v", e)
	}
	if r := Simulate(dev, nil, nil, SimulateOptions{Via: "gateway", ResolvedIP: netip.MustParseAddr("1.2.3.4")}, "x.example"); r.Outbound != model.NodeRef(1) || r.Why != `IP 段 "1.2.3.0/24"` {
		t.Fatalf("resolved: %+v", r)
	}
	// ip_version under a failed resolution gets the same DNS-failure note
	dev.Rules = []model.Rule{rule(model.NodeRef(1), model.RuleMatch{IPVersion: 6})}
	r = Simulate(dev, nil, nil, SimulateOptions{Via: "gateway"}, "x.example")
	if !strings.Contains(r.Reason, "没有解析出 IP") || strings.Contains(r.Reason, "服务端不做 DNS 解析") {
		t.Fatalf("ip version: %s", r.Reason)
	}
	if e := Explain(dev, nil, nil, "x.example"); e.Why != "" {
		t.Fatalf("explain grew why: %+v", e)
	}
}
