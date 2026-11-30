// Package clashimport turns a Clash rule list into an ordered group of
// inline rule sets for 我的规则库 (v0.11).
//
// The list is cut into consecutive runs of rules with the same policy; each
// run becomes one rule set (more only when a run is too big for one set).
// Referencing the sets in their Order therefore reproduces the Clash
// first-match routing exactly. A rule an earlier rule already wins (same
// condition) is dropped, and so is a domain entry covered by a suffix or
// keyword of the same set. Rules a rule set cannot hold (GEOSITE / GEOIP,
// RULE-SET, process rules …) are reported with their position, and start a
// new set so the user can put an equivalent rule exactly there.
package clashimport

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"switchyard/internal/compiler"
	"switchyard/internal/extsub"
	"switchyard/internal/model"
)

const (
	// MaxRules bounds the rules read from one import.
	MaxRules = 20000
	// chunkItems keeps a rule under the compiler's 10000-item limit.
	chunkItems = 5000
	// maxSetRules is the compiler's limit on rules in one inline set.
	maxSetRules = 256
	maxGroupLen = 32
)

// Skip is a rule that was not imported.
type Skip struct {
	Line   string `json:"line"`
	Reason string `json:"reason"`
	// After is the number of imported sets before this rule: the place to
	// put an equivalent rule by hand (0 = before the first set). -1 when
	// the rule could never match anyway (dead or malformed).
	After int `json:"after"`
}

// Stats summarises an import.
type Stats struct {
	Rules    int    `json:"rules"`    // rule lines read
	Imported int    `json:"imported"` // entries in the sets
	Dead     int    `json:"dead"`     // same condition as an earlier rule
	Covered  int    `json:"covered"`  // covered inside its own set
	Final    string `json:"final"`    // MATCH / FINAL policy ("" = none)
}

// Result of Split.
type Result struct {
	Sets    []model.UserRuleSet `json:"sets"`
	Skipped []Skip              `json:"skipped"`
	Stats   Stats               `json:"stats"`
}

// Rules extracts the rule lines from text: a Clash YAML config
// (prepend-rules, rules, append-rules — the Clash Verge merge keys) or one
// rule per line ("- " list markers and quotes are stripped, # / // comments
// skipped, also at the end of a line).
func Rules(text string) []string {
	var doc struct {
		Rules        []string `yaml:"rules"`
		PrependRules []string `yaml:"prepend-rules"`
		AppendRules  []string `yaml:"append-rules"`
	}
	if strings.Contains(text, "rules:") && yaml.Unmarshal([]byte(text), &doc) == nil && len(doc.Rules)+len(doc.PrependRules)+len(doc.AppendRules) > 0 {
		all := append(append(doc.PrependRules, doc.Rules...), doc.AppendRules...)
		return limitRules(all)
	}
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		for _, c := range []string{" #", "\t#", " //", "\t//"} {
			if i := strings.Index(l, c); i >= 0 {
				l = strings.TrimSpace(l[:i])
			}
		}
		l = strings.TrimSpace(strings.TrimPrefix(l, "- "))
		l = strings.Trim(l, `'"`)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "//") || !strings.Contains(l, ",") {
			continue
		}
		out = append(out, l)
	}
	return limitRules(out)
}

func limitRules(l []string) []string {
	if len(l) > MaxRules {
		return l[:MaxRules]
	}
	return l
}

// SuggestOf maps a Clash policy to a suggested outbound kind.
func SuggestOf(policy string) string {
	switch strings.ToUpper(policy) {
	case "DIRECT":
		return "direct"
	case "REJECT", "REJECT-DROP", "REJECT-TINYGIF", "DROP":
		return "block"
	}
	return "proxy"
}

var (
	reDomainItem = regexp.MustCompile(`^[a-z0-9_*-]+(\.[a-z0-9_*-]+)*$`)
	privateCIDRs = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "fc00::/7", "fe80::/10", "::1/128"}
)

// leaf is one imported condition.
type leaf struct {
	m      model.RuleMatch
	simple string // "domain" | "suffix" | "keyword" | "regex" | "ip" | ""
	value  string
}

type segment struct {
	policy string
	leaves []leaf
}

