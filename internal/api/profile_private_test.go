package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/configcheck"
	"switchyard/internal/model"
	"switchyard/internal/store"
)

// privFix (v0.32 设备专用的规则方案): two servers with nodes, a manual node,
// the shared profile 家用 that uses every kind of target, a proxy device
// pc and a gateway device tv on it.
type privFix struct {
	t      *testing.T
	e      *testEnv
	srvA   int64
	srvB   int64
	nA     []int64 // nodes of server A
	nB     int64
	manual int64
	prof   model.RuleProfile
	pc, tv model.Device
}

var privHosts = []string{"api.openai.com", "www.google.com", "ads.example", "github.com", "www.netflix.com", "x.disabled.example", "unknown.example"}

func (f *privFix) profileBody(name, openai string) map[string]any {
	rule := func(enabled bool, suffix, target, note string) map[string]any {
		return map[string]any{"enabled": enabled, "match": map[string]any{"domainSuffix": []string{suffix}}, "target": target, "note": note}
	}
	return map[string]any{"name": name, "finalTarget": "group:1", "inheritGlobal": true, "geoipNoResolve": true,
		"groups": []any{
			map[string]any{"id": 1, "name": "测速", "kind": "url-test", "members": []string{fmt.Sprint("server:", f.srvA)}},
			map[string]any{"id": 2, "name": "AI", "kind": "select", "members": []string{"group:1", subNode(f.manual)}},
			map[string]any{"id": 3, "name": "备用", "kind": "fallback", "members": []string{subNode(f.manual), fmt.Sprint("server:", f.srvB)}},
		},
		"rules": []any{
			rule(true, "openai.com", openai, "AI"),
			rule(true, "google.com", fmt.Sprint("server:", f.srvB), ""),
			rule(true, "ads.example", "block", "广告"),
			rule(true, "github.com", "proxy", ""),
			rule(true, "netflix.com", "group:3", "影视"),
			rule(false, "disabled.example", "direct", "关着"),
			rule(true, "cn", "direct", ""),
		}}
}

func newPrivFix(t *testing.T) *privFix {
	t.Helper()
	e := newAuthedEnv(t)
	ctx := context.Background()
	f := &privFix{t: t, e: e}
	mk := func(name, host string, keys ...string) (int64, []int64) {
		rl, err := e.st.CreateRelay(ctx, model.Relay{Name: name, Host: host, SSHPort: 22, SSHUser: "root",
			AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", ListenPort: 34127,
			Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		var gen []store.GeneratedNode
		for i, k := range keys {
			ob, _ := json.Marshal(map[string]any{"type": "shadowsocks", "server": host, "server_port": 8388 + i,
				"method": "2022-blake3-aes-128-gcm", "password": "AAAAAAAAAAAAAAAAAAAAAA=="})
			gen = append(gen, store.GeneratedNode{InboundKey: k, Name: name + " " + k, Outbound: ob})
		}
		created, _, _, err := e.st.UpsertServerNodes(ctx, rl.ID, gen)
		if err != nil {
			t.Fatal(err)
		}
		return rl.ID, created
	}
	f.srvA, f.nA = mk("东京", "203.0.113.7", "a", "b")
	var nb []int64
	f.srvB, nb = mk("洛杉矶", "203.0.113.8", "a")
	f.nB = nb[0]
	f.manual = mkNodes(t, e, 1)[0].ID
	e.mustStatus(e.do("POST", "/api/rule-profiles", f.profileBody("家用", "group:2")), 201).json(t, &f.prof)
	f.pc = e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": subNode(f.manual), "ruleProfileId": f.prof.ID})
	f.tv = e.mkDevice(map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"192.168.1.50"},
		"defaultOutbound": subNode(f.nB), "ruleProfileId": f.prof.ID})
	return f
}

type privExplain struct {
	Layer    string              `json:"layer"`
	Outbound model.OutboundRef   `json:"outbound"`
	Backups  []model.OutboundRef `json:"backups"`
	Target   string              `json:"target"`
	Fastest  bool                `json:"fastest"`
	Reason   string              `json:"reason"`
}

func (f *privFix) explain(dev int64, host string) privExplain {
	f.t.Helper()
	var x privExplain
	f.e.mustStatus(f.e.do("POST", "/api/devices/"+itoa(dev)+"/explain", map[string]any{"target": host}), 200).json(f.t, &x)
	return x
}

