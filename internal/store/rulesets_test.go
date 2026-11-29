package store

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestRuleSetRefs(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	n := mkNode(t, s, "hk", "")
	ref := model.RuleMatch{RuleSet: []string{"mine"}}
	nested := model.RuleMatch{Invert: true, Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{
		{Domain: []string{"a"}}, {Logical: &model.LogicalMatch{Mode: "and", Rules: []model.RuleMatch{{RuleSet: []string{"other", "mine"}}}}}}}}
	mkDevice(t, s, "pc", "pc-01", "direct",
		model.Rule{Enabled: true, Outbound: "direct", Match: model.RuleMatch{Domain: []string{"x"}}},
		model.Rule{Enabled: false, Outbound: "drop", Match: ref})
	mkDevice(t, s, "tv", "tv-01", "direct", model.Rule{Enabled: true, Outbound: "direct", Match: model.RuleMatch{RuleSet: []string{"mine2"}}})
	if _, err := s.SetNodeRules(ctx, n.ID, []model.Rule{{Enabled: true, Outbound: "block", Match: nested}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGlobalRules(ctx, []model.Rule{
		{Enabled: true, Outbound: "direct", Match: model.RuleMatch{Domain: []string{"mine"}}}, // not a rule-set ref
		{Enabled: true, Outbound: "direct", Match: ref},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.RuleSetRefs(ctx, "mine")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "|") != "设备 pc 的规则 #2|节点 hk 的规则 #1|全局规则 #2" {
		t.Fatalf("refs %q", got)
	}
	if got, _ := s.RuleSetRefs(ctx, "none"); len(got) != 0 {
		t.Fatalf("none %q", got)
	}
	// Nested logical / drop round-trip through all three layers.
	d, _ := s.GetDevice(ctx, 1)
	if d.Rules[1].Outbound != model.OutboundDrop || d.Rules[1].Match.RuleSet[0] != "mine" {
		t.Fatalf("device %+v", d.Rules)
	}
	nn, _ := s.GetNode(ctx, n.ID)
	if nn.Rules[0].Match.Logical == nil || !nn.Rules[0].Match.Invert || nn.Rules[0].Match.Logical.Rules[1].Logical.Rules[0].RuleSet[1] != "mine" {
		t.Fatalf("node %+v", nn.Rules)
	}
	// Rule sets live in settings; their detours are canonicalised.
	st, _ := s.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "mine", Kind: "remote", URL: "https://x/y.srs", Detour: model.OutboundRef("node:0" + strconv.FormatInt(n.ID, 10))}}
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	st, _ = s.GetSettings(ctx)
	if len(st.RuleSets) != 1 || st.RuleSets[0].Detour != model.NodeRef(n.ID) {
		t.Fatalf("settings %+v", st.RuleSets)
	}
	// A node used as a rule-set download route cannot be deleted.
	if err := s.DeleteNode(ctx, n.ID); err == nil {
		t.Fatal("node delete allowed")
	}
}
