package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

// variants are the relay variants (额外中转) of server id.
func (e *pushEnv) variants(id int64) []model.Node {
	e.t.Helper()
	all, err := e.st.ListNodes(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	var out []model.Node
	for _, n := range all {
		if n.ServerID != nil && *n.ServerID == id && n.ViaTwin {
			out = append(out, n)
		}
	}
	return out
}

// extraEnv is hopEnv plus a second deployed relay 丽萨美国 (r2), an exit
// too with exitToo.
func extraEnv(t *testing.T, exitToo ...bool) (e *pushEnv, exit, rl, r2, alice int64) {
	e, exit, rl, alice = hopEnv(t, nil)
	inb := []map[string]any{}
	if len(exitToo) > 0 && exitToo[0] {
		inb = append(inb, map[string]any{"catalogId": "vless-reality", "port": listener(t)})
	}
	e.srv = e.mkServer(map[string]any{"name": "丽萨美国", "host": "127.0.0.3", "hostKeyFingerprint": apiTestFP, "roleRelay": true,
		"inbounds": inb}).ID
	r2 = e.srv
	e.deploy(202)
	e.idle()
	return e, exit, rl, r2, alice
}

func (e *pushEnv) putProblem(id int64, body map[string]any, want string) {
	e.t.Helper()
	r := e.do("PUT", fmt.Sprintf("/api/servers/%d", id), body)
	if r.status != 400 || !strings.Contains(string(r.body), want) {
		e.t.Fatalf("%v: want 400 %q, got %d %s", body, want, r.status, r.body)
	}
}

// PUT viaExtraIds: checked, stored apart from viaRelayId, and a variant per
// node on the gateway at once.
func TestViaExtrasPut(t *testing.T) {
	e, exit, rl, r2, _ := extraEnv(t)
	exitOnly := e.mkServer(map[string]any{"name": "出口2", "host": "127.0.0.4", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": listener(t)}}}).ID
	nine := []int64{}
	for i := int64(0); i < 9; i++ {
		nine = append(nine, 1000+i)
	}
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"viaExtraIds": []int64{exit}}, "不能经过自己中转"},
		{map[string]any{"viaExtraIds": []int64{rl}}, "已经是主中转"},
		{map[string]any{"viaExtraIds": []int64{r2, r2}}, "重复了"},
		{map[string]any{"viaExtraIds": []int64{999}}, "中转机 #999 不存在"},
		{map[string]any{"viaExtraIds": []int64{exitOnly}}, "没有开启中转功能"},
		{map[string]any{"viaExtraIds": nine}, "最多再加 8 台中转"},
		{map[string]any{"viaRelayId": nil, "viaExtraIds": []int64{r2}}, "还有额外中转"},
	} {
		e.putProblem(exit, c.body, c.want)
	}
	src, _ := e.pair(exit)
	obs := e.putApplied(exit, map[string]any{"viaExtraIds": []int64{r2}})
	vs := e.variants(exit)
	if len(vs) != 1 || *vs[0].RelayID != r2 || vs[0].Name != src.Name+" · 经 丽萨美国" || vs[0].ID < src.ID {
		t.Fatalf("variants: %+v", vs)
	}
	if obs[nodeTag(vs[0].ID)]["detour"] != compiler.OutboundTag(model.RelayRef(r2)) || obs[nodeTag(src.ID)]["detour"] != compiler.OutboundTag(model.RelayRef(rl)) {
		t.Fatalf("detours: %+v / %+v", obs[nodeTag(vs[0].ID)], obs[nodeTag(src.ID)])
	}
	var sv struct {
		Server relayView `json:"server"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", exit), nil), 200).json(t, &sv)
	if !slices.Equal(sv.Server.ViaExtraIDs, []int64{r2}) || len(sv.Server.ViaExtras) != 1 || sv.Server.ViaExtras[0] != (viaRef{r2, "丽萨美国"}) ||
		*sv.Server.Inbounds[0].NodeID != src.ID {
		t.Fatalf("view: %+v %+v %+v", sv.Server.ViaExtraIDs, sv.Server.ViaExtras, sv.Server.Inbounds)
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", rl), nil), 200).json(t, &sv)
	if sv.Server.ViaExtraIDs == nil || sv.Server.ViaExtras == nil {
		t.Fatalf("always arrays: %+v", sv.Server.Relay)
	}
	// a body with only viaRelayId (the same) or other fields keeps them
	e.put(exit, map[string]any{"viaRelayId": rl, "keepDirect": true})
	if ex := e.relay(exit); !slices.Equal(ex.ViaExtraIDs, []int64{r2}) {
		t.Fatalf("kept: %v", ex.ViaExtraIDs)
	}
	e.putProblem(exit, map[string]any{"viaRelayId": nil}, "还有额外中转")
	e.putProblem(exit, map[string]any{"viaRelayId": r2, "viaExtraIds": []int64{rl}}, "分两次保存")
	// a redeploy of the exit keeps the extras and the variant
	e.srv = exit
	e.deploy(202)
	e.idle()
	if ex, v2 := e.relay(exit), e.variants(exit); !slices.Equal(ex.ViaExtraIDs, []int64{r2}) || len(v2) != 1 || v2[0].ID != vs[0].ID {
		t.Fatalf("after a deploy: %v %+v", ex.ViaExtraIDs, v2)
	}
	// a variant is named after its node and goes with the relay
	r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", vs[0].ID), map[string]any{"name": "别的"}), 400)
	if !strings.Contains(string(r.body), "这个节点的名字跟着「"+src.Name+"」走") {
		t.Fatalf("rename: %s", r.body)
	}
	r = e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/nodes/%d", vs[0].ID), nil), 409)
	if !strings.Contains(string(r.body), "去掉「丽萨美国」") {
		t.Fatalf("delete: %s", r.body)
	}
	// the relay renamed: the variant follows
	e.put(r2, map[string]any{"name": "丽萨"})
	if v := e.variants(exit); v[0].Name != src.Name+" · 经 丽萨" {
		t.Fatalf("relay rename: %q", v[0].Name)
	}
	// clearing both at once is fine
	e.put(exit, map[string]any{"viaRelayId": nil, "viaExtraIds": []int64{}})
	if ex, v := e.relay(exit), e.variants(exit); ex.ViaRelayID != nil || len(ex.ViaExtraIDs) != 0 || len(v) != 0 {
		t.Fatalf("cleared: %+v %+v", ex, v)
	}
}

// A used variant blocks taking its relay off (409 via_twin_in_use), and a
// relay that is an extra one cannot lose its role or be deleted.
func TestViaExtrasInUse(t *testing.T) {
	e, exit, _, r2, _ := extraEnv(t, true)
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	v := e.variants(exit)[0]
	dev, err := e.st.CreateDevice(context.Background(), model.Device{Name: "tv", Username: "tv", Password: "pw-123456",
		Access: model.AccessSOCKS5, DefaultOutbound: model.NodeRef(v.ID), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"viaExtraIds": []int64{}}), 409)
	if msg := string(r.body); !strings.Contains(msg, "via_twin_in_use") || !strings.Contains(msg, "tv") || !strings.Contains(msg, "经「丽萨美国」") {
		t.Fatalf("in use: %s", msg)
	}
	if err := e.st.DeleteDevice(context.Background(), dev.ID); err != nil {
		t.Fatal(err)
	}
	prof, err := e.st.SaveRuleProfile(context.Background(), model.RuleProfile{Name: "看视频", Rules: []model.ProfileRule{{Enabled: true,
		Match: model.RuleMatch{DomainSuffix: []string{"youtube.com"}}, Target: string(model.NodeRef(v.ID))}}})
	if err != nil {
		t.Fatal(err)
	}
	r = e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"viaExtraIds": []int64{}}), 409)
	if !strings.Contains(string(r.body), "规则方案「看视频」") {
		t.Fatalf("profile: %s", r.body)
	}
	if err := e.st.DeleteRuleProfile(context.Background(), prof.ID); err != nil {
		t.Fatal(err)
	}
	r = e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", r2), map[string]any{"roleRelay": false}), 409)
	if !strings.Contains(string(r.body), "把它当作额外中转") || strings.Contains(string(r.body), "经由此中转机") {
		t.Fatalf("role off: %s", r.body)
	}
	for _, q := range []string{"", "?detach=1"} {
		r = e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/servers/%d%s", r2, q), nil), 409)
		if !strings.Contains(string(r.body), "relay_referenced") || !strings.Contains(string(r.body), "把它当作额外中转") {
			t.Fatalf("delete%s: %s", q, r.body)
		}
	}
	e.put(exit, map[string]any{"viaExtraIds": []int64{}})
	if len(e.variants(exit)) != 0 {
		t.Fatal("variant left")
	}
}

// An extra relay made the primary one swaps with it: the node ids keep
// their routes.
func TestViaExtrasPromotion(t *testing.T) {
	e, exit, rl, r2, _ := extraEnv(t)
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	src, _ := e.pair(exit)
	v := e.variants(exit)[0]
	obs := e.putApplied(exit, map[string]any{"viaRelayId": r2})
	ex := e.relay(exit)
	if *ex.ViaRelayID != r2 || !slices.Equal(ex.ViaExtraIDs, []int64{rl}) {
		t.Fatalf("swapped: %v %v", *ex.ViaRelayID, ex.ViaExtraIDs)
	}
	ns, _ := e.pair(exit)
	nv := e.variants(exit)
	if ns.ID != v.ID || ns.Name != src.Name || len(nv) != 1 || nv[0].ID != src.ID || *nv[0].RelayID != rl {
		t.Fatalf("source %+v variants %+v", ns, nv)
	}
	if obs[nodeTag(src.ID)]["detour"] != compiler.OutboundTag(model.RelayRef(rl)) || obs[nodeTag(v.ID)]["detour"] != compiler.OutboundTag(model.RelayRef(r2)) {
		t.Fatal("routes changed")
	}
}

// Subscriptions: the extra relay carries the exit for the subscribers (its
// 订阅中转 and 转发端口, redeployed by itself); the primary relay's
// subscription state does not change; the profile has the alt with the
// variant's node id.
func TestViaExtrasSubscriptions(t *testing.T) {
	e, exit, rl, r2, alice := extraEnv(t)
	ctx := context.Background()
	s := e.s()
	before := e.relay(rl)
	if hop, _ := s.hopUsers(ctx, e.relay(r2), false); len(hop) != 0 {
		t.Fatalf("not yet: %+v", hop)
	}
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	after, r2rec := e.relay(rl), e.relay(r2)
	if after.SubHash != before.SubHash || after.DeployedHash != before.DeployedHash || s.hopPending(ctx, after) {
		t.Fatal("the primary relay changed")
	}
	hop, _ := s.hopUsers(ctx, r2rec, false)
	fwd, _ := s.hopForwards(ctx, r2rec)
	if len(hop) != 1 || len(fwd) != 1 || fwd[0].Exit != exit {
		t.Fatalf("hop users %+v forwards %+v", hop, fwd)
	}
	if s.hopPending(ctx, r2rec) || r2rec.SubHash == "" {
		t.Fatal("the extra relay was not redeployed by itself")
	}
	sub, err := e.st.GetSubscriber(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.buildProfile(ctx, sub, "", "")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := e.pair(exit)
	v := e.variants(exit)[0]
	if len(p.Proxies) != 1 || p.Proxies[0].NodeID != src.ID || len(p.Proxies[0].Alts) != 1 {
		t.Fatalf("profile: %+v", p.Proxies)
	}
	a := p.Proxies[0].Alts[0]
	if a.NodeID != v.ID || a.Via == nil || a.Via.ID != r2 || a.Via.Outbound == nil || a.Fwd == nil || a.Fwd.Outbound == nil {
		t.Fatalf("alt: %+v", a)
	}
	clash, _ := e.preview(alice, subscribe.TargetClash)
	if !strings.Contains(clash, v.Name) || !strings.Contains(clash, "中转 · 丽萨美国") {
		t.Fatalf("clash:\n%s", clash)
	}
	links, _ := e.preview(alice, subscribe.TargetLinks)
	if l := strings.Split(links, "\n"); len(l) != 3 || !strings.Contains(l[1], "@127.0.0.3:") { // node, alt (转发端口 of 丽萨美国), 直连
		t.Fatalf("links:\n%s", links)
	}
	views, err := s.subscriberViews(ctx, nil, []model.Subscriber{sub})
	if err != nil {
		t.Fatal(err)
	}
	if views[0].ViaNodes != 1 || views[0].ViaAltNodes != 1 || len(views[0].ViaAltFwdMissing) != 0 || len(views[0].ViaPending) != 0 {
		t.Fatalf("view: %+v", views[0])
	}
	// taken off: the extra relay loses them again
	e.put(exit, map[string]any{"viaExtraIds": []int64{}})
	r2rec = e.relay(r2)
	if hop, _ := s.hopUsers(ctx, r2rec, false); len(hop) != 0 || s.hopPending(ctx, r2rec) {
		t.Fatalf("still on the extra relay: %+v", hop)
	}
	if after := e.relay(rl); after.SubHash != before.SubHash {
		t.Fatal("the primary relay changed")
	}
}

// The deploy's node ids (delay test, verify) and the health check go by the
// node each inbound generated, never its 「· 经 X」 variant or 「· 直连」 twin,
// although those have higher ids; the variants are delay-tested apart.
func TestSourceNodeIDs(t *testing.T) {
	srv, other := int64(5), int64(6)
	p := func(v int64) *int64 { return &v }
	nodes := []model.Node{
		{ID: 1, ServerID: p(srv), ServerInbound: "a", Enabled: true},
		{ID: 2, ServerID: p(srv), ServerInbound: "b", Enabled: false},
		{ID: 3, ServerID: p(other), ServerInbound: "a", Enabled: true},
		{ID: 4, ServerID: p(srv), ServerInbound: "a", Enabled: true, ViaTwin: true, RelayID: p(9)},
		{ID: 5, ServerID: p(srv), ServerInbound: "a", Enabled: true, DirectTwin: true},
		{ID: 6, ServerID: p(srv), ServerInbound: "b", Enabled: true, ViaTwin: true, RelayID: p(9)},
		{ID: 7, ServerID: p(srv), ServerInbound: "b", Enabled: false, ViaTwin: true, RelayID: p(8)},
		{ID: 8, Enabled: true}, // imported
	}
	if got := sourceNodeIDs(nodes, srv, false, 0); len(got) != 2 || got["a"] != 1 || got["b"] != 2 {
		t.Fatalf("deploy: %v", got)
	}
	if got := sourceNodeIDs(nodes, srv, true, maxHealthNodes); len(got) != 1 || got["a"] != 1 {
		t.Fatalf("health check: %v", got)
	}
	if got := sourceNodeIDs(nodes, srv, false, 1); len(got) != 1 {
		t.Fatalf("max: %v", got)
	}
	if got := variantNodeIDs(nodes, srv); len(got) != 2 || got[variantDelayKey(4)] != 4 || got[variantDelayKey(6)] != 6 {
		t.Fatalf("variants: %v", got)
	}
	if !strings.HasPrefix(variantDelayKey(4), "~") {
		t.Fatal("a variant key could be an inbound key")
	}
}

// An extra relay that is not deployed for the exit yet: its alts are left
// out of the subscription (never chained through a 订阅中转 that does not
// let them through, never direct), and the subscriber view tells it apart
// from the main relay.
func TestViaExtrasNotCarriedYet(t *testing.T) {
	e, exit, _, r2, alice := extraEnv(t)
	ctx := context.Background()
	s := e.s()
	// 丽萨美国 is the relay of another exit: a 订阅中转 alice has a key for
	exit2 := e.mkServer(map[string]any{"name": "出口2", "host": "127.0.0.4", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": listener(t)}}}).ID
	e.srv = exit2
	e.deploy(202)
	e.idle()
	e.put(exit2, map[string]any{"viaRelayId": r2})
	if rec := e.relay(r2); s.hopPending(ctx, rec) || !relay.HopCarries(rec, exit2) || relay.HopCarries(rec, exit) {
		t.Fatal("丽萨美国 should carry 出口2 only")
	}
	// it cannot be redeployed now
	e.d.set(fmt.Errorf("连不上"))
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	if !s.hopPending(ctx, e.relay(r2)) {
		t.Fatal("丽萨美国 should wait for a deploy")
	}
	v := e.variants(exit)[0]
	clash, w := e.preview(alice, subscribe.TargetClash)
	if strings.Contains(clash, v.Name) || !strings.Contains(clash, "中转 · 丽萨美国") {
		t.Fatalf("not carried yet, but in the profile:\n%s", clash)
	}
	if !slices.ContainsFunc(w, func(x subscribe.Warning) bool { return strings.Contains(x.Message, "暂时不在订阅里") }) {
		t.Fatalf("warnings: %+v", w)
	}
	// the main relay of exit2 is pending: told about once, as the relay
	sv := e.sub(alice)
	if !slices.Equal(sv.ViaPending, []string{"丽萨美国"}) || len(sv.ViaAltPending) != 0 || sv.ViaAltNodes != 1 {
		t.Fatalf("view: pending %v alt %v", sv.ViaPending, sv.ViaAltPending)
	}
	// deployed: the alt is there, through the relay
	e.d.set(nil)
	e.retry()
	if s.hopPending(ctx, e.relay(r2)) {
		t.Fatal("丽萨美国 not deployed")
	}
	if clash, _ := e.preview(alice, subscribe.TargetClash); !strings.Contains(clash, v.Name) {
		t.Fatalf("deployed, but not in the profile:\n%s", clash)
	}
}

// The subscriber view keeps the extra relays apart from the main one: an
// extra relay that waits for its deploy is in viaAltPending, not viaPending
// (its nodes are left out, they do not go direct).
func TestViaExtrasViewApart(t *testing.T) {
	e, exit, _, r2, alice := extraEnv(t)
	e.d.set(fmt.Errorf("连不上"))
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	sv := e.sub(alice)
	if len(sv.ViaPending) != 0 || len(sv.ViaNoPort) != 0 || !slices.Equal(sv.ViaAltPending, []string{"丽萨美国"}) ||
		!slices.Equal(sv.ViaAltFwdMissing, []string{"丽萨美国"}) || len(sv.ViaAltFwdNoPort) != 0 || len(sv.ViaAltNoPort) != 0 {
		t.Fatalf("view: %+v", sv)
	}
	e.d.set(nil)
	e.retry()
	sv = e.sub(alice)
	if len(sv.ViaAltPending)+len(sv.ViaAltNoPort)+len(sv.ViaAltFwdMissing)+len(sv.ViaAltFwdNoPort) != 0 {
		t.Fatalf("deployed: %+v", sv)
	}
}

// A 「· 经 X」 variant shares the link of its node: the warning says it does
// not go through X.
func TestViaTwinShareWarning(t *testing.T) {
	e, exit, _, r2, _ := extraEnv(t)
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}})
	v := e.variants(exit)[0]
	var res struct {
		Warning string `json:"warning"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/nodes/%d/share", v.ID), nil), 200).json(t, &res)
	if !strings.Contains(res.Warning, "不经过「丽萨美国」") || strings.Contains(res.Warning, shareWarnViaRelay) {
		t.Fatalf("warning: %q", res.Warning)
	}
}
