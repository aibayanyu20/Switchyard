package configcheck

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"switchyard/internal/dnsspec"
	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
)

// --- subscriptions (D-SUB) ---------------------------------------------

// geoipLeak is where clients resolve domains locally just to test an IP
// rule: the first such rule (1-based, 0 = none) per client family.
type geoipLeak struct {
	clash int // Clash / Shadowrocket: GEOIP without no-resolve
	quanx int // Quantumult X: every GEOIP / IP-CIDR rule, unless 防 DNS 泄露 is on (v0.26)
	// exitAfter: a later rule or the final sends traffic to a proxy
	clashExitAfter, quanxExitAfter bool
}

// combined reports whether clients need a logical AND / NOT for m: a port /
// network / source condition, an inverted rule, a logical rule.
func combined(m model.RuleMatch) bool {
	return m.Invert || m.Logical != nil || len(m.Port)+len(m.PortRange) > 0 || m.Network != "" ||
		len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange) > 0 || m.SourceIPIsPrivate
}

// clashResolves reports whether Clash / Shadowrocket resolve a domain locally
// to test m. A combined rule loses no-resolve.
func clashResolves(m model.RuleMatch, inLogical, noResolve bool) bool {
	logical := inLogical || combined(m)
	for _, g := range m.GeoIP {
		if logical || (g != "private" && !noResolve) {
			return true
		}
	}
	if logical && (len(m.IPCIDR) > 0 || m.IPIsPrivate) {
		return true
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			if clashResolves(c, true, noResolve) {
				return true
			}
		}
	}
	return false
}

// quanxIPRule reports whether m puts an IP rule into the Quantumult X config,
// which leaves combined rules out. A remote rule set is not known here.
func (s *subject) quanxIPRule(m model.RuleMatch) bool {
	if combined(m) {
		return false
	}
	if len(m.GeoIP)+len(m.IPCIDR) > 0 || m.IPIsPrivate {
		return true
	}
	for _, n := range m.RuleSet {
		if c, ok := model.CatalogByName(n); ok {
			if len(c.IPCIDR) > 0 {
				return true
			}
			continue
		}
		rs, _ := s.in.Settings.RuleSetByName(n)
		for _, x := range rs.Rules {
			if !combined(x) && len(x.IPCIDR) > 0 {
				return true
			}
		}
	}
	return false
}

func (s *subject) geoipLeak() geoipLeak {
	var l geoipLeak
	if s.profile == nil {
		return l
	}
	nr := s.profile.Profile.GeoIPNoResolve
	for _, r := range s.Rules {
		if l.clash == 0 && clashResolves(r.Match, false, nr) {
			l.clash = r.N
		}
		// its domain rules all stand before the IP rules: only a later IP rule
		// or the final can still send a name to a proxy
		q := !nr && s.quanxIPRule(r.Match)
		if q && l.quanx == 0 {
			l.quanx = r.N
		}
		if isExit(r.Out) {
			l.clashExitAfter = l.clashExitAfter || l.clash > 0 && r.N > l.clash
			l.quanxExitAfter = l.quanxExitAfter || q && r.N > l.quanx
		}
	}
	if isExit(s.Default) {
		l.clashExitAfter = l.clashExitAfter || l.clash > 0
		l.quanxExitAfter = l.quanxExitAfter || l.quanx > 0
	}
	if !l.clashExitAfter {
		l.clash = 0
	}
	if !l.quanxExitAfter {
		l.quanx = 0
	}
	return l
}

