package compiler

// Rule validation (v0.9): every condition of model.RuleMatch, logical
// (nested) rules and user rule sets. See docs/API.md "Rules v0.9".

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"switchyard/internal/model"
)

const (
	maxLogicalChildren = 16
	maxLogicalDepth    = 3
	maxRuleLeaves      = 64
	maxRuleItems       = 10000 // list items in one rule, all depths
	maxUserRuleSets    = 128   // v0.11: 64 → 128 (规则库 + imported Clash lists)
	maxRuleSetGroup    = 32
	maxInlineRules     = 256
	maxRuleSetURL      = 2048
	maxRuleSetLabel    = 64
	maxDomainItemLen   = 253  // one domain / suffix / keyword
	maxRegexItemLen    = 1024 // one domain_regex
)

var (
	ruleSetNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	updateIntervalRe  = regexp.MustCompile(`^[1-9][0-9]{0,3}[mhd]$`)
	validSniffProtos  = map[string]bool{"tls": true, "http": true, "quic": true, "dns": true, "stun": true, "bittorrent": true, "dtls": true, "ssh": true, "rdp": true, "ntp": true}
	validSniffClients = map[string]bool{"chromium": true, "safari": true, "firefox": true, "quic-go": true}
)

// Problem messages shared with the API / tests.
const (
	msgICMPProxyOnly   = "ICMP（ping）只在旁路由模式下能分流"
	msgLogicalMode     = "组合方式只能是 并且/或者"
	msgLogicalEmpty    = "组合条件里至少要有一个条件"
	msgLogicalDepth    = "组合条件最多嵌套 3 层"
	msgLogicalSiblings = "使用了组合条件时，其他条件要放进组合里"
	msgRuleSetMixed    = "规则集请单独写一条规则，或放进「组合条件」里"
	msgRuleSetHTTP     = "下载地址请使用 https（http 下载的规则可能被中途篡改）"
)

// gatewayCapable reports whether a device can be matched on captured (旁路由)
// traffic: gateway access, or proxy access with gateway identifiers.
func gatewayCapable(d model.Device) bool { return !d.ProxyAccess() || d.GatewayIdentified() }

// validateRule validates a node / global layer rule (icmp allowed: it simply
// never matches proxy traffic).
func (v *validator) validateRule(where string, r model.Rule, nodes map[int64]model.Node) {
	v.validateRuleFor(where, r, nodes, true)
}

// validateRuleFor validates one rule; allowICMP is false for the device
// rules of a device that is only reachable through the proxy inbound.
func (v *validator) validateRuleFor(where string, r model.Rule, nodes map[int64]model.Node, allowICMP bool) {
	v.checkRef(where, r.Outbound, nodes)
	v.checkBackups(where, r.Outbound, r.Backups, nodes)
	if r.Match.IsEmpty() {
		v.add("%s: 没有任何匹配条件", where)
		return
	}
	mc := &matchCtx{where: where, allowICMP: allowICMP}
	v.validateMatch(mc, r.Match, 0, false)
	if mc.leaves > maxRuleLeaves {
		v.add("%s: 条件太多（最多 %d 个）", where, maxRuleLeaves)
	}
	if mc.items > maxRuleItems {
		v.add("%s: 条件内容太多（最多 %d 项）", where, maxRuleItems)
	}
}

type matchCtx struct {
	where     string
	allowICMP bool
	leaves    int
	items     int
}

