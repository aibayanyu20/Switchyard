package store

// Relays (中转机, v0.7): table relays (migration 5) and nodes.relay_id.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"switchyard/internal/model"
)

const (
	kvInstanceID  = "instance_id"
	kvClashSecret = "clash_secret"
)

const relayCols = `id, name, host, ssh_port, ssh_user, auth_type, credentials, host_key_fp, server_address,
	protocol, method, listen_port, psk, status, status_message, arch, os, singbox_version,
	deployed_at, last_check_at, last_delay_ms, enabled, created_at, updated_at,
	role_relay, inbounds, inbound_secrets, via_relay_id, firewall_auto, exit_allow_private, deployed_hash, info, exit_dns`

// relayArg converts an optional relay id into a SQL argument (nil = NULL).
func relayArg(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// mapRelayFK turns a foreign-key failure on nodes.relay_id into ErrNotFound.
func mapRelayFK(err error, id *int64) error {
	if err == nil {
		return nil
	}
	if id != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return fmt.Errorf("%w: 中转机 %d", ErrNotFound, *id)
	}
	return err
}

func optTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func scanRelay(sc interface{ Scan(...any) error }) (model.Relay, error) {
	var (
		r                  model.Relay
		auth, status       string
		creds              []byte
		deployed, checked  sql.NullString
		delay              sql.NullInt64
		enabled            int
		createdAt, updated string
		roleRelay, fwAuto  int
		allowPriv          int
		inbounds           string
		secrets            []byte
		via                sql.NullInt64
		info               string
	)
	if err := sc.Scan(&r.ID, &r.Name, &r.Host, &r.SSHPort, &r.SSHUser, &auth, &creds, &r.HostKeyFingerprint,
		&r.ServerAddress, &r.Protocol, &r.Method, &r.ListenPort, &r.Key, &status, &r.StatusMessage, &r.Arch,
		&r.OS, &r.SingBoxVersion, &deployed, &checked, &delay, &enabled, &createdAt, &updated,
		&roleRelay, &inbounds, &secrets, &via, &fwAuto, &allowPriv, &r.DeployedHash, &info, &r.ExitDNS); err != nil {
		return r, err
	}
	if info != "" {
		_ = json.Unmarshal([]byte(info), &r.Info) // bookkeeping only: never fail a read over it
	}
	r.RoleRelay, r.FirewallAuto, r.ExitAllowPrivate = roleRelay != 0, fwAuto != 0, allowPriv != 0
	r.Inbounds = []model.InboundSpec{}
	if inbounds != "" {
		if err := json.Unmarshal([]byte(inbounds), &r.Inbounds); err != nil {
			return r, fmt.Errorf("relay %d: inbounds: %w", r.ID, err)
		}
	}
	if len(secrets) > 0 {
		r.InboundSecrets = secrets
	}
	if via.Valid {
		v := via.Int64
		r.ViaRelayID = &v
	}
	r.AuthType = model.RelayAuthType(auth)
	r.Status = model.RelayStatus(status)
	if len(creds) > 0 {
		r.Credentials = creds
	}
	r.HasCredentials = len(r.Credentials) > 0
	r.HasKey = r.Key != ""
	if deployed.Valid && deployed.String != "" {
		t := parseTime(deployed.String)
		r.DeployedAt = &t
	}
	if checked.Valid && checked.String != "" {
		t := parseTime(checked.String)
		r.LastCheckAt = &t
	}
	if delay.Valid {
		v := int(delay.Int64)
		r.LastDelayMs = &v
	}
	r.Enabled = enabled != 0
	r.CreatedAt = parseTime(createdAt)
	r.UpdatedAt = parseTime(updated)
	return r, nil
}

func mapRelayUnique(err error, name string) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("%w: 名称「%s」已被其他中转机使用", ErrConflict, name)
	}
	return err
}

