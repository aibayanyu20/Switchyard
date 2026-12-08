package store

// v0.10 tables: subscribers, rule profiles, external subscriptions, usage,
// alerts (docs/plan-servers-subscriptions.md §5–§7). Sealed blobs are
// opaque here: internal/api seals and opens them.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

const migrationV10 = `
CREATE TABLE rule_profiles (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	inherit_global INTEGER NOT NULL DEFAULT 0,
	final_target TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE rule_profile_rules (
	id INTEGER PRIMARY KEY,
	profile_id INTEGER NOT NULL REFERENCES rule_profiles(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	match TEXT NOT NULL,
	target TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX rule_profile_rules_profile ON rule_profile_rules(profile_id, position);
CREATE TABLE subscribers (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	note TEXT NOT NULL DEFAULT '',
	token_sealed BLOB NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	rule_profile_id INTEGER REFERENCES rule_profiles(id) ON DELETE SET NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	expires_at TEXT,
	quota_bytes INTEGER NOT NULL DEFAULT 0,
	quota_reset_day INTEGER NOT NULL DEFAULT 0,
	period_start TEXT NOT NULL,
	paused_reason TEXT NOT NULL DEFAULT '',
	include_external INTEGER NOT NULL DEFAULT 0,
	all_servers INTEGER NOT NULL DEFAULT 1,
	secrets_sealed BLOB,
	last_fetch_at TEXT,
	last_fetch_ua TEXT NOT NULL DEFAULT '',
	last_fetch_ip TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE subscriber_servers (
	subscriber_id INTEGER NOT NULL REFERENCES subscribers(id) ON DELETE CASCADE,
	relay_id INTEGER NOT NULL REFERENCES relays(id) ON DELETE CASCADE,
	PRIMARY KEY (subscriber_id, relay_id)
);
CREATE TABLE server_extras (
	relay_id INTEGER PRIMARY KEY REFERENCES relays(id) ON DELETE CASCADE,
	traffic_quota_gb INTEGER NOT NULL DEFAULT 0,
	traffic_reset_day INTEGER NOT NULL DEFAULT 1,
	stats_enabled INTEGER NOT NULL DEFAULT 1,
	stats_secret TEXT NOT NULL DEFAULT ''
);
CREATE TABLE external_subs (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	url_sealed BLOB NOT NULL,
	url_hint TEXT NOT NULL DEFAULT '',
	ua TEXT NOT NULL DEFAULT '',
	interval_min INTEGER NOT NULL DEFAULT 720,
	enabled INTEGER NOT NULL DEFAULT 1,
	position INTEGER NOT NULL DEFAULT 0,
	import_rules INTEGER NOT NULL DEFAULT 1,
	apply_local INTEGER NOT NULL DEFAULT 1,
	final_group TEXT NOT NULL DEFAULT '',
	last_fetch_at TEXT,
	last_ok_at TEXT,
	last_error TEXT NOT NULL DEFAULT '',
	last_result TEXT NOT NULL DEFAULT '{}',
	userinfo TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE ext_sub_groups (
	ext_id INTEGER NOT NULL REFERENCES external_subs(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	target TEXT NOT NULL,
	auto INTEGER NOT NULL DEFAULT 1,
	hint TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (ext_id, name)
);
CREATE TABLE ext_sub_rules (
	id INTEGER PRIMARY KEY,
	ext_id INTEGER NOT NULL REFERENCES external_subs(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,
	raw TEXT NOT NULL,
	match TEXT,
	group_name TEXT NOT NULL DEFAULT '',
	warning TEXT NOT NULL DEFAULT ''
);
CREATE INDEX ext_sub_rules_ext ON ext_sub_rules(ext_id, position);
CREATE TABLE ext_sub_providers (
	ext_id INTEGER NOT NULL REFERENCES external_subs(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	def TEXT NOT NULL,
	PRIMARY KEY (ext_id, name)
);
ALTER TABLE nodes ADD COLUMN ext_sub_id INTEGER REFERENCES external_subs(id);
ALTER TABLE nodes ADD COLUMN ext_key TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ext_name TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ext_removed INTEGER NOT NULL DEFAULT 0;
CREATE INDEX nodes_ext ON nodes(ext_sub_id);
CREATE TABLE usage_hourly (
	subscriber_id INTEGER NOT NULL,
	relay_id INTEGER NOT NULL,
	hour INTEGER NOT NULL,
	up INTEGER NOT NULL DEFAULT 0,
	down INTEGER NOT NULL DEFAULT 0,
	conns INTEGER NOT NULL DEFAULT 0,
	peak_ips INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (subscriber_id, relay_id, hour)
);
CREATE INDEX usage_hourly_hour ON usage_hourly(hour);
CREATE TABLE usage_daily (
	subscriber_id INTEGER NOT NULL,
	relay_id INTEGER NOT NULL,
	day INTEGER NOT NULL,
	up INTEGER NOT NULL DEFAULT 0,
	down INTEGER NOT NULL DEFAULT 0,
	conns INTEGER NOT NULL DEFAULT 0,
	peak_ips INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (subscriber_id, relay_id, day)
);
CREATE TABLE server_traffic_hourly (
	relay_id INTEGER NOT NULL,
	hour INTEGER NOT NULL,
	rx INTEGER NOT NULL DEFAULT 0,
	tx INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (relay_id, hour)
);
CREATE TABLE server_traffic_daily (
	relay_id INTEGER NOT NULL,
	day INTEGER NOT NULL,
	rx INTEGER NOT NULL DEFAULT 0,
	tx INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (relay_id, day)
);
CREATE TABLE usage_cursor (
	relay_id INTEGER PRIMARY KEY,
	cursor INTEGER NOT NULL DEFAULT 0,
	last_ok_at TEXT,
	last_try_at TEXT,
	last_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE sub_fetch_log (
	id INTEGER PRIMARY KEY,
	subscriber_id INTEGER NOT NULL,
	at TEXT NOT NULL,
	ip TEXT NOT NULL,
	ua TEXT NOT NULL,
	target TEXT NOT NULL,
	status INTEGER NOT NULL
);
CREATE INDEX sub_fetch_log_sub ON sub_fetch_log(subscriber_id, at);
CREATE TABLE ext_sub_usage (
	ext_id INTEGER NOT NULL,
	day INTEGER NOT NULL,
	upload INTEGER NOT NULL,
	download INTEGER NOT NULL,
	total INTEGER NOT NULL,
	expire INTEGER NOT NULL,
	PRIMARY KEY (ext_id, day)
);
CREATE TABLE alerts (
	id INTEGER PRIMARY KEY,
	kind TEXT NOT NULL,
	ref TEXT NOT NULL,
	level TEXT NOT NULL,
	message TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	resolved_at TEXT
);
CREATE UNIQUE INDEX alerts_open ON alerts(kind, ref) WHERE resolved_at IS NULL;`

// migrationV10b: subscriber ids are never handed out twice (the table has
// no AUTOINCREMENT and usage / fetch-log / alert rows outlive a delete, so a
// reused id would inherit them). subscriber_id_seq is the high-water mark,
// seeded from every place an id may still be referenced. ext_sub_groups.guess
// keeps the automatic guess apart from a manual target so "back to auto"
// can restore it at once.
const migrationV10b = `
CREATE TABLE subscriber_id_seq (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	seq INTEGER NOT NULL
);
INSERT INTO subscriber_id_seq (id, seq) SELECT 1, MAX(m) FROM (
	SELECT COALESCE(MAX(id), 0) AS m FROM subscribers
	UNION ALL SELECT COALESCE(MAX(subscriber_id), 0) FROM usage_hourly
	UNION ALL SELECT COALESCE(MAX(subscriber_id), 0) FROM usage_daily
	UNION ALL SELECT COALESCE(MAX(subscriber_id), 0) FROM sub_fetch_log
	UNION ALL SELECT COALESCE(MAX(CAST(substr(ref, 12) AS INTEGER)), 0) FROM alerts WHERE ref LIKE 'subscriber:%'
);
ALTER TABLE ext_sub_groups ADD COLUMN guess TEXT NOT NULL DEFAULT '';
UPDATE ext_sub_groups SET guess = target WHERE auto = 1;`

func optTimeStr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func nullTime(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t := parseTime(s.String)
	return &t
}

func mapUniqueName(err error, what, name string) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: %s %q 已存在", ErrConflict, what, name)
	}
	return err
}

