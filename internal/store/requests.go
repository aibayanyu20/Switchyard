package store

// 待处理请求 (v0.25): the requests internal/reqlog picked from sing-box's log,
// one row per device, kind and host. They say which sites people visit, so they
// are kept for requestsKept only and never part of a backup (Snapshot).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"switchyard/internal/model"
)

const migrationRequests = `CREATE TABLE request_log (
	device_id INTEGER NOT NULL, -- 0 = a LAN client that is no device
	kind TEXT NOT NULL,
	host TEXT NOT NULL,
	site TEXT NOT NULL,
	is_ip INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	network TEXT NOT NULL DEFAULT '',
	outbound TEXT NOT NULL DEFAULT '',
	rule TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	hits INTEGER NOT NULL DEFAULT 0,
	no_rule INTEGER NOT NULL DEFAULT 0, -- failed: how many of hits were connections without a rule
	first_seen INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	PRIMARY KEY (device_id, kind, host)
) WITHOUT ROWID;
CREATE INDEX request_log_seen ON request_log(last_seen);
CREATE TABLE request_ignored (
	site TEXT PRIMARY KEY,
	created_at INTEGER NOT NULL
) WITHOUT ROWID;`

const (
	kvRequestLog = "request_log"
	// RequestsKept is how long a request stays listed after it was last seen.
	RequestsKept = 7 * 24 * time.Hour
	// MaxRequestRows and MaxRequestIPs bound the table, names and bare
	// addresses on their own (the oldest go first); the others are the share
	// of one device.
	MaxRequestRows      = 5000
	MaxRequestIPs       = 1000
	maxDeviceRequests   = 1500
	maxDeviceRequestIPs = 300
)

// RequestLogSettings says whose requests are collected. Off by default.
type RequestLogSettings struct {
	Enabled bool `json:"enabled"`
	// DeviceIDs are the devices it is on for; Unknown: also LAN clients that
	// are no device (其他设备).
	DeviceIDs []int64 `json:"deviceIds"`
	Unknown   bool    `json:"unknown"`
}

// Covers reports whether requests of device id (0 = no device) are collected.
func (c RequestLogSettings) Covers(id int64) bool {
	if !c.Enabled {
		return false
	}
	if id == 0 {
		return c.Unknown
	}
	for _, d := range c.DeviceIDs {
		if d == id {
			return true
		}
	}
	return false
}

// RequestKey identifies a row.
type RequestKey struct {
	DeviceID int64
	Kind     string
	Host     string
}

// RequestRow is one host a device asked for.
type RequestRow struct {
	RequestKey
	Site      string
	IsIP      bool
	Source    string
	IP        string
	Port      int
	Network   string
	Outbound  string
	Rule      string
	Error     string
	Hits      int64
	NoRule    int64 // Failed: how many of Hits were connections no rule matched
	FirstSeen time.Time
	LastSeen  time.Time
}

// GetRequestLog returns the settings (the zero value when never set).
func (s *Store) GetRequestLog(ctx context.Context) (RequestLogSettings, error) {
	c := RequestLogSettings{DeviceIDs: []int64{}}
	raw, err := s.kvGet(ctx, kvRequestLog)
	if err != nil || raw == "" {
		return c, err
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, fmt.Errorf("decode request log settings: %w", err)
	}
	if c.DeviceIDs == nil {
		c.DeviceIDs = []int64{}
	}
	return c, nil
}

// SetRequestLog stores the settings and drops the rows they no longer cover.
func (s *Store) SetRequestLog(ctx context.Context, c RequestLogSettings) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := kvSetTx(ctx, tx, kvRequestLog, string(raw)); err != nil {
			return err
		}
		keep := []string{"-1"}
		if c.Enabled {
			for _, id := range c.DeviceIDs {
				keep = append(keep, fmt.Sprint(id))
			}
			if c.Unknown {
				keep = append(keep, "0")
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM request_log WHERE device_id NOT IN (`+strings.Join(keep, ",")+`)`)
		return err
	})
}

// AddRequests adds rows to the log (hits are added up, the rest is replaced).
func (s *Store) AddRequests(ctx context.Context, rows []RequestRow) error {
	if len(rows) == 0 {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		st, err := tx.PrepareContext(ctx, `INSERT INTO request_log
			(device_id, kind, host, site, is_ip, source, ip, port, network, outbound, rule, error, hits, no_rule, first_seen, last_seen)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(device_id, kind, host) DO UPDATE SET site=excluded.site, source=excluded.source, ip=excluded.ip,
				port=excluded.port, network=excluded.network, outbound=excluded.outbound, rule=excluded.rule, error=excluded.error,
				hits=hits+excluded.hits, no_rule=no_rule+excluded.no_rule, last_seen=MAX(last_seen, excluded.last_seen)`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, r := range rows {
			if _, err := st.ExecContext(ctx, r.DeviceID, r.Kind, r.Host, r.Site, b2i(r.IsIP), r.Source, r.IP, r.Port, r.Network, r.Outbound, r.Rule, r.Error,
				r.Hits, r.NoRule, r.FirstSeen.Unix(), r.LastSeen.Unix()); err != nil {
				return err
			}
		}
		return trimRequests(ctx, tx)
	})
}

// trimRequests keeps the table within its limits.
func trimRequests(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM request_log WHERE (device_id, kind, host) IN (
		SELECT device_id, kind, host FROM (SELECT device_id, kind, host, is_ip,
			ROW_NUMBER() OVER (PARTITION BY is_ip ORDER BY last_seen DESC) AS n,
			ROW_NUMBER() OVER (PARTITION BY is_ip, device_id ORDER BY last_seen DESC) AS own FROM request_log)
		WHERE n > IIF(is_ip, ?, ?) OR own > IIF(is_ip, ?, ?))`, MaxRequestIPs, MaxRequestRows, maxDeviceRequestIPs, maxDeviceRequests)
	return err
}