func (s *subject) subDNSFindings() []Finding {
	if s.Kind != subProfile {
		return nil
	}
	l := s.geoipLeak()
	p := s.profile.Profile
	switch {
	case l.clash > 0:
		r, _ := s.ruleAt(l.clash)
		quanx := ""
		if l.quanx > 0 {
			quanx = "Quantumult X 会发给阿里 / 腾讯 DNS，"
		}
		f := Finding{Kind: KindSubGeoIPResolve, Severity: Warn, Category: CatDNS, Scope: s.Scope, Rules: []RuleRef{r.ref()},
			Title: fmt.Sprintf("规则方案「%s」会让客户端在本地解析域名（DNS 泄露）", p.Name),
			Detail: fmt.Sprintf("%s 按 GEOIP 判断，排在走代理的规则 / 最终出口前面：Clash 等客户端为了判断它，会先在本地解析每个没被前面规则认出的域名。"+
				"Clash 会把这些域名发给 doh.pub / 阿里 DNS，%s小火箭（系统 DNS）会让运营商看到它们。", r.Label, quanx),
		}
		if !p.GeoIPNoResolve {
			f.Fix = "开启「防 DNS 泄露（GEOIP 不在本地解析域名）」。开启后，没被前面域名规则认出的国内网站可能走代理（不影响能不能用，只是可能绕远）。"
			f.Action = &Action{Type: "setting", Key: ActionProfileGeoIPNoResolve, ID: p.ID, Label: "一键开启防泄露"}
		} else {
			f.Fix = "这条规则把 IP 条件和端口 / 网络 / 来源条件写在一起（或是反选、组合规则），生成订阅时会变成组合规则，组合规则里的 IP 条件不能加 no-resolve：把 IP 条件拆成单独一条规则，或者把它挪到最终出口前面。"
			f.Action = &Action{Type: "link", To: r.Link, Label: "去修改"}
		}
		f.finish("")
		return []Finding{f}
	case l.quanx > 0:
		r, _ := s.ruleAt(l.quanx)
		f := Finding{Kind: KindSubGeoIPResolve, Severity: Info, Category: CatDNS, Scope: s.Scope, Rules: []RuleRef{r.ref()},
			Title:  fmt.Sprintf("规则方案「%s」在 Quantumult X 里会本地解析域名", p.Name),
			Detail: fmt.Sprintf("%s 是 IP 规则：Quantumult X 为了判断它，会先在本地解析每个没被域名规则认出的域名，阿里 / 腾讯 DNS 能看到。Clash 和小火箭不受影响。", r.Label),
			Fix:    "开启「防 DNS 泄露（GEOIP 不在本地解析域名）」，再在 Quantumult X 里重新下载一次配置。",
			Action: &Action{Type: "setting", Key: ActionProfileGeoIPNoResolve, ID: p.ID, Label: "一键开启防泄露"}}
		f.finish("quanx")
		return []Finding{f}
	}
	return nil
}

// --- gateway rules (D-GW1 / D-GW2) -------------------------------------

func (s *subject) dnsDirectLabel() string {
	d := strings.TrimSpace(s.in.Settings.DNSDirect)
	if d == "" {
		d = "223.5.5.5"
	}
	return d
}

// ipOnly is rulecheck.IPOnly that also knows the user rule sets without any
// domain.
func (s *subject) ipOnly(m model.RuleMatch) bool {
	if rulecheck.IPOnly(m) {
		return true
	}
	if m.Invert || len(m.RuleSet) == 0 || slices.ContainsFunc(m.RuleSet, func(n string) bool { return !s.in.IPOnlySets[n] }) {
		return false
	}
	m.RuleSet = nil
	return !rulecheck.DomainShaped(m)
}

// gwIPOnlyFindings is D-GW1: a node rule with IP conditions only gets no
// DNS mirror; with a local fallback its domains are answered locally.
func (s *subject) gwIPOnlyFindings() []Finding {
	// the global subject has no fallback of its own: the unknown devices
	// and each inheriting gateway device run this with their real default
	if !s.Gateway || s.Kind == subGlobal || isExit(s.Default) {
		return nil
	}
	var out []Finding
	for _, r := range s.Rules {
		if !isExit(r.Out) || !s.ipOnly(r.Match) {
			continue
		}
		o := s.outLabel(r.Out)
		f := Finding{Kind: KindGWIPOnlyNode, Severity: Warn, Category: CatDNS, Scope: s.Scope, Rules: []RuleRef{r.ref()},
			Title: fmt.Sprintf("%s 按 IP 走%s，但这些网站的 DNS 由本地解析", r.Label, o),
			Detail: fmt.Sprintf("旁路由下这条规则只有 IP 条件，查询这些网站的 DNS 会交给本地 DNS（%s）：访问记录会被看到，被污染的地址还可能让这条规则对不上，流量改走默认出口%s。",
				s.dnsDirectLabel(), s.outLabel(s.Default)),
			Fix:    "给这条规则同时加上域名 / geosite 条件（例如 geoip:telegram 配 geosite:telegram），这些网站的 DNS 就会经节点解析。",
			Action: &Action{Type: "link", To: r.Link, Label: "去修改"}}
		f.finish("")
		out = append(out, f)
	}
	return out
}