// ---------------------------------------------------------------------------
// rule profiles
// ---------------------------------------------------------------------------

func scanProfileRules(ctx context.Context, q queryer, id int64) ([]model.ProfileRule, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, enabled, match, target, note FROM rule_profile_rules WHERE profile_id=? ORDER BY position, id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProfileRule{}
	for rows.Next() {
		var r model.ProfileRule
		var en int
		var m string
		if err := rows.Scan(&r.ID, &en, &m, &r.Target, &r.Note); err != nil {
			return nil, err
		}
		r.Enabled = en != 0
		if err := json.Unmarshal([]byte(m), &r.Match); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// profileSelect reads the columns scanProfileRow scans (v0.32: with the
// owner device's name and the source profile through joins; src.id, not
// p.copied_from_id, so a dangling id reads as nil).
const profileSelect = `SELECT p.id, p.name, p.inherit_global, p.final_target, p.created_at, p.updated_at,
	p.exclude_global, p."groups", p.geoip_no_resolve,
	p.owner_device_id, COALESCE(dv.name, ''), src.id, COALESCE(src.name, p.copied_from_name), p.copied_at
	FROM rule_profiles p
	LEFT JOIN devices dv ON dv.id = p.owner_device_id
	LEFT JOIN rule_profiles src ON src.id = p.copied_from_id`

// scanProfileRow scans one profileSelect row (rules not loaded).
func scanProfileRow(sc interface{ Scan(...any) error }) (model.RuleProfile, error) {
	var p model.RuleProfile
	var ig, nr int
	var c, u, ex, gr string
	var owner, from sql.NullInt64
	var copied sql.NullString
	if err := sc.Scan(&p.ID, &p.Name, &ig, &p.FinalTarget, &c, &u, &ex, &gr, &nr,
		&owner, &p.OwnerDeviceName, &from, &p.CopiedFromName, &copied); err != nil {
		return p, err
	}
	p.InheritGlobal, p.CreatedAt, p.UpdatedAt = ig != 0, parseTime(c), parseTime(u)
	p.GeoIPNoResolve = nr != 0
	p.ExcludeGlobal = decodeIDs(ex)
	p.Groups = decodeGroups(gr)
	if owner.Valid {
		p.OwnerDeviceID = &owner.Int64
	}
	if from.Valid {
		p.CopiedFromID = &from.Int64
	}
	p.CopiedAt = nullTime(copied)
	return p, nil
}

// ListRuleProfiles returns every profile with its rules (shared ones and
// v0.32 private copies alike, by id).
func (s *Store) ListRuleProfiles(ctx context.Context) ([]model.RuleProfile, error) {
	rows, err := s.db.QueryContext(ctx, profileSelect+` ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	var out []model.RuleProfile
	for rows.Next() {
		p, err := scanProfileRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		r, err := scanProfileRules(ctx, s.db, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Rules = r
	}
	if out == nil {
		out = []model.RuleProfile{}
	}
	return out, nil
}

// GetRuleProfile returns one profile.
func (s *Store) GetRuleProfile(ctx context.Context, id int64) (model.RuleProfile, error) {
	return getRuleProfileQ(ctx, s.db, id)
}

func getRuleProfileQ(ctx context.Context, q queryer, id int64) (model.RuleProfile, error) {
	p, err := scanProfileRow(q.QueryRowContext(ctx, profileSelect+` WHERE p.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("%w: rule profile %d", ErrNotFound, id)
	}
	if err != nil {
		return p, err
	}
	p.Rules, err = scanProfileRules(ctx, q, id)
	return p, err
}

// encodeGroups (v0.17) stores a profile's custom groups as JSON ("[]" when
// none); nil member / keyword lists are written as [].
func encodeGroups(gs []model.ProfileGroup) (string, error) {
	out := make([]model.ProfileGroup, 0, len(gs))
	for _, g := range gs {
		out = append(out, normGroupLists(g))
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// decodeGroups reads the stored custom groups; never nil (an unreadable
// value reads as no groups).
func decodeGroups(s string) []model.ProfileGroup {
	var gs []model.ProfileGroup
	if json.Unmarshal([]byte(s), &gs) != nil || gs == nil {
		return []model.ProfileGroup{}
	}
	for i := range gs {
		gs[i] = normGroupLists(gs[i])
	}
	return gs
}

func normGroupLists(g model.ProfileGroup) model.ProfileGroup {
	if g.Members == nil {
		g.Members = []string{}
	}
	if g.Include == nil {
		g.Include = []string{}
	}
	if g.Exclude == nil {
		g.Exclude = []string{}
	}
	return g
}

func writeProfileRules(ctx context.Context, tx *sql.Tx, id int64, rules []model.ProfileRule) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM rule_profile_rules WHERE profile_id=?`, id); err != nil {
		return err
	}
	for i, r := range rules {
		m, err := json.Marshal(r.Match)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_profile_rules (profile_id, position, enabled, match, target, note) VALUES (?,?,?,?,?,?)`,
			id, i, b2i(r.Enabled), string(m), r.Target, r.Note); err != nil {
			return err
		}
	}
	return nil
}

// SaveRuleProfile creates (ID 0) or replaces a profile and its rules.
func (s *Store) SaveRuleProfile(ctx context.Context, p model.RuleProfile) (model.RuleProfile, error) {
	groups, err := encodeGroups(p.Groups)
	if err != nil {
		return p, err
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		t := fmtTime(now())
		if p.ID == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO rule_profiles (name, inherit_global, final_target, created_at, updated_at, exclude_global, "groups", geoip_no_resolve) VALUES (?,?,?,?,?,?,?,?)`,
				p.Name, b2i(p.InheritGlobal), p.FinalTarget, t, t, encodeIDs(p.ExcludeGlobal), groups, b2i(p.GeoIPNoResolve))
			if err != nil {
				return mapUniqueName(err, "规则方案", p.Name)
			}
			p.ID, _ = res.LastInsertId()
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE rule_profiles SET name=?, inherit_global=?, final_target=?, exclude_global=?, "groups"=?, geoip_no_resolve=?, updated_at=? WHERE id=?`,
				p.Name, b2i(p.InheritGlobal), p.FinalTarget, encodeIDs(p.ExcludeGlobal), groups, b2i(p.GeoIPNoResolve), t, p.ID)
			if err != nil {
				return mapUniqueName(err, "规则方案", p.Name)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("%w: rule profile %d", ErrNotFound, p.ID)
			}
		}
		return writeProfileRules(ctx, tx, p.ID, p.Rules)
	})
	if err != nil {
		return p, err
	}
	return s.GetRuleProfile(ctx, p.ID)
}

// ProfileDevices names the devices using profile id (by device id).
func (s *Store) ProfileDevices(ctx context.Context, id int64) ([]string, error) {
	return profileDevicesQ(ctx, s.db, id)
}

