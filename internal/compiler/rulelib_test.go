package compiler

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// Every library set validates, and a device that references all of them in
// the recommended order compiles to a config sing-box accepts.
func TestRuleLibraryCompiles(t *testing.T) {
	st := model.DefaultSettings()
	var rules []model.Rule
	for i, ls := range model.RuleLibrary {
		if ls.Order != i+1 {
			t.Fatalf("%s: order %d at %d", ls.Name, ls.Order, i)
		}
		if ls.Kind != model.RuleSetInline || len(ls.Rules) == 0 || ls.Label == "" || ls.Note == "" {
			t.Fatalf("%s: incomplete %+v", ls.Name, ls.UserRuleSet)
		}
		if !strings.HasPrefix(ls.Name, "lib-") || (ls.Suggest != "direct" && ls.Suggest != "proxy" && ls.Suggest != "block") {
			t.Fatalf("%s: name/suggest %q", ls.Name, ls.Suggest)
		}
		st.RuleSets = append(st.RuleSets, ls.UserRuleSet)
		out := model.OutboundRef("direct")
		switch ls.Suggest {
		case "proxy":
			out = model.NodeRef(1)
		case "block":
			out = model.OutboundBlock
		}
		rules = append(rules, model.Rule{Enabled: true, Outbound: out, Match: model.RuleMatch{RuleSet: []string{ls.Name}}})
	}
	if v := model.RuleLibraryVersion(); v != 1 {
		t.Fatalf("version %d", v)
	}
	node := model.Node{ID: 1, Name: "n", Protocol: "trojan", Server: "n.example.com", Port: 443, Enabled: true,
		Outbound: []byte(`{"type":"trojan","server":"n.example.com","server_port":443,"password":"x","tls":{"enabled":true,"server_name":"n.example.com"}}`)}
	dev := model.Device{ID: 1, Name: "d", Username: "dev-1", Password: "pass1234", Enabled: true, DefaultOutbound: model.NodeRef(1), Rules: rules}
	out, err := Compile(Input{Settings: st, Nodes: []model.Node{node}, Devices: []model.Device{dev}})
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)

	// the library reproduces the original Clash routing for a few hosts
	for host, want := range map[string]model.OutboundRef{
		"api.openai.com":      model.NodeRef(1), // AI 专线
		"www.bilibili.com":    "direct",
		"doubleclick.net":     model.OutboundBlock,
		"www.google.com":      model.NodeRef(1),
		"developer.apple.com": model.NodeRef(1), // before apple.com 直连
		"www.apple.com":       "direct",
		"example.cn":          "direct",
		"192.168.1.5":         "direct",
		"149.154.167.50":      model.NodeRef(1), // Telegram
	} {
		r := ExplainWithRuleSets(dev, []model.Node{node}, nil, st.RuleSets, host)
		if r.Outbound != want {
			t.Errorf("%s → %s (%s), want %s", host, r.Outbound, r.Reason, want)
		}
	}
}
