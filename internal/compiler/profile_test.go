package compiler

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// v0.20: a device's 规则方案 is compiled with its resolved exits, and the
// 自动测速 mode survives in the running config.
func TestCompileDeviceProfile(t *testing.T) {
	in := snapshot()
	d := &in.Devices[1]
	d.Profile = &model.RuleProfile{ID: 1, Name: "家用",
		Groups: []model.ProfileGroup{{ID: 1, Name: "AI", Kind: model.GroupKindURLTest, Members: []string{"node:1", "node:6"}},
			{ID: 2, Name: "备", Kind: model.GroupKindFallback, Members: []string{"node:1", "node:6"}}},
		Rules: []model.ProfileRule{
			{Enabled: true, Target: "group:1", Match: model.RuleMatch{DomainSuffix: []string{"ai.example"}}},
			{Enabled: true, Target: "group:2", Match: model.RuleMatch{DomainSuffix: []string{"fb.example"}}},
			{Enabled: true, Target: "server:404", Match: model.RuleMatch{DomainSuffix: []string{"gone.example"}}}}}
	out, groups, err := CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	if len(groups) != 2 {
		t.Fatalf("same members, two modes, two selectors: %+v", groups)
	}
	back := GroupsFromConfig(out)
	for i, g := range groups {
		if back[i].Tag != g.Tag || back[i].Fastest != g.Fastest || g.Fastest != strings.HasPrefix(g.Tag, FastestTagPrefix) {
			t.Fatalf("group %+v read back as %+v", g, back[i])
		}
	}
	d.Profile.Rules[0].Match = model.RuleMatch{RuleSet: []string{"nope"}}
	if _, err := Compile(in); err == nil || !strings.Contains(err.Error(), "规则方案 家用 规则 #1") {
		t.Fatalf("bad profile rule: %v", err)
	}
}
