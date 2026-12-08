package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

type viaKey struct {
	key   string
	relay int64
}

// variantsOf are the relay variants (额外中转) of server by inbound and relay.
func variantsOf(t *testing.T, s *Store, server int64) map[viaKey]model.Node {
	t.Helper()
	all, err := s.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[viaKey]model.Node{}
	for _, n := range all {
		if n.ServerID == nil || *n.ServerID != server || !n.ViaTwin {
			continue
		}
		if n.RelayID == nil || n.DirectTwin {
			t.Fatalf("variant without its relay: %+v", n)
		}
		out[viaKey{n.ServerInbound, *n.RelayID}] = n
	}
	return out
}

// sourcesOf are the source nodes of server (neither kind of twin).
func sourcesOf(t *testing.T, s *Store, server int64) map[string]model.Node {
	t.Helper()
	all, err := s.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]model.Node{}
	for _, n := range all {
		if n.ServerID != nil && *n.ServerID == server && !n.IsTwin() {
			out[n.ServerInbound] = n
		}
	}
	return out
}

func extraConfig(r model.Relay, via *int64, extra ...int64) ServerConfig {
	c := viaConfig(r, via)
	on := true
	c.KeepDirect = &on
	l := append([]int64{}, extra...)
	c.ViaExtraIDs = &l
	return c
}

// 额外中转: every source node gets a variant per extra relay, which follows
// it (outbound, names, rename of the relay), keeps its id, enabled state
// and rules, and goes with the relay; a used variant blocks that.
func TestViaTwinsSync(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "美国动态家宽", "198.51.100.1")
	p := mkRelayAt(t, s, "台湾节点", "203.0.113.1")
	r1 := mkRelayAt(t, s, "丽萨美国", "203.0.113.2")
	r2 := mkRelayAt(t, s, "日本", "203.0.113.3")
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &p.ID), genNode("b", 2, &p.ID)}); err != nil {
		t.Fatal(err)
	}
	src := sourcesOf(t, s, srv.ID)
	b := src["b"]
	b.Enabled = false
	if _, err := s.UpdateNode(ctx, b); err != nil {
		t.Fatal(err)
	}
	// extras added after the deploy: the variants come at once
	got, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID, r1.ID, r2.ID))
	if err != nil || !slices.Equal(got.ViaExtraIDs, []int64{r1.ID, r2.ID}) {
		t.Fatalf("set: %v %v", got.ViaExtraIDs, err)
	}
	v := variantsOf(t, s, srv.ID)
	_, tw := twinsOf(t, s, srv.ID)
	if len(v) != 4 || len(tw) != 2 {
		t.Fatalf("4 variants and 2 direct twins: %+v %+v", v, tw)
	}
	a1 := v[viaKey{"a", r1.ID}]
	if a1.Name != "gen a · 经 丽萨美国" || *a1.RelayID != r1.ID || !a1.Enabled || a1.Source != "美国动态家宽" ||
		string(a1.Outbound) != string(src["a"].Outbound) || v[viaKey{"b", r2.ID}].Enabled {
		t.Fatalf("variants: %+v", v)
	}
	if n := sourcesOf(t, s, srv.ID); *n["a"].RelayID != p.ID || n["a"].ID != src["a"].ID {
		t.Fatalf("sources stay on the primary: %+v", n)
	}
	// nil keeps the extras (the deploy, the Trojan takeover)
	keep := viaConfig(srv, &p.ID)
	if got, err := s.SetServerConfig(ctx, srv.ID, keep); err != nil || !slices.Equal(got.ViaExtraIDs, []int64{r1.ID, r2.ID}) {
		t.Fatalf("nil keeps: %v %v", got.ViaExtraIDs, err)
	}
	// a redeploy with the same outbound keeps the delay, another port resets it
	if err := s.SetNodeLatency(ctx, a1.ID, 42); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &p.ID), genNode("b", 2, &p.ID)}); err != nil {
		t.Fatal(err)
	}
	if x := variantsOf(t, s, srv.ID)[viaKey{"a", r1.ID}]; x.LatencyMs == nil || *x.LatencyMs != 42 {
		t.Fatalf("same outbound keeps the delay: %+v", x.LatencyMs)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, &p.ID), genNode("b", 2, &p.ID)}); err != nil {
		t.Fatal(err)
	}
	if x := variantsOf(t, s, srv.ID)[viaKey{"a", r1.ID}]; x.ID != a1.ID || x.Port != 11 || x.LatencyMs != nil {
		t.Fatalf("redeploy: %+v", x)
	}
	// the source renamed by hand, the server renamed, the relay renamed
	n := sourcesOf(t, s, srv.ID)["a"]
	n.Name = "我的A"
	if _, err := s.UpdateNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	if x := variantsOf(t, s, srv.ID)[viaKey{"a", r1.ID}]; x.Name != "我的A · 经 丽萨美国" {
		t.Fatalf("source rename: %q", x.Name)
	}
	ids, _, err := s.RenameServerNodes(ctx, srv.ID, "家宽", map[string]NodeRename{"b": {Old: "gen b", New: "家宽 b"}})
	if err != nil || !slices.Contains(ids, v[viaKey{"b", r1.ID}].ID) || variantsOf(t, s, srv.ID)[viaKey{"b", r1.ID}].Name != "家宽 b · 经 丽萨美国" {
		t.Fatalf("server rename: %v %v", ids, err)
	}
	r1.Name = "丽萨"
	if _, err := s.UpdateRelay(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if x := variantsOf(t, s, srv.ID)[viaKey{"a", r1.ID}]; x.Name != "我的A · 经 丽萨" || x.ID != a1.ID {
		t.Fatalf("relay rename: %+v", x)
	}
	// a used variant blocks taking its relay off (device, then 规则方案)
	dev := mkDevice(t, s, "tv", "tv", model.NodeRef(a1.ID))
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID, r2.ID)); !errors.As(err, new(*InboundInUseError)) {
		t.Fatalf("used variant: %v", err)
	}
	if r, _ := s.GetRelay(ctx, srv.ID); !slices.Equal(r.ViaExtraIDs, []int64{r1.ID, r2.ID}) {
		t.Fatalf("rolled back: %v", r.ViaExtraIDs)
	}
	if err := s.DeleteDevice(ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	prof, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "看视频", Rules: []model.ProfileRule{{Enabled: true,
		Match: model.RuleMatch{DomainSuffix: []string{"youtube.com"}}, Target: string(model.NodeRef(a1.ID))}}})
	if err != nil {
		t.Fatal(err)
	}
	var iu *InboundInUseError
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID, r2.ID)); !errors.As(err, &iu) || !strings.Contains(strings.Join(iu.Refs, ""), "规则方案「看视频」") {
		t.Fatalf("used by a 规则方案: %v", err)
	}
	if err := s.DeleteRuleProfile(ctx, prof.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID, r2.ID)); err != nil {
		t.Fatal(err)
	}
	v2 := variantsOf(t, s, srv.ID)
	if len(v2) != 2 || v2[viaKey{"a", r2.ID}].ID != v[viaKey{"a", r2.ID}].ID {
		t.Fatalf("only the R1 variants go: %+v", v2)
	}
	// 保留直连节点 off leaves the variants
	off := false
	c := extraConfig(srv, &p.ID, r2.ID)
	c.KeepDirect = &off
	if _, err := s.SetServerConfig(ctx, srv.ID, c); err != nil {
		t.Fatal(err)
	}
	if _, tw := twinsOf(t, s, srv.ID); len(tw) != 0 || len(variantsOf(t, s, srv.ID)) != 2 {
		t.Fatalf("keepDirect off: %+v", tw)
	}
	// no primary relay: no variants either
	c = extraConfig(srv, nil)
	if _, err := s.SetServerConfig(ctx, srv.ID, c); err != nil {
		t.Fatal(err)
	}
	if v := variantsOf(t, s, srv.ID); len(v) != 0 {
		t.Fatalf("no relay: %+v", v)
	}
}

