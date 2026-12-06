// Package subscribe renders subscriptions for client apps (mihomo / Clash
// Verge Rev, Shadowrocket, Quantumult X, sing-box, plain share links) from
// one client-neutral Profile. It knows nothing about the store or the HTTP
// API; internal/api builds the Profile.
//
// RULE ORDER (docs/plan-servers-subscriptions.md §5.5 / §7.4): our layers
// (profile, then global) always come before every external subscription's
// rules; the final target is always last. Merge enforces this.
package subscribe

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// Render targets.
const (
	TargetClash        = "clash"
	TargetShadowrocket = "shadowrocket"
	TargetQuanX        = "quanx"
	// TargetQuanXNodes (v0.31.1) is the node list of Quantumult X: only the
	// [server_local] lines of TargetQuanX, no sections — what the app takes as
	// a node resource (节点 → 引用/订阅, [server_remote]). A whole config there
	// makes it report "response invalid".
	TargetQuanXNodes = "quanx-nodes"
	TargetSingBox    = "singbox"
	TargetLinks      = "links"
)

// Targets lists every render target.
var Targets = []string{TargetClash, TargetShadowrocket, TargetQuanX, TargetQuanXNodes, TargetSingBox, TargetLinks}

// Rule targets (where a matched connection goes).
const (
	OutProxy  = "proxy"  // the manual "节点选择" group
	OutAuto   = "auto"   // the url-test "自动选择" group
	OutDirect = "direct" // direct
	OutBlock  = "block"  // reject
	OutDrop   = "drop"   // reject silently (clash REJECT-DROP)
)

// Group names shown in the clients.
const (
	GroupSelect = "节点选择"
	GroupAuto   = "自动选择"
)

// Layer names.
const (
	LayerProfile = "profile"
	LayerGlobal  = "global"
	// LayerGlobalPre (v0.11): 前置 global rules, before the profile's own.
	LayerGlobalPre = "pre"
)

// ExternalLayer is the layer name of external subscription id.
func ExternalLayer(id int64) string { return "external:" + strconv.FormatInt(id, 10) }

// ServerTarget / ExtTarget build "server:<id>" / "ext:<id>" targets.
func ServerTarget(id int64) string { return "server:" + strconv.FormatInt(id, 10) }
func ExtTarget(id int64) string    { return "ext:" + strconv.FormatInt(id, 10) }

// GroupTarget (v0.17) builds the "group:<id>" target of a custom group of
// the profile; NodeMember the "node:<id>" member of a custom group.
func GroupTarget(id int64) string { return "group:" + strconv.FormatInt(id, 10) }
func NodeMember(id int64) string  { return "node:" + strconv.FormatInt(id, 10) }

