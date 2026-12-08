package compiler

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/dnsspec"
	"switchyard/internal/model"
)

// Gateway (v0.5 旁路由) part of the config: a tun inbound capturing forwarded
// LAN traffic (auto_route + auto_redirect), per-device rules matched by
// source IP / MAC, an unknown-client layer scoped to the LAN CIDRs, and DNS
// rules that resolve node-routed domains through that node (anti-pollution).
// See docs/API.md "旁路由 / gateway mode (v0.5)".

const tunTag = model.GatewayInboundTag

type gatewayPlan struct {
	tun          sbInbound
	rules        []sbRule
	dnsRules     []sbDNSRule
	dnsServers   []sbDNSServer
	findNeighbor bool
	refs         []model.OutboundRef // outbounds referenced (node emission)
	geosites     []string
	geoips       []string
	ruleSets     []string // v0.9 user rule-set names
}

// planGateway builds the gateway part; problems are added to v.
func planGateway(v *validator, in Input, emittedByID map[int64][]model.Rule, nodes map[int64]model.Node, sets userSets, groups failoverGroups) *gatewayPlan {
	g := in.Settings.Gateway
	model.FillGatewayDefaults(&g)
	p := &gatewayPlan{}

	tunAddr, err := netip.ParsePrefix(strings.TrimSpace(g.TunAddress))
	if err != nil || !tunAddr.Addr().Is4() || tunAddr.Bits() < 24 || tunAddr.Bits() > 30 {
		v.add("旁路由: tun 地址 %q 无效（IPv4 网段，24-30 位）", g.TunAddress)
	}
	p.tun = sbInbound{Type: "tun", Tag: tunTag, InterfaceName: model.GatewayTunInterface,
		Address: []string{strings.TrimSpace(g.TunAddress), model.GatewayTunInet6}, MTU: model.GatewayTunMTU,
		AutoRoute: true, AutoRedirect: true, StrictRoute: true,
		// Mandatory: without it the host's own traffic (switchyard itself,
		// apt, …) is captured through the nft output chain.
		ExcludeUIDRange: []string{"0:4294967294"}}

	switch g.UnknownPolicy {
	case model.UnknownAllow, model.UnknownBlock:
	default:
		v.add("旁路由: 未知设备策略 %q 无效（allow 或 block）", g.UnknownPolicy)
	}
	v.checkRef("旁路由: 未知设备默认出口", g.UnknownOutbound, nodes)

	var lan []string
	for _, c := range in.Gateway.LANCIDRs {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(c))
		if err != nil {
			v.add("旁路由: 局域网网段 %q 无效", c)
			continue
		}
		lan = append(lan, pfx.Masked().String())
	}

	// Rules to mirror into dns.rules, in route order.
	type mirror struct {
		src      func(*sbDNSRule)
		rule     *model.Rule       // nil = fallback
		fallback model.OutboundRef // for fallbacks
		// fallbackBackups (v0.16): the fallback's 备用节点 (device default).
		fallbackBackups []model.OutboundRef
		reject          bool // disabled device
	}
	var mirrors []mirror

	p.rules = []sbRule{
		{Inbound: []string{tunTag}, Action: "sniff"},
		{Inbound: []string{tunTag}, Protocol: []string{"dns"}, Action: "hijack-dns"},
	}
	// ref records an outbound and its 备用节点 (v0.16) for node emission.
	ref := func(r model.OutboundRef, backups ...model.OutboundRef) {
		p.refs = append(p.refs, r)
		p.refs = append(p.refs, backups...)
	}
	addGeo := func(r model.Rule) {
		gs, gi := r.Match.GeoNames()
		p.geosites = append(p.geosites, gs...)
		p.geoips = append(p.geoips, gi...)
		p.ruleSets = append(p.ruleSets, r.Match.RuleSetNames()...)
	}

	devs := slices.Clone(in.Devices)
	slices.SortStableFunc(devs, func(a, b model.Device) int { return cmpInt64(a.ID, b.ID) })

	type pass struct {
		label string
		ids   func(model.Device) []string
		set   func(*sbRule, []string)
		setD  func(*sbDNSRule, []string)
	}
	passes := []pass{
		{"IP", func(d model.Device) []string {
			var out []string
			for _, s := range d.SourceIPs {
				pfx, err := model.SourcePrefix(s)
				if err != nil {
					v.add("设备 %s: %v", deviceLabel(d), err)
					continue
				}
				out = append(out, pfx.String())
			}
			return out
		}, func(r *sbRule, x []string) { r.SourceIPCIDR = x }, func(r *sbDNSRule, x []string) { r.SourceIPCIDR = x }},
		{"MAC", func(d model.Device) []string {
			var out []string
			for _, s := range d.SourceMACs {
				m, err := model.NormalizeMAC(s)
				if err != nil {
					v.add("设备 %s: %v", deviceLabel(d), err)
					continue
				}
				out = append(out, m)
			}
			return out
		}, func(r *sbRule, x []string) { r.SourceMACAddress = x }, func(r *sbDNSRule, x []string) { r.SourceMACAddress = x }},
	}
	for pi, ps := range passes {
		for _, d := range devs {
			ids := ps.ids(d)
			if len(ids) == 0 {
				continue
			}
			if pi == 1 {
				p.findNeighbor = true
			}
			setD := func(r *sbDNSRule) { ps.setD(r, ids) }
			if !d.Enabled {
				r := sbRule{Inbound: []string{tunTag}, Action: "reject"}
				ps.set(&r, ids)
				p.rules = append(p.rules, r)
				mirrors = append(mirrors, mirror{src: setD, reject: true})
				continue
			}
			for _, er := range emittedByID[d.ID] {
				er := er
				scope := sbRule{Inbound: []string{tunTag}}
				ps.set(&scope, ids)
				p.rules = append(p.rules, scopedRule(scope, er, sets, groups))
				ref(er.Outbound, er.Backups...)
				addGeo(er)
				mirrors = append(mirrors, mirror{src: setD, rule: &er})
			}
			fb := sbRule{Inbound: []string{tunTag}}
			ps.set(&fb, ids)
			setTarget(&fb, d.DefaultOutbound, d.BackupOutbounds, false, groups)
			p.rules = append(p.rules, fb)
			ref(d.DefaultOutbound, d.BackupOutbounds...)
			mirrors = append(mirrors, mirror{src: setD, fallback: d.DefaultOutbound, fallbackBackups: d.BackupOutbounds})
		}
	}

	// Unknown-client layer (LAN sources matching no device).
	setLAN := func(r *sbRule) {
		if len(lan) > 0 {
			r.SourceIPCIDR = lan
		}
	}
	setLAND := func(r *sbDNSRule) {
		if len(lan) > 0 {
			r.SourceIPCIDR = lan
		}
	}
	if g.UnknownPolicy == model.UnknownBlock {
		r := sbRule{Inbound: []string{tunTag}, Action: "reject"}
		setLAN(&r)
		p.rules = append(p.rules, r)
	} else {
		// 未登记设备 get every global rule: 前置 first, then 后置 (v0.11)
		pre, post := model.SplitGlobal(in.GlobalRules)
		for _, gr := range append(pre, post...) {
			if !gr.Enabled {
				continue
			}
			gr := gr
			scope := sbRule{Inbound: []string{tunTag}}
			setLAN(&scope)
			p.rules = append(p.rules, scopedRule(scope, gr, sets, groups))
			ref(gr.Outbound, gr.Backups...)
			addGeo(gr)
			mirrors = append(mirrors, mirror{src: setLAND, rule: &gr})
		}
		fb := sbRule{Inbound: []string{tunTag}}
		setLAN(&fb)
		setAction(&fb, g.UnknownOutbound)
		p.rules = append(p.rules, fb)
		ref(g.UnknownOutbound)
		mirrors = append(mirrors, mirror{src: setLAND, fallback: g.UnknownOutbound})
	}
	// Captured traffic from outside the LAN CIDRs (e.g. containers on this
	// host): always direct, never blocked.
	p.rules = append(p.rules, sbRule{Inbound: []string{tunTag}, Action: "route", Outbound: "direct"})

	// DNS rules + per-node DNS servers.
	// Used chained outbounds: nodes (dns-via-node-N, detour node-N — itself
	// possibly chained through a relay) and relays used as an exit
	// (dns-via-relay-N, detour relay-N).
	usedNodes := map[int64]bool{}
	usedRelays := map[int64]bool{}
	// v0.16: a target with 备用节点 resolves through its failover selector
	// (dns-via-fo-…, detour fo-…), so DNS follows the active member and
	// never falls back to dns-direct when every member is down.
	usedGroups := map[string]bool{}
	server := func(ref model.OutboundRef, backups []model.OutboundRef, fastest bool) string {
		if len(backups) > 0 && ref.IsExit() {
			tag := groups.routeTag(ref, backups, fastest)
			usedGroups[tag] = true
			return "dns-via-" + tag
		}
		if id, ok := ref.NodeID(); ok {
			usedNodes[id] = true
			return dnsViaTag(id)
		}
		if id, ok := ref.RelayID(); ok {
			usedRelays[id] = true
			return dnsViaRelayTag(id)
		}
		return dnsDirectTag
	}
	// v0.19: a direct / block mirror whose port / network conditions are
	// dropped over-approximates; it must not answer domains that a later
	// node / relay / failover rule of the same source resolves through
	// that exit (polluted local answer, broken routing). Such mirrors are
	// skipped (dnsNever, like the v0.9-shape case).
	skip := make([]bool, len(mirrors))
	for i, m := range mirrors {
		if m.rule == nil || m.rule.Outbound.IsExit() || v9Shaped(m.rule.Match) || !dnsLossy(m.rule.Match) {
			continue
		}
		mine, ok := dnsMirrorRule(m.rule.Match, m.src, sets, false)
		if !ok {
			continue
		}
		for _, later := range mirrors[i+1:] {
			if later.rule == nil {
				// the source's own fallback (mirrors are contiguous per
				// source and end with it): a node / relay / failover
				// default resolves every remaining domain through that
				// exit, so it overlaps this mirror like an inverted rule.
				if !later.reject && later.fallback.IsExit() {
					skip[i] = true
				}
				break
			}
			if !later.rule.Outbound.IsExit() {
				continue
			}
			theirs, ok := dnsMirrorRule(later.rule.Match, later.src, sets, false)
			if ok && dnsDomainsOverlap(domainItemsOf(mine), domainItemsOf(theirs)) {
				skip[i] = true
				break
			}
		}
	}
	for mi, m := range mirrors {
		if skip[mi] {
			continue
		}
		switch {
		case m.reject:
			r := sbDNSRule{Inbound: []string{tunTag}, Action: "route", Server: dnsDirectTag}
			m.src(&r)
			p.dnsRules = append(p.dnsRules, r)
		case m.rule != nil:
			// Node/relay outbounds over-approximate (every domain the route
			// rule may send there resolves through it). Direct/block rules
			// using v0.9 conditions under-approximate, so an over-wide
			// dns-direct mirror (e.g. "google.com + QUIC → block") cannot
			// shadow a later node rule. Plain v0.8-shape rules keep the
			// v0.8 output (port / network dropped).
			_, viaNode := m.rule.Outbound.NodeID()
			_, viaRelay := m.rule.Outbound.RelayID()
			under := !viaNode && !viaRelay && v9Shaped(m.rule.Match)
			r, ok := dnsMirrorRule(m.rule.Match, m.src, sets, under)
			if !ok {
				continue // nothing domain-shaped to match before resolution
			}
			r.Action, r.Server = "route", server(m.rule.Outbound, m.rule.Backups, m.rule.Fastest)
			p.dnsRules = append(p.dnsRules, r)
		default:
			// Fallback: node → resolve through it; direct/block → dns-direct
			// (also stops later layers' DNS rules from applying to this
			// source, mirroring the route fallback).
			r := sbDNSRule{Inbound: []string{tunTag}, Action: "route", Server: server(m.fallback, m.fallbackBackups, false)}
			m.src(&r)
			p.dnsRules = append(p.dnsRules, r)
		}
	}
	// Trailing dns-direct rules are redundant with dns.final; drop them.
	for len(p.dnsRules) > 0 && p.dnsRules[len(p.dnsRules)-1].Server == dnsDirectTag {
		p.dnsRules = p.dnsRules[:len(p.dnsRules)-1]
	}
	// v0.19 只返回 IPv4 地址: captured clients get no AAAA answers, so a
	// dual-stack client cannot leave over native IPv6 around the gateway.
	if g.DNSIPv4Only {
		p.dnsRules = append([]sbDNSRule{{Inbound: []string{tunTag}, QueryType: []string{"AAAA"},
			Action: "predefined", Rcode: "NOERROR"}}, p.dnsRules...)
	}
	// v0.34 本地解析: the records' answers come before everything else
	// (dnsIpv4Only, device / profile mirrors, unknown-client layer). They
	// have no server, so the trailing dns-direct trim above is unaffected.
	// g.LocalDNS is canonical here (compileFull normalised it).
	if loc := localDNSRules(g.LocalDNS, tunTag); len(loc) > 0 {
		p.dnsRules = append(loc, p.dnsRules...)
	}
	ids := make([]int64, 0, len(usedNodes))
	for id := range usedNodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	rids := make([]int64, 0, len(usedRelays))
	for id := range usedRelays {
		rids = append(rids, id)
	}
	slices.Sort(rids)
	type via struct{ tag, detour string }
	var vias []via
	for _, id := range ids {
		vias = append(vias, via{dnsViaTag(id), "node-" + strconv.FormatInt(id, 10)})
	}
	for _, id := range rids {
		vias = append(vias, via{dnsViaRelayTag(id), relayTag(id)})
	}
	gtags := make([]string, 0, len(usedGroups))
	for tag := range usedGroups {
		gtags = append(gtags, tag)
	}
	slices.Sort(gtags)
	for _, tag := range gtags {
		vias = append(vias, via{"dns-via-" + tag, tag})
	}
	for _, x := range vias {
		srv, err := remoteDNSServer(g.RemoteDNS, x.tag, x.detour)
		if err != nil {
			v.add("旁路由: 远程 DNS %q 无效: %v", g.RemoteDNS, err)
			break
		}
		p.dnsServers = append(p.dnsServers, srv)
	}
	return p
}

