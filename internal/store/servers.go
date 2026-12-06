package store

// 我的服务器 (v0.9): the exit-inbound part of a relays row and the nodes it
// generates (nodes.server_id / server_inbound / wrapper, migration 6).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"switchyard/internal/model"
)

// ServerExistsError is returned (wrapping ErrConflict) when another record
// already uses the same SSH host and port.
type ServerExistsError struct {
	ID   int64
	Name string
}

func (e *ServerExistsError) Error() string {
	return fmt.Sprintf("%s: 这台服务器已经添加过了（%s），请在它的设置里添加协议或打开「中转」", ErrConflict.Error(), e.Name)
}

func (e *ServerExistsError) Unwrap() error { return ErrConflict }

// InboundInUseError (wrapping ErrConflict) lists the references to generated
// nodes that block removing them.
type InboundInUseError struct {
	Refs []string
}

func (e *InboundInUseError) Error() string {
	return ErrConflict.Error() + ": " + strings.Join(e.Refs, "；")
}

func (e *InboundInUseError) Unwrap() error { return ErrConflict }

func inboundsJSON(in []model.InboundSpec) (string, error) {
	if in == nil {
		in = []model.InboundSpec{}
	}
	b, err := json.Marshal(in)
	return string(b), err
}

func blobArg(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func checkDuplicateHost(ctx context.Context, tx *sql.Tx, host string, sshPort int, self int64) error {
	var id int64
	var name string
	err := tx.QueryRowContext(ctx, `SELECT id, name FROM relays WHERE lower(host)=lower(?) AND ssh_port=? AND id<>? LIMIT 1`,
		host, sshPort, self).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &ServerExistsError{ID: id, Name: name}
}

// ServerConfig is the desired-state part of a server (SetServerConfig).
type ServerConfig struct {
	RoleRelay        bool
	Inbounds         []model.InboundSpec
	ViaRelayID       *int64
	FirewallAuto     bool
	ExitAllowPrivate bool
	ExitDNS          string
	NATPorts         []model.NATPort
	// PortRange: nil = keep.
	PortRange *string
	// KeepDirect (保留直连节点): nil = keep.
	KeepDirect *bool
	// ViaExtraIDs (额外中转): nil = keep (the deploy and the Trojan
	// takeover never touch them); otherwise the new list.
	ViaExtraIDs *[]int64
	// Secrets: nil = keep; otherwise the new sealed blob (empty slice = clear).
	Secrets []byte
	// ListenPort: nil = keep.
	ListenPort *int
}

func (s *Store) setServerConfig(ctx context.Context, id int64, c ServerConfig) (model.Relay, error) {
	var result model.Relay
	err := s.write(ctx, func(tx *sql.Tx) error {
		inb, err := inboundsJSON(c.Inbounds)
		if err != nil {
			return err
		}
		var oldVia sql.NullInt64
		var oldExtraJSON string
		if err := tx.QueryRowContext(ctx, `SELECT via_relay_id, via_extra FROM relays WHERE id=?`, id).Scan(&oldVia, &oldExtraJSON); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: 服务器 %d", ErrNotFound, id)
		} else if err != nil {
			return err
		}
		var oldExtra []int64
		if err := json.Unmarshal([]byte(oldExtraJSON), &oldExtra); err != nil {
			return fmt.Errorf("relay %d: via_extra: %w", id, err)
		}
		sets := []string{"role_relay=?", "inbounds=?", "via_relay_id=?", "firewall_auto=?", "exit_allow_private=?", "exit_dns=?", "nat_ports=?", "updated_at=?"}
		args := []any{b2i(c.RoleRelay), inb, relayArg(c.ViaRelayID), b2i(c.FirewallAuto), b2i(c.ExitAllowPrivate), c.ExitDNS, natJSON(c.NATPorts), fmtTime(now())}
		if c.Secrets != nil {
			sets, args = append(sets, "inbound_secrets=?"), append(args, blobArg(c.Secrets))
		}
		if c.ListenPort != nil {
			sets, args = append(sets, "listen_port=?"), append(args, *c.ListenPort)
		}
		if c.PortRange != nil {
			sets, args = append(sets, "port_range=?"), append(args, *c.PortRange)
		}
		if c.KeepDirect != nil {
			sets, args = append(sets, "keep_direct=?"), append(args, b2i(*c.KeepDirect))
		}
		if c.ViaExtraIDs != nil {
			sets, args = append(sets, "via_extra=?"), append(args, idsJSON(*c.ViaExtraIDs))
		}
		args = append(args, id)
		res, err := tx.ExecContext(ctx, `UPDATE relays SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...)
		if err != nil {
			return mapRelayFK(err, c.ViaRelayID)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: 服务器 %d", ErrNotFound, id)
		}
		// 额外中转: an extra relay made the primary one swaps roles with
		// the old primary, so that every node keeps its route (and id,
		// delay and the things that picked it): the variants through the
		// new primary become the source nodes (with their names), the old
		// source nodes become the variants through the old primary (kept
		// or removed by the sync below).
		if oldVia.Valid && c.ViaRelayID != nil && *c.ViaRelayID != oldVia.Int64 && slices.Contains(oldExtra, *c.ViaRelayID) {
			if err := promoteViaTx(ctx, tx, id, oldVia.Int64, *c.ViaRelayID); err != nil {
				return err
			}
		}
		// Generated nodes follow the server's relay (中转 + 出口); their
		// direct twins (v0.30) never go through it, and come and go with
		// ViaRelayID / KeepDirect; the relay variants keep their relay.
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET relay_id=?1,
			latency_ms=CASE WHEN relay_id IS ?1 THEN latency_ms ELSE NULL END,
			latency_at=CASE WHEN relay_id IS ?1 THEN latency_at ELSE NULL END
			WHERE server_id=?2 AND direct_twin=0 AND via_twin=0`, relayArg(c.ViaRelayID), id); err != nil {
			return mapRelayFK(err, c.ViaRelayID)
		}
		if _, _, err := syncTwinsTx(ctx, tx, id); err != nil {
			return err
		}
		result, err = getRelayQ(ctx, tx, id)
		return err
	})
	return result, err
}

