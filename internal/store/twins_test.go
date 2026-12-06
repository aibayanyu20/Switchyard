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

func twinsOf(t *testing.T, s *Store, server int64) (nodes, twins map[string]model.Node) {
	t.Helper()
	all, err := s.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nodes, twins = map[string]model.Node{}, map[string]model.Node{}
	for _, n := range all {
		if n.ServerID == nil || *n.ServerID != server {
			continue
		}
		if n.DirectTwin {
			twins[n.ServerInbound] = n
		} else {
			nodes[n.ServerInbound] = n
		}
	}
	return nodes, twins
}

func viaConfig(r model.Relay, via *int64) ServerConfig {
	return ServerConfig{RoleRelay: r.RoleRelay, Inbounds: r.Inbounds, ViaRelayID: via, FirewallAuto: r.FirewallAuto}
}

// v0.30: the direct twins come with a relay and 保留直连节点, follow their
// node (outbound, name), keep their id and go with the relay, the setting
// or the inbound; a used twin blocks that.
func TestDirectTwinsSync(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	hop := mkRelay(t, s, "香港")
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, nil), genNode("b", 2, nil)}); err != nil {
		t.Fatal(err)
	}
	if _, tw := twinsOf(t, s, srv.ID); len(tw) != 0 {
		t.Fatalf("no relay, no twins: %+v", tw)
	}
	// keep_direct is what the server has (the API turns it on for new ones)
	on := true
	cfg := viaConfig(srv, &hop.ID)
	cfg.KeepDirect = &on
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	nodes, tw := twinsOf(t, s, srv.ID)
	if len(tw) != 2 || tw["a"].Name != "gen a · 直连" || tw["a"].RelayID != nil || nodes["a"].RelayID == nil ||
		string(tw["a"].Outbound) != string(nodes["a"].Outbound) || tw["a"].Source != "东京VPS" {
		t.Fatalf("twins %+v nodes %+v", tw, nodes)
	}
	ida := tw["a"].ID
	// a redeploy with another port: same twin, new outbound
	b := genNode("b", 2, &hop.ID)
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, &hop.ID), b}); err != nil {
		t.Fatal(err)
	}
	if _, tw = twinsOf(t, s, srv.ID); tw["a"].ID != ida || tw["a"].Port != 11 {
		t.Fatalf("redeploy: %+v", tw["a"])
	}
	// the node renamed by hand: the twin follows
	n := nodes["a"]
	n.Name = "我的A"
	if _, err := s.UpdateNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	if _, tw = twinsOf(t, s, srv.ID); tw["a"].Name != "我的A · 直连" {
		t.Fatalf("rename: %q", tw["a"].Name)
	}
	// a used twin of a removed inbound blocks the deploy
	if _, err := s.CreateDevice(ctx, model.Device{Name: "tv", Username: "tv", Password: "pw-123456", Access: model.AccessSOCKS5,
		DefaultOutbound: model.NodeRef(tw["b"].ID), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, &hop.ID)}); !errors.As(err, new(*InboundInUseError)) {
		t.Fatalf("used twin: %v", err)
	}
	off := false
	cfg.KeepDirect = &off
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); !errors.As(err, new(*InboundInUseError)) {
		t.Fatalf("used twin, keepDirect off: %v", err)
	}
	if r, _ := s.GetRelay(ctx, srv.ID); !r.KeepDirect {
		t.Fatal("rolled back")
	}
	devs, _ := s.ListDevices(ctx)
	if err := s.DeleteDevice(ctx, devs[0].ID); err != nil {
		t.Fatal(err)
	}
	_, _, removed, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, &hop.ID)})
	if _, tw = twinsOf(t, s, srv.ID); err != nil || len(removed) != 2 || len(tw) != 1 || tw["a"].ID != ida {
		t.Fatalf("inbound b removed: %v %v %+v", removed, err, tw)
	}
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, tw = twinsOf(t, s, srv.ID); len(tw) != 0 {
		t.Fatalf("keepDirect off: %+v", tw)
	}
	cfg.KeepDirect = &on
	cfg.ViaRelayID = nil
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if nodes, tw = twinsOf(t, s, srv.ID); len(tw) != 0 || nodes["a"].RelayID != nil {
		t.Fatalf("no relay: %+v %+v", tw, nodes)
	}
	// a server rename: automatic names follow, hand-made ones stay
	cfg.ViaRelayID = &hop.ID
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, &hop.ID), genNode("c", 3, &hop.ID)}); err != nil {
		t.Fatal(err)
	}
	ids, kept, err := s.RenameServerNodes(ctx, srv.ID, "台湾节点", map[string]NodeRename{
		"a": {Old: "gen a", New: "台湾节点 a"}, "c": {Old: "gen c", New: "台湾节点 c"}})
	nodes, tw = twinsOf(t, s, srv.ID)
	if err != nil || len(ids) != 2 || nodes["a"].Name != "我的A" || nodes["c"].Name != "台湾节点 c" || tw["c"].Name != "台湾节点 c · 直连" ||
		nodes["a"].Source != "台湾节点" || tw["a"].Source != "台湾节点" || len(kept) != 1 || kept[0] != "我的A" {
		t.Fatalf("rename: %v %v %v %+v %+v", ids, kept, err, nodes, tw)
	}
}

