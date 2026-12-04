package subscribe

// Conversion of model.RuleMatch into client rule lines.
//
// A sing-box default rule ANDs its condition groups and ORs the items
// inside a group (destination: domain-ish AND ip items together — sing-box
// ORs domain, domain_suffix, …, ip_cidr, ip_is_private as one group; ports,
// network, source ip, source ports). That is turned into an expression tree; a rule that is a
// single atom, or an OR of atoms, becomes one client line per atom (same
// order, same target: equivalent); anything else needs the client's
// logical rules (AND / OR / NOT). A rule with any condition the client
// cannot express is dropped WHOLE with a warning: dropping only a condition
// would make it match more than it should.

import (
	"fmt"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

type atomKind int

const (
	aDomain atomKind = iota
	aSuffix
	aKeyword
	aRegex
	aGeosite
	aRuleSet // user rule set: value = name
	aExtSet  // external provider atom: value = provider name
	aGeoIP
	aCIDR
	aPort
	aPortRange // value "a:b" (sing-box syntax)
	aNetwork
	aSrcCIDR
	aSrcPort
	aSrcPortRange
)

type atom struct {
	k atomKind
	v string
}

type expr struct {
	op   string // atom | and | or | not
	a    atom
	kids []expr
}

// Private ranges used for ipIsPrivate / sourceIpIsPrivate (the sing-box
// ip_is_private set, close enough for client rules).
var privateCIDRs = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4",
	"::1/128", "fc00::/7", "fe80::/10", "ff00::/8",
}

// ExtSetPrefix marks a RuleMatch.RuleSet entry that refers to an external
// subscription's rule provider (internal/extsub writes these). Such names
// never collide with user rule sets (their names cannot contain ':').
const ExtSetPrefix = "ext:"

// unsupportedAll lists conditions no client output can express.
func unsupportedAll(m model.RuleMatch) []string {
	var out []string
	if m.IPVersion != 0 {
		out = append(out, "IP 版本")
	}
	if len(m.Protocol) > 0 {
		out = append(out, "协议嗅探")
	}
	if len(m.Client) > 0 {
		out = append(out, "QUIC 客户端")
	}
	return out
}

// buildExpr converts m into an expression. problems lists conditions that
// no client can express (the rule must be dropped everywhere).
func buildExpr(m model.RuleMatch) (expr, []string) {
	var problems []string
	var e expr
	if m.Logical != nil {
		e = expr{op: m.Logical.Mode}
		for _, c := range m.Logical.Rules {
			ce, p := buildExpr(c)
			problems = append(problems, p...)
			e.kids = append(e.kids, ce)
		}
	} else {
		problems = append(problems, unsupportedAll(m)...)
		var groups [][]atom
		add := func(g []atom) {
			if len(g) > 0 {
				groups = append(groups, g)
			}
		}
		var dom []atom
		for _, v := range m.Domain {
			dom = append(dom, atom{aDomain, strings.ToLower(v)})
		}
		for _, v := range m.DomainSuffix {
			dom = append(dom, atom{aSuffix, strings.ToLower(strings.TrimPrefix(v, "."))})
		}
		for _, v := range m.DomainKeyword {
			dom = append(dom, atom{aKeyword, strings.ToLower(v)})
		}
		for _, v := range m.DomainRegex {
			dom = append(dom, atom{aRegex, v})
		}
		for _, v := range m.Geosite {
			dom = append(dom, atom{aGeosite, v})
		}
		for _, v := range m.RuleSet {
			if n, ok := strings.CutPrefix(v, ExtSetPrefix); ok {
				dom = append(dom, atom{aExtSet, n})
			} else {
				dom = append(dom, atom{aRuleSet, v})
			}
		}
		var ip []atom
		for _, v := range m.GeoIP {
			if v == "private" {
				for _, c := range privateCIDRs {
					ip = append(ip, atom{aCIDR, c})
				}
				continue
			}
			ip = append(ip, atom{aGeoIP, v})
		}
		for _, v := range m.IPCIDR {
			ip = append(ip, atom{aCIDR, withBits(v)})
		}
		if m.IPIsPrivate {
			for _, c := range privateCIDRs {
				ip = append(ip, atom{aCIDR, c})
			}
		}
		// one destination group: domain-ish OR ip (v0.11 fix — it used to
		// AND them, narrower than sing-box)
		add(append(dom, ip...))
		var port []atom
		for _, v := range m.Port {
			port = append(port, atom{aPort, strconv.Itoa(v)})
		}
		for _, v := range m.PortRange {
			port = append(port, atom{aPortRange, v})
		}
		add(port)
		if m.Network != "" {
			if m.Network == "icmp" {
				problems = append(problems, "ICMP")
			} else {
				add([]atom{{aNetwork, m.Network}})
			}
		}
		var src []atom
		for _, v := range m.SourceIPCIDR {
			src = append(src, atom{aSrcCIDR, withBits(v)})
		}
		if m.SourceIPIsPrivate {
			for _, c := range privateCIDRs {
				src = append(src, atom{aSrcCIDR, c})
			}
		}
		add(src)
		var sp []atom
		for _, v := range m.SourcePort {
			sp = append(sp, atom{aSrcPort, strconv.Itoa(v)})
		}
		for _, v := range m.SourcePortRange {
			sp = append(sp, atom{aSrcPortRange, v})
		}
		add(sp)
		e = expr{op: "and"}
		for _, g := range groups {
			if len(g) == 1 {
				e.kids = append(e.kids, expr{op: "atom", a: g[0]})
				continue
			}
			o := expr{op: "or"}
			for _, a := range g {
				o.kids = append(o.kids, expr{op: "atom", a: a})
			}
			e.kids = append(e.kids, o)
		}
		if len(e.kids) == 0 {
			problems = append(problems, "没有任何条件")
		} else if len(e.kids) == 1 {
			e = e.kids[0]
		}
	}
	if m.Invert {
		e = expr{op: "not", kids: []expr{e}}
	}
	return e, problems
}

