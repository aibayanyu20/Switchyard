package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"switchyard/internal/store"
)

// trafficRig drives an activity tracker and a traffic accumulator the way
// pollActivity does, with a controlled clock.
type trafficRig struct {
	t       *testing.T
	act     *activityTracker
	acc     *trafficAcc
	now     time.Time
	relayOf map[int64]int64
}

func newTrafficRig(t *testing.T, st *store.Store) *trafficRig {
	r := &trafficRig{t: t, act: newActivityTracker(), now: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	r.acc = newTrafficAcc(st, func() time.Time { return r.now })
	return r
}

func (r *trafficRig) poll(up, down int64, conns ...clashConnection) bool {
	tp := newTrafficPoll(r.relayOf)
	r.act.recordPoll(r.now, conns, nil, tp)
	return r.acc.record(context.Background(), r.now, up, down, len(conns), tp)
}

func (r *trafficRig) fail() {
	r.act.fail()
	r.acc.fail()
}

func conn(id string, chains []string, rule string, up, down int64) clashConnection {
	return clashConnection{ID: id, Chains: chains, Rule: rule, Upload: up, Download: down, Metadata: clashMetadata{Type: "mixed/in-proxy"}}
}

// Attribution: node exits, a failover selector credits its active member
// (chains[0]), a node dialled through a relay credits the relay's hop, direct
// is split out, and what no live connection explains is the residual.
func TestTrafficAttribution(t *testing.T) {
	r := newTrafficRig(t, nil)
	r.relayOf = map[int64]int64{1: 7}
	a := conn("a", []string{"node-1"}, "auth_user=d1 => route(node-1)", 10, 100)
	r.poll(100, 1000, a)
	g := r.acc.gatewayLive(2)
	if !g.Available || g.UpRate != 0 || g.Today.Up != 0 {
		t.Fatalf("first poll must only set the baseline: %+v", g)
	}
	if n := r.acc.nodesLive(2).Nodes["node:1"]; n.Connections != 1 || n.UpRate != 0 {
		t.Fatalf("first poll node %+v", n)
	}

	r.now = r.now.Add(2 * time.Second)
	a.Upload, a.Download = 60, 600 // +50 / +500
	b := conn("b", []string{"node-2", "fo-abc"}, "auth_user=d1 => route(fo-abc)", 20, 200)
	c := conn("c", []string{"direct"}, "auth_user=d2 => route(direct)", 10, 100)
	d := conn("d", []string{"dns-out"}, "", 999, 999) // unknown outbound: residual only
	r.poll(300, 3000, a, b, c, d)

	g = r.acc.gatewayLive(2)
	if g.UpRate != 100 || g.DownRate != 1000 || g.Connections != 4 {
		t.Fatalf("gateway %+v", g)
	}
	if g.Split.Direct != (rateJSON{5, 50}) || g.Split.Proxied != (rateJSON{35, 350}) || g.Split.Other != (rateJSON{60, 600}) {
		t.Fatalf("split %+v", g.Split)
	}
	if g.Today != (upDown{200, 2000}) {
		t.Fatalf("today %+v", g.Today)
	}
	nl := r.acc.nodesLive(2)
	if n := nl.Nodes["node:1"]; n.UpRate != 25 || n.DownRate != 250 || n.Today != (upDown{50, 500}) || n.Hop != nil {
		t.Fatalf("node:1 %+v", n)
	}
	if n := nl.Nodes["node:2"]; n.UpRate != 10 || n.Today != (upDown{20, 200}) {
		t.Fatalf("failover member node:2 %+v", n)
	}
	for ref := range nl.Nodes {
		if ref == "fo-abc" || ref == "" {
			t.Fatalf("selector credited: %v", ref)
		}
	}
	if n := nl.Nodes["relay:7"]; n.Hop == nil || n.Hop.UpRate != 25 || n.Hop.Today != (upDown{50, 500}) || n.Today != (upDown{}) {
		t.Fatalf("relay hop %+v %+v", n, n.Hop)
	}
	if n := nl.Nodes["direct"]; n.Today != (upDown{10, 100}) {
		t.Fatalf("direct %+v", n)
	}
	if nl.Unattributed.UpRate != 60 || nl.Unattributed.Today != (upDown{120, 1200}) {
		t.Fatalf("residual %+v", nl.Unattributed)
	}
	// Hop bytes never reach the gateway split.
	p := r.acc.pendingCopy()
	var gw store.GatewayBucket
	for _, x := range p.Gateway {
		gw.Add(x)
	}
	if gw != (store.GatewayBucket{Up: 200, Down: 2000, DirectUp: 10, DirectDown: 100, ProxiedUp: 70, ProxiedDown: 700}) {
		t.Fatalf("pending gateway %+v", gw)
	}

	// sing-box restarted: its totals start over, the new total is all new.
	r.now = r.now.Add(2 * time.Second)
	r.poll(50, 500)
	if g := r.acc.gatewayLive(2); g.Today != (upDown{250, 2500}) || g.UpRate != 25 {
		t.Fatalf("after restart %+v", g)
	}

	// A failed poll keeps the totals baseline but the next poll's
	// connection deltas count nothing (long-lived connections would be
	// re-counted); the exact total lands in the residual.
	r.fail()
	if g := r.acc.gatewayLive(2); g.Available || g.UpRate != 0 {
		t.Fatalf("failed poll %+v", g)
	}
	r.now = r.now.Add(2 * time.Second)
	big := conn("z", []string{"node-1"}, "auth_user=d1 => route(node-1)", 5000, 5000)
	r.poll(60, 600, big)
	nl = r.acc.nodesLive(2)
	if n := nl.Nodes["node:1"]; n.Today != (upDown{50, 500}) || n.UpRate != 0 {
		t.Fatalf("node after fail %+v", n)
	}
	if nl.Unattributed.Today != (upDown{180, 1800}) { // 120 + 50 (restart poll) + 10
		t.Fatalf("residual after fail %+v", nl.Unattributed)
	}
}

// The counter state stored with a flush bridges a switchyard restart while
// sing-box kept running; a smaller total means sing-box restarted too.
func TestTrafficRestartBridgeAndFlush(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	r := newTrafficRig(t, st)
	r.poll(1000, 10000)
	r.now = r.now.Add(2 * time.Second)
	r.poll(1100, 11000)
	if err := r.acc.flush(ctx); err != nil {
		t.Fatal(err)
	}
	// A second flush with nothing pending must not double anything.
	if err := r.acc.flush(ctx); err != nil {
		t.Fatal(err)
	}
	b, _ := st.GatewayTrafficSince(ctx, r.now.Add(-time.Hour))
	if b.Up != 100 || b.Down != 1000 {
		t.Fatalf("flushed %+v", b)
	}

	// Restart, sing-box kept running: Δ = current − saved.
	r2 := newTrafficRig(t, st)
	r2.now = r.now.Add(30 * time.Second)
	r2.poll(1150, 11500)
	if g := r2.acc.gatewayLive(2); g.Today != (upDown{150, 1500}) {
		t.Fatalf("bridged today %+v", g.Today)
	}
	if err := r2.acc.flush(ctx); err != nil {
		t.Fatal(err)
	}
	// Restart, sing-box restarted too (total below the saved one): Δ = current.
	r3 := newTrafficRig(t, st)
	r3.now = r2.now.Add(30 * time.Second)
	r3.poll(40, 400)
	if g := r3.acc.gatewayLive(2); g.Today != (upDown{190, 1900}) {
		t.Fatalf("after sing-box restart today %+v", g.Today)
	}

	// Pending survives a failed write and is merged into the next flush.
	bad, err := store.Open(filepath.Join(dir, "bad.db"))
	if err != nil {
		t.Fatal(err)
	}
	rb := newTrafficRig(t, bad)
	rb.poll(10, 10)
	rb.now = rb.now.Add(2 * time.Second)
	rb.poll(20, 30)
	bad.Close()
	if err := rb.acc.flush(ctx); err == nil {
		t.Fatal("flush on a closed store must fail")
	}
	if p := rb.acc.pendingCopy(); len(p.Gateway) != 1 {
		t.Fatalf("pending lost: %+v", p)
	}
	rb.acc.st = st
	if err := rb.acc.flush(ctx); err != nil {
		t.Fatal(err)
	}
	b2, _ := st.GatewayTrafficSince(ctx, r.now.Add(-time.Hour))
	if b2.Up != 160 || b2.Down != 1520 { // r2's 150/1500 + rb's 10/20 (r3 never flushed)
		t.Fatalf("merged flush %+v", b2)
	}
}

// An hour change reports a rollover so the poller flushes.
func TestTrafficHourRollover(t *testing.T) {
	r := newTrafficRig(t, nil)
	r.now = time.Date(2026, 11, 30, 10, 59, 58, 0, time.UTC)
	if r.poll(1, 1) {
		t.Fatal("first poll is no rollover")
	}
	r.now = r.now.Add(time.Second)
	if r.poll(2, 2) {
		t.Fatal("same hour")
	}
	r.now = r.now.Add(2 * time.Second)
	if !r.poll(3, 3) {
		t.Fatal("hour changed")
	}
}

// REST: totals, node rows (names, residual label) and series include the
// unflushed deltas; a bad ref is rejected.
func TestTrafficREST(t *testing.T) {
	e := newAuthedEnv(t)
	n := e.mkNode("东京-1")
	e.srv.traffic.now = func() time.Time { return time.Now() }
	ctx := context.Background()
	now := time.Now()
	tp := newTrafficPoll(nil)
	e.srv.act.recordPoll(now, nil, nil, tp)
	e.srv.traffic.record(ctx, now, 100, 100, 0, tp)
	later := now.Add(2 * time.Second)
	c := conn("a", []string{"node-" + itoa(n)}, "", 40, 400)
	tp = newTrafficPoll(nil)
	e.srv.act.recordPoll(later, []clashConnection{c}, nil, tp)
	tp2 := newTrafficPoll(nil)
	c.Upload, c.Download = 90, 900
	later2 := later.Add(2 * time.Second)
	e.srv.traffic.record(ctx, later, 100, 100, 1, tp)
	e.srv.act.recordPoll(later2, []clashConnection{c}, nil, tp2)
	e.srv.traffic.record(ctx, later2, 200, 1100, 1, tp2)

	var gw struct {
		Step   int64 `json:"step"`
		Points []struct {
			Up, Down int64
		} `json:"points"`
		Totals map[string]upDown `json:"totals"`
	}
	e.mustStatus(e.do("GET", "/api/traffic/gateway?range=24h", nil), 200).json(t, &gw)
	if gw.Step != 3600 || gw.Totals["range"] != (upDown{100, 1000}) || gw.Totals["today"] != (upDown{100, 1000}) || gw.Totals["month"].Down != 1000 {
		t.Fatalf("gateway %+v", gw)
	}
	var nodes struct {
		Rows []nodeTrafficRow `json:"rows"`
	}
	e.mustStatus(e.do("GET", "/api/traffic/nodes?range=7d", nil), 200).json(t, &nodes)
	byRef := map[string]nodeTrafficRow{}
	for _, r := range nodes.Rows {
		byRef[r.Ref] = r
	}
	ref := "node:" + itoa(n)
	if r := byRef[ref]; r.Name != "东京-1" || r.Kind != "node" || r.Up != 90 || r.Down != 900 || r.Today.Down != 900 {
		t.Fatalf("node row %+v (%+v)", r, nodes.Rows)
	}
	if r := byRef["unattributed"]; r.Name != "短连接 / 未归属" || r.Up != 50 || r.Down != 500 {
		t.Fatalf("residual row %+v", r)
	}
	var series struct {
		Points []store.NodeTrafficPoint `json:"points"`
	}
	e.mustStatus(e.do("GET", "/api/traffic/nodes/series?ref="+ref+"&range=24h", nil), 200).json(t, &series)
	var sd int64
	for _, p := range series.Points {
		sd += p.Down
	}
	if len(series.Points) == 0 || sd != 900 { // (two points across an hour change)
		t.Fatalf("series %+v", series)
	}
	e.mustStatus(e.do("GET", "/api/traffic/nodes/series?ref=fo-x", nil), 400)
	var live map[string]json.RawMessage
	e.mustStatus(e.do("GET", "/api/traffic/live?fast=1", nil), 200).json(t, &live)
	if _, ok := live["gateway"]; !ok || live["nodes"] == nil {
		t.Fatalf("live %s", live)
	}
	if e.srv.activityIntervalSec() != 2 {
		t.Fatal("?fast=1 must renew the fast lease")
	}
}

// The last bytes of a connection that closed since the previous poll are
// only in sing-box's totals: they go to the node (and device) the closed
// connection used, weighted by its last window, not to 短连接 / 未归属 — also
// when no connection is left. A sing-box restart credits nothing.
func TestTrafficVanishedCredit(t *testing.T) {
	r := newTrafficRig(t, nil)
	a := conn("a", []string{"node-1"}, "auth_user=d1 => route(node-1)", 0, 0)
	b := conn("b", []string{"node-2"}, "auth_user=d2 => route(node-2)", 0, 0)
	r.poll(0, 0, a, b)
	r.now = r.now.Add(2 * time.Second)
	a.Download, b.Download = 3000, 1000
	r.poll(0, 4000, a, b)

	// both close; sing-box counted 8000 more bytes down meanwhile
	r.now = r.now.Add(2 * time.Second)
	tp := newTrafficPoll(nil)
	r.act.recordPoll(r.now, nil, nil, tp)
	r.acc.record(context.Background(), r.now, 0, 12000, 0, tp)
	r.act.creditVanished(tp.deviceShares, tp.el)

	nl := r.acc.nodesLive(2)
	n1, n2 := nl.Nodes["node:1"], nl.Nodes["node:2"]
	// weights: a moved 3000 (+1), b 1000 (+1) in their last window
	if n1.Today.Down+n2.Today.Down != 12000 || n1.Today.Down < 8990 || n1.Today.Down > 9010 {
		t.Fatalf("node credit %+v %+v", n1, n2)
	}
	if nl.Unattributed.Today != (upDown{}) || nl.Unattributed.DownRate != 0 {
		t.Fatalf("residual %+v", nl.Unattributed)
	}
	if n1.DownRate < 2990 || n1.DownRate > 3010 {
		t.Fatalf("node:1 rate %+v", n1)
	}
	r.act.mu.Lock()
	d1, d2 := r.act.live["d1"], r.act.live["d2"]
	r.act.mu.Unlock()
	if d1.downRate < 2990 || d1.downRate > 3010 || d2.downRate < 990 || d2.downRate > 1010 || d1.conns != 0 {
		t.Fatalf("device rates %+v %+v", d1, d2)
	}

	// nothing closed: the residual stays unattributed
	r.now = r.now.Add(2 * time.Second)
	r.poll(0, 12500)
	if u := r.acc.nodesLive(2).Unattributed; u.Today != (upDown{0, 500}) {
		t.Fatalf("plain residual %+v", u)
	}

	// sing-box restart (totals went down) with a connection closing: no credit
	c := conn("c", []string{"node-1"}, "auth_user=d1 => route(node-1)", 0, 0)
	r.now = r.now.Add(2 * time.Second)
	r.poll(0, 12600, c)
	r.now = r.now.Add(2 * time.Second)
	c.Download = 50
	r.poll(0, 12700, c)
	before := r.acc.nodesLive(2).Nodes["node:1"].Today
	r.now = r.now.Add(2 * time.Second)
	r.poll(0, 300)
	if got := r.acc.nodesLive(2).Nodes["node:1"].Today; got != before {
		t.Fatalf("restart credited node:1: %+v -> %+v", before, got)
	}
}
