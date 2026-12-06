package store

// The twins of the generated nodes of an exit behind a relay: rows the
// store derives from a source node (the generated node of an inbound) and
// keeps in sync with it.
//
//   - 保留直连节点 on the gateway (v0.30): the direct twin
//     (model.Node.DirectTwin, nodes.direct_twin = 1), the source node
//     without the relay. It exists while its server has via_relay_id and
//     keep_direct.
//   - 额外中转 (v0.31): the relay variants (model.Node.ViaTwin,
//     nodes.via_twin = the relay's id, relay_id the same), the source node
//     by way of each relay in via_extra, named "<source> · 经 <relay>". They
//     exist while the server has via_relay_id and the relay is listed.
//
// A twin has the same server_id / server_inbound as its source node.
// syncTwinsTx creates, updates and removes the twins of one server from its
// source nodes and is called by every write that changes them (deploy,
// server settings, a node edit, a rename, a renamed relay). A twin keeps
// its id (rules, devices and groups that picked it keep working); its
// outbound, wrapper and name follow the source, its enabled state and rules
// are its own. A twin that has to go while something still uses it blocks
// the write (*InboundInUseError), like the other generated nodes.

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

type twinSource struct {
	id                                    int64
	name, source, key                     string
	protocol, server, transport, security string
	port                                  int
	outbound, wrapper                     string
	enabled                               bool
}

type twinRow struct {
	id                                    int64
	name, source, key                     string
	protocol, server, transport, security string
	port                                  int
	outbound, wrapper                     string
	relayID                               sql.NullInt64
}

// viaTwinKey identifies a relay variant: the inbound and the extra relay.
type viaTwinKey struct {
	key   string
	relay int64
}

// viaRelay is an extra relay a server's nodes get variants for.
type viaRelay struct {
	id   int64
	name string
}

// wantedTwins reports which twins each source node of server id should
// have: a direct twin (direct) and a variant through each relay in vias
// (its extra relays that exist, in order). None for a server that does not
// exist or has no primary relay.
func wantedTwins(ctx context.Context, tx *sql.Tx, id int64) (direct bool, vias []viaRelay, err error) {
	var via sql.NullInt64
	var keep int
	var extra string
	err = tx.QueryRowContext(ctx, `SELECT via_relay_id, keep_direct, via_extra FROM relays WHERE id=?`, id).Scan(&via, &keep, &extra)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if !via.Valid {
		return false, nil, nil
	}
	var ids []int64
	if extra != "" {
		if err := json.Unmarshal([]byte(extra), &ids); err != nil {
			return false, nil, fmt.Errorf("relay %d: via_extra: %w", id, err)
		}
	}
	seen := map[int64]bool{id: true, via.Int64: true}
	for _, rid := range ids {
		if seen[rid] {
			continue // never through itself, the primary or twice (the API refuses these)
		}
		seen[rid] = true
		var name string
		err := tx.QueryRowContext(ctx, `SELECT name FROM relays WHERE id=?`, rid).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			continue // gone: the API and the compiler report it
		}
		if err != nil {
			return false, nil, err
		}
		vias = append(vias, viaRelay{id: rid, name: name})
	}
	return keep != 0, vias, nil
}