// promoteViaTx swaps the source nodes of server id (through oldVia) with
// their variants through newVia, per inbound: the source becomes the
// variant through oldVia and the variant the source, under the source's
// name. An inbound without such a variant keeps its source node (the
// re-point that follows moves it to newVia).
func promoteViaTx(ctx context.Context, tx *sql.Tx, id, oldVia, newVia int64) error {
	type row struct {
		id   int64
		name string
	}
	read := func(q string, args ...any) (map[string]row, error) {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]row{}
		for rows.Next() {
			var r row
			var key string
			if err := rows.Scan(&r.id, &key, &r.name); err != nil {
				return nil, err
			}
			out[key] = r
		}
		return out, rows.Err()
	}
	sources, err := read(`SELECT id, server_inbound, name FROM nodes WHERE server_id=? AND direct_twin=0 AND via_twin=0`, id)
	if err != nil {
		return err
	}
	variants, err := read(`SELECT id, server_inbound, name FROM nodes WHERE server_id=? AND via_twin=?`, id, newVia)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(sources))
	for k := range sources {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	t := fmtTime(now())
	for _, k := range keys {
		src := sources[k]
		v, ok := variants[k]
		if !ok {
			continue
		}
		// source first: the (inbound, via_twin=0) slot must be free before
		// the variant takes it (nodes_server_inbound)
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET via_twin=?1, relay_id=?1,
			latency_ms=CASE WHEN relay_id IS ?1 THEN latency_ms ELSE NULL END,
			latency_at=CASE WHEN relay_id IS ?1 THEN latency_at ELSE NULL END,
			updated_at=?2 WHERE id=?3`, oldVia, t, src.id); err != nil {
			return mapRelayFK(err, &oldVia)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET via_twin=0, name=?, updated_at=? WHERE id=?`, src.name, t, v.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) setServerSecrets(ctx context.Context, id int64, blob []byte) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE relays SET inbound_secrets=? WHERE id=?`, blobArg(blob), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: 服务器 %d", ErrNotFound, id)
		}
		return nil
	})
}

func (s *Store) setDeployedHash(ctx context.Context, id int64, hash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE relays SET deployed_hash=? WHERE id=?`, hash, id)
		return err
	})
}

