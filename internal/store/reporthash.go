package store

// v0.33 状态上报: a deployed server's sy-agent POSTs its status to the
// subscription port (api/agentreport.go) with a bearer token. Only the
// sha256 hex of the token is kept, on the server's row.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"switchyard/internal/model"
)

// migrationReportHash: relays.report_hash, NULL = no 状态上报 configured.
const migrationReportHash = `ALTER TABLE relays ADD COLUMN report_hash TEXT;`

// SetRelayReportHash stores the report token hash of server id ("" = NULL,
// reporting off). ErrNotFound when there is no such server.
func (s *Store) SetRelayReportHash(ctx context.Context, id int64, hash string) error {
	var v any
	if hash != "" {
		v = hash
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE relays SET report_hash=? WHERE id=?`, v, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return fmt.Errorf("%w: 中转机 %d", ErrNotFound, id)
		}
		return nil
	})
}

// RelayByReportHash is the server whose report token hashes to hash.
// ErrNotFound when none ("" never matches).
func (s *Store) RelayByReportHash(ctx context.Context, hash string) (model.Relay, error) {
	if hash == "" {
		return model.Relay{}, fmt.Errorf("%w: 上报令牌", ErrNotFound)
	}
	r, err := scanRelay(s.db.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relays WHERE report_hash=? ORDER BY id LIMIT 1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Relay{}, fmt.Errorf("%w: 上报令牌", ErrNotFound)
	}
	return r, err
}
