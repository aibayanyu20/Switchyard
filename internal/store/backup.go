package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// 备份与迁移 helpers (internal/backup).

const kvLastRestore = "last_restore"

// SchemaVersion is the newest database schema this binary supports
// (PRAGMA user_version after all migrations).
func SchemaVersion() int { return len(migrations) }

// Snapshot writes a consistent copy of the live database to path with
// "VACUUM INTO" (safe while the server keeps writing). path must not exist
// or be an empty file.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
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
