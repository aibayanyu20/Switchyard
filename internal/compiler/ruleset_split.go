package compiler

// User rule sets in two halves: a destination IP in a DNS rule makes
// sing-box ask that rule's DNS server for every domain first, so the rules
// with IP ranges are a rule set of their own (tag + ".ip", a dot cannot be
// in a set name) that only the route rules reference. An inverted or logical
// rule with a destination IP says too little about a name for the domain
// half; tag + ".dns" is the domain half plus what such rules may match, for
// the DNS rules that have to cover the route rule (node / relay exits).

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"switchyard/internal/model"
)

const (
	userIPSuffix  = ".ip"
	userDNSSuffix = ".dns"
)

// UserRuleSetName is the Settings.RuleSets or category name behind a
// compiled tag, whichever half it is. ok = false: not a user rule set.
func UserRuleSetName(tag string) (name string, ok bool) {
	n, ok := strings.CutPrefix(tag, userRuleSetPrefix)
	if !ok {
		return "", false
	}
	if c, ok := model.CatalogByName(strings.TrimSuffix(n, model.CatalogIPSuffix)); ok {
		return c.Name, true
	}
	n, _, _ = strings.Cut(n, ".")
	return n, true
}

// RuleSetFile is the copy of a remote rule set on this machine (sing-box
// binary format).
type RuleSetFile struct {
	Path     string // a geosite / geoip list, or the domain half of a user set
	IPPath   string // user sets: the half with destination IPs
	NoDomain bool   // user sets: the domain half has no rules
}

// userSet is how a Settings.RuleSets entry is compiled.
type userSet struct {
	domain, ip []sbRule     // inline
	dns        []sbRule     // inline: the ".dns" set, nil when domain says it all
	file       *RuleSetFile // remote, downloaded by the control plane
}

// userSets are the split sets by name. A set that is not in it (a category,
// a remote set sing-box downloads itself) has one tag with everything.
type userSets map[string]userSet

func newUserSets(in Input) userSets {
	out := userSets{}
	for _, rs := range in.Settings.RuleSets {
		if rs.Kind == model.RuleSetInline {
			var u userSet
			u.domain, u.ip = splitInline(rs.Rules)
			if may := dnsMayMatch(rs.Rules); len(may) > 0 {
				u.dns = append(slices.Clone(u.domain), may...)
			}
			out[rs.Name] = u
		} else if in.RuleSetFile != nil {
			if f, ok := in.RuleSetFile(UserRuleSetTag(rs.Name), rs.URL, ruleSetFormat(rs)); ok {
				out[rs.Name] = userSet{file: &f}
			}
		}
	}
	return out
}

// dnsTag is the rule set a DNS rule references for the set: with under only
// names that surely match, else (inline sets) every name that may. "" = the
// set says nothing about a name before it is resolved.
func (x userSets) dnsTag(name string, under bool) string {
	tag := UserRuleSetTag(name)
	u, ok := x[name]
	switch {
	case !under && len(u.dns) > 0:
		return tag + userDNSSuffix
	case u.file != nil && u.file.NoDomain, ok && u.file == nil && len(u.domain) == 0:
		return ""
	}
	return tag
}

// routeTags are the rule sets a route rule on the set references. A
// downloaded set always has both: its content changes without a new config.
func (x userSets) routeTags(name string) []string {
	tag := UserRuleSetTag(name)
	u := x[name]
	switch {
	case u.file != nil, len(u.domain) > 0 && len(u.ip) > 0:
		return []string{tag, tag + userIPSuffix}
	case len(u.ip) > 0:
		return []string{tag + userIPSuffix}
	}
	return []string{tag}
}

// IPOnlyRuleSets are the user rule sets that only have IP ranges: a rule that
// sends one to a node gets no DNS rule.
func IPOnlyRuleSets(in Input) map[string]bool {
	out := map[string]bool{}
	x := newUserSets(in)
	for n := range x {
		if x.dnsTag(n, false) == "" {
			out[n] = true
		}
	}
	return out
}

func splitInline(rules []model.RuleMatch) (domain, ip []sbRule) {
	for _, m := range rules {
		r := matchRule(m, nil)
		if !hasDestIP(m) {
			domain = append(domain, r)
			continue
		}
		raw, _ := json.Marshal(r)
		d, i, err := splitHeadless(raw)
		var dr, ir sbRule
		if err == nil && d != nil {
			err = json.Unmarshal(d, &dr)
		}
		if err == nil {
			err = json.Unmarshal(i, &ir)
		}
		if err != nil { // cannot happen: raw is our own
			d, ir = nil, r
		}
		if d != nil {
			domain = append(domain, dr)
		}
		ip = append(ip, ir)
	}
	return domain, ip
}

