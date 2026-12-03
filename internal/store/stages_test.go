package store

import (
	"slices"
	"testing"

	"switchyard/internal/model"
)

// Global rule ids survive reorder / edit / stage change; unknown ids get a
// new one; 前置 rules load first; device and profile exclusions round-trip.
func TestGlobalRuleIDsAndStages(t *testing.T) {
	s, _ := newStore(t)
	r := func(d string) model.Rule {
		return model.Rule{Enabled: true, Outbound: "direct", Match: model.RuleMatch{Domain: []string{d}}}
	}
	got, err := s.SetGlobalRules(ctx, []model.Rule{r("a"), r("b"), r("c")})
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := got[0], got[1], got[2]
	// reorder, edit b, move c to 前置, add d, send an unknown id
	b.Note = "edited"
	c.Stage = model.StagePre
	d := r("d")
	d.ID = 9999
	got, err = s.SetGlobalRules(ctx, []model.Rule{b, a, c, d})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != c.ID || got[0].Stage != model.StagePre {
		t.Fatalf("pre first: %+v", got[0])
	}
	if got[1].ID != b.ID || got[1].Note != "edited" || got[2].ID != a.ID {
		t.Fatalf("ids kept: %+v", got)
	}
	if got[3].ID == 9999 || got[3].ID == a.ID || got[3].ID == b.ID || got[3].ID == c.ID {
		t.Fatalf("new id: %+v", got[3])
	}
	// duplicate id in one save: the second copy gets a new id
	got, err = s.SetGlobalRules(ctx, []model.Rule{a, a})
	if err != nil || got[0].ID != a.ID || got[1].ID == a.ID {
		t.Fatalf("dup: %+v %v", got, err)
	}

	dev := model.Device{Name: "x", Username: "dev-x", Password: "pass1234", Access: model.AccessSOCKS5,
		DefaultOutbound: "direct", Enabled: true, InheritGlobalRules: true, ExcludedGlobalRules: []int64{a.ID, 5}}
	dev, err = s.CreateDevice(ctx, dev)
	if err != nil || len(dev.ExcludedGlobalRules) != 2 || dev.ExcludedGlobalRules[0] != a.ID {
		t.Fatalf("device: %+v %v", dev.ExcludedGlobalRules, err)
	}
	dev.ExcludedGlobalRules = nil
	dev, err = s.UpdateDevice(ctx, dev)
	if err != nil || dev.ExcludedGlobalRules == nil || len(dev.ExcludedGlobalRules) != 0 {
		t.Fatalf("device cleared: %#v %v", dev.ExcludedGlobalRules, err)
	}

	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "p", InheritGlobal: true, ExcludeGlobal: []int64{b.ID}})
	if err != nil || len(p.ExcludeGlobal) != 1 || p.ExcludeGlobal[0] != b.ID {
		t.Fatalf("profile: %+v %v", p.ExcludeGlobal, err)
	}
	ps, _ := s.ListRuleProfiles(ctx)
	if len(ps) == 0 || len(ps[len(ps)-1].ExcludeGlobal) != 1 {
		t.Fatalf("list: %+v", ps)
	}
}

// A rule that replaces others (切换到新规则库) is skipped wherever the old one was.
func TestGlobalRuleReplacesKeepsExclusions(t *testing.T) {
	s, _ := newStore(t)
	r := func(d string, replaces int64) model.Rule {
		return model.Rule{Enabled: true, Outbound: "direct", Match: model.RuleMatch{Domain: []string{d}}, Replaces: replaces}
	}
	got, err := s.SetGlobalRules(ctx, []model.Rule{r("a", 0), r("b", 0), r("c", 0)})
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := got[0], got[1], got[2]
	mk := func(name string, ex ...int64) int64 {
		d, err := s.CreateDevice(ctx, model.Device{Name: name, Username: name, Password: "pass1234", Access: model.AccessSOCKS5,
			DefaultOutbound: "direct", Enabled: true, InheritGlobalRules: true, ExcludedGlobalRules: ex})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	d1, d2 := mk("dev-1", a.ID, c.ID), mk("dev-2", b.ID)
	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "p", InheritGlobal: true, ExcludeGlobal: []int64{b.ID}})
	if err != nil {
		t.Fatal(err)
	}
	// a → two rules and gone; b stays and hands part of it to one; unknown ids are ignored
	got, err = s.SetGlobalRules(ctx, []model.Rule{r("a1", a.ID), r("a2", a.ID), b, r("b1", b.ID), c, r("x", 999)})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range got {
		if g.Replaces != 0 {
			t.Fatalf("replaces stored: %+v", g)
		}
	}
	check := func(what string, have []int64, want ...int64) {
		t.Helper()
		if !slices.Equal(have, want) {
			t.Fatalf("%s: %v, want %v", what, have, want)
		}
	}
	dev, _ := s.GetDevice(ctx, d1)
	check("dev-1", dev.ExcludedGlobalRules, got[0].ID, got[1].ID, c.ID)
	dev, _ = s.GetDevice(ctx, d2)
	check("dev-2", dev.ExcludedGlobalRules, b.ID, got[3].ID)
	ps, _ := s.ListRuleProfiles(ctx)
	for _, x := range ps {
		if x.ID == p.ID {
			check("profile", x.ExcludeGlobal, b.ID, got[3].ID)
		}
	}
}
