package subscribe

// v0.17 自定义分组: the custom proxy groups of a rule profile, expanded per
// subscriber at render time (docs/API.md "Custom groups").

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"switchyard/internal/model"
)

// CustomGroup is the subscribe-local copy of a model.ProfileGroup.
type CustomGroup struct {
	ID      int64
	Name    string
	Kind    string // model.GroupKind*
	Members []string
	Include []string
	Exclude []string
}

// CustomGroups copies a profile's groups for a Profile.
func CustomGroups(gs []model.ProfileGroup) []CustomGroup {
	var out []CustomGroup
	for _, g := range gs {
		out = append(out, CustomGroup{ID: g.ID, Name: g.Name, Kind: g.Kind,
			Members: append([]string(nil), g.Members...),
			Include: append([]string(nil), g.Include...),
			Exclude: append([]string(nil), g.Exclude...)})
	}
	return out
}

// ValidGroupKind reports whether k is a custom group kind.
func ValidGroupKind(k string) bool {
	switch k {
	case model.GroupKindSelect, model.GroupKindURLTest, model.GroupKindFallback, model.GroupKindLoadBalance:
		return true
	}
	return false
}

// ValidMember reports whether m is a syntactically valid custom group
// member: proxy auto direct block server:<id> node:<id> ext:<id> group:<id>.
func ValidMember(m string) bool {
	switch m {
	case OutProxy, OutAuto, OutDirect, OutBlock:
		return true
	}
	for _, f := range []func(string) (int64, bool){ServerID, NodeMemberID, ExtID, GroupID} {
		if _, ok := f(m); ok {
			return true
		}
	}
	return false
}

// ReservedGroupName (v0.17) reports whether n is a name a custom group
// cannot take: the built-in groups and the clients' built-in policies, in
// any case (sing-box and Quantumult X spell them in lower case): DIRECT /
// REJECT / REJECT-DROP, mihomo's PASS / COMPATIBLE (registered before the
// proxy groups, so a group of that name is a duplicate), the Quantumult X
// `proxy` / Shadowrocket `PROXY` policy and the Surge-style REJECT-*
// variants.
func ReservedGroupName(n string) bool {
	if n == GroupSelect || n == GroupAuto {
		return true
	}
	switch strings.ToUpper(n) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "PROXY", "REJECT-IMG", "REJECT-DICT",
		"REJECT-ARRAY", "REJECT-200", "REJECT-VIDEO", "REJECT-TINYGIF", "REJECT-NO-DROP":
		return true
	}
	return false
}

// builtinNames (v0.17) are the names no proxy or group may take in any
// output: the built-in groups and the client policies the renderers emit
// or the clients register themselves (mihomo PASS / COMPATIBLE).
func builtinNames() map[string]bool {
	return map[string]bool{GroupSelect: true, GroupAuto: true, "DIRECT": true, "REJECT": true, "REJECT-DROP": true,
		"PASS": true, "COMPATIBLE": true}
}

// badLeads (v0.17) start a comment ("#", ";", "//") or a section header
// ("[") in the Surge-style .conf Shadowrocket reads, where a group name
// begins its line.
var badLeads = []string{"#", ";", "//", "["}

// BadGroupNameStart reports whether a (trimmed) group name starts with one
// of badLeads.
func BadGroupNameStart(n string) bool {
	n = strings.TrimSpace(n)
	for _, l := range badLeads {
		if strings.HasPrefix(n, l) {
			return true
		}
	}
	return false
}

// plainName is n without what separates names in the clients' configs:
// commas, equals signs, line breaks and other control characters become
// spaces. It may return "".
func plainName(n string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if c == ',' || c == '=' || unicode.IsControl(c) || c == '\u2028' || c == '\u2029' {
			return ' '
		}
		return c
	}, n))
}

// cleanGroupName (v0.17) makes n usable as a group name in every client:
// plainName without leading badLeads. It may return "".
func cleanGroupName(n string) string {
	n = plainName(n)
	for BadGroupNameStart(n) {
		for _, l := range badLeads {
			n = strings.TrimSpace(strings.TrimPrefix(n, l))
		}
	}
	return n
}

