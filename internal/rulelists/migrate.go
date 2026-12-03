package rulelists

// Switching a rule list from the old built-in sets (lib-*, seeded by
// v0.11–v0.21) to the categories of model.Catalog.

import (
	"regexp"
	"slices"
	"strings"

	"switchyard/internal/model"
)

// Item is one rule as the switch sees it. Target is opaque ("direct",
// "block", "node:3", "group:1" …).
type Item struct {
	Enabled bool            `json:"enabled"`
	Match   model.RuleMatch `json:"match"`
	Target  string          `json:"target"`
}

// NewRule is a rule of the converted list. From is the index of the old rule
// it comes from: the same target, backups and so on. Category is set when
// the match is a built-in category (or the 国内 IP rule, "geoip-cn").
type NewRule struct {
	From     int             `json:"from"`
	Category string          `json:"category,omitempty"`
	Match    model.RuleMatch `json:"match"`
	Note     string          `json:"note"`
	Enabled  bool            `json:"enabled"`
	Target   string          `json:"target"`
}

// legacy maps every old built-in set to the categories that replace it.
// lib-direct-custom (个人例外) is the user's own list by nature: kept as is.
var legacy = map[string][]string{
	"lib-lan":          {"lan"},
	"lib-ai":           {"ai", "ai-support"},
	"lib-ads":          {"ads"},
	"lib-apple-proxy":  {"dev"},
	"lib-apple-direct": {"apple"},
	"lib-cn-direct":    {"cn", "cn-more"},
	"lib-cn-tld":       {"cn"},
	"lib-proxy-key":    {"streaming", "google", "social"},
	"lib-proxy":        {"streaming", "google", "finance", "social", "dev", "microsoft", "games"},
	"lib-telegram":     {"social"},
	"lib-google-cn":    {"google"},
}

// LegacySets lists the old sets a conversion replaces.
func LegacySets(m model.RuleMatch) (old, keep []string) {
	for _, n := range m.RuleSet {
		if _, ok := legacy[n]; ok {
			old = append(old, n)
		} else {
			keep = append(keep, n)
		}
	}
	return old, keep
}

// Convert replaces the old built-in sets in rules by the categories, in the
// catalogue's order. A category takes over the exit of the rule that held
// its old set; with an AI exit, Google goes there too. Every other rule
// keeps its place: before the categories, or after them when it followed the
// last old set. skipped = indexes of rules with an old set that cannot be
// converted (inside 组合条件 or 取反, or with more conditions) and stay
// unchanged. ok = false: nothing to convert.
func Convert(rules []Item) (out []NewRule, skipped []int, ok bool) {
	from := map[string]int{} // old set → its first rule (an enabled one wins)
	last := -1
	var before, after []NewRule
	kept := make([]*NewRule, len(rules))
	for i, r := range rules {
		same := NewRule{From: i, Match: r.Match, Enabled: r.Enabled, Target: r.Target}
		old, keep := LegacySets(r.Match)
		if len(old) == 0 || !plainSets(r.Match) {
			if usesLegacy(r.Match) {
				skipped = append(skipped, i)
			}
			kept[i] = &same
			continue
		}
		last = i
		for _, n := range old {
			if j, seen := from[n]; !seen || !rules[j].Enabled && r.Enabled {
				from[n] = i
			}
		}
		if len(keep) > 0 {
			same.Match.RuleSet = keep
			kept[i] = &same
		}
	}
	if last < 0 {
		return nil, skipped, false
	}
	hasCNIP := false
	for i, k := range kept {
		if k == nil {
			continue
		}
		if r := rules[i]; r.Enabled && slices.Contains(r.Match.GeoIP, "cn") {
			hasCNIP = true
		}
		if i > last {
			after = append(after, *k)
		} else {
			before = append(before, *k)
		}
	}
	out = before
	var large []NewRule
	for _, c := range model.Catalog {
		key := strings.TrimPrefix(c.Name, model.CatalogPrefix)
		i := exitRule(rules, from, key)
		if i < 0 {
			continue
		}
		n := NewRule{From: i, Category: c.Name, Note: c.Label, Enabled: rules[i].Enabled, Target: rules[i].Target,
			Match: model.RuleMatch{RuleSet: []string{c.Name}}}
		if c.Large { // a fallback: behind the rules the user has at the end
			large = append(large, n)
		} else {
			out = append(out, n)
		}
	}
	end := len(after)
	if end > 0 && onlyCNIP(after[end-1].Match) {
		end--
	}
	after = slices.Insert(after, end, large...)
	if i := exitRule(rules, from, "cn"); i >= 0 && !hasCNIP {
		after = append(after, NewRule{From: i, Category: "geoip-cn", Note: "国内 IP", Enabled: rules[i].Enabled, Target: rules[i].Target,
			Match: model.RuleMatch{GeoIP: []string{"cn"}}})
	}
	return append(out, after...), skipped, true
}

