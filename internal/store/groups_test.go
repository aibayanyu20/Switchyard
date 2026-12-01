package store

// v0.17 自定义分组 of rule profiles.

import (
	"context"
	"reflect"
	"testing"

	"switchyard/internal/model"
)

func TestRuleProfileGroups(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	groups := []model.ProfileGroup{
		{ID: 1, Name: "AI", Kind: model.GroupKindSelect, Members: []string{"proxy", "server:3", "node:7"}, Include: []string{"US"}, Exclude: []string{"家宽"}},
		{ID: 4, Name: "美国", Kind: model.GroupKindURLTest, Include: []string{"美国", "US"}}, // nil lists
	}
	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "p", FinalTarget: "group:1", Groups: groups})
	if err != nil {
		t.Fatal(err)
	}
	want := []model.ProfileGroup{groups[0], {ID: 4, Name: "美国", Kind: model.GroupKindURLTest, Members: []string{}, Include: []string{"美国", "US"}, Exclude: []string{}}}
	if !reflect.DeepEqual(p.Groups, want) || p.FinalTarget != "group:1" {
		t.Fatalf("saved %+v", p.Groups)
	}
	l, err := s.ListRuleProfiles(ctx)
	if err != nil || len(l) != 1 || !reflect.DeepEqual(l[0].Groups, want) {
		t.Fatalf("list %+v %v", l, err)
	}
	// saving replaces the whole list
	p.Groups = []model.ProfileGroup{want[1]}
	if p, err = s.SaveRuleProfile(ctx, p); err != nil || !reflect.DeepEqual(p.Groups, []model.ProfileGroup{want[1]}) {
		t.Fatalf("replace %+v %v", p.Groups, err)
	}
	p.Groups = nil
	if p, err = s.SaveRuleProfile(ctx, p); err != nil || p.Groups == nil || len(p.Groups) != 0 {
		t.Fatalf("clear %#v %v", p.Groups, err)
	}
	// a profile created without groups and an unreadable value read as []
	q, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "q"})
	if err != nil || q.Groups == nil || len(q.Groups) != 0 {
		t.Fatalf("%#v %v", q.Groups, err)
	}
	if _, err := s.db.Exec(`UPDATE rule_profiles SET "groups"='{bad' WHERE id=?`, q.ID); err != nil {
		t.Fatal(err)
	}
	if q, err = s.GetRuleProfile(ctx, q.ID); err != nil || q.Groups == nil || len(q.Groups) != 0 {
		t.Fatalf("bad json %#v %v", q.Groups, err)
	}
}
