package model

// 规则方案 on devices (v0.20): a rule profile written for subscriptions also
// routes devices. Subscription targets (节点选择, a server, a custom group …)
// are chosen by the client app; on a device Switchyard picks, so every
// target is resolved to a primary exit plus 备用节点:
//
//	direct / block / drop  the same
//	proxy / auto           the device's default outbound (with its backups)
//	server:<id> / ext:<id> its nodes (the device's default first when it is one of them;
//	                       a direct twin only when it is that default)
//	group:<id>             fallback: the members in order; url-test and
//	                       load-balance: the fastest member; select: the
//	                       first usable member (by name: a direct twin only
//	                       when the keywords match nothing else)
//
// A target without any node is BLOCKED (Unresolved), never sent direct:
// that would expose the real IP. The profile's FinalTarget, InheritGlobal
// and ExcludeGlobal are for subscriptions only; the device uses its own.

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// TargetResult is where a profile target goes on one device.
type TargetResult struct {
	Outbound OutboundRef
	Backups  []OutboundRef
	// Fastest: [Outbound, Backups...] is unordered, use the lowest latency.
	Fastest bool
	// Unresolved: the target has no node at all (Outbound is block).
	Unresolved bool
}

// ResolveTarget resolves target t of d.Profile for device d.
func ResolveTarget(d Device, nodes []Node, t string) TargetResult {
	return newTargetResolver(d, nodes).resolve(t)
}

type targetResolver struct {
	d      Device
	nodes  []Node // own server nodes, then added nodes, then external ones
	groups map[int64]ProfileGroup
	cache  map[string]TargetResult
	// anyState also uses disabled nodes (second attempt: like everywhere
	// else, traffic pointing only at disabled nodes still goes to them).
	anyState bool
}

// exitSet is a partly resolved target: exits, or a fixed outbound (direct /
// block / drop) when there are none. Both empty = nothing.
type exitSet struct {
	exits   []OutboundRef
	fixed   OutboundRef
	fastest bool
}

func (e exitSet) empty() bool { return len(e.exits) == 0 && e.fixed == "" }

func newTargetResolver(d Device, nodes []Node) *targetResolver {
	r := &targetResolver{d: d, nodes: slices.Clone(nodes), groups: map[int64]ProfileGroup{}, cache: map[string]TargetResult{}}
	rank := func(n Node) int {
		switch {
		case n.ServerID != nil:
			return 0
		case n.ExtSubID == nil:
			return 1
		}
		return 2
	}
	twin := func(n Node) int {
		switch {
		case n.DirectTwin:
			return 2
		case n.ViaTwin:
			return 1
		}
		return 0
	}
	// v0.30: the direct twins after the nodes of the servers (a select
	// group by name takes a node behind the relay first); v0.31 the relay
	// variants (额外中转) between them
	slices.SortStableFunc(r.nodes, func(a, b Node) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(twin(a), twin(b)), cmp.Compare(a.ID, b.ID))
	})
	if d.Profile != nil {
		for _, g := range d.Profile.Groups {
			if _, dup := r.groups[g.ID]; !dup {
				r.groups[g.ID] = g
			}
		}
	}
	return r
}

func (r *targetResolver) resolve(t string) TargetResult {
	if x, ok := r.cache[t]; ok {
		return x
	}
	r.anyState = false
	e := r.expand(t, map[int64]bool{})
	if len(e.exits) == 0 {
		// also when only 直连 is left: a group whose nodes are all disabled
		// must not start connecting directly
		r.anyState = true
		e = r.expand(t, map[int64]bool{})
	}
	var out TargetResult
	switch {
	case len(e.exits) > 0:
		out.Outbound = e.exits[0]
		out.Backups = SanitizeBackups(e.exits[0], e.exits[1:])
		out.Fastest = e.fastest && len(out.Backups) > 0
	case e.fixed != "":
		out.Outbound = e.fixed
	default:
		out.Outbound, out.Unresolved = OutboundBlock, true
	}
	r.cache[t] = out
	return out
}