// validateMatch checks m recursively. depth is the number of enclosing
// logical rules (0 at the root). headless restricts m to the rule-set
// (headless rule) subset.
func (v *validator) validateMatch(mc *matchCtx, m model.RuleMatch, depth int, headless bool) {
	where := mc.where
	if m.Logical != nil {
		lg := m.Logical
		if depth+1 > maxLogicalDepth {
			v.add("%s: %s", where, msgLogicalDepth)
			return
		}
		if lg.Mode != model.LogicalAnd && lg.Mode != model.LogicalOr {
			v.add("%s: %s", where, msgLogicalMode)
		}
		sib := m
		sib.Logical, sib.Invert = nil, false
		if !sib.IsEmpty() {
			v.add("%s: %s", where, msgLogicalSiblings)
		}
		switch {
		case len(lg.Rules) == 0:
			v.add("%s: %s", where, msgLogicalEmpty)
		case len(lg.Rules) > maxLogicalChildren:
			v.add("%s: 组合条件里最多 %d 组", where, maxLogicalChildren)
		}
		for i, c := range lg.Rules {
			if c.IsEmpty() {
				v.add("%s: 组合里的第 %d 组没有任何条件", where, i+1)
				continue
			}
			v.validateMatch(mc, c, depth+1, headless)
		}
		return
	}
	mc.leaves++
	mc.items += len(m.Domain) + len(m.DomainSuffix) + len(m.DomainKeyword) + len(m.DomainRegex) +
		len(m.Geosite) + len(m.GeoIP) + len(m.IPCIDR) + len(m.Port) + len(m.PortRange) + len(m.RuleSet) +
		len(m.SourceIPCIDR) + len(m.SourcePort) + len(m.SourcePortRange) + len(m.Protocol) + len(m.Client)

	if headless {
		var bad []string
		if m.IPIsPrivate {
			bad = append(bad, "目标是局域网地址")
		}
		if len(m.RuleSet) > 0 {
			bad = append(bad, "规则集")
		}
		if len(m.Geosite) > 0 {
			bad = append(bad, "网站分类(geosite)")
		}
		if len(m.GeoIP) > 0 {
			bad = append(bad, "IP 国家(geoip)")
		}
		if len(m.Protocol) > 0 {
			bad = append(bad, "流量类型")
		}
		if len(m.Client) > 0 {
			bad = append(bad, "浏览器类型")
		}
		if m.SourceIPIsPrivate {
			bad = append(bad, "来源是局域网设备")
		}
		if m.IPVersion != 0 {
			bad = append(bad, "IP 版本")
		}
		if len(bad) > 0 {
			v.add("%s: 规则集里不能使用这些条件：%s", where, strings.Join(bad, "、"))
		}
		if m.Network == "icmp" {
			v.add("%s: 规则集里的传输协议只能是 tcp 或 udp", where)
		}
	}

	checkStrs := func(label string, list []string) {
		for _, s := range list {
			if strings.TrimSpace(s) == "" {
				v.add("%s: %s 不能为空", where, label)
			} else if len(s) > maxDomainItemLen {
				v.add("%s: %s 太长（最多 %d 个字符）", where, label, maxDomainItemLen)
			} else if strings.ContainsAny(s, "\r\n\x00") {
				// would break out of its line in Shadowrocket / Quantumult X configs
				v.add("%s: %s 含有换行等控制字符", where, label)
			}
		}
	}
	checkStrs("域名", m.Domain)
	checkStrs("域名后缀", m.DomainSuffix)
	checkStrs("域名关键字", m.DomainKeyword)
	for _, re := range m.DomainRegex {
		if len(re) > maxRegexItemLen {
			v.add("%s: 正则太长（最多 %d 个字符）", where, maxRegexItemLen)
		} else if _, err := regexp.Compile(re); err != nil || re == "" {
			v.add("%s: 正则 %q 无效", where, re)
		}
	}
	for _, c := range m.IPCIDR {
		if !validCIDR(c) {
			v.add("%s: IP 段 %q 无效", where, c)
		}
	}
	for _, c := range m.SourceIPCIDR {
		if !validCIDR(c) {
			v.add("%s: 来源 IP 段 %q 无效", where, c)
		}
	}
	checkPorts := func(label string, ports []int, ranges []string) {
		for _, p := range ports {
			if p < 1 || p > 65535 {
				v.add("%s: %s %d 无效（1-65535）", where, label, p)
			}
		}
		for _, pr := range ranges {
			if _, _, ok := parsePortRange(pr); !ok {
				v.add("%s: %s范围 %q 无效（格式 a:b、:b 或 a:）", where, label, pr)
			}
		}
	}
	checkPorts("端口", m.Port, m.PortRange)
	checkPorts("来源端口", m.SourcePort, m.SourcePortRange)
	switch m.Network {
	case "", "tcp", "udp":
	case "icmp":
		if !mc.allowICMP {
			v.add("%s: %s", where, msgICMPProxyOnly)
		}
	default:
		v.add("%s: 网络类型 %q 无效（tcp、udp 或 icmp）", where, m.Network)
	}
	switch m.IPVersion {
	case 0, 4, 6:
	default:
		v.add("%s: IP 版本 %d 无效（4 或 6）", where, m.IPVersion)
	}
	for _, p := range m.Protocol {
		if !validSniffProtos[p] {
			v.add("%s: 流量类型 %q 无效", where, p)
		}
	}
	for _, c := range m.Client {
		if !validSniffClients[c] {
			v.add("%s: 浏览器类型 %q 无效（chromium、safari、firefox 或 quic-go）", where, c)
		}
	}
	for _, g := range m.Geosite {
		if !geoNameRe.MatchString(g) {
			v.add("%s: geosite 名称 %q 无效", where, g)
		}
	}
	for _, g := range m.GeoIP {
		if !geoNameRe.MatchString(g) {
			v.add("%s: geoip 名称 %q 无效", where, g)
		}
	}
	if !headless && len(m.RuleSet) > 0 {
		for _, name := range m.RuleSet {
			if _, ok := v.ruleSets[name]; !ok {
				v.add("%s: 规则集 %q 不存在", where, name)
			}
		}
		// sing-box merges a single-rule set's address / port / source groups
		// into the outer rule's groups (OR), so mixing them would not mean
		// "AND" — and the rule tester could not explain it. Port and source
		// conditions go into 组合条件 (an independent logical child) instead.
		if len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+len(m.IPCIDR)+
			len(m.Geosite)+len(m.GeoIP)+len(m.Port)+len(m.PortRange)+
			len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange) > 0 || m.IPIsPrivate || m.SourceIPIsPrivate {
			v.add("%s: %s", where, msgRuleSetMixed)
		}
	}
}

