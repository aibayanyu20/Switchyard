package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"switchyard/internal/model"

	_ "modernc.org/sqlite"
)

func mkSub(t *testing.T, s *Store, name string) model.Subscriber {
	t.Helper()
	x, err := s.SaveSubscriber(context.Background(), model.Subscriber{Name: name, TokenSealed: []byte{1}, TokenHash: "h-" + name, Enabled: true, AllServers: true})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// #6: deleting the newest subscriber must not let the next one reuse its id
// (and inherit its usage / fetch log / alerts).
func TestSubscriberIDNotReused(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	a := mkSub(t, s, "a")
	b := mkSub(t, s, "b")
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	if err := s.UpsertUsage(ctx, 1, []UsageHour{{SubscriberID: b.ID, Hour: h, Up: 100, Down: 100, IPs: 9}}, nil, h); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetch(ctx, model.FetchLog{SubscriberID: b.ID, At: time.Now(), IP: "1.2.3.4", UA: "clash", Target: "clash", Status: 200}); err != nil {
		t.Fatal(err)
	}
	ref := fmt.Sprintf("subscriber:%d", b.ID)
	if err := s.RaiseAlert(ctx, "sharing", ref, model.AlertWarn, "x"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSubscriber(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	c := mkSub(t, s, "c")
	if c.ID == b.ID || c.ID <= a.ID {
		t.Fatalf("id reused: a=%d b=%d c=%d", a.ID, b.ID, c.ID)
	}
	up, down, _ := s.SubscriberPeriodUsage(ctx, c.ID, time.Unix(h, 0))
	if up+down != 0 {
		t.Fatalf("new subscriber inherited usage: %d", up+down)
	}
	if ips, _ := s.FetchIPsSince(ctx, time.Now().Add(-time.Hour)); ips[c.ID] != 0 {
		t.Fatalf("inherited fetch log: %v", ips)
	}
	als, _ := s.ListAlerts(ctx, false)
	for _, al := range als {
		if al.Ref == ref {
			t.Fatalf("alert of deleted subscriber still open: %+v", al)
		}
	}
	// still monotonic after deleting everything
	_ = s.DeleteSubscriber(ctx, a.ID)
	_ = s.DeleteSubscriber(ctx, c.ID)
	if d := mkSub(t, s, "d"); d.ID <= c.ID {
		t.Fatalf("id went backwards: c=%d d=%d", c.ID, d.ID)
	}
}

// #6 migration: the id sequence is seeded above ids still referenced by
// orphaned usage rows left from before the fix; #11 migration backfills guess.
func TestMigrationV10bSeedsFromOrphans(t *testing.T) {
	s, path := newStore(t)
	ctx := context.Background()
	mkSub(t, s, "a") // id 1
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	if err := s.UpsertUsage(ctx, 1, []UsageHour{{SubscriberID: 5, Hour: h, Up: 1}}, nil, h); err != nil {
		t.Fatal(err)
	}
	e, err := s.SaveExternalSub(ctx, model.ExternalSub{Name: "机场", URLSealed: []byte{1}, IntervalMin: 720, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyExtRefresh(ctx, e.ID, model.ExtRefresh{Groups: []model.ExtGroup{{Name: "Ads", Target: "block", Auto: true}}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// roll the schema back to v0.10 as shipped
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// (later migrations are undone too, so they re-run on top)
	v10b := slices.Index(migrations, migrationV10b)
	for _, q := range append(slices.Clone(undoProfileCopy), `DROP TABLE subscriber_id_seq`, `ALTER TABLE ext_sub_groups DROP COLUMN guess`,
		`ALTER TABLE relays DROP COLUMN info`, `ALTER TABLE relays DROP COLUMN exit_dns`,
		`ALTER TABLE global_rules DROP COLUMN stage`, `ALTER TABLE devices DROP COLUMN excluded_global`,
		`ALTER TABLE rule_profiles DROP COLUMN exclude_global`,
		`ALTER TABLE external_subs DROP COLUMN fetch_server_id`, `ALTER TABLE external_subs DROP COLUMN nodes_relay_id`,
		`ALTER TABLE devices DROP COLUMN backup_outbounds`, `ALTER TABLE rules DROP COLUMN backups`,
		`ALTER TABLE node_rules DROP COLUMN backups`, `ALTER TABLE global_rules DROP COLUMN backups`,
		`DROP TABLE gateway_traffic_hourly`, `DROP TABLE node_traffic_hourly`, `DROP TABLE node_traffic_daily`,
		`DROP TABLE host_traffic_hourly`, `ALTER TABLE server_extras DROP COLUMN traffic_mode`, `ALTER TABLE server_extras DROP COLUMN warn_pcts`,
		`ALTER TABLE rule_profiles DROP COLUMN "groups"`, `ALTER TABLE rule_profiles DROP COLUMN geoip_no_resolve`,
		`ALTER TABLE devices DROP COLUMN rule_profile_id`, `ALTER TABLE relays DROP COLUMN nat_ports`, `ALTER TABLE relays DROP COLUMN ssh_via_id`, `ALTER TABLE relays DROP COLUMN sub_port`, `ALTER TABLE relays DROP COLUMN sub_key`, `ALTER TABLE relays DROP COLUMN sub_hash`, `ALTER TABLE relays DROP COLUMN sub_dests`, `ALTER TABLE relays DROP COLUMN sub_fwd`, `ALTER TABLE relays DROP COLUMN port_range`, `ALTER TABLE relays DROP COLUMN keep_direct`, `ALTER TABLE subscribers DROP COLUMN ipv6_proxy`, `DROP TABLE request_log`, `DROP TABLE request_ignored`,
		`DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
		`DROP INDEX nodes_server_inbound`, `ALTER TABLE nodes DROP COLUMN via_twin`, `ALTER TABLE relays DROP COLUMN via_extra`, `ALTER TABLE nodes DROP COLUMN direct_twin`,
		`CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL`,
		fmt.Sprintf(`PRAGMA user_version = %d`, v10b)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if x := mkSub(t, s2, "b"); x.ID != 6 {
		t.Fatalf("want id 6 above orphan usage id 5, got %d", x.ID)
	}
	var guess string
	if err := s2.db.QueryRowContext(ctx, `SELECT guess FROM ext_sub_groups WHERE ext_id=? AND name='Ads'`, e.ID).Scan(&guess); err != nil || guess != "block" {
		t.Fatalf("guess not backfilled: %q %v", guess, err)
	}
	// rows from before 下载订阅经由 / 节点经由中转机 stay direct
	if got, err := s2.GetExternalSub(ctx, e.ID); err != nil || got.FetchServerID != nil || got.NodesRelayID != nil {
		t.Fatalf("migrated external sub: %+v %v", got, err)
	}
}

// #11: resetting a manual group target to "" restores the automatic guess
// right away instead of keeping the old manual target until a refresh.
func TestExtGroupResetRestoresGuess(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	e, err := s.SaveExternalSub(ctx, model.ExternalSub{Name: "机场", URLSealed: []byte{1}, IntervalMin: 720, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r := model.ExtRefresh{Groups: []model.ExtGroup{{Name: "Ads", Target: "ext:1", Auto: true}}}
	if _, err := s.ApplyExtRefresh(ctx, e.ID, r); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExtGroupTargets(ctx, e.ID, map[string]string{"Ads": "block"}); err != nil {
		t.Fatal(err)
	}
	// a refresh keeps the manual target but records the new guess
	r.Groups[0].Target = "proxy"
	if _, err := s.ApplyExtRefresh(ctx, e.ID, r); err != nil {
		t.Fatal(err)
	}
	gs, _ := s.ExtGroups(ctx, e.ID)
	if gs[0].Target != "block" || gs[0].Auto {
		t.Fatalf("manual target lost: %+v", gs)
	}
	if err := s.SetExtGroupTargets(ctx, e.ID, map[string]string{"Ads": ""}); err != nil {
		t.Fatal(err)
	}
	gs, _ = s.ExtGroups(ctx, e.ID)
	if gs[0].Target != "proxy" || !gs[0].Auto {
		t.Fatalf("reset to auto kept old target: %+v", gs)
	}
}
