// Package extsub parses third-party ("external") subscriptions: nodes via
// internal/linkparse, plus — for Clash / mihomo YAML and sing-box JSON —
// their rules, policy groups and rule providers, converted into
// model.RuleMatch (docs/plan-servers-subscriptions.md §7).
//
// Rules keep THEIR policy name (ExtRule.Group); the mapping to our targets
// lives in ext_sub_groups and is applied by Resolve. Rules that cannot be
// converted are kept with Match=nil and a warning, never silently dropped.
package extsub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

const (
	// ChunkItems is the max list items per converted rule (the compiler
	// allows 10000 per rule); a bigger provider becomes several rules with
	// the same target, which is equivalent (first match wins, same target).
	ChunkItems = 5000
	// MaxProviderItems caps one rule provider.
	MaxProviderItems = 100000
	// MaxRules caps the imported rule lines, and the converted rules after
	// RULE-SET expansion.
	MaxRules = 20000
	// MaxExpandedItems caps the list items of all converted rules together
	// (RULE-SET expansion), so a small subscription cannot multiply a big
	// provider into millions of items.
	MaxExpandedItems = MaxProviderItems * 4
	// MaxProviderFetches caps the distinct rule-provider downloads per parse.
	MaxProviderFetches = 64
)

// Fetcher downloads a rule provider (url → body).
type Fetcher func(url string) (string, error)

// Result is one parsed subscription.
type Result struct {
	Nodes      []model.ExtNode
	NodeErrors []linkparse.LineError
	Rules      []model.ExtRule
	Groups     []model.ExtGroup // automatic guesses (Target uses "ext:<id>" for "this subscription")
	Providers  []model.ExtRuleProvider
	FinalGroup string
	HasRules   bool // the format can carry rules (clash / sing-box)
}

// NodeKey is a node's identity within a subscription: protocol, address,
// port and credentials (a rename keeps the key; a new address or password
// makes a new node).
func NodeKey(outbound json.RawMessage) string {
	var o struct {
		Type     string `json:"type"`
		Server   string `json:"server"`
		Port     int    `json:"server_port"`
		UUID     string `json:"uuid"`
		Password string `json:"password"`
		Username string `json:"username"`
		Method   string `json:"method"`
	}
	_ = json.Unmarshal(outbound, &o)
	s := sha256.Sum256([]byte(strings.Join([]string{o.Type, strings.ToLower(o.Server), strconv.Itoa(o.Port), o.UUID, o.Password, o.Username, o.Method}, "\x00")))
	return hex.EncodeToString(s[:12])
}

// Parse parses body. extID is used for the "ext:<id>" default target.
// fetch may be nil (rule providers are then skipped with a warning).
func Parse(body string, extID int64, fetch Fetcher) (Result, error) {
	var r Result
	nodes, errs := linkparse.Parse(body)
	r.NodeErrors = errs
	for _, n := range nodes {
		// node fields end up raw in line-based configs (Quantumult X
		// [server_local]); a line break there would inject directives
		if jsonHasLineBreak(n.Outbound) {
			r.NodeErrors = append(r.NodeErrors, linkparse.LineError{Input: truncRunes(n.Name, 120), Error: "节点参数含有换行等控制字符，已跳过"})
			continue
		}
		r.Nodes = append(r.Nodes, model.ExtNode{Key: NodeKey(n.Outbound), Name: n.Name, Outbound: n.Outbound, ShareLink: n.ShareLink})
	}
	if len(r.Nodes) == 0 && len(errs) > 0 {
		return r, fmt.Errorf("订阅里没有可用的节点（%d 行无法解析，第一行错误：%s）", len(errs), errs[0].Error)
	}
	if len(r.Nodes) == 0 {
		return r, fmt.Errorf("订阅里没有节点")
	}
	trim := strings.TrimSpace(body)
	self := "ext:" + strconv.FormatInt(extID, 10)
	switch {
	case strings.HasPrefix(trim, "{"):
		r.HasRules = true
		parseSingBox(trim, self, &r)
	case looksYAML(trim):
		r.HasRules = true
		if err := parseClashRules(trim, extID, self, fetch, &r); err != nil {
			return r, err
		}
	}
	return r, nil
}

