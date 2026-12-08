package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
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
	// ext caches the resolved external-subscription rules (v10_ext.go).
	ext extRuleCache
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
	// v0.4: layered rules — per-node rule lists, one global list, and the
	// per-device inherit switches (existing devices inherit both).
	`ALTER TABLE devices ADD COLUMN inherit_node_rules INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE devices ADD COLUMN inherit_global_rules INTEGER NOT NULL DEFAULT 1;
	CREATE TABLE node_rules (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		node_id  INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		enabled  INTEGER NOT NULL DEFAULT 1,
		match    TEXT    NOT NULL,
		outbound TEXT    NOT NULL,
		note     TEXT    NOT NULL DEFAULT ''
	);
	CREATE INDEX node_rules_node_pos ON node_rules(node_id, position);
	CREATE TABLE global_rules (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		position INTEGER NOT NULL,
		enabled  INTEGER NOT NULL DEFAULT 1,
		match    TEXT    NOT NULL,
		outbound TEXT    NOT NULL,
		note     TEXT    NOT NULL DEFAULT ''
	);`,
	// v0.5: gateway (旁路由) identifiers — source IPs/CIDRs and MACs.
	`CREATE TABLE device_sources (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
		kind      TEXT    NOT NULL CHECK (kind IN ('ip','mac')),
		value     TEXT    NOT NULL,
		position  INTEGER NOT NULL,
		UNIQUE (kind, value)
	);
	CREATE INDEX device_sources_device ON device_sources(device_id, position);`,
	// v0.7: relays (中转机) and the per-node relay a node is dialled through.
	`CREATE TABLE relays (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		name            TEXT    NOT NULL UNIQUE,
		host            TEXT    NOT NULL,
		ssh_port        INTEGER NOT NULL DEFAULT 22,
		ssh_user        TEXT    NOT NULL DEFAULT 'root',
		auth_type       TEXT    NOT NULL DEFAULT 'password',
		credentials     BLOB,
		host_key_fp     TEXT    NOT NULL DEFAULT '',
		server_address  TEXT    NOT NULL DEFAULT '',
		protocol        TEXT    NOT NULL DEFAULT 'ss2022',
		method          TEXT    NOT NULL DEFAULT '2022-blake3-aes-128-gcm',
		listen_port     INTEGER NOT NULL,
		psk             TEXT    NOT NULL,
		status          TEXT    NOT NULL DEFAULT 'new',
		status_message  TEXT    NOT NULL DEFAULT '',
		arch            TEXT    NOT NULL DEFAULT '',
		os              TEXT    NOT NULL DEFAULT '',
		singbox_version TEXT    NOT NULL DEFAULT '',
		deployed_at     TEXT,
		last_check_at   TEXT,
		last_delay_ms   INTEGER,
		enabled         INTEGER NOT NULL DEFAULT 1,
		created_at      TEXT    NOT NULL,
		updated_at      TEXT    NOT NULL
	);
	ALTER TABLE nodes ADD COLUMN relay_id INTEGER REFERENCES relays(id);
	CREATE INDEX nodes_relay ON nodes(relay_id);`,
	// v0.9: 我的服务器 — a relays row may also (or only) carry exit inbounds
	// whose generated nodes point back at it (nodes.server_id).
	`ALTER TABLE relays ADD COLUMN role_relay INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE relays ADD COLUMN inbounds TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE relays ADD COLUMN inbound_secrets BLOB;
	ALTER TABLE relays ADD COLUMN via_relay_id INTEGER REFERENCES relays(id);
	ALTER TABLE relays ADD COLUMN firewall_auto INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE relays ADD COLUMN exit_allow_private INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE relays ADD COLUMN deployed_hash TEXT NOT NULL DEFAULT '';
	ALTER TABLE nodes ADD COLUMN server_id INTEGER REFERENCES relays(id);
	ALTER TABLE nodes ADD COLUMN server_inbound TEXT NOT NULL DEFAULT '';
	ALTER TABLE nodes ADD COLUMN wrapper TEXT NOT NULL DEFAULT '';
	CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL;`,
	// v0.10: subscribers, rule profiles, external subscriptions, usage (v10.go).
	migrationV10,
	// v0.10.1: never-reused subscriber ids + external group guesses (v10.go).
	migrationV10b,
	// v0.11: 我的服务器 bookkeeping (note, purchase, expiry, renewal) as JSON.
	`ALTER TABLE relays ADD COLUMN info TEXT NOT NULL DEFAULT '';`,
	// v0.11: 前置/后置 global rules and per-rule exclusions (devices, profiles).
	`ALTER TABLE global_rules ADD COLUMN stage TEXT NOT NULL DEFAULT '';
	ALTER TABLE devices ADD COLUMN excluded_global TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE rule_profiles ADD COLUMN exclude_global TEXT NOT NULL DEFAULT '[]';`,
	// v0.13: 出口 DNS of self-hosted exit servers ("" = system resolver).
	`ALTER TABLE relays ADD COLUMN exit_dns TEXT NOT NULL DEFAULT '';`,
	// v0.13: external subscriptions — 下载订阅经由 (a server's SSH login) and
	// 节点经由中转机 (relay of their nodes); NULL = direct. Deleting a
	// referenced server is refused (relayRefParts).
	`ALTER TABLE external_subs ADD COLUMN fetch_server_id INTEGER;
	ALTER TABLE external_subs ADD COLUMN nodes_relay_id INTEGER;`,
	// v0.16: 备用节点 (ordered failover members after the primary), JSON
	// arrays of canonical refs ("[]" = none). Deleting a node / relay used
	// as a backup is refused like a primary reference.
	`ALTER TABLE devices      ADD COLUMN backup_outbounds TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE rules        ADD COLUMN backups TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE node_rules   ADD COLUMN backups TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE global_rules ADD COLUMN backups TEXT NOT NULL DEFAULT '[]';`,
	// v0.16: gateway / per-node / this host's NIC traffic (traffic.go) and
	// the server quota counting mode + warning thresholds.
	migrationV18,
	// v0.17: 自定义分组 of a rule profile, a JSON array of
	// model.ProfileGroup ("[]" = none). "groups" is an SQL keyword, so it
	// is always written quoted.
	`ALTER TABLE rule_profiles ADD COLUMN "groups" TEXT NOT NULL DEFAULT '[]';`,
	// v0.19: 防 DNS 泄露 of a rule profile — GEOIP rules rendered with
	// no-resolve. Existing profiles keep 0 (off).
	`ALTER TABLE rule_profiles ADD COLUMN geoip_no_resolve INTEGER NOT NULL DEFAULT 0;`,
	// v0.20: the 规则方案 of a device (NULL = none). Deleting a profile a
	// device uses is refused (DeleteRuleProfile).
	`ALTER TABLE devices ADD COLUMN rule_profile_id INTEGER;`,
	// v0.21: forwarded ports of a NAT machine, a JSON array of model.NATPort
	// ("[]" = a normal server).
	`ALTER TABLE relays ADD COLUMN nat_ports TEXT NOT NULL DEFAULT '[]';`,
	// v0.25: 待处理请求 (requests.go).
	migrationRequests,
	// v0.27: the server an SSH login goes through (NULL = directly). Deleting
	// a referenced server is refused (relayRefParts).
	`ALTER TABLE relays ADD COLUMN ssh_via_id INTEGER;`,
	// v0.28: 订阅中转 (model.Relay.SubPort / SubKey / SubHash / SubDests).
	`ALTER TABLE relays ADD COLUMN sub_port INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE relays ADD COLUMN sub_key TEXT NOT NULL DEFAULT '';
	ALTER TABLE relays ADD COLUMN sub_hash TEXT NOT NULL DEFAULT '';
	ALTER TABLE relays ADD COLUMN sub_dests TEXT NOT NULL DEFAULT '[]';`,
	// v0.29: 转发端口 of a relay, a JSON array of model.HopFwd ("[]" = none).
	`ALTER TABLE relays ADD COLUMN sub_fwd TEXT NOT NULL DEFAULT '[]';`,
	// v0.29: 放行的端口区间 of a server (model.Relay.PortRange, "" = none).
	`ALTER TABLE relays ADD COLUMN port_range TEXT NOT NULL DEFAULT '';`,
	// v0.29: 保留直连节点 of an exit behind a relay (model.Relay.KeepDirect);
	// on for the servers there are.
	`ALTER TABLE relays ADD COLUMN keep_direct INTEGER NOT NULL DEFAULT 1;`,
	// v0.29: 「我的网络有 IPv6」 of a subscriber (model.Subscriber.IPv6Proxy).
	`ALTER TABLE subscribers ADD COLUMN ipv6_proxy INTEGER NOT NULL DEFAULT 0;`,
	// v0.30: the direct twins of generated nodes on the gateway
	// (model.Node.DirectTwin): a twin shares server_id / server_inbound with
	// its source node. migrate creates the twins of the servers there are
	// (syncTwinsTx).
	`ALTER TABLE nodes ADD COLUMN direct_twin INTEGER NOT NULL DEFAULT 0;
	DROP INDEX nodes_server_inbound;
	CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound, direct_twin) WHERE server_id IS NOT NULL;`,
	// v0.31: 额外中转 of an exit (model.Relay.ViaExtraIDs, a JSON array of
	// relay ids) and the relay variants of its generated nodes
	// (model.Node.ViaTwin): via_twin is the id of the extra relay of the
	// variant, 0 = not a variant. No data changes: every exit starts with
	// no extra relays.
	`ALTER TABLE relays ADD COLUMN via_extra TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE nodes ADD COLUMN via_twin INTEGER NOT NULL DEFAULT 0;
	DROP INDEX nodes_server_inbound;
	CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound, direct_twin, via_twin) WHERE server_id IS NOT NULL;`,
	// v0.31: 选择节点 of a subscriber (model.Subscriber.PickNodes / NodeIDs).
	// A deleted node leaves the list by itself. No data changes: every
	// subscriber keeps all_servers / subscriber_servers.
	`ALTER TABLE subscribers ADD COLUMN pick_nodes INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE subscriber_nodes (
		subscriber_id INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE,
		node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
		PRIMARY KEY (subscriber_id, node_id)
	);
	CREATE INDEX subscriber_nodes_node ON subscriber_nodes(node_id);`,
	// v0.32: 设备专用规则方案 (profilecopy.go). owner_device_id = the device a
	// private copy belongs to (NULL = a shared profile, every profile there
	// is); copied_from_id = the shared profile it was copied from (NULL =
	// not a copy, or that one was deleted), copied_from_name = its name at
	// the last copy (shown once it is gone), copied_at = when. No FKs
	// (devices.rule_profile_id has none either): the store keeps them
	// consistent (deleteDevice, updateDevice, DeleteRuleProfile). One
	// private copy per device.
	`ALTER TABLE rule_profiles ADD COLUMN owner_device_id INTEGER;
	ALTER TABLE rule_profiles ADD COLUMN copied_from_id INTEGER;
	ALTER TABLE rule_profiles ADD COLUMN copied_from_name TEXT NOT NULL DEFAULT '';
	ALTER TABLE rule_profiles ADD COLUMN copied_at TEXT;
	CREATE UNIQUE INDEX rule_profiles_owner ON rule_profiles(owner_device_id) WHERE owner_device_id IS NOT NULL;`,
	// 家到服务器的延迟: the rounds of the last 24 h (serverping.go), so a
	// restart keeps the strip. No data changes.
	migrationServerPing,
	// v0.33 状态上报: the sha256 hex of the token a server's sy-agent reports
	// its status with (NULL = not deployed with reporting). No data changes.
	migrationReportHash,
	// v0.36 提醒「标记已处理」: kind+ref kept quiet until a time
	// (alertquiet.go). No data changes.
	migrationAlertQuiet,
}

