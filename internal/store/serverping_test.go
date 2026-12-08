package store

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestServerPingSettings(t *testing.T) {
	s, _ := newStore(t)
	if c, err := s.GetServerPing(ctx); err != nil || c.EveryMin != 30 {
		t.Fatalf("default %+v %v", c, err)
	}
	if err := s.SetServerPing(ctx, ServerPingSettings{EveryMin: 45}); err == nil {
		t.Fatal("45 min stored")
	}
	if err := s.SetServerPing(ctx, ServerPingSettings{EveryMin: 60}); err != nil {
		t.Fatal(err)
	}
	if c, err := s.GetServerPing(ctx); err != nil || c.EveryMin != 60 {
		t.Fatalf("stored %+v %v", c, err)
	}
	// a value written by hand that is not allowed reads as the default
	if err := s.kvSet(ctx, kvServerPing, `{"everyMin":5}`); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetServerPing(ctx); c.EveryMin != 30 {
		t.Fatalf("bad value %+v", c)
	}
}

func TestServerPingRounds(t *testing.T) {
	s, _ := newStore(t)
	a, b := mkRelayAt(t, s, "a", "203.0.113.1"), mkRelayAt(t, s, "b", "203.0.113.2")
	t0 := time.Unix(1_800_000_000, 0).UTC()
	rd := func(id int64, at time.Time, key string, ms int, manual bool) ServerPingRound {
		return ServerPingRound{RelayID: id, At: at, Key: key, MS: ms, Sent: 3, Lost: 0, RelayMS: -1, Manual: manual}
	}
	if err := s.AddServerPingRounds(ctx, []ServerPingRound{
		rd(a.ID, t0, "inbound|h|443", 40, false), rd(b.ID, t0, "ssh|h|22", -1, false), rd(999, t0, "x", 1, false),
	}, t0.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.ServerPingRoundsSince(ctx, t0.Add(-time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("rows of a deleted server kept: %+v %v", got, err)
	}
	// one hour later, a manual round with a VIA leg and an error
	r2 := ServerPingRound{RelayID: a.ID, At: t0.Add(time.Hour), Key: "inbound|h|443", MS: 50, Sent: 3, Lost: 1, Err: "连接超时", RelayMS: 12, Manual: true}
	if err := s.AddServerPingRounds(ctx, []ServerPingRound{r2}, t0.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ServerPingRoundsSince(ctx, t0)
	if len(got) != 3 || !got[2].At.Equal(r2.At) || got[2] != r2 {
		t.Fatalf("rows %+v", got)
	}
	// a new target drops the server's old rows; old rows are pruned
	if err := s.AddServerPingRounds(ctx, []ServerPingRound{rd(b.ID, t0.Add(2*time.Hour), "relay|h|34127", 9, false)}, t0.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ServerPingRoundsSince(ctx, time.Time{})
	var desc []string
	for _, r := range got {
		desc = append(desc, fmt.Sprintf("%d %s %d", r.RelayID, r.Key, r.MS))
	}
	want := []string{fmt.Sprintf("%d inbound|h|443 50", a.ID), fmt.Sprintf("%d relay|h|34127 9", b.ID)}
	if !slices.Equal(desc, want) {
		t.Fatalf("after a new target and pruning %v", desc)
	}
	// deleting a server: its rows go with the next round
	if err := s.DeleteRelay(ctx, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.AddServerPingRounds(ctx, nil, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.ServerPingRoundsSince(ctx, time.Time{}); len(got) != 1 || got[0].RelayID != a.ID {
		t.Fatalf("after delete %+v", got)
	}
}

// A database of the schema before 家到服务器的延迟 gets the table.
func TestMigrationServerPing(t *testing.T) {
	s, path := newStore(t)
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if migrations[len(migrations)-3] != migrationServerPing || migrations[len(migrations)-2] != migrationReportHash || migrations[len(migrations)-1] != migrationAlertQuiet {
		t.Skip("a later migration would re-run on top: undo it here too")
	}
	// (the 状态上报 and 提醒静默 migrations after it are undone too, so they re-run on top)
	for _, q := range []string{`DROP TABLE alert_quiet`, `ALTER TABLE relays DROP COLUMN report_hash`, `DROP TABLE server_ping_rounds`, fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-3)} {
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
	if err := s.AddServerPingRounds(ctx, []ServerPingRound{{RelayID: 1, At: time.Now(), Key: "k", MS: -1, RelayMS: -1}}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
}