func profileDevicesQ(ctx context.Context, q queryer, id int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM devices WHERE rule_profile_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// DeleteRuleProfile deletes a profile (subscribers using it fall back to
// none). ErrConflict while a device uses it (v0.20): its traffic would
// silently change exits.
func (s *Store) DeleteRuleProfile(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		names, err := profileDevicesQ(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(names) > 0 {
			return fmt.Errorf("%w: 规则方案仍被设备使用: %s", ErrConflict, strings.Join(names, "、"))
		}
		// v0.32: the private copies made from it stay (and keep its
		// current name in copied_from_name for display, not the one it had
		// when they were copied), they just cannot be recopied
		if _, err := tx.ExecContext(ctx, `UPDATE rule_profiles SET copied_from_id=NULL,
			copied_from_name=COALESCE((SELECT name FROM rule_profiles WHERE id=?1), copied_from_name) WHERE copied_from_id=?1`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM rule_profiles WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: rule profile %d", ErrNotFound, id)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// subscribers
// ---------------------------------------------------------------------------

const subCols = `id, name, note, token_sealed, token_hash, rule_profile_id, enabled, expires_at, quota_bytes,
	quota_reset_day, period_start, paused_reason, include_external, all_servers, secrets_sealed,
	last_fetch_at, last_fetch_ua, last_fetch_ip, created_at, updated_at, ipv6_proxy, pick_nodes`

func scanSubscriber(sc interface{ Scan(...any) error }) (model.Subscriber, error) {
	var (
		x                  model.Subscriber
		prof               sql.NullInt64
		en, inc, all, v6   int
		pick               int
		exp, lf            sql.NullString
		ps, c, u           string
		secrets, tokenBlob []byte
	)
	if err := sc.Scan(&x.ID, &x.Name, &x.Note, &tokenBlob, &x.TokenHash, &prof, &en, &exp, &x.QuotaBytes,
		&x.QuotaResetDay, &ps, &x.PausedReason, &inc, &all, &secrets, &lf, &x.LastFetchUA, &x.LastFetchIP, &c, &u, &v6, &pick); err != nil {
		return x, err
	}
	if prof.Valid {
		v := prof.Int64
		x.RuleProfileID = &v
	}
	x.Enabled, x.IncludeExternal, x.AllServers, x.IPv6Proxy = en != 0, inc != 0, all != 0, v6 != 0
	x.ExpiresAt, x.LastFetchAt = nullTime(exp), nullTime(lf)
	x.PeriodStart, x.CreatedAt, x.UpdatedAt = parseTime(ps), parseTime(c), parseTime(u)
	x.TokenSealed, x.SecretsSealed = tokenBlob, secrets
	x.PickNodes = pick != 0
	x.ServerIDs, x.NodeIDs = []int64{}, []int64{}
	return x, nil
}

func (s *Store) loadSubServers(ctx context.Context, subs []model.Subscriber) error {
	if len(subs) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT subscriber_id, relay_id FROM subscriber_servers ORDER BY relay_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	idx := map[int64]int{}
	for i, x := range subs {
		idx[x.ID] = i
	}
	for rows.Next() {
		var sid, rid int64
		if err := rows.Scan(&sid, &rid); err != nil {
			return err
		}
		if i, ok := idx[sid]; ok && !subs[i].NodeScope() {
			subs[i].ServerIDs = append(subs[i].ServerIDs, rid)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	return s.loadSubNodes(ctx, subs, idx)
}

// loadSubNodes fills NodeIDs, Picks and the derived ServerIDs of the
// subscribers in 选择节点 (v0.31).
func (s *Store) loadSubNodes(ctx context.Context, subs []model.Subscriber, idx map[int64]int) error {
	some := false
	for _, x := range subs {
		some = some || x.NodeScope()
	}
	if !some {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sn.subscriber_id, n.id, n.server_id, COALESCE(n.relay_id, 0)
		FROM subscriber_nodes sn JOIN nodes n ON n.id = sn.node_id
		WHERE n.server_id IS NOT NULL ORDER BY n.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sid int64
		var p model.NodePick
		if err := rows.Scan(&sid, &p.NodeID, &p.ServerID, &p.RelayID); err != nil {
			return err
		}
		if i, ok := idx[sid]; ok && subs[i].NodeScope() {
			subs[i].NodeIDs = append(subs[i].NodeIDs, p.NodeID)
			subs[i].Picks = append(subs[i].Picks, p)
			if !slices.Contains(subs[i].ServerIDs, p.ServerID) {
				subs[i].ServerIDs = append(subs[i].ServerIDs, p.ServerID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range subs {
		if subs[i].NodeScope() {
			slices.Sort(subs[i].ServerIDs)
		}
	}
	return nil
}

// ListSubscribers returns every subscriber.
func (s *Store) ListSubscribers(ctx context.Context) ([]model.Subscriber, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subCols+` FROM subscribers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := []model.Subscriber{}
	for rows.Next() {
		x, err := scanSubscriber(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, x)
	}
	rows.Close()
	return out, s.loadSubServers(ctx, out)
}

func (s *Store) getSubscriberWhere(ctx context.Context, where string, arg any) (model.Subscriber, error) {
	x, err := scanSubscriber(s.db.QueryRowContext(ctx, `SELECT `+subCols+` FROM subscribers WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return x, fmt.Errorf("%w: subscriber", ErrNotFound)
	}
	if err != nil {
		return x, err
	}
	l := []model.Subscriber{x}
	err = s.loadSubServers(ctx, l)
	return l[0], err
}

// GetSubscriber returns one subscriber.
func (s *Store) GetSubscriber(ctx context.Context, id int64) (model.Subscriber, error) {
	return s.getSubscriberWhere(ctx, "id=?", id)
}

// GetSubscriberByTokenHash looks a subscriber up by token sha256 (hex).
func (s *Store) GetSubscriberByTokenHash(ctx context.Context, h string) (model.Subscriber, error) {
	return s.getSubscriberWhere(ctx, "token_hash=?", h)
}

func writeSubServers(ctx context.Context, tx *sql.Tx, x model.Subscriber) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM subscriber_servers WHERE subscriber_id=?`, x.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM subscriber_nodes WHERE subscriber_id=?`, x.ID); err != nil {
		return err
	}
	if x.AllServers {
		return nil
	}
	if x.PickNodes {
		for _, id := range x.NodeIDs {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO subscriber_nodes (subscriber_id, node_id) VALUES (?,?)`, x.ID, id); err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY") {
					return fmt.Errorf("%w: node %d", ErrNotFound, id)
				}
				return err
			}
		}
		return nil
	}
	for _, id := range x.ServerIDs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO subscriber_servers (subscriber_id, relay_id) VALUES (?,?)`, x.ID, id); err != nil {
			if strings.Contains(err.Error(), "FOREIGN KEY") {
				return fmt.Errorf("%w: server %d", ErrNotFound, id)
			}
			return err
		}
	}
	return nil
}

func profArg(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// SaveSubscriber creates (ID 0; TokenSealed/TokenHash required) or updates
// a subscriber's editable fields (token and secrets are not touched by an
// update; use SetSubscriberToken / SetSubscriberSecrets).
func (s *Store) SaveSubscriber(ctx context.Context, x model.Subscriber) (model.Subscriber, error) {
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := checkSubscriberProfile(ctx, tx, x.RuleProfileID); err != nil {
			return err
		}
		t := fmtTime(now())
		if x.PeriodStart.IsZero() {
			x.PeriodStart = now()
		}
		if x.ID == 0 {
			// Never reuse an id: usage / fetch-log / alert rows of a deleted
			// subscriber are keyed by it (and the agent user is "s<id>").
			var id int64
			if err := tx.QueryRowContext(ctx, `SELECT MAX(COALESCE((SELECT seq FROM subscriber_id_seq WHERE id=1), 0),
				COALESCE((SELECT MAX(id) FROM subscribers), 0)) + 1`).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO subscriber_id_seq (id, seq) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET seq=excluded.seq`, id); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO subscribers (id, name, note, token_sealed, token_hash, rule_profile_id, enabled, expires_at,
				quota_bytes, quota_reset_day, period_start, paused_reason, include_external, all_servers, secrets_sealed, created_at, updated_at, ipv6_proxy, pick_nodes)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				id, x.Name, x.Note, x.TokenSealed, x.TokenHash, profArg(x.RuleProfileID), b2i(x.Enabled), optTimeStr(x.ExpiresAt),
				x.QuotaBytes, x.QuotaResetDay, fmtTime(x.PeriodStart), x.PausedReason, b2i(x.IncludeExternal), b2i(x.AllServers),
				blobArg(x.SecretsSealed), t, t, b2i(x.IPv6Proxy), b2i(x.NodeScope()))
			if err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY") {
					return fmt.Errorf("%w: rule profile", ErrNotFound)
				}
				return mapUniqueName(err, "订阅用户", x.Name)
			}
			x.ID, _ = res.LastInsertId()
		} else {
			res, err := tx.ExecContext(ctx, `UPDATE subscribers SET name=?, note=?, rule_profile_id=?, enabled=?, expires_at=?, quota_bytes=?,
				quota_reset_day=?, period_start=?, paused_reason=?, include_external=?, all_servers=?, ipv6_proxy=?, pick_nodes=?, updated_at=? WHERE id=?`,
				x.Name, x.Note, profArg(x.RuleProfileID), b2i(x.Enabled), optTimeStr(x.ExpiresAt), x.QuotaBytes, x.QuotaResetDay,
				fmtTime(x.PeriodStart), x.PausedReason, b2i(x.IncludeExternal), b2i(x.AllServers), b2i(x.IPv6Proxy), b2i(x.NodeScope()), t, x.ID)
			if err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY") {
					return fmt.Errorf("%w: rule profile", ErrNotFound)
				}
				return mapUniqueName(err, "订阅用户", x.Name)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return fmt.Errorf("%w: subscriber %d", ErrNotFound, x.ID)
			}
		}
		return writeSubServers(ctx, tx, x)
	})
	if err != nil {
		return x, err
	}
	return s.GetSubscriber(ctx, x.ID)
}

// SetSubscriberToken replaces the token.
func (s *Store) SetSubscriberToken(ctx context.Context, id int64, sealed []byte, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE subscribers SET token_sealed=?, token_hash=?, updated_at=? WHERE id=?`, sealed, hash, fmtTime(now()), id)
	return err
}

// SetSubscriberSecrets replaces the sealed credentials.
func (s *Store) SetSubscriberSecrets(ctx context.Context, id int64, sealed []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE subscribers SET secrets_sealed=? WHERE id=?`, blobArg(sealed), id)
	return err
}

// SetSubscriberPause sets the pause reason (and optionally a new period start).
func (s *Store) SetSubscriberPause(ctx context.Context, id int64, reason string, periodStart *time.Time) error {
	if periodStart != nil {
		_, err := s.db.ExecContext(ctx, `UPDATE subscribers SET paused_reason=?, period_start=?, updated_at=? WHERE id=?`, reason, fmtTime(*periodStart), fmtTime(now()), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE subscribers SET paused_reason=?, updated_at=? WHERE id=?`, reason, fmtTime(now()), id)
	return err
}

// DeleteSubscriber deletes a subscriber and resolves its open alerts (usage
// rows are kept for history only until they age out; ids are never reused,
// see SaveSubscriber, so a later subscriber cannot inherit them).
func (s *Store) DeleteSubscriber(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM subscribers WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: subscriber %d", ErrNotFound, id)
		}
		ref := "subscriber:" + strconv.FormatInt(id, 10)
		if _, err = tx.ExecContext(ctx, `UPDATE alerts SET resolved_at=? WHERE ref=? AND resolved_at IS NULL`, fmtTime(now()), ref); err != nil {
			return err
		}
		return dropAlertQuiet(ctx, tx, ref)
	})
}

// RecordFetch updates the last fetch of a subscriber and appends the log.
func (s *Store) RecordFetch(ctx context.Context, f model.FetchLog) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		at := fmtTime(f.At)
		if f.Status == 200 {
			if _, err := tx.ExecContext(ctx, `UPDATE subscribers SET last_fetch_at=?, last_fetch_ua=?, last_fetch_ip=? WHERE id=?`, at, f.UA, f.IP, f.SubscriberID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO sub_fetch_log (subscriber_id, at, ip, ua, target, status) VALUES (?,?,?,?,?,?)`,
			f.SubscriberID, at, f.IP, f.UA, f.Target, f.Status)
		return err
	})
}

// ListFetchLog returns the newest fetches (subscriber 0 = all).
func (s *Store) ListFetchLog(ctx context.Context, subscriber int64, limit int) ([]model.FetchLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, subscriber_id, at, ip, ua, target, status FROM sub_fetch_log`
	args := []any{}
	if subscriber > 0 {
		q += ` WHERE subscriber_id=?`
		args = append(args, subscriber)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.FetchLog{}
	for rows.Next() {
		var f model.FetchLog
		var at string
		if err := rows.Scan(&f.ID, &f.SubscriberID, &at, &f.IP, &f.UA, &f.Target, &f.Status); err != nil {
			return nil, err
		}
		f.At = parseTime(at)
		out = append(out, f)
	}
	return out, rows.Err()
}

// FetchIPsSince counts distinct fetch IPs per subscriber since t.
func (s *Store) FetchIPsSince(ctx context.Context, t time.Time) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT subscriber_id, COUNT(DISTINCT ip) FROM sub_fetch_log WHERE at >= ? AND status = 200 GROUP BY subscriber_id`, fmtTime(t))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// server extras
// ---------------------------------------------------------------------------

// ServerExtras are per-server settings kept outside the relays row.
type ServerExtras struct {
	TrafficQuotaGB  int    `json:"trafficQuotaGb"`  // 0 = unknown / unlimited
	TrafficResetDay int    `json:"trafficResetDay"` // 1..28
	StatsEnabled    bool   `json:"statsEnabled"`
	StatsSecret     string `json:"-"`
	// v0.16: which NIC direction the quota counts ("both" | "out" | "in")
	// and the warning thresholds in percent (ascending; the last one is
	// critical; empty = only the 100% and projection alerts).
	TrafficMode  string `json:"trafficMode"`
	WarnPercents []int  `json:"warnPercents"`
}

// DefaultServerExtras are the extras of a server without a row: stats on,
// no quota, reset day 1, both directions, thresholds 80/95.
func DefaultServerExtras() ServerExtras {
	return ServerExtras{TrafficResetDay: 1, StatsEnabled: true, TrafficMode: TrafficModeBoth, WarnPercents: DefaultWarnPercents()}
}

// GetServerExtras returns the extras of every server (defaults for rows
// without one: see DefaultServerExtras).
func (s *Store) GetServerExtras(ctx context.Context) (map[int64]ServerExtras, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, COALESCE(x.traffic_quota_gb, 0), COALESCE(x.traffic_reset_day, 1),
		COALESCE(x.stats_enabled, 1), COALESCE(x.stats_secret, ''), COALESCE(x.traffic_mode, 'both'), COALESCE(x.warn_pcts, '[80,95]')
		FROM relays r LEFT JOIN server_extras x ON x.relay_id = r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]ServerExtras{}
	for rows.Next() {
		var id int64
		var e ServerExtras
		var st int
		var pcts string
		if err := rows.Scan(&id, &e.TrafficQuotaGB, &e.TrafficResetDay, &st, &e.StatsSecret, &e.TrafficMode, &pcts); err != nil {
			return nil, err
		}
		e.StatsEnabled = st != 0
		if !ValidTrafficMode(e.TrafficMode) {
			e.TrafficMode = TrafficModeBoth
		}
		if err := json.Unmarshal([]byte(pcts), &e.WarnPercents); err != nil || e.WarnPercents == nil {
			e.WarnPercents = DefaultWarnPercents()
		}
		out[id] = e
	}
	return out, rows.Err()
}

// SetServerExtras upserts the extras of server id. An empty TrafficMode
// stores "both"; nil WarnPercents store the defaults.
func (s *Store) SetServerExtras(ctx context.Context, id int64, e ServerExtras) error {
	if !ValidTrafficMode(e.TrafficMode) {
		e.TrafficMode = TrafficModeBoth
	}
	if e.WarnPercents == nil {
		e.WarnPercents = DefaultWarnPercents()
	}
	pcts := slices.Clone(e.WarnPercents)
	slices.Sort(pcts)
	raw, _ := json.Marshal(pcts)
	_, err := s.db.ExecContext(ctx, `INSERT INTO server_extras (relay_id, traffic_quota_gb, traffic_reset_day, stats_enabled, stats_secret, traffic_mode, warn_pcts)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(relay_id) DO UPDATE SET traffic_quota_gb=excluded.traffic_quota_gb,
		traffic_reset_day=excluded.traffic_reset_day, stats_enabled=excluded.stats_enabled, stats_secret=excluded.stats_secret,
		traffic_mode=excluded.traffic_mode, warn_pcts=excluded.warn_pcts`,
		id, e.TrafficQuotaGB, e.TrafficResetDay, b2i(e.StatsEnabled), e.StatsSecret, e.TrafficMode, string(raw))
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") {
		return fmt.Errorf("%w: server %d", ErrNotFound, id)
	}
	return err
}

// PushServers returns the servers that still have to get subscriber changes
// (the value is the caller's flag) and which of them must not be deployed
// automatically, see SetPushServers.
func (s *Store) PushServers(ctx context.Context) (waiting map[int64]bool, held []int64, err error) {
	waiting = map[int64]bool{}
	for k, v := range map[string]any{kvPushServers: &waiting, kvPushHeld: &held} {
		raw, err := s.kvGet(ctx, k)
		if err != nil {
			return nil, nil, err
		}
		if raw == "" {
			continue
		}
		if err := json.Unmarshal([]byte(raw), v); err != nil {
			return nil, nil, fmt.Errorf("decode %s: %w", k, err)
		}
	}
	return waiting, held, nil
}

// SetPushServers replaces them. They are this instance's unfinished work, so
// Snapshot leaves them out of backups.
func (s *Store) SetPushServers(ctx context.Context, waiting map[int64]bool, held []int64) error {
	w, err := json.Marshal(waiting)
	if err != nil {
		return err
	}
	h, err := json.Marshal(held)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := kvSetTx(ctx, tx, kvPushServers, string(w)); err != nil {
			return err
		}
		return kvSetTx(ctx, tx, kvPushHeld, string(h))
	})
}

// ---------------------------------------------------------------------------
// usage
// ---------------------------------------------------------------------------

// UsageHour is one pulled bucket of one user.
type UsageHour struct {
	SubscriberID int64 // 0 = owner
	Hour         int64 // unix seconds
	Up, Down     int64
	Conns        int64
	IPs          int
}

// TrafficHour is one pulled interface bucket.
type TrafficHour struct {
	Hour   int64
	RX, TX int64
}

func dayOf(unix int64) int64 { return unix / 86400 * 86400 }

// UpsertUsage stores pulled buckets of server relayID (overwriting the same
// hours, so pulls are idempotent), recomputes the touched days and moves
// the cursor.
func (s *Store) UpsertUsage(ctx context.Context, relayID int64, users []UsageHour, traffic []TrafficHour, cursor int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		days := map[int64]bool{}
		for _, u := range users {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_hourly (subscriber_id, relay_id, hour, up, down, conns, peak_ips) VALUES (?,?,?,?,?,?,?)
				ON CONFLICT(subscriber_id, relay_id, hour) DO UPDATE SET up=excluded.up, down=excluded.down, conns=excluded.conns, peak_ips=excluded.peak_ips`,
				u.SubscriberID, relayID, u.Hour, u.Up, u.Down, u.Conns, u.IPs); err != nil {
				return err
			}
			days[dayOf(u.Hour)] = true
		}
		for _, t := range traffic {
			if _, err := tx.ExecContext(ctx, `INSERT INTO server_traffic_hourly (relay_id, hour, rx, tx) VALUES (?,?,?,?)
				ON CONFLICT(relay_id, hour) DO UPDATE SET rx=excluded.rx, tx=excluded.tx`, relayID, t.Hour, t.RX, t.TX); err != nil {
				return err
			}
			days[dayOf(t.Hour)] = true
		}
		for d := range days {
			if _, err := tx.ExecContext(ctx, `DELETE FROM usage_daily WHERE relay_id=? AND day=?`, relayID, d); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_daily (subscriber_id, relay_id, day, up, down, conns, peak_ips)
				SELECT subscriber_id, relay_id, ?, SUM(up), SUM(down), SUM(conns), MAX(peak_ips) FROM usage_hourly
				WHERE relay_id=? AND hour >= ? AND hour < ? GROUP BY subscriber_id`, d, relayID, d, d+86400); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO server_traffic_daily (relay_id, day, rx, tx)
				SELECT relay_id, ?, SUM(rx), SUM(tx) FROM server_traffic_hourly WHERE relay_id=? AND hour >= ? AND hour < ? GROUP BY relay_id
				ON CONFLICT(relay_id, day) DO UPDATE SET rx=excluded.rx, tx=excluded.tx`, d, relayID, d, d+86400); err != nil {
				return err
			}
		}
		t := fmtTime(now())
		_, err := tx.ExecContext(ctx, `INSERT INTO usage_cursor (relay_id, cursor, last_ok_at, last_try_at, last_error) VALUES (?,?,?,?, '')
			ON CONFLICT(relay_id) DO UPDATE SET cursor=excluded.cursor, last_ok_at=excluded.last_ok_at, last_try_at=excluded.last_try_at, last_error=''`,
			relayID, cursor, t, t)
		return err
	})
}

