package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

// 保留直连节点 (v0.29): on for the servers that were there before; set and
// kept through SetServerConfig (nil = keep).
func TestKeepDirectMigrationAndConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kd.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := mkRelay(t, s, "东京")
	if r.KeepDirect {
		t.Fatal("CreateRelay stores what it is given")
	}
	s.Close()
	i := slices.Index(migrations, "ALTER TABLE relays ADD COLUMN keep_direct INTEGER NOT NULL DEFAULT 1;")
	if i < 0 {
		t.Fatal("migration missing")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if i != len(migrations)-1 {
		t.Skip("a later migration would re-run on top: undo it here too")
	}
	for _, q := range []string{`ALTER TABLE relays DROP COLUMN keep_direct`, fmt.Sprintf(`PRAGMA user_version = %d`, i)} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if r, err = s.GetRelay(ctx, r.ID); err != nil || !r.KeepDirect {
		t.Fatalf("after the migration: %v %v", r.KeepDirect, err)
	}
	off := false
	cfg := ServerConfig{RoleRelay: r.RoleRelay, Inbounds: r.Inbounds, FirewallAuto: r.FirewallAuto, KeepDirect: &off}
	if r, err = s.SetServerConfig(ctx, r.ID, cfg); err != nil || r.KeepDirect {
		t.Fatalf("off: %v %v", r.KeepDirect, err)
	}
	cfg.KeepDirect = nil
	if r, err = s.SetServerConfig(ctx, r.ID, cfg); err != nil || r.KeepDirect {
		t.Fatalf("nil keeps it: %v %v", r.KeepDirect, err)
	}
}
