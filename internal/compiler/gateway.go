package compiler

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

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
}

// planGateway builds the gateway part; problems are added to v.
func planGateway(v *validator, in Input, emittedByID map[int64][]model.Rule, nodes map[int64]model.Node) *gatewayPlan {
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
		reject   bool              // disabled device
	}
	var mirrors []mirror

	p.rules = []sbRule{
		{Inbound: []string{tunTag}, Action: "sniff"},
		{Inbound: []string{tunTag}, Protocol: []string{"dns"}, Action: "hijack-dns"},
	}
	ref := func(r model.OutboundRef) { p.refs = append(p.refs, r) }
	addGeo := func(r model.Rule) {
		p.geosites = append(p.geosites, r.Match.Geosite...)
		p.geoips = append(p.geoips, r.Match.GeoIP...)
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
				r := matchRule(er)
				r.Inbound = []string{tunTag}
				ps.set(&r, ids)
				p.rules = append(p.rules, r)
				ref(er.Outbound)
				addGeo(er)
				mirrors = append(mirrors, mirror{src: setD, rule: &er})
			}
			fb := sbRule{Inbound: []string{tunTag}}
			ps.set(&fb, ids)
			setAction(&fb, d.DefaultOutbound)
			p.rules = append(p.rules, fb)
			ref(d.DefaultOutbound)
			mirrors = append(mirrors, mirror{src: setD, fallback: d.DefaultOutbound})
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
		for _, gr := range in.GlobalRules {
			if !gr.Enabled {
				continue
			}
			gr := gr
			r := matchRule(gr)
			r.Inbound = []string{tunTag}
			setLAN(&r)
			p.rules = append(p.rules, r)
			ref(gr.Outbound)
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
	server := func(ref model.OutboundRef) string {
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
	for _, m := range mirrors {
		switch {
		case m.reject:
			r := sbDNSRule{Inbound: []string{tunTag}, Action: "route", Server: dnsDirectTag}
			m.src(&r)
			p.dnsRules = append(p.dnsRules, r)
		case m.rule != nil:
			mt := m.rule.Match
			r := sbDNSRule{Inbound: []string{tunTag},
				Domain: lowerAll(mt.Domain), DomainSuffix: lowerAll(mt.DomainSuffix),
				DomainKeyword: lowerAll(mt.DomainKeyword), DomainRegex: mt.DomainRegex}
			for _, gs := range mt.Geosite {
				r.RuleSet = append(r.RuleSet, "geosite-"+gs)
			}
			if len(r.Domain)+len(r.DomainSuffix)+len(r.DomainKeyword)+len(r.DomainRegex)+len(r.RuleSet) == 0 {
				continue // IP-only rule: no DNS rule
			}
			m.src(&r)
			r.Action, r.Server = "route", server(m.rule.Outbound)
			p.dnsRules = append(p.dnsRules, r)
		default:
			// Fallback: node → resolve through it; direct/block → dns-direct
			// (also stops later layers' DNS rules from applying to this
			// source, mirroring the route fallback).
			r := sbDNSRule{Inbound: []string{tunTag}, Action: "route", Server: server(m.fallback)}
			m.src(&r)
			p.dnsRules = append(p.dnsRules, r)
		}
	}
	// Trailing dns-direct rules are redundant with dns.final; drop them.
	for len(p.dnsRules) > 0 && p.dnsRules[len(p.dnsRules)-1].Server == dnsDirectTag {
		p.dnsRules = p.dnsRules[:len(p.dnsRules)-1]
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
	var host, port string
	if !strings.Contains(spec, "://") {
		srv.Type = "tcp"
		host, port = splitHostPortLoose(spec)
	} else {
		u, err := url.Parse(spec)
		if err != nil {
			return srv, err
		}
		switch u.Scheme {
		case "tcp", "tls", "https":
		default:
			return srv, fmt.Errorf("不支持的协议 %q（支持 tcp/tls/https；不能用 udp）", u.Scheme)
		}
		srv.Type = u.Scheme
		host, port = u.Hostname(), u.Port()
		if u.Scheme == "https" {
			if u.Path != "" && u.Path != "/dns-query" {
				srv.Path = u.Path
			}
		} else if u.Path != "" && u.Path != "/" {
			return srv, fmt.Errorf("%s 地址不能带路径", u.Scheme)
		}
	}
	if host == "" {
		return srv, fmt.Errorf("缺少主机")
	}
	srv.Server = host
	if port != "" {
		pn, err := strconv.Atoi(port)
		if err != nil || pn < 1 || pn > 65535 {
			return srv, fmt.Errorf("端口 %q 无效", port)
		}
		srv.ServerPort = pn
	}
	if net.ParseIP(host) == nil {
		if !validHostname(host) {
			return srv, fmt.Errorf("主机 %q 无效", host)
		}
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