// GroupCycle returns the ids of one cycle among the group:<id> members of
// gs (the first id repeated at the end), or nil when the graph is acyclic.
// A group containing itself is a cycle of one.
func GroupCycle(gs []model.ProfileGroup) []int64 {
	kids := map[int64][]int64{}
	for _, g := range gs {
		for _, m := range g.Members {
			if id, ok := GroupID(m); ok {
				kids[g.ID] = append(kids[g.ID], id)
			}
		}
	}
	state := map[int64]int{} // 0 new, 1 on the stack, 2 done
	var stack []int64
	var found []int64
	var visit func(id int64) bool
	visit = func(id int64) bool {
		state[id] = 1
		stack = append(stack, id)
		for _, k := range kids[id] {
			switch state[k] {
			case 1:
				for i, x := range stack {
					if x == k {
						found = append(append([]int64(nil), stack[i:]...), k)
						return true
					}
				}
			case 0:
				if visit(k) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		return false
	}
	for _, g := range gs {
		if state[g.ID] == 0 && visit(g.ID) {
			return found
		}
	}
	return nil
}

func uniqueName(base string, taken map[string]bool) string {
	n := base
	for i := 2; taken[n]; i++ {
		n = fmt.Sprintf("%s %d", base, i)
	}
	return n
}

// namedCustom is a custom group with its final name.
type namedCustom struct {
	CustomGroup
	name string
}

// customNames gives every usable custom group (id > 0, first of its id) a
// name a client accepts, unique among the groups and never a built-in one,
// and records it in r.customs.
func (r *resolved) customNames(gs []CustomGroup) []namedCustom {
	taken := map[string]bool{}
	var out []namedCustom
	for _, g := range gs {
		if g.ID <= 0 {
			continue
		}
		if _, dup := r.customs[g.ID]; dup {
			r.warns = append(r.warns, fmt.Sprintf("分组「%s」的编号 %d 重复，已跳过", g.Name, g.ID))
			continue
		}
		n := cleanGroupName(g.Name)
		if n == "" {
			n = fmt.Sprintf("分组 %d", g.ID)
		}
		if ReservedGroupName(n) {
			n += " 分组"
		}
		n = uniqueName(n, taken)
		taken[n] = true
		r.customs[g.ID] = n
		out = append(out, namedCustom{g, n})
	}
	return out
}

// customOut is a resolved custom group.
type customOut struct {
	group
	// reachesSelect: it contains 节点选择, directly or through other custom
	// groups, so 节点选择 must not contain it (the clients refuse loops).
	reachesSelect bool
	// inc, exc are the group's Include / Exclude keywords (lower case): the
	// direct twins follow them too (see resolved.withTwinsOf).
	inc, exc []string
}

// customGroups expands the members of the custom groups for this
// subscriber (see model.ProfileGroup): built-ins, whole servers / external
// subscriptions, single nodes, other custom groups, then the nodes picked
// by name. References to anything the subscriber does not get vanish; a
// loop between groups (refused when saving) is cut with a warning.
func (r *resolved) customGroups(cs []namedCustom) []customOut {
	type item struct {
		name  string
		child int64 // custom group id (0 = not a custom group)
	}
	type proxyRef struct {
		Proxy
		ext int64
	}
	var proxies []proxyRef
	for _, x := range r.p.Proxies {
		proxies = append(proxies, proxyRef{x, 0})
	}
	for _, e := range r.p.External {
		for _, x := range e.Proxies {
			proxies = append(proxies, proxyRef{x, e.ID})
		}
	}
	items := map[int64][]item{}
	for _, g := range cs {
		seen := map[string]bool{}
		var l []item
		add := func(n string, child int64) {
			if n != "" && !seen[n] {
				seen[n] = true
				l = append(l, item{n, child})
			}
		}
		for _, m := range g.Members {
			switch m {
			case OutProxy:
				add(GroupSelect, 0)
				continue
			case OutAuto:
				add(GroupAuto, 0)
				continue
			case OutDirect:
				add("DIRECT", 0)
				continue
			case OutBlock:
				add("REJECT", 0)
				continue
			}
			if id, ok := ServerID(m); ok {
				for _, x := range proxies {
					if x.ext == 0 && x.ServerID == id {
						add(x.Name, 0)
					}
				}
			} else if id, ok := ExtID(m); ok {
				for _, x := range proxies {
					if x.ext == id {
						add(x.Name, 0)
					}
				}
			} else if id, ok := NodeMemberID(m); ok {
				for _, x := range proxies {
					if x.NodeID == id {
						add(x.Name, 0)
						break
					}
					if x.TwinNodeID == id && x.Twin != "" { // v0.30: the gateway's direct twin
						add(x.Twin, 0)
						break
					}
					if i := slices.IndexFunc(x.Alts, func(a Alt) bool { return a.NodeID == id && a.Name != "" }); i >= 0 {
						add(x.Alts[i].Name, 0) // 额外中转: the gateway's relay variant
						break
					}
				}
			} else if id, ok := GroupID(m); ok {
				if n, ok := r.customs[id]; ok {
					add(n, id)
				}
			}
		}
		inc, exc := lowerAll(g.Include), lowerAll(g.Exclude)
		if len(inc) > 0 {
			for _, x := range proxies {
				n := strings.ToLower(x.Name)
				if containsAny(n, inc) && !containsAny(n, exc) {
					add(x.Name, 0)
				}
			}
		}
		items[g.ID] = l
	}
	// cut loops: depth-first in profile order, a member pointing back at a
	// group still being visited is dropped
	cut := map[[2]int64]bool{}
	state := map[int64]int{}
	var visit func(id int64)
	visit = func(id int64) {
		state[id] = 1
		for _, it := range items[id] {
			if it.child == 0 {
				continue
			}
			switch state[it.child] {
			case 1:
				cut[[2]int64{id, it.child}] = true
				if it.child == id {
					r.warns = append(r.warns, fmt.Sprintf("分组「%s」不能包含它自己，已去掉", r.customs[id]))
				} else {
					r.warns = append(r.warns, fmt.Sprintf("分组「%s」和「%s」互相包含，已从「%s」里去掉「%s」",
						r.customs[id], r.customs[it.child], r.customs[id], r.customs[it.child]))
				}
			case 0:
				visit(it.child)
			}
		}
		state[id] = 2
	}
	for _, g := range cs {
		if state[g.ID] == 0 {
			visit(g.ID)
		}
	}
	reach := map[int64]bool{}
	done := map[int64]bool{}
	var reaches func(id int64) bool
	reaches = func(id int64) bool {
		if done[id] {
			return reach[id]
		}
		done[id] = true
		for _, it := range items[id] {
			if it.name == GroupSelect || (it.child != 0 && !cut[[2]int64{id, it.child}] && reaches(it.child)) {
				reach[id] = true
				break
			}
		}
		return reach[id]
	}
	var out []customOut
	for _, g := range cs {
		var mem []string
		for _, it := range items[g.ID] {
			if it.child != 0 && cut[[2]int64{g.ID, it.child}] {
				continue
			}
			mem = append(mem, it.name)
		}
		kind := g.Kind
		if !ValidGroupKind(kind) {
			kind = model.GroupKindSelect
		}
		out = append(out, customOut{group{Name: g.name, Kind: kind, Members: mem, DirectFirst: directFirst(g.Members)}, reaches(g.ID),
			lowerAll(g.Include), lowerAll(g.Exclude)})
	}
	return out
}

// directFirst: no node or group is listed before 直连. 拦截 may be: a client
// that cannot have it in the group is left with 直连 all the same.
func directFirst(members []string) bool {
	for _, m := range members {
		if m != OutBlock {
			return m == OutDirect
		}
	}
	return false
}

// NameMatches (v0.19) reports whether a proxy name is auto-included by a
// group's Include / Exclude keywords, the way the rendered group adds it.
func NameMatches(name string, include, exclude []string) bool {
	return model.NameMatches(name, include, exclude)
}

func lowerAll(l []string) []string {
	var out []string
	for _, s := range l {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if model.KeywordIn(s, x) {
			return true
		}
	}
	return false
}

// fit is g with the members a client gets: proxies it kept, groups, DIRECT and
// (unless noReject) REJECT. What is missing never makes it a direct connection
// nobody chose: a group left empty, or with DIRECT moved up to the first place,
// leads to 节点选择, or to 自动选择 where 节点选择 contains it (the clients
// refuse loops). Without any usable node 自动选择 rejects.
func (r *resolved) fit(g group, w *warner, kept map[string]bool, noReject bool) group {
	var mem []string
	reject := false
	for _, m := range g.Members {
		switch {
		case m == "REJECT" && noReject:
			reject = true
		case kept[m] || isGroupOrBuiltin(r, m):
			mem = append(mem, m)
		}
	}
	if reject && len(mem) > 0 {
		w.general("sing-box 的自动测速分组里不能放「拦截 REJECT」，已从分组「%s」里去掉", g.Name)
	}
	to := GroupSelect
	if contains(r.groups[0].Members, g.Name) { // r.groups[0] is 节点选择
		to = GroupAuto
	}
	switch {
	case len(mem) > 0 && (mem[0] != "DIRECT" || g.DirectFirst):
		g.Members = mem
		return g
	case len(mem) > 0:
		w.general("分组「%s」里排在直连前面的节点在这份订阅里用不了，改为先走「%s」", g.Name, to)
		g.Members = []string{to}
		for _, m := range mem {
			if m != to {
				g.Members = append(g.Members, m)
			}
		}
		return g
	case reject: // blocking is all that is left of it
		to = "REJECT"
	case g.Name == GroupAuto:
		w.general("这份订阅里没有可用节点，要走代理的网站会打不开")
		to = "REJECT"
	default:
		w.general("分组「%s」在这份订阅里没有可用节点，改走「%s」", g.Name, to)
	}
	g.Kind, g.Members = model.GroupKindSelect, []string{to}
	return g
}
