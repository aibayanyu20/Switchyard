package subscribe

// The rules of a Quantumult X config (v0.26).
//
// Quantumult X has no no-resolve: the first IP rule a domain reaches makes it
// look the name up locally, just to test the rule. Its sample.conf has the way
// out — "host-keyword, ., <policy>" after the domain rules takes every name
// before it gets to an IP rule. Where that line may stand depends on how the
// app orders its sections:
//
//	[filter_remote] lists with inserted-resource=true
//	[filter_local]
//	[filter_remote] the other lists
//	final
//
// (github.com/crossutility/Quantumult-X/issues/251: without inserted-resource
// the line wins over every list.) So the domain rules come first, as inserted
// lists, and all IP rules come after the line. For that a rule set is served in
// two halves, quanx-host and quanx-ip. Domain rules keep the order of the
// profile among themselves and so do IP rules. Lines written in the profile
// itself stand in [filter_local]; where that would put them on the wrong side
// of a list they are served as a small list too (QuanXList).
//
// The app's own setting 分流匹配优化 (on by default, says its community
// documentation) tests HOST before HOST-SUFFIX before HOST-KEYWORD before IP
// whatever the order; quanxReorders warns where that changes the outcome.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"switchyard/internal/model"
)

const (
	quanxHost = "quanx-host" // the domain entries of a list
	quanxIP   = "quanx-ip"   // its IP entries
	// QuanXListPrefix starts the names QuanXList knows.
	QuanXListPrefix = "rule-"
	// quanxEmpty stands in a list without entries, which the app would report
	// as a broken resource. It matches nothing (RFC 6761).
	quanxEmpty = "HOST,empty.invalid,proxy\n"
)

// quanxDNS: names are looked up encrypted (with doh-server the app ignores the
// system's and the plain servers; they are left for versions without it). The
// addresses need no lookup themselves. Names only the local network knows, and
// the sign-in page of a Wi-Fi, stay with the system.
const quanxDNS = `[dns]
doh-server = https://223.5.5.5/dns-query, https://1.12.12.12/dns-query
server = 223.5.5.5
server = 119.29.29.29
server = /*.lan/system
server = /*.local/system
server = /*.internal/system
server = /*.home.arpa/system
server = /captive.apple.com/system
`

// quanxItem is a list, or lines of the profile itself (set = "").
type quanxItem struct {
	set, format string
	lines       []string // without the policy
	target      string   // Rule.Target
	policy      string
}

// name is what the lines are served as: their hash, so a config fetched
// earlier never gets the lines of another rule under its old policy.
func (it quanxItem) name() string {
	sum := sha256.Sum256([]byte(strings.Join(it.lines, "\n")))
	return QuanXListPrefix + hex.EncodeToString(sum[:8])
}

// quanxRules splits the rules into domain and IP items, each in rule order.
// policy names the policy of a rule.
func quanxRules(p Profile, w *warner, policy func(Rule) string) (host, ip []quanxItem) {
	seen := map[string]bool{}
	for _, ru := range p.Rules {
		ru, ok := withoutLarge(ru, w, "Quantumult X")
		if !ok {
			continue
		}
		pol := policy(ru)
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
		var hostLines, ipLines, all []string
		var hostSets, ipSets []quanxItem
		bad := ""
		set := func(to *[]quanxItem, name, format string) {
			all = append(all, name)
			*to = append(*to, quanxItem{set: name, format: format, target: ru.Target, policy: pol})
		}
		for _, a := range atoms {
			switch a.k {
			case aGeosite:
				set(&hostSets, "geosite-"+a.v, quanxHost)
			case aRuleSet:
				set(&hostSets, "user-"+a.v, quanxHost)
				// a set of the user may get IP entries later
				if c, ok := model.CatalogByName(a.v); !ok || len(c.IPCIDR) > 0 {
					set(&ipSets, "user-"+a.v, quanxIP)
				}
			case aExtSet:
				set(&hostSets, a.v, "quanx")
			default:
				s, why := quanxAtom(a)
				if s == "" {
					bad = why
				}
				all = append(all, s)
				if a.k == aGeoIP || a.k == aCIDR {
					ipLines = append(ipLines, s)
				} else {
					hostLines = append(hostLines, s)
				}
			}
		}
		if bad != "" {
			w.rule(ru, "%s，整条规则已跳过", bad)
			continue
		}
		// defense in depth: a line break inside a value would start new
		// sections / directives in this line-based config
		if anyLineBreak(all) {
			w.rule(ru, "规则内容含有换行等控制字符，整条规则已跳过")
			continue
		}
		add := func(to *[]quanxItem, lines []string, sets []quanxItem) {
			if len(lines) > 0 {
				if n := len(*to); n > 0 && (*to)[n-1].set == "" && (*to)[n-1].target == ru.Target {
					(*to)[n-1].lines = append((*to)[n-1].lines, lines...)
				} else {
					*to = append(*to, quanxItem{lines: lines, target: ru.Target, policy: pol})
				}
			}
			for _, s := range sets {
				// the same list again never matches: the first rule took it
				if k := s.set + "." + s.format; !seen[k] {
					seen[k] = true
					*to = append(*to, s)
				}
			}
		}
		add(&host, hostLines, hostSets)
		add(&ip, ipLines, ipSets)
		warnSets(p, ru, w, "quanx", "Quantumult X")
	}
	return host, ip
}

