package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers driver "sqlite"

	"switchyard/internal/model"
)

const maxConfigVersions = 50

type impl struct {
	db *sql.DB
	// wmu serialises writers so concurrent transactions never race for the
	// SQLite write lock (busy_timeout still covers external writers).
	wmu sync.Mutex
}

// migrations[i] upgrades user_version i -> i+1.
var migrations = []string{
	`CREATE TABLE nodes (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT    NOT NULL DEFAULT '',
		source     TEXT    NOT NULL DEFAULT '',
		protocol   TEXT    NOT NULL DEFAULT '',
		server     TEXT    NOT NULL DEFAULT '',
		port       INTEGER NOT NULL DEFAULT 0,
		transport  TEXT    NOT NULL DEFAULT '',
		security   TEXT    NOT NULL DEFAULT '',
		outbound   TEXT    NOT NULL,
		share_link TEXT    NOT NULL DEFAULT '',
		enabled    INTEGER NOT NULL DEFAULT 1,
		latency_ms INTEGER,
		latency_at TEXT,
		created_at TEXT    NOT NULL,
		updated_at TEXT    NOT NULL
	);
	CREATE TABLE devices (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		name             TEXT    NOT NULL UNIQUE,
		note             TEXT    NOT NULL DEFAULT '',
		access           TEXT    NOT NULL DEFAULT '',
		username         TEXT    NOT NULL UNIQUE,
		password         TEXT    NOT NULL DEFAULT '',
		default_outbound TEXT    NOT NULL DEFAULT 'direct',
		enabled          INTEGER NOT NULL DEFAULT 1,
		created_at       TEXT    NOT NULL,
		updated_at       TEXT    NOT NULL
	);
	CREATE TABLE rules (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
		position  INTEGER NOT NULL,
		enabled   INTEGER NOT NULL DEFAULT 1,
		match     TEXT    NOT NULL,
		outbound  TEXT    NOT NULL,
		note      TEXT    NOT NULL DEFAULT ''
	);
	CREATE INDEX rules_device_pos ON rules(device_id, position);
	CREATE INDEX rules_outbound ON rules(outbound);
	CREATE TABLE settings (
		id   INTEGER PRIMARY KEY CHECK (id = 1),
		data TEXT NOT NULL
	);
	CREATE TABLE config_versions (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		reason     TEXT NOT NULL DEFAULT '',
		status     TEXT NOT NULL DEFAULT '',
		error      TEXT NOT NULL DEFAULT '',
		config     TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	);
	CREATE INDEX config_versions_status ON config_versions(status, id);
	CREATE TABLE kv (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	// v0.3: persisted "检测连接" result (JSON model.DeviceCheck, NULL = never).
	`ALTER TABLE devices ADD COLUMN last_check TEXT;`,
}

const kvAdminHash = "admin_password_hash"

func open(path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_txlock", "immediate")
	dsn := "file:" + sqliteURIPath(path) + "?" + q.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(8)
	s := &Store{impl: impl{db: db}}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) close() error { return s.db.Close() }

// uriPathEscaper escapes the characters SQLite's URI parser treats specially
// in the path part ('%' starts an escape, '?' the query, '#' the fragment).
var uriPathEscaper = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")

// sqliteURIPath turns a filesystem path into the path component of a SQLite
// "file:" URI so the database lands at exactly that path.
func sqliteURIPath(path string) string {
	p := uriPathEscaper.Replace(path)
	// "file://x" would be parsed as an authority; collapse to a single slash
	// form that SQLite reads as an absolute path.
	if strings.HasPrefix(p, "//") {
		p = "/" + strings.TrimLeft(p, "/")
	}
	return p
}

// canonRef normalises a node reference ("node:01" -> "node:1") so stored refs
// can be compared by string; other values are returned unchanged.
func canonRef(r model.OutboundRef) model.OutboundRef {
	if id, ok := r.NodeID(); ok {
		return model.NodeRef(id)
	}
	return r
}

// refersTo reports whether the stored ref points at node id, tolerating
// non-canonical spellings written before canonicalisation existed.
func refersTo(r string, id int64) bool {
	got, ok := model.OutboundRef(r).NodeID()
	return ok && got == id
}

func (s *Store) migrate(ctx context.Context) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var fk int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		return fmt.Errorf("check pragmas: %w", err)
	}
	if fk != 1 {
		return errors.New("store: foreign_keys pragma not enabled")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ver int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&ver); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if ver > len(migrations) {
		return fmt.Errorf("store: database schema version %d is newer than supported %d", ver, len(migrations))
	}
	for i := ver; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	if ver != len(migrations) {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
			return err
		}
	}
	// Seed settings on first open.
	def, _ := json.Marshal(model.DefaultSettings())
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO settings(id, data) VALUES (1, ?)`, string(def)); err != nil {
		return fmt.Errorf("seed settings: %w", err)
	}
	return tx.Commit()
}