// An extra relay made the primary one swaps roles with it: every node id
// keeps its route, the primary name moves to the primary route.
func TestViaTwinsPromotion(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "美国动态家宽", "198.51.100.1")
	p := mkRelayAt(t, s, "台湾节点", "203.0.113.1")
	r := mkRelayAt(t, s, "丽萨美国", "203.0.113.2")
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID, r.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &p.ID)}); err != nil {
		t.Fatal(err)
	}
	src, v := sourcesOf(t, s, srv.ID)["a"], variantsOf(t, s, srv.ID)[viaKey{"a", r.ID}]
	_, tw := twinsOf(t, s, srv.ID)
	if err := s.SetNodeLatency(ctx, src.ID, 50); err != nil {
		t.Fatal(err)
	}
	route := func() map[int64]int64 {
		out := map[int64]int64{}
		all, _ := s.ListNodes(ctx)
		for _, n := range all {
			if n.RelayID != nil {
				out[n.ID] = *n.RelayID
			}
		}
		return out
	}
	before := route()
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &r.ID, p.ID)); err != nil {
		t.Fatal(err)
	}
	if after := route(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("routes changed: %v → %v", before, after)
	}
	ns, vs := sourcesOf(t, s, srv.ID)["a"], variantsOf(t, s, srv.ID)
	_, tw2 := twinsOf(t, s, srv.ID)
	if ns.ID != v.ID || ns.Name != "gen a" || len(vs) != 1 || vs[viaKey{"a", p.ID}].ID != src.ID ||
		vs[viaKey{"a", p.ID}].Name != "gen a · 经 台湾节点" || tw2["a"].ID != tw["a"].ID {
		t.Fatalf("swapped: %+v %+v %+v", ns, vs, tw2)
	}
	if x := vs[viaKey{"a", p.ID}]; x.LatencyMs == nil || *x.LatencyMs != 50 {
		t.Fatalf("the route kept its delay: %+v", x.LatencyMs)
	}
	// a promotion that drops the old primary removes its rows (here the
	// node through 丽萨美国, now the source), unless used
	dev := mkDevice(t, s, "tv", "tv", model.NodeRef(ns.ID))
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID)); !errors.As(err, new(*InboundInUseError)) {
		t.Fatalf("used old source: %v", err)
	}
	if err := s.DeleteDevice(ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &p.ID)); err != nil {
		t.Fatal(err)
	}
	if ns, vs := sourcesOf(t, s, srv.ID)["a"], variantsOf(t, s, srv.ID); ns.ID != src.ID || len(vs) != 0 || *ns.RelayID != p.ID {
		t.Fatalf("back without the extra: %+v %+v", ns, vs)
	}
}