// dnsRule is the part of a compiled sing-box DNS rule the check reads.
type dnsRule struct {
	Inbound       []string  `json:"inbound"`
	SourceIPCIDR  []string  `json:"source_ip_cidr"`
	SourceMAC     []string  `json:"source_mac_address"`
	Domain        []string  `json:"domain"`
	DomainSuffix  []string  `json:"domain_suffix"`
	DomainKeyword []string  `json:"domain_keyword"`
	DomainRegex   []string  `json:"domain_regex"`
	RuleSet       []string  `json:"rule_set"`
	Invert        bool      `json:"invert"`
	Type          string    `json:"type"`
	Mode          string    `json:"mode"`
	Rules         []dnsRule `json:"rules"`
	Server        string    `json:"server"`
}

func (r dnsRule) scopeKey() string {
	if len(r.SourceMAC) > 0 {
		return "mac:" + strings.Join(r.SourceMAC, ",")
	}
	return "ip:" + strings.Join(r.SourceIPCIDR, ",")
}

// match converts the domain part into a RuleMatch (ok=false: not a plain
// domain match).
func (r dnsRule) match() (model.RuleMatch, bool) {
	if r.Invert || r.Type == "logical" {
		return model.RuleMatch{}, false
	}
	m := model.RuleMatch{Domain: r.Domain, DomainSuffix: r.DomainSuffix, DomainKeyword: r.DomainKeyword, DomainRegex: r.DomainRegex}
	for _, t := range r.RuleSet {
		if n, ok := strings.CutPrefix(t, "geosite-"); ok {
			m.Geosite = append(m.Geosite, n)
		} else if n, ok := strings.CutPrefix(t, "user-"); ok {
			n, _, _ = strings.Cut(n, ".") // user-x.dns
			m.RuleSet = append(m.RuleSet, n)
		} else {
			return model.RuleMatch{}, false
		}
	}
	return m, true
}

// MirrorShadows reads the dns.rules of a compiled config and returns, per
// source scope ("ip:<cidrs>" / "mac:<macs>"), the domain entries a local
// (dns-direct) rule answers although a later rule of the same scope wants
// them resolved through a node (dns-via-…).
func MirrorShadows(cfg []byte, sets []model.UserRuleSet) map[string][]string {
	return mirrorShadows(cfg, sets, nil)
}

// mirrorShadows is MirrorShadows limited to the scopes in keys (nil = all).
// Rules are grouped by scope first, so the pairwise walk stays within one
// scope.
func mirrorShadows(cfg []byte, sets []model.UserRuleSet, keys []string) map[string][]string {
	var c struct {
		DNS struct {
			Rules []dnsRule `json:"rules"`
		} `json:"dns"`
	}
	if len(cfg) == 0 || json.Unmarshal(cfg, &c) != nil {
		return nil
	}
	type flat struct {
		m      model.RuleMatch
		server string
	}
	byKey := map[string][]flat{}
	var order []string
	for _, r := range c.DNS.Rules {
		key, inner := r.scopeKey(), r
		if r.Type == "logical" && r.Mode == model.LogicalAnd && len(r.Rules) == 2 {
			key, inner = r.Rules[0].scopeKey(), r.Rules[1]
		}
		if keys != nil && !slices.Contains(keys, key) {
			continue
		}
		m, ok := inner.match()
		if !ok || !rulecheck.DomainShaped(m) {
			continue
		}
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], flat{m: m, server: r.Server})
	}
	out := map[string][]string{}
	for _, key := range order {
		rules := byKey[key]
		for i, a := range rules {
			if a.server != "dns-direct" {
				continue
			}
			for _, b := range rules[i+1:] {
				if !strings.HasPrefix(b.server, "dns-via-") {
					continue
				}
				for _, it := range rulecheck.Covers(a.m, b.m, sets) {
					if !slices.Contains(out[key], it) {
						out[key] = append(out[key], it)
					}
				}
			}
		}
	}
	return out
}