// jsonHasLineBreak reports whether any string value of an outbound (other
// than its tag, which is cleaned separately) contains \r, \n or NUL.
func jsonHasLineBreak(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	var walk func(v any, key string) bool
	walk = func(v any, key string) bool {
		switch x := v.(type) {
		case string:
			return key != "tag" && strings.ContainsAny(x, "\r\n\x00")
		case map[string]any:
			for k, e := range x {
				if walk(e, k) {
					return true
				}
			}
		case []any:
			for _, e := range x {
				if walk(e, key) {
					return true
				}
			}
		}
		return false
	}
	return walk(v, "")
}

func truncRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func matchItems(m model.RuleMatch) int {
	return len(m.Domain) + len(m.DomainSuffix) + len(m.DomainKeyword) + len(m.DomainRegex) + len(m.IPCIDR) + len(m.Geosite) + len(m.GeoIP)
}

func looksYAML(s string) bool {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "proxies:") || strings.HasPrefix(l, "rules:") || strings.HasPrefix(l, "proxy-groups:") {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// groups
// ---------------------------------------------------------------------------

func builtinTarget(p string) (string, bool) {
	switch strings.ToUpper(p) {
	case "DIRECT", "PASS", "COMPATIBLE":
		return "direct", true
	case "REJECT", "REJECT-TINYGIF":
		return "block", true
	case "REJECT-DROP":
		return "drop", true
	}
	return "", false
}

// guessGroups computes the automatic target of every policy in use.
func guessGroups(members map[string][]string, used []string, self string) []model.ExtGroup {
	var resolve func(n string, seen map[string]bool) (string, bool)
	// resolve returns direct/block when every leaf member is that builtin.
	resolve = func(n string, seen map[string]bool) (string, bool) {
		if t, ok := builtinTarget(n); ok {
			if t == "drop" {
				t = "block"
			}
			return t, true
		}
		m, ok := members[n]
		if !ok || len(m) == 0 || seen[n] {
			return "", false
		}
		seen[n] = true
		first := ""
		for _, x := range m {
			t, ok := resolve(x, seen)
			if !ok || (first != "" && t != first) {
				return "", false
			}
			first = t
		}
		return first, first != ""
	}
	set := map[string]bool{}
	for _, u := range used {
		set[u] = true
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	out := []model.ExtGroup{}
	for _, n := range names {
		g := model.ExtGroup{Name: n, Target: self, Auto: true, Hint: "这个订阅的节点"}
		if t, ok := builtinTarget(n); ok {
			g.Target, g.Hint = t, "内置策略"
		} else if t, ok := resolve(n, map[string]bool{}); ok {
			g.Target = t
			if t == "direct" {
				g.Hint = "成员全是 DIRECT"
			} else {
				g.Hint = "成员全是 REJECT"
			}
		}
		out = append(out, g)
	}
	return out
}

// Resolve maps stored rules to (match, target) pairs with the group
// targets; skipped rules (Match nil) are left out. Unknown groups go to
// fallback ("ext:<id>").
func Resolve(rules []model.ExtRule, groups []model.ExtGroup, fallback string) []Mapped {
	t := map[string]string{}
	for _, g := range groups {
		t[g.Name] = g.Target
	}
	var out []Mapped
	for _, r := range rules {
		if r.Match == nil {
			continue
		}
		target, ok := t[r.Group]
		if !ok {
			if b, ok := builtinTarget(r.Group); ok {
				target = b
			} else {
				target = fallback
			}
		}
		out = append(out, Mapped{Match: *r.Match, Target: target, Raw: r.Raw})
	}
	return out
}

// Mapped is one rule with our target.
type Mapped struct {
	Match  model.RuleMatch
	Target string
	Raw    string
}

// TargetOf maps their policy name (e.g. the MATCH policy) with groups.
func TargetOf(policy string, groups []model.ExtGroup, fallback string) string {
	if policy == "" {
		return ""
	}
	for _, g := range groups {
		if g.Name == policy {
			return g.Target
		}
	}
	if b, ok := builtinTarget(policy); ok {
		return b
	}
	return fallback
}

// ---------------------------------------------------------------------------
// clash / mihomo
// ---------------------------------------------------------------------------

type clashDoc struct {
	ProxyGroups []struct {
		Name    string   `yaml:"name"`
		Type    string   `yaml:"type"`
		Proxies []string `yaml:"proxies"`
	} `yaml:"proxy-groups"`
	Rules         []string                  `yaml:"rules"`
	RuleProviders map[string]map[string]any `yaml:"rule-providers"`
}

func parseClashRules(body string, extID int64, self string, fetch Fetcher, r *Result) error {
	var doc clashDoc
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		return nil // nodes parsed already; a broken rules part only loses rules
	}
	members := map[string][]string{}
	for _, g := range doc.ProxyGroups {
		members[g.Name] = g.Proxies
	}
	// providers
	provMatches := map[string][]model.RuleMatch{}
	provWarn := map[string]string{}
	type fetchedProv struct {
		ms []model.RuleMatch
		w  string
	}
	fetched := map[string]fetchedProv{} // by url+behavior+format
	names := make([]string, 0, len(doc.RuleProviders))
	for n := range doc.RuleProviders {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(doc.Rules) > MaxRules {
		doc.Rules = doc.Rules[:MaxRules]
	}
	usedProv := map[string]bool{}
	for _, l := range doc.Rules {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(l)), "RULE-SET,") {
			if p := strings.Split(l, ","); len(p) >= 2 {
				usedProv[strings.TrimSpace(p[1])] = true
			}
		}
	}
	for _, n := range names {
		def := doc.RuleProviders[n]
		p := model.ExtRuleProvider{Name: n, URL: str(def["url"]), Behavior: strings.ToLower(str(def["behavior"])), Format: strings.ToLower(str(def["format"])), Path: str(def["path"])}
		if p.Format == "" {
			p.Format = "yaml"
			if strings.HasSuffix(p.URL, ".txt") || strings.HasSuffix(p.URL, ".list") {
				p.Format = "text"
			}
			if strings.HasSuffix(p.URL, ".mrs") {
				p.Format = "mrs"
			}
		}
		if iv, err := strconv.Atoi(str(def["interval"])); err == nil {
			p.Interval = iv
		}
		r.Providers = append(r.Providers, p)
		if !usedProv[n] {
			continue
		}
		switch {
		case str(def["type"]) == "inline":
			provWarn[n] = "暂不支持 inline 规则集"
		case p.Format == "mrs":
			provWarn[n] = "mrs 二进制规则集暂时无法转换"
		case p.URL == "":
			provWarn[n] = "规则集没有下载地址"
		case fetch == nil:
			provWarn[n] = "规则集未下载"
		default:
			key := p.URL + "\x00" + p.Behavior + "\x00" + p.Format
			if c, ok := fetched[key]; ok {
				provMatches[n], provWarn[n] = c.ms, c.w
				continue
			}
			if len(fetched) >= MaxProviderFetches {
				provWarn[n] = fmt.Sprintf("规则集数量过多（最多下载 %d 个），未下载", MaxProviderFetches)
				continue
			}
			var c fetchedProv
			if text, err := fetch(p.URL); err != nil {
				c.w = "规则集下载失败：" + err.Error()
			} else {
				c.ms, c.w = ProviderMatches(text, p.Behavior, p.Format)
			}
			fetched[key] = c
			provMatches[n], provWarn[n] = c.ms, c.w
		}
	}
	var used []string
	items := 0
	expanded := map[[2]string]bool{} // (provider, policy) already expanded
	full := func(n int) bool { return len(r.Rules) >= MaxRules || items+n > MaxExpandedItems }
	const fullWarn = "转换后的规则过多，后面的规则已忽略"
rules:
	for _, line := range doc.Rules {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if full(0) {
			r.Rules = append(r.Rules, model.ExtRule{Raw: line, Warning: fullWarn})
			break
		}
		typ, _, _ := strings.Cut(line, ",")
		typ = strings.ToUpper(strings.TrimSpace(typ))
		if typ == "MATCH" || typ == "FINAL" {
			parts := strings.Split(line, ",")
			if len(parts) >= 2 {
				r.FinalGroup = strings.TrimSpace(parts[1])
				used = append(used, r.FinalGroup)
			}
			break // nothing after MATCH can match
		}
		if typ == "RULE-SET" {
			parts := splitTop(line)
			if len(parts) < 3 {
				r.Rules = append(r.Rules, model.ExtRule{Raw: line, Warning: "规则格式不对"})
				continue
			}
			name, pol := strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
			used = append(used, pol)
			ms := provMatches[name]
			if len(ms) > 0 && expanded[[2]string{name, pol}] {
				// a repeated reference cannot match anything the first did not
				r.Rules = append(r.Rules, model.ExtRule{Raw: line, Group: pol, Warning: "重复引用同一规则集，已跳过"})
				continue
			}
			expanded[[2]string{name, pol}] = true
			if len(ms) == 0 {
				w := provWarn[name]
				if w == "" {
					w = "规则集为空或不存在"
				}
				r.Rules = append(r.Rules, model.ExtRule{Raw: line, Group: pol, Warning: w})
				continue
			}
			for i, m := range ms {
				m := m
				raw := line
				if len(ms) > 1 {
					raw = fmt.Sprintf("%s（第 %d/%d 部分）", line, i+1, len(ms))
				}
				warn := ""
				if i == 0 {
					warn = provWarn[name]
				}
				if n := matchItems(m); full(n) {
					r.Rules = append(r.Rules, model.ExtRule{Raw: raw, Group: pol, Warning: fullWarn})
					break rules
				} else {
					items += n
				}
				r.Rules = append(r.Rules, model.ExtRule{Raw: raw, Match: &m, Group: pol, Warning: warn})
			}
			continue
		}
		m, pol, warn := ParseRuleLine(line)
		if pol != "" {
			used = append(used, pol)
		}
		er := model.ExtRule{Raw: line, Group: pol, Warning: warn}
		if m != nil {
			er.Match = m
		}
		r.Rules = append(r.Rules, er)
	}
	for i := range r.Rules {
		r.Rules[i].Position = i
	}
	r.Groups = guessGroups(members, used, self)
	return nil
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// splitTop splits a rule line at commas outside parentheses.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// ParseRuleLine converts one clash rule line (not RULE-SET / MATCH) into a
// match and returns its policy. m=nil with a warning when unsupported.
func ParseRuleLine(line string) (m *model.RuleMatch, policy, warning string) {
	parts := splitTop(line)
	if len(parts) < 3 {
		return nil, "", "规则格式不对"
	}
	typ := strings.ToUpper(strings.TrimSpace(parts[0]))
	policy = strings.TrimSpace(parts[2])
	sub := typ + "," + strings.TrimSpace(parts[1])
	switch typ {
	case "AND", "OR", "NOT":
		sub = typ + "," + strings.TrimSpace(parts[1])
	}
	x, why := parseSub(sub, 0)
	if x == nil {
		return nil, policy, why
	}
	return x, policy, ""
}

// parseSub parses "TYPE,VALUE" or a logical "AND,((...),(...))".
func parseSub(s string, depth int) (*model.RuleMatch, string) {
	if depth > 3 {
		return nil, "组合规则嵌套太深"
	}
	typ, val, ok := strings.Cut(s, ",")
	if !ok {
		return nil, "规则格式不对"
	}
	typ = strings.ToUpper(strings.TrimSpace(typ))
	val = strings.TrimSpace(val)
	switch typ {
	case "AND", "OR", "NOT":
		inner := strings.TrimSpace(val)
		if !strings.HasPrefix(inner, "(") || !strings.HasSuffix(inner, ")") {
			return nil, "组合规则格式不对"
		}
		inner = inner[1 : len(inner)-1]
		var kids []model.RuleMatch
		for _, it := range splitTop(inner) {
			it = strings.TrimSpace(it)
			if !strings.HasPrefix(it, "(") || !strings.HasSuffix(it, ")") {
				return nil, "组合规则格式不对"
			}
			k, why := parseSub(it[1:len(it)-1], depth+1)
			if k == nil {
				return nil, why
			}
			kids = append(kids, *k)
		}
		if len(kids) == 0 || len(kids) > 16 {
			return nil, "组合规则的条件数量不支持"
		}
		if typ == "NOT" {
			if len(kids) != 1 {
				return nil, "NOT 只能有一个条件"
			}
			k := kids[0]
			if k.Invert {
				return nil, "不支持双重取反"
			}
			k.Invert = true
			return &k, ""
		}
		mode := model.LogicalAnd
		if typ == "OR" {
			mode = "or"
		}
		return &model.RuleMatch{Logical: &model.LogicalMatch{Mode: mode, Rules: kids}}, ""
	}
	// drop trailing options (no-resolve, src)
	v := val
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	m := model.RuleMatch{}
	switch typ {
	case "DOMAIN":
		m.Domain = []string{strings.ToLower(v)}
	case "DOMAIN-SUFFIX":
		m.DomainSuffix = []string{strings.ToLower(strings.TrimPrefix(v, "."))}
	case "DOMAIN-KEYWORD":
		m.DomainKeyword = []string{strings.ToLower(v)}
	case "DOMAIN-REGEX":
		m.DomainRegex = []string{v}
	case "GEOSITE":
		m.Geosite = []string{strings.ToLower(v)}
	case "GEOIP":
		switch strings.ToLower(v) {
		case "lan", "private":
			m.IPIsPrivate = true
		default:
			m.GeoIP = []string{strings.ToLower(v)}
		}
	case "IP-CIDR", "IP-CIDR6":
		m.IPCIDR = []string{v}
	case "SRC-IP-CIDR":
		m.SourceIPCIDR = []string{v}
	case "DST-PORT", "SRC-PORT":
		ports, ranges, ok := parsePorts(v)
		if !ok {
			return nil, "端口格式不支持：" + v
		}
		if typ == "DST-PORT" {
			m.Port, m.PortRange = ports, ranges
		} else {
			m.SourcePort, m.SourcePortRange = ports, ranges
		}
	case "NETWORK":
		n := strings.ToLower(v)
		if n != "tcp" && n != "udp" {
			return nil, "网络类型不支持：" + v
		}
		m.Network = n
	default:
		return nil, "不支持 " + typ + " 规则"
	}
	return &m, ""
}

func parsePorts(v string) (ports []int, ranges []string, ok bool) {
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == '/' || r == ' ' }) {
		if a, b, isRange := strings.Cut(p, "-"); isRange {
			x, e1 := strconv.Atoi(a)
			y, e2 := strconv.Atoi(b)
			if e1 != nil || e2 != nil || x < 1 || y > 65535 || x > y {
				return nil, nil, false
			}
			ranges = append(ranges, fmt.Sprintf("%d:%d", x, y))
			continue
		}
		x, err := strconv.Atoi(p)
		if err != nil || x < 1 || x > 65535 {
			return nil, nil, false
		}
		ports = append(ports, x)
	}
	return ports, ranges, len(ports)+len(ranges) > 0
}