// relayRefParts names the exits that list a relay as an extra one, deployed
// or not; detaching never makes generated nodes direct.
func TestViaExtraRelayRefs(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "美国动态家宽", "198.51.100.1")
	plain := mkServer(t, s, "没部署", "198.51.100.2")
	p := mkRelayAt(t, s, "台湾节点", "203.0.113.1")
	r := mkRelayAt(t, s, "丽萨美国", "203.0.113.2")
	for _, x := range []model.Relay{srv, plain} {
		if _, err := s.SetServerConfig(ctx, x.ID, extraConfig(x, &p.ID, r.ID)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &p.ID)}); err != nil {
		t.Fatal(err)
	}
	parts := refParts(t, s, func(tx *sql.Tx) ([]string, error) { return relayRefParts(ctx, tx, r.ID) })
	if !slices.Contains(parts, "「服务器 美国动态家宽 的额外中转」") || !slices.Contains(parts, "「服务器 没部署 的额外中转」") {
		t.Fatalf("refs: %v", parts)
	}
	if err := s.DeleteRelay(ctx, r.ID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete: %v", err)
	}
	// the list emptied behind the store's back: the variant rows are still
	// there, and detach leaves them alone (the FK refuses the delete)
	if _, err := s.db.Exec(`UPDATE relays SET via_extra='[]'`); err != nil {
		t.Fatal(err)
	}
	own := mkNode(t, s, "自己的", "")
	if _, err := s.SetNodesRelay(ctx, []int64{own.ID}, &r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRelay(ctx, r.ID, true); err == nil {
		t.Fatal("deleted under generated rows")
	}
	if v := variantsOf(t, s, srv.ID); *v[viaKey{"a", r.ID}].RelayID != r.ID {
		t.Fatalf("variant made direct: %+v", v)
	}
}

// Migration 27 changes no data: the index gains via_twin, every exit gets
// no extra relays.
func TestMigrationViaExtra(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v27.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	hop := mkRelayAt(t, s, "香港", "203.0.113.1")
	if _, err := s.SetServerConfig(ctx, srv.ID, extraConfig(srv, &hop.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &hop.ID), genNode("b", 2, &hop.ID)}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// (the 选择节点 and 设备专用规则方案 migrations are undone too, so they re-run on top)
	for _, q := range append(slices.Clone(undoProfileCopy), `DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
		`DROP INDEX nodes_server_inbound`, `ALTER TABLE nodes DROP COLUMN via_twin`,
		`ALTER TABLE relays DROP COLUMN via_extra`,
		`CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound, direct_twin) WHERE server_id IS NOT NULL`,
		fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-6)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	dump := func(db *sql.DB) string {
		t.Helper()
		var b strings.Builder
		for _, q := range []string{
			`SELECT id, name, source, outbound, enabled, latency_ms, created_at, updated_at, relay_id, server_id, server_inbound, direct_twin FROM nodes ORDER BY id`,
			`SELECT id, name, via_relay_id, keep_direct, inbounds, updated_at FROM relays ORDER BY id`} {
			rows, err := db.Query(q)
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := rows.Columns()
			for rows.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&b, "%v\n", vals)
			}
			rows.Close()
		}
		return b.String()
	}
	old := dump(db)
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if now := dump(s.db); now != old {
		t.Fatalf("rows changed:\n%s\n---\n%s", old, now)
	}
	var cols []string
	rows, err := s.db.Query(`SELECT name FROM pragma_index_info('nodes_server_inbound') ORDER BY seqno`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		cols = append(cols, c)
	}
	rows.Close()
	if !slices.Equal(cols, []string{"server_id", "server_inbound", "direct_twin", "via_twin"}) {
		t.Fatalf("index: %v", cols)
	}
	var extra string
	if err := s.db.QueryRow(`SELECT via_extra FROM relays WHERE id=?`, srv.ID).Scan(&extra); err != nil || extra != "[]" {
		t.Fatalf("via_extra %q %v", extra, err)
	}
	if r, _ := s.GetRelay(ctx, srv.ID); r.ViaExtraIDs == nil || len(r.ViaExtraIDs) != 0 {
		t.Fatalf("viaExtraIds: %#v", r.ViaExtraIDs)
	}
}