// Split converts rules into sets named prefix-01, prefix-02 … in group.
// prefix must match ^[a-z0-9]{1,8}$.
func Split(rules []string, group, prefix string) Result {
	group = strings.TrimSpace(group)
	if utf8.RuneCountInString(group) > maxGroupLen {
		group = string([]rune(group)[:maxGroupLen])
	}
	var res Result
	res.Skipped = []Skip{}
	var segs []*segment
	seen := map[string]bool{}
	cut := true // next leaf starts a new segment
	afterFinal := false
	for _, line := range rules {
		line = strings.TrimSpace(line)
		res.Stats.Rules++
		if afterFinal {
			res.Stats.Dead++
			res.Skipped = append(res.Skipped, Skip{Line: line, Reason: "在兜底规则 MATCH 之后，Clash 永远不会用到", After: -1})
			continue
		}
		parts := strings.Split(line, ",")
		typ := strings.ToUpper(strings.TrimSpace(parts[0]))
		after := len(segs)
		skip := func(reason string, keepsPlace bool) {
			s := Skip{Line: line, Reason: reason, After: -1}
			if keepsPlace {
				s.After = after
				cut = true
			}
			res.Skipped = append(res.Skipped, s)
		}
		switch typ {
		case "MATCH", "FINAL":
			if len(parts) >= 2 {
				res.Stats.Final = strings.TrimSpace(parts[len(parts)-1])
			}
			skip("最后的兜底规则：就是设备或订阅的默认出口，在那里设置", false)
			afterFinal = true
			continue
		case "RULE-SET":
			skip("RULE-SET 引用的是 Clash 格式的在线列表，sing-box 不能直接用：可以在这个位置加一条 geosite / geoip 条件代替，或把列表内容直接粘贴进来导入", true)
			continue
		case "GEOSITE":
			name := ""
			if len(parts) > 1 {
				name = strings.ToLower(strings.TrimSpace(parts[1]))
			}
			skip(fmt.Sprintf("规则集里不能放 GEOSITE：请在这个位置手动加一条「geosite:%s」规则", name), true)
			continue
		}
		m, policy, warn := parseLine(line, parts, typ)
		if m == nil {
			skip(warn, true)
			continue
		}
		if g := geoNames(*m); g != "" {
			not := ""
			if m.Invert {
				not = "「不是」"
			}
			skip(fmt.Sprintf("规则集里不能放 GEOSITE / GEOIP：请在这个位置手动加一条%s%s 的规则（同样的组合条件）", not, g), true)
			continue
		}
		privateToCIDR(m) // GEOIP,LAN (also inside logical rules, invert kept)
		lf, bad := toLeaf(*m)
		if bad != "" {
			skip(bad, false) // malformed: matches nothing in Clash either
			continue
		}
		key := leafKey(lf)
		if seen[key] {
			res.Stats.Dead++
			continue
		}
		if p := compiler.ValidateRuleSets([]model.UserRuleSet{{Name: "x", Kind: model.RuleSetInline, Rules: []model.RuleMatch{lf.m}}}); len(p) > 0 {
			skip("规则集里放不下："+strings.Join(p, "；")+"。请在这个位置手动加一条等价的规则", true)
			continue
		}
		seen[key] = true
		if cut || segs[len(segs)-1].policy != policy {
			segs = append(segs, &segment{policy: policy})
			cut = false
		}
		s := segs[len(segs)-1]
		s.leaves = append(s.leaves, lf)
	}

	// build sets
	n := 0
	for _, s := range segs {
		leaves, covered := dropCovered(s.leaves)
		res.Stats.Covered += covered
		res.Stats.Imported += len(leaves)
		for _, rules := range packRules(leaves) {
			n++
			items := 0
			for _, r := range rules {
				items += itemCount(r)
			}
			label := fmt.Sprintf("%s #%d · %s", group, n, s.policy)
			if utf8.RuneCountInString(label) > 64 {
				label = string([]rune(label)[:64])
			}
			res.Sets = append(res.Sets, model.UserRuleSet{
				Name:    fmt.Sprintf("%s-%02d", prefix, n),
				Label:   label,
				Kind:    model.RuleSetInline,
				Rules:   rules,
				Group:   group,
				Order:   n,
				Suggest: SuggestOf(s.policy),
				Origin:  truncate(s.policy, 64),
				Note:    fmt.Sprintf("原分组：%s，%d 条。按序号从小到大引用，和原来的 Clash 顺序一致。", s.policy, items),
			})
		}
	}
	res.Skipped = remapSkips(res.Skipped, segs)
	return res
}

// remapSkips turns "segments before" into "sets before" (a segment may have
// become several sets).
func remapSkips(skips []Skip, segs []*segment) []Skip {
	setsBefore := make([]int, len(segs)+1)
	for i, s := range segs {
		leaves, _ := dropCovered(s.leaves)
		setsBefore[i+1] = setsBefore[i] + len(packRules(leaves))
	}
	for i := range skips {
		if skips[i].After >= 0 {
			skips[i].After = setsBefore[skips[i].After]
		}
	}
	return skips
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}