// v9Shaped reports whether m uses anything a v0.8 rule could not
// (invert, logical, source conditions, user rule sets, protocol / client /
// IP version).
func v9Shaped(m model.RuleMatch) bool {
	return m.NeedsWrap() || len(m.RuleSet)+len(m.Protocol)+len(m.Client) > 0 || m.IPVersion != 0
}

// dnsLossy reports whether a v0.8-shape rule has conditions its DNS mirror
// drops (port, port range, network).
func dnsLossy(m model.RuleMatch) bool {
	return len(m.Port)+len(m.PortRange) > 0 || m.Network != ""
}

// dnsItems are the domain-shaped items of a DNS mirror rule (any depth).
type dnsItems struct {
	domain, suffix, keyword, regex, set []string
	invert                              bool // an inverted part: matches unknown domains
}

func domainItemsOf(r sbDNSRule) dnsItems {
	var x dnsItems
	var walk func(sbDNSRule)
	walk = func(r sbDNSRule) {
		x.invert = x.invert || r.Invert
		x.domain = append(x.domain, r.Domain...)
		x.suffix = append(x.suffix, r.DomainSuffix...)
		x.keyword = append(x.keyword, r.DomainKeyword...)
		x.regex = append(x.regex, r.DomainRegex...)
		x.set = append(x.set, r.RuleSet...)
		for _, c := range r.Rules {
			walk(c)
		}
	}
	walk(r)
	return x
}