// route is the explain results of every privHosts entry, without reasons.
func (f *privFix) route(dev int64) string {
	f.t.Helper()
	var out []string
	for _, h := range privHosts {
		x := f.explain(dev, h)
		x.Reason = ""
		b, _ := json.Marshal(x)
		out = append(out, h+" "+string(b))
	}
	return strings.Join(out, "\n")
}

// effective is GET effective-rules with the profile's identity left out.
func (f *privFix) effective(dev int64) string {
	f.t.Helper()
	var body struct {
		Rules []model.EffectiveRule `json:"rules"`
	}
	f.e.mustStatus(f.e.do("GET", "/api/devices/"+itoa(dev)+"/effective-rules", nil), 200).json(f.t, &body)
	for i := range body.Rules {
		if body.Rules[i].Layer == model.LayerProfile {
			body.Rules[i].Rule.ID = 0
			body.Rules[i].Source = model.RuleSource{}
		}
	}
	b, _ := json.Marshal(body.Rules)
	return string(b)
}

func (f *privFix) compiled() string {
	f.t.Helper()
	in, err := f.e.srv.snapshot(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	cfg, err := compiler.Compile(in)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(cfg)
}

func (f *privFix) lastReason() string {
	f.t.Helper()
	vs, err := f.e.st.ListConfigVersions(context.Background(), 1)
	if err != nil || len(vs) == 0 {
		f.t.Fatalf("versions %v %v", vs, err)
	}
	return vs[0].Reason
}

type copyResp struct {
	Device           model.Device      `json:"device"`
	Profile          model.RuleProfile `json:"profile"`
	Apply            *ApplyResult      `json:"apply"`
	DeletedProfileID int64             `json:"deletedProfileId"`
}

func (f *privFix) copy(dev int64) model.RuleProfile {
	f.t.Helper()
	var c copyResp
	f.e.mustStatus(f.e.do("POST", "/api/devices/"+itoa(dev)+"/rule-profile/copy", nil), 200).json(f.t, &c)
	if c.Apply == nil || c.Device.RuleProfileID == nil || *c.Device.RuleProfileID != c.Profile.ID || !c.Profile.Private() {
		f.t.Fatalf("copy %+v", c)
	}
	return c.Profile
}

func (f *privFix) profiles(query string) []model.RuleProfile {
	f.t.Helper()
	var l []model.RuleProfile
	f.e.mustStatus(f.e.do("GET", "/api/rule-profiles"+query, nil), 200).json(f.t, &l)
	return l
}

func (f *privFix) hasProfile(id int64) bool {
	return slices.ContainsFunc(f.profiles(""), func(p model.RuleProfile) bool { return p.ID == id })
}

func wantCode(t *testing.T, r resp, status int, code string) {
	t.Helper()
	var b struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	r.json(t, &b)
	if r.status != status || b.Code != code {
		t.Fatalf("want %d %s, got %d %s", status, code, r.status, r.body)
	}
}

// 16: routing is exactly the same right after copying, for the device and
// for the other one; one config apply.
func TestPrivateProfileCopyKeepsRouting(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	cfg, effPC, effTV, routePC, routeTV := f.compiled(), f.effective(f.pc.ID), f.effective(f.tv.ID), f.route(f.pc.ID), f.route(f.tv.ID)
	reasonTV := f.explain(f.tv.ID, "api.openai.com").Reason
	if !strings.Contains(routePC, `"layer":"profile"`) || !strings.Contains(routeTV, `"fastest":true`) || !strings.Contains(cfg, "netflix.com") {
		t.Fatalf("fixture does not route through the profile:\n%s\n%s", routePC, routeTV)
	}
	vs := e.versionCount()
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/copy", map[string]any{"ignored": true}), 200)
	if n := e.versionCount(); n != vs+1 || f.lastReason() != "设备 pc 改用专用规则方案「家用 · pc」（从「家用」复制）" {
		t.Fatalf("config versions %d → %d, want one apply; %q", vs, n, f.lastReason())
	}
	cp := f.profiles("")[1]
	if cp.Name != "家用 · pc" || cp.OwnerDeviceName != "pc" || cp.CopiedFromName != "家用" || *cp.CopiedFromID != f.prof.ID {
		t.Fatalf("copy %+v", cp)
	}
	if got := f.compiled(); got != cfg {
		t.Fatalf("compiled config changed by copying:\n%s\n---\n%s", cfg, got)
	}
	if f.effective(f.pc.ID) != effPC || f.effective(f.tv.ID) != effTV {
		t.Fatal("effective rules changed by copying")
	}
	if f.route(f.pc.ID) != routePC || f.route(f.tv.ID) != routeTV {
		t.Fatal("explain changed by copying")
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); !strings.Contains(x.Reason, "这台设备专用的规则方案「家用 · pc」") {
		t.Fatalf("reason %q", x.Reason)
	}
	if x := f.explain(f.tv.ID, "api.openai.com"); x.Reason != reasonTV || strings.Contains(x.Reason, "专用") {
		t.Fatalf("tv reason %q", x.Reason)
	}
	var eff struct {
		Rules []model.EffectiveRule `json:"rules"`
	}
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(f.pc.ID)+"/effective-rules", nil), 200).json(t, &eff)
	if i := slices.IndexFunc(eff.Rules, func(er model.EffectiveRule) bool { return er.Layer == model.LayerProfile }); i < 0 ||
		!eff.Rules[i].Source.ProfilePrivate || eff.Rules[i].Source.ProfileID != cp.ID {
		t.Fatalf("source %+v", eff.Rules)
	}
	// errors
	wantCode(t, e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/copy", nil), 409, "already_private")
	bare := e.mkDevice(map[string]any{"name": "bare", "defaultOutbound": "direct"})
	wantCode(t, e.do("POST", "/api/devices/"+itoa(bare.ID)+"/rule-profile/copy", nil), 409, "no_rule_profile")
	e.mustStatus(e.do("POST", "/api/devices/999/rule-profile/copy", nil), 404)
	wantCode(t, e.do("POST", "/api/devices/"+itoa(f.tv.ID)+"/rule-profile/recopy", nil), 409, "not_private")
	wantCode(t, e.do("POST", "/api/devices/"+itoa(f.tv.ID)+"/rule-profile/revert", nil), 409, "not_private")
}