// A server rename also reaches names that are no longer today's automatic
// one but still "<old server> · …" (an older label, an earlier version);
// other names are reported as kept.
func TestRenameServerNodesPrefix(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "google-tw", "198.51.100.1")
	gen := []GeneratedNode{genNode("a", 1, nil), genNode("b", 2, nil), genNode("c", 3, nil)}
	gen[0].Name, gen[1].Name, gen[2].Name = "google-tw · VLESS ws TLS", "google-tw · 旧的叫法", "台北线路"
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, gen); err != nil {
		t.Fatal(err)
	}
	r := func(label string) NodeRename {
		return NodeRename{Old: "google-tw · " + label, New: "台湾节点 · " + label, OldPrefix: "google-tw · ", NewPrefix: "台湾节点 · "}
	}
	_, kept, err := s.RenameServerNodes(ctx, srv.ID, "台湾节点", map[string]NodeRename{"a": r("VLESS ws TLS"), "b": r("VLESS"), "c": r("Trojan")})
	nodes, _ := twinsOf(t, s, srv.ID)
	if err != nil || nodes["a"].Name != "台湾节点 · VLESS ws TLS" || nodes["b"].Name != "台湾节点 · 旧的叫法" || nodes["c"].Name != "台北线路" ||
		len(kept) != 1 || kept[0] != "台北线路" {
		t.Fatalf("%v %v %+v", kept, err, nodes)
	}
}

// v0.30: a deploy renames a node whose name is an automatic one under
// another label (ws → grpc); a name given by hand stays.
func TestUpsertServerNodesAutoNames(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "台湾节点", "198.51.100.1")
	gen := []GeneratedNode{genNode("a", 1, nil), genNode("b", 2, nil)}
	gen[0].Name, gen[1].Name = "台湾节点 · VLESS ws TLS", "我的B"
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, gen); err != nil {
		t.Fatal(err)
	}
	auto := []string{"台湾节点 · VLESS ws TLS", "台湾节点 · VLESS grpc TLS", "台湾节点 · VLESS"}
	gen[0].Name, gen[0].AutoNames = "台湾节点 · VLESS grpc TLS", auto
	gen[1].Name, gen[1].AutoNames = "台湾节点 · VLESS grpc TLS", auto
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, gen); err != nil {
		t.Fatal(err)
	}
	if nodes, _ := twinsOf(t, s, srv.ID); nodes["a"].Name != "台湾节点 · VLESS grpc TLS" || nodes["b"].Name != "我的B" {
		t.Fatalf("%+v", nodes)
	}
}

// v0.30: a twin a 规则方案 uses (rule target or group member) is in use:
// turning 保留直连节点 off or clearing the relay is refused.
func TestDirectTwinUsedByProfile(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	hop := mkRelay(t, s, "香港")
	on := true
	cfg := viaConfig(srv, &hop.ID)
	cfg.KeepDirect = &on
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &hop.ID)}); err != nil {
		t.Fatal(err)
	}
	_, tw := twinsOf(t, s, srv.ID)
	ref := string(model.NodeRef(tw["a"].ID))
	for i, p := range []model.RuleProfile{
		{Name: "看视频", Rules: []model.ProfileRule{{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"youtube.com"}}, Target: ref}}},
		{Name: "分组", Groups: []model.ProfileGroup{{ID: 1, Name: "备用", Kind: model.GroupKindFallback, Members: []string{"proxy", ref}}}},
	} {
		saved, err := s.SaveRuleProfile(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		off := false
		for _, c := range []ServerConfig{func() ServerConfig { c := cfg; c.KeepDirect = &off; return c }(), viaConfig(srv, nil)} {
			var iu *InboundInUseError
			if _, err := s.SetServerConfig(ctx, srv.ID, c); !errors.As(err, &iu) || !strings.Contains(strings.Join(iu.Refs, ""), "规则方案「"+p.Name+"」") {
				t.Fatalf("profile %d: %v", i, err)
			}
		}
		if _, tw2 := twinsOf(t, s, srv.ID); tw2["a"].ID != tw["a"].ID {
			t.Fatal("twin removed anyway")
		}
		if err := s.DeleteRuleProfile(ctx, saved.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetServerConfig(ctx, srv.ID, viaConfig(srv, nil)); err != nil {
		t.Fatal(err)
	}
}

// v0.30: the migration gives the exits behind a relay their twins.
func TestDirectTwinsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tw.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := mkServer(t, s, "nat家宽服务器", "198.51.100.1")
	hop := mkRelay(t, s, "google-tw")
	on := true
	cfg := viaConfig(srv, &hop.ID)
	cfg.KeepDirect = &on
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &hop.ID)}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// (the 额外中转 and 选择节点 migrations are undone too, so they re-run on top)
	for _, q := range append(slices.Clone(undoProfileCopy), `DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
		`DELETE FROM nodes WHERE direct_twin=1`, `DROP INDEX nodes_server_inbound`,
		`ALTER TABLE nodes DROP COLUMN via_twin`, `ALTER TABLE relays DROP COLUMN via_extra`,
		`ALTER TABLE nodes DROP COLUMN direct_twin`,
		`CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL`,
		fmt.Sprintf(`PRAGMA user_version = %d`, migrationDirectTwins-1)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	if migrationDirectTwins+2 != len(migrations) {
		t.Skip("a later migration would re-run on top: undo it here too")
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, tw := twinsOf(t, s, srv.ID); len(tw) != 1 || tw["a"].Name != "gen a · 直连" || tw["a"].RelayID != nil {
		t.Fatalf("migrated: %+v", tw)
	}
}