func (x dnsItems) empty() bool {
	return len(x.domain)+len(x.suffix)+len(x.keyword)+len(x.regex)+len(x.set) == 0
}

// dnsDomainsOverlap reports whether two mirrors may answer a common domain.
// Plain domains and suffixes are compared exactly (a suffix covers its
// subdomains); keywords, regexes and inverted parts count as overlapping
// anything (a keyword can appear in a subdomain of any name); rule sets
// (geosite, user sets) only by equal name, since their content is not
// known here.
func dnsDomainsOverlap(a, b dnsItems) bool {
	if a.empty() || b.empty() {
		return false
	}
	if a.invert || b.invert || len(a.regex)+len(a.keyword) > 0 || len(b.regex)+len(b.keyword) > 0 {
		return true
	}
	for _, s := range a.set {
		if slices.Contains(b.set, s) {
			return true
		}
	}
	return namesOverlap(a, b) || namesOverlap(b, a)
}

// namesOverlap checks a's domains / suffixes against b's names.
func namesOverlap(a, b dnsItems) bool {
	names := append(append([]string(nil), b.domain...), b.suffix...)
	for _, d := range a.domain {
		if slices.Contains(b.domain, d) {
			return true
		}
	}
	for _, s := range a.suffix {
		for _, n := range names {
			if n == s || strings.HasSuffix(n, "."+s) {
				return true
			}
		}
	}
	return false
}