func (f *privFix) subscription(ts *httptest.Server, token string) string {
	f.t.Helper()
	res, err := http.Get(ts.URL + "/sub/" + token + "/clash")
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		f.t.Fatalf("subscription %d %s", res.StatusCode, b)
	}
	return string(b)
}

// 17: editing the copy changes this device only; editing the shared one
// changes the others only.
func TestPrivateProfileEditOnlyThisDevice(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	e.srv.dataDir = t.TempDir()
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s", "ruleProfileId": f.prof.ID}), 201).json(t, &sub)
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	subBefore := f.subscription(ts, sub.Token)
	if f.subscription(ts, sub.Token) != subBefore || !strings.Contains(subBefore, "openai.com") {
		t.Fatal("the subscription is not stable or has no rules")
	}
	cp := f.copy(f.pc.ID)
	shared, _ := e.st.GetRuleProfile(context.Background(), f.prof.ID)
	tvBefore := f.route(f.tv.ID)

	var saved savedProfile
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), f.profileBody(cp.Name, "direct")), 200).json(t, &saved)
	if saved.Apply == nil || !saved.Private() || saved.OwnerDeviceName != "pc" {
		t.Fatalf("saved copy %+v", saved)
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); x.Outbound != "direct" || x.Target != "direct" {
		t.Fatalf("pc did not follow its copy: %+v", x)
	}
	if f.route(f.tv.ID) != tvBefore {
		t.Fatal("tv changed by editing pc's copy")
	}
	if f.subscription(ts, sub.Token) != subBefore {
		t.Fatal("the subscription changed by editing pc's copy")
	}
	if again, _ := e.st.GetRuleProfile(context.Background(), f.prof.ID); !again.UpdatedAt.Equal(shared.UpdatedAt) || len(again.Rules) != len(shared.Rules) {
		t.Fatal("the shared profile changed")
	}
	// the other way round
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), f.profileBody("家用", "block")), 200)
	if x := f.explain(f.tv.ID, "api.openai.com"); x.Outbound != "block" {
		t.Fatalf("tv %+v", x)
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); x.Outbound != "direct" {
		t.Fatalf("pc followed the shared profile: %+v", x)
	}
	if f.subscription(ts, sub.Token) == subBefore {
		t.Fatal("the subscription did not follow the shared profile")
	}
}