// migrationDirectTwins is the user_version that has nodes.direct_twin.
const migrationDirectTwins = 26

const (
	kvAdminHash         = "admin_password_hash"
	kvAdminUsername     = "admin_username"
	kvSetupToken        = "setup_token"
	kvSetupTokenExpires = "setup_token_expires"
	kvWebListen         = "web_listen"
	kvLastLAN           = "last_lan"
	kvPushServers       = "push_servers"
	kvPushHeld          = "push_held"
)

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
	if id, ok := r.RelayID(); ok {
		return model.RelayRef(id)
	}
	return r
}

// refersToRelay reports whether the stored ref points at relay id
// ("relay:01" included).
func refersToRelay(r string, id int64) bool {
	got, ok := model.OutboundRef(r).RelayID()
	return ok && got == id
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
	if ver > 0 && ver < migrationDirectTwins {
		// v0.30: the exits behind a relay get their direct twins now
		if err := syncAllDirectTwinsTx(ctx, tx); err != nil {
			return fmt.Errorf("migration %d: %w", migrationDirectTwins, err)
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
	share_link, enabled, latency_ms, latency_at, created_at, updated_at, relay_id,
	server_id, server_inbound, wrapper, COALESCE((SELECT r.name FROM relays r WHERE r.id = nodes.server_id), ''),
	ext_sub_id, ext_key, ext_removed, COALESCE((SELECT e.name FROM external_subs e WHERE e.id = nodes.ext_sub_id), ''),
	direct_twin, via_twin`

func scanNode(sc interface{ Scan(...any) error }) (model.Node, error) {
	var (
		n                  model.Node
		outbound           string
		enabled            int
		latMs              sql.NullInt64
		latAt              sql.NullString
		createdAt, updated string
		relayID, serverID  sql.NullInt64
		wrapper            string
		extID              sql.NullInt64
		extRemoved         int
		directTwin         int
		viaTwin            int64
	)
	if err := sc.Scan(&n.ID, &n.Name, &n.Source, &n.Protocol, &n.Server, &n.Port, &n.Transport,
		&n.Security, &outbound, &n.ShareLink, &enabled, &latMs, &latAt, &createdAt, &updated, &relayID,
		&serverID, &n.ServerInbound, &wrapper, &n.ServerName, &extID, &n.ExtKey, &extRemoved, &n.ExtSubName, &directTwin, &viaTwin); err != nil {
		return n, err
	}
	if relayID.Valid {
		v := relayID.Int64
		n.RelayID = &v
	}
	if serverID.Valid {
		v := serverID.Int64
		n.ServerID = &v
	}
	if wrapper != "" {
		n.Wrapper = json.RawMessage(wrapper)
	}
	if extID.Valid {
		v := extID.Int64
		n.ExtSubID = &v
	}
	n.ExtRemoved = extRemoved != 0
	n.DirectTwin = directTwin != 0
	n.ViaTwin = viaTwin != 0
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
	n.Rules = []model.Rule{}
	return n, nil
}

func (s *Store) listNodes(ctx context.Context) ([]model.Node, error) {
	// Nodes + their rules in one read transaction for a consistent snapshot.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes ORDER BY source, id`)
	if err != nil {
		return nil, err
	}
	out := []model.Node{}
	idx := map[int64]int{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		idx[n.ID] = len(out)
		out = append(out, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rrows, err := tx.QueryContext(ctx, `SELECT id, node_id, enabled, match, outbound, note, backups
		FROM node_rules ORDER BY node_id, position, id`)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		nodeID, r, err := scanRule(rrows)
		if err != nil {
			return nil, err
		}
		if i, ok := idx[nodeID]; ok {
			out[i].Rules = append(out[i].Rules, r)
		}
	}
	if err := rrows.Err(); err != nil {
		return nil, err
	}
	if err := s.attachExtRules(ctx, tx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) getNode(ctx context.Context, id int64) (model.Node, error) {
	return getNodeQ(ctx, s.db, id)
}

func getNodeQ(ctx context.Context, q queryer, id int64) (model.Node, error) {
	n, err := scanNode(q.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, fmt.Errorf("%w: node %d", ErrNotFound, id)
	}
	if err != nil {
		return n, err
	}
	n.Rules, err = loadRuleList(ctx, q, `SELECT id, node_id, enabled, match, outbound, note, backups
		FROM node_rules WHERE node_id=? ORDER BY position, id`, id)
	return n, err
}

func (s *Store) createNodes(ctx context.Context, nodes []model.Node) ([]model.Node, error) {
	out := make([]model.Node, len(nodes))
	for i, n := range nodes {
		if err := validateOutbound(&n); err != nil {
			return nil, fmt.Errorf("node %d (%s): %w", i, n.Name, err)
		}
		n.Rules = []model.Rule{} // new nodes never carry rules (SetNodeRules only)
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
				 enabled, latency_ms, latency_at, created_at, updated_at, relay_id, server_id, server_inbound, wrapper)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				n.Name, n.Source, n.Protocol, n.Server, n.Port, n.Transport, n.Security,
				string(n.Outbound), n.ShareLink, b2i(n.Enabled), latMs, latAt, fmtTime(t), fmtTime(t), relayArg(n.RelayID),
				relayArg(n.ServerID), n.ServerInbound, string(n.Wrapper))
			if err != nil {
				return mapRelayFK(err, n.RelayID)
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
			transport=?, security=?, outbound=?, enabled=?,
			latency_ms=CASE WHEN relay_id IS ? THEN latency_ms ELSE NULL END,
			latency_at=CASE WHEN relay_id IS ? THEN latency_at ELSE NULL END,
			relay_id=?, updated_at=? WHERE id=?`,
			n.Name, n.Source, n.Protocol, n.Server, n.Port, n.Transport, n.Security,
			string(n.Outbound), b2i(n.Enabled), relayArg(n.RelayID), relayArg(n.RelayID), // relay change: old delay is stale
			relayArg(n.RelayID), fmtTime(now()), n.ID)
		if err != nil {
			return mapRelayFK(err, n.RelayID)
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, n.ID)
		}
		// a generated node renamed: its direct twin and relay variants follow
		var server sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT server_id FROM nodes WHERE id=?`, n.ID).Scan(&server); err != nil {
			return err
		}
		if server.Valid {
			if _, _, err := syncTwinsTx(ctx, tx, server.Int64); err != nil {
				return err
			}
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
		match := func(r string) bool { return refersTo(r, id) }
		// Devices (default outbound, 备用节点, rules); a device referring
		// only through 备用节点 is named with （备用）.
		names, err := deviceRefNames(ctx, tx, "node:%", match)
		if err != nil {
			return err
		}
		// Other nodes' rules (the node's own rules cascade away with it).
		nodeNames, err := nodeRuleRefOwners(ctx, tx, "node:%", id, match)
		if err != nil {
			return err
		}
		inGlobal, err := globalRulesRefer(ctx, tx, "node:%", match)
		if err != nil {
			return err
		}
		st, err := getSettingsQ(ctx, tx)
		if err != nil {
			return err
		}
		inSettings := slices.ContainsFunc(st.RuleSetDownloadRefs(), func(r model.OutboundRef) bool { return refersTo(string(r), id) })
		inGateway := refersTo(string(st.Gateway.UnknownOutbound), id)
		if len(names) > 0 || len(nodeNames) > 0 || inGlobal || inSettings || inGateway {
			var parts []string
			if len(names) > 0 {
				parts = append(parts, fmt.Sprintf("设备 / devices: %s", strings.Join(names, ", ")))
			}
			if len(nodeNames) > 0 {
				parts = append(parts, fmt.Sprintf("节点规则 / node rules: %s", strings.Join(nodeNames, ", ")))
			}
			if inGlobal {
				parts = append(parts, "全局规则 / global rules")
			}
			if inSettings {
				parts = append(parts, "设置 / settings: ruleSetDetour")
			}
			if inGateway {
				parts = append(parts, "设置 / settings: gateway.unknownOutbound")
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

const deviceCols = `id, name, note, access, username, password, default_outbound, enabled, created_at, updated_at, last_check,
	inherit_node_rules, inherit_global_rules, excluded_global, backup_outbounds, rule_profile_id`

func scanDevice(sc interface{ Scan(...any) error }) (model.Device, error) {
	var (
		d                  model.Device
		access, defOut     string
		enabled            int
		createdAt, updated string
		lastCheck          sql.NullString
		inhNode, inhGlobal int
		excluded           string
		backups            string
		profile            sql.NullInt64
	)
	if err := sc.Scan(&d.ID, &d.Name, &d.Note, &access, &d.Username, &d.Password, &defOut,
		&enabled, &createdAt, &updated, &lastCheck, &inhNode, &inhGlobal, &excluded, &backups, &profile); err != nil {
		return d, err
	}
	if profile.Valid {
		d.RuleProfileID = &profile.Int64
	}
	d.ExcludedGlobalRules = decodeIDs(excluded)
	d.BackupOutbounds = decodeRefs(backups)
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
	d.InheritNodeRules = inhNode != 0
	d.InheritGlobalRules = inhGlobal != 0
	d.CreatedAt = parseTime(createdAt)
	d.UpdatedAt = parseTime(updated)
	d.Rules = []model.Rule{}
	d.SourceIPs = []string{}
	d.SourceMACs = []string{}
	return d, nil
}

// scanRule scans (id, owner_id, enabled, match, outbound, note, backups); owner is the
// device or node id (the caller selects a constant for global rules).
func scanRule(sc interface{ Scan(...any) error }) (int64, model.Rule, error) {
	var (
		r        model.Rule
		devID    int64
		enabled  int
		match    string
		outbound string
		backups  string
	)
	if err := sc.Scan(&r.ID, &devID, &enabled, &match, &outbound, &r.Note, &backups); err != nil {
		return 0, r, err
	}
	r.Enabled = enabled != 0
	r.Outbound = model.OutboundRef(outbound)
	r.Backups = decodeRuleRefs(backups)
	if err := json.Unmarshal([]byte(match), &r.Match); err != nil {
		return 0, r, fmt.Errorf("rule %d: bad match JSON: %w", r.ID, err)
	}
	return devID, r, nil
}

func loadRules(ctx context.Context, q queryer, deviceID int64) ([]model.Rule, error) {
	return loadRuleList(ctx, q, `SELECT id, device_id, enabled, match, outbound, note, backups
		FROM rules WHERE device_id=? ORDER BY position, id`, deviceID)
}

// loadRuleList runs a query selecting scanRule's columns; never returns nil.
func loadRuleList(ctx context.Context, q queryer, query string, args ...any) ([]model.Rule, error) {
	rows, err := q.QueryContext(ctx, query, args...)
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
	rrows, err := tx.QueryContext(ctx, `SELECT id, device_id, enabled, match, outbound, note, backups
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
	if err := rrows.Err(); err != nil {
		return nil, err
	}
	srows, err := tx.QueryContext(ctx, `SELECT device_id, kind, value FROM device_sources ORDER BY device_id, position, id`)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var devID int64
		var kind, val string
		if err := srows.Scan(&devID, &kind, &val); err != nil {
			return nil, err
		}
		if i, ok := idx[devID]; ok {
			addSource(&out[i], kind, val)
		}
	}
	if err := srows.Err(); err != nil {
		return nil, err
	}
	profiles := map[int64]*model.RuleProfile{}
	for i := range out {
		if err := attachProfile(ctx, tx, &out[i], profiles); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// attachProfile fills d.Profile (shared through seen, read-only).
func attachProfile(ctx context.Context, q queryer, d *model.Device, seen map[int64]*model.RuleProfile) error {
	if d.RuleProfileID == nil {
		return nil
	}
	id := *d.RuleProfileID
	if seen[id] == nil {
		p, err := getRuleProfileQ(ctx, q, id)
		if err != nil {
			return fmt.Errorf("device %d: %w", d.ID, err)
		}
		seen[id] = &p
	}
	d.Profile = seen[id]
	return nil
}

func addSource(d *model.Device, kind, val string) {
	switch kind {
	case "ip":
		d.SourceIPs = append(d.SourceIPs, val)
	case "mac":
		d.SourceMACs = append(d.SourceMACs, val)
	}
}

func loadSources(ctx context.Context, q queryer, d *model.Device) error {
	rows, err := q.QueryContext(ctx, `SELECT kind, value FROM device_sources WHERE device_id=? ORDER BY position, id`, d.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, val string
		if err := rows.Scan(&kind, &val); err != nil {
			return err
		}
		addSource(d, kind, val)
	}
	return rows.Err()
}

// writeSources replaces the device's identifiers. An exact duplicate of
// another device's entry is reported as ErrConflict naming the owner.
func writeSources(ctx context.Context, tx *sql.Tx, deviceID int64, ips, macs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM device_sources WHERE device_id=?`, deviceID); err != nil {
		return err
	}
	ins := func(kind, label string, vals []string) error {
		for i, v := range vals {
			var owner string
			err := tx.QueryRowContext(ctx, `SELECT d.name FROM device_sources s JOIN devices d ON d.id = s.device_id
				WHERE s.kind=? AND s.value=?`, kind, v).Scan(&owner)
			switch {
			case err == nil:
				return fmt.Errorf("%w: %s %s 已被设备「%s」使用", ErrConflict, label, v, owner)
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO device_sources(device_id, kind, value, position) VALUES (?,?,?,?)`,
				deviceID, kind, v, i); err != nil {
				if strings.Contains(err.Error(), "UNIQUE constraint failed") {
					return fmt.Errorf("%w: %s %s 重复", ErrConflict, label, v)
				}
				return err
			}
		}
		return nil
	}
	if err := ins("ip", "IP", ips); err != nil {
		return err
	}
	return ins("mac", "MAC", macs)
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
	if d.Rules, err = loadRules(ctx, q, id); err != nil {
		return d, err
	}
	if err := loadSources(ctx, q, &d); err != nil {
		return d, err
	}
	return d, attachProfile(ctx, q, &d, map[int64]*model.RuleProfile{})
}

func insertRules(ctx context.Context, tx *sql.Tx, deviceID int64, rules []model.Rule) error {
	return insertRuleList(ctx, tx, `INSERT INTO rules(device_id, position, enabled, match, outbound, note, backups)
		VALUES (?,?,?,?,?,?,?)`, &deviceID, rules)
}

// insertRuleList inserts rules in order. With owner != nil the statement takes
// (owner, position, enabled, match, outbound, note, backups); otherwise it
// takes (position, enabled, match, outbound, note, backups).
func insertRuleList(ctx context.Context, tx *sql.Tx, stmt string, owner *int64, rules []model.Rule) error {
	for i, r := range rules {
		m, err := json.Marshal(r.Match)
		if err != nil {
			return err
		}
		args := []any{i, b2i(r.Enabled), string(m), string(canonRef(r.Outbound)), r.Note, encodeRefs(r.Backups)}
		if owner != nil {
			args = append([]any{*owner}, args...)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) createDevice(ctx context.Context, d model.Device) (model.Device, error) {
	var result model.Device
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := checkProfileRef(ctx, tx, d); err != nil {
			return err
		}
		t := fmtTime(now())
		res, err := tx.ExecContext(ctx, `INSERT INTO devices
			(name, note, access, username, password, default_outbound, enabled, created_at, updated_at,
			 inherit_node_rules, inherit_global_rules, excluded_global, backup_outbounds, rule_profile_id)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			d.Name, d.Note, string(d.Access), d.Username, d.Password, string(canonRef(d.DefaultOutbound)),
			b2i(d.Enabled), t, t, b2i(d.InheritNodeRules), b2i(d.InheritGlobalRules), encodeIDs(d.ExcludedGlobalRules),
			encodeRefs(d.BackupOutbounds), profArg(d.RuleProfileID))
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
		if err := writeSources(ctx, tx, id, d.SourceIPs, d.SourceMACs); err != nil {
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
		if err := checkProfileRef(ctx, tx, d); err != nil {
			return err
		}
		var oldName string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM devices WHERE id=?`, d.ID).Scan(&oldName); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE devices SET name=?, note=?, access=?, username=?, password=?,
			default_outbound=?, enabled=?, inherit_node_rules=?, inherit_global_rules=?, excluded_global=?,
			backup_outbounds=?, rule_profile_id=?, updated_at=? WHERE id=?`,
			d.Name, d.Note, string(d.Access), d.Username, d.Password, string(canonRef(d.DefaultOutbound)),
			b2i(d.Enabled), b2i(d.InheritNodeRules), b2i(d.InheritGlobalRules), encodeIDs(d.ExcludedGlobalRules),
			encodeRefs(d.BackupOutbounds), profArg(d.RuleProfileID), fmtTime(now()), d.ID)
		if err != nil {
			return mapUnique(err, d)
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: device %d", ErrNotFound, d.ID)
		}
		if err := writeSources(ctx, tx, d.ID, d.SourceIPs, d.SourceMACs); err != nil {
			return err
		}
		// v0.32: a private copy it stopped using goes; a rename reaches it
		if err := settlePrivateProfile(ctx, tx, d, oldName); err != nil {
			return err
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
		if err := replaceRulesTx(ctx, tx, deviceID, rules); err != nil {
			return err
		}
		var err error
		result, err = loadRules(ctx, tx, deviceID)
		return err
	})
	return result, err
}

func replaceRulesTx(ctx context.Context, tx *sql.Tx, deviceID int64, rules []model.Rule) error {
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
	return insertRules(ctx, tx, deviceID, rules)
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
		// v0.32: its private 规则方案 goes with it (rules cascade)
		_, err = tx.ExecContext(ctx, `DELETE FROM rule_profiles WHERE owner_device_id=?`, id)
		return err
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
	upgradeLatencyURL(&st)
	model.FillGatewayDefaults(&st.Gateway)
	return st, nil
}

// upgradeLatencyURL rewrites a stored http:// latency test URL (valid before
// v0.7) to https://: sing-box 1.14 ignores http:// test URLs and PUT
// /api/settings now only accepts https, so an upgraded instance must not get
// unrelated settings saves rejected over a value it never changed.
func upgradeLatencyURL(st *model.Settings) {
	if u := st.LatencyTestURL; len(u) > len("http://") && strings.EqualFold(u[:len("http://")], "http://") {
		st.LatencyTestURL = "https://" + u[len("http://"):]
	}
}

func (s *Store) getSettings(ctx context.Context) (model.Settings, error) {
	return getSettingsQ(ctx, s.db)
}

func (s *Store) saveSettings(ctx context.Context, st model.Settings) error {
	st.RuleSetDetour = canonRef(st.RuleSetDetour)
	st.Gateway.UnknownOutbound = canonRef(st.Gateway.UnknownOutbound)
	st.RuleSets = slices.Clone(st.RuleSets)
	for i := range st.RuleSets {
		st.RuleSets[i].Detour = canonRef(st.RuleSets[i].Detour)
	}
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

func (s *Store) kvGet(ctx context.Context, key string) (string, error) {
	return kvGetQ(ctx, s.db, key)
}

func kvGetQ(ctx context.Context, q queryer, key string) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func kvSetTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO kv(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) kvSet(ctx context.Context, key, value string) error {
	return s.write(ctx, func(tx *sql.Tx) error { return kvSetTx(ctx, tx, key, value) })
}

func (s *Store) setAdminAccount(ctx context.Context, username, hash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := kvSetTx(ctx, tx, kvAdminUsername, username); err != nil {
			return err
		}
		if err := kvSetTx(ctx, tx, kvAdminHash, hash); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM kv WHERE key IN (?, ?)`, kvSetupToken, kvSetupTokenExpires)
		return err
	})
}

func readSetupToken(ctx context.Context, q queryer) (string, time.Time, error) {
	tok, err := kvGetQ(ctx, q, kvSetupToken)
	if err != nil || tok == "" {
		return "", time.Time{}, err
	}
	raw, err := kvGetQ(ctx, q, kvSetupTokenExpires)
	if err != nil {
		return "", time.Time{}, err
	}
	exp, perr := time.Parse(time.RFC3339, raw)
	if perr != nil {
		// Unparseable expiry: treat the token as already expired.
		exp = time.Unix(0, 0).UTC()
	}
	return tok, exp, nil
}

func (s *Store) setupToken(ctx context.Context) (string, time.Time, error) {
	return readSetupToken(ctx, s.db)
}

func writeSetupToken(ctx context.Context, tx *sql.Tx, tok string, exp time.Time) error {
	if err := kvSetTx(ctx, tx, kvSetupToken, tok); err != nil {
		return err
	}
	return kvSetTx(ctx, tx, kvSetupTokenExpires, exp.UTC().Format(time.RFC3339))
}

func (s *Store) setSetupToken(ctx context.Context, tok string, exp time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error { return writeSetupToken(ctx, tx, tok, exp) })
}

func (s *Store) ensureSetupToken(ctx context.Context, gen func() string, now time.Time, ttl time.Duration, forceNew bool) (string, time.Time, bool, error) {
	var (
		tok     string
		exp     time.Time
		created bool
	)
	err := s.write(ctx, func(tx *sql.Tx) error {
		hash, err := kvGetQ(ctx, tx, kvAdminHash)
		if err != nil {
			return err
		}
		if hash != "" {
			return fmt.Errorf("%w: admin account already set up", ErrConflict)
		}
		cur, curExp, err := readSetupToken(ctx, tx)
		if err != nil {
			return err
		}
		if !forceNew && cur != "" && now.Before(curExp) {
			tok, exp = cur, curExp
			return nil
		}
		tok = gen()
		// Second precision: the stored RFC3339 value has no fraction.
		exp = now.Add(ttl).UTC().Truncate(time.Second)
		created = true
		return writeSetupToken(ctx, tx, tok, exp)
	})
	return tok, exp, created, err
}

// ---------------------------------------------------------------------------
// node rules & global rules (v0.4)
// ---------------------------------------------------------------------------

func (s *Store) setNodeRules(ctx context.Context, nodeID int64, rules []model.Rule) ([]model.Rule, error) {
	var result []model.Rule
	err := s.write(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE id=?`, nodeID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, nodeID)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_rules WHERE node_id=?`, nodeID); err != nil {
			return err
		}
		if err := insertRuleList(ctx, tx, `INSERT INTO node_rules(node_id, position, enabled, match, outbound, note, backups)
			VALUES (?,?,?,?,?,?,?)`, &nodeID, rules); err != nil {
			return err
		}
		var err error
		result, err = loadRuleList(ctx, tx, `SELECT id, node_id, enabled, match, outbound, note, backups
			FROM node_rules WHERE node_id=? ORDER BY position, id`, nodeID)
		return err
	})
	return result, err
}

// globalRulesQuery returns the global rules in evaluation order: every
// 前置 rule (stage "pre") first, then the 后置 ones, each by position.
const globalRulesQuery = `SELECT id, enabled, match, outbound, note, stage, backups FROM global_rules
	ORDER BY CASE stage WHEN 'pre' THEN 0 ELSE 1 END, position, id`

func loadGlobalRules(ctx context.Context, q queryer) ([]model.Rule, error) {
	rows, err := q.QueryContext(ctx, globalRulesQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Rule{}
	for rows.Next() {
		var (
			r                      model.Rule
			enabled                int
			match, outbound, stage string
			backups                string
		)
		if err := rows.Scan(&r.ID, &enabled, &match, &outbound, &r.Note, &stage, &backups); err != nil {
			return nil, err
		}
		r.Enabled, r.Outbound = enabled != 0, model.OutboundRef(outbound)
		r.Backups = decodeRuleRefs(backups)
		if stage == model.StagePre {
			r.Stage = model.StagePre
		}
		if err := json.Unmarshal([]byte(match), &r.Match); err != nil {
			return nil, fmt.Errorf("global rule %d: bad match JSON: %w", r.ID, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) getGlobalRules(ctx context.Context) ([]model.Rule, error) {
	return loadGlobalRules(ctx, s.db)
}

// encodeIDs / decodeIDs store id lists (exclusions) as JSON; never nil.
func encodeIDs(ids []int64) string {
	if len(ids) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

func decodeIDs(s string) []int64 {
	out := []int64{}
	_ = json.Unmarshal([]byte(s), &out)
	if out == nil {
		out = []int64{}
	}
	return out
}

// encodeRefs (v0.16) stores a 备用节点 list as a JSON array of canonical
// refs; "[]" when empty.
func encodeRefs(refs []model.OutboundRef) string {
	if len(refs) == 0 {
		return "[]"
	}
	out := make([]model.OutboundRef, len(refs))
	for i, r := range refs {
		out[i] = canonRef(r)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// decodeRefs decodes a stored 备用节点 list; never nil (devices).
func decodeRefs(s string) []model.OutboundRef {
	out := []model.OutboundRef{}
	_ = json.Unmarshal([]byte(s), &out)
	if out == nil {
		out = []model.OutboundRef{}
	}
	return out
}

// decodeRuleRefs is decodeRefs for rules: nil when empty, so the rule JSON
// (omitempty) is unchanged when no backups are set.
func decodeRuleRefs(s string) []model.OutboundRef {
	if s == "" || s == "[]" {
		return nil
	}
	out := decodeRefs(s)
	if len(out) == 0 {
		return nil
	}
	return out
}

// refScan (v0.16) is one stored reference holder: its primary ref and its
// encoded 备用节点 list.
type refScan struct {
	primary string
	backups string
}

// refKind reports how a holder refers to a target: primary, only through
// its backups, or not at all.
func (h refScan) refKind(match func(string) bool) (primary, backup bool) {
	if match(h.primary) {
		return true, false
	}
	for _, b := range decodeRefs(h.backups) {
		if match(string(b)) {
			return false, true
		}
	}
	return false, false
}

// deviceRefNames (v0.16) returns the sorted names of devices whose default
// outbound, 备用节点 or rules (outbound or backups) refer to a ref match
// accepts. like is the LIKE prefilter for the primary ("node:%"). A device
// that refers to it only through 备用节点 gets the suffix （备用）.
func deviceRefNames(ctx context.Context, tx *sql.Tx, like string, match func(string) bool) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, default_outbound, backup_outbounds FROM devices
			WHERE default_outbound LIKE ?1 OR backup_outbounds <> '[]'
		UNION ALL SELECT d.name, r.outbound, r.backups FROM devices d JOIN rules r ON r.device_id = d.id
			WHERE r.outbound LIKE ?1 OR r.backups <> '[]'`, like)
	if err != nil {
		return nil, err
	}
	type how struct{ primary, backup bool }
	found := map[string]*how{}
	for rows.Next() {
		var nm string
		var h refScan
		if err := rows.Scan(&nm, &h.primary, &h.backups); err != nil {
			rows.Close()
			return nil, err
		}
		p, b := h.refKind(match)
		if !p && !b {
			continue
		}
		e := found[nm]
		if e == nil {
			e = &how{}
			found[nm] = e
		}
		e.primary = e.primary || p
		e.backup = e.backup || b
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(found))
	for nm := range found {
		names = append(names, nm)
	}
	sort.Strings(names)
	for i, nm := range names {
		if !found[nm].primary {
			names[i] = nm + "（备用）"
		}
	}
	return names, nil
}

// nodeRuleRefOwners (v0.16) returns the names of nodes (other than skip, in
// id order) whose rules refer to a ref match accepts, as outbound or backup.
func nodeRuleRefOwners(ctx context.Context, tx *sql.Tx, like string, skip int64, match func(string) bool) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT n.id, n.name, r.outbound, r.backups FROM nodes n
		JOIN node_rules r ON r.node_id = n.id WHERE n.id <> ?2 AND (r.outbound LIKE ?1 OR r.backups <> '[]')
		ORDER BY n.id`, like, skip)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[int64]bool{}
	var names []string
	for rows.Next() {
		var nid int64
		var nm string
		var h refScan
		if err := rows.Scan(&nid, &nm, &h.primary, &h.backups); err != nil {
			return nil, err
		}
		if p, b := h.refKind(match); (p || b) && !seen[nid] {
			seen[nid] = true
			names = append(names, nm)
		}
	}
	return names, rows.Err()
}

// globalRulesRefer (v0.16) reports whether any global rule refers to a ref
// match accepts, as outbound or backup.
func globalRulesRefer(ctx context.Context, tx *sql.Tx, like string, match func(string) bool) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT outbound, backups FROM global_rules WHERE outbound LIKE ?1 OR backups <> '[]'`, like)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	in := false
	for rows.Next() {
		var h refScan
		if err := rows.Scan(&h.primary, &h.backups); err != nil {
			return false, err
		}
		if p, b := h.refKind(match); p || b {
			in = true
		}
	}
	return in, rows.Err()
}

// inheritExclusions adds to every exclusion list that names a replaced global
// rule the rules that took over from it (Rule.Replaces), and drops the
// replaced id when that rule is gone (not in kept).
func inheritExclusions(ctx context.Context, tx *sql.Tx, table, col string, heirs map[int64][]int64, kept map[int64]bool) error {
	if len(heirs) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, `+col+` FROM `+table+` WHERE `+col+` <> '[]'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	next := map[int64][]int64{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var out []int64
		changed := false
		for _, x := range decodeIDs(raw) {
			h := heirs[x]
			if len(h) == 0 || kept[x] {
				out = append(out, x)
			}
			out = append(out, h...)
			changed = changed || len(h) > 0
		}
		if changed {
			next[id] = out
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for id, ids := range next {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+col+`=? WHERE id=?`, encodeIDs(ids), id); err != nil {
			return err
		}
	}
	return nil
}

// setGlobalRules replaces the global list. v0.11: a rule sent with the id of
// an existing global rule keeps that id (exclusions refer to it); rules
// with no or an unknown id get a new one; existing rules not sent are
// deleted. Position follows the input order (Stage decides 前置 / 后置).
func (s *Store) setGlobalRules(ctx context.Context, rules []model.Rule) ([]model.Rule, error) {
	var result []model.Rule
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = setGlobalRulesTx(ctx, tx, rules)
		return err
	})
	return result, err
}

func setGlobalRulesTx(ctx context.Context, tx *sql.Tx, rules []model.Rule) ([]model.Rule, error) {
	old := map[int64]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM global_rules`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		old[id] = true
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM global_rules`); err != nil {
		return nil, err
	}
	used := map[int64]bool{}
	heirs := map[int64][]int64{} // replaced rule → the rules that took over
	for i, r := range rules {
		m, err := json.Marshal(r.Match)
		if err != nil {
			return nil, err
		}
		stage := ""
		if r.Stage == model.StagePre {
			stage = model.StagePre
		}
		args := []any{i, b2i(r.Enabled), string(m), string(canonRef(r.Outbound)), r.Note, stage, encodeRefs(r.Backups)}
		q := `INSERT INTO global_rules(position, enabled, match, outbound, note, stage, backups) VALUES (?,?,?,?,?,?,?)`
		if r.ID > 0 && old[r.ID] && !used[r.ID] {
			used[r.ID] = true
			q = `INSERT INTO global_rules(id, position, enabled, match, outbound, note, stage, backups) VALUES (?,?,?,?,?,?,?,?)`
			args = append([]any{r.ID}, args...)
		}
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		if old[r.Replaces] {
			id, err := res.LastInsertId()
			if err != nil {
				return nil, err
			}
			heirs[r.Replaces] = append(heirs[r.Replaces], id)
		}
	}
	for _, c := range [][2]string{{"devices", "excluded_global"}, {"rule_profiles", "exclude_global"}} {
		if err := inheritExclusions(ctx, tx, c[0], c[1], heirs, used); err != nil {
			return nil, err
		}
	}
	return loadGlobalRules(ctx, tx)
}