// write runs fn in a write transaction serialised by wmu.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func now() time.Time { return time.Now().UTC() }

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// mapUnique converts a UNIQUE constraint error into ErrConflict.
func mapUnique(err error, d model.Device) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "UNIQUE constraint failed") {
		return err
	}
	switch {
	case strings.Contains(msg, "devices.username"):
		return fmt.Errorf("%w: 用户名 %q 已被使用 / username %q already used", ErrConflict, d.Username, d.Username)
	case strings.Contains(msg, "devices.name"):
		return fmt.Errorf("%w: 设备名 %q 已存在 / device name %q already used", ErrConflict, d.Name, d.Name)
	}
	return fmt.Errorf("%w: %s", ErrConflict, msg)
}

func validateOutbound(n *model.Node) error {
	raw := strings.TrimSpace(string(n.Outbound))
	if !strings.HasPrefix(raw, "{") {
		return errors.New("outbound must be a JSON object with a \"type\"")
	}
	return n.SummarizeOutbound()
}

// ---------------------------------------------------------------------------
// nodes
// ---------------------------------------------------------------------------

const nodeCols = `id, name, source, protocol, server, port, transport, security, outbound,
	share_link, enabled, latency_ms, latency_at, created_at, updated_at`

func scanNode(sc interface{ Scan(...any) error }) (model.Node, error) {
	var (
		n                  model.Node
		outbound           string
		enabled            int
		latMs              sql.NullInt64
		latAt              sql.NullString
		createdAt, updated string
	)
	if err := sc.Scan(&n.ID, &n.Name, &n.Source, &n.Protocol, &n.Server, &n.Port, &n.Transport,
		&n.Security, &outbound, &n.ShareLink, &enabled, &latMs, &latAt, &createdAt, &updated); err != nil {
		return n, err
	}
	n.Outbound = json.RawMessage(outbound)
	n.Enabled = enabled != 0
	if latMs.Valid {
		v := int(latMs.Int64)
		n.LatencyMs = &v
	}
	if latAt.Valid {
		t := parseTime(latAt.String)
		n.LatencyAt = &t
	}
	n.CreatedAt = parseTime(createdAt)
	n.UpdatedAt = parseTime(updated)
	return n, nil
}

func (s *Store) listNodes(ctx context.Context) ([]model.Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes ORDER BY source, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) getNode(ctx context.Context, id int64) (model.Node, error) {
	return getNodeQ(ctx, s.db, id)
}

func getNodeQ(ctx context.Context, q queryer, id int64) (model.Node, error) {
	n, err := scanNode(q.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, fmt.Errorf("%w: node %d", ErrNotFound, id)
	}
	return n, err
}