// 18: a copy is for its device only.
func TestPrivateProfileRejections(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	e.srv.dataDir = t.TempDir()
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s", "ruleProfileId": f.prof.ID}), 201).json(t, &sub)
	cp := f.copy(f.pc.ID)
	wantProblem(t, e.do("POST", "/api/devices", map[string]any{"name": "new", "defaultOutbound": "direct", "ruleProfileId": cp.ID}),
		"规则方案「家用 · pc」是设备「pc」专用的，不能给别的设备用")
	wantProblem(t, e.do("PUT", "/api/devices/"+itoa(f.tv.ID), map[string]any{"name": "tv", "access": "gateway",
		"defaultOutbound": subNode(f.nB), "ruleProfileId": cp.ID}), "专用")
	wantProblem(t, e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s2", "ruleProfileId": cp.ID}), 400),
		"规则方案「家用 · pc」是设备「pc」专用的，订阅用户不能用")
	wantProblem(t, e.mustStatus(e.do("PUT", "/api/subscribers/"+itoa(sub.ID), map[string]any{"name": "s", "ruleProfileId": cp.ID}), 400),
		"订阅用户不能用")
	if l := f.profiles("?shared=1"); len(l) != 1 || l[0].ID != f.prof.ID {
		t.Fatalf("shared only %+v", l)
	}
	if l := f.profiles(""); len(l) != 2 || l[1].OwnerDeviceID == nil || *l[1].OwnerDeviceID != f.pc.ID {
		t.Fatalf("all %+v", l)
	}
	// a POST cannot make a private profile
	b := f.profileBody("偷偷", "direct")
	b["ownerDeviceId"], b["copiedFromId"] = f.tv.ID, f.prof.ID
	var p model.RuleProfile
	e.mustStatus(e.do("POST", "/api/rule-profiles", b), 201).json(t, &p)
	if p.Private() || p.CopiedFromID != nil {
		t.Fatalf("POST made %+v", p)
	}
	e.mustStatus(e.do("DELETE", "/api/rule-profiles/"+itoa(p.ID), nil), 204)
	// 风险检查 / topology
	in := mustCheckInput(t, e)
	if slices.ContainsFunc(in.Profiles, func(x configcheck.Profile) bool { return x.Profile.ID == cp.ID }) || len(in.Profiles) != 1 {
		t.Fatalf("check input profiles %+v", in.Profiles)
	}
	wantProblem(t, e.mustStatus(e.do("GET", "/api/config-graph?profile="+itoa(cp.ID), nil), 404), "这是设备「pc」专用的规则方案，请在这台设备的规则走向里查看")
	e.mustStatus(e.do("GET", "/api/config-graph?profile="+itoa(f.prof.ID), nil), 200)
	e.mustStatus(e.do("POST", "/api/config-check/apply", map[string]any{"action": configcheck.ActionProfileGeoIPNoResolve, "id": cp.ID}), 400)
	// only the copy is left: new subscribers get a new shared default
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.tv.ID), map[string]any{"name": "tv", "access": "gateway",
		"defaultOutbound": subNode(f.nB), "ruleProfileId": 0}), 200)
	e.mustStatus(e.do("DELETE", "/api/rule-profiles/"+itoa(f.prof.ID), nil), 204)
	var s2 subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "s2"}), 201).json(t, &s2)
	if s2.RuleProfileID == nil || *s2.RuleProfileID == cp.ID {
		t.Fatalf("default profile %v", s2.RuleProfileID)
	}
	if d, _ := e.st.GetRuleProfile(context.Background(), *s2.RuleProfileID); d.Name != "默认（国内直连）" || d.Private() {
		t.Fatalf("default %+v", d)
	}
}