// dnsMirrorRule mirrors a route rule into a DNS rule (without action /
// server): the rule's domains are resolved through the rule's outbound, so
// a node-routed domain never gets a polluted local answer.
//
// A plain rule (no invert / logical / source condition / user rule set)
// gets the scope merged in, exactly the pre-v0.9 output. Anything else is
// wrapped as logical AND(scope, match) like the route rule (scoped).
//
// Conditions that cannot be known when the query is made (destination IP,
// ports, network, protocol / client, IP version) are approximated so the
// mirror matches at least every domain the route rule can send to its
// outbound (dropped, as port / network always were; under an invert they
// make the inverted part never match). under=true asks for the opposite
// (only queries the rule surely matches), used for direct / block rules. ok is false when nothing
// domain-shaped is left (IP-only rule, or the approximation is "always" /
// "never"): no DNS rule.
func dnsMirrorRule(m model.RuleMatch, src func(*sbDNSRule), sets userSets, under bool) (sbDNSRule, bool) {
	inner, v := dnsMatch(m, sets, under)
	if v != dnsCond || !dnsHasDomain(inner) {
		return sbDNSRule{}, false
	}
	scope := sbDNSRule{Inbound: []string{tunTag}}
	src(&scope)
	if !m.NeedsWrap() && len(m.RuleSet) == 0 {
		inner.Inbound = scope.Inbound
		inner.SourceIPCIDR = scope.SourceIPCIDR
		inner.SourceMACAddress = scope.SourceMACAddress
		return inner, true
	}
	return sbDNSRule{Type: "logical", Mode: model.LogicalAnd, Rules: []sbDNSRule{scope, inner}}, true
}