// flatAtoms returns the atoms when e is an atom or an OR of atoms.
func flatAtoms(e expr) ([]atom, bool) {
	switch e.op {
	case "atom":
		return []atom{e.a}, true
	case "or":
		var out []atom
		for _, k := range e.kids {
			if k.op != "atom" {
				return nil, false
			}
			out = append(out, k.a)
		}
		return out, true
	}
	return nil, false
}

// portRangeDash turns "a:b" / ":b" / "a:" into "a-b".
func portRangeDash(v string) string {
	a, b, _ := strings.Cut(v, ":")
	if a == "" {
		a = "1"
	}
	if b == "" {
		b = "65535"
	}
	return a + "-" + b
}

// withBits turns a bare address (sing-box takes it) into the prefix the
// clients want.
func withBits(v string) string {
	switch {
	case strings.Contains(v, "/"):
		return v
	case isV6(v):
		return v + "/128"
	}
	return v + "/32"
}

func isV6(cidr string) bool { return strings.Contains(cidr, ":") }

// clashAtom renders an atom for mihomo ("" = unsupported).
func clashAtom(a atom) (string, string) {
	switch a.k {
	case aDomain:
		return "DOMAIN," + a.v, ""
	case aSuffix:
		return "DOMAIN-SUFFIX," + a.v, ""
	case aKeyword:
		return "DOMAIN-KEYWORD," + a.v, ""
	case aRegex:
		return "DOMAIN-REGEX," + a.v, ""
	case aGeosite:
		// The panel serves the lists it has itself, so a phone needs no
		// geosite.dat (4 MB from GitHub) for them.
		if model.BundledList("geosite-" + a.v) {
			return "RULE-SET,geosite-" + a.v, ""
		}
		return "GEOSITE," + a.v, ""
	case aRuleSet:
		return "RULE-SET,user-" + a.v, ""
	case aExtSet:
		return "RULE-SET," + a.v, ""
	case aGeoIP:
		return "GEOIP," + strings.ToUpper(a.v), ""
	case aCIDR:
		if isV6(a.v) {
			return "IP-CIDR6," + a.v + ",no-resolve", ""
		}
		return "IP-CIDR," + a.v + ",no-resolve", ""
	case aPort:
		return "DST-PORT," + a.v, ""
	case aPortRange:
		return "DST-PORT," + portRangeDash(a.v), ""
	case aNetwork:
		return "NETWORK," + strings.ToUpper(a.v), ""
	case aSrcCIDR:
		return "SRC-IP-CIDR," + a.v, ""
	case aSrcPort:
		return "SRC-PORT," + a.v, ""
	case aSrcPortRange:
		return "SRC-PORT," + portRangeDash(a.v), ""
	}
	return "", "未知条件"
}

// rocketAtom renders an atom for Shadowrocket.
func rocketAtom(a atom, url func(string) string) (string, string) {
	switch a.k {
	case aDomain:
		return "DOMAIN," + a.v, ""
	case aSuffix:
		return "DOMAIN-SUFFIX," + a.v, ""
	case aKeyword:
		return "DOMAIN-KEYWORD," + a.v, ""
	case aRegex:
		return "", "Shadowrocket 不支持域名正则"
	case aGeosite:
		return "RULE-SET," + url("geosite-"+a.v), ""
	case aRuleSet:
		return "RULE-SET," + url("user-"+a.v), ""
	case aExtSet:
		return "RULE-SET," + url(a.v), ""
	case aGeoIP:
		return "GEOIP," + strings.ToUpper(a.v), ""
	case aCIDR:
		if isV6(a.v) {
			return "IP-CIDR6," + a.v + ",no-resolve", ""
		}
		return "IP-CIDR," + a.v + ",no-resolve", ""
	case aPort:
		return "DST-PORT," + a.v, ""
	case aPortRange:
		return "", "Shadowrocket 不支持端口范围"
	case aNetwork:
		return "", "Shadowrocket 不支持按 TCP/UDP 区分"
	case aSrcCIDR, aSrcPort, aSrcPortRange:
		return "", "Shadowrocket 不支持按来源地址/端口区分"
	}
	return "", "未知条件"
}

