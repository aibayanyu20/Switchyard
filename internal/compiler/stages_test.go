package compiler

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// 前置 global rules come before the device's own rules; excluded rules are
// listed (Excluded, disabled) but never match; 后置 rules keep their place.
func TestGlobalStagesAndExclusion(t *testing.T) {
	in := layered()
	pre := rule("block", model.RuleMatch{DomainSuffix: []string{"own.example"}})
	pre.ID, pre.Stage = 101, model.StagePre
	pre2 := rule("direct", model.RuleMatch{DomainSuffix: []string{"pre2.example"}})
	pre2.ID, pre2.Stage = 102, model.StagePre
	for i := range in.GlobalRules {
		in.GlobalRules[i].ID = int64(200 + i)
	}
	// stored order may interleave: SplitGlobal decides
	in.GlobalRules = append([]model.Rule{in.GlobalRules[0], pre}, append(in.GlobalRules[1:], pre2)...)
	dev := in.Devices[1]
	dev.Rules = []model.Rule{rule("direct", model.RuleMatch{Domain: []string{"own.example"}})}

	eff := model.EffectiveRules(dev, in.Nodes, in.GlobalRules)
	var layers []string
	for _, er := range eff {
		layers = append(layers, string(er.Layer))
	}
	if got := strings.Join(layers, ","); !strings.HasPrefix(got, "pre,pre,device,node,node,node,global,global,global") {
		t.Fatalf("order %s", got)
	}
	if eff[0].Rule.ID != 101 || eff[1].Rule.ID != 102 || eff[0].Index != 0 || eff[1].Index != 1 || eff[6].Index != 0 {
		t.Fatalf("indices %+v", eff[:2])
	}

	r := Explain(dev, in.Nodes, in.GlobalRules, "own.example")
	if r.Layer != model.LayerGlobalPre || r.Outbound != "block" || !strings.Contains(r.Reason, "命中前置全局规则 #1") {
		t.Fatalf("pre wins over device: %+v", r)
	}
	// excluded: the device's own rule decides again
	dev.ExcludedGlobalRules = []int64{101}
	eff = model.EffectiveRules(dev, in.Nodes, in.GlobalRules)
	if !eff[0].Excluded || eff[0].Rule.Enabled {
		t.Fatalf("excluded entry %+v", eff[0])
	}
	if r := Explain(dev, in.Nodes, in.GlobalRules, "own.example"); r.Layer != model.LayerDevice || r.Outbound != "direct" {
		t.Fatalf("excluded pre still matched: %+v", r)
	}
	// no inheritance: neither stage applies
	dev.InheritGlobalRules = false
	for _, er := range model.EffectiveRules(dev, in.Nodes, in.GlobalRules) {
		if er.Layer == model.LayerGlobalPre || er.Layer == model.LayerGlobal {
			t.Fatalf("global without inheritance: %+v", er)
		}
	}

	// compiled: for dev-01, its pre rules are emitted before its own rule
	in.Devices[1].Rules = dev.Rules
	cfg := []byte(compileJSON2(t, in))
	user := in.Devices[1].Username
	idx := func(field, val string) int {
		for i, r := range routeRules(t, cfg) {
			users, _ := r["auth_user"].([]any)
			mine := false
			for _, u := range users {
				mine = mine || u == user
			}
			vals, _ := r[field].([]any)
			for _, v := range vals {
				if mine && v == val {
					return i
				}
			}
		}
		return -1
	}
	if p, d := idx("domain_suffix", "pre2.example"), idx("domain", "own.example"); p < 0 || d < 0 || p > d {
		t.Fatalf("pre2 at %d must precede the device rule at %d", p, d)
	}
}

func compileJSON2(t *testing.T, in Input) string {
	t.Helper()
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	return string(out)
}

// unknown gateway clients get 前置 then 后置 rules
func TestGatewayUnknownClientsStageOrder(t *testing.T) {
	in := gwInput()
	post := rule("direct", model.RuleMatch{DomainSuffix: []string{"post.example"}})
	pre := rule("block", model.RuleMatch{DomainSuffix: []string{"pre.example"}})
	pre.Stage = model.StagePre
	in.GlobalRules = []model.Rule{post, pre}
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if a, b := strings.LastIndex(s, `"pre.example"`), strings.LastIndex(s, `"post.example"`); a < 0 || b < 0 || a > b {
		t.Fatalf("unknown-client order pre %d post %d", a, b)
	}
}
