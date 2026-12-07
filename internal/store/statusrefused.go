package store

// 服务器实时状态 (api/serverstatus.go): when a server refused the panel's
// login (wrong password or key, host key changed …) the status session
// waits 15 min before it tries again, so fail2ban / faillock do not ban the
// home IP. That hold is kept here (kv status_refused) so a restart of the
// process — by hand or a crash loop under systemd — does not log in again
// at once.

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"
)

const kvStatusRefused = "status_refused"

// statusRefusedKeep: older entries are dropped on every write (the hold is
// far shorter).
const statusRefusedKeep = 24 * time.Hour

// StatusRefused is the last refused login of one server.
type StatusRefused struct {
	Key string    `json:"key"` // the login (api statusKey) that was refused
	At  time.Time `json:"at"`
	Err string    `json:"err"`
}

func readStatusRefused(ctx context.Context, q queryer) (map[string]StatusRefused, error) {
	m := map[string]StatusRefused{}
	raw, err := kvGetQ(ctx, q, kvStatusRefused)
	if err != nil || raw == "" {
		return m, err
	}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return map[string]StatusRefused{}, nil // unreadable: as if none
	}
	return m, nil
}

// GetStatusRefused returns server relayID's last refused login (ok false =
// none).
func (s *Store) GetStatusRefused(ctx context.Context, relayID int64) (StatusRefused, bool, error) {
	m, err := readStatusRefused(ctx, s.db)
	if err != nil {
		return StatusRefused{}, false, err
	}
	r, ok := m[strconv.FormatInt(relayID, 10)]
	return r, ok, nil
}

// SetStatusRefused records (r != nil) or clears (r == nil) server relayID's
// refused login.
func (s *Store) SetStatusRefused(ctx context.Context, relayID int64, r *StatusRefused) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		m, err := readStatusRefused(ctx, tx)
		if err != nil {
			return err
		}
		id := strconv.FormatInt(relayID, 10)
		if r == nil {
			if _, ok := m[id]; !ok {
				return nil
			}
			delete(m, id)
		} else {
			m[id] = *r
			cut := r.At.Add(-statusRefusedKeep)
			for k, v := range m {
				if v.At.Before(cut) {
					delete(m, k)
				}
			}
		}
		if len(m) == 0 {
			_, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key = ?`, kvStatusRefused)
			return err
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		return kvSetTx(ctx, tx, kvStatusRefused, string(raw))
	})
}