func (s *Store) listRelays(ctx context.Context) ([]model.Relay, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+relayCols+` FROM relays ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Relay{}
	for rows.Next() {
		r, err := scanRelay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func getRelayQ(ctx context.Context, q queryer, id int64) (model.Relay, error) {
	r, err := scanRelay(q.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relays WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, fmt.Errorf("%w: 中转机 %d", ErrNotFound, id)
	}
	return r, err
}

func (s *Store) getRelay(ctx context.Context, id int64) (model.Relay, error) {
	return getRelayQ(ctx, s.db, id)
}

func (s *Store) createRelay(ctx context.Context, r model.Relay) (model.Relay, error) {
	if r.Protocol == "" {
		r.Protocol = model.RelayProtocolSS2022
	}
	if r.Method == "" {
		r.Method = model.RelaySS2022Method
	}
	if r.Status == "" {
		r.Status = model.RelayNew
	}
	if !r.RoleRelay && len(r.Inbounds) == 0 {
		r.RoleRelay = true // a record without exit inbounds is a relay (pre-v0.9 callers)
	}
	var result model.Relay
	err := s.write(ctx, func(tx *sql.Tx) error {
		t := fmtTime(now())
		var creds any
		if len(r.Credentials) > 0 {
			creds = r.Credentials
		}
		var delay any
		if r.LastDelayMs != nil {
			delay = *r.LastDelayMs
		}
		inb, err := inboundsJSON(r.Inbounds)
		if err != nil {
			return err
		}
		if err := checkDuplicateHost(ctx, tx, r.Host, r.SSHPort, 0); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO relays (name, host, ssh_port, ssh_user, auth_type, credentials,
			host_key_fp, server_address, protocol, method, listen_port, psk, status, status_message, arch, os,
			singbox_version, deployed_at, last_check_at, last_delay_ms, enabled, created_at, updated_at,
			role_relay, inbounds, inbound_secrets, via_relay_id, firewall_auto, exit_allow_private, deployed_hash, info, exit_dns)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.Name, r.Host, r.SSHPort, r.SSHUser, string(r.AuthType), creds, r.HostKeyFingerprint, r.ServerAddress,
			r.Protocol, r.Method, r.ListenPort, r.Key, string(r.Status), r.StatusMessage, r.Arch, r.OS,
			r.SingBoxVersion, optTime(r.DeployedAt), optTime(r.LastCheckAt), delay, b2i(r.Enabled), t, t,
			b2i(r.RoleRelay), inb, blobArg(r.InboundSecrets), relayArg(r.ViaRelayID), b2i(r.FirewallAuto),
			b2i(r.ExitAllowPrivate), r.DeployedHash, infoJSON(r.Info), r.ExitDNS)
		if err != nil {
			return mapRelayFK(mapRelayUnique(err, r.Name), r.ViaRelayID)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		result, err = getRelayQ(ctx, tx, id)
		return err
	})
	return result, err
}

func (s *Store) updateRelay(ctx context.Context, r model.Relay) (model.Relay, error) {
	var result model.Relay
	err := s.write(ctx, func(tx *sql.Tx) error {
		var creds any
		if len(r.Credentials) > 0 {
			creds = r.Credentials
		}
		// Only guard host uniqueness when the SSH endpoint actually changes:
		// pre-v0.9 databases may already hold rows sharing host:ssh_port, and
		// those must stay editable (rename / enable / credential saves).
		var oldHost string
		var oldPort int
		if err := tx.QueryRowContext(ctx, `SELECT host, ssh_port FROM relays WHERE id=?`, r.ID).Scan(&oldHost, &oldPort); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: 中转机 %d", ErrNotFound, r.ID)
		} else if err != nil {
			return err
		}
		if !strings.EqualFold(oldHost, r.Host) || oldPort != r.SSHPort {
			if err := checkDuplicateHost(ctx, tx, r.Host, r.SSHPort, r.ID); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE relays SET name=?, host=?, ssh_port=?, ssh_user=?, auth_type=?,
			credentials=?, host_key_fp=?, server_address=?, enabled=?, updated_at=? WHERE id=?`,
			r.Name, r.Host, r.SSHPort, r.SSHUser, string(r.AuthType), creds, r.HostKeyFingerprint,
			r.ServerAddress, b2i(r.Enabled), fmtTime(now()), r.ID)
		if err != nil {
			return mapRelayUnique(err, r.Name)
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: 中转机 %d", ErrNotFound, r.ID)
		}
		result, err = getRelayQ(ctx, tx, r.ID)
		return err
	})
	return result, err
}

func infoJSON(i model.ServerInfo) string {
	b, _ := json.Marshal(i)
	return string(b)
}

