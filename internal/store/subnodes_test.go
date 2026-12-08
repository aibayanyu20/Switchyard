package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	"switchyard/internal/model"
)

func mkPickSub(t *testing.T, s *Store, x model.Subscriber) model.Subscriber {
	t.Helper()
	x.TokenSealed, x.TokenHash, x.Enabled = []byte{1}, "h-"+x.Name, true
	got, err := s.SaveSubscriber(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func getSub(t *testing.T, s *Store, id int64) model.Subscriber {
	t.Helper()
	x, err := s.GetSubscriber(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// v0.31: a database before 选择节点 migrates with every subscriber as it
// was: same servers, pick_nodes 0, no nodes.
func TestMigrationPickNodes(t *testing.T) {
	s, path := newStore(t)
	srv := mkServer(t, s, "东京", "198.51.100.1")
	all := mkPickSub(t, s, model.Subscriber{Name: "all", AllServers: true})
	some := mkPickSub(t, s, model.Subscriber{Name: "some", ServerIDs: []int64{srv.ID}})
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// (the v0.32 设备专用规则方案 migration is undone too, so it re-runs on top)
	for _, q := range append(slices.Clone(undoProfileCopy), `DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
		fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-5)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	subs, err := s.ListSubscribers(ctx)
	if err != nil || len(subs) != 2 {
		t.Fatalf("%+v %v", subs, err)
	}
	a, b := subs[0], subs[1]
	if a.ID != all.ID || !a.AllServers || a.PickNodes || a.NodeIDs == nil || len(a.NodeIDs) != 0 || len(a.ServerIDs) != 0 {
		t.Fatalf("all: %+v", a)
	}
	if b.ID != some.ID || b.AllServers || b.PickNodes || len(b.NodeIDs) != 0 || !slices.Equal(b.ServerIDs, []int64{srv.ID}) || len(b.Picks) != 0 {
		t.Fatalf("some: %+v", b)
	}
}

// 选择节点: the chosen node ids are kept ascending, the servers derived, the
// route of each pick known; other modes clear them; a node that goes
// leaves the list.
func TestSubscriberPickNodes(t *testing.T) {
	s, _ := newStore(t)
	e := mkServer(t, s, "东京", "198.51.100.1")
	e2 := mkServer(t, s, "大阪", "198.51.100.2")
	a := mkRelayAt(t, s, "香港", "203.0.113.1")
	b := mkRelayAt(t, s, "丽萨", "203.0.113.2")
	if _, err := s.SetServerConfig(ctx, e.ID, extraConfig(e, &a.ID, b.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, e.ID, []GeneratedNode{genNode("x", 1, &a.ID), genNode("y", 2, &a.ID)}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, e2.ID, []GeneratedNode{genNode("z", 3, nil)}); err != nil {
		t.Fatal(err)
	}
	src, v := sourcesOf(t, s, e.ID), variantsOf(t, s, e.ID)
	_, tw := twinsOf(t, s, e.ID)
	z := sourcesOf(t, s, e2.ID)["z"]
	vx, tx, x, y := v[viaKey{"x", b.ID}], tw["x"], src["x"], src["y"]
	if vx.ID == 0 || tx.ID == 0 || x.ID == 0 || z.ID == 0 {
		t.Fatalf("nodes: %+v %+v %+v", src, v, tw)
	}

	// servers mode with node ids given: nothing is kept of them
	sub := mkPickSub(t, s, model.Subscriber{Name: "bob", ServerIDs: []int64{e.ID}, NodeIDs: []int64{x.ID}})
	if sub.PickNodes || len(sub.NodeIDs) != 0 || !slices.Equal(sub.ServerIDs, []int64{e.ID}) {
		t.Fatalf("servers: %+v", sub)
	}

	sub.PickNodes, sub.NodeIDs, sub.ServerIDs = true, []int64{z.ID, tx.ID, vx.ID, x.ID}, []int64{999}
	sub, err := s.SaveSubscriber(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{x.ID, tx.ID, vx.ID, z.ID}
	slices.Sort(want)
	if !sub.PickNodes || !slices.Equal(sub.NodeIDs, want) || !slices.Equal(sub.ServerIDs, []int64{e.ID, e2.ID}) {
		t.Fatalf("nodes: %+v", sub)
	}
	routes := map[int64]int64{}
	for _, p := range sub.Picks {
		routes[p.NodeID] = p.RelayID
	}
	if routes[x.ID] != a.ID || routes[vx.ID] != b.ID || routes[tx.ID] != 0 || routes[z.ID] != 0 || len(routes) != 4 {
		t.Fatalf("routes: %+v", sub.Picks)
	}
	if !sub.UsesServer(e.ID) || !sub.UsesVia(e.ID, a.ID) || !sub.UsesVia(e.ID, b.ID) || sub.UsesServer(999) || !sub.PicksNode(tx.ID) || sub.PicksNode(y.ID) {
		t.Fatalf("scope: %+v", sub)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriber_servers WHERE subscriber_id=?`, sub.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("servers written in node mode: %d %v", n, err)
	}
	// ListSubscribers agrees
	subs, err := s.ListSubscribers(ctx)
	if err != nil || len(subs) != 1 || !slices.Equal(subs[0].NodeIDs, want) || len(subs[0].Picks) != 4 {
		t.Fatalf("list: %+v %v", subs, err)
	}

	// an unknown node
	bad := sub
	bad.NodeIDs = []int64{x.ID, 99999}
	if _, err := s.SaveSubscriber(ctx, bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	if got := getSub(t, s, sub.ID); !slices.Equal(got.NodeIDs, want) {
		t.Fatalf("a failed save changed the picks: %+v", got)
	}

	// promotion: the main and the extra relay swap; the ids stay and each
	// pick follows its route
	if _, err := s.SetServerConfig(ctx, e.ID, extraConfig(e, &b.ID, a.ID)); err != nil {
		t.Fatal(err)
	}
	got := getSub(t, s, sub.ID)
	if !slices.Equal(got.NodeIDs, want) {
		t.Fatalf("promotion: %+v", got.NodeIDs)
	}
	for _, p := range got.Picks {
		if p.NodeID == x.ID && p.RelayID != a.ID || p.NodeID == vx.ID && p.RelayID != b.ID {
			t.Fatalf("route did not follow: %+v", got.Picks)
		}
	}
	if _, err := s.SetServerConfig(ctx, e.ID, extraConfig(e, &a.ID, b.ID)); err != nil {
		t.Fatal(err)
	}

	// 保留直连 off: the twin goes, and so does its pick
	off := false
	c := extraConfig(e, &a.ID, b.ID)
	c.KeepDirect = &off
	if _, err := s.SetServerConfig(ctx, e.ID, c); err != nil {
		t.Fatal(err)
	}
	want = slices.DeleteFunc(want, func(id int64) bool { return id == tx.ID })
	if got := getSub(t, s, sub.ID); !slices.Equal(got.NodeIDs, want) {
		t.Fatalf("twin gone: %+v", got.NodeIDs)
	}
	// the extra relay removed: the variant goes
	c = extraConfig(e, &a.ID)
	c.KeepDirect = &off
	if _, err := s.SetServerConfig(ctx, e.ID, c); err != nil {
		t.Fatal(err)
	}
	want = slices.DeleteFunc(want, func(id int64) bool { return id == vx.ID })
	if got := getSub(t, s, sub.ID); !slices.Equal(got.NodeIDs, want) {
		t.Fatalf("variant gone: %+v", got.NodeIDs)
	}
	// the server deleted: its nodes go, and its server with them
	if err := s.DeleteRelay(ctx, e.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := getSub(t, s, sub.ID); !slices.Equal(got.NodeIDs, []int64{z.ID}) || !slices.Equal(got.ServerIDs, []int64{e2.ID}) || !got.PickNodes {
		t.Fatalf("server gone: %+v", got)
	}
	if err := s.DeleteRelay(ctx, e2.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := getSub(t, s, sub.ID); len(got.NodeIDs) != 0 || len(got.ServerIDs) != 0 || !got.PickNodes || got.UsesServer(e2.ID) {
		t.Fatalf("no node left: %+v", got)
	}

	// back to 全部 / 选择服务器: the picks are cleared
	e3 := mkServer(t, s, "首尔", "198.51.100.3")
	if _, _, _, err := s.UpsertServerNodes(ctx, e3.ID, []GeneratedNode{genNode("w", 4, nil)}); err != nil {
		t.Fatal(err)
	}
	w := sourcesOf(t, s, e3.ID)["w"]
	sub = getSub(t, s, sub.ID)
	sub.NodeIDs = []int64{w.ID}
	if sub, err = s.SaveSubscriber(ctx, sub); err != nil || !slices.Equal(sub.NodeIDs, []int64{w.ID}) {
		t.Fatalf("%+v %v", sub, err)
	}
	sub.AllServers = true
	if sub, err = s.SaveSubscriber(ctx, sub); err != nil || sub.PickNodes || len(sub.NodeIDs) != 0 || len(sub.ServerIDs) != 0 {
		t.Fatalf("all: %+v %v", sub, err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriber_nodes`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("picks left: %d %v", n, err)
	}
	sub.AllServers, sub.PickNodes, sub.NodeIDs = false, true, []int64{w.ID}
	if sub, err = s.SaveSubscriber(ctx, sub); err != nil || !sub.PickNodes {
		t.Fatalf("%+v %v", sub, err)
	}
	sub.PickNodes, sub.ServerIDs = false, []int64{e3.ID}
	if sub, err = s.SaveSubscriber(ctx, sub); err != nil || sub.PickNodes || len(sub.NodeIDs) != 0 || !slices.Equal(sub.ServerIDs, []int64{e3.ID}) {
		t.Fatalf("servers: %+v %v", sub, err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriber_nodes`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("picks left: %d %v", n, err)
	}
	// deleting the subscriber
	sub.PickNodes, sub.NodeIDs = true, []int64{w.ID}
	if sub, err = s.SaveSubscriber(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSubscriber(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriber_nodes`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("picks left: %d %v", n, err)
	}
}
