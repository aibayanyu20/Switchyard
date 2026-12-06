package store

// 连接 page (v0.32): whether ended connections (已结束) and the request log
// (请求日志) are recorded in the background, also while the page is closed,
// and whether (and how long / how much) the recorded rows are kept on disk
// as day files (长期保存, internal/connlog under <data>/logs/connections).
// Only these settings are stored in the database; the rows themselves are
// in memory and, with 长期保存, in the log files (never in backups).

import (
	"context"
	"encoding/json"
	"fmt"
)

const kvConnLog = "connection_log"

// Limits of the 长期保存 settings.
const (
	HistoryDaysMin = 1
	HistoryDaysMax = 30
	HistoryDaysDef = 7
	HistoryMBMin   = 64
	HistoryMBMax   = 4096
	HistoryMBDef   = 512
)

// ConnLogSettings are the 连接 page's recording settings.
type ConnLogSettings struct {
	// Record: keep recording 已结束 and 请求日志 while the page is closed.
	Record bool `json:"record"`
	// History (长期保存): also append the recorded rows to day files.
	History bool `json:"history"`
	// HistoryDays: days kept, today included (1-30).
	HistoryDays int `json:"historyDays"`
	// HistoryMaxMB: all log files together at most (64-4096 MB).
	HistoryMaxMB int `json:"historyMaxMB"`
}

// DefaultConnLog: recording in the background, kept 7 days / 512 MB.
func DefaultConnLog() ConnLogSettings {
	return ConnLogSettings{Record: true, History: true, HistoryDays: HistoryDaysDef, HistoryMaxMB: HistoryMBDef}
}

// Normalize replaces out-of-range limits by the defaults.
func (c ConnLogSettings) Normalize() ConnLogSettings {
	if c.HistoryDays < HistoryDaysMin || c.HistoryDays > HistoryDaysMax {
		c.HistoryDays = HistoryDaysDef
	}
	if c.HistoryMaxMB < HistoryMBMin || c.HistoryMaxMB > HistoryMBMax {
		c.HistoryMaxMB = HistoryMBDef
	}
	return c
}

// GetConnLog returns the settings (DefaultConnLog when never set; fields a
// stored value lacks, like the 长期保存 ones of a v0.32 beta, are the
// defaults).
func (s *Store) GetConnLog(ctx context.Context) (ConnLogSettings, error) {
	c := DefaultConnLog()
	raw, err := s.kvGet(ctx, kvConnLog)
	if err != nil || raw == "" {
		return c, err
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return DefaultConnLog(), fmt.Errorf("decode connection log settings: %w", err)
	}
	return c.Normalize(), nil
}

// SetConnLog stores the settings.
func (s *Store) SetConnLog(ctx context.Context, c ConnLogSettings) error {
	raw, err := json.Marshal(c.Normalize())
	if err != nil {
		return err
	}
	return s.kvSet(ctx, kvConnLog, string(raw))
}
