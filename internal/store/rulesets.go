package store

// v0.9 user rule sets live in Settings.RuleSets (no table); this file finds
// the rules that reference one.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"switchyard/internal/model"
)

// RuleSetRefs lists every rule (device, node, global and 规则方案 layers, enabled or
// not, at any nesting depth) whose match references the user rule set name,
// as Chinese labels in a stable order: 「设备 A 的规则 #2」, 「节点 B 的规则
// #1」, 「全局规则 #3」, 「规则方案 C 的规则 #1」 (numbers are 1-based within each list). Empty when
// unreferenced.
func (s *Store) RuleSetRefs(ctx context.Context, name string) ([]string, error) {
	return ruleSetRefsQ(ctx, s.db, name)
}

func ruleSetRefsQ(ctx context.Context, q queryer, name string) ([]string, error) {
	// The LIKE prefilter avoids decoding every rule; the exact check is done
	// on the decoded match.
	// dev (v0.32): the owner of a private 规则方案, '' elsewhere
	const query = `SELECT kind, owner, n, match, dev FROM (
		SELECT 0 AS kind, d.id AS oid, d.name AS owner, r.match AS match,
			ROW_NUMBER() OVER (PARTITION BY r.device_id ORDER BY r.position, r.id) AS n, '' AS dev
			FROM rules r JOIN devices d ON d.id = r.device_id
		UNION ALL
		SELECT 1, nd.id, nd.name, r.match,
			ROW_NUMBER() OVER (PARTITION BY r.node_id ORDER BY r.position, r.id), ''
			FROM node_rules r JOIN nodes nd ON nd.id = r.node_id
		UNION ALL
		SELECT 4, p.id, p.name, r.match,
			ROW_NUMBER() OVER (PARTITION BY r.profile_id ORDER BY r.position, r.id),
			CASE WHEN p.owner_device_id IS NULL THEN '' ELSE COALESCE(dv.name, '?') END
			FROM rule_profile_rules r JOIN rule_profiles p ON p.id = r.profile_id
			LEFT JOIN devices dv ON dv.id = p.owner_device_id
		UNION ALL
		SELECT CASE stage WHEN 'pre' THEN 3 ELSE 2 END, 0, '', match,
			ROW_NUMBER() OVER (PARTITION BY stage = 'pre' ORDER BY position, id), '' FROM global_rules
	) WHERE match LIKE '%"ruleSet"%' ORDER BY kind, oid, n`
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var (
			kind  int
			owner string
			n     int
			match string
			dev   string
		)
		if err := rows.Scan(&kind, &owner, &n, &match, &dev); err != nil {
			return nil, err
		}
		var m model.RuleMatch
		if err := json.Unmarshal([]byte(match), &m); err != nil {
			continue
		}
		if !slices.Contains(m.RuleSetNames(), name) {
			continue
		}
		switch kind {
		case 0:
			out = append(out, fmt.Sprintf("设备 %s 的规则 #%d", owner, n))
		case 1:
			out = append(out, fmt.Sprintf("节点 %s 的规则 #%d", owner, n))
		case 4:
			if dev != "" {
				out = append(out, fmt.Sprintf("规则方案 %s（设备 %s 专用）的规则 #%d", owner, dev, n))
				break
			}
			out = append(out, fmt.Sprintf("规则方案 %s 的规则 #%d", owner, n))
		case 3:
			out = append(out, fmt.Sprintf("前置全局规则 #%d", n))
		default:
			out = append(out, fmt.Sprintf("全局规则 #%d", n))
		}
	}
	return out, rows.Err()
}