// onlyCNIP: m is the plain 国内 IP rule.
func onlyCNIP(m model.RuleMatch) bool {
	if m.Invert || m.Logical != nil || len(m.GeoIP) != 1 || m.GeoIP[0] != "cn" {
		return false
	}
	m.GeoIP = nil
	return m.IsEmpty()
}

// exitRule is the old rule whose exit category key takes over (-1 = the old
// list had nothing like it).
func exitRule(rules []Item, from map[string]int, key string) int {
	if key == "google" {
		// all of Google belongs with the AI exit, when the list has one and
		// routed Google at all
		if i, ok := from["lib-ai"]; ok && rules[i].Enabled {
			for _, n := range []string{"lib-proxy-key", "lib-proxy", "lib-google-cn"} {
				if _, ok := from[n]; ok {
					return i
				}
			}
		}
	}
	best := -1
	for n, cats := range legacy {
		i, ok := from[n]
		if !ok || !slices.Contains(cats, key) {
			continue
		}
		switch {
		case best < 0, rules[i].Enabled && !rules[best].Enabled, rules[i].Enabled == rules[best].Enabled && i < best:
			best = i
		}
	}
	return best
}

// plainSets: m has rule sets and no other condition.
func plainSets(m model.RuleMatch) bool {
	if len(m.RuleSet) == 0 || m.Invert || m.Logical != nil {
		return false
	}
	m.RuleSet = nil
	return m.IsEmpty()
}

func usesLegacy(m model.RuleMatch) bool {
	for _, n := range m.RuleSetNames() {
		if _, ok := legacy[n]; ok {
			return true
		}
	}
	return false
}

// Change is one site whose exit differs between two lists.
type Change struct {
	Host     string `json:"host"`
	From     string `json:"from"`
	To       string `json:"to"`
	Category string `json:"category,omitempty"` // category that decides now ("" = your own rule or the default)
	Listed   bool   `json:"listed"`             // named in one of the old sets or an own rule
}

// Compare routes every site named in the old sets, the user's own rules and
// the categories
// (except the long 国内 and 广告 lists) through both lists and returns
// the ones whose exit changes. Rules with conditions besides the site — a
// port, a source, 组合条件, an IP range — are the same in both lists and are
// left out.
func (s *Store) Compare(old []Item, conv []NewRule, final string, sets []model.UserRuleSet) ([]Change, int, error) {
	byName := map[string]model.UserRuleSet{}
	for _, rs := range sets {
		byName[rs.Name] = rs
	}
	ms := &matchers{s: s, sets: byName, cache: map[string]*matcher{}}
	route := func(items []Item, h string) (int, string) {
		for i, it := range items {
			if it.Enabled && ms.hit(it.Match, h) {
				return i, it.Target
			}
		}
		return -1, final
	}
	next := make([]Item, len(conv))
	for i, r := range conv {
		next[i] = Item{Enabled: r.Enabled, Match: r.Match, Target: r.Target}
	}
	var hosts []string
	listed := map[string]bool{}
	add := func(r rule, old bool) {
		for _, l := range [][]string{r.Domain, r.DomainSuffix} {
			for _, d := range l {
				d = strings.ToLower(strings.TrimPrefix(d, "."))
				if _, seen := listed[d]; !seen && strings.Contains(d, ".") {
					hosts = append(hosts, d)
					listed[d] = old
				}
			}
		}
	}
	for _, it := range old {
		if !it.Enabled {
			continue
		}
		if !it.Match.Invert {
			add(ownRule(it.Match), true)
		}
		names, _ := LegacySets(it.Match)
		for _, n := range names {
			for _, m := range byName[n].Rules {
				add(ownRule(m), true)
			}
		}
	}
	for _, c := range model.Catalog {
		if c.Name == "builtin-cn" || c.Name == "builtin-ads" || c.Large {
			continue
		}
		r, err := s.category(c.Name)
		if err != nil {
			return nil, 0, err
		}
		add(r, false)
	}
	var out []Change
	for _, h := range hosts {
		_, a := route(old, h)
		i, b := route(next, h)
		if a == b {
			continue
		}
		c := Change{Host: h, From: a, To: b, Listed: listed[h]}
		if i >= 0 {
			c.Category = conv[i].Category
		}
		out = append(out, c)
	}
	if ms.err != nil {
		return nil, 0, ms.err
	}
	return out, len(hosts), nil
}

func (s *Store) category(name string) (rule, error) {
	return s.read(CategoryTag(name))
}

func ownRule(m model.RuleMatch) rule {
	return rule{Domain: m.Domain, DomainSuffix: m.DomainSuffix, DomainKeyword: m.DomainKeyword, DomainRegex: m.DomainRegex}
}