// validateRuleSets checks Settings.RuleSets and indexes them by name.
func (v *validator) validateRuleSets(sets []model.UserRuleSet, nodes map[int64]model.Node) {
	v.ruleSets = make(map[string]model.UserRuleSet, len(sets))
	if len(sets) > maxUserRuleSets {
		v.add("设置: 规则集最多 %d 个", maxUserRuleSets)
	}
	for _, c := range model.Catalog {
		v.ruleSets[c.Name] = c.RuleSet()
	}
	for i, rs := range sets {
		where := fmt.Sprintf("规则集 %q", rs.Name)
		if strings.HasPrefix(rs.Name, model.CatalogPrefix) {
			v.add("%s: 名称不能以 %s 开头，它留给内置规则库", where, model.CatalogPrefix)
			continue
		}
		if !ruleSetNameRe.MatchString(rs.Name) {
			v.add("规则集 #%d: 名称 %q 无效（小写字母、数字、- 和 _，最多 32 个字符）", i+1, rs.Name)
		} else if _, dup := v.ruleSets[rs.Name]; dup {
			v.add("%s: 名称重复", where)
		}
		v.ruleSets[rs.Name] = rs
		if utf8.RuneCountInString(rs.Label) > maxRuleSetLabel {
			v.add("%s: 显示名最多 %d 个字符", where, maxRuleSetLabel)
		}
		if utf8.RuneCountInString(rs.Group) > maxRuleSetGroup || utf8.RuneCountInString(rs.Origin) > maxRuleSetLabel || hasControl(rs.Group) || hasControl(rs.Origin) {
			v.add("%s: 分组名最多 %d 个字符、来源最多 %d 个字符，且不能含换行", where, maxRuleSetGroup, maxRuleSetLabel)
		}
		switch rs.Suggest {
		case "", "direct", "proxy", "block":
		default:
			v.add("%s: 建议出口 %q 无效", where, rs.Suggest)
		}
		if rs.Order < 0 || rs.Order > 10000 {
			v.add("%s: 序号无效", where)
		}
		if rs.UpdateInterval != "" && !updateIntervalRe.MatchString(rs.UpdateInterval) {
			v.add("%s: 更新间隔 %q 无效（例如 1d、12h、1h）", where, rs.UpdateInterval)
		} else if strings.HasSuffix(rs.UpdateInterval, "m") {
			// sing-box re-downloads on every interval: keep it polite.
			v.add("%s: 更新间隔最短 1 小时", where)
		}
		switch rs.Kind {
		case model.RuleSetRemote:
			pu, err := url.Parse(rs.URL)
			switch {
			case rs.URL == "" || len(rs.URL) > maxRuleSetURL || err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "":
				v.add("%s: 下载地址必须是 http(s) 网址", where)
			case pu.Scheme == "http":
				// A plain-http rule set can be rewritten on the way (e.g. sending
				// chosen sites 直连 or 拦截).
				v.add("%s: %s", where, msgRuleSetHTTP)
			case !publicRuleSetHost(pu.Hostname()):
				v.add("%s: 下载地址不能是本机或链路本地地址", where)
			}
			if len(rs.Rules) > 0 {
				v.add("%s: 在线规则集不能同时填写规则", where)
			}
			switch rs.Format {
			case "", "binary", "source":
			default:
				v.add("%s: 格式 %q 无效（binary 或 source）", where, rs.Format)
			}
			if rs.Detour.IsReject() {
				v.add("%s: 下载线路不能是 %s", where, string(rs.Detour))
			} else if rs.Detour != "" {
				v.checkRef(where+" 下载线路", rs.Detour, nodes)
			}
		case model.RuleSetInline:
			if rs.URL != "" || rs.Format != "" || rs.Detour != "" {
				v.add("%s: 自己写的规则集不能填写下载地址/格式/下载线路", where)
			}
			switch {
			case len(rs.Rules) == 0:
				v.add("%s: 至少要有一条规则", where)
			case len(rs.Rules) > maxInlineRules:
				v.add("%s: 最多 %d 条规则", where, maxInlineRules)
			}
			for j, m := range rs.Rules {
				rw := fmt.Sprintf("%s 第 %d 条", where, j+1)
				if m.IsEmpty() {
					v.add("%s: 没有任何匹配条件", rw)
					continue
				}
				mc := &matchCtx{where: rw, allowICMP: true} // icmp reported by the headless check
				v.validateMatch(mc, m, 0, true)
				if mc.leaves > maxRuleLeaves {
					v.add("%s: 条件太多（最多 %d 个）", rw, maxRuleLeaves)
				}
				if mc.items > maxRuleItems {
					v.add("%s: 条件内容太多（最多 %d 项）", rw, maxRuleItems)
				}
			}
		default:
			v.add("%s: 类型 %q 无效（remote 或 inline）", where, rs.Kind)
		}
	}
}

