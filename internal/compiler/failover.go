package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"switchyard/internal/model"
)

// 备用节点 (v0.16). A device default or a rule whose primary is node:/relay:
// may list ordered backups. Each distinct ordered member list
// [primary, backups...] compiles to ONE sing-box selector outbound tagged
// FailoverTag(members), with the primary as its default; the route (and the
// gateway DNS mirror) points at that selector. The control plane's failover
// controller switches the selector at runtime through the Clash API
// (PUT /proxies/{tag}); nothing here decides health. With no backups the
// output is exactly what it was before v0.16.

// FailoverTagPrefix starts every failover selector tag.
const FailoverTagPrefix = "fo-"

// FastestTagPrefix (v0.20) starts the tag of a selector whose members are
// unordered: the controller picks the lowest latency (自动测速 / 负载均衡
// groups of a 规则方案 on a device). The mode is part of the tag, so it
// survives in the running config.
const FastestTagPrefix = FailoverTagPrefix + "fast-"

// FailoverTag is the selector tag for members (primary first): "fo-" + the
// first 12 hex chars of sha256 over the members' outbound tags joined by
// ",". The tag is hashed (not readable) so it is never mistaken for a node
// or relay tag (RefFromTag reports false), and a changed list gets a new
// tag (sing-box's cache file then has no stale choice for it).
func FailoverTag(members []model.OutboundRef) string {
	tags := make([]string, len(members))
	for i, m := range members {
		tags[i] = outboundTag(m)
	}
	sum := sha256.Sum256([]byte(strings.Join(tags, ",")))
	return FailoverTagPrefix + hex.EncodeToString(sum[:])[:12]
}

// FailoverGroup describes one emitted selector.
type FailoverGroup struct {
	Tag     string              `json:"tag"`
	Members []model.OutboundRef `json:"members"` // primary first, canonical refs
	Fastest bool                `json:"fastest"` // v0.20: lowest latency instead of first healthy
}

// failoverGroups collects the selectors a compile emits (tag → members).
type failoverGroups map[string][]model.OutboundRef

// canonMembers returns [primary, backups...] with canonical node/relay refs.
func canonMembers(primary model.OutboundRef, backups []model.OutboundRef) []model.OutboundRef {
	m := model.Members(primary, backups)
	for i, r := range m {
		if id, ok := r.NodeID(); ok {
			m[i] = model.NodeRef(id)
		} else if id, ok := r.RelayID(); ok {
			m[i] = model.RelayRef(id)
		}
	}
	return m
}

// routeTag is outboundTag(primary) when there are no backups (or the
// primary cannot have any), else the failover selector tag, which is then
// recorded in g (g may be nil: tag only).
func (g failoverGroups) routeTag(primary model.OutboundRef, backups []model.OutboundRef, fastest bool) string {
	if len(backups) == 0 || !primary.IsExit() {
		return outboundTag(primary)
	}
	m := canonMembers(primary, backups)
	tag := FailoverTag(m)
	if fastest {
		tag = FastestTagPrefix + strings.TrimPrefix(tag, FailoverTagPrefix)
	}
	if g != nil {
		g[tag] = m
	}
	return tag
}

// list returns the groups sorted by tag; nil when there are none.
func (g failoverGroups) list() []FailoverGroup {
	if len(g) == 0 {
		return nil
	}
	out := make([]FailoverGroup, 0, len(g))
	for tag, m := range g {
		out = append(out, FailoverGroup{Tag: tag, Members: slices.Clone(m), Fastest: strings.HasPrefix(tag, FastestTagPrefix)})
	}
	slices.SortFunc(out, func(a, b FailoverGroup) int { return strings.Compare(a.Tag, b.Tag) })
	return out
}

// sbSelector is a sing-box selector outbound (field order = output order).
type sbSelector struct {
	Type                      string   `json:"type"`
	Tag                       string   `json:"tag"`
	Outbounds                 []string `json:"outbounds"`
	Default                   string   `json:"default"`
	InterruptExistConnections bool     `json:"interrupt_exist_connections"`
}

// selectorOutbound renders one failover group. interrupt_exist_connections
// cuts the connections of the member switched away from, so clients of a
// dead member reconnect at once (switching back to a recovered primary
// also resets connections).
func selectorOutbound(fg FailoverGroup) sbSelector {
	tags := make([]string, len(fg.Members))
	for i, m := range fg.Members {
		tags[i] = outboundTag(m)
	}
	return sbSelector{Type: "selector", Tag: fg.Tag, Outbounds: tags, Default: tags[0], InterruptExistConnections: true}
}

// setTarget sets a rule's action for primary with optional backups: reject
// for block / drop exactly like setAction, otherwise route to the primary's
// outbound or, with backups, to the failover selector (recorded in g).
func setTarget(r *sbRule, primary model.OutboundRef, backups []model.OutboundRef, fastest bool, g failoverGroups) {
	if len(backups) == 0 || !primary.IsExit() {
		setAction(r, primary)
		return
	}
	r.Action = "route"
	r.Outbound = g.routeTag(primary, backups, fastest)
}

// FailoverGroups lists the failover selectors the compiled config of in
// contains (sorted by Tag); nil when there are none or in does not compile.
// It runs the same compile as Compile, so the dedupe is identical.
func FailoverGroups(in Input) []FailoverGroup {
	_, groups, err := compileFull(in)
	if err != nil {
		return nil
	}
	return groups
}

// CompileWithFailover is Compile plus the failover selectors the config
// contains (as FailoverGroups reports them).
func CompileWithFailover(in Input) ([]byte, []FailoverGroup, error) { return compileFull(in) }

// GroupsFromConfig lists the failover selectors of an already rendered
// sing-box config (sorted by Tag): every "selector" outbound tagged with
// FailoverTagPrefix whose members all map back to node / relay refs. It
// lets the controller pick up the config sing-box actually runs when that
// config was not compiled by this process (a failed boot apply that starts
// the previous config.json). nil when there are none or cfg is not JSON.
func GroupsFromConfig(cfg []byte) []FailoverGroup {
	var doc struct {
		Outbounds []struct {
			Type      string   `json:"type"`
			Tag       string   `json:"tag"`
			Outbounds []string `json:"outbounds"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		return nil
	}
	g := failoverGroups{}
outer:
	for _, o := range doc.Outbounds {
		if o.Type != "selector" || !strings.HasPrefix(o.Tag, FailoverTagPrefix) || len(o.Outbounds) < 2 {
			continue
		}
		m := make([]model.OutboundRef, 0, len(o.Outbounds))
		for _, t := range o.Outbounds {
			r, ok := RefFromTag(t)
			if !ok || !r.IsExit() {
				continue outer
			}
			m = append(m, r)
		}
		g[o.Tag] = m
	}
	return g.list()
}
