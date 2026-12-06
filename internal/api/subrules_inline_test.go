package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// Ports, networks and AND / NOT of an inline set reach Clash; the preview says
// how many of them the other apps do not get.
func TestSubRulesInlineConditions(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.dataDir = t.TempDir()
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "old-01", Label: "旧配置 #1", Kind: model.RuleSetInline, Rules: []model.RuleMatch{
		{Logical: &model.LogicalMatch{Mode: model.LogicalAnd, Rules: []model.RuleMatch{{DomainSuffix: []string{"youtube.com"}}, {Network: "udp"}}}},
		{Port: []int{25}}, {DomainSuffix: []string{"ads.example"}}}}}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "dora"}), 201).json(t, &sub)
	prof, err := e.st.GetRuleProfile(ctx, *sub.RuleProfileID)
	if err != nil {
		t.Fatal(err)
	}
	prof.Rules = []model.ProfileRule{{Enabled: true, Target: "block", Match: model.RuleMatch{RuleSet: []string{"old-01"}}}}
	if _, err := e.st.SaveRuleProfile(ctx, prof); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	for format, want := range map[string]string{
		"clash":      "AND,((DOMAIN-SUFFIX,youtube.com),(NETWORK,UDP))\nDST-PORT,25\nDOMAIN-SUFFIX,ads.example\n",
		"quanx-host": "HOST-SUFFIX,ads.example,proxy\n", // rule lines only (v0.31.1)
	} {
		r, err := http.Get(ts.URL + "/sub/" + sub.Token + "/rules/user-old-01." + format)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if string(b) != want {
			t.Errorf("%s: %d %q", format, r.StatusCode, b)
		}
	}
	for target, want := range map[string]bool{"clash": false, "shadowrocket": true, "quanx": true, "singbox": false} {
		var prev struct {
			Warnings []subscribe.Warning `json:"warnings"`
		}
		e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=%s", sub.ID, target), nil), 200).json(t, &prev)
		got := slices.ContainsFunc(prev.Warnings, func(w subscribe.Warning) bool {
			return w.Layer == subscribe.LayerProfile && strings.Contains(w.Message, "规则集「旧配置 #1」里有 2 条")
		})
		if got != want {
			t.Errorf("%s: %+v", target, prev.Warnings)
		}
	}
}