// 19: switching away from the copy needs the confirmation and deletes it.
func TestPrivateProfileSwitchAway(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	var other model.RuleProfile
	e.mustStatus(e.do("POST", "/api/rule-profiles", map[string]any{"name": "办公", "rules": []any{}}), 201).json(t, &other)
	body := func(id int64, drop bool) map[string]any {
		return map[string]any{"name": "pc", "defaultOutbound": subNode(f.manual), "ruleProfileId": id, "dropPrivateProfile": drop}
	}
	for _, to := range []int64{other.ID, 0} {
		cp := f.copy(f.pc.ID)
		vs := e.versionCount()
		wantCode(t, e.do("PUT", "/api/devices/"+itoa(f.pc.ID), body(to, false)), 409, "private_profile_drop")
		if !f.hasProfile(cp.ID) || e.versionCount() != vs {
			t.Fatal("a refused switch changed something")
		}
		if d, _ := e.st.GetDevice(context.Background(), f.pc.ID); *d.RuleProfileID != cp.ID {
			t.Fatal("device switched")
		}
		// the same id (a full PUT of another field) needs no flag
		e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.pc.ID), body(cp.ID, false)), 200)
		// without the key either
		e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.pc.ID), map[string]any{"name": "pc", "defaultOutbound": subNode(f.manual)}), 200)
		vs = e.versionCount()
		var dr copyResp
		e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.pc.ID), body(to, true)), 200).json(t, &dr)
		if f.hasProfile(cp.ID) || e.versionCount() != vs+1 {
			t.Fatal("copy kept / not one apply")
		}
		if (to == 0) != (dr.Device.RuleProfileID == nil) {
			t.Fatalf("device %+v", dr.Device)
		}
		// back on 家用 for the next round
		e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.pc.ID), body(f.prof.ID, false)), 200)
	}
	// the flag without a copy is ignored
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.pc.ID), body(other.ID, true)), 200)
}

func profContent(p model.RuleProfile) string {
	rules := slices.Clone(p.Rules)
	for i := range rules {
		rules[i].ID = 0
	}
	b, _ := json.Marshal([]any{p.InheritGlobal, p.ExcludeGlobal, p.FinalTarget, p.GeoIPNoResolve, p.Groups, rules})
	return string(b)
}

// 20, 21: recopy and revert.
func TestPrivateProfileRecopyRevert(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	ctx := context.Background()
	cp := f.copy(f.pc.ID)
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), f.profileBody(cp.Name, "direct")), 200)
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), f.profileBody("家里", "block")), 200)
	vs := e.versionCount()
	var c copyResp
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/recopy", nil), 200).json(t, &c)
	src, _ := e.st.GetRuleProfile(ctx, f.prof.ID)
	if c.Apply == nil || e.versionCount() != vs+1 || c.Profile.ID != cp.ID || c.Profile.Name != "家用 · pc" ||
		profContent(c.Profile) != profContent(src) || c.Profile.CopiedFromName != "家里" {
		t.Fatalf("recopy %+v", c)
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); x.Outbound != "block" {
		t.Fatalf("pc after recopy %+v", x)
	}
	// an invalid source is refused (written past the API)
	bad := src
	bad.Rules = append(slices.Clone(src.Rules), model.ProfileRule{Enabled: false, Match: model.RuleMatch{RuleSet: []string{"no-such-set"}}, Target: "direct"})
	if _, err := e.st.SaveRuleProfile(ctx, bad); err != nil {
		t.Fatal(err)
	}
	r := e.mustStatus(e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/recopy", nil), 400)
	wantProblem(t, r, "规则方案无效")
	if again, _ := e.st.GetRuleProfile(ctx, cp.ID); profContent(again) != profContent(c.Profile) {
		t.Fatal("a refused recopy changed the copy")
	}
	if _, err := e.st.SaveRuleProfile(ctx, src); err != nil {
		t.Fatal(err)
	}
	// revert
	vs = e.versionCount()
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/revert", nil), 200).json(t, &c)
	if c.Apply == nil || e.versionCount() != vs+1 || c.DeletedProfileID != cp.ID || c.Device.RuleProfileID == nil || *c.Device.RuleProfileID != f.prof.ID {
		t.Fatalf("revert %+v", c)
	}
	if f.hasProfile(cp.ID) {
		t.Fatal("copy kept")
	}
	// source deleted: the copy keeps working, recopy / revert refused
	cp = f.copy(f.pc.ID)
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(f.tv.ID), map[string]any{"name": "tv", "access": "gateway",
		"defaultOutbound": subNode(f.nB), "ruleProfileId": 0}), 200)
	e.mustStatus(e.do("DELETE", "/api/rule-profiles/"+itoa(f.prof.ID), nil), 204)
	r = e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/recopy", nil)
	wantCode(t, r, 409, "source_deleted")
	wantProblem(t, r, "原来的规则方案「家里」已经删除，不能重新复制")
	r = e.do("POST", "/api/devices/"+itoa(f.pc.ID)+"/rule-profile/revert", nil)
	wantCode(t, r, 409, "source_deleted")
	wantProblem(t, r, "原来的规则方案「家里」已经删除，请在上面换一个方案")
	l := f.profiles("")
	if len(l) != 1 || l[0].ID != cp.ID || l[0].CopiedFromID != nil || l[0].CopiedFromName != "家里" {
		t.Fatalf("after source delete %+v", l)
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); x.Outbound != "block" {
		t.Fatalf("pc after source delete %+v", x)
	}
}