func (s *Store) createNodes(ctx context.Context, nodes []model.Node) ([]model.Node, error) {
	out := make([]model.Node, len(nodes))
	for i, n := range nodes {
		if err := validateOutbound(&n); err != nil {
			return nil, fmt.Errorf("node %d (%s): %w", i, n.Name, err)
		}
		out[i] = n
	}
	err := s.write(ctx, func(tx *sql.Tx) error {
		t := now()
		for i := range out {
			n := &out[i]
			n.CreatedAt, n.UpdatedAt = t, t
			var latMs, latAt any
			if n.LatencyMs != nil {
				latMs = *n.LatencyMs
			}
			if n.LatencyAt != nil {
				u := n.LatencyAt.UTC()
				n.LatencyAt = &u
				latAt = fmtTime(u)
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO nodes
				(name, source, protocol, server, port, transport, security, outbound, share_link,
				 enabled, latency_ms, latency_at, created_at, updated_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				n.Name, n.Source, n.Protocol, n.Server, n.Port, n.Transport, n.Security,
				string(n.Outbound), n.ShareLink, b2i(n.Enabled), latMs, latAt, fmtTime(t), fmtTime(t))
			if err != nil {
				return err
			}
			if n.ID, err = res.LastInsertId(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) updateNode(ctx context.Context, n model.Node) (model.Node, error) {
	if err := validateOutbound(&n); err != nil {
		return model.Node{}, err
	}
	var result model.Node
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?, source=?, protocol=?, server=?, port=?,
			transport=?, security=?, outbound=?, enabled=?, updated_at=? WHERE id=?`,
			n.Name, n.Source, n.Protocol, n.Server, n.Port, n.Transport, n.Security,
			string(n.Outbound), b2i(n.Enabled), fmtTime(now()), n.ID)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, n.ID)
		}
		result, err = getNodeQ(ctx, tx, n.ID)
		return err
	})
	return result, err
}

func (s *Store) deleteNode(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE id=?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, id)
		}
		rows, err := tx.QueryContext(ctx, `SELECT name, default_outbound FROM devices WHERE default_outbound LIKE 'node:%'
			UNION ALL SELECT d.name, r.outbound FROM devices d JOIN rules r ON r.device_id = d.id WHERE r.outbound LIKE 'node:%'`)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		var names []string
		for rows.Next() {
			var nm, out string
			if err := rows.Scan(&nm, &out); err != nil {
				rows.Close()
				return err
			}
			if refersTo(out, id) && !seen[nm] {
				seen[nm] = true
				names = append(names, nm)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		sort.Strings(names)
		st, err := getSettingsQ(ctx, tx)
		if err != nil {
			return err
		}
		inSettings := refersTo(string(st.RuleSetDetour), id)
		if len(names) > 0 || inSettings {
			var parts []string
			if len(names) > 0 {
				parts = append(parts, fmt.Sprintf("设备 / devices: %s", strings.Join(names, ", ")))
			}
			if inSettings {
				parts = append(parts, "设置 / settings: ruleSetDetour")
			}
			return fmt.Errorf("%w: 节点 %d 仍被引用 / node %d is still referenced by %s",
				ErrConflict, id, id, strings.Join(parts, "; "))
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id)
		return err
	})
}

func (s *Store) setNodeLatency(ctx context.Context, id int64, ms int) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE nodes SET latency_ms=?, latency_at=? WHERE id=?`,
			ms, fmtTime(now()), id)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, id)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// devices & rules
// ---------------------------------------------------------------------------

const deviceCols = `id, name, note, access, username, password, default_outbound, enabled, created_at, updated_at, last_check`

func scanDevice(sc interface{ Scan(...any) error }) (model.Device, error) {
	var (
		d                  model.Device
		access, defOut     string
		enabled            int
		createdAt, updated string
		lastCheck          sql.NullString
	)
	if err := sc.Scan(&d.ID, &d.Name, &d.Note, &access, &d.Username, &d.Password, &defOut,
		&enabled, &createdAt, &updated, &lastCheck); err != nil {
		return d, err
	}
	if lastCheck.Valid && lastCheck.String != "" {
		var c model.DeviceCheck
		// A corrupt value is treated as "never checked" rather than
		// failing every device read.
		if json.Unmarshal([]byte(lastCheck.String), &c) == nil {
			d.LastCheck = &c
		}
	}
	d.Access = model.AccessMethod(access)
	d.DefaultOutbound = model.OutboundRef(defOut)
	d.Enabled = enabled != 0
	d.CreatedAt = parseTime(createdAt)
	d.UpdatedAt = parseTime(updated)
	d.Rules = []model.Rule{}
	return d, nil
}

func scanRule(sc interface{ Scan(...any) error }) (int64, model.Rule, error) {
	var (
		r        model.Rule
		devID    int64
		enabled  int
		match    string
		outbound string
	)
	if err := sc.Scan(&r.ID, &devID, &enabled, &match, &outbound, &r.Note); err != nil {
		return 0, r, err
	}
	r.Enabled = enabled != 0
	r.Outbound = model.OutboundRef(outbound)
	if err := json.Unmarshal([]byte(match), &r.Match); err != nil {
		return 0, r, fmt.Errorf("rule %d: bad match JSON: %w", r.ID, err)
	}
	return devID, r, nil
}

func loadRules(ctx context.Context, q queryer, deviceID int64) ([]model.Rule, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, device_id, enabled, match, outbound, note
		FROM rules WHERE device_id=? ORDER BY position, id`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Rule{}
	for rows.Next() {
		_, r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) listDevices(ctx context.Context) ([]model.Device, error) {
	// Read device + rules in one transaction for a consistent snapshot.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := []model.Device{}
	idx := map[int64]int{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		idx[d.ID] = len(out)
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rrows, err := tx.QueryContext(ctx, `SELECT id, device_id, enabled, match, outbound, note
		FROM rules ORDER BY device_id, position, id`)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		devID, r, err := scanRule(rrows)
		if err != nil {
			return nil, err
		}
		if i, ok := idx[devID]; ok {
			out[i].Rules = append(out[i].Rules, r)
		}
	}
	return out, rrows.Err()
}

func (s *Store) getDevice(ctx context.Context, id int64) (model.Device, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.Device{}, err
	}
	defer tx.Rollback()
	return getDeviceQ(ctx, tx, id)
}

func getDeviceQ(ctx context.Context, q queryer, id int64) (model.Device, error) {
	d, err := scanDevice(q.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, fmt.Errorf("%w: device %d", ErrNotFound, id)
	}
	if err != nil {
		return d, err
	}
	d.Rules, err = loadRules(ctx, q, id)
	return d, err
}

func insertRules(ctx context.Context, tx *sql.Tx, deviceID int64, rules []model.Rule) error {
	for i, r := range rules {
		m, err := json.Marshal(r.Match)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rules(device_id, position, enabled, match, outbound, note)
			VALUES (?,?,?,?,?,?)`, deviceID, i, b2i(r.Enabled), string(m), string(canonRef(r.Outbound)), r.Note); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) createDevice(ctx context.Context, d model.Device) (model.Device, error) {
	var result model.Device
	err := s.write(ctx, func(tx *sql.Tx) error {
		t := fmtTime(now())
		res, err := tx.ExecContext(ctx, `INSERT INTO devices
			(name, note, access, username, password, default_outbound, enabled, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			d.Name, d.Note, string(d.Access), d.Username, d.Password, string(canonRef(d.DefaultOutbound)),
			b2i(d.Enabled), t, t)
		if err != nil {
			return mapUnique(err, d)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := insertRules(ctx, tx, id, d.Rules); err != nil {
			return err
		}
		result, err = getDeviceQ(ctx, tx, id)
		return err
	})
	return result, err
}

func (s *Store) updateDevice(ctx context.Context, d model.Device) (model.Device, error) {
	var result model.Device
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE devices SET name=?, note=?, access=?, username=?, password=?,
			default_outbound=?, enabled=?, updated_at=? WHERE id=?`,
			d.Name, d.Note, string(d.Access), d.Username, d.Password, string(canonRef(d.DefaultOutbound)),
			b2i(d.Enabled), fmtTime(now()), d.ID)
		if err != nil {
			return mapUnique(err, d)
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: device %d", ErrNotFound, d.ID)
		}
		result, err = getDeviceQ(ctx, tx, d.ID)
		return err
	})
	return result, err
}

func (s *Store) setDeviceCheck(ctx context.Context, id int64, c *model.DeviceCheck) error {
	var val any // nil -> NULL
	if c != nil {
		cc := *c
		cc.CheckedAt = cc.CheckedAt.UTC()
		b, err := json.Marshal(cc)
		if err != nil {
			return err
		}
		val = string(b)
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		// updated_at is deliberately untouched: a check is not an edit.
		res, err := tx.ExecContext(ctx, `UPDATE devices SET last_check=? WHERE id=?`, val, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: device %d", ErrNotFound, id)
		}
		return nil
	})
}

func (s *Store) replaceRules(ctx context.Context, deviceID int64, rules []model.Rule) ([]model.Rule, error) {
	var result []model.Rule
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE devices SET updated_at=? WHERE id=?`, fmtTime(now()), deviceID)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: device %d", ErrNotFound, deviceID)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rules WHERE device_id=?`, deviceID); err != nil {
			return err
		}
		if err := insertRules(ctx, tx, deviceID, rules); err != nil {
			return err
		}
		result, err = loadRules(ctx, tx, deviceID)
		return err
	})
	return result, err
}

