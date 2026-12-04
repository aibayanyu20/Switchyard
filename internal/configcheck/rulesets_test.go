package configcheck

import (
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

// User rule sets in 旁路由 DNS: one sing-box downloads itself may hold IP
// ranges, and one with only IP ranges is like geoip.
func TestGatewayRuleSetChecks(t *testing.T) {
	mine := model.RuleMatch{RuleSet: []string{"mine"}}
	remote := []model.UserRuleSet{{Name: "mine", Label: "我的", Kind: "remote", URL: "https://example.com/x.srs"}}
	gw := func(def model.OutboundRef, sets []model.UserRuleSet, rules ...model.Rule) func(*testing.T, *Input) {
		return func(t *testing.T, in *Input) {
			in.Settings.RuleSets = sets
			in.Devices[0] = gwDevice(1, def, rules...)
			*in = withGateway(t, *in)
			in.IPOnlySets = compiler.IPOnlyRuleSets(compiler.Input{Settings: in.Settings})
		}
	}
	inline := func(m model.RuleMatch) []model.UserRuleSet {
		return []model.UserRuleSet{{Name: "mine", Kind: "inline", Rules: []model.RuleMatch{m}}}
	}
	mixed := inline(model.RuleMatch{Domain: []string{"a.com"}, IPCIDR: []string{"203.0.113.0/24"}})
	runCases(t, []tcase{
		{"remote set in front of a node", gw(model.NodeRef(1), remote, rule(9, model.OutboundDirect, mine)), KindGWRemoteSet, Warn, 1},
		{"remote set, all direct", gw(model.OutboundDirect, remote, rule(9, model.OutboundDirect, mine)), KindGWRemoteSet, "", 0},
		{"remote set to a node", gw(model.NodeRef(1), remote, rule(9, model.NodeRef(2), mine)), KindGWRemoteSet, "", 0},
		{"inline set", gw(model.NodeRef(1), mixed, rule(9, model.OutboundDirect, mine)), KindGWRemoteSet, "", 0},
		{"remote set on disk", func(t *testing.T, in *Input) {
			gw(model.NodeRef(1), remote, rule(9, model.OutboundDirect, mine))(t, in)
			cfg, err := compiler.Compile(compiler.Input{Settings: in.Settings, Nodes: in.Nodes, Devices: in.Devices, ClashAPIListen: "127.0.0.1:9090",
				Gateway: compiler.GatewayInput{Active: true, LANCIDRs: in.Gateway.LANCIDRs},
				RuleSetFile: func(string, string, string) (compiler.RuleSetFile, bool) {
					return compiler.RuleSetFile{Path: "/x.json", IPPath: "/x.ip.json"}, true
				}})
			if err != nil {
				t.Fatal(err)
			}
			in.GatewayConfig = cfg
		}, KindGWRemoteSet, "", 0},
		{"ip-only set to a node", gw(model.OutboundDirect, inline(model.RuleMatch{IPCIDR: []string{"203.0.113.0/24"}}), rule(9, model.NodeRef(2), mine)), KindGWIPOnlyNode, Warn, 1},
		{"set with a domain to a node", gw(model.OutboundDirect, mixed, rule(9, model.NodeRef(2), mine)), KindGWIPOnlyNode, "", 0},
	})
}
