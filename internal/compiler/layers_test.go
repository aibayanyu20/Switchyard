package compiler

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// layered returns a snapshot with node rules + global rules:
//
//	node 1 (default of "dev-01"): block ads.example, direct nf.example
//	node 3: direct only-node3.example (nobody defaults to node 3 except "n3dev")
//	global: node:3 for g.example, direct for nf.example (shadowed by node 1)
func layered() Input {
	in := snapshot()
	for i := range in.Nodes {
		switch in.Nodes[i].ID {
		case 1:
			in.Nodes[i].Rules = []model.Rule{
				rule("block", model.RuleMatch{DomainSuffix: []string{"ads.example"}}),
				{Enabled: false, Outbound: "block", Match: model.RuleMatch{Domain: []string{"disabled.example"}}},
				rule("direct", model.RuleMatch{DomainSuffix: []string{"nf.example"}}),
			}
		case 3:
			in.Nodes[i].Rules = []model.Rule{rule("direct", model.RuleMatch{Domain: []string{"only-node3.example"}})}
		}
	}
	in.GlobalRules = []model.Rule{
		rule(model.NodeRef(3), model.RuleMatch{DomainSuffix: []string{"g.example"}}),
		rule("block", model.RuleMatch{DomainSuffix: []string{"nf.example"}}),
		rule(model.NodeRef(4), model.RuleMatch{Domain: []string{"to-disabled-node.example"}}),
	}
	for i := range in.Devices {
		in.Devices[i].InheritNodeRules, in.Devices[i].InheritGlobalRules = true, true
	}
	return in
}

func layerRouteRules(t *testing.T, in Input) []sbRule {
	t.Helper()
	cfg, err := Compile(in)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	var doc sbConfig
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Route.Rules
}

// rulesFor returns the emitted rules carrying auth_user u, in order.
func rulesFor(rules []sbRule, u string) []sbRule {
	var out []sbRule
	for _, r := range rules {
		if slices.Contains(r.AuthUser, u) {
			out = append(out, r)
		}
	}
	return out
}

func firstSuffix(r sbRule) string {
	switch {
	case len(r.DomainSuffix) > 0:
		return r.DomainSuffix[0]
	case len(r.Domain) > 0:
		return r.Domain[0]
	}
	return ""
}

func TestLayeredOrderAndAuthUser(t *testing.T) {
	in := layered()
	rules := layerRouteRules(t, in)
	// Self-reject + sniff first, final reject last.
	if rules[0].Action != "reject" || len(rules[0].AuthUser) != 0 || rules[1].Action != "sniff" {
		t.Fatalf("head rules changed: %+v %+v", rules[0], rules[1])
	}
	if last := rules[len(rules)-1]; last.Action != "reject" || len(last.AuthUser) != 0 {
		t.Fatalf("tail rule: %+v", last)
	}
	for i, r := range rules[2 : len(rules)-1] {
		if len(r.AuthUser) != 1 {
			t.Fatalf("rule %d has %d auth_user: %+v", i+2, len(r.AuthUser), r)
		}
	}

	// dev-01 defaults to node 1: device(3) → node 1 enabled (2) → global(3) → fallback.
	got := rulesFor(rules, "dev-01")
	var keys []string
	for _, r := range got {
		keys = append(keys, firstSuffix(r)+"="+r.Action+"/"+r.Outbound)
	}
	want := []string{
		"api.example.com=route/node-3", "=reject/", "=route/direct", // device rules
		"ads.example=reject/", "nf.example=route/direct", // node 1 (disabled skipped)
		"g.example=route/node-3", "nf.example=reject/", "to-disabled-node.example=route/node-4", // global
		"=route/node-1", // fallback
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("dev-01 rules:\n got %v\nwant %v", keys, want)
	}

	// laptop defaults to direct: no node layer, but global applies.
	lap := rulesFor(rules, "laptop")
	for _, r := range lap {
		if firstSuffix(r) == "ads.example" || firstSuffix(r) == "only-node3.example" {
			t.Fatalf("laptop got node rules: %+v", r)
		}
	}
	if n := len(lap); n != 3+3+1 { // 3 enabled device rules, 3 global, fallback
		t.Fatalf("laptop rule count %d: %+v", n, lap)
	}
	// Rules of node 3 are never emitted (nobody defaults to it), even though
	// a rule outbound references node 3.
	for _, r := range rules {
		if firstSuffix(r) == "only-node3.example" {
			t.Fatalf("node 3 rules emitted: %+v", r)
		}
	}
	// Disabled device contributes nothing.
	if len(rulesFor(rules, "off")) != 0 {
		t.Fatal("disabled device emitted rules")
	}
	singboxCheck(t, mustCompile(t, in))
}

