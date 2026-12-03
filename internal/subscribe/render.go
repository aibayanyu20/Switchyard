package subscribe

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"switchyard/internal/model"
)

func (r *resolved) ruleSetURL(name, format string) string {
	if r.p.RuleSetURL == nil {
		return name
	}
	return r.p.RuleSetURL(name, format)
}

// ---------------------------------------------------------------------------
// clash (mihomo)
// ---------------------------------------------------------------------------

func renderClash(r *resolved, w *warner) ([]byte, error) {
	var proxies []map[string]any
	kept := map[string]bool{}
	for _, p := range r.allProxies() {
		if m, ok := clashProxy(p, w); ok {
			proxies = append(proxies, m)
			kept[p.Name] = true
		}
	}
	var groups []map[string]any
	for _, g := range r.groups {
		mem := r.members(g, w, kept, false)
		x := map[string]any{"name": g.Name, "type": g.Kind, "proxies": mem}
		switch g.Kind {
		case "url-test":
			x["url"], x["interval"], x["tolerance"] = r.testURL(), 600, 50
		case "fallback":
			x["url"], x["interval"] = r.testURL(), 600
		case "load-balance":
			x["url"], x["interval"], x["strategy"] = r.testURL(), 600, "consistent-hashing"
		}
		groups = append(groups, x)
	}
	providers := map[string]any{}
	var rules []string
	for _, ru := range r.p.Rules {
		pol, ok := r.policy(ru.Target, "DIRECT", "REJECT", "REJECT-DROP")
		if !ok {
			w.rule(ru, "出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(ru.Target), GroupSelect)
		}
		lines := surgeLines(ru, pol, noResolve(clashAtom, r.p, true), w, "Clash")
		for _, l := range lines {
			rules = append(rules, l)
		}
		if len(lines) > 0 {
			r.clashProviders(ru, providers, w)
		}
	}
	fin, ok := r.policy(r.p.Final, "DIRECT", "REJECT", "REJECT-DROP")
	if !ok {
		w.general("兜底出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(r.p.Final), GroupSelect)
	}
	rules = append(rules, "MATCH,"+fin)
	doc := yamlMap{
		{"mixed-port", 7890},
		{"allow-lan", false},
		{"mode", "rule"},
		{"log-level", "info"},
		{"ipv6", true},
		{"unified-delay", true},
		{"profile", map[string]any{"store-selected": true}},
		{"dns", map[string]any{
			"enable": true, "ipv6": true, "enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/16",
			"nameserver":              []string{"https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"},
			"proxy-server-nameserver": []string{"https://doh.pub/dns-query"},
		}},
		{"proxies", nonNilList(proxies)},
		{"proxy-groups", groups},
	}
	if len(providers) > 0 {
		doc = append(doc, yamlKV{"rule-providers", providers})
	}
	doc = append(doc, yamlKV{"rules", rules})
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# %s — 由 Switchyard 生成，请勿手动修改（会被下次更新覆盖）\n", r.p.Name)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc.node()); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func nonNilList(l []map[string]any) []map[string]any {
	if l == nil {
		return []map[string]any{}
	}
	return l
}

func isGroupOrBuiltin(r *resolved, n string) bool {
	return n == "DIRECT" || n == "REJECT" || r.groupNames[n]
}

// clashProviders adds the rule-providers referenced by rule ru.
func (r *resolved) clashProviders(ru Rule, providers map[string]any, w *warner) {
	var walk func(e expr)
	walk = func(e expr) {
		if e.op != "atom" {
			for _, k := range e.kids {
				walk(k)
			}
			return
		}
		switch e.a.k {
		case aRuleSet, aGeosite:
			name := "user-" + e.a.v
			if e.a.k == aGeosite {
				if name = "geosite-" + e.a.v; !model.BundledList(name) {
					return // a GEOSITE rule
				}
			}
			providers[name] = r.clashProvider(name)
		case aExtSet:
			for _, ex := range r.p.External {
				if def, ok := ex.ClashProviders[e.a.v]; ok {
					providers[e.a.v] = def
					return
				}
			}
			providers[e.a.v] = r.clashProvider(e.a.v)
		}
	}
	e, _ := buildExpr(ru.Match)
	walk(e)
}

// clashProvider is a list served by the panel. It is fetched directly:
// otherwise the request goes through the rules, which match nothing until the
// lists are there, and a proxy exit cannot reach a LAN panel address.
func (r *resolved) clashProvider(name string) map[string]any {
	behavior, format := "classical", "clash"
	if c, ok := model.CatalogByName(strings.TrimPrefix(name, "user-")); ok && c.Large {
		behavior, format = "domain", "clash-domain" // a classical list is searched line by line
	}
	return map[string]any{"type": "http", "behavior": behavior, "format": "text", "proxy": "DIRECT",
		"url": r.ruleSetURL(name, format), "interval": 86400, "path": "./ruleset/" + name + ".txt"}
}

func (r *resolved) allProxies() []Proxy {
	out := append([]Proxy(nil), r.p.Proxies...)
	for _, e := range r.p.External {
		out = append(out, e.Proxies...)
	}
	return out
}

// yamlMap is an ordered YAML mapping.
type yamlKV struct {
	k string
	v any
}
type yamlMap []yamlKV

func (m yamlMap) node() *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for _, kv := range m {
		var v yaml.Node
		_ = v.Encode(orderedValue(kv.v))
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: kv.k}, &v)
	}
	return n
}