// publicRuleSetHost reports whether a rule-set download host may be polled
// by the router: not localhost, and not a literal loopback / link-local
// (incl. cloud metadata 169.254.169.254) / unspecified / multicast address.
// LAN addresses stay allowed (a rule set hosted on the user's own NAS).
func publicRuleSetHost(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return false
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		return true // a DNS name
	}
	a = a.Unmap()
	return !(a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() || a.IsMulticast() || a.IsInterfaceLocalMulticast())
}

// PublicRuleSetHost exports publicRuleSetHost for other rule-set download
// paths (rule providers of external subscriptions).
func PublicRuleSetHost(h string) bool { return publicRuleSetHost(h) }

// ValidateRuleSets validates user rule sets on their own (names, limits and
// every inline rule as a headless rule). Used by the Clash import preview.
func ValidateRuleSets(sets []model.UserRuleSet) []string {
	v := &validator{}
	v.validateRuleSets(sets, nil)
	return v.problems
}

// ValidateMatch validates one rule match as a node / global layer rule
// would be (rule sets must be in sets). Used for imported external rules
// before they can reach a local config.
func ValidateMatch(m model.RuleMatch, sets []model.UserRuleSet) []string {
	v := &validator{ruleSets: map[string]model.UserRuleSet{}}
	for _, c := range model.Catalog {
		v.ruleSets[c.Name] = c.RuleSet()
	}
	for _, rs := range sets {
		v.ruleSets[rs.Name] = rs
	}
	v.validateRule("规则", model.Rule{Enabled: true, Match: m, Outbound: model.OutboundDirect}, nil)
	return v.problems
}

// hasControl reports a control character (line break, NUL …) in s.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