func mustCompile(t *testing.T, in Input) []byte {
	t.Helper()
	cfg, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestLayeredInheritFlagsOff(t *testing.T) {
	in := layered()
	for i := range in.Devices {
		if in.Devices[i].Username == "dev-01" {
			in.Devices[i].InheritNodeRules = false
		}
		if in.Devices[i].Username == "laptop" {
			in.Devices[i].InheritGlobalRules = false
		}
	}
	rules := layerRouteRules(t, in)
	dev := rulesFor(rules, "dev-01")
	if len(dev) != 3+3+1 {
		t.Fatalf("dev-01 with node rules off: %d rules", len(dev))
	}
	for _, r := range dev {
		if firstSuffix(r) == "ads.example" {
			t.Fatal("node rule emitted with InheritNodeRules=false")
		}
	}
	lap := rulesFor(rules, "laptop")
	if len(lap) != 3+1 {
		t.Fatalf("laptop with global off: %d rules %+v", len(lap), lap)
	}
	// Nothing inherits the global rule to node 4 any more except dev-01 and
	// blk; turning everyone off removes the disabled node 4 outbound unless
	// device rules reference it (laptop's rule #2 does).
	for i := range in.Devices {
		in.Devices[i].InheritGlobalRules = false
		in.Devices[i].InheritNodeRules = false
	}
	if n := len(layerRouteRules(t, in)); n != 2+(3+1)+(3+1)+1+1 {
		t.Fatalf("all flags off: %d rules", n)
	}
}

func TestLayeredDisabledAndMissingNodes(t *testing.T) {
	// A global rule to disabled node 4 makes node 4 emitted (like a device
	// rule would), only while someone inherits it.
	in := layered()
	in.Devices[0].Rules = nil // laptop no longer references node 4 directly
	cfg := string(mustCompile(t, in))
	if !strings.Contains(cfg, `"tag": "node-4"`) {
		t.Fatal("disabled node referenced by inherited global rule not emitted")
	}
	for i := range in.Devices {
		in.Devices[i].InheritGlobalRules = false
	}
	if strings.Contains(string(mustCompile(t, in)), `"tag": "node-4"`) {
		t.Fatal("disabled node emitted although nobody inherits the rule")
	}

	// Node rules apply even if the default node is disabled.
	in = layered()
	in.Devices[1].DefaultOutbound = model.NodeRef(5) // dev-01 → disabled node 5
	for i := range in.Nodes {
		if in.Nodes[i].ID == 5 {
			in.Nodes[i].Rules = []model.Rule{rule("block", model.RuleMatch{Domain: []string{"n5.example"}})}
		}
	}
	found := false
	for _, r := range rulesFor(layerRouteRules(t, in), "dev-01") {
		found = found || firstSuffix(r) == "n5.example"
	}
	if !found {
		t.Fatal("rules of disabled default node not emitted")
	}

	// A missing node referenced by node rules / global rules is a
	// validation error, even when nobody inherits the list.
	in = layered()
	for i := range in.Devices {
		in.Devices[i].InheritGlobalRules, in.Devices[i].InheritNodeRules = false, false
	}
	in.Nodes[0].Rules = append(in.Nodes[0].Rules, rule(model.NodeRef(99), model.RuleMatch{Domain: []string{"x.example"}}))
	in.GlobalRules = append(in.GlobalRules, rule("direct", model.RuleMatch{IPCIDR: []string{"bad"}}))
	in.GlobalRules = append(in.GlobalRules, model.Rule{Enabled: false, Outbound: model.NodeRef(98), Match: model.RuleMatch{Domain: []string{"skip.example"}}})
	_, err := Compile(in)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	joined := strings.Join(ve.Problems, "\n")
	for _, want := range []string{"节点 n3 规则 #2: 出口引用的节点 #99 不存在", "全局规则 #4: IP 段 \"bad\" 无效"} {
		if !strings.Contains(joined, want) {
			t.Errorf("problems missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "#98") {
		t.Errorf("disabled global rule validated at compile: %s", joined)
	}
}

func TestLayeredNoDevicesNoInbound(t *testing.T) {
	in := layered()
	in.Devices = nil
	cfg := mustCompile(t, in)
	var doc sbConfig
	_ = json.Unmarshal(cfg, &doc)
	if len(doc.Inbounds) != 0 || len(doc.Route.Rules) != 0 {
		t.Fatalf("inbounds/rules without devices: %+v %+v", doc.Inbounds, doc.Route.Rules)
	}
}

func TestLayeredRuleSets(t *testing.T) {
	in := layered()
	in.Nodes[0].Rules = []model.Rule{rule("direct", model.RuleMatch{Geosite: []string{"netflix"}})} // node 3, never inherited
	in.GlobalRules = []model.Rule{rule("block", model.RuleMatch{GeoIP: []string{"telegram"}})}
	cfg := string(mustCompile(t, in))
	if strings.Contains(cfg, "geosite-netflix") {
		t.Fatal("rule-set of non-emitted node rule downloaded")
	}
	if !strings.Contains(cfg, `"tag": "geoip-telegram"`) {
		t.Fatal("rule-set of inherited global rule missing")
	}
}

func TestExplainLayers(t *testing.T) {
	in := layered()
	dev := in.Devices[1] // dev-01, default node 1
	dev.Rules = []model.Rule{rule("direct", model.RuleMatch{Domain: []string{"own.example"}}),
		rule("block", model.RuleMatch{Geosite: []string{"cn"}})}
	in.Nodes[1].Name = "香港-01" // node 1
	in.Nodes[1].Rules[0].Note = "去广告"
	cases := []struct {
		target   string
		layer    model.RuleLayer
		layerIdx int
		effIdx   int
		ruleIdx  int
		outbound model.OutboundRef
		reason   string
		note     string
	}{
		{"own.example", model.LayerDevice, 0, 0, 0, "direct", "命中规则 #1：", ""},
		{"x.ads.example", model.LayerNode, 0, 2, -1, "block", "命中节点「香港-01」规则 #1：", "去广告"},
		{"nf.example", model.LayerNode, 2, 4, -1, "direct", "命中节点「香港-01」规则 #3：", ""},
		{"a.g.example", model.LayerGlobal, 0, 5, -1, model.NodeRef(3), "命中全局规则 #1：", ""},
		{"other.example", model.LayerDefault, -1, -1, -1, model.NodeRef(1), "无规则命中", ""},
		{"localhost", model.LayerBuiltin, -1, -1, -1, "block", "回环", ""},
	}
	for _, c := range cases {
		r := Explain(dev, in.Nodes, in.GlobalRules, c.target)
		if r.Layer != c.layer || r.LayerIndex != c.layerIdx || r.EffectiveIndex != c.effIdx ||
			r.RuleIndex != c.ruleIdx || r.Outbound != c.outbound || !strings.Contains(r.Reason, c.reason) || r.Note != c.note {
			t.Errorf("%s: got layer=%s li=%d ei=%d ri=%d out=%s note=%q reason=%q", c.target,
				r.Layer, r.LayerIndex, r.EffectiveIndex, r.RuleIndex, r.Outbound, r.Note, r.Reason)
		}
		if c.layer == model.LayerNode && (r.Source.NodeID != 1 || r.Source.NodeName != "香港-01") {
			t.Errorf("%s: source %+v", c.target, r.Source)
		}
		if c.layer != model.LayerNode && r.Source != (model.RuleSource{}) {
			t.Errorf("%s: unexpected source %+v", c.target, r.Source)
		}
		if r.UncertainEffective == nil || r.Uncertain == nil {
			t.Errorf("%s: nil uncertain slices", c.target)
		}
	}
	// geosite device rule #2 is uncertain for every non-matching domain.
	r := Explain(dev, in.Nodes, in.GlobalRules, "a.g.example")
	if !slices.Equal(r.Uncertain, []int{1}) || !slices.Equal(r.UncertainEffective, []int{1}) ||
		!strings.Contains(r.Reason, "设备规则 #2 依赖 geosite") {
		t.Errorf("uncertain: %v %v %q", r.Uncertain, r.UncertainEffective, r.Reason)
	}
	// Uncertain node / global rules: reported in effective indices only.
	in.GlobalRules = append([]model.Rule{rule("block", model.RuleMatch{Geosite: []string{"x"}})}, in.GlobalRules...)
	r = Explain(dev, in.Nodes, in.GlobalRules, "zzz.example")
	if r.Layer != model.LayerDefault || !slices.Equal(r.Uncertain, []int{1}) || !slices.Equal(r.UncertainEffective, []int{1, 5}) ||
		!strings.Contains(r.Reason, "设备规则 #2、全局规则 #1 依赖") {
		t.Errorf("cross-layer uncertain: %+v", r)
	}
	// Inherit flags off → those layers are not evaluated.
	dev.InheritNodeRules, dev.InheritGlobalRules = false, false
	if r := Explain(dev, in.Nodes, in.GlobalRules, "x.ads.example"); r.Layer != model.LayerDefault {
		t.Errorf("flags off: %+v", r)
	}
	// Disabled device → builtin block.
	dev.Enabled = false
	if r := Explain(dev, in.Nodes, in.GlobalRules, "own.example"); r.Layer != model.LayerBuiltin || r.Outbound != "block" {
		t.Errorf("disabled: %+v", r)
	}
}