func (s *Store) deleteDevice(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE id=?`, id)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: device %d", ErrNotFound, id)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// settings
// ---------------------------------------------------------------------------

// fillDefaults sets every zero-valued field of st from model.DefaultSettings.
func fillDefaults(st *model.Settings) {
	def := reflect.ValueOf(model.DefaultSettings())
	v := reflect.ValueOf(st).Elem()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.CanSet() && f.IsZero() {
			f.Set(def.Field(i))
		}
	}
}

func getSettingsQ(ctx context.Context, q queryer) (model.Settings, error) {
	var data string
	err := q.QueryRowContext(ctx, `SELECT data FROM settings WHERE id=1`).Scan(&data)
	var st model.Settings
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return model.DefaultSettings(), nil
	case err != nil:
		return st, err
	}
	if err := json.Unmarshal([]byte(data), &st); err != nil {
		return st, fmt.Errorf("settings: bad JSON: %w", err)
	}
	fillDefaults(&st)
	return st, nil
}

func (s *Store) getSettings(ctx context.Context) (model.Settings, error) {
	return getSettingsQ(ctx, s.db)
}

func (s *Store) saveSettings(ctx context.Context, st model.Settings) error {
	st.RuleSetDetour = canonRef(st.RuleSetDetour)
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(id, data) VALUES (1, ?)
			ON CONFLICT(id) DO UPDATE SET data=excluded.data`, string(data))
		return err
	})
}

