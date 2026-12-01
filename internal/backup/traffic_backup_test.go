package backup

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"switchyard/internal/store"
)

// v0.16: the gateway and node traffic tables and a server's quota mode /
// thresholds travel with a backup. 本机流量 (host rows and settings) does
// not: it is the NIC of the machine restored onto (TestRestoreKeepsHostTraffic).
func TestTrafficSurvivesRestore(t *testing.T) {
	ctx := context.Background()
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	if err := a.st.AddTraffic(ctx, store.TrafficBatch{
		Gateway: map[int64]store.GatewayBucket{h: {Up: 11, Down: 22}},
		Nodes:   map[store.NodeHourKey]store.NodeBucket{{Ref: "node:1", Hour: h}: {Up: 3, Down: 4}},
		Host:    map[int64]store.HostBucket{h: {Iface: "eth0", RX: 5, TX: 6}},
	}, &store.TrafficState{GwUp: 1, GwOK: true}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SetHostTrafficSettings(ctx, store.HostTrafficSettings{QuotaGB: 1000, TrafficMode: "out", WarnPercents: []int{70}, ResetDay: 3}); err != nil {
		t.Fatal(err)
	}
	rls, _ := a.st.ListRelays(ctx)
	if len(rls) == 0 {
		t.Fatal("addData made no relay")
	}
	e := store.DefaultServerExtras()
	e.TrafficQuotaGB, e.TrafficMode, e.WarnPercents = 500, "out", []int{90}
	if err := a.st.SetServerExtras(ctx, rls[0].ID, e); err != nil {
		t.Fatal(err)
	}

	snap, err := TakeSnapshot(ctx, a.st, a.dir, "v1.2.3", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var buf bytes.Buffer
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	b := newInstance(t, "b.example", "bob")
	if _, p, err := Stage(ctx, b.st, b.dir, bytes.NewReader(buf.Bytes()), testPW, StageOptions{}, time.Now()); err != nil || p != "" {
		t.Fatalf("stage: %v %q", err, p)
	}
	b.st.Close()
	if res, err := ApplyPending(b.dir, quiet, time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	b.reopen(t)
	since := time.Unix(h, 0)
	if g, err := b.st.GatewayTrafficSince(ctx, since); err != nil || g.Up != 11 || g.Down != 22 {
		t.Fatalf("gateway %+v %v", g, err)
	}
	if n, err := b.st.NodeTrafficTotals(ctx, since, since.Add(time.Hour)); err != nil || n["node:1"].Down != 4 {
		t.Fatalf("nodes %+v %v", n, err)
	}
	if rx, tx, err := b.st.HostTrafficSince(ctx, since); err != nil || rx != 0 || tx != 0 {
		t.Fatalf("host %d %d %v (the source machine's NIC traffic must not be restored)", rx, tx, err)
	}
	if _, ok, _ := b.st.TrafficState(ctx); ok {
		t.Fatal("the source machine's counter state must not be restored")
	}
	if hs, _ := b.st.HostTrafficSettings(ctx); hs.QuotaGB != 0 || hs.TrafficMode != "both" || !slices.Equal(hs.WarnPercents, []int{80, 95}) {
		t.Fatalf("host settings %+v (this machine's defaults expected)", hs)
	}
	ex, _ := b.st.GetServerExtras(ctx)
	if got := ex[rls[0].ID]; got.TrafficQuotaGB != 500 || got.TrafficMode != "out" || !slices.Equal(got.WarnPercents, []int{90}) {
		t.Fatalf("extras %+v", got)
	}
}
