// Package rulecheck is the 规则体检 (v0.11): a static check of an ordered,
// first-match rule list for rules that never (or only partly) apply because
// an earlier rule already takes the same traffic.
//
// It is conservative: a rule only "covers" a later one through plain
// destination conditions it is certain about (domain, domain_suffix,
// domain_keyword, ip_cidr, and inline rule sets made of those). Rules with
// ports, networks, sources, inversion, logical combinations, geosite /
// geoip or online rule sets never count as covering anything, and a later
// rule with such conditions of its own can be at most partly covered.
package rulecheck

import (
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"

	"switchyard/internal/model"
)

// Ref identifies a rule in the checked list.
type Ref struct {
	Effective int    `json:"effective"` // position in the checked list
	Layer     string `json:"layer"`     // pre | device | node | global | external | profile …
	Index     int    `json:"index"`     // 0-based index within its layer
	Label     string `json:"label"`     // e.g. 「前置全局规则 #2」
	Out       string `json:"out"`       // outbound / target key
}

// Entry is one enabled rule of the list, in order.
type Entry struct {
	Ref
	Match model.RuleMatch
}

// Finding is one rule that is (partly) taken by earlier rules, or (v0.19)
// a rule whose position changes what later rules see.
type Finding struct {
	// Kind: "duplicate" (same conditions as an earlier rule), "shadowed"
	// (every condition is covered: it never applies) or "partial".
	// v0.19 adds "catchall" (Rule takes every connection — of one network
	// when Items is ["tcp"] / ["udp"] — so the Later rules and the default
	// never see it), "invert_broad" (an inverted destination rule: later
	// rules only see its complement), "ip_only_proxy" (proxy path: an
	// IP-only rule never matches a domain request, which falls through to
	// Next = the default) and "ip_before_domain" (gateway path: an IP rule
	// may take resolved traffic of the Later domain rules).
	Kind string `json:"kind"`
	Rule Ref    `json:"rule"`
	By   []Ref  `json:"by"` // the earlier rules that take it (first few)
	// SameOutcome: every covering rule has the same outbound / target, so
	// removing the later rule (or entries) changes nothing.
	SameOutcome bool     `json:"sameOutcome"`
	Items       []string `json:"items"`   // covered entries (first few)
	Covered     int      `json:"covered"` // covered entries
	Total       int      `json:"total"`   // entries the rule has
	// Later (v0.19, catchall / ip_before_domain): later rules affected
	// (first few; Covered is their count).
	Later []Ref `json:"later,omitempty"`
	// Next (v0.19, ip_only_proxy): where a domain request goes instead (the
	// default outbound when known).
	Next string `json:"next,omitempty"`
}

// Conflict kinds (v0.19 adds the last four).
const (
	KindDuplicate      = "duplicate"
	KindShadowed       = "shadowed"
	KindPartial        = "partial"
	KindCatchall       = "catchall"
	KindInvertBroad    = "invert_broad"
	KindIPOnlyProxy    = "ip_only_proxy"
	KindIPBeforeDomain = "ip_before_domain"
)

const (
	maxBy    = 3
	maxItems = 8
)

type item struct {
	// domain | suffix | subsuffix (a leading-dot domain_suffix: subdomains
	// only, not the name itself — sing-box semantics) | keyword | ip |
	// (v0.19) geosite | geoip | set (an online rule set) | private
	// (ipIsPrivate): the named kinds cover by exact name only.
	kind string
	val  string
	pfx  netip.Prefix
}

// coverer is what earlier pure-destination rules contribute.
type coverer struct {
	domains  map[string]int // value → first entry index
	suffixes map[string]int // name and its subdomains
	subOnly  map[string]int // subdomains only (".x")
	keywords []kwEntry
	ips      []ipEntry
	names    map[string]int // v0.19: "geosite:cn", "geoip:cn", "set:x", "private:" → first entry
}

type kwEntry struct {
	kw string
	at int
}

type ipEntry struct {
	pfx netip.Prefix
	at  int
}

// Options tune Check.
type Options struct {
	// SniffAware (proxy devices): from the first rule using protocol /
	// client on, sing-box sniffs every connection of the device and domain
	// conditions match the sniffed name, so domain coverage built before
	// that point no longer carries over.
	SniffAware bool
	// Proxy / Gateway (v0.19): the list is evaluated on that path (a device
	// may use both). They turn on the path-specific kinds: ip_only_proxy
	// (Proxy) and ip_before_domain plus 0.0.0.0/0+::/0 catch-alls (Gateway
	// only).
	Proxy   bool
	Gateway bool
	// Default (v0.19) is the list's fallback outbound / target ("" =
	// unknown): a catch-all that is last and goes there is harmless, and
	// ip_only_proxy names it as Next.
	Default string
}