// dnsMayMatch is what the inverted and logical rules with destination IPs may
// match, as far as a name tells (the over-approximation of dnsMatch).
func dnsMayMatch(rules []model.RuleMatch) []sbRule {
	var out []sbRule
	for _, m := range rules {
		if !hasDestIP(m) || !m.Invert && m.Logical == nil {
			continue
		}
		d, v := dnsMatch(m, nil, false)
		if v != dnsCond || !dnsHasDomain(d) {
			continue
		}
		var r sbRule
		if b, err := json.Marshal(d); err == nil && json.Unmarshal(b, &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

func hasDestIP(m model.RuleMatch) bool {
	return len(m.IPCIDR) > 0 || m.Logical != nil && slices.ContainsFunc(m.Logical.Rules, hasDestIP)
}

// SplitRuleSet splits a rule-set source into its domain half and its IP
// half (both valid sources, nil = no rules).
func SplitRuleSet(src []byte) (domain, ip []byte, err error) {
	type source struct {
		Version json.RawMessage   `json:"version"`
		Rules   []json.RawMessage `json:"rules"`
	}
	var s source
	if err := json.Unmarshal(src, &s); err != nil {
		return nil, nil, err
	}
	d, i := source{Version: s.Version}, source{Version: s.Version}
	for _, r := range s.Rules {
		dr, ir, err := splitHeadless(r)
		if err != nil {
			return nil, nil, err
		}
		if dr != nil {
			d.Rules = append(d.Rules, dr)
		}
		if ir != nil {
			i.Rules = append(i.Rules, ir)
		}
	}
	if len(d.Rules) > 0 {
		if domain, err = json.Marshal(d); err != nil {
			return nil, nil, err
		}
	}
	if len(i.Rules) > 0 {
		ip, err = json.Marshal(i)
	}
	return domain, ip, err
}

var headlessDomain = []string{"domain", "domain_suffix", "domain_keyword", "domain_regex", "adguard_domain"}

// splitHeadless splits one headless rule (nil = nothing in that half). Its
// domain and IP items are alternatives, every other condition applies to
// both. An inverted or logical rule with IP ranges stays whole: it is not
// known before the name is resolved.
func splitHeadless(raw json.RawMessage) (domain, ip json.RawMessage, err error) {
	var r map[string]json.RawMessage
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, nil, err
	}
	hasIP, err := headlessIP(r)
	if err != nil {
		return nil, nil, err
	}
	if !hasIP {
		return raw, nil, nil
	}
	hasDomain := slices.ContainsFunc(headlessDomain, func(k string) bool { return filled(r[k]) })
	if !hasDomain || isLogical(r) || filled(r["invert"]) {
		return nil, raw, nil
	}
	without := func(keys ...string) (json.RawMessage, error) {
		c := map[string]json.RawMessage{}
		for k, v := range r {
			if !slices.Contains(keys, k) {
				c[k] = v
			}
		}
		return json.Marshal(c)
	}
	if domain, err = without("ip_cidr"); err != nil {
		return nil, nil, err
	}
	ip, err = without(headlessDomain...)
	return domain, ip, err
}

// headlessIP reports whether r has a destination IP condition at any depth.
func headlessIP(r map[string]json.RawMessage) (bool, error) {
	if !isLogical(r) {
		return filled(r["ip_cidr"]), nil
	}
	if !filled(r["rules"]) {
		return false, nil
	}
	var kids []map[string]json.RawMessage
	if err := json.Unmarshal(r["rules"], &kids); err != nil {
		return false, err
	}
	for _, k := range kids {
		if has, err := headlessIP(k); has || err != nil {
			return has, err
		}
	}
	return false, nil
}

func isLogical(r map[string]json.RawMessage) bool {
	return string(bytes.TrimSpace(r["type"])) == `"logical"`
}

// filled: the field is there and says something.
func filled(v json.RawMessage) bool {
	switch string(bytes.TrimSpace(v)) {
	case "", "null", "[]", `""`, "false":
		return false
	}
	return true
}