// dnsVal is the result kind of dnsMatch.
type dnsVal int

const (
	dnsCond   dnsVal = iota // the returned rule
	dnsAlways               // matches every query
	dnsNever                // matches no query
)

// dnsMatch converts m into a headless DNS match. under=false asks for an
// over-approximation (every query whose connection m can match is matched),
// under=true for an under-approximation (used beneath an invert).
func dnsMatch(m model.RuleMatch, sets userSets, under bool) (sbDNSRule, dnsVal) {
	if m.Invert {
		under = !under
	}
	var r sbDNSRule
	v := dnsCond
	if m.Logical != nil {
		r, v = dnsLogical(*m.Logical, sets, under)
	} else {
		r, v = dnsLeaf(m, sets, under)
	}
	if m.Invert {
		switch v {
		case dnsAlways:
			v = dnsNever
		case dnsNever:
			v = dnsAlways
		default:
			r.Invert = !r.Invert
		}
	}
	return r, v
}

func dnsLogical(lg model.LogicalMatch, sets userSets, under bool) (sbDNSRule, dnsVal) {
	and := lg.Mode != model.LogicalOr
	// AND: a "never" child decides, "always" children drop out; OR: dual.
	decide, neutral := dnsNever, dnsAlways
	if !and {
		decide, neutral = dnsAlways, dnsNever
	}
	var kids []sbDNSRule
	for _, c := range lg.Rules {
		cr, cv := dnsMatch(c, sets, under)
		switch cv {
		case decide:
			return sbDNSRule{}, decide
		case neutral:
			continue
		}
		kids = append(kids, cr)
	}
	switch len(kids) {
	case 0:
		return sbDNSRule{}, neutral
	case 1:
		return kids[0], dnsCond
	}
	return sbDNSRule{Type: "logical", Mode: lg.Mode, Rules: kids}, dnsCond
}