// quanxPlace says which items are lists and which stand in [filter_local]:
// for domain rules (before it) the lines after the last list, for IP rules
// (behind it) the lines before the first one.
func quanxPlace(host, ip []quanxItem) (hostLists, hostLocal, ipLocal, ipLists []quanxItem) {
	i := len(host)
	for i > 0 && host[i-1].set == "" {
		i--
	}
	j := 0
	for j < len(ip) && ip[j].set == "" {
		j++
	}
	return host[:i], host[i:], ip[:j], ip[j:]
}

// quanxFilters writes [filter_remote] and [filter_local].
func quanxFilters(r *resolved, w *warner) string {
	host, ip := quanxRules(r.p, w, func(ru Rule) string {
		pol, ok := r.policy(ru.Target, "direct", "reject", "reject")
		if !ok {
			w.rule(ru, "出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(ru.Target), GroupSelect)
		}
		return pol
	})
	fin, ok := r.policy(r.p.Final, "direct", "reject", "reject")
	if !ok {
		w.general("兜底出口 %s 在这份订阅里不可用，改走「%s」", r.targetLabel(r.p.Final), GroupSelect)
	}
	if a, b, ok := quanxReorders(host); ok {
		w.general("Quantumult X 默认开着「分流匹配优化」，会让「%s」先于排在它前面的「%s」匹配。想严格按方案里的顺序，请在它的设置里关掉这一项", b, a)
	}
	hostLists, hostLocal, ipLocal, ipLists := quanxPlace(host, ip)

	var b strings.Builder
	n := 0
	lists := func(items []quanxItem, inserted string) {
		for _, it := range items {
			name, format, tag := it.set, it.format, it.set
			if it.set == "" {
				n++
				name, format, tag = it.name(), "quanx", fmt.Sprintf("单独写的规则 %d", n)
			} else if it.format == quanxIP {
				tag += " (IP)"
			}
			fmt.Fprintf(&b, "%s, tag=%s, force-policy=%s, update-interval=86400, opt-parser=false, %senabled=true\n", r.ruleSetURL(name, format), tag, it.policy, inserted)
		}
	}
	local := func(items []quanxItem) {
		for _, it := range items {
			for _, l := range it.lines {
				b.WriteString(l + ", " + it.policy + "\n")
			}
		}
	}
	b.WriteString("[filter_remote]\n")
	lists(hostLists, "inserted-resource=true, ")
	lists(ipLists, "")
	b.WriteString("\n[filter_local]\n")
	local(hostLocal)
	if r.p.GeoIPNoResolve {
		// every other name: never looked up just to test the IP rules
		b.WriteString("HOST-KEYWORD,., " + fin + "\n")
	}
	local(ipLocal)
	fmt.Fprintf(&b, "final, %s\n", fin)
	return b.String()
}

// quanxReorders finds a line of the profile (b) the app prefers to an earlier,
// wider one (a) with another target.
func quanxReorders(host []quanxItem) (a, b string, found bool) {
	const most = 2000 // lines compared: n²
	type line struct{ kind, v, target string }
	var wide []line
	n := 0
	for _, it := range host {
		for _, l := range it.lines {
			if n++; n > most {
				return "", "", false
			}
			kind, v, _ := strings.Cut(l, ",")
			for _, x := range wide {
				hit := x.kind == "HOST-KEYWORD" && kind != "HOST-KEYWORD" && strings.Contains(v, x.v) ||
					x.kind == "HOST-SUFFIX" && kind == "HOST" && (v == x.v || strings.HasSuffix(v, "."+x.v))
				if hit && x.target != it.target {
					return x.v, v, true
				}
			}
			if kind != "HOST" {
				wide = append(wide, line{kind, v, it.target})
			}
		}
	}
	return "", "", false
}

// QuanXList is the list called name ("rule-<hash>") in p's Quantumult X
// config; false = none (the rules have changed since).
func QuanXList(p Profile, name string) ([]byte, bool) {
	hostLists, _, _, ipLists := quanxPlace(quanxRules(p, &warner{}, func(Rule) string { return "" }))
	for _, items := range [][]quanxItem{hostLists, ipLists} {
		for _, it := range items {
			if it.set == "" && it.name() == name {
				return []byte(strings.Join(it.lines, ",proxy\n") + ",proxy\n"), true
			}
		}
	}
	return nil, false
}
