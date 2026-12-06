package api

// Building the client-neutral subscribe.Profile of one subscriber.

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"switchyard/internal/compiler"
	"switchyard/internal/extsub"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

func init() { subscribe.MatchJSON = compiler.MatchJSON }

// globalTarget maps a local rule outbound to a subscription target.
func globalTarget(ref model.OutboundRef, nodes map[int64]model.Node) string {
	switch ref {
	case model.OutboundDirect:
		return subscribe.OutDirect
	case model.OutboundBlock:
		return subscribe.OutBlock
	case model.OutboundDrop:
		return subscribe.OutDrop
	}
	if id, ok := ref.NodeID(); ok {
		if n, ok := nodes[id]; ok {
			if n.ServerID != nil {
				return subscribe.ServerTarget(*n.ServerID)
			}
			if n.ExtSubID != nil {
				return subscribe.ExtTarget(*n.ExtSubID)
			}
		}
	}
	return subscribe.OutProxy
}

// forwardedProxy is the node of inbound sp of exit server r by way of its
// 转发端口 on relay rl (Outbound nil = not there (yet)).
// pending: rl is not deployed as it should be (another deploy may find a port).
func forwardedProxy(rl, r model.Relay, sp model.InboundSpec, view model.ServerSecrets, name string, ob, wr json.RawMessage, pending bool) *subscribe.Fwd {
	want := relay.HopFwd{Exit: r.ID, Key: sp.Key, Host: strings.ToLower(r.DialAddress()), DestPort: r.PublicPort(sp.Port)}
	f := &subscribe.Fwd{NoPort: !pending && relay.FwdNoPort(rl, want)}
	host, port, ok := relay.FwdEndpoint(rl, want)
	if !ok {
		return f
	}
	o, err := relay.ForwardedOutbound(ob, host, port)
	if err != nil {
		return f
	}
	if len(wr) > 0 {
		// ShadowTLS: the wrapper dials the server
		if wr, err = relay.ForwardedOutbound(wr, host, port); err != nil {
			return f
		}
	}
	f.Outbound, f.Wrapper = o, wr
	if links := ForwardedShareLinks(r, sp, view, name, host, port); len(links) > 0 {
		f.Link = links[0].Text
	}
	return f
}

