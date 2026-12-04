package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// 备份与迁移 helpers (internal/backup).

const kvLastRestore = "last_restore"

// SchemaVersion is the newest database schema this binary supports
// (PRAGMA user_version after all migrations).
func SchemaVersion() int { return len(migrations) }

// Snapshot writes a consistent copy of the live database to path with
// "VACUUM INTO" (safe while the server keeps writing). path must not exist
// or be an empty file. The visited sites (待处理请求),
// this host's LAN networks and the servers waiting for subscriber changes are
// left out.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return err
	}
	return dropLocal(ctx, path)
}

// CheckDatabase opens the SQLite file at path read-only (nothing is written
// next to it) and returns its schema version (PRAGMA user_version) after
// PRAGMA integrity_check passed. A file that is not a database, or fails
// the check, returns an error.
func CheckDatabase(ctx context.Context, path string) (int, error) {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var ver int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		return 0, fmt.Errorf("read user_version: %w", err)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return ver, fmt.Errorf("integrity_check: %w", err)
	}
	defer rows.Close()
	var msgs []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return ver, err
		}
		if m != "ok" && len(msgs) < 5 {
			msgs = append(msgs, m)
		}
	}
	if err := rows.Err(); err != nil {
		return ver, fmt.Errorf("integrity_check: %w", err)
	}
	if len(msgs) > 0 {
		return ver, errors.New("integrity_check: " + strings.Join(msgs, "; "))
	}
	// A database with no tables at all is not a Switchyard database.
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('kv','settings','nodes')`).Scan(&n); err != nil {
		return ver, err
	}
	if ver > 0 && n < 3 {
		return ver, errors.New("not a Switchyard database")
	}
	return ver, nil
}

// LastRestore returns the JSON recorded by SetLastRestore ("" if none).
func (s *Store) LastRestore(ctx context.Context) (string, error) {
	return s.kvGet(ctx, kvLastRestore)
}

// SetLastRestore records the result of the last restore (JSON).
func (s *Store) SetLastRestore(ctx context.Context, v string) error {
	return s.kvSet(ctx, kvLastRestore, v)
}

// SetClashSecret replaces the sing-box Clash API secret (a restore keeps
// the one of this machine).
func (s *Store) SetClashSecret(ctx context.Context, secret string) error {
	if secret == "" {
		return errors.New("empty clash secret")
	}
	return s.kvSet(ctx, kvClashSecret, secret)
}

// ClearSetupToken deletes the first-run setup token (a restore consumes it).
func (s *Store) ClearSetupToken(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key IN (?, ?)`, kvSetupToken, kvSetupTokenExpires)
		return err
	})
}

// HostTrafficRow is one stored hour of this host's NIC traffic.
type HostTrafficRow struct {
	Hour  int64
	Iface string
	RX    int64
	TX    int64
}

// HostTrafficData is everything that describes this machine's own NIC
// traffic: the hourly rows, the settings (kv host_traffic, raw) and the
// host part of the counter state. A restore keeps it from the machine it
// runs on, like the other local values: NIC traffic belongs to one host.
type HostTrafficData struct {
	Rows     []HostTrafficRow
	Settings string // raw kv value ("" = none)
	State    TrafficState
	StateOK  bool
}

// ReadHostTrafficFile reads the host traffic data of the database file at
// path read-only (the WAL is honoured; nothing in the database changes).
// ok is false when path does not exist.
func ReadHostTrafficFile(ctx context.Context, path string) (d HostTrafficData, ok bool, err error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return d, false, nil
		}
		return d, false, err
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		return d, false, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='host_traffic_hourly'`).Scan(&n); err != nil {
		return d, false, err
	}
	if n > 0 {
		rows, err := db.QueryContext(ctx, `SELECT hour, iface, rx, tx FROM host_traffic_hourly ORDER BY hour`)
		if err != nil {
			return d, false, err
		}
		for rows.Next() {
			var r HostTrafficRow
			if err := rows.Scan(&r.Hour, &r.Iface, &r.RX, &r.TX); err != nil {
				rows.Close()
				return d, false, err
			}
			d.Rows = append(d.Rows, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return d, false, err
		}
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='kv'`).Scan(&n); err != nil {
		return d, false, err
	}
	if n > 0 {
		if d.Settings, err = kvGetQ(ctx, db, kvHostTraffic); err != nil {
			return d, false, err
		}
		raw, err := kvGetQ(ctx, db, kvTrafficState)
		if err != nil {
			return d, false, err
		}
		if raw != "" && json.Unmarshal([]byte(raw), &d.State) == nil {
			d.StateOK = true
		}
	}
	return d, true, nil
}

// ReplaceHostTraffic swaps this database's host traffic data for d: every
// host_traffic_hourly row and the host_traffic settings are replaced, and
// the counter state keeps only d's host part (the gateway part of a
// restored database came from another sing-box, so it is dropped).
func (s *Store) ReplaceHostTraffic(ctx context.Context, d HostTrafficData) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM host_traffic_hourly`); err != nil {
			return err
		}
		for _, r := range d.Rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO host_traffic_hourly (hour, iface, rx, tx) VALUES (?,?,?,?)`,
				r.Hour, r.Iface, r.RX, r.TX); err != nil {
				return err
			}
		}
		if d.Settings == "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key = ?`, kvHostTraffic); err != nil {
				return err
			}
		} else if err := kvSetTx(ctx, tx, kvHostTraffic, d.Settings); err != nil {
			return err
		}
		if !d.StateOK || !d.State.HostOK {
			_, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key = ?`, kvTrafficState)
			return err
		}
		st := TrafficState{HostIface: d.State.HostIface, HostBootID: d.State.HostBootID,
			HostRx: d.State.HostRx, HostTx: d.State.HostTx, HostOK: true, At: d.State.At}
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		return kvSetTx(ctx, tx, kvTrafficState, string(raw))
	})
}
