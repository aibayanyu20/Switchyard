package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// #1/#18: one-shot IPs must not leave entries behind forever, and a live
// throttled IP must not be reset by the size bound.
func TestSubLimiterBounded(t *testing.T) {
	var l subLimiter
	now := time.Unix(1_000_000, 0)
	for i := 0; i < 3*subLimMaxIPs; i++ {
		l.allow(fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255), now)
	}
	if len(l.fail) != 0 {
		t.Fatalf("fail map grew on successful requests: %d", len(l.fail))
	}
	// throttled IP
	bad := "203.0.113.9"
	for i := 0; i < subFailMax; i++ {
		l.allow(bad, now)
		l.failed(bad, now)
	}
	if l.allow(bad, now) {
		t.Fatal("bad IP not throttled")
	}
	// window passes: the sweep drops every stale IP …
	later := now.Add(subRateWindow + time.Second)
	l.allow("198.51.100.1", later)
	if len(l.hits) != 1 || len(l.fail) != 0 {
		t.Fatalf("not swept: hits=%d fail=%d", len(l.hits), len(l.fail))
	}
	// … while a still-throttled IP keeps its counter through sweeps
	for i := 0; i < subFailMax; i++ {
		l.allow(bad, later)
		l.failed(bad, later)
	}
	for i := 0; i < subLimMaxIPs+10; i++ {
		l.allow(fmt.Sprintf("fd00::%x", i), later.Add(2*time.Second))
	}
	if l.allow(bad, later.Add(3*time.Second)) {
		t.Fatal("throttled IP reset by the size bound")
	}
	// hard cap: new IPs are refused, known ones are not evicted
	var c subLimiter
	for i := 0; i < subLimHardCap; i++ {
		c.allow(fmt.Sprintf("ip%d", i), now)
	}
	if c.allow("newcomer", now) {
		t.Fatal("hard cap not enforced")
	}
	if !c.allow("ip1", now) {
		t.Fatal("known IP refused")
	}
	if len(c.hits) > subLimHardCap {
		t.Fatalf("hits %d", len(c.hits))
	}
	// per-IP slices stay bounded under a flood
	var f subLimiter
	for i := 0; i < 10*subRateMax; i++ {
		f.allow("flood", now)
		f.failed("flood", now)
	}
	if len(f.hits["flood"]) > subRateMax+1 || len(f.fail["flood"]) > subFailMax {
		t.Fatalf("slices %d %d", len(f.hits["flood"]), len(f.fail["flood"]))
	}
}

// #2: a subscriber only gets the rule sets its own rules reference.
func TestSubRulesOnlyReferenced(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.dataDir = t.TempDir()
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{
		{Name: "work", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"corp.example"}}}},
		{Name: "lan", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{IPCIDR: []string{"192.168.77.0/24"}}}},
	}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "carol"}), 201).json(t, &sub)
	prof, err := e.st.GetRuleProfile(ctx, *sub.RuleProfileID)
	if err != nil {
		t.Fatal(err)
	}
	prof.InheritGlobal = false
	prof.Rules = []model.ProfileRule{{Enabled: true, Target: "direct", Match: model.RuleMatch{Logical: &model.LogicalMatch{Mode: "or",
		Rules: []model.RuleMatch{{RuleSet: []string{"work"}}, {DomainSuffix: []string{"x.example"}}}}}}}
	if _, err := e.st.SaveRuleProfile(ctx, prof); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	get := func(file string) (int, string) {
		r, err := http.Get(ts.URL + "/sub/" + sub.Token + "/rules/" + file)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r.StatusCode, string(b)
	}
	if code, body := get("user-work.clash"); code != 200 || !strings.Contains(body, "corp.example") {
		t.Fatalf("referenced set: %d %q", code, body)
	}
	if code, body := get("user-lan.clash"); code != 404 || strings.Contains(body, "192.168.77") {
		t.Fatalf("unreferenced set served: %d %q", code, body)
	}
	if code, _ := get("geosite-cn.clash"); code != 404 {
		t.Fatalf("unreferenced geosite: %d", code)
	}

	names := profileRuleSetNames([]subscribe.Rule{{Match: model.RuleMatch{Geosite: []string{"cn"}, RuleSet: []string{"a", subscribe.ExtSetPrefix + "p"}}}})
	if !names["geosite-cn"] || !names["user-a"] || len(names) != 2 {
		t.Fatalf("%v", names)
	}
}

// #3: a slow download of one rule set does not block the others.
func TestRulesetSourcePerNameLock(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.dataDir = t.TempDir()
	ctx := context.Background()
	release := make(chan struct{})
	var slowHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "slow") {
			slowHits.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, `{"version":3,"rules":[{"domain_suffix":["ok.example"]}]}`)
	}))
	defer up.Close()
	defer close(release)
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{
		{Name: "slow", Kind: model.RuleSetRemote, URL: up.URL + "/slow.json"},
		{Name: "fast", Kind: model.RuleSetRemote, URL: up.URL + "/fast.json"},
	}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	slowDone := make(chan error, 1)
	go func() {
		_, err := e.srv.rulesetSource(ctx, st, "user-slow")
		slowDone <- err
	}()
	waitFor(t, "slow download started", func() bool { return slowHits.Load() == 1 })
	done := make(chan error, 1)
	go func() {
		_, err := e.srv.rulesetSource(ctx, st, "user-fast")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast rule set blocked behind the slow download")
	}
	release <- struct{}{}
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}
	// cached now: no second download
	if _, err := e.srv.rulesetSource(ctx, st, "user-slow"); err != nil || slowHits.Load() != 1 {
		t.Fatalf("%v hits=%d", err, slowHits.Load())
	}
}
