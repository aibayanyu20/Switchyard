package subscribe

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// 更多国内网站 has 100,000 names: Clash gets it as a domain list, the iOS apps
// with little memory do not get it at all.
func TestLargeCategory(t *testing.T) {
	p := testProfile()
	p.Rules = []Rule{
		{Match: model.RuleMatch{RuleSet: []string{"builtin-cn-more"}}, Target: OutDirect},
		{Match: model.RuleMatch{RuleSet: []string{"builtin-cn", "builtin-cn-more"}}, Target: OutDirect},
		{Match: model.RuleMatch{RuleSet: []string{"builtin-cn-more"}, Port: []int{443}}, Target: OutDirect},
		{Match: model.RuleMatch{Logical: &model.LogicalMatch{Mode: model.LogicalOr, Rules: []model.RuleMatch{
			{RuleSet: []string{"builtin-cn-more"}}, {DomainSuffix: []string{"or.example"}}}}}, Target: OutDirect},
	}
	p.RuleSetURL = func(name, format string) string { return "http://panel/" + name + "." + format }
	body := func(target string) (string, int) {
		t.Helper()
		b, _, warn, err := Render(p, target)
		if err != nil {
			t.Fatal(err)
		}
		return string(b), len(warn)
	}
	clash, _ := body(TargetClash)
	for _, want := range []string{"http://panel/user-builtin-cn-more.clash-domain", "behavior: domain", "http://panel/user-builtin-cn.clash\n", "RULE-SET,user-builtin-cn-more,DIRECT"} {
		if !strings.Contains(clash, want) {
			t.Errorf("clash: no %q", want)
		}
	}
	for _, target := range []string{TargetShadowrocket, TargetQuanX} {
		out, warned := body(target)
		if strings.Contains(out, "cn-more") || strings.Count(out, "user-builtin-cn.") != 1 || strings.Contains(out, "443,DIRECT") || !strings.Contains(out, "or.example") || warned < 4 {
			t.Errorf("%s (%d warnings):\n%s", target, warned, out)
		}
	}
	if len(p.Rules[1].Match.RuleSet) != 2 || len(p.Rules[3].Match.Logical.Rules) != 2 {
		t.Error("the profile itself was changed")
	}
	l, skipped, err := RuleSetList(RuleSetSource{Rules: []HeadlessRule{{Domain: []string{"A.com"}, DomainSuffix: []string{".b.com"}, DomainKeyword: []string{"k"}}}}, "clash-domain", true)
	if err != nil || skipped != 1 || !strings.HasSuffix(string(l), "a.com\n+.b.com\n") {
		t.Errorf("%q %d %v", l, skipped, err)
	}
}
