package compiler

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/rulelists"
)

func catalogDevice() (model.Device, []model.Node) {
	var rules []model.Rule
	for _, c := range model.Catalog {
		out := model.OutboundRef("direct")
		switch c.Suggest {
		case "proxy", "ai":
			out = model.NodeRef(1)
		case "block":
			out = model.OutboundBlock
		}
		rules = append(rules, model.Rule{Enabled: true, Outbound: out, Note: c.Name, Match: model.RuleMatch{RuleSet: []string{c.Name}}})
	}
	rules = append(rules, model.Rule{Enabled: true, Outbound: "direct", Match: model.RuleMatch{GeoIP: []string{"cn"}}})
	node := model.Node{ID: 1, Name: "n", Protocol: "trojan", Server: "n.example.com", Port: 443, Enabled: true,
		Outbound: []byte(`{"type":"trojan","server":"n.example.com","server_port":443,"password":"x","tls":{"enabled":true,"server_name":"n.example.com"}}`)}
	return model.Device{ID: 1, Name: "d", Username: "dev-1", Password: "pass1234", Enabled: true, SourceIPs: []string{"10.0.0.9"},
		DefaultOutbound: model.NodeRef(1), Rules: rules}, []model.Node{node}
}

// The categories compile to files on this machine (nothing to download) that
// sing-box accepts, for the proxy port and 旁路由.
func TestCatalogCompiles(t *testing.T) {
	ls, err := rulelists.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dev, nodes := catalogDevice()
	out, err := Compile(Input{Settings: model.DefaultSettings(), Nodes: nodes, Devices: []model.Device{dev}, RuleListDir: ls.Dir(),
		Gateway: GatewayInput{Active: true, LANCIDRs: []string{"10.0.0.0/24"}}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS   struct{ Rules []json.RawMessage }
		Route struct {
			RuleSet []struct{ Type, Tag, Path string } `json:"rule_set"`
		}
	}
	if err := json.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Route.RuleSet) < len(model.Catalog) || len(cfg.DNS.Rules) == 0 {
		t.Fatalf("%d rule sets, %d dns rules", len(cfg.Route.RuleSet), len(cfg.DNS.Rules))
	}
	for _, rs := range cfg.Route.RuleSet {
		if rs.Type != "local" {
			t.Errorf("%s is %s", rs.Tag, rs.Type)
		}
		if _, err := os.Stat(rs.Path); err != nil {
			t.Error(err)
		}
	}
	for _, r := range cfg.DNS.Rules {
		if strings.Contains(string(r), model.CatalogIPSuffix+`"`) {
			t.Errorf("IP ranges in a DNS rule: %s", r)
		}
	}
	singboxCheckClean(t, out)
}

func TestCatalogNamesReserved(t *testing.T) {
	p := ValidateRuleSets([]model.UserRuleSet{{Name: "builtin-ai", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{Domain: []string{"a.com"}}}}})
	if len(p) != 1 || !strings.Contains(p[0], "内置规则库") {
		t.Fatalf("%v", p)
	}
	if p := ValidateMatch(model.RuleMatch{RuleSet: []string{"builtin-ai"}}, nil); len(p) != 0 {
		t.Fatalf("%v", p)
	}
}