// GeneratedNode is one node a server deploy produces (UpsertServerNodes).
// The direct twins (model.Node.DirectTwin) and relay variants
// (model.Node.ViaTwin) are not listed: the store derives them.
type GeneratedNode struct {
	InboundKey string
	// Name is the automatic name: used on create, and (v0.30) on an
	// existing node whose name is one of AutoNames (an automatic name
	// under another transport / security, e.g. after ws → grpc); any other
	// stored name was given by hand and is kept.
	Name      string
	AutoNames []string
	Outbound  json.RawMessage
	Wrapper   json.RawMessage // nil = none
	RelayID   *int64          // = the server's primary ViaRelayID; direct twins and relay variants are derived by the store
}

// nodeRefParts lists the references to node:id (devices, node rules, global
// rules, settings) in the nodeRefMessage style; nil when there are none.
func nodeRefParts(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	ref := string(model.NodeRef(id))
	var parts []string
	match := func(r string) bool { return refersTo(r, id) }
	// v0.16: 备用节点 count as references (a device referring only through
	// them is named with （备用）).
	names, err := deviceRefNames(ctx, tx, "node:%", match)
	if err != nil {
		return nil, err
	}
	if len(names) > 0 {
		parts = append(parts, "设备 "+strings.Join(names, ", "))
	}
	others, err := nodeRuleRefOwners(ctx, tx, "node:%", id, match)
	if err != nil {
		return nil, err
	}
	if len(others) > 0 {
		parts = append(parts, "「其他节点的规则」")
	}
	inGlobal, err := globalRulesRefer(ctx, tx, "node:%", match)
	if err != nil {
		return nil, err
	}
	if inGlobal {
		parts = append(parts, "「全局规则」")
	}
	st, err := getSettingsQ(ctx, tx)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(st.RuleSetDownloadRefs(), func(r model.OutboundRef) bool { return canonRef(r) == model.OutboundRef(ref) }) {
		parts = append(parts, "设置「规则集下载出口」")
	}
	if canonRef(st.Gateway.UnknownOutbound) == model.OutboundRef(ref) {
		parts = append(parts, "旁路由设置「未知设备默认出口」")
	}
	return parts, nil
}