// SetServerInfo replaces a server's bookkeeping (v0.11). It does not touch
// updated_at's meaning for deploys.
func (s *Store) SetServerInfo(ctx context.Context, id int64, info model.ServerInfo) (model.Relay, error) {
	var result model.Relay
	err := s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE relays SET info=? WHERE id=?`, infoJSON(info), id)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: 服务器 %d", ErrNotFound, id)
		}
		result, err = getRelayQ(ctx, tx, id)
		return err
	})
	return result, err
}

func (s *Store) setRelayDeploy(ctx context.Context, id int64, d RelayDeployState) error {
	sets := []string{"status=?", "status_message=?"}
	args := []any{string(d.Status), d.Message}
	if d.Arch != nil {
		sets, args = append(sets, "arch=?"), append(args, *d.Arch)
	}
	if d.OS != nil {
		sets, args = append(sets, "os=?"), append(args, *d.OS)
	}
	if d.SingBoxVersion != nil {
		sets, args = append(sets, "singbox_version=?"), append(args, *d.SingBoxVersion)
	}
	if d.ListenPort != nil {
		sets, args = append(sets, "listen_port=?"), append(args, *d.ListenPort)
	}
	if d.DeployedAt != nil {
		sets, args = append(sets, "deployed_at=?"), append(args, optTime(*d.DeployedAt))
	}
	sets, args = append(sets, "updated_at=?"), append(args, fmtTime(now()))
	args = append(args, id)
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE relays SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: 中转机 %d", ErrNotFound, id)
		}
		return nil
	})
}

func (s *Store) setRelayCheck(ctx context.Context, id int64, ms int, at time.Time, status model.RelayStatus, msg string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		// The status only flips between ready and unreachable on a deployed
		// relay: a check that overlaps a deploy/uninstall job must never
		// overwrite the status that job wrote (deploying/new/failed).
		res, err := tx.ExecContext(ctx, `UPDATE relays SET last_delay_ms=?, last_check_at=?,
			status = CASE WHEN status IN ('ready','unreachable') AND deployed_at IS NOT NULL AND ? IN ('ready','unreachable') THEN ? ELSE status END,
			status_message = CASE WHEN status IN ('ready','unreachable') AND deployed_at IS NOT NULL AND ? IN ('ready','unreachable') THEN ? ELSE status_message END
			WHERE id=?`,
			ms, fmtTime(at), string(status), string(status), string(status), msg, id)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return fmt.Errorf("%w: 中转机 %d", ErrNotFound, id)
		}
		return nil
	})
}

func (s *Store) resetInterruptedRelays(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE relays SET status=?, status_message=?, updated_at=? WHERE status=?`,
			string(model.RelayFailed), "部署被中断（面板重启），请重新部署", fmtTime(now()), string(model.RelayDeploying))
		return err
	})
}