// quanxAtom renders an atom for Quantumult X filter_local ("" = unsupported;
// rule-set atoms are handled by the caller).
func quanxAtom(a atom) (string, string) {
	switch a.k {
	case aDomain:
		return "HOST," + a.v, ""
	case aSuffix:
		return "HOST-SUFFIX," + a.v, ""
	case aKeyword:
		return "HOST-KEYWORD," + a.v, ""
	case aRegex:
		return "", "Quantumult X 不支持域名正则"
	case aGeoIP:
		return "GEOIP," + strings.ToUpper(a.v), ""
	case aCIDR:
		if isV6(a.v) {
			return "IP6-CIDR," + a.v, ""
		}
		return "IP-CIDR," + a.v, ""
	case aPort, aPortRange:
		return "", "Quantumult X 不支持按端口区分"
	case aNetwork:
		return "", "Quantumult X 不支持按 TCP/UDP 区分"
	case aSrcCIDR, aSrcPort, aSrcPortRange:
		return "", "Quantumult X 不支持按来源地址/端口区分"
	}
	return "", "未知条件"
}

// logicalLine renders e with Surge/mihomo logical syntax: AND,((a),(b)).
// atomFn returns ("", reason) for unsupported atoms.
func logicalLine(e expr, atomFn func(atom) (string, string)) (string, string) {
	switch e.op {
	case "atom":
		s, why := atomFn(e.a)
		if s == "" {
			return "", why
		}
		// no-resolve is a rule option, not part of a sub-rule
		s = strings.TrimSuffix(s, ",no-resolve")
		return s, ""
	case "and", "or", "not":
		parts := make([]string, 0, len(e.kids))
		for _, k := range e.kids {
			s, why := logicalLine(k, atomFn)
			if s == "" {
				return "", why
			}
			parts = append(parts, "("+s+")")
		}
		return strings.ToUpper(e.op) + ",(" + strings.Join(parts, ",") + ")", ""
	}
	return "", "未知条件"
}

// lines renders one rule for a Surge-like client (clash / shadowrocket):
// one line per atom when flat, else one logical line. ok=false = dropped.
func surgeLines(r Rule, policy string, atomFn func(atom) (string, string), w *warner, client string) []string {
	e, probs := buildExpr(r.Match)
	if len(probs) > 0 {
		w.rule(r, "%s 不支持「%s」，整条规则已跳过", client, strings.Join(probs, "、"))
		return nil
	}
	if atoms, ok := flatAtoms(e); ok {
		var out []string
		for _, a := range atoms {
			s, why := atomFn(a)
			if s == "" {
				w.rule(r, "%s，整条规则已跳过", why)
				return nil
			}
			out = append(out, withPolicy(s, policy))
		}
		return out
	}
	s, why := logicalLine(e, atomFn)
	if s == "" {
		w.rule(r, "%s，整条规则已跳过", why)
		return nil
	}
	return []string{s + "," + policy}
}

// noResolve wraps a Clash / Shadowrocket atom renderer so IP lines get
// ",no-resolve": the client then only tests them against connections that
// already carry an IP and never resolves a domain locally for them. GEOIP
// and remote rule sets follow the profile's switch (v0.19); on Clash the
// rule sets kept on this server (RuleSetRef.NoResolve) always have it — on
// Shadowrocket it is on the lines inside the list. Inside a logical rule the
// option is dropped (logicalLine), as for IP-CIDR.
func noResolve(fn func(atom) (string, string), p Profile, clash bool) func(atom) (string, string) {
	return func(a atom) (string, string) {
		s, why := fn(a)
		on := a.k == aGeoIP && p.GeoIPNoResolve ||
			a.k == aRuleSet && clash && (p.GeoIPNoResolve || p.UserRuleSets[a.v].NoResolve)
		if on && s != "" && !strings.HasSuffix(s, ",no-resolve") {
			s += ",no-resolve"
		}
		return s, why
	}
}

// withPolicy inserts the policy before a trailing ",no-resolve".
func withPolicy(s, policy string) string {
	if base, ok := strings.CutSuffix(s, ",no-resolve"); ok {
		return base + "," + policy + ",no-resolve"
	}
	return s + "," + policy
}

func ruleLabel(r Rule) string {
	return fmt.Sprintf("%s #%d", r.Layer, r.Index+1)
}