// ListRequests returns every row, the most recent first.
func (s *Store) ListRequests(ctx context.Context) ([]RequestRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, kind, host, site, is_ip, source, ip, port, network, outbound, rule, error, hits, no_rule, first_seen, last_seen
		FROM request_log ORDER BY last_seen DESC, host`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RequestRow
	for rows.Next() {
		var r RequestRow
		var first, last int64
		if err := rows.Scan(&r.DeviceID, &r.Kind, &r.Host, &r.Site, &r.IsIP, &r.Source, &r.IP, &r.Port, &r.Network, &r.Outbound, &r.Rule, &r.Error, &r.Hits, &r.NoRule, &first, &last); err != nil {
			return nil, err
		}
		r.FirstSeen, r.LastSeen = time.Unix(first, 0).UTC(), time.Unix(last, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRequests deletes the rows with the given keys. NoRule counts along with
// the unmatched row of the host: it starts again with it.
func (s *Store) DeleteRequests(ctx context.Context, keys []RequestKey) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, k := range keys {
			if _, err := tx.ExecContext(ctx, `DELETE FROM request_log WHERE device_id=? AND kind=? AND host=?`, k.DeviceID, k.Kind, k.Host); err != nil {
				return err
			}
			if k.Kind != "unmatched" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE request_log SET no_rule=0 WHERE device_id=? AND kind='failed' AND host=?`, k.DeviceID, k.Host); err != nil {
				return err
			}
		}
		return nil
	})
}

// PruneRequests drops what was last seen before t and rows of deleted devices.
func (s *Store) PruneRequests(ctx context.Context, t time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM request_log WHERE last_seen < ? OR (device_id <> 0 AND device_id NOT IN (SELECT id FROM devices))`, t.Unix())
		return err
	})
}

// IgnoreSites adds sites to the ignored ones and drops their rows.
func (s *Store) IgnoreSites(ctx context.Context, sites []string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, x := range sites {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO request_ignored(site, created_at) VALUES (?,?)`, x, now.Unix()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM request_log WHERE site=?`, x); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnignoreSite lists site again when it is next seen.
func (s *Store) UnignoreSite(ctx context.Context, site string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM request_ignored WHERE site=?`, site)
		return err
	})
}

// IgnoredSites returns the ignored sites, the latest first.
func (s *Store) IgnoredSites(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT site FROM request_ignored ORDER BY created_at DESC, site`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RuleLists are whole rule lists to replace (nil = leave alone).
type RuleLists struct {
	Devices  map[int64][]model.Rule
	Profiles map[int64][]model.ProfileRule
	Global   []model.Rule
}

// SaveRuleLists replaces them in one transaction.
func (s *Store) SaveRuleLists(ctx context.Context, l RuleLists) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for id, rules := range l.Devices {
			if err := replaceRulesTx(ctx, tx, id, rules); err != nil {
				return err
			}
		}
		for id, rules := range l.Profiles {
			res, err := tx.ExecContext(ctx, `UPDATE rule_profiles SET updated_at=? WHERE id=?`, fmtTime(now()), id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("%w: rule profile %d", ErrNotFound, id)
			}
			if err := writeProfileRules(ctx, tx, id, rules); err != nil {
				return err
			}
		}
		if l.Global != nil {
			if _, err := setGlobalRulesTx(ctx, tx, l.Global); err != nil {
				return err
			}
		}
		return nil
	})
}

// dropLocal empties what a backup leaves out of the database file at path (a
// snapshot): the request log, this host's LAN networks and the servers waiting
// for subscriber changes with their alerts. A restored copy would otherwise
// deploy its old subscribers to them by itself.
func dropLocal(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?_pragma=journal_mode(MEMORY)&_pragma=secure_delete(ON)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, `DELETE FROM request_log`); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, `DELETE FROM alerts WHERE kind = 'push_failed' AND resolved_at IS NULL`); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM kv WHERE key IN (?, ?, ?)`, kvLastLAN, kvPushServers, kvPushHeld)
	return err
}
