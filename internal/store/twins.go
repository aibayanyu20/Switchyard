package store

// 保留直连节点 on the gateway (v0.30): the direct twins of the generated
// nodes of an exit behind a relay (model.Node.DirectTwin, nodes.direct_twin).
//
// A twin is a generated node row with the same server_id / server_inbound
// as its source node and direct_twin = 1. It exists while its server has
// via_relay_id and keep_direct; syncDirectTwinsTx creates, updates and
// removes the twins of one server from its source nodes and is called by
// every write that changes them (deploy, server settings, a node edit, a
// rename). The twin keeps its id (rules, devices and groups that picked it
// keep working); its outbound, wrapper and name follow the source, its
// enabled state and rules are its own. A twin that has to go while
// something still uses it blocks the write (*InboundInUseError), like the
// other generated nodes.

import (
	"context"
	"database/sql"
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

// wantsDirectTwins reports whether server id should have direct twins
// (false for a server that does not exist).
func wantsDirectTwins(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	var via sql.NullInt64
	var keep int
	err := tx.QueryRowContext(ctx, `SELECT via_relay_id, keep_direct FROM relays WHERE id=?`, id).Scan(&via, &keep)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return via.Valid && keep != 0, nil
}

// syncDirectTwinsTx makes the direct twins of server id match its source
// nodes and settings. It returns the ids it created and removed.
func syncDirectTwinsTx(ctx context.Context, tx *sql.Tx, id int64) (created, removed []int64, err error) {
	want, err := wantsDirectTwins(ctx, tx, id)
	if err != nil {
		return nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, name, source, server_inbound, protocol, server, port, transport,
		security, outbound, wrapper, enabled, relay_id, direct_twin FROM nodes WHERE server_id=? ORDER BY id`, id)
	if err != nil {
		return nil, nil, err
	}
	var sources []twinSource
	twins := map[string]twinRow{}
	var orphans []twinRow
	for rows.Next() {
		var r twinRow
		var enabled, twin int
		if err := rows.Scan(&r.id, &r.name, &r.source, &r.key, &r.protocol, &r.server, &r.port, &r.transport,
			&r.security, &r.outbound, &r.wrapper, &enabled, &r.relayID, &twin); err != nil {
			rows.Close()
			return nil, nil, err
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
	if want {
		for _, src := range sources {
			keep[src.key] = true
		}
	}
	var gone []twinRow
	gone = append(gone, orphans...)
	for k, t := range twins {
		if !keep[k] {
			gone = append(gone, t)
		}
	}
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
	if !want {
		return []int64{}, removed, nil
	}
	created = []int64{}
	t := fmtTime(now())
	for _, src := range sources {
		name := model.DirectTwinName(src.name)
		cur, ok := twins[src.key]
		if !ok {
			res, err := tx.ExecContext(ctx, `INSERT INTO nodes
				(name, source, protocol, server, port, transport, security, outbound, share_link,
				 enabled, latency_ms, latency_at, created_at, updated_at, relay_id, server_id, server_inbound, wrapper, direct_twin)
				VALUES (?,?,?,?,?,?,?,?,'',?,NULL,NULL,?,?,NULL,?,?,?,1)`,
				name, src.source, src.protocol, src.server, src.port, src.transport, src.security, src.outbound,
				b2i(src.enabled), t, t, id, src.key, src.wrapper)
			if err != nil {
				return nil, nil, err
			}
			nid, err := res.LastInsertId()
			if err != nil {
				return nil, nil, err
			}
			created = append(created, nid)
			continue
		}
		if cur.name == name && cur.source == src.source && cur.protocol == src.protocol && cur.server == src.server &&
			cur.port == src.port && cur.transport == src.transport && cur.security == src.security &&
			cur.outbound == src.outbound && cur.wrapper == src.wrapper && !cur.relayID.Valid {
			continue
		}
		// another outbound (new keys after a redeploy, another port):
		// the old delay result says nothing about it
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name=?, source=?, protocol=?, server=?, port=?, transport=?,
			security=?, wrapper=?, relay_id=NULL,
			latency_ms=CASE WHEN outbound=? THEN latency_ms ELSE NULL END,
			latency_at=CASE WHEN outbound=? THEN latency_at ELSE NULL END,
			outbound=?, updated_at=? WHERE id=?`,
			name, src.source, src.protocol, src.server, src.port, src.transport, src.security, src.wrapper,
			src.outbound, src.outbound, src.outbound, t, cur.id); err != nil {
			return nil, nil, err
		}
	}
	return created, removed, nil
}

// twinRefParts is nodeRefParts of a direct twin plus the 规则方案 that use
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
	for _, n := range names {
		parts = append(parts, "规则方案「"+n+"」")
	}
	return parts, nil
}

// profileNodeRefNames names the 规则方案 that use node id
// (model.ProfileRefersToNode).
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
			names = append(names, p.Name)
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
		if _, _, err := syncDirectTwinsTx(ctx, tx, id); err != nil {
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
			err := tx.QueryRowContext(ctx, `SELECT id, name FROM nodes WHERE server_id=? AND server_inbound=? AND direct_twin=0`,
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
		if _, _, err := syncDirectTwinsTx(ctx, tx, serverID); err != nil {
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
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM nodes WHERE server_id=? AND direct_twin=1`, serverID)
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

// SyncDirectTwins brings the direct twins of server id in line with its
// generated nodes and settings (create / update / remove); a twin that
// has to go but is still used returns *InboundInUseError.
func (s *Store) SyncDirectTwins(ctx context.Context, id int64) (created, removed []int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		created, removed, err = syncDirectTwinsTx(ctx, tx, id)
		return err
	})
	return created, removed, err
}
