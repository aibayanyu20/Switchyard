package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func mkRelay(t *testing.T, s *Store, name string) model.Relay {
	t.Helper()
	r, err := s.CreateRelay(ctx, model.Relay{Name: name, Host: "203.0.113.7", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", ListenPort: 34127,
		Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true, Credentials: []byte{1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMigrateFromV4(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v4.db")
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(ON)")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:4] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range []string{`PRAGMA user_version = 4`,
		`INSERT INTO nodes(name, outbound, created_at, updated_at) VALUES ('hk', '{"type":"socks","server":"1.2.3.4","server_port":1080}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`} {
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
	ns, err := s.ListNodes(ctx)
	if err != nil || len(ns) != 1 || ns[0].Name != "hk" || ns[0].RelayID != nil {
		t.Fatalf("nodes after migrate: %+v %v", ns, err)
	}
	rs, err := s.ListRelays(ctx)
	if err != nil || len(rs) != 0 {
		t.Fatalf("relays: %v %v", rs, err)
	}
}

func TestRelayCRUD(t *testing.T) {
	s, _ := newStore(t)
	r := mkRelay(t, s, "东京")
	if r.ID == 0 || r.Status != model.RelayNew || !r.HasKey || !r.HasCredentials || r.Method != model.RelaySS2022Method ||
		r.Protocol != model.RelayProtocolSS2022 || r.CreatedAt.IsZero() {
		t.Fatalf("created %+v", r)
	}
	if _, err := s.CreateRelay(ctx, model.Relay{Name: "东京", Host: "h", ListenPort: 1, Key: "k"}); !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "名称「东京」已被其他中转机使用") {
		t.Fatalf("dup: %v", err)
	}
	// key / credentials never in JSON
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), r.Key) || strings.Contains(string(b), `"credentials"`) || strings.Contains(string(b), `"key"`) {
		t.Fatalf("secret in json: %s", b)
	}
	// UpdateRelay does not touch deploy/status/key/port
	r.Name, r.Host, r.Enabled, r.Credentials = "东京2", "relay.example.net", false, nil
	r.ListenPort, r.Key, r.Status = 1, "other", model.RelayReady
	u, err := s.UpdateRelay(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "东京2" || u.Host != "relay.example.net" || u.Enabled || u.HasCredentials || u.ListenPort != 34127 ||
		u.Key != "c2VjcmV0LXBzay0xNmJ5dA==" || u.Status != model.RelayNew {
		t.Fatalf("updated %+v", u)
	}
	// SetRelayDeploy
	now := time.Now().UTC().Truncate(time.Second)
	dp := &now
	arch, ver, port := "amd64", "1.14.6", 40000
	if err := s.SetRelayDeploy(ctx, r.ID, RelayDeployState{Status: model.RelayReady, Arch: &arch, SingBoxVersion: &ver,
		ListenPort: &port, DeployedAt: &dp}); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetRelay(ctx, r.ID)
	if g.Status != model.RelayReady || g.Arch != "amd64" || g.ListenPort != 40000 || g.DeployedAt == nil || !g.DeployedAt.Equal(now) || g.OS != "" {
		t.Fatalf("deploy state %+v", g)
	}
	var nilT *time.Time
	if err := s.SetRelayDeploy(ctx, r.ID, RelayDeployState{Status: model.RelayNew, Message: "已从服务器卸载", DeployedAt: &nilT}); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetRelay(ctx, r.ID)
	if g.DeployedAt != nil || g.StatusMessage != "已从服务器卸载" || g.Arch != "amd64" {
		t.Fatalf("after uninstall %+v", g)
	}
	before := g.UpdatedAt
	if err := s.SetRelayCheck(ctx, r.ID, 182, now, model.RelayUnreachable, "x"); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetRelay(ctx, r.ID)
	// A check finishing after an uninstall records the timing but must not
	// resurrect the status (new / 已从服务器卸载).
	if g.LastDelayMs == nil || *g.LastDelayMs != 182 || g.LastCheckAt == nil || g.Status != model.RelayNew ||
		g.StatusMessage != "已从服务器卸载" || !g.UpdatedAt.Equal(before) {
		t.Fatalf("check on undeployed %+v", g)
	}
	// deployed + ready: the check flips the status
	if err := s.SetRelayDeploy(ctx, r.ID, RelayDeployState{Status: model.RelayReady, DeployedAt: &dp}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRelayCheck(ctx, r.ID, -1, now, model.RelayUnreachable, "x"); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetRelay(ctx, r.ID)
	if g.Status != model.RelayUnreachable || g.StatusMessage != "x" || *g.LastDelayMs != -1 {
		t.Fatalf("check %+v", g)
	}
	// a running job's 'deploying' is never overwritten
	s.SetRelayDeploy(ctx, r.ID, RelayDeployState{Status: model.RelayDeploying})
	if err := s.SetRelayCheck(ctx, r.ID, 50, now, model.RelayReady, ""); err != nil {
		t.Fatal(err)
	}
	if g, _ = s.GetRelay(ctx, r.ID); g.Status != model.RelayDeploying {
		t.Fatalf("check overwrote deploying: %+v", g)
	}
	// interrupted deploys
	s.SetRelayDeploy(ctx, r.ID, RelayDeployState{Status: model.RelayDeploying})
	if err := s.ResetInterruptedRelays(ctx); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetRelay(ctx, r.ID)
	if g.Status != model.RelayFailed || !strings.Contains(g.StatusMessage, "部署被中断") {
		t.Fatalf("reset %+v", g)
	}
	if _, err := s.GetRelay(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if id1, _ := s.InstanceID(ctx); len(id1) != 16 {
		t.Fatal("instance id")
	} else if id2, _ := s.InstanceID(ctx); id1 != id2 {
		t.Fatal("instance id not stable")
	}
}

func TestNodeRelayAndDelete(t *testing.T) {
	s, _ := newStore(t)
	r := mkRelay(t, s, "r")
	n1 := mkNode(t, s, "a", "src")
	n2 := mkNode(t, s, "b", "src")
	// CreateNodes writes relay_id
	rid := r.ID
	ns, err := s.CreateNodes(ctx, []model.Node{{Name: "c", Outbound: json.RawMessage(vlessOB), Enabled: true, RelayID: &rid}})
	if err != nil || ns[0].RelayID == nil {
		t.Fatal(err)
	}
	bad := int64(99)
	if _, err := s.CreateNodes(ctx, []model.Node{{Name: "d", Outbound: json.RawMessage(vlessOB), RelayID: &bad}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown relay: %v", err)
	}
	// UpdateNode keeps / sets relay_id as given
	g, _ := s.GetNode(ctx, ns[0].ID)
	g.Name = "c2"
	u, err := s.UpdateNode(ctx, g)
	if err != nil || u.RelayID == nil || *u.RelayID != rid {
		t.Fatalf("keep: %+v %v", u, err)
	}
	u.RelayID = nil
	if u, _ = s.UpdateNode(ctx, u); u.RelayID != nil {
		t.Fatal("clear")
	}
	// SetNodesRelay
	before, _ := s.GetNode(ctx, n1.ID)
	done, err := s.SetNodesRelay(ctx, []int64{n1.ID, n2.ID, 12345}, &rid)
	if err != nil || len(done) != 2 {
		t.Fatalf("set: %v %v", done, err)
	}
	after, _ := s.GetNode(ctx, n1.ID)
	if after.RelayID == nil || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("set relay: %+v", after)
	}
	if _, err := s.SetNodesRelay(ctx, []int64{n1.ID}, &bad); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "中转机 99") {
		t.Fatalf("unknown relay: %v", err)
	}
	// DeleteRelay: nodes → conflict; refs → conflict even with detach
	if err := s.DeleteRelay(ctx, rid, false); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "仍有 2 个节点经由此中转机") {
		t.Fatalf("delete with nodes: %v", err)
	}
	if _, err := s.CreateDevice(ctx, model.Device{Name: "dev", Username: "dev1", Password: "pw12",
		DefaultOutbound: model.OutboundRef("relay:0" + strconv.FormatInt(rid, 10)), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	ds, _ := s.ListDevices(ctx)
	if ds[0].DefaultOutbound != model.RelayRef(rid) {
		t.Fatalf("ref not canonical: %s", ds[0].DefaultOutbound)
	}
	if err := s.DeleteRelay(ctx, rid, true); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "设备 dev") {
		t.Fatalf("delete with refs: %v", err)
	}
	st, _ := s.GetSettings(ctx)
	st.RuleSetDetour = model.RelayRef(rid)
	s.SaveSettings(ctx, st)
	ds[0].DefaultOutbound = "direct"
	s.UpdateDevice(ctx, ds[0])
	if err := s.DeleteRelay(ctx, rid, true); err == nil || !strings.Contains(err.Error(), "规则集下载出口") {
		t.Fatalf("settings ref: %v", err)
	}
	st.RuleSetDetour = "direct"
	s.SaveSettings(ctx, st)
	if err := s.DeleteRelay(ctx, rid, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{n1.ID, n2.ID} {
		if n, _ := s.GetNode(ctx, id); n.RelayID != nil {
			t.Fatal("not detached")
		}
	}
	if _, err := s.GetRelay(ctx, rid); !errors.Is(err, ErrNotFound) {
		t.Fatal("not deleted")
	}
	// relay refs never block node deletion
	r2 := mkRelay(t, s, "r2")
	id2 := r2.ID
	s.SetNodesRelay(ctx, []int64{n1.ID}, &id2)
	if err := s.DeleteNode(ctx, n1.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRelayChangeClearsNodeLatency(t *testing.T) {
	s, _ := newStore(t)
	r := mkRelay(t, s, "r")
	n := mkNode(t, s, "a", "src")
	if err := s.SetNodeLatency(ctx, n.ID, 123); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNodesRelay(ctx, []int64{n.ID}, nil); err != nil { // unchanged
		t.Fatal(err)
	}
	if g, _ := s.GetNode(ctx, n.ID); g.LatencyMs == nil {
		t.Fatal("latency cleared although the relay did not change")
	}
	if _, err := s.SetNodesRelay(ctx, []int64{n.ID}, &r.ID); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetNode(ctx, n.ID)
	if g.LatencyMs != nil || g.LatencyAt != nil {
		t.Fatal("latency kept after the relay changed (batch)")
	}
	if err := s.SetNodeLatency(ctx, n.ID, 50); err != nil {
		t.Fatal(err)
	}
	g, _ = s.GetNode(ctx, n.ID)
	g.Name = "renamed" // same relay: keep
	if g, _ = s.UpdateNode(ctx, g); g.LatencyMs == nil {
		t.Fatal("latency cleared on rename")
	}
	g.RelayID = nil
	if g, _ = s.UpdateNode(ctx, g); g.LatencyMs != nil {
		t.Fatal("latency kept after the relay changed (update)")
	}
}

// Upgraded pre-v0.9 databases may hold two relays sharing host:ssh_port; editing
// one without touching its endpoint must not trip the duplicate-host guard.
func TestUpdateRelayLegacyDuplicateHost(t *testing.T) {
	s, _ := newStore(t)
	a := mkRelay(t, s, "甲")
	// simulate a legacy duplicate row (CreateRelay would refuse it)
	if _, err := s.db.Exec(`INSERT INTO relays (name, host, ssh_port, ssh_user, auth_type, listen_port, psk, status, enabled, created_at, updated_at)
		SELECT '乙', host, ssh_port, ssh_user, auth_type, listen_port, psk, status, enabled, created_at, updated_at FROM relays WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	a.Name, a.Enabled, a.Credentials = "甲2", false, []byte{9, 9}
	u, err := s.UpdateRelay(ctx, a)
	if err != nil {
		t.Fatalf("unchanged endpoint update: %v", err)
	}
	if u.Name != "甲2" || u.Enabled || !u.HasCredentials {
		t.Fatalf("updated %+v", u)
	}
	// case-only host change is still the same endpoint
	a.Host = strings.ToUpper(a.Host)
	if _, err := s.UpdateRelay(ctx, a); err != nil {
		t.Fatalf("same endpoint: %v", err)
	}
	// moving onto another relay's endpoint is still refused
	b := mkRelayAt(t, s, "丙", "198.51.100.9")
	b.Host = "203.0.113.7"
	if _, err := s.UpdateRelay(ctx, b); !errors.Is(err, ErrConflict) {
		t.Fatalf("endpoint change onto dup: %v", err)
	}
	// missing row
	if _, err := s.UpdateRelay(ctx, model.Relay{ID: 9999, Name: "x", Host: "h", SSHPort: 22}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func mkRelayAt(t *testing.T, s *Store, name, host string) model.Relay {
	t.Helper()
	r, err := s.CreateRelay(ctx, model.Relay{Name: name, Host: host, SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, ListenPort: 34127, Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