func parseIDTarget(t, prefix string) (int64, bool) {
	s, ok := strings.CutPrefix(t, prefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

// ServerID / ExtID / GroupID / NodeMemberID parse the targets built above.
func ServerID(t string) (int64, bool)     { return parseIDTarget(t, "server:") }
func ExtID(t string) (int64, bool)        { return parseIDTarget(t, "ext:") }
func GroupID(t string) (int64, bool)      { return parseIDTarget(t, "group:") }
func NodeMemberID(t string) (int64, bool) { return parseIDTarget(t, "node:") }

// ValidTarget reports whether t is a syntactically valid rule target.
func ValidTarget(t string) bool {
	switch t {
	case OutProxy, OutAuto, OutDirect, OutBlock, OutDrop:
		return true
	}
	if _, ok := ServerID(t); ok {
		return true
	}
	if _, ok := GroupID(t); ok {
		return true
	}
	_, ok := ExtID(t)
	return ok
}

// Proxy is one node in a subscription.
type Proxy struct {
	Name     string          // unique within the profile (Build dedupes)
	Outbound json.RawMessage // sing-box outbound without "tag"
	Wrapper  json.RawMessage // optional (shadowtls): Outbound is dialled through it
	Link     string          // share link ("" = none; such a proxy is left out of TargetLinks)
	// CertSHA256 is the hex sha256 of the DER certificate of a self-signed
	// server ("" = publicly trusted / unknown). Used to pin in mihomo.
	CertSHA256 string
	ServerID   int64  // own server (0 = external)
	ServerName string // own server name (the group of server:<id>)
	// NodeID (v0.17) is the model.Node id ("node:<id>" members; 0 =
	// unknown); ExtID the external subscription of an external node (0 =
	// own).
	NodeID int64
	ExtID  int64
	Via    *Via // the relay it is dialled through (nil = none), see chain.go
	// Fwd is this node by way of a 转发端口 of Via, for clients that cannot
	// dial through another node (nil = none was planned).
	Fwd *Fwd
	// KeepDirect (v0.29, the exit's 保留直连节点): besides the node by way of
	// Via, the subscription offers the node as it is, its direct twin
	// "<name> · 直连", in the groups chosen by hand only (never in an
	// automatic one). It is left out where the node itself stays direct.
	KeepDirect bool
	// Twin is the name of that twin (set by resolve; "" = none).
	Twin string
	// TwinNodeID (v0.30) is the model.Node id of the gateway's direct twin
	// of this node (0 = none): a custom group member "node:<TwinNodeID>"
	// is Twin.
	TwinNodeID int64
	// Alts (额外中转): the same node by way of other relays of its server,
	// after it and before its direct twin, in the groups chosen by hand
	// only (never 自动选择 / url-test). Only with Via.
	Alts []Alt
	// NoDirect (v0.31 选择节点): a 「· 经 X」 node chosen without its node,
	// on its own: like an alt it goes through Via or its 转发端口, or is
	// left out with a warning — never direct. Only with Via.
	NoDirect bool
}

// Alt is a node by way of an extra relay of its server (Proxy.Alts).
type Alt struct {
	Via *Via // the extra relay
	// Fwd is the node by way of a 转发端口 of that relay (nil = none was
	// planned).
	Fwd *Fwd
	// NodeID is the model.Node id of the gateway's relay variant (0 =
	// none): a custom group member "node:<NodeID>" is this alt.
	NodeID int64
	// Name is set by resolve: "<name> · 经 <relay>", unique.
	Name string
}

// ExtSource is one external subscription merged into the profile.
type ExtSource struct {
	ID      int64
	Name    string // also its group name
	Proxies []Proxy
	Rules   []Rule // already mapped to our targets; Layer is set by Merge
	Final   string // its MATCH target ("" = none)
	// ClashProviders are its rule-providers passed through verbatim to the
	// clash output (name → definition), keyed by the ruleset atom name.
	ClashProviders map[string]map[string]any
}

// Rule is one routing rule with a subscription target.
type Rule struct {
	Layer  string
	Index  int // 0-based index within its layer
	Match  model.RuleMatch
	Target string
	Note   string
}

// Warning is a conversion problem shown in the preview.
type Warning struct {
	Target  string `json:"target"`          // render target
	Layer   string `json:"layer,omitempty"` // "" = not about a rule
	Index   int    `json:"index"`           // rule index within the layer (-1 = n/a)
	Proxy   string `json:"proxy,omitempty"` // proxy name when about a proxy
	Message string `json:"message"`
}

// RuleSetRef is a user rule set (Settings.RuleSets) as seen by renderers.
type RuleSetRef struct {
	Name string
	// SingBox is the rule_set entry for the sing-box output (tag set by the
	// renderer); nil = not available there.
	SingBox map[string]any
	// NoResolve: Clash / Shadowrocket test the set's IP entries only against
	// connections that already have an IP (no local DNS lookup for them).
	NoResolve bool
	// Label is the name shown in warnings ("" = the name); Rules the content
	// of an inline set, to warn about what a client's list cannot carry.
	Label string
	Rules []model.RuleMatch
}

// Profile is everything a renderer needs.
type Profile struct {
	Name     string // subscription name (file name, profile name)
	Proxies  []Proxy
	External []ExtSource
	Rules    []Rule // merged (Merge): profile, global, external…
	Final    string
	// RuleSetURL returns the URL clients fetch a converted rule set from:
	// name is "geosite-<n>", "user-<n>", "rule-<hash>" (QuanXList) or an
	// external provider atom name; format is one of ListFormats.
	RuleSetURL func(name, format string) string
	// GeositeURL / UserRuleSets feed the sing-box output.
	GeositeURL   string
	GeoIPURL     string
	UserRuleSets map[string]RuleSetRef
	// Served reports whether RuleSetURL has the geosite / geoip list tag as a
	// sing-box source file ("json"), so sing-box needs no GitHub for it.
	Served func(tag string) bool
	// TestURL of the url-test groups ("" = https://www.gstatic.com/generate_204).
	TestURL string
	// UpdateHours is the profile update interval written into the configs.
	UpdateHours int
	// Groups (v0.17) are the rule profile's custom groups (自定义分组), in
	// the order the clients show them.
	Groups []CustomGroup
	// GeoIPNoResolve (v0.19, the rule profile's 防 DNS 泄露): GEOIP rules
	// get no-resolve in Clash and Shadowrocket, so a domain is never
	// resolved locally just to test GEOIP. Quantumult X gets the same from
	// a line before its IP rules (quanx.go).
	GeoIPNoResolve bool
	// IPv6Proxy (v0.29, the subscriber's 「我的网络有 IPv6」): Clash takes
	// all of IPv6 into the TUN (no tun.route-address) and Shadowrocket gets
	// ipv6 = true, so IPv6 goes through the rules like IPv4. Off, IPv6 stays
	// outside the TUN: on a network with real IPv6 an app that has an IPv6
	// address without our DNS (its own HTTPDNS, WebRTC) goes out directly.
	// On, a node without IPv6 egress breaks the proxied IPv6 connections.
	// sing-box ignores it: there IPv6 to the internet is refused at once
	// (renderSingBox), which is safe on either kind of network.
	IPv6Proxy bool
}

// MergeInput are the layers of a subscription's rule list.
type MergeInput struct {
	Pre     []Rule // 前置 global rules (v0.11)
	Profile []Rule
	Post    []Rule // 后置 global rules
	Ext     []ExtSource
	Final   string
	// KeepIndex: the caller filled Rule.Index (the stored position, so
	// disabled rules do not shift the numbers); otherwise it is the
	// position in the given list.
	KeepIndex bool
}

// Merge orders the layers: 前置 global, profile, 后置 global, then each
// external source in the given order, and picks the final target: explicit
// final (non-empty) first, then the first external MATCH, then proxy. It
// sets Layer (and Index unless KeepIndex).
func Merge(in MergeInput) ([]Rule, string) {
	var out []Rule
	final, ext := in.Final, in.Ext
	add := func(layer string, rs []Rule, keep bool) {
		for i, r := range rs {
			r.Layer = layer
			if !keep {
				r.Index = i
			}
			out = append(out, r)
		}
	}
	add(LayerGlobalPre, in.Pre, in.KeepIndex)
	add(LayerProfile, in.Profile, in.KeepIndex)
	add(LayerGlobal, in.Post, in.KeepIndex)
	for _, e := range ext {
		add(ExternalLayer(e.ID), e.Rules, false)
	}
	if final == "" {
		for _, e := range ext {
			if e.Final != "" {
				final = e.Final
				break
			}
		}
	}
	if final == "" {
		final = OutProxy
	}
	return out, final
}

// dedupeNames makes proxy names unique ("x", "x 2", …) across own and
// external proxies, in order, never taking a group name (the external
// groups and the custom groups names, v0.17). It returns updated copies.
func (p *Profile) dedupeNames(groupNames []string) {
	seen := map[string]int{}
	for n := range builtinNames() {
		seen[n] = 1
	}
	for _, e := range p.External {
		seen[e.Name]++
	}
	for _, n := range groupNames {
		seen[n]++
	}
	fix := func(n string) string {
		n = plainName(n)
		if n == "" {
			n = "节点"
		}
		base := n
		// the clients' own names (direct, reject, proxy) are taken in any case
		for i := 2; seen[n] > 0 || ReservedGroupName(n); i++ {
			n = fmt.Sprintf("%s %d", base, i)
		}
		seen[n]++
		return n
	}
	for i := range p.Proxies {
		p.Proxies[i].Name = fix(p.Proxies[i].Name)
	}
	for j := range p.External {
		e := &p.External[j]
		ps := append([]Proxy(nil), e.Proxies...)
		for i := range ps {
			ps[i].Name = fix(ps[i].Name)
		}
		e.Proxies = ps
	}
}

// nameTwins names the direct twins (Proxy.KeepDirect) of the own proxies:
// "<name> · 直连", unique among every proxy, group and built-in name, then
// their alts (Proxy.Alts): "<name> · 经 <relay>". The proxies keep their
// names, so what a client has selected stays; the twins are named first,
// so the alts never change their names.
func (p *Profile) nameTwins(groupNames []string) (twins map[string]string, alts map[string][]string) {
	taken := builtinNames()
	for _, n := range groupNames {
		taken[n] = true
	}
	for _, e := range p.External {
		taken[e.Name] = true
		for _, x := range e.Proxies {
			taken[x.Name] = true
		}
	}
	for _, x := range p.Proxies {
		taken[x.Name] = true
	}
	twins = map[string]string{}
	for i := range p.Proxies {
		x := &p.Proxies[i]
		x.Twin = ""
		if !x.KeepDirect || x.Via == nil || x.ExtID != 0 {
			continue
		}
		base := x.Name + model.DirectTwinSuffix // the gateway's twins are named the same (model.DirectTwinName)
		n := base
		for j := 2; taken[n] || ReservedGroupName(n); j++ {
			n = fmt.Sprintf("%s %d", base, j)
		}
		taken[n] = true
		x.Twin, twins[x.Name] = n, n
	}
	alts = map[string][]string{}
	for i := range p.Proxies {
		x := &p.Proxies[i]
		if len(x.Alts) == 0 {
			continue
		}
		x.Alts = append([]Alt(nil), x.Alts...) // the caller's profile keeps its own
		for j := range x.Alts {
			a := &x.Alts[j]
			a.Name = ""
			if x.Via == nil || x.ExtID != 0 || a.Via == nil {
				continue
			}
			base := model.ViaTwinName(x.Name, a.Via.Name) // as the gateway's relay variants
			n := base
			for k := 2; taken[n] || ReservedGroupName(n); k++ {
				n = fmt.Sprintf("%s %d", base, k)
			}
			taken[n] = true
			a.Name = n
			alts[x.Name] = append(alts[x.Name], n)
		}
	}
	return twins, alts
}

// extrasOf are the names that follow proxy n in the groups chosen by
// hand: its alts, then its direct twin.
func (r *resolved) extrasOf(n string) []string {
	out := r.alts[n]
	if t, ok := r.twins[n]; ok {
		out = append(append([]string(nil), out...), t)
	}
	return out
}

// withTwins is names with the alts and the direct twin of each right
// after it.
func (r *resolved) withTwins(names []string) []string {
	if len(r.twins) == 0 && len(r.alts) == 0 {
		return names
	}
	var out []string
	for _, n := range names {
		out = append(out, n)
		for _, t := range r.extrasOf(n) {
			if !contains(names, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

// withTwinsOf is the members of custom group g with the direct twins (and
// alts) that fit its keywords: a twin the Exclude keywords match stays out
// (Exclude 「直连」 keeps them all out), and with Include keywords a twin
// they match comes in even when its node does not (Include 「直连」 makes a
// group of direct nodes, Include a relay's name one of the nodes by way of
// it).
func (r *resolved) withTwinsOf(g customOut) []string {
	if len(r.twins) == 0 && len(r.alts) == 0 {
		return g.Members
	}
	var out []string
	has := func(n string) bool { return contains(out, n) || contains(g.Members, n) }
	for _, n := range g.Members {
		out = append(out, n)
		for _, t := range r.extrasOf(n) {
			if !has(t) && !containsAny(strings.ToLower(t), g.exc) {
				out = append(out, t)
			}
		}
	}
	if len(g.inc) > 0 {
		// alts come in by keyword only when the keywords match no node
		// at all (Include 「丽萨」 for the nodes by way of 丽萨美国), as on
		// the gateway: a region keyword like 「美国」 would otherwise also
		// match the relay part of another country's 「… · 经 丽萨美国」
		alts := true
		for _, n := range r.allNames {
			if ln := strings.ToLower(n); containsAny(ln, g.inc) && !containsAny(ln, g.exc) {
				alts = false
			}
		}
		for _, n := range r.allNames {
			for _, t := range r.extrasOf(n) {
				if !alts && t != r.twins[n] {
					continue
				}
				if lt := strings.ToLower(t); !has(t) && containsAny(lt, g.inc) && !containsAny(lt, g.exc) {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// isTwin reports whether n is the name of a direct twin or an alt.
func (r *resolved) isTwin(n string) bool {
	for _, t := range r.twins {
		if t == n {
			return true
		}
	}
	for _, l := range r.alts {
		if contains(l, n) {
			return true
		}
	}
	return false
}

// group is a resolved proxy group.
type group struct {
	Name    string
	Kind    string // select | url-test | fallback | load-balance (v0.17)
	Members []string
	// DirectFirst: the user put 直连 before all nodes and groups of a custom
	// group.
	DirectFirst bool
}

// resolved is the profile with names deduped and groups computed.
type resolved struct {
	p          Profile
	groups     []group
	groupNames map[string]bool  // every group name
	servers    map[int64]string // server id → group name (only referenced ones)
	exts       map[int64]string // ext id → group name
	customs    map[int64]string // custom group id → name (v0.17)
	allNames   []string
	// twins: proxy name → name of its direct twin (Proxy.KeepDirect).
	twins map[string]string
	// alts: proxy name → names of its alts (Proxy.Alts), in order.
	alts map[string][]string
	// warns are general warnings found while resolving (custom groups).
	warns []string
}

func resolve(p Profile) *resolved {
	p.Proxies = append([]Proxy(nil), p.Proxies...)
	p.External = append([]ExtSource(nil), p.External...)
	r := &resolved{servers: map[int64]string{}, exts: map[int64]string{}, customs: map[int64]string{}, groupNames: map[string]bool{}}
	// v0.17: custom group names first (they are the user's choice), then
	// the external groups avoid them, then the proxies avoid both.
	customs := r.customNames(p.Groups)
	taken := builtinNames()
	var groupNames []string
	for _, c := range customs {
		taken[c.name] = true
		groupNames = append(groupNames, c.name)
	}
	for j := range p.External {
		e := &p.External[j]
		// v0.17: an external group name begins its line in Shadowrocket too
		e.Name = cleanGroupName(e.Name)
		if e.Name == "" || taken[e.Name] || ReservedGroupName(e.Name) {
			e.Name = uniqueName(fmt.Sprintf("外部订阅 %d", e.ID), taken)
		}
		taken[e.Name] = true
	}
	p.dedupeNames(groupNames)
	r.twins, r.alts = p.nameTwins(groupNames)
	r.p = p
	var own, all []string
	byServer := map[int64][]string{}
	var serverOrder []int64
	for _, x := range p.Proxies {
		own = append(own, x.Name)
		if x.ServerID > 0 {
			if _, ok := byServer[x.ServerID]; !ok {
				serverOrder = append(serverOrder, x.ServerID)
			}
			byServer[x.ServerID] = append(byServer[x.ServerID], x.Name)
		}
	}
	all = append(all, own...)
	for _, e := range p.External {
		for _, x := range e.Proxies {
			all = append(all, x.Name)
		}
	}
	r.allNames = all
	// referenced server groups
	refServers := map[int64]bool{}
	check := func(t string) {
		if id, ok := ServerID(t); ok {
			refServers[id] = true
		}
	}
	for _, x := range p.Rules {
		check(x.Target)
	}
	check(p.Final)
	custom := r.customGroups(customs)
	sel := []string{GroupAuto}
	for _, g := range custom {
		if !g.reachesSelect {
			sel = append(sel, g.Name)
		}
	}
	for _, e := range p.External {
		if len(e.Proxies) > 0 {
			r.exts[e.ID] = e.Name
			sel = append(sel, e.Name)
		}
	}
	sel = append(sel, r.withTwins(own)...)
	sel = append(sel, "DIRECT")
	r.groups = append(r.groups, group{GroupSelect, "select", sel, false}, group{GroupAuto, "url-test", all, false})
	used := map[string]bool{GroupSelect: true, GroupAuto: true}
	for _, g := range custom {
		if g.Kind == model.GroupKindSelect {
			g.Members = r.withTwinsOf(g)
		}
		r.groups = append(r.groups, g.group)
		used[g.Name] = true
	}
	for _, e := range p.External {
		if len(e.Proxies) > 0 {
			used[e.Name] = true
		}
	}
	for _, id := range serverOrder {
		if !refServers[id] {
			continue
		}
		name := ""
		for _, x := range p.Proxies {
			if x.ServerID == id {
				name = cleanGroupName(x.ServerName)
				break
			}
		}
		if name == "" || used[name] || contains(all, name) || r.isTwin(name) || ReservedGroupName(name) {
			busy := map[string]bool{}
			for n := range used {
				busy[n] = true
			}
			for _, n := range all {
				busy[n] = true
			}
			for _, n := range r.twins {
				busy[n] = true
			}
			for _, l := range r.alts {
				for _, n := range l {
					busy[n] = true
				}
			}
			name = uniqueName(fmt.Sprintf("服务器 %d", id), busy)
		}
		used[name] = true
		r.servers[id] = name
		r.groups = append(r.groups, group{name, "select", r.withTwins(byServer[id]), false})
	}
	for _, e := range p.External {
		if len(e.Proxies) == 0 {
			continue
		}
		var m []string
		for _, x := range e.Proxies {
			m = append(m, x.Name)
		}
		r.groups = append(r.groups, group{e.Name, "select", m, false})
	}
	for _, g := range r.groups {
		r.groupNames[g.Name] = true
	}
	return r
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// policy maps a rule target to the policy name of a client. ok=false when
// the target cannot be expressed (unknown server / external without
// proxies); the caller falls back to the select group with a warning.
func (r *resolved) policy(t, direct, reject, drop string) (string, bool) {
	switch t {
	case OutProxy:
		return GroupSelect, true
	case OutAuto:
		return GroupAuto, true
	case OutDirect:
		return direct, true
	case OutBlock:
		return reject, true
	case OutDrop:
		return drop, true
	}
	if id, ok := ServerID(t); ok {
		if n, ok := r.servers[id]; ok {
			return n, true
		}
		return GroupSelect, false
	}
	if id, ok := ExtID(t); ok {
		if n, ok := r.exts[id]; ok {
			return n, true
		}
		return GroupSelect, false
	}
	if id, ok := GroupID(t); ok {
		if n, ok := r.customs[id]; ok {
			return n, true
		}
		return GroupSelect, false
	}
	return GroupSelect, false
}

// targetLabel is how warnings name rule target t: a custom group by its
// name (v0.17), everything else as is.
func (r *resolved) targetLabel(t string) string {
	if id, ok := GroupID(t); ok {
		if n, ok := r.customs[id]; ok {
			return "分组「" + n + "」"
		}
		return "已删除的分组（" + t + "）"
	}
	return t
}

func (r *resolved) testURL() string {
	if r.p.TestURL != "" {
		return r.p.TestURL
	}
	return "https://www.gstatic.com/generate_204"
}

func (r *resolved) updateHours() int {
	if r.p.UpdateHours > 0 {
		return r.p.UpdateHours
	}
	return 12
}

// Render renders p for target.
func Render(p Profile, target string) (body []byte, contentType string, warns []Warning, err error) {
	r := resolve(p)
	w := &warner{target: target}
	if target != TargetLinks {
		for _, m := range r.warns {
			w.general("%s", m)
		}
	}
	switch target {
	case TargetClash:
		body, err = renderClash(r, w)
		contentType = "text/yaml; charset=utf-8"
	case TargetShadowrocket:
		body = renderShadowrocket(r, w)
		contentType = "text/plain; charset=utf-8"
	case TargetQuanX:
		body = renderQuanX(r, w)
		contentType = "text/plain; charset=utf-8"
	case TargetQuanXNodes:
		body = renderQuanXNodes(r, w)
		contentType = "text/plain; charset=utf-8"
	case TargetSingBox:
		body, err = renderSingBox(r, w)
		contentType = "application/json; charset=utf-8"
	case TargetLinks:
		body = renderLinks(r, w)
		contentType = "text/plain; charset=utf-8"
	default:
		return nil, "", nil, fmt.Errorf("未知的订阅格式 %q", target)
	}
	return body, contentType, w.list, err
}

type warner struct {
	target string
	list   []Warning
	sets   map[string]bool // user rule sets warnSets has looked at
}

func (w *warner) rule(r Rule, format string, a ...any) {
	w.list = append(w.list, Warning{Target: w.target, Layer: r.Layer, Index: r.Index, Message: fmt.Sprintf(format, a...)})
}

func (w *warner) proxy(name, format string, a ...any) {
	w.list = append(w.list, Warning{Target: w.target, Index: -1, Proxy: name, Message: fmt.Sprintf(format, a...)})
}

func (w *warner) general(format string, a ...any) {
	w.list = append(w.list, Warning{Target: w.target, Index: -1, Message: fmt.Sprintf(format, a...)})
}

// DetectTarget picks a target from a User-Agent; "" = unknown. Quantumult X
// sends the same User-Agent for a config (配置文件 → 下载) and a node resource
// (节点 → 引用/订阅); a link without a format is taken as the latter, like
// Shadowrocket's and every panel's: the config has its own /quanx link.
func DetectTarget(ua string) string {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "shadowrocket"):
		return TargetLinks // Shadowrocket subscriptions are node lists; the .conf is a separate URL
	case strings.Contains(u, "quantumult"):
		return TargetQuanXNodes
	case strings.Contains(u, "sing-box"), strings.Contains(u, "sfi/"), strings.Contains(u, "sfa/"), strings.Contains(u, "sfm/"):
		return TargetSingBox
	case strings.Contains(u, "clash"), strings.Contains(u, "mihomo"), strings.Contains(u, "stash"), strings.Contains(u, "meta"):
		return TargetClash
	case strings.Contains(u, "v2rayn"), strings.Contains(u, "v2rayng"), strings.Contains(u, "nekobox"), strings.Contains(u, "hiddify"):
		return TargetLinks
	}
	return ""
}