// ProviderMatches converts a clash rule provider body into matches (each
// ≤ ChunkItems items; domain and IP entries in separate matches, since one
// sing-box rule ANDs them). warning summarises skipped entries.
func ProviderMatches(body, behavior, format string) ([]model.RuleMatch, string) {
	var items []string
	if format == "yaml" || strings.HasPrefix(strings.TrimSpace(body), "payload:") {
		var doc struct {
			Payload []string `yaml:"payload"`
		}
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
			return nil, "规则集内容无法解析"
		}
		items = doc.Payload
	} else {
		for _, l := range strings.Split(body, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "//") {
				continue
			}
			items = append(items, l)
		}
	}
	truncated := false
	if len(items) > MaxProviderItems {
		items, truncated = items[:MaxProviderItems], true
	}
	var dom, suf, kw, re, gs, cidr, geoip []string
	skipped := 0
	addDomain := func(v string) {
		v = strings.Trim(strings.ToLower(v), "'\"")
		switch {
		case strings.HasPrefix(v, "+."):
			suf = append(suf, v[2:])
		case strings.HasPrefix(v, "."):
			suf = append(suf, v[1:])
		case strings.HasPrefix(v, "*."):
			rest := v[2:]
			if strings.Contains(rest, "*") {
				skipped++
				return
			}
			re = append(re, `^[^.]+\.`+strings.ReplaceAll(rest, ".", `\.`)+`$`)
		case strings.Contains(v, "*"):
			skipped++
		default:
			dom = append(dom, v)
		}
	}
	for _, it := range items {
		it = strings.Trim(strings.TrimSpace(it), "'\"")
		switch behavior {
		case "domain":
			addDomain(it)
		case "ipcidr":
			cidr = append(cidr, it)
		default: // classical
			parts := strings.Split(it, ",")
			if len(parts) < 2 {
				skipped++
				continue
			}
			v := strings.TrimSpace(parts[1])
			switch strings.ToUpper(strings.TrimSpace(parts[0])) {
			case "DOMAIN":
				dom = append(dom, strings.ToLower(v))
			case "DOMAIN-SUFFIX":
				suf = append(suf, strings.ToLower(strings.TrimPrefix(v, ".")))
			case "DOMAIN-KEYWORD":
				kw = append(kw, strings.ToLower(v))
			case "DOMAIN-REGEX":
				re = append(re, v)
			case "GEOSITE":
				gs = append(gs, strings.ToLower(v))
			case "IP-CIDR", "IP-CIDR6":
				cidr = append(cidr, v)
			case "GEOIP":
				geoip = append(geoip, strings.ToLower(v))
			default:
				skipped++
			}
		}
	}
	var out []model.RuleMatch
	chunk := func(list []string, set func(*model.RuleMatch, []string)) {
		for i := 0; i < len(list); i += ChunkItems {
			m := model.RuleMatch{}
			set(&m, list[i:min(i+ChunkItems, len(list))])
			out = append(out, m)
		}
	}
	chunk(dom, func(m *model.RuleMatch, l []string) { m.Domain = l })
	chunk(suf, func(m *model.RuleMatch, l []string) { m.DomainSuffix = l })
	chunk(kw, func(m *model.RuleMatch, l []string) { m.DomainKeyword = l })
	chunk(re, func(m *model.RuleMatch, l []string) { m.DomainRegex = l })
	chunk(gs, func(m *model.RuleMatch, l []string) { m.Geosite = l })
	chunk(cidr, func(m *model.RuleMatch, l []string) { m.IPCIDR = l })
	chunk(geoip, func(m *model.RuleMatch, l []string) { m.GeoIP = l })
	var w []string
	if skipped > 0 {
		w = append(w, fmt.Sprintf("规则集里有 %d 条无法转换，已跳过", skipped))
	}
	if truncated {
		w = append(w, fmt.Sprintf("规则集超过 %d 条，只导入了前 %d 条", MaxProviderItems, MaxProviderItems))
	}
	return out, strings.Join(w, "；")
}