// ---------------------------------------------------------------------------
// config versions
// ---------------------------------------------------------------------------

func (s *Store) addConfigVersion(ctx context.Context, v model.ConfigVersion) (model.ConfigVersion, error) {
	v.CreatedAt = now()
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO config_versions(reason, status, error, config, created_at)
			VALUES (?,?,?,?,?)`, v.Reason, v.Status, v.Error, v.Config, fmtTime(v.CreatedAt))
		if err != nil {
			return err
		}
		if v.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM config_versions WHERE id NOT IN
			(SELECT id FROM config_versions ORDER BY id DESC LIMIT ?)`, maxConfigVersions)
		return err
	})
	if err != nil {
		return model.ConfigVersion{}, err
	}
	return v, nil
}

func (s *Store) listConfigVersions(ctx context.Context, limit int) ([]model.ConfigVersion, error) {
	if limit <= 0 || limit > maxConfigVersions {
		limit = maxConfigVersions
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, reason, status, error, created_at
		FROM config_versions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ConfigVersion{}
	for rows.Next() {
		var v model.ConfigVersion
		var created string
		if err := rows.Scan(&v.ID, &v.Reason, &v.Status, &v.Error, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = parseTime(created)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) scanVersion(row *sql.Row, what string) (model.ConfigVersion, error) {
	var v model.ConfigVersion
	var created string
	err := row.Scan(&v.ID, &v.Reason, &v.Status, &v.Error, &v.Config, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	v.CreatedAt = parseTime(created)
	return v, err
}

func (s *Store) getConfigVersion(ctx context.Context, id int64) (model.ConfigVersion, error) {
	return s.scanVersion(s.db.QueryRowContext(ctx, `SELECT id, reason, status, error, config, created_at
		FROM config_versions WHERE id=?`, id), fmt.Sprintf("config version %d", id))
}

func (s *Store) lastAppliedConfig(ctx context.Context) (model.ConfigVersion, error) {
	return s.scanVersion(s.db.QueryRowContext(ctx, `SELECT id, reason, status, error, config, created_at
		FROM config_versions WHERE status='applied' ORDER BY id DESC LIMIT 1`), "no applied config")
}

// ---------------------------------------------------------------------------
// admin auth
// ---------------------------------------------------------------------------

func (s *Store) adminPasswordHash(ctx context.Context) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, kvAdminHash).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return h, err
}

func (s *Store) setAdminPasswordHash(ctx context.Context, hash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO kv(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, kvAdminHash, hash)
		return err
	})
}
