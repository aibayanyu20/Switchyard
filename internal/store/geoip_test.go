package store

import (
	"context"
	"testing"

	"switchyard/internal/model"
)

// v0.19: 防 DNS 泄露 (GeoIPNoResolve) is stored per rule profile, defaults to
// off and is written on create and update.
func TestRuleProfileGeoIPNoResolve(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "off"})
	if err != nil || p.GeoIPNoResolve {
		t.Fatalf("default: %+v %v", p, err)
	}
	p.GeoIPNoResolve = true
	if p, err = s.SaveRuleProfile(ctx, p); err != nil || !p.GeoIPNoResolve {
		t.Fatalf("update on: %+v %v", p, err)
	}
	q, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "on", GeoIPNoResolve: true})
	if err != nil || !q.GeoIPNoResolve {
		t.Fatalf("create on: %+v %v", q, err)
	}
	all, err := s.ListRuleProfiles(ctx)
	if err != nil || len(all) != 2 || !all[0].GeoIPNoResolve || !all[1].GeoIPNoResolve {
		t.Fatalf("list: %+v %v", all, err)
	}
	p.GeoIPNoResolve = false
	if p, err = s.SaveRuleProfile(ctx, p); err != nil || p.GeoIPNoResolve {
		t.Fatalf("update off: %+v %v", p, err)
	}
}
