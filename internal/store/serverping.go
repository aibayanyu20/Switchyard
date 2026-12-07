package store

// 家到服务器的延迟 (api/serverping.go): the rounds of the last 24 h are kept
// here so a restart does not empty the strip, and the interval setting
// (kv server_ping). Rows are small (one per server per round, 48 a day per
// server at the default interval) and pruned every round.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// migrationServerPing: one row per server per round. at is unix ms, ms /
// relay_ms -1 = none, key the target (a new one drops the old rows).
const migrationServerPing = `CREATE TABLE server_ping_rounds (
	id       INTEGER PRIMARY KEY,
	relay_id INTEGER NOT NULL,
	at       INTEGER NOT NULL,
	key      TEXT    NOT NULL,
	ms       INTEGER NOT NULL,
	sent     INTEGER NOT NULL,
	lost     INTEGER NOT NULL,
	err      TEXT    NOT NULL DEFAULT '',
	relay_ms INTEGER NOT NULL DEFAULT -1,
	manual   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX server_ping_rounds_relay_at ON server_ping_rounds(relay_id, at);`

const kvServerPing = "server_ping"

// The intervals 家到服务器的延迟 can be measured at (minutes).
const (
	ServerPingEveryDef = 30
	ServerPingEveryAlt = 60
)

// ServerPingSettings is how often a scheduled round runs.
type ServerPingSettings struct {
	EveryMin int `json:"everyMin"`
}

// ValidServerPingEvery: 30 or 60 minutes.
func ValidServerPingEvery(min int) bool {
	return min == ServerPingEveryDef || min == ServerPingEveryAlt
}

// GetServerPing returns the settings (every 30 min when never set or the
// stored value is not one of the allowed ones).
func (s *Store) GetServerPing(ctx context.Context) (ServerPingSettings, error) {
	c := ServerPingSettings{EveryMin: ServerPingEveryDef}
	raw, err := s.kvGet(ctx, kvServerPing)
	if err != nil || raw == "" {
		return c, err
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil || !ValidServerPingEvery(c.EveryMin) {
		return ServerPingSettings{EveryMin: ServerPingEveryDef}, err
	}
	return c, nil
}

// SetServerPing stores the settings (the caller validated them).
func (s *Store) SetServerPing(ctx context.Context, c ServerPingSettings) error {
	if !ValidServerPingEvery(c.EveryMin) {
		return fmt.Errorf("server ping interval %d min not allowed", c.EveryMin)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.kvSet(ctx, kvServerPing, string(raw))
}

// ServerPingRound is one server's result of one round.
type ServerPingRound struct {
	RelayID    int64
	At         time.Time
	Key        string // the target measured
	MS         int    // -1 = none answered
	Sent, Lost int
	Err        string
	RelayMS    int // -1 = unknown
	Manual     bool
}

// AddServerPingRounds stores rs in one transaction: a row with a new key
// first drops its server's rows of other keys. Then every row older than
// before, and the rows of servers that no longer exist, are deleted.
func (s *Store) AddServerPingRounds(ctx context.Context, rs []ServerPingRound, before time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, r := range rs {
			if _, err := tx.ExecContext(ctx, `DELETE FROM server_ping_rounds WHERE relay_id = ? AND key <> ?`, r.RelayID, r.Key); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO server_ping_rounds (relay_id, at, key, ms, sent, lost, err, relay_ms, manual)
				VALUES (?,?,?,?,?,?,?,?,?)`, r.RelayID, r.At.UnixMilli(), r.Key, r.MS, r.Sent, r.Lost, r.Err, r.RelayMS, b2i(r.Manual)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM server_ping_rounds WHERE at < ? OR relay_id NOT IN (SELECT id FROM relays)`, before.UnixMilli())
		return err
	})
}

// ServerPingRoundsSince returns the rows at or after since, oldest first.
func (s *Store) ServerPingRoundsSince(ctx context.Context, since time.Time) ([]ServerPingRound, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT relay_id, at, key, ms, sent, lost, err, relay_ms, manual
		FROM server_ping_rounds WHERE at >= ? ORDER BY at, id`, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServerPingRound
	for rows.Next() {
		var r ServerPingRound
		var at int64
		var manual int
		if err := rows.Scan(&r.RelayID, &at, &r.Key, &r.MS, &r.Sent, &r.Lost, &r.Err, &r.RelayMS, &manual); err != nil {
			return nil, err
		}
		r.At, r.Manual = time.UnixMilli(at).UTC(), manual != 0
		out = append(out, r)
	}
	return out, rows.Err()
}
