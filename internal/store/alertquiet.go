package store

// v0.36 提醒「标记已处理」: the checks (usage.go, quota.go, serverinfo.go …)
// raise their alerts again on every run while the condition holds, and the
// open-alert index (alerts_open) only dedupes unresolved rows, so a reminder
// the admin marked as handled used to come back at the next pull (~15 min).
// Resolving by hand now also keeps that kind+ref quiet for a while
// (alert_quiet): RaiseAlert opens no new row for it until `until`, unless
// it comes back more severe (warn → crit) than when it was marked.

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// migrationAlertQuiet: one row per kind+ref the admin marked as handled.
// level = the level of the alert when marked; until = RFC3339 UTC.
const migrationAlertQuiet = `CREATE TABLE alert_quiet (
	kind  TEXT NOT NULL,
	ref   TEXT NOT NULL,
	level TEXT NOT NULL,
	until TEXT NOT NULL,
	PRIMARY KEY (kind, ref)
);`

// Alert quiet periods offered for 「标记已处理」.
const (
	AlertQuietDefault = 24 * time.Hour
	AlertQuietMax     = 30 * 24 * time.Hour
)

// alertRank orders alert levels; an unknown level ranks lowest.
func alertRank(level string) int {
	switch level {
	case "crit":
		return 2
	case "warn":
		return 1
	}
	return 0
}

// alertQuieted reports whether kind+ref is still quiet for an alert of
// level (marked handled at that level or a higher one, until after now).
func alertQuieted(ctx context.Context, tx *sql.Tx, kind, ref, level string, at time.Time) (bool, error) {
	var lv, until string
	err := tx.QueryRowContext(ctx, `SELECT level, until FROM alert_quiet WHERE kind=? AND ref=?`, kind, ref).Scan(&lv, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return at.Before(parseTime(until)) && alertRank(level) <= alertRank(lv), nil
}

// AlertQuietUntil returns until when kind+ref is kept quiet (nil = not, or
// no longer).
func (s *Store) AlertQuietUntil(ctx context.Context, kind, ref string) (*time.Time, error) {
	var until string
	err := s.db.QueryRowContext(ctx, `SELECT until FROM alert_quiet WHERE kind=? AND ref=?`, kind, ref).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t := parseTime(until)
	if !now().Before(t) {
		return nil, nil
	}
	return &t, nil
}

// dropAlertQuiet forgets the quiet periods of ref and of its sub-refs
// ("server:N/<key>"), for a deleted subscriber / server / external sub.
func dropAlertQuiet(ctx context.Context, tx *sql.Tx, ref string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM alert_quiet WHERE ref=? OR ref LIKE ?`, ref, ref+"/%")
	return err
}