// 22: deleting a copy is refused; deleting its device (also in a batch)
// takes it along.
func TestPrivateProfileDeletes(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	cp := f.copy(f.pc.ID)
	r := e.do("DELETE", "/api/rule-profiles/"+itoa(cp.ID), nil)
	wantCode(t, r, 409, "rule_profile_in_use")
	wantProblem(t, r, "这是设备「pc」专用的规则方案，请在设备的「分流规则」里改回共享方案或换掉它")
	e.mustStatus(e.do("DELETE", "/api/devices/"+itoa(f.pc.ID), nil), 200)
	if f.hasProfile(cp.ID) {
		t.Fatal("copy of a deleted device kept")
	}
	cp = f.copy(f.tv.ID)
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{f.tv.ID}, "action": "delete"}), 200)
	if f.hasProfile(cp.ID) || !f.hasProfile(f.prof.ID) {
		t.Fatalf("after batch delete %+v", f.profiles(""))
	}
}

type picksResp struct {
	DeviceID   int64              `json:"deviceId"`
	DeviceName string             `json:"deviceName"`
	Groups     []model.SelectPick `json:"groups"`
}

// 23: 「这台设备用哪个」.
func TestPrivateProfilePicks(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(f.prof.ID)+"/picks", nil), 400)
	cp := f.copy(f.pc.ID)
	var p picksResp
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(cp.ID)+"/picks", nil), 200).json(t, &p)
	if p.DeviceID != f.pc.ID || p.DeviceName != "pc" || len(p.Groups) != 1 || p.Groups[0].GroupID != 2 || p.Groups[0].Current != 0 ||
		len(p.Groups[0].Candidates) != 2 || p.Groups[0].Candidates[1].Member != subNode(f.manual) || len(p.Groups[0].Candidates[0].Exits) != 2 {
		t.Fatalf("picks %+v", p)
	}
	// the chosen member first
	b := f.profileBody(cp.Name, "group:2")
	b["groups"].([]any)[1].(map[string]any)["members"] = []string{subNode(f.manual), "group:1"}
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), b), 200)
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(cp.ID)+"/picks", nil), 200).json(t, &p)
	if p.Groups[0].Current != 0 || p.Groups[0].Candidates[0].Member != subNode(f.manual) {
		t.Fatalf("picks after %+v", p)
	}
	if x := f.explain(f.pc.ID, "api.openai.com"); x.Outbound != model.NodeRef(f.manual) || x.Fastest {
		t.Fatalf("pc %+v", x)
	}
	if x := f.explain(f.tv.ID, "api.openai.com"); x.Outbound == model.NodeRef(f.manual) {
		t.Fatalf("tv followed pc's pick %+v", x)
	}
}

