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

// Finding is one rule that is (partly) taken by earlier rules.
type Finding struct {
	// Kind: "duplicate" (same conditions as an earlier rule), "shadowed"
	// (every condition is covered: it never applies) or "partial".
	Kind string `json:"kind"`
	Rule Ref    `json:"rule"`
	By   []Ref  `json:"by"` // the earlier rules that take it (first few)
	// SameOutcome: every covering rule has the same outbound / target, so
	// removing the later rule (or entries) changes nothing.
	SameOutcome bool     `json:"sameOutcome"`
	Items       []string `json:"items"`   // covered entries (first few)
	Covered     int      `json:"covered"` // covered entries
	Total       int      `json:"total"`   // entries the rule has
}

const (
	maxBy    = 3
	maxItems = 8
)

type item struct {
	// domain | suffix | subsuffix (a leading-dot domain_suffix: subdomains
	// only, not the name itself — sing-box semantics) | keyword | ip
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
	cov := coverer{domains: map[string]int{}, suffixes: map[string]int{}, subOnly: map[string]int{}}
	seenKey := map[string]int{}
	var out []Finding
	for i, e := range entries {
		if o.SniffAware && !sniffed && e.Match.UsesSniff() {
			sniffed = true
			cov.domains, cov.suffixes, cov.subOnly, cov.keywords = map[string]int{}, map[string]int{}, map[string]int{}, nil
			seenKey = map[string]int{}
		}
		key := canonical(e.Match)
		if j, dup := seenKey[key]; dup {
			out = append(out, Finding{Kind: "duplicate", Rule: e.Ref, By: []Ref{entries[j].Ref},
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
					f.Items = append(f.Items, it.val)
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
				f.Kind = "partial"
				if f.Covered == f.Total && exact {
					f.Kind = "shadowed"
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

// itemsOf returns the destination entries of m (inline sets expanded),
// exact = they are all of m's destination conditions (so covering every
// item means the rule never applies), and pure = m is nothing but those
// entries (it may cover later rules).
func itemsOf(m model.RuleMatch, sets map[string]model.UserRuleSet) (items []item, exact, pure bool) {
	if m.Invert || m.Logical != nil {
		return nil, false, false
	}
	exact = len(m.Geosite)+len(m.GeoIP)+len(m.DomainRegex) == 0 && !m.IPIsPrivate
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
			exact, pure = false, false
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
	}
	return best, found
}

func canonical(m model.RuleMatch) string {
	b, _ := json.Marshal(m)
	return string(b)
}