// relayRefParts lists everything (other than nodes.relay_id) that refers to
// relay:id, in the nodeRefMessage style.
func relayRefParts(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	var parts []string
	rows, err := tx.QueryContext(ctx, `SELECT name, default_outbound FROM devices WHERE default_outbound LIKE 'relay:%'
		UNION ALL SELECT d.name, r.outbound FROM devices d JOIN rules r ON r.device_id = d.id WHERE r.outbound LIKE 'relay:%'`)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var names []string
	for rows.Next() {
		var nm, out string
		if err := rows.Scan(&nm, &out); err != nil {
			rows.Close()
			return nil, err
		}
		if refersToRelay(out, id) && !seen[nm] {
			seen[nm] = true
			names = append(names, nm)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(names)
	if len(names) > 0 {
		parts = append(parts, "设备 "+strings.Join(names, ", "))
	}
	nrows, err := tx.QueryContext(ctx, `SELECT n.id, n.name, r.outbound FROM nodes n
		JOIN node_rules r ON r.node_id = n.id WHERE r.outbound LIKE 'relay:%' ORDER BY n.id`)
	if err != nil {
		return nil, err
	}
	seenNode := map[int64]bool{}
	for nrows.Next() {
		var nid int64
		var nm, out string
		if err := nrows.Scan(&nid, &nm, &out); err != nil {
			nrows.Close()
			return nil, err
		}
		if refersToRelay(out, id) && !seenNode[nid] {
			seenNode[nid] = true
			parts = append(parts, "「节点 "+nm+" 的规则」")
		}
	}
	nrows.Close()
	if err := nrows.Err(); err != nil {
		return nil, err
	}
	grows, err := tx.QueryContext(ctx, `SELECT outbound FROM global_rules WHERE outbound LIKE 'relay:%'`)
	if err != nil {
		return nil, err
	}
	inGlobal := false
	for grows.Next() {
		var out string
		if err := grows.Scan(&out); err != nil {
			grows.Close()
			return nil, err
		}
		inGlobal = inGlobal || refersToRelay(out, id)
	}
	grows.Close()
	if err := grows.Err(); err != nil {
		return nil, err
	}
	if inGlobal {
		parts = append(parts, "「全局规则」")
	}
	vrows, err := tx.QueryContext(ctx, `SELECT name FROM relays WHERE via_relay_id=? AND id<>? ORDER BY id`, id, id)
	if err != nil {
		return nil, err
	}
	for vrows.Next() {
		var nm string
		if err := vrows.Scan(&nm); err != nil {
			vrows.Close()
			return nil, err
		}
		parts = append(parts, "「服务器 "+nm+" 的中转入口」")
	}
	vrows.Close()
	if err := vrows.Err(); err != nil {
		return nil, err
	}
	erows, err := tx.QueryContext(ctx, `SELECT name, fetch_server_id IS ?1, nodes_relay_id IS ?1 FROM external_subs
		WHERE fetch_server_id=?1 OR nodes_relay_id=?1 ORDER BY position, id`, id)
	if err != nil {
		return nil, err
	}
	for erows.Next() {
		var nm string
		var fetch, nodes bool
		if err := erows.Scan(&nm, &fetch, &nodes); err != nil {
			erows.Close()
			return nil, err
		}
		parts = append(parts, extSubRefPart(nm, fetch, nodes))
	}
	erows.Close()
	if err := erows.Err(); err != nil {
		return nil, err
	}
	st, err := getSettingsQ(ctx, tx)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(st.RuleSetDownloadRefs(), func(r model.OutboundRef) bool { return refersToRelay(string(r), id) }) {
		parts = append(parts, "设置「规则集下载出口」")
	}
	if refersToRelay(string(st.Gateway.UnknownOutbound), id) {
		parts = append(parts, "旁路由设置「未知设备默认出口」")
	}
	return parts, nil
}

// extSubRefPart names how external subscription name uses a server
// (下载订阅经由 / 节点经由中转机), in the relayRefParts style.
func extSubRefPart(name string, fetch, nodes bool) string {
	var how []string
	if fetch {
		how = append(how, "下载订阅经由")
	}
	if nodes {
		how = append(how, "节点经由中转机")
	}
	return "「外部订阅 " + name + " 的" + strings.Join(how, "和") + "」"
}

func (s *Store) deleteRelay(ctx context.Context, id int64, detach bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := getRelayQ(ctx, tx, id); err != nil {
			return err
		}
		parts, err := relayRefParts(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(parts) > 0 {
			return fmt.Errorf("%w: 中转机 %d 仍被引用：%s", ErrConflict, id, strings.Join(parts, "、"))
		}
		// Generated nodes (v0.9) go with their server, unless referenced.
		grefs, gids, err := generatedRefs(ctx, tx, id, nil)
		if err != nil {
			return err
		}
		if len(grefs) > 0 {
			return &InboundInUseError{Refs: grefs}
		}
		if err := deleteNodesTx(ctx, tx, gids); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT name FROM nodes WHERE relay_id=? ORDER BY id`, id)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var nm string
			if err := rows.Scan(&nm); err != nil {
				rows.Close()
				return err
			}
			names = append(names, nm)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(names) > 0 {
			if !detach {
				return fmt.Errorf("%w: 仍有 %d 个节点经由此中转机：%s", ErrConflict, len(names), strings.Join(names, ", "))
			}
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET relay_id=NULL WHERE relay_id=?`, id); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM relays WHERE id=?`, id); err != nil {
			return err
		}
		// v0.11: its open alerts (server_expiring, server_quota, agent_stale,
		// cert_expiring "server:N/<key>") can never clear on their own now
		ref := fmt.Sprintf("server:%d", id)
		_, err = tx.ExecContext(ctx, `UPDATE alerts SET resolved_at=? WHERE (ref=? OR ref LIKE ?) AND resolved_at IS NULL`,
			fmtTime(now()), ref, ref+"/%")
		return err
	})
}

func (s *Store) setNodesRelay(ctx context.Context, ids []int64, relayID *int64) ([]int64, error) {
	done := []int64{}
	err := s.write(ctx, func(tx *sql.Tx) error {
		if relayID != nil {
			if _, err := getRelayQ(ctx, tx, *relayID); err != nil {
				return err
			}
		}
		for _, id := range ids {
			res, err := tx.ExecContext(ctx, `UPDATE nodes SET relay_id=?1,
				latency_ms=CASE WHEN relay_id IS ?1 THEN latency_ms ELSE NULL END,
				latency_at=CASE WHEN relay_id IS ?1 THEN latency_at ELSE NULL END
				WHERE id=?2 AND server_id IS NULL`, relayArg(relayID), id) // a new path makes the old delay result meaningless
			if err != nil {
				return err
			}
			if c, _ := res.RowsAffected(); c > 0 {
				done = append(done, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return done, nil
}

func (s *Store) instanceID(ctx context.Context) (string, error) {
	return s.kvGetOrCreate(ctx, kvInstanceID, 8)
}

// kvGetOrCreate returns the kv value of key, generating n random bytes
// (hex) the first time.
func (s *Store) kvGetOrCreate(ctx context.Context, key string, n int) (string, error) {
	var id string
	err := s.write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, key).Scan(&id)
		if err == nil && id != "" {
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		id = hex.EncodeToString(b)
		_, err = tx.ExecContext(ctx, `INSERT INTO kv(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, id)
		return err
	})
	return id, err
}