// Check analyses entries (enabled rules only, in evaluation order). sets
// are the user rule sets, used to expand inline sets.
func Check(entries []Entry, sets []model.UserRuleSet, opts ...Options) []Finding {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	sniffed := false
	byName := map[string]model.UserRuleSet{}
	for _, s := range sets {
		byName[s.Name] = s
	}
	cov := newCoverer()
	seenKey := map[string]int{}
	var out []Finding
	for i, e := range entries {
		if o.SniffAware && !sniffed && e.Match.UsesSniff() {
			sniffed = true
			// domain coverage (incl. geosite / domain rule sets) restarts;
			// IP coverage stays
			ips := cov.ips
			geoip := map[string]int{}
			for k, v := range cov.names {
				if strings.HasPrefix(k, "geoip:") || strings.HasPrefix(k, "private:") {
					geoip[k] = v
				}
			}
			cov = newCoverer()
			cov.ips, cov.names = ips, geoip
			seenKey = map[string]int{}
		}
		if c := catchAll(e.Match, o); c != "" {
			f := Finding{Kind: KindCatchall, Rule: e.Ref, Items: []string{c}, Total: 1, Covered: len(entries) - i - 1}
			for _, l := range entries[i+1:] {
				if len(f.Later) == maxBy {
					break
				}
				f.Later = append(f.Later, l.Ref)
			}
			f.SameOutcome = f.Covered == 0 && o.Default != "" && e.Out == o.Default
			if c == "all" {
				// nothing after it is ever evaluated: report only this
				return append(out, f)
			}
			out = append(out, f)
		}
		if invertBroad(e.Match) {
			out = append(out, Finding{Kind: KindInvertBroad, Rule: e.Ref, Total: 1, Items: destLabels(e.Match)})
		}
		if o.Proxy {
			if f, ok := ipOnlyProxy(entries, i, o); ok {
				out = append(out, f)
			}
		}
		if o.Gateway {
			if f, ok := ipBeforeDomain(entries, i); ok {
				out = append(out, f)
			}
		}
		key := canonical(e.Match)
		if j, dup := seenKey[key]; dup {
			out = append(out, Finding{Kind: KindDuplicate, Rule: e.Ref, By: []Ref{entries[j].Ref},
				SameOutcome: entries[j].Out == e.Out, Total: 1, Covered: 1})
			continue
		}
		seenKey[key] = i
		items, exact, pure := itemsOf(e.Match, byName)
		if len(items) > 0 {
			f := Finding{Rule: e.Ref, Total: len(items), SameOutcome: true}
			by := map[int]bool{}
			for _, it := range items {
				at, ok := cov.covers(it)
				if !ok {
					continue
				}
				f.Covered++
				if len(f.Items) < maxItems {
					f.Items = append(f.Items, it.label())
				}
				if entries[at].Out != e.Out {
					f.SameOutcome = false
				}
				if !by[at] {
					by[at] = true
					if len(f.By) < maxBy {
						f.By = append(f.By, entries[at].Ref)
					}
				}
			}
			if f.Covered > 0 {
				f.Kind = KindPartial
				if f.Covered == f.Total && exact {
					f.Kind = KindShadowed
				}
				out = append(out, f)
			}
		}
		if pure {
			cov.add(items, i)
		}
	}
	return out
}

func newCoverer() coverer {
	return coverer{domains: map[string]int{}, suffixes: map[string]int{}, subOnly: map[string]int{}, names: map[string]int{}}
}

// Covers (v0.19) reports which destination entries of later are certainly
// matched by earlier (a pure destination match; otherwise nothing), as
// labels. Used by the gateway DNS checks on compiled DNS rules.
func Covers(earlier, later model.RuleMatch, sets []model.UserRuleSet) []string {
	byName := map[string]model.UserRuleSet{}
	for _, s := range sets {
		byName[s.Name] = s
	}
	ei, _, pure := itemsOf(earlier, byName)
	if !pure {
		return nil
	}
	c := newCoverer()
	c.add(ei, 0)
	li, _, _ := itemsOf(later, byName)
	var out []string
	for _, it := range li {
		if _, ok := c.covers(it); ok {
			out = append(out, it.label())
		}
	}
	return out
}

