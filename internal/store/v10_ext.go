package store

// The external layer (model.EffectiveRules step 4): every node of an
// external subscription that is enabled, imports rules and applies to
// local devices carries the subscription's resolved rules in Node.ExtRules.
// Resolution is cached per subscription and invalidated on every write to
// its rules / groups / settings.

import (
	"context"
	"database/sql"
	"strconv"
	"sync"

	"switchyard/internal/extsub"
	"switchyard/internal/model"
)

type extRuleCache struct {
	mu  sync.Mutex
	gen int64
	m   map[int64]cachedExt
}

type cachedExt struct {
	gen     int64
	applies bool
	rules   []extsub.Mapped
}

func (c *extRuleCache) invalidate() {
	c.mu.Lock()
	c.gen++
	c.m = nil
	c.mu.Unlock()
}

func (s *Store) extResolved(ctx context.Context, q queryer, id int64) (cachedExt, error) {
	c := &s.ext
	c.mu.Lock()
	if x, ok := c.m[id]; ok && x.gen == c.gen {
		c.mu.Unlock()
		return x, nil
	}
	gen := c.gen
	c.mu.Unlock()
	var en, ir, al int
	if err := q.QueryRowContext(ctx, `SELECT enabled, import_rules, apply_local FROM external_subs WHERE id=?`, id).Scan(&en, &ir, &al); err != nil {
		if err == sql.ErrNoRows {
			return cachedExt{}, nil
		}
		return cachedExt{}, err
	}
	x := cachedExt{gen: gen, applies: en != 0 && ir != 0 && al != 0}
	if x.applies {
		rules, err := s.ExtRules(ctx, id)
		if err != nil {
			return x, err
		}
		groups, err := s.ExtGroups(ctx, id)
		if err != nil {
			return x, err
		}
		x.rules = extsub.Resolve(rules, groups, "ext:"+strconv.FormatInt(id, 10))
	}
	c.mu.Lock()
	if c.gen == gen {
		if c.m == nil {
			c.m = map[int64]cachedExt{}
		}
		c.m[id] = x
	}
	c.mu.Unlock()
	return x, nil
}

func (s *Store) attachExtRules(ctx context.Context, q queryer, nodes []model.Node) error {
	for i := range nodes {
		n := &nodes[i]
		if n.ExtSubID == nil {
			continue
		}
		x, err := s.extResolved(ctx, q, *n.ExtSubID)
		if err != nil {
			return err
		}
		if !x.applies || len(x.rules) == 0 {
			continue
		}
		self := model.NodeRef(n.ID)
		out := make([]model.Rule, 0, len(x.rules))
		for _, m := range x.rules {
			ref := self
			switch m.Target {
			case "direct":
				ref = model.OutboundDirect
			case "block":
				ref = model.OutboundBlock
			case "drop":
				ref = model.OutboundDrop
			}
			note := m.Raw
			if len(note) > 200 {
				note = note[:200] + "…"
			}
			out = append(out, model.Rule{Enabled: true, Match: m.Match, Outbound: ref, Note: note})
		}
		n.ExtRules = out
	}
	return nil
}
