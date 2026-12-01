package store

import (
	"slices"
	"testing"
	"time"
)

// v0.16: flushes add (+=) into the hourly buckets, the node daily rollup
// follows, the counter state rides along, and everything survives reopen.
func TestAddTrafficAccumulatesAndPersists(t *testing.T) {
	s, path := newStore(t)
	h := time.Now().UTC().Truncate(time.Hour)
	b := TrafficBatch{
		Gateway: map[int64]GatewayBucket{h.Unix(): {Up: 10, Down: 100, DirectUp: 1, DirectDown: 10, ProxiedUp: 5, ProxiedDown: 50}},
		Nodes: map[NodeHourKey]NodeBucket{
			{Ref: "node:1", Hour: h.Unix()}:  {Up: 5, Down: 50},
			{Ref: "relay:2", Hour: h.Unix()}: {HopUp: 5, HopDown: 50},
		},
		Host: map[int64]HostBucket{h.Unix(): {Iface: "eth0", RX: 7, TX: 3}},
	}
	st := &TrafficState{GwUp: 1000, GwDown: 2000, GwOK: true, HostIface: "eth0", HostBootID: "b1", HostRx: 70, HostTx: 30, HostOK: true, At: h}
	for range 2 {
		if err := s.AddTraffic(ctx, b, st); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	g, err := s2.GatewayTrafficSince(ctx, h)
	if err != nil || g != (GatewayBucket{Up: 20, Down: 200, DirectUp: 2, DirectDown: 20, ProxiedUp: 10, ProxiedDown: 100}) {
		t.Fatalf("gateway %+v %v", g, err)
	}
	pts, err := s2.GatewayTraffic(ctx, h.Add(-time.Hour), h.Add(time.Hour), 86400)
	if err != nil || len(pts) != 1 || pts[0].Up != 20 || !pts[0].At.Equal(time.Unix(h.Unix()/86400*86400, 0)) {
		t.Fatalf("daily gateway %+v %v", pts, err)
	}
	tot, err := s2.NodeTrafficTotals(ctx, h, h.Add(time.Hour))
	if err != nil || tot["node:1"] != (NodeBucket{Up: 10, Down: 100}) || tot["relay:2"] != (NodeBucket{HopUp: 10, HopDown: 100}) {
		t.Fatalf("nodes %+v %v", tot, err)
	}
	// daily rollup (a range older than the hourly retention reads it)
	old, err := s2.NodeTrafficTotals(ctx, h.Add(-90*24*time.Hour), h.Add(24*time.Hour))
	if err != nil || old["node:1"] != (NodeBucket{Up: 10, Down: 100}) {
		t.Fatalf("daily nodes %+v %v", old, err)
	}
	series, err := s2.NodeTrafficSeries(ctx, "node:1", h, h.Add(time.Hour), 3600)
	if err != nil || len(series) != 1 || series[0].Down != 100 {
		t.Fatalf("series %+v %v", series, err)
	}
	rx, tx, err := s2.HostTrafficSince(ctx, h)
	if err != nil || rx != 14 || tx != 6 {
		t.Fatalf("host %d %d %v", rx, tx, err)
	}
	got, ok, err := s2.TrafficState(ctx)
	if err != nil || !ok || got.GwUp != 1000 || got.HostBootID != "b1" || !got.HostOK {
		t.Fatalf("state %+v %v %v", got, ok, err)
	}
}

func TestHostTrafficSettingsDefaultsAndRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	d, err := s.HostTrafficSettings(ctx)
	if err != nil || d.TrafficMode != "both" || !slices.Equal(d.WarnPercents, []int{80, 95}) || d.ResetDay != 1 || d.QuotaGB != 0 {
		t.Fatalf("defaults %+v %v", d, err)
	}
	if err := s.SetHostTrafficSettings(ctx, HostTrafficSettings{Iface: "eth1", QuotaGB: 200, TrafficMode: "out", WarnPercents: []int{90, 50}, ResetDay: 5}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.HostTrafficSettings(ctx)
	if got.Iface != "eth1" || got.QuotaGB != 200 || got.TrafficMode != "out" || !slices.Equal(got.WarnPercents, []int{50, 90}) || got.ResetDay != 5 {
		t.Fatalf("got %+v", got)
	}
	// an empty list stays empty (only 100% + projection alerts)
	_ = s.SetHostTrafficSettings(ctx, HostTrafficSettings{TrafficMode: "both", WarnPercents: []int{}, ResetDay: 1})
	if got, _ := s.HostTrafficSettings(ctx); got.WarnPercents == nil || len(got.WarnPercents) != 0 {
		t.Fatalf("empty thresholds %+v", got)
	}
}

func TestServerExtrasModeAndThresholds(t *testing.T) {
	s, _ := newStore(t)
	r := mkRelay(t, s, "东京")
	ex, err := s.GetServerExtras(ctx)
	if err != nil || ex[r.ID].TrafficMode != "both" || !slices.Equal(ex[r.ID].WarnPercents, []int{80, 95}) || !ex[r.ID].StatsEnabled {
		t.Fatalf("defaults %+v %v", ex[r.ID], err)
	}
	e := DefaultServerExtras()
	e.TrafficQuotaGB, e.TrafficMode, e.WarnPercents = 1000, "out", []int{95, 70}
	if err := s.SetServerExtras(ctx, r.ID, e); err != nil {
		t.Fatal(err)
	}
	ex, _ = s.GetServerExtras(ctx)
	if got := ex[r.ID]; got.TrafficQuotaGB != 1000 || got.TrafficMode != "out" || !slices.Equal(got.WarnPercents, []int{70, 95}) {
		t.Fatalf("got %+v", got)
	}
}

func TestServerTrafficSplitSince(t *testing.T) {
	s, _ := newStore(t)
	r := mkRelay(t, s, "东京")
	h := time.Now().UTC().Truncate(time.Hour)
	if err := s.UpsertUsage(ctx, r.ID, nil, []TrafficHour{{Hour: h.Unix(), RX: 3, TX: 7}, {Hour: h.Add(-2 * time.Hour).Unix(), RX: 1, TX: 1}}, h.Unix()); err != nil {
		t.Fatal(err)
	}
	split, err := s.ServerTrafficSplitSince(ctx, h.Add(-time.Hour))
	if err != nil || split[r.ID] != [2]int64{3, 7} {
		t.Fatalf("split %+v %v", split, err)
	}
	sum, _ := s.ServerTrafficSince(ctx, h.Add(-3*time.Hour))
	if sum[r.ID] != 12 {
		t.Fatalf("sum %+v", sum)
	}
}

func TestPruneTraffic(t *testing.T) {
	s, _ := newStore(t)
	old := time.Now().UTC().Add(-40 * 24 * time.Hour).Truncate(time.Hour).Unix()
	ancient := time.Now().UTC().Add(-500 * 24 * time.Hour).Truncate(time.Hour).Unix()
	b := TrafficBatch{
		Gateway: map[int64]GatewayBucket{old: {Up: 1}, ancient: {Up: 1}},
		Nodes:   map[NodeHourKey]NodeBucket{{Ref: "node:1", Hour: old}: {Up: 1}},
		Host:    map[int64]HostBucket{ancient: {RX: 1}},
	}
	if err := s.AddTraffic(ctx, b, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM node_traffic_hourly`); n != 0 {
		t.Fatalf("node hourly %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM node_traffic_daily`); n != 1 {
		t.Fatalf("node daily %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM gateway_traffic_hourly`); n != 1 {
		t.Fatalf("gateway %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM host_traffic_hourly`); n != 0 {
		t.Fatalf("host %d", n)
	}
}
