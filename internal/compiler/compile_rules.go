package compiler

// v0.9 rule emission: every RuleMatch condition, logical (nested) rules,
// device scoping, user rule sets and the rule-set download http_clients.

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"switchyard/internal/model"
)

const userRuleSetPrefix = "user-"

// UserRuleSetTag is the compiled rule-set tag of a Settings.RuleSets entry.
func UserRuleSetTag(name string) string { return userRuleSetPrefix + name }

// matchRule converts a match (recursively) into a rule without any action,
// auth_user or inbound. sets = nil: every user rule set has one tag.
func matchRule(m model.RuleMatch, sets userSets) sbRule {
	if m.Logical != nil {
		out := sbRule{Type: "logical", Mode: m.Logical.Mode, Invert: m.Invert}
		for _, c := range m.Logical.Rules {
			out.Rules = append(out.Rules, matchRule(c, sets))
		}
		return out
	}
	out := sbRule{
		SourceIPCIDR:      m.SourceIPCIDR,
		SourceIPIsPrivate: m.SourceIPIsPrivate,
		SourcePort:        m.SourcePort,
		SourcePortRange:   m.SourcePortRange,
		Protocol:          m.Protocol,
		Client:            m.Client,
		Domain:            lowerAll(m.Domain),
		DomainSuffix:      lowerAll(m.DomainSuffix),
		DomainKeyword:     lowerAll(m.DomainKeyword),
		DomainRegex:       m.DomainRegex,
		IPCIDR:            m.IPCIDR,
		IPIsPrivate:       m.IPIsPrivate,
		Port:              m.Port,
		PortRange:         m.PortRange,
		Network:           m.Network,
		IPVersion:         m.IPVersion,
		Invert:            m.Invert,
	}
	for _, g := range m.Geosite {
		out.RuleSet = append(out.RuleSet, "geosite-"+g)
	}
	for _, g := range m.GeoIP {
		out.RuleSet = append(out.RuleSet, "geoip-"+g)
	}
	for _, n := range m.RuleSet {
		out.RuleSet = append(out.RuleSet, sets.routeTags(n)...)
		// the IP ranges of a built-in category are a set of their own, which
		// DNS rules leave out (model.CatalogSet.IPCIDR)
		if c, ok := model.CatalogByName(n); ok && len(c.IPCIDR) > 0 {
			out.RuleSet = append(out.RuleSet, UserRuleSetTag(n)+model.CatalogIPSuffix)
		}
	}
	return out
}

// scoped restricts m to scope (the device / client selector: auth_user, or
// inbound + source_ip_cidr / source_mac_address). A plain match gets the
// scope fields merged in (exactly the pre-v0.9 output); an inverted or
// logical match, or one with its own source conditions, is wrapped as
// logical AND(scope, match) so the scope is never inverted or OR-ed.
//
// A user rule set is also wrapped under a source scope (旁路由 device /
// unknown-LAN): sing-box merges a single-rule set's source group into the
// outer rule's source group with OR, so a set rule with its own source
// condition (inline, or anything inside a remote .srs) would widen the scope
// to other devices. A logical child is evaluated on its own.
func scoped(scope sbRule, m model.RuleMatch, sets userSets) sbRule {
	inner := matchRule(m, sets)
	srcScope := len(scope.SourceIPCIDR)+len(scope.SourceMACAddress) > 0
	if !m.NeedsWrap() && !(srcScope && len(m.RuleSet) > 0) {
		inner.Inbound = scope.Inbound
		inner.AuthUser = scope.AuthUser
		inner.SourceIPCIDR = scope.SourceIPCIDR
		inner.SourceMACAddress = scope.SourceMACAddress
		return inner
	}
	return sbRule{Type: "logical", Mode: model.LogicalAnd, Rules: []sbRule{scope, inner}}
}

// scopedRule is scoped plus the rule's action (v0.16: a rule with 备用节点
// routes to its failover selector, recorded in g).
func scopedRule(scope sbRule, r model.Rule, sets userSets, g failoverGroups) sbRule {
	out := scoped(scope, r.Match, sets)
	setTarget(&out, r.Outbound, r.Backups, r.Fastest, g)
	return out
}