// parseLine parses one rule with extsub.ParseRuleLine and handles the
// "src" option (IP-CIDR / IP-CIDR6 / GEOIP,LAN then match the source
// address). A rule it cannot represent returns m=nil and the reason.
func parseLine(line string, parts []string, typ string) (*model.RuleMatch, string, string) {
	src := false
	for _, o := range parts[min(3, len(parts)):] {
		if strings.EqualFold(strings.TrimSpace(o), "src") {
			src = true
		}
	}
	switch typ {
	case "AND", "OR", "NOT":
		if strings.Contains(strings.ToLower(line), ",src)") {
			return nil, "", "组合规则里带 src（按来源地址匹配）的条件暂不支持：请在这个位置手动加一条等价的规则"
		}
	}
	m, policy, warn := extsub.ParseRuleLine(line)
	if m == nil {
		return nil, policy, "不支持：" + warn + "。请在这个位置手动加一条等价的规则"
	}
	if !src {
		return m, policy, ""
	}
	switch {
	case len(m.IPCIDR) > 0 && countLists(*m) == len(m.IPCIDR):
		return &model.RuleMatch{SourceIPCIDR: m.IPCIDR}, policy, ""
	case m.IPIsPrivate:
		return &model.RuleMatch{SourceIPCIDR: append([]string(nil), privateCIDRs...)}, policy, ""
	}
	return nil, policy, "这条规则带 src（按来源地址匹配），暂不支持：请在这个位置手动加一条等价的规则"
}

// geoNames lists the geosite / geoip conditions of m at any depth, e.g.
// "geoip:cn" ("" = none).
func geoNames(m model.RuleMatch) string {
	var out []string
	var walk func(model.RuleMatch)
	walk = func(x model.RuleMatch) {
		for _, g := range x.Geosite {
			out = append(out, "geosite:"+g)
		}
		for _, g := range x.GeoIP {
			out = append(out, "geoip:"+g)
		}
		if x.Logical != nil {
			for _, c := range x.Logical.Rules {
				walk(c)
			}
		}
	}
	walk(m)
	return strings.Join(out, "、")
}

// privateToCIDR replaces ip_is_private (GEOIP,LAN; not allowed in rule sets)
// by the private ranges at any depth, keeping invert.
func privateToCIDR(m *model.RuleMatch) {
	if m.IPIsPrivate {
		m.IPIsPrivate = false
		m.IPCIDR = append(m.IPCIDR, privateCIDRs...)
	}
	if m.Logical != nil {
		for i := range m.Logical.Rules {
			privateToCIDR(&m.Logical.Rules[i])
		}
	}
}

// toLeaf classifies a parsed match and sanity-checks single values (a
// mangled line such as "DOMAIN,[www.x.com" is rejected instead of being
// imported as a domain that never matches).
func toLeaf(m model.RuleMatch) (leaf, string) {
	one := func(l []string) string { return l[0] }
	switch {
	case m.Invert || m.Logical != nil:
		return leaf{m: m}, ""
	case len(m.Domain) == 1 && countLists(m) == 1:
		v := one(m.Domain)
		if !reDomainItem.MatchString(v) {
			return leaf{}, "域名格式不对：" + v
		}
		return leaf{m: m, simple: "domain", value: v}, ""
	case len(m.DomainSuffix) == 1 && countLists(m) == 1:
		v := one(m.DomainSuffix)
		if !reDomainItem.MatchString(v) {
			return leaf{}, "域名后缀格式不对：" + v
		}
		return leaf{m: m, simple: "suffix", value: v}, ""
	case len(m.DomainKeyword) == 1 && countLists(m) == 1:
		v := one(m.DomainKeyword)
		if strings.ContainsAny(v, " \t[](){}<>,") {
			return leaf{}, "关键字格式不对：" + v
		}
		return leaf{m: m, simple: "keyword", value: v}, ""
	case len(m.DomainRegex) == 1 && countLists(m) == 1:
		return leaf{m: m, simple: "regex", value: one(m.DomainRegex)}, ""
	case len(m.IPCIDR) >= 1 && countLists(m) == len(m.IPCIDR):
		for _, c := range m.IPCIDR {
			if _, err := netip.ParsePrefix(c); err != nil {
				if _, err := netip.ParseAddr(c); err != nil {
					return leaf{}, "IP 段格式不对：" + c
				}
			}
		}
		if len(m.IPCIDR) == 1 {
			return leaf{m: m, simple: "ip", value: m.IPCIDR[0]}, ""
		}
		return leaf{m: m, simple: "ip", value: strings.Join(m.IPCIDR, " ")}, ""
	}
	return leaf{m: m}, ""
}