// UsageCursor is the pull state of one server.
type UsageCursor struct {
	RelayID   int64      `json:"serverId"`
	Cursor    int64      `json:"cursor"`
	LastOKAt  *time.Time `json:"lastOkAt"`
	LastTryAt *time.Time `json:"lastTryAt"`
	LastError string     `json:"lastError"`
}

// UsageCursors returns the pull state of every server that has one.
func (s *Store) UsageCursors(ctx context.Context) (map[int64]UsageCursor, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT relay_id, cursor, last_ok_at, last_try_at, last_error FROM usage_cursor`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]UsageCursor{}
	for rows.Next() {
		var c UsageCursor
		var ok, try sql.NullString
		if err := rows.Scan(&c.RelayID, &c.Cursor, &ok, &try, &c.LastError); err != nil {
			return nil, err
		}
		c.LastOKAt, c.LastTryAt = nullTime(ok), nullTime(try)
		out[c.RelayID] = c
	}
	return out, rows.Err()
}

// SetUsageError records a failed pull.
func (s *Store) SetUsageError(ctx context.Context, relayID int64, msg string) error {
	t := fmtTime(now())
	_, err := s.db.ExecContext(ctx, `INSERT INTO usage_cursor (relay_id, cursor, last_try_at, last_error) VALUES (?,0,?,?)
		ON CONFLICT(relay_id) DO UPDATE SET last_try_at=excluded.last_try_at, last_error=excluded.last_error`, relayID, t, msg)
	return err
}

// UsageSeries returns usage buckets in [from, to) grouped by subscriber
// (by="subscriber") or server (by="server"), hourly (step 3600, from the
// hourly table) or daily (step 86400).
func (s *Store) UsageSeries(ctx context.Context, from, to time.Time, step int64, by string) ([]model.UsagePoint, error) {
	key := "subscriber_id"
	if by == "server" {
		key = "relay_id"
	}
	table, col := "usage_hourly", "hour"
	if step >= 86400 {
		table, col = "usage_daily", "day"
	}
	q := fmt.Sprintf(`SELECT %[2]s, %[1]s, SUM(up), SUM(down), SUM(conns), MAX(peak_ips) FROM %[3]s
		WHERE %[2]s >= ? AND %[2]s < ? GROUP BY %[2]s, %[1]s ORDER BY %[2]s, %[1]s`, key, col, table)
	rows, err := s.db.QueryContext(ctx, q, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.UsagePoint{}
	for rows.Next() {
		var p model.UsagePoint
		var at int64
		if err := rows.Scan(&at, &p.Key, &p.Up, &p.Down, &p.Conns, &p.IPs); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// UsageTotals sums up+down per key since t (hourly data when t is within
// the hourly retention, else daily).
func (s *Store) UsageTotals(ctx context.Context, since time.Time, by string) (map[int64][2]int64, error) {
	key := "subscriber_id"
	if by == "server" {
		key = "relay_id"
	}
	table, col, from := "usage_hourly", "hour", since.Unix()
	if since.Before(now().Add(-34 * 24 * time.Hour)) {
		table, col, from = "usage_daily", "day", dayOf(since.Unix())
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT %s, SUM(up), SUM(down) FROM %s WHERE %s >= ? GROUP BY 1`, key, table, col), from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][2]int64{}
	for rows.Next() {
		var k, up, down int64
		if err := rows.Scan(&k, &up, &down); err != nil {
			return nil, err
		}
		out[k] = [2]int64{up, down}
	}
	return out, rows.Err()
}