// syncTwinsTx makes the twins (direct twins and relay variants) of server
// id match its source nodes and settings. It returns the ids it created and
// removed.
func syncTwinsTx(ctx context.Context, tx *sql.Tx, id int64) (created, removed []int64, err error) {
	wantDirect, vias, err := wantedTwins(ctx, tx, id)
	if err != nil {
		return nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, name, source, server_inbound, protocol, server, port, transport,
		security, outbound, wrapper, enabled, relay_id, direct_twin, via_twin FROM nodes WHERE server_id=? ORDER BY id`, id)
	if err != nil {
		return nil, nil, err
	}
	var sources []twinSource
	twins := map[string]twinRow{}
	variants := map[viaTwinKey]twinRow{}
	var orphans []twinRow
	for rows.Next() {
		var r twinRow
		var enabled, twin int
		var viaTwin int64
		if err := rows.Scan(&r.id, &r.name, &r.source, &r.key, &r.protocol, &r.server, &r.port, &r.transport,
			&r.security, &r.outbound, &r.wrapper, &enabled, &r.relayID, &twin, &viaTwin); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if viaTwin != 0 {
			k := viaTwinKey{key: r.key, relay: viaTwin}
			if _, dup := variants[k]; dup || twin != 0 {
				orphans = append(orphans, r)
			} else {
				variants[k] = r
			}
			continue
		}
		if twin != 0 {
			if _, dup := twins[r.key]; dup {
				orphans = append(orphans, r)
			} else {
				twins[r.key] = r
			}
			continue
		}
		sources = append(sources, twinSource{id: r.id, name: r.name, source: r.source, key: r.key, protocol: r.protocol,
			server: r.server, port: r.port, transport: r.transport, security: r.security, outbound: r.outbound,
			wrapper: r.wrapper, enabled: enabled != 0})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	keep := map[string]bool{}
	keepVia := map[viaTwinKey]bool{}
	for _, src := range sources {
		if wantDirect {
			keep[src.key] = true
		}
		for _, v := range vias {
			keepVia[viaTwinKey{key: src.key, relay: v.id}] = true
		}
	}
	var gone []twinRow
	gone = append(gone, orphans...)
	for k, t := range twins {
		if !keep[k] {
			gone = append(gone, t)
		}
	}
	for k, t := range variants {
		if !keepVia[k] {
			gone = append(gone, t)
		}
	}
	slices.SortFunc(gone, func(a, b twinRow) int { return int(a.id - b.id) })
	var refs []string
	for _, t := range gone {
		parts, err := twinRefParts(ctx, tx, t.id)
		if err != nil {
			return nil, nil, err
		}
		if len(parts) > 0 {
			refs = append(refs, fmt.Sprintf("节点「%s」正被 %s 使用", t.name, strings.Join(parts, "、")))
		}
		removed = append(removed, t.id)
	}
	if len(refs) > 0 {
		return nil, nil, &InboundInUseError{Refs: refs}
	}
	if err := deleteNodesTx(ctx, tx, removed); err != nil {
		return nil, nil, err
	}
	if !wantDirect && len(vias) == 0 {
		return []int64{}, removed, nil
	}
	created = []int64{}
	t := fmtTime(now())
	for _, src := range sources {
		if wantDirect {
			nid, err := syncTwinRow(ctx, tx, id, src, model.DirectTwinName(src.name), nil, twins[src.key], t)
			if err != nil {
				return nil, nil, err
			}
			if nid != 0 {
				created = append(created, nid)
			}
		}
		for _, v := range vias {
			nid, err := syncTwinRow(ctx, tx, id, src, model.ViaTwinName(src.name, v.name), &v.id,
				variants[viaTwinKey{key: src.key, relay: v.id}], t)
			if err != nil {
				return nil, nil, err
			}
			if nid != 0 {
				created = append(created, nid)
			}
		}
	}
	return created, removed, nil
}

// syncTwinRow creates (cur.id 0) or updates the twin cur of src in server
// id: named name, through relay (nil = the direct twin). It returns the id
// of a new row (0 when it updated one or nothing changed).
func syncTwinRow(ctx context.Context, tx *sql.Tx, id int64, src twinSource, name string, relay *int64, cur twinRow, t string) (int64, error) {
	direct, viaTwin := 1, int64(0)
	if relay != nil {
		direct, viaTwin = 0, *relay
	}
	if cur.id == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO nodes
			(name, source, protocol, server, port, transport, security, outbound, share_link,
			 enabled, latency_ms, latency_at, created_at, updated_at, relay_id, server_id, server_inbound, wrapper, direct_twin, via_twin)
			VALUES (?,?,?,?,?,?,?,?,'',?,NULL,NULL,?,?,?,?,?,?,?,?)`,
			name, src.source, src.protocol, src.server, src.port, src.transport, src.security, src.outbound,
			b2i(src.enabled), t, t, relayArg(relay), id, src.key, src.wrapper, direct, viaTwin)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	sameRelay := (relay == nil && !cur.relayID.Valid) || (relay != nil && cur.relayID.Valid && cur.relayID.Int64 == *relay)
	if cur.name == name && cur.source == src.source && cur.protocol == src.protocol && cur.server == src.server &&
		cur.port == src.port && cur.transport == src.transport && cur.security == src.security &&
		cur.outbound == src.outbound && cur.wrapper == src.wrapper && sameRelay {
		return 0, nil
	}
	// another outbound (new keys after a redeploy, another port) or
	// another path: the old delay result says nothing about it
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?, source=?, protocol=?, server=?, port=?, transport=?,
		security=?, wrapper=?,
		latency_ms=CASE WHEN outbound=? AND relay_id IS ? THEN latency_ms ELSE NULL END,
		latency_at=CASE WHEN outbound=? AND relay_id IS ? THEN latency_at ELSE NULL END,
		relay_id=?, outbound=?, updated_at=? WHERE id=?`,
		name, src.source, src.protocol, src.server, src.port, src.transport, src.security, src.wrapper,
		src.outbound, relayArg(relay), src.outbound, relayArg(relay), relayArg(relay), src.outbound, t, cur.id); err != nil {
		return 0, err
	}
	return 0, nil
}

// twinRefParts is nodeRefParts of a twin (direct or relay variant) plus the 规则方案 that use
// it (rule targets, custom group members): a twin goes away with a server
// setting, not with a delete the user asked for, and its id never comes
// back, so a 规则方案 pointing at it would block that traffic for good.
func twinRefParts(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	parts, err := nodeRefParts(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	names, err := profileNodeRefNames(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return append(parts, names...), nil
}

// profileNodeRefNames labels the 规则方案 that use node id
// (model.ProfileRefersToNode): 「规则方案「X」」, v0.32 with 「（设备 Y 专用）」
// for a private copy.
func profileNodeRefNames(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM rule_profiles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var pid int64
		if err := rows.Scan(&pid); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, pid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var names []string
	for _, pid := range ids {
		p, err := getRuleProfileQ(ctx, tx, pid)
		if err != nil {
			return nil, err
		}
		if model.ProfileRefersToNode(p, id) {
			names = append(names, "规则方案「"+p.Name+"」"+privateSuffix(p))
		}
	}
	return names, nil
}

// syncAllDirectTwinsTx syncs the twins of every server (on migration).
// A twin that is still used is kept rather than failing the migration.
func syncAllDirectTwinsTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM relays ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, _, err := syncTwinsTx(ctx, tx, id); err != nil {
			var iu *InboundInUseError
			if !errors.As(err, &iu) {
				return err
			}
		}
	}
	return nil
}

// NodeRename is the automatic name of one generated node before and after
// a server edit (RenameServerNodes).
type NodeRename struct {
	Old, New string
	// OldPrefix / NewPrefix (a renamed server, a protocol without a name of
	// its own): a name that starts with OldPrefix ("<old server> · ") is
	// still an automatic one, from an older label or an earlier version,
	// and gets NewPrefix instead ("" = no such rule).
	OldPrefix, NewPrefix string
}

// renamedTo is the name r gives a node named name ("" = none: the name
// was given by hand).
func (r NodeRename) renamedTo(name string) string {
	switch {
	case name == r.Old:
		return r.New
	case r.OldPrefix != "" && strings.HasPrefix(name, r.OldPrefix):
		return truncName(r.NewPrefix + strings.TrimPrefix(name, r.OldPrefix))
	}
	return ""
}

func truncName(s string) string {
	if r := []rune(s); len(r) > model.MaxNodeName {
		return string(r[:model.MaxNodeName])
	}
	return s
}

// RenameServerNodes follows a renamed server (or renamed protocols) in its
// generated nodes, in one transaction: source (the group on the 节点 page)
// becomes server on every generated node, and a node whose name is still
// an automatic one (NodeRename) gets the new one; a name the user gave
// the node by hand is kept. The direct twins follow their source nodes.
// It returns the ids renamed (twins included) and the names kept.
func (s *Store) RenameServerNodes(ctx context.Context, serverID int64, server string, renames map[string]NodeRename) (renamed []int64, kept []string, err error) {
	renamed, kept = []int64{}, []string{}
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET source=? WHERE server_id=? AND source<>?`, server, serverID, server); err != nil {
			return err
		}
		before, err := twinNames(ctx, tx, serverID)
		if err != nil {
			return err
		}
		t := fmtTime(now())
		keys := make([]string, 0, len(renames))
		for key := range renames {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			r := renames[key]
			var id int64
			var name string
			err := tx.QueryRowContext(ctx, `SELECT id, name FROM nodes WHERE server_id=? AND server_inbound=? AND direct_twin=0 AND via_twin=0`,
				serverID, key).Scan(&id, &name)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			to := r.renamedTo(name)
			if to == "" {
				if name != r.New {
					kept = append(kept, name)
				}
				continue
			}
			if to == name {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?, updated_at=? WHERE id=?`, to, t, id); err != nil {
				return err
			}
			renamed = append(renamed, id)
		}
		if _, _, err := syncTwinsTx(ctx, tx, serverID); err != nil {
			return err
		}
		after, err := twinNames(ctx, tx, serverID)
		if err != nil {
			return err
		}
		for id, n := range after {
			if b, ok := before[id]; ok && b != n {
				renamed = append(renamed, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return renamed, kept, nil
}

func twinNames(ctx context.Context, tx *sql.Tx, serverID int64) (map[int64]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM nodes WHERE server_id=? AND (direct_twin=1 OR via_twin<>0)`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// SyncDirectTwins brings the twins (direct twins and relay variants) of
// server id in line with its generated nodes and settings (create / update
// / remove); a twin that has to go but is still used returns
// *InboundInUseError.
func (s *Store) SyncDirectTwins(ctx context.Context, id int64) (created, removed []int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		created, removed, err = syncTwinsTx(ctx, tx, id)
		return err
	})
	return created, removed, err
}
