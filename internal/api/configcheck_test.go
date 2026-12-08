package api

import (
	"context"
	"reflect"
	"testing"

	"switchyard/internal/configcheck"
	"switchyard/internal/model"
)

type checkResp struct {
	Findings []configcheck.Finding `json:"findings"`
	Summary  configcheck.Summary   `json:"summary"`
	Apply    *ApplyResult          `json:"apply"`
}

func TestConfigCheckEndpoints(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()

	// an empty installation: nothing to report, never null
	var c checkResp
	e.mustStatus(e.do("GET", "/api/config-check", nil), 200).json(t, &c)
	if c.Findings == nil || len(c.Findings) != 0 {
		t.Fatalf("empty: %+v", c)
	}

	var dr struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "d", "defaultOutbound": "direct",
		"rules": []map[string]any{
			{"match": map[string]any{"portRange": []string{"1:65535"}}, "outbound": "block"},
			{"match": map[string]any{"domain": []string{"a.example"}}, "outbound": "direct"},
		}}), 200).json(t, &dr)
	prof, err := e.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "p", FinalTarget: "proxy", Rules: []model.ProfileRule{
		{Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"}}})
	if err != nil {
		t.Fatal(err)
	}

	e.mustStatus(e.do("GET", "/api/config-check", nil), 200).json(t, &c)
	kinds := map[string]configcheck.Finding{}
	for _, f := range c.Findings {
		kinds[f.Kind] = f
	}
	if f := kinds["catchall"]; f.Severity != "warn" || f.Scope.Type != "device" || f.Scope.ID != dr.Device.ID {
		t.Fatalf("catchall: %+v", c.Findings)
	}
	sub := kinds[configcheck.KindSubGeoIPResolve]
	if sub.Action == nil || sub.Action.Key != configcheck.ActionProfileGeoIPNoResolve || sub.Action.ID != prof.ID {
		t.Fatalf("geoip: %+v", c.Findings)
	}
	if c.Summary.Warn < 2 {
		t.Fatalf("summary %+v", c.Summary)
	}

	// graph
	var g configcheck.GraphResult
	e.mustStatus(e.do("GET", "/api/config-graph?device="+itoa(dr.Device.ID), nil), 200).json(t, &g)
	if g.Subject.Name != "d" || len(g.Rules) != 3 || !g.Rules[1].Dead || !g.Rules[2].Dead || g.Rules[2].Layer != "default" {
		t.Fatalf("graph: %+v", g)
	}
	e.mustStatus(e.do("GET", "/api/config-graph?profile="+itoa(prof.ID), nil), 200).json(t, &g)
	if g.Subject.Kind != "profile" || len(g.Rules) != 2 || g.Rules[1].Layer != "final" {
		t.Fatalf("profile graph: %+v", g)
	}
	e.mustStatus(e.do("GET", "/api/config-graph?device=999", nil), 404)
	e.mustStatus(e.do("GET", "/api/config-graph?unknown=1", nil), 404) // gateway off
	e.mustStatus(e.do("GET", "/api/config-graph?device=x", nil), 400)
	e.mustStatus(e.do("GET", "/api/config-graph", nil), 400)

	// one-click settings
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "nope"}), 400)
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "profile.geoipNoResolve"}), 400)
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "profile.geoipNoResolve", "id": 999}), 404)
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "profile.geoipNoResolve", "id": prof.ID}), 200).json(t, &c)
	if p, _ := e.st.GetRuleProfile(ctx, prof.ID); !p.GeoIPNoResolve {
		t.Fatal("profile setting not saved")
	}
	for _, f := range c.Findings {
		if f.Kind == configcheck.KindSubGeoIPResolve && f.Severity != "info" {
			t.Fatalf("still warns: %+v", f)
		}
	}
	if c.Apply != nil {
		t.Fatal("a profile needs no apply")
	}
	// v0.34: the one-click fix re-validates the stored gateway settings and
	// must keep the 本地解析 records exactly.
	recs := []model.LocalDNSRecord{{Domain: "git.lingyu.org.cn", IPs: []string{"10.10.10.107"}, Note: "Gitea"},
		{Domain: "*.home.example.com", IPs: []string{"192.168.1.20", "192.168.1.21"}, Note: ""}}
	st0, _ := e.st.GetSettings(ctx)
	st0.Gateway.LocalDNS = recs
	if err := e.st.SaveSettings(ctx, st0); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "gateway.dnsIPv4Only"}), 200).json(t, &c)
	if st, _ := e.st.GetSettings(ctx); !st.Gateway.DNSIPv4Only {
		t.Fatal("gateway setting not saved")
	} else if !reflect.DeepEqual(st.Gateway.LocalDNS, recs) {
		t.Fatalf("local dns records changed: %+v", st.Gateway.LocalDNS)
	}
	if c.Apply == nil {
		t.Fatal("gateway setting applies the config")
	}
	// already on: no second apply
	c = checkResp{}
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": "gateway.dnsIPv4Only"}), 200).json(t, &c)
	if c.Apply != nil {
		t.Fatal("no-op apply")
	}
}

// The v0.11 rule-check endpoints keep their fields and gain the v0.19 ones.
func TestRuleCheckAdditiveFields(t *testing.T) {
	e := newAuthedEnv(t)
	var dr struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "d", "defaultOutbound": "direct",
		"rules": []map[string]any{
			{"match": map[string]any{"geosite": []string{"cn"}}, "outbound": "direct"},
			{"match": map[string]any{"geosite": []string{"cn"}}, "outbound": "block"},
		}}), 200).json(t, &dr)
	var r struct {
		Findings []struct {
			Kind     string `json:"kind"`
			Severity string `json:"severity"`
			Category string `json:"category"`
			Title    string `json:"title"`
			Detail   string `json:"detail"`
			Fix      string `json:"fix"`
			Rule     struct {
				Effective int    `json:"effective"`
				Label     string `json:"label"`
			} `json:"rule"`
		} `json:"findings"`
		Checks []configcheck.Finding `json:"checks"`
	}
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(dr.Device.ID)+"/rule-check", nil), 200).json(t, &r)
	if len(r.Findings) != 1 {
		t.Fatalf("%+v", r)
	}
	f := r.Findings[0]
	if f.Kind != "duplicate" || f.Severity != "warn" || f.Category != "conflict" || f.Title == "" || f.Detail == "" || f.Fix == "" ||
		f.Rule.Effective != 1 || f.Rule.Label != "设备规则 #2" {
		t.Fatalf("%+v", f)
	}
	if len(r.Checks) != 1 || r.Checks[0].Rules[0].Effective != 2 || r.Checks[0].Rules[0].RuleID == 0 {
		t.Fatalf("checks %+v", r.Checks)
	}
	e.mustStatus(e.do("GET", "/api/rules/global/check", nil), 200).json(t, &r)
	if r.Findings == nil || r.Checks == nil {
		t.Fatal("never null")
	}
}