func (it item) label() string {
	switch it.kind {
	case "geosite", "geoip":
		return it.kind + ":" + it.val
	case "set":
		return "规则集:" + it.val
	case "private":
		return "局域网/私有地址"
	case "subsuffix":
		return "." + it.val
	}
	return it.val
}

// hasDest reports whether m has a destination condition of its own.
func hasDest(m model.RuleMatch) bool {
	return len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+len(m.Geosite)+
		len(m.GeoIP)+len(m.IPCIDR)+len(m.RuleSet) > 0 || m.IPIsPrivate
}

// hasOther reports whether m has a source / sniff / IP-version condition.
func hasOther(m model.RuleMatch) bool {
	return len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange)+len(m.Protocol)+len(m.Client) > 0 ||
		m.SourceIPIsPrivate || m.IPVersion != 0
}

// domainShaped reports whether m has a condition that can match a domain
// request before it is resolved.
func domainShaped(m model.RuleMatch) bool {
	return len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+len(m.Geosite)+len(m.RuleSet) > 0
}

// ipOnly reports whether m's destination conditions are IP ones only
// (ip_cidr / geoip / ipIsPrivate), with at least one.
func ipOnly(m model.RuleMatch) bool {
	return !domainShaped(m) && (len(m.GeoIP)+len(m.IPCIDR) > 0 || m.IPIsPrivate)
}

// IPOnly (v0.19) is ipOnly for callers outside (gateway DNS checks): a
// plain rule (no invert / logical) whose destinations are IP ones only.
func IPOnly(m model.RuleMatch) bool { return m.Logical == nil && !m.Invert && ipOnly(m) }

// DomainShaped (v0.19) reports whether m (or a logical child) has a
// condition that matches a domain before resolution.
func DomainShaped(m model.RuleMatch) bool {
	if domainShaped(m) {
		return true
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			if DomainShaped(c) {
				return true
			}
		}
	}
	return false
}

// matchesAnyDomain reports whether re (unanchored, as sing-box uses it)
// matches every host name: it matches the empty string anywhere, so a
// search finds it in any name — unless it is anchored.
func matchesAnyDomain(re string) bool {
	r, err := regexp.Compile(re)
	if err != nil {
		return false
	}
	for _, h := range []string{"", "a", "example.com", "x-1.y.z.example.org", "中文.cn"} {
		if !r.MatchString(h) {
			return false
		}
	}
	return true
}

// portsAll reports whether the ports / ranges cover 1-65535.
func portsAll(ports []int, ranges []string) bool {
	if len(ports)+len(ranges) == 0 {
		return false
	}
	var seen [65536]bool
	for _, p := range ports {
		if p >= 1 && p <= 65535 {
			seen[p] = true
		}
	}
	for _, r := range ranges {
		a, b, ok := strings.Cut(strings.TrimSpace(r), ":")
		if !ok {
			continue
		}
		lo, hi := 1, 65535
		if a != "" {
			if n, ok := atoi(a); ok {
				lo = n
			} else {
				continue
			}
		}
		if b != "" {
			if n, ok := atoi(b); ok {
				hi = n
			} else {
				continue
			}
		}
		for p := max(lo, 1); p <= min(hi, 65535); p++ {
			seen[p] = true
		}
	}
	for p := 1; p <= 65535; p++ {
		if !seen[p] {
			return false
		}
	}
	return true
}