// ---------------------------------------------------------------------------
// sing-box
// ---------------------------------------------------------------------------

type sbRule struct {
	Type          string   `json:"type"`
	Mode          string   `json:"mode"`
	Rules         []sbRule `json:"rules"`
	Invert        bool     `json:"invert"`
	Domain        []string `json:"domain"`
	DomainSuffix  []string `json:"domain_suffix"`
	DomainKeyword []string `json:"domain_keyword"`
	DomainRegex   []string `json:"domain_regex"`
	IPCIDR        []string `json:"ip_cidr"`
	IPIsPrivate   bool     `json:"ip_is_private"`
	SourceIPCIDR  []string `json:"source_ip_cidr"`
	Port          []int    `json:"port"`
	PortRange     []string `json:"port_range"`
	SourcePort    []int    `json:"source_port"`
	Network       any      `json:"network"`
	RuleSet       any      `json:"rule_set"`
	Action        string   `json:"action"`
	Outbound      string   `json:"outbound"`
	Protocol      any      `json:"protocol"`
	Inbound       any      `json:"inbound"`
	ClashMode     string   `json:"clash_mode"`
	Other         map[string]json.RawMessage
}

func listOf(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func sbToMatch(r sbRule, depth int) (*model.RuleMatch, string) {
	if depth > 3 {
		return nil, "组合规则嵌套太深"
	}
	if r.Protocol != nil || r.Inbound != nil || r.ClashMode != "" {
		return nil, "不支持按协议 / 入站 / 模式匹配"
	}
	if r.Type == "logical" {
		var kids []model.RuleMatch
		for _, c := range r.Rules {
			k, why := sbToMatch(c, depth+1)
			if k == nil {
				return nil, why
			}
			kids = append(kids, *k)
		}
		if len(kids) == 0 || len(kids) > 16 {
			return nil, "组合规则的条件数量不支持"
		}
		mode := r.Mode
		if mode != "or" {
			mode = model.LogicalAnd
		}
		return &model.RuleMatch{Logical: &model.LogicalMatch{Mode: mode, Rules: kids}, Invert: r.Invert}, ""
	}
	m := model.RuleMatch{Domain: r.Domain, DomainSuffix: r.DomainSuffix, DomainKeyword: r.DomainKeyword, DomainRegex: r.DomainRegex,
		IPCIDR: r.IPCIDR, IPIsPrivate: r.IPIsPrivate, SourceIPCIDR: r.SourceIPCIDR, Port: r.Port, PortRange: r.PortRange,
		SourcePort: r.SourcePort, Invert: r.Invert}
	if n := listOf(r.Network); len(n) == 1 {
		m.Network = n[0]
	}
	for _, t := range listOf(r.RuleSet) {
		switch {
		case strings.HasPrefix(t, "geosite-"):
			m.Geosite = append(m.Geosite, strings.TrimPrefix(t, "geosite-"))
		case strings.HasPrefix(t, "geoip-"):
			m.GeoIP = append(m.GeoIP, strings.TrimPrefix(t, "geoip-"))
		default:
			return nil, "规则集 " + t + " 暂不支持导入"
		}
	}
	if m.IsEmpty() {
		return nil, "没有可识别的条件"
	}
	return &m, ""
}

func parseSingBox(body, self string, r *Result) {
	var doc struct {
		Outbounds []struct {
			Type      string   `json:"type"`
			Tag       string   `json:"tag"`
			Outbounds []string `json:"outbounds"`
		} `json:"outbounds"`
		Route struct {
			Rules []json.RawMessage `json:"rules"`
			Final string            `json:"final"`
		} `json:"route"`
	}
	if json.Unmarshal([]byte(body), &doc) != nil {
		return
	}
	members := map[string][]string{}
	for _, o := range doc.Outbounds {
		switch o.Type {
		case "selector", "urltest":
			members[o.Tag] = o.Outbounds
		case "direct":
			members[o.Tag] = []string{"DIRECT"}
		case "block":
			members[o.Tag] = []string{"REJECT"}
		}
	}
	var used []string
	for _, raw := range doc.Route.Rules {
		var x sbRule
		if json.Unmarshal(raw, &x) != nil {
			continue
		}
		pol := x.Outbound
		switch x.Action {
		case "", "route":
		case "reject":
			pol = "REJECT"
		case "sniff", "hijack-dns", "resolve", "route-options":
			continue
		default:
			r.Rules = append(r.Rules, model.ExtRule{Raw: string(raw), Warning: "不支持动作 " + x.Action})
			continue
		}
		m, why := sbToMatch(x, 0)
		used = append(used, pol)
		r.Rules = append(r.Rules, model.ExtRule{Raw: string(raw), Match: m, Group: pol, Warning: why})
	}
	if doc.Route.Final != "" {
		r.FinalGroup = doc.Route.Final
		used = append(used, doc.Route.Final)
	}
	for i := range r.Rules {
		r.Rules[i].Position = i
	}
	r.Groups = guessGroups(members, used, self)
}