// generatedRefs returns, per generated node of server that is referenced,
// "节点 X：设备 a" strings (only nodes whose key is not in keep, nil keep =
// every generated node).
func generatedRefs(ctx context.Context, tx *sql.Tx, server int64, keep map[string]bool) ([]string, []int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, server_inbound FROM nodes WHERE server_id=? ORDER BY id`, server)
	if err != nil {
		return nil, nil, err
	}
	type gn struct {
		id        int64
		name, key string
	}
	var list []gn
	for rows.Next() {
		var g gn
		if err := rows.Scan(&g.id, &g.name, &g.key); err != nil {
			rows.Close()
			return nil, nil, err
		}
		list = append(list, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var refs []string
	var ids []int64
	for _, g := range list {
		if keep != nil && keep[g.key] {
			continue
		}
		ids = append(ids, g.id)
		parts, err := nodeRefParts(ctx, tx, g.id)
		if err != nil {
			return nil, nil, err
		}
		if len(parts) > 0 {
			refs = append(refs, fmt.Sprintf("节点「%s」正被 %s 使用", g.name, strings.Join(parts, "、")))
		}
	}
	return refs, ids, nil
}

func (s *Store) generatedNodeRefs(ctx context.Context, server int64, keep map[string]bool) ([]string, error) {
	var refs []string
	err := s.write(ctx, func(tx *sql.Tx) error {
		var err error
		refs, _, err = generatedRefs(ctx, tx, server, keep)
		return err
	})
	return refs, err
}

func deleteNodesTx(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) upsertServerNodes(ctx context.Context, serverID int64, gen []GeneratedNode) (created, updated, removed []int64, err error) {
	created, updated, removed = []int64{}, []int64{}, []int64{}
	prepared := make([]model.Node, len(gen))
	for i, g := range gen {
		n := model.Node{Name: g.Name, Outbound: g.Outbound}
		if err := validateOutbound(&n); err != nil {
			return nil, nil, nil, fmt.Errorf("generated node %s: %w", g.InboundKey, err)
		}
		prepared[i] = n
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		srv, err := getRelayQ(ctx, tx, serverID)
		if err != nil {
			return err
		}
		keep := map[string]bool{}
		for _, g := range gen {
			keep[g.InboundKey] = true
		}
		refs, gone, err := generatedRefs(ctx, tx, serverID, keep)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return &InboundInUseError{Refs: refs}
		}
		if err := deleteNodesTx(ctx, tx, gone); err != nil {
			return err
		}
		removed = append(removed, gone...)
		t := fmtTime(now())
		for i, g := range gen {
			n := prepared[i]
			var id int64
			var name string
			err := tx.QueryRowContext(ctx, `SELECT id, name FROM nodes WHERE server_id=? AND server_inbound=? AND direct_twin=0 AND via_twin=0`, serverID, g.InboundKey).Scan(&id, &name)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				res, err := tx.ExecContext(ctx, `INSERT INTO nodes
					(name, source, protocol, server, port, transport, security, outbound, share_link,
					 enabled, latency_ms, latency_at, created_at, updated_at, relay_id, server_id, server_inbound, wrapper)
					VALUES (?,?,?,?,?,?,?,?,'',1,NULL,NULL,?,?,?,?,?,?)`,
					g.Name, srv.Name, n.Protocol, n.Server, n.Port, n.Transport, n.Security, string(n.Outbound),
					t, t, relayArg(g.RelayID), serverID, g.InboundKey, string(g.Wrapper))
				if err != nil {
					return mapRelayFK(err, g.RelayID)
				}
				nid, err := res.LastInsertId()
				if err != nil {
					return err
				}
				created = append(created, nid)
			case err != nil:
				return err
			default:
				if name != g.Name && slices.Contains(g.AutoNames, name) {
					name = g.Name
				}
				if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?, source=?, protocol=?, server=?, port=?, transport=?,
					security=?, outbound=?, wrapper=?,
					latency_ms=CASE WHEN relay_id IS ? AND outbound=? THEN latency_ms ELSE NULL END,
					latency_at=CASE WHEN relay_id IS ? AND outbound=? THEN latency_at ELSE NULL END,
					relay_id=?, updated_at=? WHERE id=?`,
					name, srv.Name, n.Protocol, n.Server, n.Port, n.Transport, n.Security, string(n.Outbound), string(g.Wrapper),
					relayArg(g.RelayID), string(n.Outbound), relayArg(g.RelayID), string(n.Outbound),
					relayArg(g.RelayID), t, id); err != nil {
					return mapRelayFK(err, g.RelayID)
				}
				updated = append(updated, id)
			}
		}
		// v0.30: the direct twins follow (保留直连节点), v0.31 the relay
		// variants (额外中转)
		tc, tr, err := syncTwinsTx(ctx, tx, serverID)
		if err != nil {
			return err
		}
		created, removed = append(created, tc...), append(removed, tr...)
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return created, updated, removed, nil
}