// shadows is mirrorShadows over this subject's own scopes (nil when the
// subject is not on the gateway or has no compiled scope).
func (s *subject) shadows() map[string][]string {
	if !s.Gateway {
		return nil
	}
	keys := s.scopeKeys()
	if len(keys) == 0 {
		return nil
	}
	return mirrorShadows(s.in.GatewayConfig, s.in.Settings.RuleSets, keys)
}

// scopeKeys are the compiled DNS scopes of a gateway subject.
func (s *subject) scopeKeys() []string {
	switch s.Kind {
	case subDevice:
		var ips, macs []string
		for _, x := range s.device.SourceIPs {
			if p, err := model.SourcePrefix(x); err == nil {
				ips = append(ips, p.String())
			}
		}
		for _, x := range s.device.SourceMACs {
			if m, err := model.NormalizeMAC(x); err == nil {
				macs = append(macs, m)
			}
		}
		var out []string
		if len(ips) > 0 {
			out = append(out, "ip:"+strings.Join(ips, ","))
		}
		if len(macs) > 0 {
			out = append(out, "mac:"+strings.Join(macs, ","))
		}
		return out
	case subUnknown:
		return []string{"ip:" + strings.Join(s.in.Gateway.LANCIDRs, ",")}
	}
	return nil
}

// dropped clears the conditions a v0.8-shape DNS mirror drops.
func dropped(m model.RuleMatch) model.RuleMatch {
	m.Port, m.PortRange, m.Network = nil, nil, ""
	return m
}

// lossy reports whether the DNS mirror of a direct / block rule drops
// conditions (port, port range, network), like compiler.dnsLossy: only a
// v0.8-shape rule is mirrored that way (v0.9-shape rules get an exact /
// narrower mirror and cannot shadow a later node rule).
func lossy(m model.RuleMatch) bool {
	v9 := m.NeedsWrap() || len(m.RuleSet)+len(m.Protocol)+len(m.Client) > 0 || m.IPVersion != 0
	return !v9 && (len(m.Port)+len(m.PortRange) > 0 || m.Network != "")
}

// gwShadowFindings is D-GW2: an earlier local rule's DNS mirror answers
// domains a later node rule wants resolved through the node. shadows is
// MirrorShadows of the compiled config.
func (s *subject) gwShadowFindings(shadows map[string][]string) []Finding {
	if !s.Gateway || len(shadows) == 0 {
		return nil
	}
	var bad []string
	for _, k := range s.scopeKeys() {
		bad = append(bad, shadows[k]...)
	}
	if len(bad) == 0 {
		return nil
	}
	var out []Finding
	seen := map[string]bool{}
	anyLossy := false
	for i, a := range s.Rules {
		// an exact mirror (no dropped conditions) answers locally only
		// what routing sends direct / blocks anyway: nothing leaks
		if isExit(a.Out) || !rulecheck.DomainShaped(a.Match) || !lossy(a.Match) {
			continue
		}
		anyLossy = true
		for _, b := range s.Rules[i+1:] {
			if !isExit(b.Out) {
				continue
			}
			var items []string
			for _, it := range rulecheck.Covers(dropped(a.Match), b.Match, s.in.Settings.RuleSets) {
				if slices.Contains(bad, it) {
					items = append(items, it)
				}
			}
			if len(items) == 0 {
				continue
			}
			for _, it := range items {
				seen[it] = true
			}
			out = append(out, s.shadowFinding([]RuleRef{b.ref(), a.ref()}, items, b, &a))
		}
	}
	// compiled shadows not mapped to a rule pair still get reported, but
	// only when a lossy local rule of this subject can explain them
	if !anyLossy {
		return out
	}
	var rest []string
	for _, it := range bad {
		if !seen[it] && !slices.Contains(rest, it) {
			rest = append(rest, it)
		}
	}
	if len(rest) > 0 {
		out = append(out, s.shadowFinding(nil, rest, srule{}, nil))
	}
	return out
}