func atoi(s string) (int, bool) {
	n := 0
	if s == "" || len(s) > 5 {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// catchAll returns "all" when m takes every connection, "tcp" / "udp" when
// it takes every connection of that network, "" otherwise. A regex that
// matches every name counts as "all" (it takes every domain request).
func catchAll(m model.RuleMatch, o Options) string {
	if m.Invert || m.Logical != nil || hasOther(m) {
		return ""
	}
	if hasDest(m) {
		if len(m.Port)+len(m.PortRange) > 0 && !portsAll(m.Port, m.PortRange) || m.Network != "" {
			return ""
		}
		for _, re := range m.DomainRegex {
			if matchesAnyDomain(re) {
				return "all"
			}
		}
		if o.Gateway && !o.Proxy {
			v4, v6 := false, false
			for _, c := range m.IPCIDR {
				if p, ok := parsePrefix(c); ok && p.Bits() == 0 {
					if p.Addr().Is4() {
						v4 = true
					} else {
						v6 = true
					}
				}
			}
			if v4 && v6 {
				return "all"
			}
		}
		return ""
	}
	full := len(m.Port)+len(m.PortRange) == 0 || portsAll(m.Port, m.PortRange)
	if !full {
		return ""
	}
	switch m.Network {
	case "":
		if len(m.Port)+len(m.PortRange) == 0 {
			return "" // an empty match is rejected by validation anyway
		}
		return "all"
	case "tcp", "udp":
		return m.Network
	}
	return "" // icmp
}

// invertBroad: an inverted rule on destinations only (later rules only see
// what it lists).
func invertBroad(m model.RuleMatch) bool {
	return m.Invert && m.Logical == nil && hasDest(m) && !hasOther(m)
}

// destLabels lists m's destination entries (first few) for wording.
func destLabels(m model.RuleMatch) []string {
	var out []string
	add := func(prefix string, vals []string) {
		for _, v := range vals {
			if len(out) < maxItems {
				out = append(out, prefix+v)
			}
		}
	}
	add("", m.Domain)
	add("", m.DomainSuffix)
	add("", m.DomainKeyword)
	add("geosite:", m.Geosite)
	add("geoip:", m.GeoIP)
	add("", m.IPCIDR)
	add("规则集:", m.RuleSet)
	if m.IPIsPrivate && len(out) < maxItems {
		out = append(out, "局域网/私有地址")
	}
	return out
}

// ipOnlyProxy: on the proxy path a rule with IP destinations only never
// matches a domain request (no DNS resolution happens there).
func ipOnlyProxy(entries []Entry, i int, o Options) (Finding, bool) {
	m := entries[i].Match
	if m.Invert || m.Logical != nil || !ipOnly(m) {
		return Finding{}, false
	}
	f := Finding{Kind: KindIPOnlyProxy, Rule: entries[i].Ref, Total: 1, Items: destLabels(m), Next: o.Default}
	f.SameOutcome = o.Default != "" && entries[i].Out == o.Default
	return f, true
}

// wideIP reports whether m is an IP rule wide enough to take resolved
// traffic of unrelated domains: a geoip (not private) or a prefix of /16
// (IPv4) / /32 (IPv6) or wider that is not a private range.
func wideIP(m model.RuleMatch) bool {
	if m.Invert || m.Logical != nil || !ipOnly(m) {
		return false
	}
	for _, g := range m.GeoIP {
		if g != "private" {
			return true
		}
	}
	for _, c := range m.IPCIDR {
		p, ok := parsePrefix(c)
		if !ok || p.Addr().IsPrivate() || p.Addr().IsLoopback() || p.Addr().IsLinkLocalUnicast() {
			continue
		}
		if p.Addr().Is4() && p.Bits() <= 16 || p.Addr().Is6() && p.Bits() <= 32 {
			return true
		}
	}
	return false
}

// ipBeforeDomain: on the gateway path a wide IP rule decides before later
// domain rules once their names are resolved (only when the exits differ;
// later reject rules are left out: blocking by name rarely meets this).
func ipBeforeDomain(entries []Entry, i int) (Finding, bool) {
	e := entries[i]
	if !wideIP(e.Match) {
		return Finding{}, false
	}
	f := Finding{Kind: KindIPBeforeDomain, Rule: e.Ref, Total: 1, Items: destLabels(e.Match)}
	for _, l := range entries[i+1:] {
		if l.Out == e.Out || l.Out == string(model.OutboundBlock) || l.Out == string(model.OutboundDrop) ||
			l.Match.Invert || !DomainShaped(l.Match) {
			continue
		}
		f.Covered++
		if len(f.Later) < maxBy {
			f.Later = append(f.Later, l.Ref)
		}
	}
	return f, f.Covered > 0
}

// itemsOf returns the destination entries of m (inline sets expanded),
// exact = they are all of m's destination conditions (so covering every
// item means the rule never applies), and pure = m is nothing but those
// entries (it may cover later rules).
func itemsOf(m model.RuleMatch, sets map[string]model.UserRuleSet) (items []item, exact, pure bool) {
	if m.Invert {
		return nil, false, false
	}
	if m.Logical != nil {
		// v0.19: OR of plain children = the union of their entries; AND
		// is never a coverer and only "partly" covered
		if m.Logical.Mode != model.LogicalOr || !logicalOnly(m) {
			return nil, false, false
		}
		exact, pure = true, true
		for _, c := range m.Logical.Rules {
			ci, ce, cp := itemsOf(c, sets)
			if len(ci) == 0 {
				return nil, false, false
			}
			items = append(items, ci...)
			exact, pure = exact && ce, pure && cp
		}
		return items, exact, pure
	}
	exact = len(m.DomainRegex) == 0
	extra := len(m.Port)+len(m.PortRange)+len(m.SourceIPCIDR)+len(m.SourcePort)+len(m.SourcePortRange)+
		len(m.Protocol)+len(m.Client) > 0 || m.Network != "" || m.IPVersion != 0 || m.SourceIPIsPrivate
	pure = exact && !extra
	add := func(kind string, vals []string) {
		for _, v := range vals {
			v = strings.ToLower(strings.TrimSpace(v))
			k := kind
			if kind == "suffix" && strings.HasPrefix(v, ".") {
				k, v = "subsuffix", strings.TrimPrefix(v, ".")
			}
			if v != "" {
				items = append(items, item{kind: k, val: v})
			}
		}
	}
	add("domain", m.Domain)
	add("suffix", m.DomainSuffix)
	add("keyword", m.DomainKeyword)
	add("geosite", m.Geosite)
	add("geoip", m.GeoIP)
	if m.IPIsPrivate {
		items = append(items, item{kind: "private"})
	}
	for _, c := range m.IPCIDR {
		if p, ok := parsePrefix(c); ok {
			items = append(items, item{kind: "ip", val: c, pfx: p})
		} else {
			exact, pure = false, false
		}
	}
	for _, n := range m.RuleSet {
		rs, ok := sets[n]
		if !ok || rs.Kind != model.RuleSetInline {
			// v0.19: an online (or unknown) set is one opaque entry,
			// covered only by the same set
			items = append(items, item{kind: "set", val: n})
			continue
		}
		for _, sub := range rs.Rules {
			si, se, sp := itemsOf(sub, sets)
			items = append(items, si...)
			if !se || !sp {
				exact, pure = false, false
			}
		}
	}
	return items, exact, pure
}

// logicalOnly reports whether m has nothing but its logical part.
func logicalOnly(m model.RuleMatch) bool {
	m.Logical, m.Invert = nil, false
	return m.IsEmpty()
}

func parsePrefix(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(strings.TrimSpace(s)); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func (c *coverer) add(items []item, at int) {
	for _, it := range items {
		switch it.kind {
		case "domain":
			if _, ok := c.domains[it.val]; !ok {
				c.domains[it.val] = at
			}
		case "suffix":
			if _, ok := c.suffixes[it.val]; !ok {
				c.suffixes[it.val] = at
			}
		case "subsuffix":
			if _, ok := c.subOnly[it.val]; !ok {
				c.subOnly[it.val] = at
			}
		case "keyword":
			c.keywords = append(c.keywords, kwEntry{it.val, at})
		case "ip":
			c.ips = append(c.ips, ipEntry{it.pfx, at})
		default:
			if _, ok := c.names[it.kind+":"+it.val]; !ok {
				c.names[it.kind+":"+it.val] = at
			}
		}
	}
}

// covers reports the first earlier entry that takes every host it matches.
func (c *coverer) covers(it item) (int, bool) {
	best, found := 0, false
	take := func(at int) {
		if !found || at < best {
			best, found = at, true
		}
	}
	switch it.kind {
	case "domain", "suffix", "subsuffix":
		if it.kind == "domain" {
			if at, ok := c.domains[it.val]; ok {
				take(at)
			}
		}
		// a suffix t covers v when v == t or v ends with "."+t; a
		// subdomains-only suffix .t covers v only when v ends with "."+t —
		// or v == t when v itself is subdomains-only
		for v, self := it.val, true; v != ""; self = false {
			if at, ok := c.suffixes[v]; ok {
				take(at)
			}
			if at, ok := c.subOnly[v]; ok && (!self || it.kind == "subsuffix") {
				take(at)
			}
			i := strings.IndexByte(v, '.')
			if i < 0 {
				break
			}
			v = v[i+1:]
		}
		for _, k := range c.keywords {
			if strings.Contains(it.val, k.kw) {
				take(k.at)
			}
		}
	case "keyword":
		for _, k := range c.keywords {
			if strings.Contains(it.val, k.kw) {
				take(k.at)
			}
		}
	case "ip":
		for _, p := range c.ips {
			if p.pfx.Bits() <= it.pfx.Bits() && p.pfx.Contains(it.pfx.Addr()) {
				take(p.at)
			}
		}
	default:
		if at, ok := c.names[it.kind+":"+it.val]; ok {
			take(at)
		}
	}
	return best, found
}

func canonical(m model.RuleMatch) string {
	b, _ := json.Marshal(m)
	return string(b)
}
