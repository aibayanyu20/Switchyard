package store

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"switchyard/internal/model"
)

func TestSetDeviceCheck(t *testing.T) {
	s, path := newStore(t)
	d := mkDevice(t, s, "a", "aa", model.OutboundDirect)
	if d.LastCheck != nil {
		t.Fatalf("new device LastCheck = %+v, want nil", d.LastCheck)
	}
	at := time.Date(2026, 11, 28, 11, 40, 2, 0, time.FixedZone("x", 8*3600))
	c := &model.DeviceCheck{OK: true, ExitIP: "203.0.113.7", Location: "US", Colo: "LAX", LatencyMs: 412,
		Outbound: "node:3", CheckedAt: at}
	if err := s.SetDeviceCheck(ctx, d.ID, c); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDevice(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastCheck == nil || got.LastCheck.ExitIP != "203.0.113.7" || !got.LastCheck.CheckedAt.Equal(at) ||
		got.LastCheck.Outbound != "node:3" || !got.LastCheck.OK || got.LastCheck.LatencyMs != 412 {
		t.Fatalf("GetDevice LastCheck = %+v", got.LastCheck)
	}
	if !got.UpdatedAt.Equal(d.UpdatedAt) {
		t.Fatalf("SetDeviceCheck changed UpdatedAt: %v -> %v", d.UpdatedAt, got.UpdatedAt)
	}

	// UpdateDevice must not clear or overwrite it, even when given a
	// different LastCheck.
	got.Note = "edited"
	got.LastCheck = &model.DeviceCheck{ExitIP: "1.1.1.1"}
	up, err := s.UpdateDevice(ctx, got)
	if err != nil {
		t.Fatal(err)
	}
	if up.LastCheck == nil || up.LastCheck.ExitIP != "203.0.113.7" {
		t.Fatalf("UpdateDevice touched LastCheck: %+v", up.LastCheck)
	}
	got.LastCheck = nil
	if up, err = s.UpdateDevice(ctx, got); err != nil || up.LastCheck == nil {
		t.Fatalf("UpdateDevice(nil LastCheck) cleared it: %+v %v", up.LastCheck, err)
	}

	// CreateDevice ignores an input LastCheck.
	nd, err := s.CreateDevice(ctx, model.Device{Name: "b", Username: "bb", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: model.OutboundDirect, Enabled: true, LastCheck: &model.DeviceCheck{OK: true}})
	if err != nil || nd.LastCheck != nil {
		t.Fatalf("CreateDevice LastCheck = %+v, %v", nd.LastCheck, err)
	}

	// ListDevices populates it.
	ds, err := s.ListDevices(ctx)
	if err != nil || len(ds) != 2 || ds[0].LastCheck == nil || ds[1].LastCheck != nil {
		t.Fatalf("ListDevices: %+v %v", ds, err)
	}

	// Failed check overwrites.
	if err := s.SetDeviceCheck(ctx, d.ID, &model.DeviceCheck{OK: false, Error: "超时", CheckedAt: at.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDevice(ctx, d.ID)
	if got.LastCheck.OK || got.LastCheck.Error != "超时" || got.LastCheck.ExitIP != "" {
		t.Fatalf("overwrite: %+v", got.LastCheck)
	}

	// Unknown id.
	if err := s.SetDeviceCheck(ctx, 999, c); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}

	// nil clears.
	if err := s.SetDeviceCheck(ctx, d.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetDevice(ctx, d.ID); got.LastCheck != nil {
		t.Fatalf("after clear: %+v", got.LastCheck)
	}

	// Persists across reopen.
	if err := s.SetDeviceCheck(ctx, d.ID, c); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got, err = s2.GetDevice(ctx, d.ID); err != nil || got.LastCheck == nil || got.LastCheck.Colo != "LAX" {
		t.Fatalf("after reopen: %+v %v", got.LastCheck, err)
	}
}

// A database created by the v0.2 schema (user_version 1) upgrades in place
// and keeps its devices.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(ON)")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO devices(name, access, username, password, created_at, updated_at)
		VALUES ('old', 'socks5', 'old-1', 'pw', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open old db: %v", err)
	}
	defer s.Close()
	var ver int
	s.db.QueryRow("PRAGMA user_version").Scan(&ver)
	if ver != len(migrations) {
		t.Fatalf("user_version = %d, want %d", ver, len(migrations))
	}
	ds, err := s.ListDevices(ctx)
	if err != nil || len(ds) != 1 || ds[0].Username != "old-1" || ds[0].LastCheck != nil {
		t.Fatalf("devices after migrate: %+v %v", ds, err)
	}
	if err := s.SetDeviceCheck(ctx, ds[0].ID, &model.DeviceCheck{OK: true, ExitIP: "1.2.3.4"}); err != nil {
		t.Fatal(err)
	}
}