// gwRemoteSetFindings is D-GW3: the DNS mirror of a direct / block rule uses a
// rule set that is not on this machine yet, so nobody knows whether it has IP
// ranges. With one, sing-box asks the local DNS server for
// every name that gets there, also those a later rule or the default sends
// to a node.
func (s *subject) gwRemoteSetFindings() []Finding {
	if !s.Gateway {
		return nil
	}
	keys := s.scopeKeys()
	if len(keys) == 0 {
		return nil
	}
	leaks := leakingSets(s.in.GatewayConfig, keys)
	var out []Finding
	for _, n := range leaks {
		rs, ok := s.in.Settings.RuleSetByName(n)
		i := slices.IndexFunc(s.Rules, func(r srule) bool { return !isExit(r.Out) && slices.Contains(r.Match.RuleSetNames(), n) })
		if !ok || i < 0 {
			continue
		}
		r, label := s.Rules[i], rs.Label
		if label == "" {
			label = rs.Name
		}
		f := Finding{Kind: KindGWRemoteSet, Severity: Warn, Category: CatDNS, Scope: s.Scope, Rules: []RuleRef{r.ref()},
			Title: fmt.Sprintf("规则集「%s」还没有下载到本机，走节点的网站可能被本地 DNS 看到", label),
			Detail: fmt.Sprintf("%s 用到了它。没下载好之前不知道里面有没有 IP 段：只要有，旁路由就会把没被前面规则认出的域名先问一遍本地 DNS（%s），包括后面要走节点的网站。",
				r.Label, s.dnsDirectLabel()),
			Fix:    "等几分钟，后台会自动重试，下载好后自动处理，不用改规则。一直不行，请检查这个规则集的下载地址能不能打开；放在 GitHub 上的，可以在系统设置里开启「下载加速」，或者把「规则集下载出口」换成能连上的节点。",
			Action: &Action{Type: "link", To: "/rules?tab=sets", Label: "去看规则集"}}
		f.finish(n)
		out = append(out, f)
	}
	return out
}

