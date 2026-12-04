package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// The Clash secret survives a reopen of the database: the same database
// compiles to identical config bytes on every start (adoption on restart).
func TestClashSecretPersists(t *testing.T) {
	s, path := newStore(t)
	a, err := s.ClashSecret(ctx)
	if err != nil || len(a) != 48 {
		t.Fatalf("secret %q, %v", a, err)
	}
	if b, _ := s.ClashSecret(ctx); b != a {
		t.Fatalf("secret changed in one process: %q != %q", b, a)
	}
	if id, _ := s.InstanceID(ctx); id == a {
		t.Fatal("secret equals instance id")
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c, _ := s2.ClashSecret(ctx); c != a {
		t.Fatalf("secret not persisted: %q != %q", c, a)
	}
}

// The LAN networks are this host's: kept across opens, not in a backup.
func TestLastLANCIDRs(t *testing.T) {
	s, _ := newStore(t)
	if v, err := s.LastLANCIDRs(ctx); err != nil || len(v) != 0 {
		t.Fatalf("new = %v %v", v, err)
	}
	if err := s.SetLastLANCIDRs(ctx, []string{"192.168.1.0/24", "10.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	if v, err := s.LastLANCIDRs(ctx); err != nil || strings.Join(v, ",") != "192.168.1.0/24,10.0.0.0/8" {
		t.Fatalf("stored = %v %v", v, err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := s.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	b, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if v, err := b.LastLANCIDRs(ctx); err != nil || len(v) != 0 {
		t.Fatalf("in the backup = %v %v", v, err)
	}
}

// A restored copy must not deploy its old subscribers by itself: the waiting
// servers and their alerts are not in a backup.
func TestPushServers(t *testing.T) {
	s, _ := newStore(t)
	if err := s.SetPushServers(ctx, map[int64]bool{1: true, 2: false}, []int64{2}); err != nil {
		t.Fatal(err)
	}
	if m, held, err := s.PushServers(ctx); err != nil || len(m) != 2 || !m[1] || m[2] || len(held) != 1 || held[0] != 2 {
		t.Fatalf("stored = %v %v %v", m, held, err)
	}
	for _, kind := range []string{"push_failed", "ext_failed"} {
		if err := s.RaiseAlert(ctx, kind, "x:1", "warn", "x"); err != nil {
			t.Fatal(err)
		}
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := s.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	b, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if m, held, err := b.PushServers(ctx); err != nil || len(m) != 0 || len(held) != 0 {
		t.Fatalf("in the backup = %v %v %v", m, held, err)
	}
	if al, err := b.ListAlerts(ctx, false); err != nil || len(al) != 1 || al[0].Kind != "ext_failed" {
		t.Fatalf("alerts in the backup = %+v %v", al, err)
	}
	if m, _, _ := s.PushServers(ctx); len(m) != 2 {
		t.Fatalf("the live database changed: %v", m)
	}
}
