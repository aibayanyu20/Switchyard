package store

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

func TestRelayReportHash(t *testing.T) {
	s, _ := newStore(t)
	a, b := mkRelayAt(t, s, "a", "203.0.113.1"), mkRelayAt(t, s, "b", "203.0.113.2")
	if a.ReportHash != "" {
		t.Fatalf("new server has a hash %q", a.ReportHash)
	}
	if _, err := s.RelayByReportHash(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty hash: %v", err)
	}
	if _, err := s.RelayByReportHash(ctx, "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}
	if err := s.SetRelayReportHash(ctx, b.ID, "h-b"); err != nil {
		t.Fatal(err)
	}
	r, err := s.RelayByReportHash(ctx, "h-b")
	if err != nil || r.ID != b.ID || r.ReportHash != "h-b" || r.Name != "b" {
		t.Fatalf("lookup %+v %v", r, err)
	}
	if r, _ := s.GetRelay(ctx, b.ID); r.ReportHash != "h-b" {
		t.Fatalf("GetRelay hash %q", r.ReportHash)
	}
	if r, _ := s.GetRelay(ctx, a.ID); r.ReportHash != "" {
		t.Fatalf("the other server got %q", r.ReportHash)
	}
	// an edit of the server keeps the hash
	b2, _ := s.GetRelay(ctx, b.ID)
	b2.Name = "b2"
	if _, err := s.UpdateRelay(ctx, b2); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.GetRelay(ctx, b.ID); r.ReportHash != "h-b" || r.Name != "b2" {
		t.Fatalf("after edit %+v", r)
	}
	// "" clears it (NULL)
	if err := s.SetRelayReportHash(ctx, b.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RelayByReportHash(ctx, "h-b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared: %v", err)
	}
	var isNull bool
	if err := s.db.QueryRow(`SELECT report_hash IS NULL FROM relays WHERE id=?`, b.ID).Scan(&isNull); err != nil || !isNull {
		t.Fatalf("not NULL: %v %v", isNull, err)
	}
	if err := s.SetRelayReportHash(ctx, 9999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown server: %v", err)
	}
	if rls, _ := s.ListRelays(ctx); len(rls) != 2 || rls[0].ReportHash != "" {
		t.Fatalf("list %+v", rls)
	}
}

// A database of the schema before 状态上报 gets the column, every server
// without a hash.
func TestMigrationReportHash(t *testing.T) {
	s, path := newStore(t)
	r := mkRelay(t, s, "x")
	s.Close()
	if migrations[len(migrations)-2] != migrationReportHash || migrations[len(migrations)-1] != migrationAlertQuiet {
		t.Skip("a later migration would re-run on top: undo it here too")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE alert_quiet`, `ALTER TABLE relays DROP COLUMN report_hash`, fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-2)} {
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
	got, err := s.GetRelay(ctx, r.ID)
	if err != nil || got.ReportHash != "" || got.Name != "x" {
		t.Fatalf("migrated %+v %v", got, err)
	}
	if err := s.SetRelayReportHash(ctx, r.ID, "h"); err != nil {
		t.Fatal(err)
	}
}
