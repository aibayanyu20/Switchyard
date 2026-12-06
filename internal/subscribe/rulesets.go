package subscribe

// Rule-set files for the clients: a sing-box rule-set source (what
// `sing-box rule-set decompile` prints, or an inline user set) converted to
// the list formats of mihomo (classical text), Shadowrocket and Quantumult X.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// HeadlessRule is the part of a sing-box headless rule the lists can carry.
type HeadlessRule struct {
	Type          string         `json:"type,omitempty"` // "" | logical
	Domain        stringList     `json:"domain,omitempty"`
	DomainSuffix  stringList     `json:"domain_suffix,omitempty"`
	DomainKeyword stringList     `json:"domain_keyword,omitempty"`
	DomainRegex   stringList     `json:"domain_regex,omitempty"`
	IPCIDR        stringList     `json:"ip_cidr,omitempty"`
	Port          intList        `json:"port,omitempty"`
	Invert        bool           `json:"invert,omitempty"`
	Mode          string         `json:"mode,omitempty"` // logical: "and" | "or"
	Rules         []HeadlessRule `json:"rules,omitempty"`
	// Other holds the fields not modelled above (source_ip_cidr, network,
	// process_name …), keyed by JSON name; filled by UnmarshalJSON. match
	// reads those a list can carry.
	Other map[string]json.RawMessage `json:"-"`
}

var headlessKnown = map[string]bool{"type": true, "domain": true, "domain_suffix": true, "domain_keyword": true,
	"domain_regex": true, "ip_cidr": true, "port": true, "invert": true, "mode": true, "rules": true}

// UnmarshalJSON decodes the modelled fields and keeps the rest in Other.
func (h *HeadlessRule) UnmarshalJSON(b []byte) error {
	type plain HeadlessRule
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		if !headlessKnown[k] {
			if p.Other == nil {
				p.Other = map[string]json.RawMessage{}
			}
			p.Other[k] = v
		}
	}
	*h = HeadlessRule(p)
	return nil
}

// intList accepts an int or a list of ints (sing-box listable: decompiled
// .srs files print a one-element list as a scalar).
type intList []int

func (l *intList) UnmarshalJSON(b []byte) error {
	var one int
	if json.Unmarshal(b, &one) == nil {
		*l = []int{one}
		return nil
	}
	var many []int
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*l = many
	return nil
}

// stringList accepts a string or a list of strings (sing-box listable).
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*s = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

// RuleSetSource is a sing-box rule-set source file.
type RuleSetSource struct {
	Version int            `json:"version"`
	Rules   []HeadlessRule `json:"rules"`
}

// ParseRuleSetSource parses a rule-set source JSON.
func ParseRuleSetSource(b []byte) (RuleSetSource, error) {
	var s RuleSetSource
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("规则集内容无法解析：%w", err)
	}
	return s, nil
}

// ListFormats are the list formats RuleSetList accepts.
var ListFormats = []string{"clash", "clash-domain", "shadowrocket", "quanx", quanxHost, quanxIP}

// RuleSetList converts src to a list for format. skipped counts the entries
// the format cannot carry: conditions no list has (process_name …), and what
// only Clash lists have (regexes, ports, networks, sources, AND / NOT).
// quanx-host and quanx-ip are the domain and the IP half of quanx. noResolve:
// see RuleSetRef.NoResolve.
func RuleSetList(src RuleSetSource, format string, noResolve bool) (body []byte, skipped int, err error) {
	if !contains(ListFormats, format) {
		return nil, 0, fmt.Errorf("未知的规则集格式 %q", format)
	}
	var b strings.Builder
	for _, h := range src.Rules {
		m, ok := h.match()
		if !ok {
			if inHalf(format, ipOnly(m)) {
				skipped++
			}
			continue
		}
		lines, n := listLines(m, format, noResolve)
		skipped += n
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
	}
	if format == "quanx" || format == quanxHost || format == quanxIP {
		// Quantumult X reports a list without a rule as a broken resource
		// ("response invalid"): every quanx list has at least a line. And
		// rule lines only (v0.31.1): no comment about what was skipped, the
		// panel warns about it (warnSets) and the server log has the count.
		if b.Len() == 0 {
			b.WriteString(quanxEmpty)
		}
		return []byte(b.String()), skipped, nil
	}
	if skipped > 0 {
		return []byte("# 有 " + strconv.Itoa(skipped) + " 条规则无法转换，已跳过\n" + b.String()), skipped, nil
	}
	return []byte(b.String()), 0, nil
}

// match is h as a RuleMatch; false = it has a condition that has no place
// there (without it the rule would match more than it does).
func (h HeadlessRule) match() (model.RuleMatch, bool) {
	if h.Type == "logical" {
		m := model.RuleMatch{Invert: h.Invert, Logical: &model.LogicalMatch{Mode: h.Mode}}
		if h.Mode != model.LogicalAnd && h.Mode != model.LogicalOr || len(h.Rules) == 0 || len(h.Other) > 0 {
			return m, false
		}
		for _, c := range h.Rules {
			cm, ok := c.match()
			if !ok {
				return m, false
			}
			m.Logical.Rules = append(m.Logical.Rules, cm)
		}
		return m, true
	}
	m := model.RuleMatch{Domain: h.Domain, DomainSuffix: h.DomainSuffix, DomainKeyword: h.DomainKeyword,
		DomainRegex: h.DomainRegex, IPCIDR: h.IPCIDR, Port: h.Port, Invert: h.Invert}
	if h.Type != "" && h.Type != "default" {
		return m, false
	}
	for k, v := range h.Other {
		var to any
		var network stringList
		switch k {
		case "port_range":
			to = (*stringList)(&m.PortRange)
		case "source_ip_cidr":
			to = (*stringList)(&m.SourceIPCIDR)
		case "source_port":
			to = (*intList)(&m.SourcePort)
		case "source_port_range":
			to = (*stringList)(&m.SourcePortRange)
		case "network":
			to = &network
		default:
			return m, false
		}
		if json.Unmarshal(v, to) != nil {
			return m, false
		}
		if k == "network" {
			if len(network) != 1 {
				return m, false
			}
			m.Network = network[0]
		}
	}
	return m, true
}