// dnsLeaf converts a default rule: (destination OR-group) && (source IP
// OR-group) && unknowable conditions. Destination IP items are an OR
// alternative of the domain items: dropped when domain items exist (as
// before v0.9), otherwise the group is unknowable. The same goes for the IP
// half of a user rule set (userSets.dnsTag).
func dnsLeaf(m model.RuleMatch, sets userSets, under bool) (sbDNSRule, dnsVal) {
	r := sbDNSRule{Domain: lowerAll(m.Domain), DomainSuffix: lowerAll(m.DomainSuffix),
		DomainKeyword: lowerAll(m.DomainKeyword), DomainRegex: m.DomainRegex,
		SourceIPCIDR: m.SourceIPCIDR, SourceIPIsPrivate: m.SourceIPIsPrivate}
	for _, gs := range m.Geosite {
		r.RuleSet = append(r.RuleSet, "geosite-"+gs)
	}
	ipDest := len(m.GeoIP)+len(m.IPCIDR) > 0 || m.IPIsPrivate
	for _, n := range m.RuleSet {
		if tag := sets.dnsTag(n, under); tag != "" {
			r.RuleSet = append(r.RuleSet, tag)
		} else {
			ipDest = true
		}
	}
	unknowable := (ipDest && !dnsHasDomain(r)) ||
		len(m.Port)+len(m.PortRange)+len(m.SourcePort)+len(m.SourcePortRange)+len(m.Protocol)+len(m.Client) > 0 ||
		m.Network != "" || m.IPVersion != 0
	if unknowable && under {
		return sbDNSRule{}, dnsNever
	}
	if !dnsHasDomain(r) && len(r.SourceIPCIDR) == 0 && !r.SourceIPIsPrivate {
		return sbDNSRule{}, dnsAlways
	}
	return r, dnsCond
}

// dnsHasDomain reports whether r (at any depth) has a domain / rule-set item.
func dnsHasDomain(r sbDNSRule) bool {
	if len(r.Domain)+len(r.DomainSuffix)+len(r.DomainKeyword)+len(r.DomainRegex)+len(r.RuleSet) > 0 {
		return true
	}
	for _, c := range r.Rules {
		if dnsHasDomain(c) {
			return true
		}
	}
	return false
}

func dnsViaTag(nodeID int64) string { return "dns-via-node-" + strconv.FormatInt(nodeID, 10) }

func dnsViaRelayTag(relayID int64) string { return "dns-via-relay-" + strconv.FormatInt(relayID, 10) }

func (p *gatewayPlan) apply(cfg *sbConfig) {
	cfg.Inbounds = append(cfg.Inbounds, p.tun)
	cfg.Route.Rules = append(cfg.Route.Rules, p.rules...)
	cfg.Route.AutoDetectInterface = true
	cfg.Route.FindNeighbor = p.findNeighbor
	cfg.DNS.Servers = append(cfg.DNS.Servers, p.dnsServers...)
	cfg.DNS.Rules = p.dnsRules
}

// remoteDNSServer parses GatewaySettings.RemoteDNS (TCP-based only) into a
// server with the given tag, detoured through the outbound tag detour.
func remoteDNSServer(spec, tag, detour string) (sbDNSServer, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = model.GatewayDefaultRemoteNS
	}
	srv := sbDNSServer{Tag: tag, Detour: detour}
	d, err := dnsspec.Parse(spec, "tcp", []string{"tcp", "tls", "https"}, "支持 tcp/tls/https；不能用 udp")
	if err != nil {
		return srv, err
	}
	srv.Type, srv.Server, srv.ServerPort, srv.Path = d.Type, d.Host, d.Port, d.Path
	if d.IsName() {
		srv.DomainResolver = dnsDirectTag
	}
	return srv, nil
}

// ValidateRemoteDNS reports whether spec is a valid GatewaySettings.RemoteDNS.
func ValidateRemoteDNS(spec string) error {
	_, err := remoteDNSServer(spec, dnsViaTag(0), "node-0")
	return err
}

// hasRoutingMark reports whether a node outbound sets routing_mark (conflicts
// with auto_redirect; sing-box check does not catch it).
func hasRoutingMark(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return false
	}
	v, ok := obj["routing_mark"]
	if !ok {
		return false
	}
	s := strings.TrimSpace(string(v))
	return s != "" && s != "0" && s != `""` && s != "null"
}