// 24, 25: 风险检查 and 规则体检 of a copy run through its device.
func TestPrivateProfileChecks(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	ctx := context.Background()
	// a global layer finding that must not show up in the copy's check
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"domainSuffix": []string{"dup.example"}}, "outbound": "direct"},
		{"match": map[string]any{"domainSuffix": []string{"dup.example"}}, "outbound": "direct"},
	}}), 200)
	cp := f.copy(f.pc.ID)
	p, _ := e.st.GetRuleProfile(ctx, cp.ID)
	p.Rules = append(p.Rules, p.Rules[1]) // a duplicate of 方案规则 #2
	p.Rules[0].Target = "server:404"      // no node: blocked and reported
	if _, err := e.st.SaveRuleProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	p, _ = e.st.GetRuleProfile(ctx, cp.ID)
	fs := configcheck.ForDevice(mustCheckInput(t, e), f.pc.ID)
	i := slices.IndexFunc(fs, func(x configcheck.Finding) bool { return x.Kind == configcheck.KindProfileUnresolved })
	if i < 0 || !slices.ContainsFunc(fs[i].Rules, func(r configcheck.RuleRef) bool {
		return r.Link == fmt.Sprintf("/rules/profiles/%d?rule=%d", cp.ID, p.Rules[0].ID)
	}) {
		t.Fatalf("findings %+v", fs)
	}
	var rc struct {
		Findings []struct {
			Kind string `json:"kind"`
			Rule struct {
				Layer string `json:"layer"`
				Label string `json:"label"`
			} `json:"rule"`
		} `json:"findings"`
		Checks []configcheck.Finding `json:"checks"`
	}
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(cp.ID)+"/check", nil), 200).json(t, &rc)
	dup := false
	for _, x := range rc.Findings {
		if x.Rule.Layer != "profile" {
			t.Fatalf("a finding of another layer: %+v", rc.Findings)
		}
		dup = dup || x.Kind == "duplicate" && x.Rule.Label == fmt.Sprintf("方案规则 #%d", len(p.Rules))
	}
	if !dup || !slices.ContainsFunc(rc.Checks, func(c configcheck.Finding) bool { return c.Kind == configcheck.KindProfileUnresolved }) {
		t.Fatalf("copy check %+v", rc)
	}
	for _, c := range rc.Checks {
		if !slices.ContainsFunc(c.Rules, func(r configcheck.RuleRef) bool { return r.Layer == "profile" }) {
			t.Fatalf("a check not about the copy: %+v", c)
		}
	}
	// the shared one is still checked as a subscription
	e.mustStatus(e.do("GET", "/api/rule-profiles/"+itoa(f.prof.ID)+"/check", nil), 200)
}

// 26: 待处理请求 into a private copy reaches its device only.
func TestPrivateProfileRequests(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	cp := f.copy(f.pc.ID)
	var ins struct {
		Scopes []requestScope `json:"scopes"`
	}
	e.mustStatus(e.do("POST", "/api/requests/inspect", map[string]any{"deviceId": f.pc.ID, "host": "new-site.example"}), 200).json(t, &ins)
	i := slices.IndexFunc(ins.Scopes, func(s requestScope) bool { return s.Scope == "profile" })
	if i < 0 || !ins.Scopes[i].Private || ins.Scopes[i].ID != cp.ID || !slices.Equal(ins.Scopes[i].Devices, []string{"pc"}) || ins.Scopes[i].Subscribers != 0 {
		t.Fatalf("scopes %+v", ins.Scopes)
	}
	ins.Scopes = nil
	e.mustStatus(e.do("POST", "/api/requests/inspect", map[string]any{"deviceId": f.tv.ID, "host": "new-site.example"}), 200).json(t, &ins)
	if i := slices.IndexFunc(ins.Scopes, func(s requestScope) bool { return s.Scope == "profile" }); i < 0 || ins.Scopes[i].Private ||
		!slices.Equal(ins.Scopes[i].Devices, []string{"tv"}) {
		t.Fatalf("tv scopes %+v", ins.Scopes)
	}
	tvBefore := f.explain(f.tv.ID, "new-site.example")
	e.addRequest(f.pc.ID, "unmatched", "new-site.example")
	var a struct {
		Apply *ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/requests/rules", map[string]any{"items": []requestItem{
		{DeviceID: f.pc.ID, Kind: "unmatched", Host: "new-site.example", Scope: "profile", Target: "block"}}}), 200).json(t, &a)
	if a.Apply == nil || !strings.Contains(f.lastReason(), "设备专用规则方案 家用 · pc") {
		t.Fatalf("apply %+v %q", a.Apply, f.lastReason())
	}
	if x := f.explain(f.pc.ID, "new-site.example"); x.Outbound != "block" || x.Layer != "profile" {
		t.Fatalf("pc %+v", x)
	}
	if x := f.explain(f.tv.ID, "new-site.example"); fmt.Sprint(x) != fmt.Sprint(tvBefore) {
		t.Fatalf("tv changed: %+v", x)
	}
	if shared, _ := e.st.GetRuleProfile(context.Background(), f.prof.ID); slices.ContainsFunc(shared.Rules, func(r model.ProfileRule) bool {
		return slices.Contains(r.Match.DomainSuffix, "new-site.example") || slices.Contains(r.Match.Domain, "new-site.example")
	}) {
		t.Fatal("the shared profile got the rule")
	}
}