// countLists counts list items and scalar conditions of a flat match.
func countLists(m model.RuleMatch) int {
	n := len(m.Domain) + len(m.DomainSuffix) + len(m.DomainKeyword) + len(m.DomainRegex) + len(m.IPCIDR) +
		len(m.Port) + len(m.PortRange) + len(m.SourceIPCIDR) + len(m.SourcePort) + len(m.SourcePortRange)
	if m.Network != "" {
		n++
	}
	return n
}

func leafKey(l leaf) string {
	if l.simple != "" {
		return l.simple + "\x00" + l.value
	}
	b, _ := json.Marshal(l.m)
	return string(b)
}

// dropCovered removes domain / suffix leaves covered by a suffix or keyword
// of the same segment (same outcome either way).
func dropCovered(in []leaf) ([]leaf, int) {
	var suffixes, keywords []string
	for _, l := range in {
		switch l.simple {
		case "suffix":
			suffixes = append(suffixes, l.value)
		case "keyword":
			keywords = append(keywords, l.value)
		}
	}
	covers := func(l leaf) bool {
		if l.simple != "domain" && l.simple != "suffix" {
			return false
		}
		for _, s := range suffixes {
			if l.simple == "suffix" && s == l.value {
				continue // itself
			}
			if l.value == s || strings.HasSuffix(l.value, "."+s) {
				return true
			}
		}
		for _, k := range keywords {
			if strings.Contains(l.value, k) {
				return true
			}
		}
		return false
	}
	out := make([]leaf, 0, len(in))
	for _, l := range in {
		if covers(l) {
			continue
		}
		out = append(out, l)
	}
	return out, len(in) - len(out)
}

// packRules merges a segment's leaves into rules (domain entries in one
// list rule, IP ranges in another, every other condition on its own),
// split into chunks of at most maxSetRules rules per set.
func packRules(leaves []leaf) [][]model.RuleMatch {
	var dom, suf, kw, re, ips []string
	var other []model.RuleMatch
	for _, l := range leaves {
		switch l.simple {
		case "domain":
			dom = append(dom, l.value)
		case "suffix":
			suf = append(suf, l.value)
		case "keyword":
			kw = append(kw, l.value)
		case "regex":
			re = append(re, l.value)
		case "ip":
			ips = append(ips, l.m.IPCIDR...)
		default:
			other = append(other, l.m)
		}
	}
	var rules []model.RuleMatch
	// domain lists, chunked so one rule stays under the item limit
	type list struct {
		vals []string
		set  func(*model.RuleMatch, []string)
	}
	cur := model.RuleMatch{}
	curN := 0
	flush := func() {
		if curN > 0 {
			rules = append(rules, cur)
			cur, curN = model.RuleMatch{}, 0
		}
	}
	for _, l := range []list{
		{dom, func(m *model.RuleMatch, v []string) { m.Domain = append(m.Domain, v...) }},
		{suf, func(m *model.RuleMatch, v []string) { m.DomainSuffix = append(m.DomainSuffix, v...) }},
		{kw, func(m *model.RuleMatch, v []string) { m.DomainKeyword = append(m.DomainKeyword, v...) }},
		{re, func(m *model.RuleMatch, v []string) { m.DomainRegex = append(m.DomainRegex, v...) }},
	} {
		vals := l.vals
		for len(vals) > 0 {
			k := min(len(vals), chunkItems-curN)
			l.set(&cur, vals[:k])
			curN += k
			vals = vals[k:]
			if curN >= chunkItems {
				flush()
			}
		}
	}
	flush()
	for len(ips) > 0 {
		k := min(len(ips), chunkItems)
		rules = append(rules, model.RuleMatch{IPCIDR: ips[:k]})
		ips = ips[k:]
	}
	rules = append(rules, other...)
	var out [][]model.RuleMatch
	for len(rules) > 0 {
		k := min(len(rules), maxSetRules)
		out = append(out, rules[:k])
		rules = rules[k:]
	}
	return out
}

func itemCount(m model.RuleMatch) int {
	n := countLists(m)
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			n += itemCount(c)
		}
	}
	if n == 0 {
		n = 1
	}
	return n
}
