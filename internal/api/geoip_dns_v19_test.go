package api

// v0.19: 防 DNS 泄露 (rule profile geoipNoResolve) and 只返回 IPv4 地址
// (gateway dnsIpv4Only) through the API.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestRuleProfileGeoIPNoResolveAPI(t *testing.T) {
	e := newAuthedEnv(t)
	var p model.RuleProfile
	e.mustStatus(e.do("POST", "/api/rule-profiles", map[string]any{"name": "防泄露", "geoipNoResolve": true,
		"rules": []map[string]any{{"enabled": true, "match": map[string]any{"geoip": []string{"cn"}}, "target": "direct"}}}), 201).json(t, &p)
	if !p.GeoIPNoResolve {
		t.Fatalf("created %+v", p)
	}
	var list []model.RuleProfile
	e.mustStatus(e.do("GET", "/api/rule-profiles", nil), 200).json(t, &list)
	if len(list) != 1 || !list[0].GeoIPNoResolve {
		t.Fatalf("list %+v", list)
	}
	// the subscription renders GEOIP with no-resolve
	sp, err := e.srv.buildProfile(context.Background(), model.Subscriber{Name: "a", RuleProfileID: &p.ID}, "http://x", "tok")
	if err != nil || !sp.GeoIPNoResolve {
		t.Fatalf("buildProfile %v %v", sp.GeoIPNoResolve, err)
	}
	// absent in a PUT = off (the body replaces the profile)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/rule-profiles/%d", p.ID), map[string]any{"name": "防泄露"}), 200).json(t, &p)
	if p.GeoIPNoResolve {
		t.Fatalf("updated %+v", p)
	}
	r := e.mustStatus(e.do("GET", "/api/rule-profiles", nil), 200)
	if !strings.Contains(string(r.body), `"geoipNoResolve":false`) {
		t.Fatalf("json %s", r.body)
	}
}

// The default profile created for the first subscriber has it on.
func TestDefaultProfileGeoIPNoResolve(t *testing.T) {
	e := newAuthedEnv(t)
	id, err := e.srv.defaultProfile(context.Background())
	if err != nil || id == nil {
		t.Fatal(err)
	}
	p, err := e.st.GetRuleProfile(context.Background(), *id)
	if err != nil || !p.GeoIPNoResolve {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestGatewayDNSIPv4OnlyAPI(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	var gs struct {
		Settings model.GatewaySettings `json:"settings"`
	}
	r := e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200)
	r.json(t, &gs)
	if gs.Settings.DNSIPv4Only || !strings.Contains(string(r.body), `"dnsIpv4Only":false`) {
		t.Fatalf("default %s", r.body)
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true, "dnsIpv4Only": true}), 200).json(t, &gs)
	if !gs.Settings.DNSIPv4Only {
		t.Fatalf("saved %+v", gs.Settings)
	}
	st, _ := e.st.GetSettings(context.Background())
	if !st.Gateway.DNSIPv4Only {
		t.Fatal("not stored")
	}
	e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200).json(t, &gs)
	if !gs.Settings.DNSIPv4Only {
		t.Fatal("not returned")
	}
}