// referencedUserSets returns the Settings.RuleSets entries with the given
// names (sorted by name; unknown names are skipped — validation reports them).
func referencedUserSets(s model.Settings, names []string) []model.UserRuleSet {
	var out []model.UserRuleSet
	for _, n := range names {
		if rs, ok := s.RuleSetByName(n); ok {
			out = append(out, rs)
		}
	}
	slices.SortFunc(out, func(a, b model.UserRuleSet) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// userRuleSets renders user rule sets (the ".dns" ones only when dnsRules
// reference them); those sing-box downloads itself register their download
// client in dl.
func userRuleSets(sets []model.UserRuleSet, split userSets, dnsRules []sbDNSRule, dl *downloadClients, listDir string) []sbRuleSet {
	var out []sbRuleSet
	for _, rs := range sets {
		tag := UserRuleSetTag(rs.Name)
		if c, ok := model.CatalogByName(rs.Name); ok {
			out = append(out, localRuleSet(listDir, tag))
			if len(c.IPCIDR) > 0 {
				out = append(out, localRuleSet(listDir, tag+model.CatalogIPSuffix))
			}
			continue
		}
		if rs.Kind == model.RuleSetInline {
			u := split[rs.Name]
			if len(u.domain) > 0 {
				out = append(out, sbRuleSet{Type: "inline", Tag: tag, Rules: u.domain})
			}
			if len(u.ip) > 0 {
				out = append(out, sbRuleSet{Type: "inline", Tag: tag + userIPSuffix, Rules: u.ip})
			}
			if usesRuleSet(dnsRules, tag+userDNSSuffix) {
				out = append(out, sbRuleSet{Type: "inline", Tag: tag + userDNSSuffix, Rules: u.dns})
			}
			continue
		}
		if f := split[rs.Name].file; f != nil {
			out = append(out, sbRuleSet{Type: "local", Tag: tag, Format: "binary", Path: f.Path},
				sbRuleSet{Type: "local", Tag: tag + userIPSuffix, Format: "binary", Path: f.IPPath})
			continue
		}
		iv := rs.UpdateInterval
		if iv == "" {
			iv = "1d"
		}
		out = append(out, sbRuleSet{Type: "remote", Tag: tag, Format: ruleSetFormat(rs),
			URL: rs.URL, HTTPClient: dl.use(rs.Detour), UpdateInterval: iv})
	}
	return out
}

func usesRuleSet(rules []sbDNSRule, tag string) bool {
	return slices.ContainsFunc(rules, func(r sbDNSRule) bool {
		return slices.Contains(r.RuleSet, tag) || usesRuleSet(r.Rules, tag)
	})
}

// localRuleSet is a list file kept by internal/rulelists.
func localRuleSet(dir, tag string) sbRuleSet {
	return sbRuleSet{Type: "local", Tag: tag, Format: "source", Path: filepath.Join(dir, tag+".json")}
}

// ruleSetFormat is rs.Format, or derived from the URL path: .json = source,
// anything else (.srs) = binary.
func ruleSetFormat(rs model.UserRuleSet) string {
	if rs.Format != "" {
		return rs.Format
	}
	p := rs.URL
	if u, err := url.Parse(rs.URL); err == nil {
		p = u.Path
	}
	if strings.HasSuffix(strings.ToLower(p), ".json") {
		return "source"
	}
	return "binary"
}

// downloadClients collects the http_clients used to download remote rule
// sets: one per distinct download outbound, tag "dl-<outbound tag>". The
// direct client has no detour (a detour to a plain direct outbound is fatal
// in sing-box 1.14).
type downloadClients struct {
	def  string // default (Settings.RuleSetDetour) outbound tag
	used map[string]bool
}

func newDownloadClients(def model.OutboundRef) *downloadClients {
	tag := "direct"
	if def != "" {
		tag = outboundTag(def)
	}
	return &downloadClients{def: tag, used: map[string]bool{}}
}

// use registers the client for ref ("" = the default) and returns its tag.
func (d *downloadClients) use(ref model.OutboundRef) string {
	tag := d.def
	if ref != "" {
		tag = outboundTag(ref)
	}
	d.used[tag] = true
	return "dl-" + tag
}

func (d *downloadClients) defaultTag() string { return "dl-" + d.def }

// clients returns the http_clients (sorted by tag), always including the
// default one; nil when no remote rule set was registered.
func (d *downloadClients) clients() []sbHTTPClient {
	if len(d.used) == 0 {
		return nil
	}
	d.used[d.def] = true
	tags := make([]string, 0, len(d.used))
	for t := range d.used {
		tags = append(tags, t)
	}
	slices.Sort(tags)
	out := make([]sbHTTPClient, 0, len(tags))
	for _, t := range tags {
		c := sbHTTPClient{Tag: "dl-" + t}
		if t != "direct" {
			c.Detour = t
		}
		out = append(out, c)
	}
	return out
}

// MatchJSON returns the sing-box rule object (no action / scope) of m, as
// the compiler itself emits it. Used by internal/subscribe for sing-box
// subscriptions.
func MatchJSON(m model.RuleMatch) map[string]any {
	b, _ := json.Marshal(matchRule(m, nil))
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