// buildProfile assembles everything subscriber x gets. base / token build
// the rule-set URLs.
func (s *Server) buildProfile(ctx context.Context, x model.Subscriber, base, token string) (subscribe.Profile, error) {
	var p subscribe.Profile
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return p, err
	}
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return p, err
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return p, err
	}
	byID := map[int64]model.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	// only stored credentials: an inbound whose subscriber credentials were
	// never deployed is not on the server yet
	creds := s.storedCreds(x)
	p.Name = x.Name
	p.IPv6Proxy = x.IPv6Proxy // 「我的网络有 IPv6」
	vias := map[int64]*subscribe.Via{}
	byRelay := map[int64]model.Relay{}
	for _, r := range rls {
		byRelay[r.ID] = r
		if !r.RoleRelay {
			continue
		}
		v := &subscribe.Via{ID: r.ID, Name: r.Name, Pending: s.hopPending(ctx, r)}
		if ob, ok := relay.HopOutbound(r, creds); ok {
			v.Outbound = ob
		}
		v.NoPort = s.hopNoPort(ctx, r)
		vias[r.ID] = v
	}
	for _, r := range rls {
		if !r.IsExit() || !r.Enabled || !x.UsesServer(r.ID) || r.DeployedAt == nil {
			continue
		}
		sec, err := s.sealer.OpenSecrets(r.ID, r.InboundSecrets)
		if err != nil {
			continue
		}
		view := relay.UserView(r, sec, creds)
		for _, sp := range relay.SortedInbounds(r) {
			if _, ok := view.Inbounds[sp.Key]; !ok {
				continue
			}
			ob, wr, err := relay.ClientOutbound(r, sp, view)
			if err != nil {
				continue
			}
			name := r.Name + " · " + relay.InboundLabel(sp)
			var nodeID, twinID int64
			for _, n := range nodes {
				if n.ServerID != nil && *n.ServerID == r.ID && n.ServerInbound == sp.Key {
					if n.DirectTwin {
						twinID = n.ID
					} else if !n.ViaTwin {
						name, nodeID = n.Name, n.ID
					}
				}
			}
			px := subscribe.Proxy{Name: name, Outbound: ob, Wrapper: wr, ServerID: r.ID, ServerName: r.Name, NodeID: nodeID}
			if links, _ := ShareLinks(r, sp, view, name); len(links) > 0 {
				px.Link = links[0].Text
			}
			if r.ViaRelayID != nil {
				px.Via = vias[*r.ViaRelayID]
				if px.Via != nil {
					px.Fwd = forwardedProxy(byRelay[*r.ViaRelayID], r, sp, view, name, ob, wr, px.Via.Pending)
					// the direct twin is px as it is: the exit's own address
					// and public port, as before 经由中转
					px.KeepDirect = r.KeepDirect
					px.TwinNodeID = twinID
					// 额外中转: the same node by way of each extra relay
					for _, rid := range r.ViaExtraIDs {
						v := vias[rid]
						if v == nil {
							continue
						}
						if v.Pending && v.Outbound != nil && !relay.HopCarries(byRelay[rid], r.ID) {
							// its 订阅中转 does not let anybody through to r
							// yet (it was just added): no chain until the
							// deploy, only a 转发端口 (which it has not got
							// either) or nothing
							c := *v
							c.Outbound = nil
							v = &c
						}
						a := subscribe.Alt{Via: v}
						for _, n := range nodes {
							if n.ServerID != nil && *n.ServerID == r.ID && n.ServerInbound == sp.Key && n.ViaTwin &&
								n.RelayID != nil && *n.RelayID == rid {
								a.NodeID = n.ID
							}
						}
						a.Fwd = forwardedProxy(byRelay[rid], r, sp, view, model.ViaTwinName(name, v.Name), ob, wr, v.Pending)
						px.Alts = append(px.Alts, a)
					}
				}
			}
			if sp.Security == "tls" && sp.TLSMode != "acme" && sp.Protocol != "naive" && sec.Cert != nil {
				px.CertSHA256 = relay.CertDERSHA256(sec.Cert.CertPEM)
			}
			if x.NodeScope() {
				// v0.31 选择节点: only the chosen ones of the node, its
				// 「· 经 X」 nodes and its 「· 直连」 node
				twinPicked := twinID != 0 && x.PicksNode(twinID)
				px.KeepDirect = px.KeepDirect && twinPicked
				var alts []subscribe.Alt
				for _, a := range px.Alts {
					if a.NodeID != 0 && x.PicksNode(a.NodeID) {
						alts = append(alts, a)
					}
				}
				px.Alts = alts
				if !x.PicksNode(nodeID) {
					// the node is not chosen: its chosen variants and
					// twin on their own, in the same order
					for _, a := range px.Alts {
						p.Proxies = append(p.Proxies, subscribe.Proxy{Name: model.ViaTwinName(name, a.Via.Name),
							Outbound: ob, Wrapper: wr, CertSHA256: px.CertSHA256, ServerID: r.ID, ServerName: r.Name,
							NodeID: a.NodeID, Via: a.Via, Fwd: a.Fwd, NoDirect: true})
					}
					if twinPicked {
						tn := model.DirectTwinName(name)
						t := subscribe.Proxy{Name: tn, Outbound: ob, Wrapper: wr, CertSHA256: px.CertSHA256,
							ServerID: r.ID, ServerName: r.Name, NodeID: twinID}
						if links, _ := ShareLinks(r, sp, view, tn); len(links) > 0 {
							t.Link = links[0].Text
						}
						p.Proxies = append(p.Proxies, t)
					}
					continue
				}
			}
			p.Proxies = append(p.Proxies, px)
		}
	}
	var ext []subscribe.ExtSource
	if x.IncludeExternal {
		subs, err := s.st.ListExternalSubs(ctx)
		if err != nil {
			return p, err
		}
		for _, e := range subs {
			if !e.Enabled {
				continue
			}
			src := subscribe.ExtSource{ID: e.ID, Name: e.Name}
			for _, n := range nodes {
				if deliverableExtNode(n, e.ID) {
					px := subscribe.Proxy{Name: n.Name, Outbound: n.Outbound, Wrapper: n.Wrapper, Link: n.ShareLink,
						NodeID: n.ID, ExtID: e.ID}
					if n.RelayID != nil {
						px.Via = vias[*n.RelayID]
					}
					src.Proxies = append(src.Proxies, px)
				}
			}
			if e.ImportRules {
				rules, err := s.st.ExtRules(ctx, e.ID)
				if err != nil {
					return p, err
				}
				groups, err := s.st.ExtGroups(ctx, e.ID)
				if err != nil {
					return p, err
				}
				self := subscribe.ExtTarget(e.ID)
				for _, m := range extsub.Resolve(rules, groups, self) {
					src.Rules = append(src.Rules, subscribe.Rule{Match: m.Match, Target: m.Target, Note: m.Raw})
				}
				src.Final = extsub.TargetOf(e.FinalGroup, groups, self)
			}
			ext = append(ext, src)
		}
	}
	mi := subscribe.MergeInput{Ext: ext, KeepIndex: true}
	if x.RuleProfileID != nil {
		prof, err := s.st.GetRuleProfile(ctx, *x.RuleProfileID)
		if err == nil {
			for i, r := range prof.Rules {
				if r.Enabled {
					mi.Profile = append(mi.Profile, subscribe.Rule{Index: i, Match: r.Match, Target: r.Target, Note: r.Note})
				}
			}
			mi.Final = prof.FinalTarget
			p.Groups = subscribe.CustomGroups(prof.Groups) // v0.17 自定义分组
			p.GeoIPNoResolve = prof.GeoIPNoResolve         // v0.19 防 DNS 泄露
			if prof.InheritGlobal {
				g, err := s.st.GetGlobalRules(ctx)
				if err != nil {
					return p, err
				}
				mi.Pre, mi.Post = profileGlobalLayers(g, prof.ExcludeGlobal, byID)
			}
		}
	}
	p.External = ext
	p.Rules, p.Final = subscribe.Merge(mi)
	p.GeositeURL, p.GeoIPURL, p.TestURL = st.GeositeURL, st.GeoIPURL, st.LatencyTestURL
	p.UserRuleSets = map[string]subscribe.RuleSetRef{}
	for _, rs := range st.RuleSets {
		// v0.22: IP entries of a set kept here never make the client resolve
		// every domain just to test them.
		ref := subscribe.RuleSetRef{Name: rs.Name, Label: rs.Label, NoResolve: rs.Kind == model.RuleSetInline, Rules: rs.Rules}
		switch rs.Kind {
		case model.RuleSetRemote:
			f := rs.Format
			if f == "" {
				f = "binary"
				if strings.HasSuffix(strings.ToLower(rs.URL), ".json") {
					f = "source"
				}
			}
			ref.SingBox = map[string]any{"type": "remote", "format": f, "url": rs.URL, "download_detour": subscribe.GroupSelect, "update_interval": "1d"}
		case model.RuleSetInline:
			var rules []any
			for _, m := range rs.Rules {
				rules = append(rules, compiler.MatchJSON(m))
			}
			ref.SingBox = map[string]any{"type": "inline", "rules": rules}
		}
		p.UserRuleSets[rs.Name] = ref
	}
	for _, c := range model.Catalog {
		names := []string{c.Name}
		if len(c.IPCIDR) > 0 {
			names = append(names, c.Name+model.CatalogIPSuffix)
		}
		format, ext := "source", ".json"
		if c.Large && s.sbBin != "" {
			format, ext = "binary", ".srs"
		}
		for _, n := range names {
			p.UserRuleSets[n] = subscribe.RuleSetRef{Name: n, NoResolve: true, SingBox: map[string]any{
				"type": "remote", "format": format, "download_detour": "direct", "update_interval": "1d",
				"url": base + "/sub/" + token + "/rules/user-" + url.PathEscape(n) + ext}}
		}
	}
	p.RuleSetURL = func(name, format string) string {
		if format == "shadowrocket-conf" {
			return base + "/sub/" + token + "/" + subscribe.TargetShadowrocket
		}
		return base + "/sub/" + token + "/rules/" + url.PathEscape(name) + "." + format
	}
	if s.lists != nil {
		p.Served = s.lists.Has
	}
	p.UpdateHours = 12
	return p, nil
}