// SubscriberPeriodUsage sums up/down of subscriber id since t, the start of
// its quota period (which may be years ago: PruneUsage keeps what is needed
// here). Whole UTC days from the daily table, less the hours of the first day
// before t.
func (s *Store) SubscriberPeriodUsage(ctx context.Context, id int64, since time.Time) (up, down int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(up),0), COALESCE(SUM(down),0) FROM (
		SELECT up, down FROM usage_daily WHERE subscriber_id=?1 AND day >= ?2
		UNION ALL SELECT -up, -down FROM usage_hourly WHERE subscriber_id=?1 AND hour >= ?2 AND hour < ?3)`,
		id, dayOf(since.Unix()), since.Unix()/3600*3600).Scan(&up, &down)
	return
}

// PeakIPs returns the max concurrent-IP count per subscriber since t.
func (s *Store) PeakIPs(ctx context.Context, since time.Time) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT subscriber_id, MAX(peak_ips) FROM usage_hourly WHERE hour >= ? GROUP BY subscriber_id`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var k int64
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// LastActive returns the newest hour with traffic per subscriber within the
// hourly retention (PruneUsage keeps some older hours, but not all).
func (s *Store) LastActive(ctx context.Context) (map[int64]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT subscriber_id, MAX(hour) FROM usage_hourly WHERE up + down > 0 AND hour >= ? GROUP BY subscriber_id`,
		now().Add(-hourlyKept).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var k, h int64
		if err := rows.Scan(&k, &h); err != nil {
			return nil, err
		}
		out[k] = time.Unix(h, 0).UTC()
	}
	return out, rows.Err()
}

// ServerTraffic returns interface traffic buckets in [from, to).
func (s *Store) ServerTraffic(ctx context.Context, from, to time.Time, step int64) ([]model.ServerTrafficPoint, error) {
	table, col := "server_traffic_hourly", "hour"
	if step >= 86400 {
		table, col = "server_traffic_daily", "day"
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT %[1]s, relay_id, rx, tx FROM %[2]s WHERE %[1]s >= ? AND %[1]s < ? ORDER BY %[1]s, relay_id`, col, table),
		from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ServerTrafficPoint{}
	for rows.Next() {
		var p model.ServerTrafficPoint
		var at int64
		if err := rows.Scan(&at, &p.ServerID, &p.RX, &p.TX); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// ServerTrafficSince sums rx+tx per server since t (hourly table).
func (s *Store) ServerTrafficSince(ctx context.Context, since time.Time) (map[int64]int64, error) {
	split, err := s.ServerTrafficSplitSince(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(split))
	for k, v := range split {
		out[k] = v[0] + v[1]
	}
	return out, nil
}

const hourlyKept = 35 * 24 * time.Hour

// PruneUsage drops hourly rows older than 35 days, daily rows older than
// 400 days and fetch logs older than 90 days; v0.16 traffic tables keep
// node hours 35 days and everything else 400 days. Kept longer:
//   - the days of a subscriber's current quota period and the hours of its
//     first day (SubscriberPeriodUsage; 不重置 has no end);
//   - the last hours pulled from a server: the next pull reads them again and
//     UpsertUsage recomputes their whole day from the hourly rows.
func (s *Store) PruneUsage(ctx context.Context) error {
	n := now()
	h := n.Add(-hourlyKept).Unix()
	const (
		settled = ` AND hour < COALESCE((SELECT c.cursor/86400*86400 - 86400 FROM usage_cursor c WHERE c.relay_id = u.relay_id AND c.cursor > 0), hour + 1)`
		// UTC midnight of the day a subscriber's period starts
		firstDay = `CAST(strftime('%s', substr(x.period_start, 1, 10)) AS INTEGER)`
	)
	d := n.Add(-400 * 24 * time.Hour).Unix()
	for _, q := range append([]struct {
		sql string
		arg any
	}{
		{`DELETE FROM usage_hourly AS u WHERE hour < ?` + settled + ` AND NOT EXISTS (SELECT 1 FROM subscribers x
			WHERE x.id = u.subscriber_id AND u.hour >= ` + firstDay + ` AND u.hour < ` + firstDay + ` + 86400)`, h},
		{`DELETE FROM server_traffic_hourly AS u WHERE hour < ?` + settled, h},
		{`DELETE FROM usage_daily AS u WHERE day < ? AND NOT EXISTS (SELECT 1 FROM subscribers x
			WHERE x.id = u.subscriber_id AND u.day >= ` + firstDay + `)`, d},
		{`DELETE FROM server_traffic_daily WHERE day < ?`, d},
		{`DELETE FROM sub_fetch_log WHERE at < ?`, fmtTime(n.Add(-90 * 24 * time.Hour))},
		{`DELETE FROM ext_sub_usage WHERE day < ?`, n.Add(-30 * 24 * time.Hour).Unix()},
		{`DELETE FROM alerts WHERE resolved_at IS NOT NULL AND resolved_at < ?`, fmtTime(n.Add(-30 * 24 * time.Hour))},
		// quiet periods end within AlertQuietMax; until is RFC3339Nano, so
		// compare with a day of slack rather than to the second
		{`DELETE FROM alert_quiet WHERE until < ?`, fmtTime(n.Add(-24 * time.Hour))},
	}, pruneTrafficQueries(n)...) {
		if _, err := s.db.ExecContext(ctx, q.sql, q.arg); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// alerts
// ---------------------------------------------------------------------------

// RaiseAlert opens (or updates the message of) the open alert kind+ref.
// v0.36: no new alert is opened while kind+ref is quiet after the admin
// marked it handled (ResolveAlert), unless it is more severe now.
func (s *Store) RaiseAlert(ctx context.Context, kind, ref, level, msg string) error {
	n := now()
	t := fmtTime(n)
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE alerts SET level=?, message=?, updated_at=? WHERE kind=? AND ref=? AND resolved_at IS NULL`,
			level, msg, t, kind, ref)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c > 0 {
			return nil
		}
		if quiet, err := alertQuieted(ctx, tx, kind, ref, level, n); err != nil || quiet {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO alerts (kind, ref, level, message, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			kind, ref, level, msg, t, t)
		return err
	})
}

// ClearAlert resolves the open alert kind+ref (no-op when none).
func (s *Store) ClearAlert(ctx context.Context, kind, ref string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET resolved_at=? WHERE kind=? AND ref=? AND resolved_at IS NULL`, fmtTime(now()), kind, ref)
	return err
}

// ResolveAlert resolves alert id, marked handled by the admin, and keeps
// its kind+ref quiet for `quiet` (<= 0: AlertQuietDefault; capped at
// AlertQuietMax): the checks raise it again only after that, or sooner when
// it turns more severe. Returns the end of the quiet period.
func (s *Store) ResolveAlert(ctx context.Context, id int64, quiet time.Duration) (time.Time, error) {
	if quiet <= 0 {
		quiet = AlertQuietDefault
	}
	quiet = min(quiet, AlertQuietMax)
	n := now()
	until := n.Add(quiet)
	err := s.write(ctx, func(tx *sql.Tx) error {
		var kind, ref, level string
		err := tx.QueryRowContext(ctx, `SELECT kind, ref, level FROM alerts WHERE id=? AND resolved_at IS NULL`, id).Scan(&kind, &ref, &level)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: alert %d", ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE alerts SET resolved_at=? WHERE id=?`, fmtTime(n), id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO alert_quiet (kind, ref, level, until) VALUES (?,?,?,?)
			ON CONFLICT(kind, ref) DO UPDATE SET level=excluded.level, until=excluded.until`, kind, ref, level, fmtTime(until))
		return err
	})
	return until, err
}

// ListAlerts returns open alerts (and the last 100 resolved ones when all).
func (s *Store) ListAlerts(ctx context.Context, all bool) ([]model.Alert, error) {
	q := `SELECT id, kind, ref, level, message, created_at, updated_at, resolved_at FROM alerts WHERE resolved_at IS NULL ORDER BY id DESC`
	if all {
		q = `SELECT id, kind, ref, level, message, created_at, updated_at, resolved_at FROM alerts ORDER BY resolved_at IS NOT NULL, id DESC LIMIT 300`
	}
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Alert{}
	for rows.Next() {
		var a model.Alert
		var c, u string
		var r sql.NullString
		if err := rows.Scan(&a.ID, &a.Kind, &a.Ref, &a.Level, &a.Message, &c, &u, &r); err != nil {
			return nil, err
		}
		a.CreatedAt, a.UpdatedAt, a.ResolvedAt = parseTime(c), parseTime(u), nullTime(r)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// external subscriptions
// ---------------------------------------------------------------------------

const extCols = `e.id, e.name, e.url_sealed, e.url_hint, e.ua, e.interval_min, e.enabled, e.position, e.import_rules, e.apply_local,
	e.final_group, e.last_fetch_at, e.last_ok_at, e.last_error, e.last_result, e.userinfo, e.created_at, e.updated_at,
	e.fetch_server_id, e.nodes_relay_id,
	(SELECT COUNT(*) FROM nodes n WHERE n.ext_sub_id = e.id),
	(SELECT COUNT(*) FROM ext_sub_rules r WHERE r.ext_id = e.id AND r.match IS NOT NULL),
	(SELECT COUNT(*) FROM ext_sub_rules r WHERE r.ext_id = e.id AND r.warning != '')`

func scanExt(sc interface{ Scan(...any) error }) (model.ExternalSub, error) {
	var (
		e             model.ExternalSub
		en, ir, al    int
		lf, lo        sql.NullString
		res, ui, c, u string
		fs, nr        sql.NullInt64
	)
	if err := sc.Scan(&e.ID, &e.Name, &e.URLSealed, &e.URLHint, &e.UA, &e.IntervalMin, &en, &e.Position, &ir, &al,
		&e.FinalGroup, &lf, &lo, &e.LastError, &res, &ui, &c, &u, &fs, &nr, &e.NodeCount, &e.RuleCount, &e.WarnCount); err != nil {
		return e, err
	}
	if fs.Valid {
		e.FetchServerID = &fs.Int64
	}
	if nr.Valid {
		e.NodesRelayID = &nr.Int64
	}
	e.Enabled, e.ImportRules, e.ApplyLocal = en != 0, ir != 0, al != 0
	e.LastFetchAt, e.LastOKAt = nullTime(lf), nullTime(lo)
	e.LastResult = json.RawMessage(res)
	if ui != "" {
		var x model.SubUserinfo
		if json.Unmarshal([]byte(ui), &x) == nil {
			e.Userinfo = &x
		}
	}
	e.CreatedAt, e.UpdatedAt = parseTime(c), parseTime(u)
	return e, nil
}

// ListExternalSubs returns every external subscription in priority order.
func (s *Store) ListExternalSubs(ctx context.Context) ([]model.ExternalSub, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+extCols+` FROM external_subs e ORDER BY e.position, e.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ExternalSub{}
	for rows.Next() {
		e, err := scanExt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetExternalSub returns one external subscription.
func (s *Store) GetExternalSub(ctx context.Context, id int64) (model.ExternalSub, error) {
	e, err := scanExt(s.db.QueryRowContext(ctx, `SELECT `+extCols+` FROM external_subs e WHERE e.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, fmt.Errorf("%w: external subscription %d", ErrNotFound, id)
	}
	return e, err
}

// SaveExternalSub creates (ID 0, URLSealed required) or updates the
// editable fields (URLSealed replaced when non-nil).
func (s *Store) SaveExternalSub(ctx context.Context, e model.ExternalSub) (model.ExternalSub, error) {
	defer s.ext.invalidate()
	err := s.write(ctx, func(tx *sql.Tx) error {
		t := fmtTime(now())
		if e.ID == 0 {
			var pos int
			_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM external_subs`).Scan(&pos)
			res, err := tx.ExecContext(ctx, `INSERT INTO external_subs (name, url_sealed, url_hint, ua, interval_min, enabled, position, import_rules, apply_local,
				fetch_server_id, nodes_relay_id, created_at, updated_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.Name, e.URLSealed, e.URLHint, e.UA, e.IntervalMin, b2i(e.Enabled), pos, b2i(e.ImportRules), b2i(e.ApplyLocal),
				relayArg(e.FetchServerID), relayArg(e.NodesRelayID), t, t)
			if err != nil {
				return mapUniqueName(err, "外部订阅", e.Name)
			}
			e.ID, _ = res.LastInsertId()
			return nil
		}
		var prevRelay sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT nodes_relay_id FROM external_subs WHERE id=?`, e.ID).Scan(&prevRelay); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: external subscription %d", ErrNotFound, e.ID)
			}
			return err
		}
		q := `UPDATE external_subs SET name=?, ua=?, interval_min=?, enabled=?, import_rules=?, apply_local=?, fetch_server_id=?, nodes_relay_id=?, updated_at=?`
		args := []any{e.Name, e.UA, e.IntervalMin, b2i(e.Enabled), b2i(e.ImportRules), b2i(e.ApplyLocal), relayArg(e.FetchServerID), relayArg(e.NodesRelayID), t}
		if e.URLSealed != nil {
			q += `, url_sealed=?, url_hint=?`
			args = append(args, e.URLSealed, e.URLHint)
		}
		q += ` WHERE id=?`
		args = append(args, e.ID)
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return mapUniqueName(err, "外部订阅", e.Name)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: external subscription %d", ErrNotFound, e.ID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET source=? WHERE ext_sub_id=?`, e.Name, e.ID); err != nil {
			return err
		}
		// 节点经由中转机 changed: all its nodes follow (a new path makes the
		// old delay result meaningless)
		if prevRelay.Valid != (e.NodesRelayID != nil) || (prevRelay.Valid && prevRelay.Int64 != *e.NodesRelayID) {
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET relay_id=?1,
				latency_ms=CASE WHEN relay_id IS ?1 THEN latency_ms ELSE NULL END,
				latency_at=CASE WHEN relay_id IS ?1 THEN latency_at ELSE NULL END
				WHERE ext_sub_id=?2`, relayArg(e.NodesRelayID), e.ID); err != nil {
				return mapRelayFK(err, e.NodesRelayID)
			}
		}
		return nil
	})
	if err != nil {
		return e, err
	}
	return s.GetExternalSub(ctx, e.ID)
}

// SetExternalOrder sets the priority order (ids first to last).
func (s *Store) SetExternalOrder(ctx context.Context, ids []int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE external_subs SET position=? WHERE id=?`, i, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteExternalSub deletes an external subscription: its unreferenced
// nodes are deleted, referenced ones become ordinary nodes. It returns the
// names of the kept nodes.
func (s *Store) DeleteExternalSub(ctx context.Context, id int64) ([]string, error) {
	defer s.ext.invalidate()
	var kept []string
	err := s.write(ctx, func(tx *sql.Tx) error {
		ids, err := extNodeIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		var del []int64
		for _, nid := range ids {
			refs, err := nodeRefParts(ctx, tx, nid)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				var name string
				_ = tx.QueryRowContext(ctx, `SELECT name FROM nodes WHERE id=?`, nid).Scan(&name)
				kept = append(kept, name)
				if _, err := tx.ExecContext(ctx, `UPDATE nodes SET ext_sub_id=NULL, ext_key='', ext_name='', ext_removed=0 WHERE id=?`, nid); err != nil {
					return err
				}
				continue
			}
			del = append(del, nid)
		}
		if err := deleteNodesTx(ctx, tx, del); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM external_subs WHERE id=?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: external subscription %d", ErrNotFound, id)
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM ext_sub_usage WHERE ext_id=?`, id); err != nil {
			return err
		}
		return dropAlertQuiet(ctx, tx, "ext:"+strconv.FormatInt(id, 10))
	})
	return kept, err
}

func extNodeIDs(ctx context.Context, tx *sql.Tx, id int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM nodes WHERE ext_sub_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var x int64
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RecordExtFailure records a failed refresh (nodes and rules unchanged).
func (s *Store) RecordExtFailure(ctx context.Context, id int64, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE external_subs SET last_fetch_at=?, last_error=? WHERE id=?`, fmtTime(now()), msg, id)
	return err
}

// ApplyExtRefresh stores a successful refresh in one transaction: nodes are
// matched by key (updated / added; vanished ones deleted, or disabled and
// marked when still referenced), rules / providers replaced, groups merged
// (user-set targets kept).
func (s *Store) ApplyExtRefresh(ctx context.Context, id int64, r model.ExtRefresh) (model.ExtRefreshResult, error) {
	defer s.ext.invalidate()
	var out model.ExtRefreshResult
	err := s.write(ctx, func(tx *sql.Tx) error {
		var name string
		var nodesRelay sql.NullInt64 // new nodes take 节点经由中转机
		if err := tx.QueryRowContext(ctx, `SELECT name, nodes_relay_id FROM external_subs WHERE id=?`, id).Scan(&name, &nodesRelay); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: external subscription %d", ErrNotFound, id)
			}
			return err
		}
		type cur struct {
			id             int64
			name, extName  string
			outbound, link string
			removed        bool
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, ext_key, name, ext_name, outbound, share_link, ext_removed FROM nodes WHERE ext_sub_id=?`, id)
		if err != nil {
			return err
		}
		have := map[string]cur{}
		for rows.Next() {
			var c cur
			var k string
			var rm int
			if err := rows.Scan(&c.id, &k, &c.name, &c.extName, &c.outbound, &c.link, &rm); err != nil {
				rows.Close()
				return err
			}
			c.removed = rm != 0
			have[k] = c
		}
		rows.Close()
		t := fmtTime(now())
		seen := map[string]bool{}
		for _, n := range r.Nodes {
			if seen[n.Key] {
				continue
			}
			seen[n.Key] = true
			node := model.Node{Name: n.Name, Source: name, Outbound: n.Outbound, ShareLink: n.ShareLink, Enabled: true}
			if err := validateOutbound(&node); err != nil {
				out.Warnings++
				continue
			}
			if c, ok := have[n.Key]; ok {
				newName := c.name
				if c.name == c.extName { // not renamed by the user
					newName = n.Name
				}
				if c.outbound != string(node.Outbound) || c.link != n.ShareLink || newName != c.name || c.removed {
					out.Updated++
				}
				q := `UPDATE nodes SET name=?, ext_name=?, source=?, protocol=?, server=?, port=?, transport=?, security=?, outbound=?, share_link=?, ext_removed=0, updated_at=?`
				if c.removed {
					q += `, enabled=1`
				}
				if _, err := tx.ExecContext(ctx, q+` WHERE id=?`, newName, n.Name, name, node.Protocol, node.Server, node.Port, node.Transport,
					node.Security, string(node.Outbound), n.ShareLink, t, c.id); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO nodes (name, source, protocol, server, port, transport, security, outbound, share_link,
				enabled, created_at, updated_at, ext_sub_id, ext_key, ext_name, relay_id) VALUES (?,?,?,?,?,?,?,?,?,1,?,?,?,?,?,?)`,
				n.Name, name, node.Protocol, node.Server, node.Port, node.Transport, node.Security, string(node.Outbound), n.ShareLink,
				t, t, id, n.Key, n.Name, nodesRelay); err != nil {
				if nodesRelay.Valid {
					return mapRelayFK(err, &nodesRelay.Int64)
				}
				return err
			}
			out.Added++
		}
		var del []int64
		for k, c := range have {
			if seen[k] {
				continue
			}
			refs, err := nodeRefParts(ctx, tx, c.id)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				if !c.removed {
					if _, err := tx.ExecContext(ctx, `UPDATE nodes SET enabled=0, ext_removed=1, updated_at=? WHERE id=?`, t, c.id); err != nil {
						return err
					}
				}
				out.Disabled++
				continue
			}
			del = append(del, c.id)
		}
		sort.Slice(del, func(i, j int) bool { return del[i] < del[j] })
		if err := deleteNodesTx(ctx, tx, del); err != nil {
			return err
		}
		out.Removed = len(del)
		// rules
		if _, err := tx.ExecContext(ctx, `DELETE FROM ext_sub_rules WHERE ext_id=?`, id); err != nil {
			return err
		}
		for i, ru := range r.Rules {
			var m any
			if ru.Match != nil {
				b, _ := json.Marshal(ru.Match)
				m = string(b)
				out.Rules++
			}
			if ru.Warning != "" {
				out.Warnings++
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO ext_sub_rules (ext_id, position, raw, match, group_name, warning) VALUES (?,?,?,?,?,?)`,
				id, i, ru.Raw, m, ru.Group, ru.Warning); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ext_sub_providers WHERE ext_id=?`, id); err != nil {
			return err
		}
		for _, p := range r.Providers {
			b, _ := json.Marshal(p)
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO ext_sub_providers (ext_id, name, def) VALUES (?,?,?)`, id, p.Name, string(b)); err != nil {
				return err
			}
		}
		// groups: keep user-set targets, refresh automatic ones, drop vanished
		old := map[string]model.ExtGroup{}
		grows, err := tx.QueryContext(ctx, `SELECT name, target, auto FROM ext_sub_groups WHERE ext_id=?`, id)
		if err != nil {
			return err
		}
		for grows.Next() {
			var g model.ExtGroup
			var a int
			if err := grows.Scan(&g.Name, &g.Target, &a); err != nil {
				grows.Close()
				return err
			}
			g.Auto = a != 0
			old[g.Name] = g
		}
		grows.Close()
		if _, err := tx.ExecContext(ctx, `DELETE FROM ext_sub_groups WHERE ext_id=?`, id); err != nil {
			return err
		}
		for _, g := range r.Groups {
			guess := g.Target
			if o, ok := old[g.Name]; ok && !o.Auto {
				g.Target, g.Auto = o.Target, false
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO ext_sub_groups (ext_id, name, target, auto, hint, guess) VALUES (?,?,?,?,?,?)`,
				id, g.Name, g.Target, b2i(g.Auto), g.Hint, guess); err != nil {
				return err
			}
		}
		res, _ := json.Marshal(out)
		ui := ""
		if r.Userinfo != nil {
			b, _ := json.Marshal(r.Userinfo)
			ui = string(b)
			d := dayOf(now().Unix())
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO ext_sub_usage (ext_id, day, upload, download, total, expire) VALUES (?,?,?,?,?,?)`,
				id, d, r.Userinfo.Upload, r.Userinfo.Download, r.Userinfo.Total, r.Userinfo.Expire); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE external_subs SET last_fetch_at=?, last_ok_at=?, last_error='', last_result=?, userinfo=?, final_group=? WHERE id=?`,
			t, t, string(res), ui, r.FinalGroup, id)
		return err
	})
	return out, err
}

// ExtRules returns the stored rules of an external subscription.
func (s *Store) ExtRules(ctx context.Context, id int64) ([]model.ExtRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, position, raw, match, group_name, warning FROM ext_sub_rules WHERE ext_id=? ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ExtRule{}
	for rows.Next() {
		var r model.ExtRule
		var m sql.NullString
		if err := rows.Scan(&r.ID, &r.Position, &r.Raw, &m, &r.Group, &r.Warning); err != nil {
			return nil, err
		}
		if m.Valid {
			var x model.RuleMatch
			if json.Unmarshal([]byte(m.String), &x) == nil {
				r.Match = &x
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExtGroups returns the group mapping of an external subscription.
func (s *Store) ExtGroups(ctx context.Context, id int64) ([]model.ExtGroup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, target, auto, hint FROM ext_sub_groups WHERE ext_id=? ORDER BY name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ExtGroup{}
	for rows.Next() {
		var g model.ExtGroup
		var a int
		if err := rows.Scan(&g.Name, &g.Target, &a, &g.Hint); err != nil {
			return nil, err
		}
		g.Auto = a != 0
		out = append(out, g)
	}
	return out, rows.Err()
}

// SetExtGroupTargets sets user targets (name → target; "" = back to auto,
// restoring the stored automatic guess right away).
func (s *Store) SetExtGroupTargets(ctx context.Context, id int64, targets map[string]string) error {
	defer s.ext.invalidate()
	return s.write(ctx, func(tx *sql.Tx) error {
		for n, t := range targets {
			if t == "" {
				// guess is empty only for groups set manually before it was
				// stored; keep their target until the next refresh re-guesses.
				if _, err := tx.ExecContext(ctx, `UPDATE ext_sub_groups SET auto=1, target=CASE WHEN guess<>'' THEN guess ELSE target END
					WHERE ext_id=? AND name=?`, id, n); err != nil {
					return err
				}
				continue
			}
			res, err := tx.ExecContext(ctx, `UPDATE ext_sub_groups SET target=?, auto=0 WHERE ext_id=? AND name=?`, t, id, n)
			if err != nil {
				return err
			}
			if c, _ := res.RowsAffected(); c == 0 {
				return fmt.Errorf("%w: group %q", ErrNotFound, n)
			}
		}
		return nil
	})
}

// ExtProviders returns the rule providers of an external subscription.
func (s *Store) ExtProviders(ctx context.Context, id int64) ([]model.ExtRuleProvider, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT def FROM ext_sub_providers WHERE ext_id=? ORDER BY name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ExtRuleProvider{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		var p model.ExtRuleProvider
		if json.Unmarshal([]byte(d), &p) == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// ExtUsageHistory returns the daily provider usage snapshots of id.
func (s *Store) ExtUsageHistory(ctx context.Context, id int64) ([]model.SubUserinfo, []time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, upload, download, total, expire FROM ext_sub_usage WHERE ext_id=? ORDER BY day`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []model.SubUserinfo
	var days []time.Time
	for rows.Next() {
		var d int64
		var u model.SubUserinfo
		if err := rows.Scan(&d, &u.Upload, &u.Download, &u.Total, &u.Expire); err != nil {
			return nil, nil, err
		}
		out = append(out, u)
		days = append(days, time.Unix(d, 0).UTC())
	}
	return out, days, rows.Err()
}

// SubscriberSeries returns subscriber id's buckets in [from, to) per server.
func (s *Store) SubscriberSeries(ctx context.Context, id int64, from, to time.Time, step int64) ([]model.UsagePoint, error) {
	table, col := "usage_hourly", "hour"
	if step >= 86400 {
		table, col = "usage_daily", "day"
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT %[1]s, relay_id, up, down, conns, peak_ips FROM %[2]s
		WHERE subscriber_id=? AND %[1]s >= ? AND %[1]s < ? ORDER BY %[1]s, relay_id`, col, table), id, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.UsagePoint{}
	for rows.Next() {
		var p model.UsagePoint
		var at int64
		if err := rows.Scan(&at, &p.Key, &p.Up, &p.Down, &p.Conns, &p.IPs); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}