// orderedValue keeps the "name, type, server, port" order of proxies and
// groups readable: maps are emitted with those keys first.
func orderedValue(v any) any {
	switch x := v.(type) {
	case []map[string]any:
		out := make([]*yaml.Node, 0, len(x))
		for _, m := range x {
			out = append(out, orderedMap(m))
		}
		seq := &yaml.Node{Kind: yaml.SequenceNode, Content: out}
		return seq
	}
	return v
}

var firstKeys = []string{"name", "type", "server", "port"}

func orderedMap(m map[string]any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	var keys []string
	for _, k := range firstKeys {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
		}
	}
	var rest []string
	for k := range m {
		if !contains(firstKeys, k) {
			rest = append(rest, k)
		}
	}
	sortStrings(rest)
	keys = append(keys, rest...)
	for _, k := range keys {
		var v yaml.Node
		_ = v.Encode(m[k])
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &v)
	}
	return n
}

// ---------------------------------------------------------------------------
// Shadowrocket (.conf: rules and groups; nodes come from the links subscription)
// ---------------------------------------------------------------------------

func renderShadowrocket(r *resolved, w *warner) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — 由 Switchyard 生成\n", r.p.Name)
	b.WriteString("# 这是规则配置。节点请另外添加「节点订阅」（同一个订阅地址），两者的节点名一致。\n")
	b.WriteString("[General]\nbypass-system = true\nipv6 = true\nprefer-ipv6 = false\ndns-server = system\nskip-proxy = 192.168.0.0/16,10.0.0.0/8,172.16.0.0/12,localhost,*.local\n")
	if r.p.RuleSetURL != nil {
		fmt.Fprintf(&b, "update-url = %s\n", r.ruleSetURL("", "shadowrocket-conf"))
	}
	usable := map[string]bool{}
	for _, p := range r.allProxies() {
		if p.Link != "" {
			usable[p.Name] = true
		} else {
			w.proxy(p.Name, "没有分享链接，Shadowrocket 的节点订阅里不会出现这个节点")
		}
	}
	b.WriteString("\n[Proxy Group]\n")
	for _, g := range r.groups {
		mem := strings.Join(r.members(g, w, usable, false), ",")
		switch g.Kind {
		case "url-test":
			fmt.Fprintf(&b, "%s = url-test,%s,url=%s,interval=600,tolerance=50,timeout=5\n", g.Name, mem, r.testURL())
		case "fallback":
			fmt.Fprintf(&b, "%s = fallback,%s,url=%s,interval=600,timeout=5\n", g.Name, mem, r.testURL())
		case "load-balance":
			fmt.Fprintf(&b, "%s = load-balance,%s,url=%s,interval=600\n", g.Name, mem, r.testURL())
		default:
			fmt.Fprintf(&b, "%s = select,%s\n", g.Name, mem)
		}
	}
	b.WriteString("\n[Rule]\n")
	url := func(name string) string { return r.ruleSetURL(name, "shadowrocket") }
	atomFn := noResolve(func(a atom) (string, string) { return rocketAtom(a, url) }, r.p, false)
	for _, ru := range r.p.Rules {
		ru, ok := withoutLarge(ru, w, "Shadowrocket")
		if !ok {
			continue
		}
		pol, ok := r.policy(ru.Target, "DIRECT", "REJECT", "REJECT-DROP")
		if !ok {
			w.rule(ru, "出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(ru.Target), GroupSelect)
		}
		// rule sets inside logical rules: not reliable in Shadowrocket
		e, _ := buildExpr(ru.Match)
		if _, flat := flatAtoms(e); !flat && hasSetAtom(e) {
			w.rule(ru, "Shadowrocket 的组合规则里不能使用规则集，整条规则已跳过")
			continue
		}
		lines := surgeLines(ru, pol, atomFn, w, "Shadowrocket")
		if anyLineBreak(lines) {
			w.rule(ru, "规则内容含有换行等控制字符，整条规则已跳过")
			continue
		}
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
	}
	fin, ok := r.policy(r.p.Final, "DIRECT", "REJECT", "REJECT-DROP")
	if !ok {
		w.general("兜底出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(r.p.Final), GroupSelect)
	}
	fmt.Fprintf(&b, "FINAL,%s\n", fin)
	return []byte(b.String())
}

// withoutLarge leaves the Large categories out of a rule; false = nothing is
// left of it.
func withoutLarge(ru Rule, w *warner, app string) (Rule, bool) {
	var gone []string
	m, ok := stripLarge(ru.Match, &gone)
	if len(gone) == 0 {
		return ru, true
	}
	w.rule(ru, "%s名单太大，%s 的订阅不带它", strings.Join(gone, ""), app)
	ru.Match = m
	return ru, ok
}

// stripLarge is m without the Large categories, as a copy where it changes.
// Inverted conditions are left alone: without a site they would match more,
// and neither app can use rule sets there, so the rule is skipped later.
func stripLarge(m modelRuleMatch, gone *[]string) (modelRuleMatch, bool) {
	if m.Invert {
		return m, true
	}
	if m.Logical != nil {
		l := *m.Logical
		l.Rules = nil
		for _, c := range m.Logical.Rules {
			if c, ok := stripLarge(c, gone); ok {
				l.Rules = append(l.Rules, c)
			} else if l.Mode == model.LogicalAnd {
				return m, false
			}
		}
		m.Logical = &l
		return m, len(l.Rules) > 0
	}
	var kept []string
	for _, n := range m.RuleSet {
		if c, ok := model.CatalogByName(n); ok && c.Large {
			*gone = append(*gone, "「"+c.Label+"」")
		} else {
			kept = append(kept, n)
		}
	}
	if len(kept) == len(m.RuleSet) {
		return m, true
	}
	m.RuleSet = kept
	sites := len(kept) + len(m.Domain) + len(m.DomainSuffix) + len(m.DomainKeyword) + len(m.DomainRegex) + len(m.Geosite) + len(m.GeoIP) + len(m.IPCIDR)
	return m, sites > 0 || m.IPIsPrivate
}

// hasLineBreak reports whether s would break out of its line in a
// line-based config (Shadowrocket / Quantumult X / rule lists).
func hasLineBreak(s string) bool { return strings.ContainsAny(s, "\r\n\x00") }

func anyLineBreak(l []string) bool {
	for _, s := range l {
		if hasLineBreak(s) {
			return true
		}
	}
	return false
}

func hasSetAtom(e expr) bool {
	if e.op == "atom" {
		return e.a.k == aGeosite || e.a.k == aRuleSet || e.a.k == aExtSet
	}
	for _, k := range e.kids {
		if hasSetAtom(k) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Quantumult X
// ---------------------------------------------------------------------------

func renderQuanX(r *resolved, w *warner) []byte {
	var srv []string
	kept := map[string]bool{}
	for _, p := range r.allProxies() {
		if l, ok := quanxProxy(p, w); ok {
			if hasLineBreak(l) {
				w.proxy(p.Name, "节点参数含有换行等控制字符，Quantumult X 配置里已跳过这个节点")
				continue
			}
			srv = append(srv, l)
			kept[p.Name] = true
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s — 由 Switchyard 生成\n", r.p.Name)
	fmt.Fprintf(&b, "[general]\nserver_check_url = %s\nresource_parser_url =\n\n[dns]\nserver = 223.5.5.5\nserver = 119.29.29.29\n\n", r.testURL())
	b.WriteString("[policy]\n")
	for _, g := range r.groups {
		var mem []string
		for _, m := range r.members(g, w, kept, false) {
			switch m {
			case "DIRECT":
				m = "direct"
			case "REJECT":
				m = "reject"
			}
			mem = append(mem, m)
		}
		list := strings.Join(mem, ", ")
		switch g.Kind {
		case "url-test":
			fmt.Fprintf(&b, "url-latency-benchmark = %s, %s, check-interval=600, tolerance=50\n", g.Name, list)
		case "fallback":
			fmt.Fprintf(&b, "available = %s, %s, check-interval=600\n", g.Name, list)
		case "load-balance":
			fmt.Fprintf(&b, "round-robin = %s, %s, check-interval=600\n", g.Name, list)
		default:
			fmt.Fprintf(&b, "static = %s, %s\n", g.Name, list)
		}
	}
	b.WriteString("\n[server_remote]\n\n[filter_remote]\n")
	var local []string
	mixedWarned := false
	for _, ru := range r.p.Rules {
		ru, ok := withoutLarge(ru, w, "Quantumult X")
		if !ok {
			continue
		}
		pol, ok := r.policy(ru.Target, "direct", "reject", "reject")
		if !ok {
			w.rule(ru, "出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(ru.Target), GroupSelect)
		}
		e, probs := buildExpr(ru.Match)
		if len(probs) > 0 {
			w.rule(ru, "Quantumult X 不支持「%s」，整条规则已跳过", strings.Join(probs, "、"))
			continue
		}
		atoms, flat := flatAtoms(e)
		if !flat {
			w.rule(ru, "Quantumult X 不支持组合规则（同时满足多个条件 / 取反），整条规则已跳过")
			continue
		}
		var lines, sets []string
		bad := ""
		for _, a := range atoms {
			switch a.k {
			case aGeosite:
				sets = append(sets, "geosite-"+a.v)
			case aRuleSet:
				sets = append(sets, "user-"+a.v)
			case aExtSet:
				sets = append(sets, a.v)
			default:
				s, why := quanxAtom(a)
				if s == "" {
					bad = why
				}
				lines = append(lines, s+", "+pol)
			}
		}
		if bad != "" {
			w.rule(ru, "%s，整条规则已跳过", bad)
			continue
		}
		// defense in depth: a line break inside a value would start new
		// sections / directives in this line-based config
		if anyLineBreak(lines) || anyLineBreak(sets) {
			w.rule(ru, "规则内容含有换行等控制字符，整条规则已跳过")
			continue
		}
		if len(sets) > 0 && !mixedWarned {
			mixedWarned = true
			w.rule(ru, "Quantumult X 会先匹配本地规则再匹配规则集，规则集的先后顺序可能与原规则不同")
		}
		for _, s := range sets {
			fmt.Fprintf(&b, "%s, tag=%s, force-policy=%s, update-interval=86400, opt-parser=false, enabled=true\n", r.ruleSetURL(s, "quanx"), s, pol)
		}
		local = append(local, lines...)
	}
	b.WriteString("\n[filter_local]\n")
	for _, l := range local {
		b.WriteString(l + "\n")
	}
	fin, ok := r.policy(r.p.Final, "direct", "reject", "reject")
	if !ok {
		w.general("兜底出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(r.p.Final), GroupSelect)
	}
	fmt.Fprintf(&b, "final, %s\n\n[server_local]\n", fin)
	for _, l := range srv {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n[rewrite_remote]\n\n[rewrite_local]\n\n[mitm]\n")
	return []byte(b.String())
}

// ---------------------------------------------------------------------------
// links
// ---------------------------------------------------------------------------

func renderLinks(r *resolved, w *warner) []byte {
	var lines []string
	for _, p := range r.allProxies() {
		if p.Link == "" {
			w.proxy(p.Name, "这个节点没有通用分享链接，链接订阅里不包含它")
			continue
		}
		lines = append(lines, renameLink(p.Link, p.Name))
	}
	return []byte(base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n"))))
}

// renameLink replaces the #fragment of a share link with name (vmess://
// base64 JSON links carry the name inside; they are left alone).
func renameLink(link, name string) string {
	if strings.HasPrefix(link, "vmess://") {
		return link
	}
	if i := strings.IndexByte(link, '#'); i >= 0 {
		link = link[:i]
	}
	return link + "#" + fragmentEscape(name)
}

func fragmentEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 0x80 || c == ' ' || c == '#' || c == '%' || c < 0x20 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// sing-box
// ---------------------------------------------------------------------------

// MatchJSON is set by internal/compiler's init-free wiring (api) to the
// compiler's rule conversion, so sing-box output uses exactly the same rule
// shapes as Switchyard itself. nil = minimal built-in conversion.
var MatchJSON func(m modelRuleMatch) map[string]any

func renderSingBox(r *resolved, w *warner) ([]byte, error) {
	var outs []any
	kept := map[string]bool{}
	// v0.17: a shadow-tls wrapper's tag ("<proxy> (stls)") avoids every
	// proxy and group name (custom group names are typed freely), so no
	// two outbounds share a tag.
	used := map[string]bool{"direct": true}
	for _, p := range r.allProxies() {
		used[p.Name] = true
	}
	for _, g := range r.groups {
		used[g.Name] = true
	}
	for _, p := range r.allProxies() {
		var o map[string]any
		if err := json.Unmarshal(p.Outbound, &o); err != nil {
			w.proxy(p.Name, "节点数据无法解析，已跳过")
			continue
		}
		o["tag"] = p.Name
		if len(p.Wrapper) > 0 {
			var wr map[string]any
			if err := json.Unmarshal(p.Wrapper, &wr); err != nil {
				w.proxy(p.Name, "节点数据无法解析，已跳过")
				continue
			}
			t := uniqueName(p.Name+" (stls)", used)
			used[t] = true
			wr["tag"] = t
			o["detour"] = t
			outs = append(outs, o, wr)
		} else {
			outs = append(outs, o)
		}
		kept[p.Name] = true
	}
	var groups []any
	for _, g := range r.groups {
		// sing-box (1.12+) has no reject outbound to put in a group
		var mem []string
		for _, m := range r.members(g, w, kept, true) {
			if m == "DIRECT" {
				m = "direct"
			}
			mem = append(mem, m)
		}
		if g.Kind == "fallback" || g.Kind == "load-balance" {
			w.general("sing-box 不支持「故障转移 / 负载均衡」，分组「%s」改为自动测速", g.Name)
		}
		if g.Kind != "select" {
			groups = append(groups, map[string]any{"type": "urltest", "tag": g.Name, "outbounds": mem, "url": r.testURL(), "interval": "10m", "tolerance": 50})
		} else {
			groups = append(groups, map[string]any{"type": "selector", "tag": g.Name, "outbounds": mem, "default": mem[0]})
		}
	}
	all := append(groups, outs...)
	all = append(all, map[string]any{"type": "direct", "tag": "direct"})
	rules := []any{
		map[string]any{"action": "sniff"},
		map[string]any{"protocol": "dns", "action": "hijack-dns"},
	}
	geosites, users := map[string]bool{}, map[string]bool{}
	for _, ru := range r.p.Rules {
		if probs := extSetIn(ru.Match); probs {
			w.rule(ru, "sing-box 订阅暂不支持外部订阅的规则集，整条规则已跳过")
			continue
		}
		var m map[string]any
		if MatchJSON != nil {
			m = MatchJSON(ru.Match)
		} else {
			b, _ := json.Marshal(ru.Match)
			_ = json.Unmarshal(b, &m)
		}
		collectSets(ru.Match, geosites, users)
		pol, ok := r.policy(ru.Target, "direct", "", "")
		if !ok {
			w.rule(ru, "出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(ru.Target), GroupSelect)
		}
		switch ru.Target {
		case OutBlock:
			m["action"] = "reject"
		case OutDrop:
			m["action"], m["method"] = "reject", "drop"
		default:
			m["action"], m["outbound"] = "route", pol
		}
		rules = append(rules, m)
	}
	var sets []any
	served := func(tag string) bool {
		if r.p.Served == nil || r.p.RuleSetURL == nil || !r.p.Served(tag) {
			return false
		}
		sets = append(sets, map[string]any{"type": "remote", "tag": tag, "format": "source",
			"url": r.p.RuleSetURL(tag, "json"), "download_detour": "direct", "update_interval": "1d"})
		return true
	}
	for _, n := range sortedKeys(geosites) {
		if served("geosite-" + n) {
			continue
		}
		if r.p.GeositeURL == "" {
			continue
		}
		sets = append(sets, map[string]any{"type": "remote", "tag": "geosite-" + n, "format": "binary",
			"url": strings.ReplaceAll(r.p.GeositeURL, "{name}", n), "download_detour": GroupSelect, "update_interval": "1d"})
	}
	for _, n := range sortedKeys(users) {
		ref, ok := r.p.UserRuleSets[n]
		if !ok || ref.SingBox == nil {
			w.general("规则集 %s 无法放进 sing-box 订阅", n)
			continue
		}
		x := map[string]any{}
		for k, v := range ref.SingBox {
			x[k] = v
		}
		x["tag"] = "user-" + n
		sets = append(sets, x)
	}
	// geoip rule sets referenced by the compiler's conversion
	geoips := map[string]bool{}
	for _, ru := range r.p.Rules {
		collectGeoIP(ru.Match, geoips)
	}
	for _, n := range sortedKeys(geoips) {
		if served("geoip-" + n) {
			continue
		}
		u := r.p.GeoIPURL
		if u == "" {
			u = "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-{name}.srs"
		}
		sets = append(sets, map[string]any{"type": "remote", "tag": "geoip-" + n, "format": "binary",
			"url": strings.ReplaceAll(u, "{name}", n), "download_detour": GroupSelect, "update_interval": "1d"})
	}
	fin, ok := r.policy(r.p.Final, "direct", "", "")
	if !ok || fin == "" {
		fin = GroupSelect
	}
	route := map[string]any{"rules": rules, "final": fin, "auto_detect_interface": true, "default_domain_resolver": "dns-local"}
	if r.p.Final == OutBlock || r.p.Final == OutDrop {
		route["final"] = GroupSelect
		rules = append(rules, map[string]any{"action": "reject"})
		route["rules"] = rules
	}
	if len(sets) > 0 {
		route["rule_set"] = sets
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "warn", "timestamp": true},
		"dns": map[string]any{
			"servers": []any{
				map[string]any{"type": "https", "tag": "dns-remote", "server": "1.1.1.1", "detour": GroupSelect},
				map[string]any{"type": "https", "tag": "dns-local", "server": "223.5.5.5"},
			},
			"final": "dns-remote",
		},
		"inbounds": []any{
			map[string]any{"type": "tun", "tag": "tun-in", "address": []string{"172.19.0.1/30", "fdfe:dcba:9876::1/126"}, "auto_route": true, "strict_route": true},
			map[string]any{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 7890},
		},
		"outbounds": all,
		"route":     route,
		"experimental": map[string]any{
			"cache_file": map[string]any{"enabled": true},
		},
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func extSetIn(m modelRuleMatch) bool {
	for _, s := range m.RuleSet {
		if strings.HasPrefix(s, ExtSetPrefix) {
			return true
		}
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			if extSetIn(c) {
				return true
			}
		}
	}
	return false
}

func collectSets(m modelRuleMatch, geo, users map[string]bool) {
	for _, g := range m.Geosite {
		geo[g] = true
	}
	for _, s := range m.RuleSet {
		users[s] = true
		if c, ok := model.CatalogByName(s); ok && len(c.IPCIDR) > 0 {
			users[s+model.CatalogIPSuffix] = true
		}
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			collectSets(c, geo, users)
		}
	}
}

func collectGeoIP(m modelRuleMatch, geo map[string]bool) {
	for _, g := range m.GeoIP {
		geo[g] = true
	}
	if m.Logical != nil {
		for _, c := range m.Logical.Rules {
			collectGeoIP(c, geo)
		}
	}
}
