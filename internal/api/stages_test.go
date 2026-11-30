package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestGlobalStagesAPI(t *testing.T) {
	e := newAuthedEnv(t)
	type rulesResp struct {
		Rules []model.Rule `json:"rules"`
	}
	var rr rulesResp
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"domainSuffix": []string{"post.example"}}, "outbound": "direct"},
		{"match": map[string]any{"domainSuffix": []string{"pre.example"}}, "outbound": "block", "stage": "pre"},
	}}), 200).json(t, &rr)
	if len(rr.Rules) != 2 || rr.Rules[0].Stage != model.StagePre || rr.Rules[1].Stage != "" {
		t.Fatalf("saved %+v", rr.Rules)
	}
	preID, postID := rr.Rules[0].ID, rr.Rules[1].ID
	// a resave with ids keeps them
	body := []map[string]any{
		{"id": postID, "match": map[string]any{"domainSuffix": []string{"post.example"}}, "outbound": "direct"},
		{"id": preID, "match": map[string]any{"domainSuffix": []string{"pre.example"}}, "outbound": "block", "stage": "pre"},
	}
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": body}), 200).json(t, &rr)
	if rr.Rules[0].ID != preID || rr.Rules[1].ID != postID {
		t.Fatalf("ids changed: %+v", rr.Rules)
	}
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"domain": []string{"x"}}, "outbound": "direct", "stage": "middle"}}}), 400)

	// device: the pre rule beats its own rule until excluded
	var dr struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "d", "defaultOutbound": "direct",
		"rules": []map[string]any{{"match": map[string]any{"domainSuffix": []string{"pre.example"}}, "outbound": "direct"}}}), 200).json(t, &dr)
	if dr.Device.ExcludedGlobalRules == nil {
		t.Fatal("exclusions must never be null")
	}
	explain := func() model.RuleLayer {
		var x struct {
			Layer model.RuleLayer `json:"layer"`
		}
		e.mustStatus(e.do("POST", "/api/devices/"+itoa(dr.Device.ID)+"/explain", map[string]string{"target": "a.pre.example"}), 200).json(t, &x)
		return x.Layer
	}
	if l := explain(); l != model.LayerGlobalPre {
		t.Fatalf("pre must win: %s", l)
	}
	d := dr.Device
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d.ID), map[string]any{"name": d.Name, "access": d.Access, "username": d.Username,
		"password": d.Password, "defaultOutbound": "direct", "excludedGlobalRules": []int64{preID, preID, -1}}), 200).json(t, &dr)
	if len(dr.Device.ExcludedGlobalRules) != 1 || dr.Device.ExcludedGlobalRules[0] != preID {
		t.Fatalf("exclusions %v", dr.Device.ExcludedGlobalRules)
	}
	if l := explain(); l != model.LayerDevice {
		t.Fatalf("excluded pre still wins: %s", l)
	}
	var eff struct {
		Rules []model.EffectiveRule `json:"rules"`
	}
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(d.ID)+"/effective-rules", nil), 200).json(t, &eff)
	if len(eff.Rules) != 3 || eff.Rules[0].Layer != model.LayerGlobalPre || !eff.Rules[0].Excluded {
		t.Fatalf("effective %+v", eff.Rules)
	}
	// keep exclusions when an update omits them
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d.ID), map[string]any{"name": "d2", "access": d.Access, "username": d.Username,
		"password": d.Password, "defaultOutbound": "direct"}), 200).json(t, &dr)
	if len(dr.Device.ExcludedGlobalRules) != 1 {
		t.Fatalf("omitted exclusions were reset: %v", dr.Device.ExcludedGlobalRules)
	}

	// subscriptions: 前置 → profile → 后置, the excluded post rule left out
	e.srv.dataDir = t.TempDir()
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s"}), 201).json(t, &sub)
	ctx := context.Background()
	prof, err := e.st.GetRuleProfile(ctx, *sub.RuleProfileID)
	if err != nil {
		t.Fatal(err)
	}
	prof.InheritGlobal = true
	prof.ExcludeGlobal = []int64{postID}
	prof.Rules = []model.ProfileRule{{Enabled: true, Target: "direct", Match: model.RuleMatch{DomainSuffix: []string{"own.example"}}}}
	if _, err := e.st.SaveRuleProfile(ctx, prof); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	res, err := http.Get(ts.URL + "/sub/" + sub.Token + "/clash")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	cfg := string(b)
	pi, oi := strings.Index(cfg, "pre.example"), strings.Index(cfg, "own.example")
	if pi < 0 || oi < 0 || pi > oi || strings.Contains(cfg, "post.example") {
		t.Fatalf("subscription order pre %d own %d post present %v", pi, oi, strings.Contains(cfg, "post.example"))
	}
}

func TestRuleCheckEndpoints(t *testing.T) {
	e := newAuthedEnv(t)
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"domainSuffix": []string{"chat.openai.com"}}, "outbound": "direct"},
		{"match": map[string]any{"domainSuffix": []string{"openai.com"}}, "outbound": "block", "stage": "pre"},
	}}), 200)
	type resp struct {
		Findings []struct {
			Kind string `json:"kind"`
			Rule struct {
				Label string `json:"label"`
			} `json:"rule"`
			By []struct {
				Label string `json:"label"`
			} `json:"by"`
			SameOutcome bool `json:"sameOutcome"`
		} `json:"findings"`
	}
	var g resp
	e.mustStatus(e.do("GET", "/api/rules/global/check", nil), 200).json(t, &g)
	if len(g.Findings) != 1 || g.Findings[0].Kind != "shadowed" || g.Findings[0].Rule.Label != "全局规则 #1" || g.Findings[0].By[0].Label != "前置全局规则 #1" || g.Findings[0].SameOutcome {
		t.Fatalf("global: %+v", g)
	}
	var dr struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "d", "defaultOutbound": "direct",
		"rules": []map[string]any{{"match": map[string]any{"domain": []string{"api.openai.com"}}, "outbound": "direct"}}}), 200).json(t, &dr)
	var d resp
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(dr.Device.ID)+"/rule-check", nil), 200).json(t, &d)
	if len(d.Findings) != 2 || d.Findings[0].Rule.Label != "设备规则 #1" || d.Findings[0].By[0].Label != "前置全局规则 #1" {
		t.Fatalf("device: %+v", d)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s"}), 201).json(t, &sub)
	var p resp
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(*sub.RuleProfileID)+"/check", nil), 200).json(t, &p)
	if p.Findings == nil {
		t.Fatal("findings must be [] not null")
	}
	e.mustStatus(e.do("GET", "/api/devices/999/rule-check", nil), 404)
}
