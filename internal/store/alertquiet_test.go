package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"switchyard/internal/model"
)

func openAlerts(t *testing.T, s *Store, kind, ref string) []model.Alert {
	t.Helper()
	al, err := s.ListAlerts(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Alert
	for _, a := range al {
		if a.Kind == kind && a.Ref == ref {
			out = append(out, a)
		}
	}
	return out
}

// v0.36: an alert marked handled stays quiet for 24 h — the checks raising
// it again every run must not reopen it — and comes back once that is over.
func TestResolvedAlertStaysQuiet(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	const kind, ref = "sharing", "subscriber:2"
	if err := s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "疑似共享 4 IP"); err != nil {
		t.Fatal(err)
	}
	al := openAlerts(t, s, kind, ref)
	if len(al) != 1 {
		t.Fatalf("open %+v", al)
	}
	before := time.Now()
	until, err := s.ResolveAlert(ctx, al[0].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d := until.Sub(before); d < 24*time.Hour-time.Minute || d > 24*time.Hour+time.Minute {
		t.Fatalf("quiet until %v (%v), want ~24h", until, d)
	}
	if q, _ := s.AlertQuietUntil(ctx, kind, ref); q == nil || !q.Equal(until) {
		t.Fatalf("AlertQuietUntil = %v, want %v", q, until)
	}
	// the next runs (every 15 min) still see the condition
	for range 3 {
		if err := s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "疑似共享 5 IP"); err != nil {
			t.Fatal(err)
		}
	}
	if al := openAlerts(t, s, kind, ref); len(al) != 0 {
		t.Fatalf("handled alert reopened: %+v", al)
	}
	all, _ := s.ListAlerts(ctx, true)
	if len(all) != 1 {
		t.Fatalf("new rows while quiet: %+v", all)
	}
	// another subscriber, or another kind of the same one, is not quieted
	if err := s.RaiseAlert(ctx, kind, "subscriber:3", model.AlertWarn, "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.RaiseAlert(ctx, "quota_near", ref, model.AlertWarn, "x"); err != nil {
		t.Fatal(err)
	}
	if len(openAlerts(t, s, kind, "subscriber:3")) != 1 || len(openAlerts(t, s, "quota_near", ref)) != 1 {
		t.Fatal("quiet leaked to other alerts")
	}
	// the condition clearing in between does not end the quiet period
	if err := s.ClearAlert(ctx, kind, ref); err != nil {
		t.Fatal(err)
	}
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "again")
	if al := openAlerts(t, s, kind, ref); len(al) != 0 {
		t.Fatalf("reopened after a clear: %+v", al)
	}

	// 24 h later and still sharing: it is raised again
	if _, err := s.db.ExecContext(ctx, `UPDATE alert_quiet SET until=? WHERE kind=? AND ref=?`, fmtTime(time.Now().Add(-time.Minute)), kind, ref); err != nil {
		t.Fatal(err)
	}
	if q, _ := s.AlertQuietUntil(ctx, kind, ref); q != nil {
		t.Fatalf("still quiet: %v", q)
	}
	if err := s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "疑似共享 6 IP"); err != nil {
		t.Fatal(err)
	}
	al = openAlerts(t, s, kind, ref)
	if len(al) != 1 || al[0].Message != "疑似共享 6 IP" {
		t.Fatalf("not raised again after the quiet period: %+v", al)
	}
}

// Quiet holds for the level it was marked at: the same alert turning more
// severe (warn → crit, e.g. a server 快到期 → 已到期) is raised at once.
func TestResolvedAlertEscalates(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	const kind, ref = "server_expiring", "server:4"
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "3 天后到期")
	al := openAlerts(t, s, kind, ref)
	if _, err := s.ResolveAlert(ctx, al[0].ID, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertInfo, "less")
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "2 天后到期")
	if al := openAlerts(t, s, kind, ref); len(al) != 0 {
		t.Fatalf("reopened at the same level: %+v", al)
	}
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertCrit, "已到期")
	al = openAlerts(t, s, kind, ref)
	if len(al) != 1 || al[0].Level != model.AlertCrit {
		t.Fatalf("escalation not raised: %+v", al)
	}
	// while open it follows the check as before
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "续费了一半")
	al = openAlerts(t, s, kind, ref)
	if len(al) != 1 || al[0].Message != "续费了一半" {
		t.Fatalf("open alert not updated: %+v", al)
	}
	// marking the crit one handled quiets crit too
	if _, err := s.ResolveAlert(ctx, al[0].ID, 0); err != nil {
		t.Fatal(err)
	}
	_ = s.RaiseAlert(ctx, kind, ref, model.AlertWarn, "x")
	if al := openAlerts(t, s, kind, ref); len(al) != 0 {
		t.Fatalf("reopened: %+v", al)
	}
}

func TestResolveAlertEdges(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.ResolveAlert(ctx, 999, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	x := mkSub(t, s, "x")
	ref := fmt.Sprintf("subscriber:%d", x.ID)
	_ = s.RaiseAlert(ctx, "sharing", ref, model.AlertWarn, "x")
	al := openAlerts(t, s, "sharing", ref)
	until, err := s.ResolveAlert(ctx, al[0].ID, 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(until); d > AlertQuietMax || d < AlertQuietMax-time.Minute {
		t.Fatalf("not capped: %v", d)
	}
	if _, err := s.ResolveAlert(ctx, al[0].ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolving twice: %v", err)
	}
	// a deleted subscriber's quiet periods go with it
	if err := s.DeleteSubscriber(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_quiet`).Scan(&n)
	if n != 0 {
		t.Fatalf("quiet rows left: %d", n)
	}
	// ended quiet periods are pruned
	_, _ = s.db.ExecContext(ctx, `INSERT INTO alert_quiet (kind, ref, level, until) VALUES ('a','old','warn',?), ('a','new','warn',?)`,
		fmtTime(time.Now().Add(-48*time.Hour)), fmtTime(time.Now().Add(time.Hour)))
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_quiet`).Scan(&n)
	if n != 1 {
		t.Fatalf("after prune: %d rows, want 1", n)
	}
}

// A database of the schema before 提醒静默 gets the table; its open alerts
// keep working.
func TestMigrationAlertQuiet(t *testing.T) {
	s, path := newStore(t)
	ctx := context.Background()
	_ = s.RaiseAlert(ctx, "sharing", "subscriber:1", model.AlertWarn, "x")
	s.Close()
	if migrations[len(migrations)-1] != migrationAlertQuiet {
		t.Skip("a later migration would re-run on top: undo it here too")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE alert_quiet`, fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-1)} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	al := openAlerts(t, s2, "sharing", "subscriber:1")
	if len(al) != 1 {
		t.Fatalf("open alerts after migrating: %+v", al)
	}
	if _, err := s2.ResolveAlert(ctx, al[0].ID, 0); err != nil {
		t.Fatal(err)
	}
	_ = s2.RaiseAlert(ctx, "sharing", "subscriber:1", model.AlertWarn, "x")
	if al := openAlerts(t, s2, "sharing", "subscriber:1"); len(al) != 0 {
		t.Fatalf("reopened: %+v", al)
	}
}