// leakingSets are the user rule sets sing-box downloads itself that a local
// (dns-direct) DNS rule of one of the scopes uses in front of one that
// resolves through a node.
func leakingSets(cfg []byte, keys []string) []string {
	var c struct {
		DNS struct {
			Rules []dnsRule `json:"rules"`
		} `json:"dns"`
		Route struct {
			RuleSet []struct {
				Type string `json:"type"`
				Tag  string `json:"tag"`
			} `json:"rule_set"`
		} `json:"route"`
	}
	if len(cfg) == 0 || json.Unmarshal(cfg, &c) != nil {
		return nil
	}
	remote := map[string]bool{}
	for _, rs := range c.Route.RuleSet {
		remote[rs.Tag] = rs.Type == "remote"
	}
	var out []string
	open := map[string][]string{} // scope → sets in front of what follows
	for _, r := range c.DNS.Rules {
		key := r.scopeKey()
		if r.Type == "logical" && len(r.Rules) == 2 {
			key = r.Rules[0].scopeKey()
		}
		if !slices.Contains(keys, key) {
			continue
		}
		if strings.HasPrefix(r.Server, "dns-via-") {
			for _, n := range open[key] {
				if !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
			continue
		}
		for _, t := range r.ruleSets() {
			if n, ok := strings.CutPrefix(t, "user-"); ok && remote[t] {
				open[key] = append(open[key], n)
			}
		}
	}
	return out
}

// ruleSets are the rule sets of r at any depth.
func (r dnsRule) ruleSets() []string {
	out := slices.Clone(r.RuleSet)
	for _, c := range r.Rules {
		out = append(out, c.ruleSets()...)
	}
	return out
}

func (s *subject) shadowFinding(refs []RuleRef, items []string, later srule, by *srule) Finding {
	f := Finding{Kind: KindGWMirrorShadow, Severity: Danger, Category: CatDNS, Scope: s.Scope, Rules: refs,
		Fix:    "把走节点的规则挪到前面，或者去掉前面那条直连 / 拦截规则的端口条件；然后重新应用配置。",
		Action: &Action{Type: "link", To: s.DefaultLink, Label: "去修改"}}
	sample := strings.Join(head(items, 5), "、")
	if by != nil {
		f.Title = fmt.Sprintf("%s 让 %s 的网站用本地 DNS 解析", by.Label, later.Label)
		f.Detail = fmt.Sprintf("%s（%s，带端口 / 网络条件）在 DNS 里不看这些条件，所以 %s 的 DNS 都交给本地 DNS（%s）解析，而 %s 要把它们送往%s："+
			"DNS 泄露，还可能拿到被污染的地址，导致连不上。", by.Label, s.outLabel(by.Out), sample, s.dnsDirectLabel(), later.Label, s.outLabel(later.Out))
		f.Action.To = later.Link
	} else {
		f.Title = "旁路由的 DNS 规则让走节点的网站用本地 DNS 解析"
		f.Detail = fmt.Sprintf("当前配置里，%s 的 DNS 被前面的本地解析规则先接走了，而后面的规则要把它们送往节点：DNS 泄露，还可能连不上。", sample)
	}
	f.finish(strings.Join(head(items, 3), ","))
	return f
}

// --- gateway / system settings -----------------------------------------

func gatewayFindings(in *Input) []Finding {
	g := in.Settings.Gateway
	model.FillGatewayDefaults(&g)
	if !g.Enabled {
		return nil
	}
	gw := Scope{Type: ScopeGateway, Name: "旁路由"}
	// v0.35: the 旁路由 page has tabs (?tab=); a finding links to the one with its setting.
	// The default tab (no query) has the switch, its status and 断网保护.
	link := &Action{Type: "link", To: "/gateway", Label: "去旁路由设置"}
	network := &Action{Type: "link", To: "/gateway?tab=network", Label: "去旁路由设置"}
	direct := strings.TrimSpace(in.Settings.DNSDirect)
	if direct == "" {
		direct = "223.5.5.5"
	}
	var out []Finding
	add := func(f Finding) {
		f.Scope = gw
		if f.Category == "" {
			f.Category = CatDNS
		}
		if f.Action == nil {
			f.Action = link
		}
		f.finish("")
		out = append(out, f)
	}
	if in.Gateway.Active && in.Gateway.IPv6Warn {
		if !g.DNSIPv4Only {
			add(Finding{Kind: KindGWIPv6Bypass, Severity: Danger,
				Title:  "局域网有 IPv6，设备可能绕过旁路由",
				Detail: "主路由在下发 IPv6：设备的 IPv6 流量和 DNS 会直接走主路由，真实 IP 会暴露。旁路由现在还会给设备返回 IPv6 地址，让这种情况更容易发生。",
				Fix:    "开启「只返回 IPv4 地址（防止 IPv6 绕过）」；最好再在主路由或设备上关掉 IPv6。",
				Action: &Action{Type: "setting", Key: ActionGatewayDNSIPv4Only, Label: "一键开启"}})
		} else {
			add(Finding{Kind: KindGWIPv6Bypass, Severity: Info,
				Title:  "局域网有 IPv6（已开启只返回 IPv4 地址）",
				Detail: "旁路由已不再返回 IPv6 地址；但如果主路由给设备下发了 IPv6 DNS，设备仍可能绕过旁路由。",
				Fix:    "需要完全分流时，在主路由或设备上关掉 IPv6。",
				Action: network})
		}
	}
	if d, err := dnsspec.Parse(g.RemoteDNS, "tcp", []string{"tcp", "tls", "https"}, ""); err == nil && d.IsName() {
		add(Finding{Kind: KindGWRemoteHostname, Severity: Warn,
			Title:  fmt.Sprintf("远程 DNS 用的是域名「%s」", d.Host),
			Detail: fmt.Sprintf("解析这个域名本身要先问本地 DNS（%s），国内常被污染，可能让所有经节点的 DNS 查询都失败。", direct),
			Fix:    "把远程 DNS 改成 IP 地址，例如 tcp://1.1.1.1 或 https://1.1.1.1/dns-query。",
			Action: network})
	}
	if !g.KillSwitchOn() {
		add(Finding{Kind: KindKillSwitchOff, Severity: Warn,
			Title:  "断网保护已关闭",
			Detail: "sing-box 重启或升级的那几秒，旁路由设备会直接上网，真实 IP 和 DNS 都会暴露。",
			Fix:    "在旁路由设置里打开「断网保护」。"})
	}
	if f, ok := localDNSPublicFinding(g.LocalDNS); ok {
		add(f)
	}
	if !in.Gateway.Active {
		add(Finding{Kind: KindGWDNSFallback, Severity: Info,
			Title:  "旁路由开着但没在运行，DNS 由本地直接解析",
			Detail: fmt.Sprintf("指向本机的设备的 DNS 都交给本地 DNS（%s）解析，流量也不再按规则分流。", direct),
			Fix:    "到旁路由页面看没生效的原因。"})
	} else if d, err := dnsspec.Parse(direct, "udp", []string{"udp", "tcp", "tls", "quic", "https", "h3"}, ""); err == nil && (d.Type == "udp" || d.Type == "tcp") {
		add(Finding{Kind: KindDNSDirectPlain, Severity: Info,
			Title:    fmt.Sprintf("本地 DNS 是明文（%s）", direct),
			Detail:   "走直连的网站由它解析，运营商能看到这些域名。",
			Fix:      "如果介意，在系统设置里把 DNS 改成 https://223.5.5.5/dns-query。",
			Action:   &Action{Type: "link", To: "/system", Label: "去系统设置"},
			Category: CatDNS})
	}
	return out
}

// cgnat is 100.64.0.0/10 (Tailscale and other CGNAT-range LANs).
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// localDNSPublicFinding (v0.34) is the aggregate dns_gw_local_public warning
// over the 本地解析 records with an IPv4 that is not a LAN address (RFC 1918
// or 100.64/10): the user probably typed the public IP. At most 5 listed.
func localDNSPublicFinding(recs []model.LocalDNSRecord) (Finding, bool) {
	var items []string
	for _, r := range recs {
		var pub []string
		for _, s := range r.IPs {
			a, err := netip.ParseAddr(s)
			if err != nil || !a.Is4() || a.IsPrivate() || cgnat.Contains(a) {
				continue
			}
			pub = append(pub, a.String())
		}
		if len(pub) > 0 {
			items = append(items, fmt.Sprintf("「%s」指向的 %s", r.Domain, strings.Join(pub, "、")))
		}
	}
	if len(items) == 0 {
		return Finding{}, false
	}
	detail := strings.Join(head(items, 5), "、") + " 不是局域网地址。"
	if len(items) > 5 {
		detail = strings.Join(head(items, 5), "、") + fmt.Sprintf(" 等 %d 条不是局域网地址。", len(items))
	}
	return Finding{Kind: KindGWLocalDNSPublic, Severity: Warn,
		Title:  "本地解析指向了外网地址",
		Detail: detail,
		Fix:    "如果那台机器在局域网里，改成它的内网 IP（通常 192.168.、10. 或 172.16–31. 开头）；故意的可以忽略。",
		Action: &Action{Type: "link", To: "/gateway?tab=dns", Label: "去旁路由设置"}}, true
}

// nodeHostnameFinding is the aggregate dns_node_hostname note over the
// nodes in use (chained nodes resolve at the relay: not counted).
func nodeHostnameFinding(in *Input, used map[int64]bool) []Finding {
	var names []string
	for _, n := range in.Nodes {
		if !used[n.ID] || !n.Enabled || n.RelayID != nil || n.Server == "" || net.ParseIP(n.Server) != nil {
			continue
		}
		names = append(names, n.Name)
	}
	if len(names) == 0 {
		return nil
	}
	direct := strings.TrimSpace(in.Settings.DNSDirect)
	if direct == "" {
		direct = "223.5.5.5"
	}
	f := Finding{Kind: KindDNSNodeHostname, Severity: Info, Category: CatDNS, Scope: Scope{Type: ScopeSystem, Name: "节点"},
		Title:  fmt.Sprintf("%d 个节点的服务器地址是域名", len(names)),
		Detail: fmt.Sprintf("连接 %s 等节点前要先用本地 DNS（%s）解析服务器域名：DNS 服务商能看到你用的代理服务器，被污染时节点会连不上。", strings.Join(head(names, 3), "、"), direct),
		Fix:    "能用 IP 的话可以改成 IP；不在意可以忽略。",
		Action: &Action{Type: "link", To: "/nodes", Label: "去看节点"}}
	f.finish("")
	return []Finding{f}
}