// refID parses "<kind>:<id>".
func refID(t, kind string) (int64, bool) {
	s, ok := strings.CutPrefix(t, kind+":")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

func (r *targetResolver) pick(keep func(Node) bool) []OutboundRef {
	var out []OutboundRef
	for _, n := range r.nodes {
		if (r.anyState || (n.Enabled && !n.ExtRemoved)) && keep(n) {
			out = append(out, NodeRef(n.ID))
		}
	}
	return out
}

// defaultFirst moves the device's default outbound to the front when it is
// one of exits: "this server" then means the node the device already uses.
func (r *targetResolver) defaultFirst(exits []OutboundRef) []OutboundRef {
	if i := slices.Index(exits, canonExit(r.d.DefaultOutbound)); i > 0 {
		def := exits[i]
		return slices.Insert(slices.Delete(exits, i, i+1), 0, def)
	}
	return exits
}

func (r *targetResolver) expand(t string, visiting map[int64]bool) exitSet {
	switch t {
	case string(OutboundDirect), string(OutboundBlock), string(OutboundDrop):
		return exitSet{fixed: OutboundRef(t)}
	case "proxy", "auto":
		if r.d.DefaultOutbound.IsExit() {
			m := Members(r.d.DefaultOutbound, r.d.BackupOutbounds)
			for i := range m {
				m[i] = canonExit(m[i])
			}
			return exitSet{exits: m}
		}
		return exitSet{fixed: r.d.DefaultOutbound}
	}
	if id, ok := refID(t, "server"); ok {
		// v0.30: a whole server is its nodes behind the relay; a direct
		// twin (or relay variant) only when it is the device's own default
		def := canonExit(r.d.DefaultOutbound)
		return exitSet{exits: r.defaultFirst(r.pick(func(n Node) bool {
			return n.ServerID != nil && *n.ServerID == id && (!n.IsTwin() || NodeRef(n.ID) == def)
		}))}
	}
	if id, ok := refID(t, "ext"); ok {
		return exitSet{exits: r.defaultFirst(r.pick(func(n Node) bool { return n.ExtSubID != nil && *n.ExtSubID == id }))}
	}
	if id, ok := refID(t, "node"); ok {
		return exitSet{exits: r.pick(func(n Node) bool { return n.ID == id })}
	}
	id, ok := refID(t, "group")
	g, known := r.groups[id]
	if !ok || !known || visiting[id] {
		return exitSet{}
	}
	visiting[id] = true
	defer delete(visiting, id)
	ordered := g.Kind == GroupKindFallback
	automatic := g.Kind == GroupKindURLTest || g.Kind == GroupKindLoadBalance || ordered
	named := func() []OutboundRef { return r.named(g, automatic) }
	if !automatic { // select
		var out exitSet
		r.walkSelect(g, visiting, func(_ string, _ bool, e exitSet) bool {
			if e.empty() {
				return true
			}
			out = e
			return false
		})
		return out
	}
	out := exitSet{fastest: !ordered}
	add := func(l []OutboundRef) {
		for _, x := range l {
			if !slices.Contains(out.exits, x) {
				out.exits = append(out.exits, x)
			}
		}
	}
	for _, m := range g.Members {
		e := r.expand(m, visiting)
		if e.fixed != "" {
			// 故障转移 with 直连 / 拦截 first always uses it. Anywhere else a
			// fixed member counts only when the group has no node: a
			// failing node must not turn into a direct connection.
			if ordered && len(out.exits) == 0 && out.fixed == "" {
				return e
			}
			if out.fixed == "" {
				out.fixed = e.fixed
			}
			continue
		}
		add(e.exits)
	}
	add(named())
	return out
}

// named are the nodes the name keywords of group g add, in resolver order.
// v0.30: the direct twins (v0.31 and relay variants) join a group by name
// only when it is chosen by hand (select), and on a device only when the
// keywords match no other node at all, enabled or not (include 「直连」 or
// the relay's name): a twin never stands in for a node behind the relay
// that is disabled, which would silently skip the relay.
func (r *targetResolver) named(g ProfileGroup, automatic bool) []OutboundRef {
	twins := !automatic && !slices.ContainsFunc(r.nodes, func(n Node) bool {
		return !n.IsTwin() && NameMatches(n.Name, g.Include, g.Exclude)
	})
	return r.pick(func(n Node) bool { return (twins || !n.IsTwin()) && NameMatches(n.Name, g.Include, g.Exclude) })
}

// walkSelect walks the candidates of 手动选择 group g in the order a device
// tries them: the explicit members, then each node the name keywords add
// (byName; one already an explicit node:<id> member is skipped). visit
// returns false to stop. The device uses the first non-empty one (expand,
// SelectPicks). visiting must already hold g.ID.
func (r *targetResolver) walkSelect(g ProfileGroup, visiting map[int64]bool, visit func(member string, byName bool, e exitSet) bool) {
	for _, m := range g.Members {
		if !visit(m, false, r.expand(m, visiting)) {
			return
		}
	}
	for _, n := range r.named(g, false) {
		if slices.Contains(g.Members, string(n)) {
			continue
		}
		if !visit(string(n), true, exitSet{exits: []OutboundRef{n}}) {
			return
		}
	}
}

// SelectPick (v0.32) is one 手动选择 group of d.Profile as d uses it.
type SelectPick struct {
	GroupID int64  `json:"groupId"`
	Name    string `json:"name"`
	// Current is the index into Candidates the device uses; -1 = none
	// (blocked).
	Current int `json:"current"`
	// Stopped: Current has only disabled nodes (its Stopped). The device
	// still uses them, as resolve does: 直连 further down never stands in
	// for a disabled node, that would expose the real IP.
	Stopped    bool            `json:"stopped,omitempty"`
	Candidates []PickCandidate `json:"candidates"`
}

// PickCandidate (v0.32) is a member in the order the device tries them: the
// explicit members, then the nodes the name keywords add (ByName, member
// "node:<id>"). Exits is what it resolves to here (first = used, the rest
// 备用); Fixed = direct / block; both empty = no usable node. Stopped are
// the exits when disabled nodes count too, only when Exits is empty (the
// device falls back to them when no member has a usable node, see
// SelectPick.Stopped).
type PickCandidate struct {
	Member  string        `json:"member"`
	ByName  bool          `json:"byName,omitempty"`
	Exits   []OutboundRef `json:"exits"`
	Fixed   OutboundRef   `json:"fixed,omitempty"`
	Stopped []OutboundRef `json:"stopped,omitempty"`
}

// SelectPicks (v0.32) lists every 手动选择 group of d.Profile (in profile
// order) with its candidates and the one device d uses: a device cannot
// choose in a client app, so the first usable member is what it gets
// (「这台设备用哪个」). Like resolve: when that one has no node (直连 /
// 拦截, or nothing), the first member with a node, disabled ones counted,
// wins instead (Stopped). [] when there is none.
func SelectPicks(d Device, nodes []Node) []SelectPick {
	out := []SelectPick{}
	if d.Profile == nil {
		return out
	}
	r := newTargetResolver(d, nodes)
	enabled := map[OutboundRef]bool{}
	for _, n := range r.nodes {
		if n.Enabled && !n.ExtRemoved {
			enabled[NodeRef(n.ID)] = true
		}
	}
	for _, g := range d.Profile.Groups {
		if g.Kind != GroupKindSelect {
			continue
		}
		g = r.groups[g.ID] // the first of a repeated id, as expand sees it
		p := SelectPick{GroupID: g.ID, Name: g.Name, Current: -1, Candidates: []PickCandidate{}}
		// walk with disabled nodes counted (the second attempt sees every
		// candidate, a disabled node a keyword adds included), and resolve
		// each candidate as the first attempt does as well
		r.anyState = true
		var all []PickCandidate
		r.walkSelect(g, map[int64]bool{g.ID: true}, func(m string, byName bool, e exitSet) bool {
			all = append(all, PickCandidate{Member: m, ByName: byName, Exits: e.exits, Fixed: e.fixed})
			return true
		})
		r.anyState = false
		for _, c := range all {
			stopped := c.Exits
			if c.ByName {
				c.Exits = nil
				if enabled[stopped[0]] {
					c.Exits = stopped
				}
			} else {
				e := r.expand(c.Member, map[int64]bool{g.ID: true})
				c.Exits, c.Fixed = e.exits, e.fixed
			}
			// a disabled node the keywords add only counts in the second
			// attempt: it gets Stopped and no Exits
			if len(c.Exits) == 0 && len(stopped) > 0 {
				c.Stopped = stopped
			}
			if c.Exits == nil {
				c.Exits = []OutboundRef{}
			}
			p.Candidates = append(p.Candidates, c)
		}
		// first attempt: the first candidate with something
		for i, c := range p.Candidates {
			if len(c.Exits) > 0 || c.Fixed != "" {
				p.Current = i
				break
			}
		}
		if p.Current < 0 || len(p.Candidates[p.Current].Exits) == 0 {
			// second attempt: disabled nodes count too
			for i, c := range p.Candidates {
				if len(c.Exits) > 0 || len(c.Stopped) > 0 || c.Fixed != "" {
					if len(c.Exits) > 0 || len(c.Stopped) > 0 {
						p.Current, p.Stopped = i, len(c.Exits) == 0
					}
					break
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// profileRules are the rules of d.Profile as they route d.
func profileRules(d Device, nodes []Node) []EffectiveRule {
	if d.Profile == nil || len(d.Profile.Rules) == 0 {
		return nil
	}
	res := newTargetResolver(d, nodes)
	src := RuleSource{ProfileID: d.Profile.ID, ProfileName: d.Profile.Name, ProfilePrivate: d.Profile.Private()}
	out := make([]EffectiveRule, 0, len(d.Profile.Rules))
	for i, pr := range d.Profile.Rules {
		t := res.resolve(pr.Target)
		out = append(out, EffectiveRule{Layer: LayerProfile, Index: i, Source: src, Target: pr.Target, Unresolved: t.Unresolved,
			Rule: Rule{ID: pr.ID, Enabled: pr.Enabled, Match: pr.Match, Outbound: t.Outbound, Backups: t.Backups,
				Fastest: t.Fastest, Note: pr.Note}})
	}
	return out
}

// NameMatches reports whether a proxy name is auto-included by a group's
// Include / Exclude keywords (case-insensitive).
func NameMatches(name string, include, exclude []string) bool {
	any := func(keys []string) bool {
		n := strings.ToLower(name)
		return slices.ContainsFunc(keys, func(k string) bool {
			return KeywordIn(n, strings.ToLower(strings.TrimSpace(k)))
		})
	}
	return any(include) && !any(exclude)
}

// KeywordIn (v0.17): s contains the keyword k (both lower case). An end of k
// that is an ASCII letter must not touch another ASCII letter in s, so "us"
// finds "US 01", "lisa-us-600g" and "US01" but not "Russia" or "Australia",
// and "la" finds "LA 02" but not "Thailand". Other keywords (中文, emoji,
// "1") are plain substrings. Keep in step with matchesKeywords in
// web/src/utils/profileGroups.ts.
func KeywordIn(s, k string) bool {
	if k == "" {
		return false
	}
	isLetter := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
	checkL, checkR := isLetter(k[0]), isLetter(k[len(k)-1])
	for from := 0; from <= len(s)-len(k); {
		i := strings.Index(s[from:], k)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(k)
		if (!checkL || i == 0 || !isLetter(s[i-1])) && (!checkR || end == len(s) || !isLetter(s[end])) {
			return true
		}
		from = i + 1
	}
	return false
}