// 28: a rule set only a copy uses cannot be deleted; the message names the
// device.
func TestPrivateProfileRuleSetGuard(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	ctx := context.Background()
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	st := sr.Settings
	st["ruleSets"] = []any{map[string]any{"name": "mine", "label": "我的", "kind": "inline",
		"rules": []any{map[string]any{"domainSuffix": []string{"mine.example"}}}}}
	e.mustStatus(e.do("PUT", "/api/settings", st), 200)
	cp := f.copy(f.pc.ID)
	p, _ := e.st.GetRuleProfile(ctx, cp.ID)
	p.Rules = append(p.Rules, model.ProfileRule{Enabled: true, Match: model.RuleMatch{RuleSet: []string{"mine"}}, Target: "direct"})
	if _, err := e.st.SaveRuleProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	st["ruleSets"] = []any{}
	r := e.do("PUT", "/api/settings", st)
	wantCode(t, r, 409, "rule_set_in_use")
	wantProblem(t, r, fmt.Sprintf("规则方案 家用 · pc（设备 pc 专用）的规则 #%d", len(p.Rules)))
}

// v0.32 review: the subscription-only settings of a copy (兜底, 接上全局规则,
// skipped global rules, 防 DNS 泄露) are hidden in its editor: a save keeps
// the stored values whatever the body says and never checks them, so a 兜底
// whose external subscription has gone since does not block saving.
func TestPrivateProfileHiddenFieldsKept(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	ctx := context.Background()
	x, err := e.st.SaveExternalSub(ctx, model.ExternalSub{Name: "机场", URLSealed: []byte("x"), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	body := f.profileBody("家用", "group:2")
	body["finalTarget"] = "ext:" + itoa(x.ID)
	body["excludeGlobal"] = []int64{7}
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), body), 200)
	cp := f.copy(f.pc.ID)
	e.mustStatus(e.do("DELETE", "/api/external-subs/"+itoa(x.ID), nil), 200)
	// the shared one cannot be saved with it any more (it is visible there)
	if r := e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), body); r.status != 400 || !strings.Contains(string(r.body), "兜底") {
		t.Fatalf("shared: %d %s", r.status, r.body)
	}
	edit := f.profileBody(cp.Name, "direct")
	for _, v := range []map[string]any{
		{"finalTarget": "ext:" + itoa(x.ID)},                 // as the editor sends it back
		{"finalTarget": "group:404", "inheritGlobal": false}, // anything else is ignored
		{"finalTarget": "server:999", "geoipNoResolve": false, "excludeGlobal": []int64{1, 2, 3}},
	} {
		for k, val := range v {
			edit[k] = val
		}
		var saved savedProfile
		e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), edit), 200).json(t, &saved)
		if saved.FinalTarget != "ext:"+itoa(x.ID) || !saved.InheritGlobal || !saved.GeoIPNoResolve || !slices.Equal(saved.ExcludeGlobal, []int64{7}) {
			t.Fatalf("hidden fields not kept: %+v", saved.RuleProfile)
		}
	}
	if xx := f.explain(f.pc.ID, "api.openai.com"); xx.Outbound != "direct" {
		t.Fatalf("the save did not apply: %+v", xx)
	}
}

// v0.32 review: an editor opened on a copy that was deleted, its id since
// reused by another device's copy, must not overwrite that one.
func TestPrivateProfileSaveOwnerMismatch(t *testing.T) {
	f := newPrivFix(t)
	e := f.e
	cp := f.copy(f.pc.ID)
	edit := f.profileBody(cp.Name, "direct")
	edit["ownerDeviceId"] = f.pc.ID
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), edit), 200)
	edit["ownerDeviceId"] = f.tv.ID
	wantCode(t, e.do("PUT", "/api/rule-profiles/"+itoa(cp.ID), edit), 409, "profile_replaced")
	// a shared profile with an owner in the body: also not the one the editor had
	shared := f.profileBody("家用", "block")
	shared["ownerDeviceId"] = f.pc.ID
	wantCode(t, e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), shared), 409, "profile_replaced")
	// no owner in the body (API clients): as before
	e.mustStatus(e.do("PUT", "/api/rule-profiles/"+itoa(f.prof.ID), f.profileBody("家用", "block")), 200)
	if p, _ := e.st.GetRuleProfile(context.Background(), cp.ID); p.Rules[0].Target != "direct" || !p.Private() {
		t.Fatalf("copy %+v", p)
	}
}