// listLines are the lines of one rule of a set. An OR of single conditions
// becomes a line for each; one the format cannot carry is left out alone,
// which only narrows the set. Any other rule is one AND / OR / NOT line, whole
// or not at all, and only for Clash: the lists of the other apps have none.
func listLines(m model.RuleMatch, format string, noResolve bool) (lines []string, skipped int) {
	e, probs := buildExpr(m)
	whole := 0 // a rule left out as a whole: counted in one half
	if inHalf(format, ipOnly(m)) {
		whole = 1
	}
	if len(probs) > 0 {
		return nil, whole
	}
	atoms, flat := flatAtoms(e)
	if !flat {
		l, _ := logicalLine(e, func(a atom) (string, string) {
			if !bracketSafe(a.v) {
				return "", "分隔符"
			}
			return clashAtom(a)
		})
		if format != "clash" || l == "" || hasLineBreak(l) {
			return nil, whole
		}
		return []string{l}, 0
	}
	for _, a := range atoms {
		if !inHalf(format, a.k == aCIDR) {
			continue // in the other half, which counts it if it is left out
		}
		l := listAtom(a, format, noResolve)
		if l == "" || hasLineBreak(l) { // a line break would inject extra lines
			skipped++
		} else {
			lines = append(lines, l)
		}
	}
	return lines, skipped
}

// ipOnly: m tests IP ranges and no name; a rule a list leaves out as a whole
// belongs in the IP half then, else in the domain half.
func ipOnly(m model.RuleMatch) bool {
	ip, name := false, false
	var walk func(m model.RuleMatch)
	walk = func(m model.RuleMatch) {
		ip = ip || len(m.IPCIDR) > 0 || len(m.GeoIP) > 0 || m.IPIsPrivate
		name = name || len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+len(m.Geosite)+len(m.RuleSet) > 0
		if m.Logical != nil {
			for _, c := range m.Logical.Rules {
				walk(c)
			}
		}
	}
	walk(m)
	return ip && !name
}

// inHalf: an entry (ip: an IP range) belongs in a list of format. Only
// quanx-host and quanx-ip hold a part of a set each; an entry left out is
// counted by the half it belongs in, so the domain regexes of a set are not
// reported by its IP half too.
func inHalf(format string, ip bool) bool {
	switch format {
	case quanxHost:
		return !ip
	case quanxIP:
		return ip
	}
	return true
}

// bracketSafe: v can stand inside AND,((…)), where mihomo finds the end of a
// condition by counting brackets, and older versions cut a value at a comma
// (what is left of a regex may match more).
func bracketSafe(v string) bool {
	depth := 0
	for _, c := range v {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			return false
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0
}

// listAtom is the list line of a single condition ("" = none in format).
func listAtom(a atom, format string, noResolve bool) string {
	var s string
	switch format {
	case "clash-domain": // behavior: domain, mihomo looks names up in a tree
		switch a.k {
		case aDomain:
			return a.v
		case aSuffix:
			return "+." + a.v
		}
		return ""
	case "clash":
		s, _ = clashAtom(a) // no-resolve is on the RULE-SET rule instead
	case "shadowrocket":
		switch a.k {
		case aDomain, aSuffix, aKeyword, aCIDR:
			s, _ = rocketAtom(a, nil)
		}
		if noResolve {
			return s
		}
	default: // quanx and its halves
		if s, _ = quanxAtom(a); s != "" {
			s += ",proxy"
		}
	}
	return strings.TrimSuffix(s, ",no-resolve")
}

// setLoss counts the entries of an inline user set format cannot carry.
func setLoss(p Profile, name, format string) int {
	n := 0
	for _, m := range p.UserRuleSets[name].Rules {
		_, skipped := listLines(m, format, false)
		n += skipped
	}
	return n
}

// setLabel is how warnings name a user rule set.
func setLabel(p Profile, name string) string { return orStr(p.UserRuleSets[name].Label, name) }

// warnSets reports, once per set, what app does not get of the inline user
// sets ru refers to.
func warnSets(p Profile, ru Rule, w *warner, format, app string) {
	sets := map[string]bool{}
	collectSets(ru.Match, map[string]bool{}, sets)
	for _, name := range sortedKeys(sets) {
		if w.sets[name] {
			continue
		}
		if w.sets == nil {
			w.sets = map[string]bool{}
		}
		w.sets[name] = true
		if n := setLoss(p, name, format); n > 0 {
			w.rule(ru, "规则集「%s」里有 %d 条规则 %s 用不了（例如按端口、按 TCP/UDP、组合条件、域名正则），已跳过这几条，其余照常生效", setLabel(p, name), n, app)
		}
	}
}

// negatedLoss is an inline set below a NOT in m whose Clash list leaves
// something out ("" = none): the rule would match what is missing.
func negatedLoss(p Profile, m model.RuleMatch, not bool) string {
	not = not || m.Invert
	if not {
		for _, n := range m.RuleSet {
			if setLoss(p, n, "clash") > 0 {
				return n
			}
		}
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			if n := negatedLoss(p, c, not); n != "" {
				return n
			}
		}
	}
	return ""
}