type matcher struct {
	domain, suffix map[string]bool
	keyword        []string
	regex          []*regexp.Regexp
}

func newMatcher(r rule) *matcher {
	m := &matcher{domain: map[string]bool{}, suffix: map[string]bool{}}
	for _, d := range r.Domain {
		m.domain[strings.ToLower(d)] = true
	}
	for _, d := range r.DomainSuffix {
		m.suffix[strings.ToLower(d)] = true
	}
	for _, k := range r.DomainKeyword {
		m.keyword = append(m.keyword, strings.ToLower(k))
	}
	for _, x := range r.DomainRegex {
		if re, err := regexp.Compile(x); err == nil {
			m.regex = append(m.regex, re)
		}
	}
	return m
}

func (m *matcher) hit(h string) bool {
	if m.domain[h] || m.suffix[h] {
		return true
	}
	for i := 0; i < len(h); i++ {
		// "x.com" matches its subdomains, ".x.com" only them
		if h[i] == '.' && (m.suffix[h[i:]] || m.suffix[h[i+1:]]) {
			return true
		}
	}
	for _, k := range m.keyword {
		if strings.Contains(h, k) {
			return true
		}
	}
	for _, re := range m.regex {
		if re.MatchString(h) {
			return true
		}
	}
	return false
}

type matchers struct {
	s     *Store
	sets  map[string]model.UserRuleSet
	cache map[string]*matcher
	err   error
}

func (ms *matchers) tag(tag string) *matcher {
	if m, ok := ms.cache[tag]; ok {
		return m
	}
	r, err := ms.s.read(tag)
	if err != nil && ms.err == nil {
		ms.err = err
	}
	m := newMatcher(r)
	ms.cache[tag] = m
	return m
}

// hit: does the site part of m match h? Only site-only rules count.
func (ms *matchers) hit(m model.RuleMatch, h string) bool {
	rest := m
	rest.Domain, rest.DomainSuffix, rest.DomainKeyword, rest.DomainRegex = nil, nil, nil, nil
	rest.Geosite, rest.RuleSet, rest.GeoIP, rest.IPCIDR, rest.IPIsPrivate = nil, nil, nil, nil, false
	if m.Invert || !rest.IsEmpty() {
		return false
	}
	if len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex) > 0 && newMatcher(ownRule(m)).hit(h) {
		return true
	}
	for _, g := range m.Geosite {
		if model.BundledList("geosite-"+g) && ms.tag("geosite-"+g).hit(h) {
			return true
		}
	}
	for _, n := range m.RuleSet {
		if _, ok := model.CatalogByName(n); ok {
			if ms.tag(CategoryTag(n)).hit(h) {
				return true
			}
			continue
		}
		key := "set:" + n
		mt, ok := ms.cache[key]
		if !ok {
			var all rule
			for _, x := range ms.sets[n].Rules {
				plain := x
				plain.Domain, plain.DomainSuffix, plain.DomainKeyword, plain.DomainRegex, plain.IPCIDR = nil, nil, nil, nil, nil
				if !x.Invert && plain.IsEmpty() {
					all.add(ownRule(x))
				}
			}
			mt = newMatcher(all)
			ms.cache[key] = mt
		}
		if mt.hit(h) {
			return true
		}
	}
	return false
}

// Entries lists the content of a category: its entries ("x.com" = with
// subdomains, "=x.com" = that host only, "*x*" keyword, "/x/" regex, IP
// ranges as they are) containing q, at most max of them, and how many match.
func (s *Store) Entries(name, q string, max int) ([]string, int, error) {
	r, err := s.category(name)
	if err != nil {
		return nil, 0, err
	}
	c, _ := model.CatalogByName(name)
	q = strings.ToLower(strings.TrimSpace(q))
	seen := map[string]bool{}
	var all []string
	add := func(l []string, f func(string) string) {
		for _, v := range l {
			e := f(v)
			if !seen[e] && (q == "" || strings.Contains(strings.ToLower(e), q)) {
				seen[e] = true
				all = append(all, e)
			}
		}
	}
	id := func(v string) string { return v }
	bare := func(v string) string { return strings.TrimPrefix(v, ".") }
	wide := map[string]bool{}
	for _, d := range r.DomainSuffix {
		wide[bare(d)] = true
	}
	// our own entries first
	add(c.Own.DomainSuffix, id)
	add(c.Own.DomainKeyword, func(v string) string { return "*" + v + "*" })
	add(r.DomainSuffix, bare)
	add(slices.DeleteFunc(slices.Clone([]string(r.Domain)), func(d string) bool { return wide[d] }), func(v string) string { return "=" + v })
	add(r.DomainKeyword, func(v string) string { return "*" + v + "*" })
	add(r.DomainRegex, func(v string) string { return "/" + v + "/" })
	add(c.IPCIDR, id)
	return all[:min(len(all), max)], len(all), nil
}
