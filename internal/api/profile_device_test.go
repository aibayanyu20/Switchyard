package api

import (
	"context"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/configcheck"
	"switchyard/internal/model"
)

// v0.20: one 规则方案 for subscriptions and devices.
func TestDeviceRuleProfile(t *testing.T) {
	e := newAuthedEnv(t)
	ns := mkNodes(t, e, 3)
	m := map[string]any{"domainSuffix": []string{"openai.com"}}
	profile := func(target string, rules ...any) map[string]any {
		return map[string]any{"name": "家用", "finalTarget": "direct", "inheritGlobal": true,
			"groups": []any{map[string]any{"id": 1, "name": "AI", "kind": "url-test",
				"members": []string{subNode(ns[1].ID), subNode(ns[2].ID)}}},
			"rules": append(rules, map[string]any{"enabled": true, "match": m, "target": target})}
	}
	var p struct {
		model.RuleProfile
		Apply *ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/rule-profiles", profile("group:1")), 201).json(t, &p)
	if p.Apply != nil {
		t.Fatal("an unused profile must not trigger an apply")
	}
	// attach
	var dr struct {
		Device model.Device `json:"device"`
	}
	dev := map[string]any{"name": "pc", "defaultOutbound": "direct", "ruleProfileId": p.ID + 100}
	wantProblem(t, e.do("POST", "/api/devices", dev), "不存在")
	dev["ruleProfileId"] = p.ID
	e.mustStatus(e.do("POST", "/api/devices", dev), 200).json(t, &dr)
	if dr.Device.RuleProfileID == nil || *dr.Device.RuleProfileID != p.ID {
		t.Fatalf("device %+v", dr.Device)
	}
	id := itoa(dr.Device.ID)
	cfg, err := e.srv.rt.CurrentConfig()
	if err == nil && !strings.Contains(string(cfg), "fo-fast-") {
		t.Fatalf("no fastest selector in the config: %s", cfg)
	}
	var ex struct {
		Layer, Outbound, Target, Reason string
		Fastest                         bool
	}
	e.mustStatus(e.do("POST", "/api/devices/"+id+"/explain", map[string]any{"target": "api.openai.com"}), 200).json(t, &ex)
	if ex.Layer != "profile" || ex.Outbound != subNode(ns[1].ID) || ex.Target != "group:1" || !ex.Fastest || !strings.Contains(ex.Reason, "规则方案「家用」") {
		t.Fatalf("explain %+v", ex)
	}
	// an update without the key keeps it
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "pc", "defaultOutbound": "direct"}), 200).json(t, &dr)
	if dr.Device.RuleProfileID == nil {
		t.Fatal("profile lost by an unrelated update")
	}
	// editing the profile reaches the device and applies
	pid := "/api/rule-profiles/" + itoa(p.ID)
	e.mustStatus(e.do("PUT", pid, profile("proxy")), 200).json(t, &p)
	if p.Apply == nil {
		t.Fatal("no apply after editing a used profile")
	}
	fs := configcheck.ForDevice(mustCheckInput(t, e), dr.Device.ID)
	if !hasKind(fs, configcheck.KindProfileProxyDirect) {
		t.Fatalf("no 直连 warning: %+v", fs)
	}
	// a server without nodes: blocked and reported, not direct
	sp, err := e.st.GetRuleProfile(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	sp.Rules[0].Target = "server:404"
	if _, err := e.st.SaveRuleProfile(context.Background(), sp); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("POST", "/api/devices/"+id+"/explain", map[string]any{"target": "api.openai.com"}), 200).json(t, &ex)
	if ex.Outbound != "block" {
		t.Fatalf("explain %+v", ex)
	}
	if fs := configcheck.ForDevice(mustCheckInput(t, e), dr.Device.ID); !hasKind(fs, configcheck.KindProfileUnresolved) {
		t.Fatalf("not reported: %+v", fs)
	}
	// in use: not deletable; detached: deletable
	if r := e.do("DELETE", pid, nil); r.status != 409 || !strings.Contains(string(r.body), "rule_profile_in_use") {
		t.Fatalf("delete used profile: %d %s", r.status, r.body)
	}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "pc", "defaultOutbound": "direct", "ruleProfileId": 0}), 200)
	e.mustStatus(e.do("DELETE", pid, nil), 204)
}

func subNode(id int64) string { return string(model.NodeRef(id)) }

func mustCheckInput(t *testing.T, e *testEnv) configcheck.Input {
	t.Helper()
	in, err := e.srv.checkInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func hasKind(fs []configcheck.Finding, kind string) bool {
	for _, f := range fs {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// A rule set only a 规则方案 uses cannot be deleted either.
func TestRuleSetRefsProfile(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	if _, err := e.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "p", Rules: []model.ProfileRule{
		{Enabled: true, Target: "direct", Match: model.RuleMatch{RuleSet: []string{"mine"}}}}}); err != nil {
		t.Fatal(err)
	}
	refs, err := e.st.RuleSetRefs(ctx, "mine")
	if err != nil || len(refs) != 1 || refs[0] != "规则方案 p 的规则 #1" {
		t.Fatalf("refs %v %v", refs, err)
	}
}

func TestFasterNeedsClearGain(t *testing.T) {
	gs := &groupRuntime{}
	if gs.faster("b", 100, 60) || gs.faster("b", 100, 60) || gs.faster("b", 100, 60) {
		t.Fatal("40 ms is not worth cutting connections")
	}
	if gs.faster("b", 300, 100) || gs.faster("b", 300, 100) || !gs.faster("b", 300, 100) {
		t.Fatal("want a switch in the third round")
	}
	gs = &groupRuntime{}
	gs.faster("b", 300, 100)
	gs.faster("c", 300, 90)
	if gs.faster("b", 300, 100) || gs.fasterRun != 1 {
		t.Fatal("another member restarts the count")
	}
}

// A 自动测速 selector follows the lowest latency, slowly while its member
// works and at once when it dies.
func TestFailoverFastest(t *testing.T) {
	e := newFoEnv(t)
	g := e.group
	g.Tag, g.Fastest = compiler.FastestTagPrefix+"x", true
	e.clash.set(func() {
		e.clash.members[g.Tag], e.clash.now[g.Tag] = e.tags, e.tags[0]
		e.clash.ms[e.tags[0]], e.clash.ms[e.tags[1]], e.clash.ms[e.tags[2]] = 300, 100, 200
	})
	e.srv.fo.setGroups([]compiler.FailoverGroup{g})
	e.group = g
	e.warm()
	e.wantNow(0) // known for one round only
	e.tick()
	e.tick()
	e.wantNow(1)
	e.clash.set(func() { e.clash.ms[e.tags[2]] = 80 })
	for range 5 {
		e.tick()
	}
	e.wantNow(1) // 20 ms better: stay
	e.setDelay(1, false)
	e.warm()
	e.wantNow(2)
	if st := e.status(); !st.Fastest || !strings.HasPrefix(st.Key, "fast:node:") {
		t.Fatalf("status %+v", st)
	}
	for i := range e.tags {
		e.setDelay(i, false)
	}
	e.warm()
	e.wantNow(0) // nothing works: the first one, never direct
}