// subscriptionUserinfo is the subscription-userinfo header of x.
func (s *Server) subscriptionUserinfo(ctx context.Context, x model.Subscriber) string {
	up, down, _ := s.st.SubscriberPeriodUsage(ctx, x.ID, x.PeriodStart)
	parts := []string{"upload=" + strconv.FormatInt(up, 10), "download=" + strconv.FormatInt(down, 10)}
	if x.QuotaBytes > 0 {
		parts = append(parts, "total="+strconv.FormatInt(x.QuotaBytes, 10))
	} else {
		parts = append(parts, "total=0")
	}
	if x.ExpiresAt != nil {
		parts = append(parts, "expire="+strconv.FormatInt(x.ExpiresAt.Unix(), 10))
	}
	return strings.Join(parts, "; ")
}

// profileGlobalLayers turns the stored global rules into a profile's 前置 /
// 后置 layers: disabled and excluded rules dropped, Index = position in its
// stage (as numbered on the 分流规则 page).
func profileGlobalLayers(g []model.Rule, exclude []int64, byID map[int64]model.Node) (pre, post []subscribe.Rule) {
	skip := map[int64]bool{}
	for _, id := range exclude {
		skip[id] = true
	}
	gp, gq := model.SplitGlobal(g)
	conv := func(list []model.Rule) []subscribe.Rule {
		var out []subscribe.Rule
		for i, r := range list {
			if r.Enabled && !skip[r.ID] {
				out = append(out, subscribe.Rule{Index: i, Match: r.Match, Target: globalTarget(r.Outbound, byID), Note: r.Note})
			}
		}
		return out
	}
	return conv(gp), conv(gq)
}

// deliverableExtNode: n is a node of external subscription extID that a
// subscriber with includeExternal actually receives (the subscription itself
// must be enabled too).
func deliverableExtNode(n model.Node, extID int64) bool {
	return n.ExtSubID != nil && *n.ExtSubID == extID && n.Enabled && !n.ExtRemoved
}
