package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"testing"

	"switchyard/internal/model"
)

func TestMigrateV5ToV6(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v5.db")
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(ON)")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:5] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range []string{`PRAGMA user_version = 5`,
		`INSERT INTO relays(name, host, listen_port, psk, status, created_at, updated_at) VALUES ('hk-relay', '203.0.113.7', 34127, 'c2VjcmV0LXBzay0xNmJ5dA==', 'ready', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO nodes(name, outbound, relay_id, created_at, updated_at) VALUES ('up', '{"type":"socks","server":"up.example","server_port":1080}', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO global_rules(position, enabled, match, outbound) VALUES (0, 1, '{"domainSuffix":["a.com"]}', 'relay:1')`} {
		if _, err := db.Exec(st); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var ver int
	s.db.QueryRow("PRAGMA user_version").Scan(&ver)
	if ver != len(migrations) || len(migrations) < 6 {
		t.Fatalf("user_version = %d", ver)
	}
	rs, err := s.ListRelays(ctx)
	if err != nil || len(rs) != 1 {
		t.Fatal(err)
	}
	r := rs[0]
	if !r.RoleRelay || len(r.Inbounds) != 0 || r.ViaRelayID != nil || !r.FirewallAuto || r.ExitAllowPrivate || r.DeployedHash != "" || r.InboundSecrets != nil {
		t.Fatalf("migrated relay %+v", r)
	}
	ns, _ := s.ListNodes(ctx)
	if len(ns) != 1 || ns[0].RelayID == nil || *ns[0].RelayID != 1 || ns[0].ServerID != nil || ns[0].Wrapper != nil {
		t.Fatalf("migrated node %+v", ns)
	}
	g, _ := s.GetGlobalRules(ctx)
	if len(g) != 1 || g[0].Outbound != "relay:1" {
		t.Fatalf("global %+v", g)
	}
}

func mkServer(t *testing.T, s *Store, name, host string) model.Relay {
	t.Helper()
	r, err := s.CreateRelay(ctx, model.Relay{Name: name, Host: host, SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true,
		Inbounds:     []model.InboundSpec{{Key: "ss2022", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 30000}},
		FirewallAuto: true})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func genNode(key string, port int, relay *int64) GeneratedNode {
	ob, _ := json.Marshal(map[string]any{"type": "shadowsocks", "server": "198.51.100.1", "server_port": port,
		"method": "2022-blake3-aes-128-gcm", "password": "AAAAAAAAAAAAAAAAAAAAAA=="})
	return GeneratedNode{InboundKey: key, Name: "gen " + key, Outbound: ob, RelayID: relay}
}

func TestServerNodesUpsertAndRefs(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	if srv.RoleRelay || len(srv.Inbounds) != 1 {
		t.Fatalf("server %+v", srv)
	}
	if _, err := s.CreateRelay(ctx, model.Relay{Name: "dup", Host: "198.51.100.1", SSHPort: 22, Key: "x", ListenPort: 1}); !errors.As(err, new(*ServerExistsError)) || !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate host: %v", err)
	}
	created, updated, removed, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, nil), genNode("b", 2, nil)})
	if err != nil || len(created) != 2 || len(updated) != 0 || len(removed) != 0 {
		t.Fatalf("upsert %v %v %v %v", created, updated, removed, err)
	}
	// user edits name / disables; upsert keeps them, ids stable
	n, _ := s.GetNode(ctx, created[0])
	n.Name, n.Enabled = "我的A", false
	if _, err := s.UpdateNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	created2, updated2, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, nil), genNode("b", 2, nil)})
	if err != nil || len(created2) != 0 || len(updated2) != 2 {
		t.Fatal(err)
	}
	n, _ = s.GetNode(ctx, created[0])
	if n.Name != "我的A" || n.Enabled || n.Port != 11 || n.ServerName != "东京VPS" || n.ServerInbound != "a" || n.Source != "东京VPS" {
		t.Fatalf("after upsert %+v", n)
	}
	// referenced node cannot disappear
	if _, err := s.CreateDevice(ctx, model.Device{Name: "pc", Username: "pc01", Password: "p", Access: model.AccessSOCKS5,
		DefaultOutbound: model.NodeRef(created[1]), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 11, nil)}); !errors.As(err, new(*InboundInUseError)) {
		t.Fatalf("want inbound_in_use, got %v", err)
	}
	refs, err := s.GeneratedNodeRefs(ctx, srv.ID, map[string]bool{"a": true})
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs %v %v", refs, err)
	}
	if err := s.DeleteRelay(ctx, srv.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete while referenced: %v", err)
	}
	// relay chaining: SetServerConfig re-points generated nodes
	rl, err := s.CreateRelay(ctx, model.Relay{Name: "relay", Host: "203.0.113.50", SSHPort: 22, Key: "c2VjcmV0LXBzay0xNmJ5dA==", ListenPort: 34000, Enabled: true})
	if err != nil || !rl.RoleRelay {
		t.Fatal(err)
	}
	got, err := s.SetServerConfig(ctx, srv.ID, ServerConfig{Inbounds: srv.Inbounds, ViaRelayID: &rl.ID, FirewallAuto: true})
	if err != nil || got.ViaRelayID == nil || *got.ViaRelayID != rl.ID {
		t.Fatal(err)
	}
	n, _ = s.GetNode(ctx, created[0])
	if n.RelayID == nil || *n.RelayID != rl.ID {
		t.Fatal("generated node not re-pointed")
	}
	// setNodesRelay skips generated nodes
	done, _ := s.SetNodesRelay(ctx, []int64{created[0]}, nil)
	if len(done) != 0 {
		t.Fatal("setNodesRelay touched a generated node")
	}
	// the relay is the via of the server → delete refused
	if err := s.DeleteRelay(ctx, rl.ID, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete via relay: %v", err)
	}
	// free the device, then delete the server: its generated nodes go too
	devs, _ := s.ListDevices(ctx)
	if err := s.DeleteDevice(ctx, devs[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRelay(ctx, srv.ID, false); err != nil {
		t.Fatal(err)
	}
	ns, _ := s.ListNodes(ctx)
	if len(ns) != 0 {
		t.Fatalf("generated nodes left: %+v", ns)
	}
}

// A generated node used as a user rule set's download route (v0.9
// Settings.RuleSets[].Detour) cannot be removed by a redeploy.
func TestServerNodesRuleSetDetourRef(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	created, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, nil), genNode("b", 2, nil)})
	if err != nil || len(created) != 2 {
		t.Fatal(err)
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.RuleSets = []model.UserRuleSet{{Name: "mine", Kind: "remote", URL: "https://x/y.srs", Detour: model.NodeRef(created[1])}}
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var iu *InboundInUseError
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, nil)}); !errors.As(err, &iu) {
		t.Fatalf("want inbound_in_use, got %v", err)
	}
}

func TestServerExitDNSRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	r := mkServer(t, s, "dns", "198.51.100.7")
	if r.ExitDNS != "" {
		t.Fatalf("default exit dns %q", r.ExitDNS)
	}
	got, err := s.SetServerConfig(ctx, r.ID, ServerConfig{Inbounds: r.Inbounds, FirewallAuto: true, ExitDNS: "tls://1.1.1.1"})
	if err != nil || got.ExitDNS != "tls://1.1.1.1" {
		t.Fatalf("set: %q %v", got.ExitDNS, err)
	}
	if again, _ := s.GetRelay(ctx, r.ID); again.ExitDNS != "tls://1.1.1.1" {
		t.Fatalf("read back %q", again.ExitDNS)
	}
	c, err := s.CreateRelay(ctx, model.Relay{Name: "dns2", Host: "198.51.100.8", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true, ExitDNS: "8.8.8.8"})
	if err != nil || c.ExitDNS != "8.8.8.8" {
		t.Fatalf("create: %q %v", c.ExitDNS, err)
	}
}

// v0.29 放行的端口区间: stored on create, kept by SetServerConfig unless given.
func TestServerPortRangeRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	c, err := s.CreateRelay(ctx, model.Relay{Name: "gcp", Host: "198.51.100.9", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true, PortRange: "30000-30100"})
	if err != nil || c.PortRange != "30000-30100" {
		t.Fatalf("create: %q %v", c.PortRange, err)
	}
	got, err := s.SetServerConfig(ctx, c.ID, ServerConfig{Inbounds: c.Inbounds})
	if err != nil || got.PortRange != "30000-30100" {
		t.Fatalf("kept: %q %v", got.PortRange, err)
	}
	empty := ""
	if got, err = s.SetServerConfig(ctx, c.ID, ServerConfig{Inbounds: c.Inbounds, PortRange: &empty}); err != nil || got.PortRange != "" {
		t.Fatalf("cleared: %q %v", got.PortRange, err)
	}
}
