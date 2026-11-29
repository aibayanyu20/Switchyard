package compiler

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

type tri int

const (
	triNo tri = iota
	triYes
	triUnknown
)

type explainTarget struct {
	host string
	addr netip.Addr
	isIP bool
	port int
}

func parseTarget(target string) explainTarget {
	t := strings.TrimSpace(target)
	host, port := t, ""
	if strings.Contains(t, "://") {
		if u, err := url.Parse(t); err == nil {
			host, port = u.Hostname(), u.Port()
			if port == "" {
				switch strings.ToLower(u.Scheme) {
				case "http", "ws":
					port = "80"
				}
			}
		}
	} else {
		// Strip any path a user might paste without a scheme.
		if i := strings.IndexAny(t, "/?#"); i >= 0 {
			t = t[:i]
		}
		host = t
		if h, p, err := net.SplitHostPort(t); err == nil {
			host, port = h, p
		}
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	res := explainTarget{host: host, port: 443}
	if p, err := strconv.Atoi(port); err == nil && p >= 1 && p <= 65535 {
		res.port = p
	}
	if a, err := netip.ParseAddr(host); err == nil {
		res.addr, res.isIP = a.Unmap(), true
		res.host = res.addr.String()
	}
	return res
}

func explain(d model.Device, nodes []model.Node, global []model.Rule, ruleSets []model.UserRuleSet, target string) ExplainResult {
	res := explainRoute(d, nodes, global, ruleSets, target)
	// v0.7: which relay the chosen outbound goes through (or is).
	if id, ok := res.Outbound.RelayID(); ok {
		res.RelayID = id
	} else if id, ok := res.Outbound.NodeID(); ok {
		for _, n := range nodes {
			if n.ID == id && n.RelayID != nil {
				res.RelayID = *n.RelayID
				break
			}
		}
	}
	return res
}

func explainRoute(d model.Device, nodes []model.Node, global []model.Rule, ruleSets []model.UserRuleSet, target string) ExplainResult {
	t := parseTarget(target)
	res := ExplainResult{Host: t.host, Port: t.port, IsIP: t.isIP, RuleIndex: -1,
		Outbound: d.DefaultOutbound, Uncertain: []int{},
		Layer: model.LayerBuiltin, LayerIndex: -1, EffectiveIndex: -1, UncertainEffective: []int{}}
	if !d.Enabled {
		// A disabled device has no user in the compiled inbounds, so every
		// connection fails authentication before routing.
		res.Outbound = model.OutboundBlock
		res.Reason = disabledNote
		return res
	}
	if (t.isIP && t.addr.IsLoopback()) || t.host == "localhost" || strings.HasSuffix(t.host, ".localhost") {
		// Mirrors the self-reject rule the compiled config puts before every
		// device rule.
		res.Outbound = model.OutboundBlock
		res.Reason = loopbackNote
		return res
	}
	ev := &evaluator{t: t, sets: map[string]model.UserRuleSet{}}
	for _, rs := range ruleSets {
		ev.sets[rs.Name] = rs
	}
	// A gateway-only device identified by exactly one address: its source
	// IP is known, so source IP conditions are decidable.
	if !d.ProxyAccess() && len(d.SourceIPs) == 1 && len(d.SourceMACs) == 0 {
		if p, err := model.SourcePrefix(d.SourceIPs[0]); err == nil && p.IsSingleIP() {
			ev.src, ev.srcKnown = p.Addr(), true
		}
	}
	ipOnlySkipped := false
	unc := map[uncCat][]model.EffectiveRule{}
	for ei, er := range model.EffectiveRules(d, nodes, global) {
		r := er.Rule
		if !r.Enabled {
			continue
		}
		// Mirrors compile.go: the per-device sniff rule goes right before
		// the first rule using protocol / client (proxy inbound only).
		if d.ProxyAccess() && !ev.sniffOn && r.Match.UsesSniff() {
			ev.sniffOn = true
		}
		ev.sniffedName = false
		o := ev.rule(r.Match)
		if ev.sniffedName {
			unc[uncSniffedName] = append(unc[uncSniffedName], er)
		}
		if o.ipOnly {
			ipOnlySkipped = true
		}
		switch o.v {
		case triYes:
			res.Layer = er.Layer
			res.LayerIndex = er.Index
			res.EffectiveIndex = ei
			res.Note = r.Note
			res.Source = er.Source
			if er.Layer == model.LayerDevice {
				res.RuleIndex = er.Index
			}
			res.Outbound = r.Outbound
			why := o.why
			if why == "" {
				why = "条件成立"
			}
			switch er.Layer {
			case model.LayerNode:
				res.Reason = fmt.Sprintf("命中节点「%s」规则 #%d：%s", er.Source.NodeName, er.Index+1, why)
			case model.LayerGlobal:
				res.Reason = fmt.Sprintf("命中全局规则 #%d：%s", er.Index+1, why)
			case model.LayerExternal:
				res.Reason = fmt.Sprintf("命中外部订阅「%s」的规则 #%d：%s", er.Source.ExtSubName, er.Index+1, why)
			default:
				res.Reason = fmt.Sprintf("命中规则 #%d：%s", er.Index+1, why)
			}
			if ipOnlySkipped {
				res.Reason += ipOnlyNote
			}
			res.Reason += uncertainNote(unc)
			return res
		case triUnknown:
			res.UncertainEffective = append(res.UncertainEffective, ei)
			if er.Layer == model.LayerDevice {
				res.Uncertain = append(res.Uncertain, er.Index)
			}
			for _, c := range uncOrder {
				if o.cats&c != 0 {
					unc[c] = append(unc[c], er)
				}
			}
		}
	}
	res.Layer = model.LayerDefault
	res.Reason = "无规则命中，使用默认出口"
	if ipOnlySkipped {
		res.Reason += ipOnlyNote
	}
	res.Reason += uncertainNote(unc)
	return res
}

const (
	ipOnlyNote   = "（目标为域名，前面规则中的 IP 段 / GeoIP / 局域网地址条件不会匹配：服务端不做 DNS 解析）"
	loopbackNote = "目标为本机回环地址：出于安全，所有设备访问本机（localhost / 127.0.0.0/8 / ::1）一律拒绝"
	disabledNote = "设备已停用：编译配置中没有该用户，连接会在认证阶段被拒绝"
)

// layerPrefix names a rule layer for messages.
func layerPrefix(l model.RuleLayer) string {
	switch l {
	case model.LayerNode:
		return "节点规则"
	case model.LayerGlobal:
		return "全局规则"
	case model.LayerExternal:
		return "外部订阅规则"
	}
	return "设备规则"
}

// ruleNums names effective rules for messages, grouping runs of the same
// layer: "设备规则 #3、#4、全局规则 #1" (numbers are 1-based within the layer).
func ruleNums(list []model.EffectiveRule) string {
	var b strings.Builder
	for i, er := range list {
		if i > 0 {
			b.WriteString("、")
		}
		if i == 0 || list[i-1].Layer != er.Layer {
			b.WriteString(layerPrefix(er.Layer) + " ")
		}
		b.WriteString("#" + strconv.Itoa(er.Index+1))
	}
	return b.String()
}

// uncCat is why a rule could not be decided offline (bit set).
type uncCat uint8

const (
	uncGeo         uncCat = 1 << iota // geosite / geoip rule sets
	uncSniffDomain                    // domain condition on an IP target (sniffed Host / SNI)
	uncSource                         // source IP / port of the connection
	uncSniff                          // sniffed protocol / client
	uncRemoteSet                      // remote user rule set
	uncNoDNS                          // IP version of a domain target
	// Domain condition on a domain target after the device's sniff point:
	// matched against the sniffed SNI / Host. Only a note, the verdict
	// (sniffed name == requested name) is kept.
	uncSniffedName
)

var uncOrder = []uncCat{uncGeo, uncSniffDomain, uncSource, uncSniff, uncRemoteSet, uncNoDNS, uncSniffedName}

var uncText = map[uncCat]string{
	uncGeo:         "依赖 geosite/geoip，无法离线判断，按未命中处理",
	uncSniffDomain: "含域名条件：目标为 IP 时 sing-box 会嗅探 HTTP Host / TLS SNI，可能按嗅探到的域名命中，按未命中处理",
	uncSource:      "含来源条件：取决于是哪台设备/哪个端口发起的连接，按未命中处理",
	uncSniff:       "含流量类型/浏览器类型条件：需要看到实际流量才能判断，按未命中处理",
	uncRemoteSet:   "使用在线规则集：规则集内容在线下载，测试器无法展开，按未命中处理",
	uncNoDNS:       "含 IP 版本条件：目标为域名，服务端不做 DNS 解析，无法判断，按未命中处理",
	uncSniffedName: "前面有流量类型/浏览器类型规则，sing-box 自此对该设备开启嗅探，域名条件实际按 TLS SNI / HTTP Host 匹配（通常与请求域名一致）",
}

func uncertainNote(unc map[uncCat][]model.EffectiveRule) string {
	s := ""
	for _, c := range uncOrder {
		if list := unc[c]; len(list) > 0 {
			s += fmt.Sprintf("；%s %s", ruleNums(list), uncText[c])
		}
	}
	return s
}

// evaluator evaluates matches offline with sing-box semantics in Kleene
// three-valued logic (unknown when a condition cannot be decided here).
type evaluator struct {
	t        explainTarget
	sets     map[string]model.UserRuleSet
	src      netip.Addr
	srcKnown bool
	// sniffOn: the device's sniff point has been passed (domain conditions
	// match the sniffed name); sniffedName is set when the current rule has
	// a domain condition evaluated under it.
	sniffOn     bool
	sniffedName bool
}

type evalOut struct {
	v      tri
	why    string
	cats   uncCat
	ipOnly bool // IP-only destination conditions were ignored (domain target)
}

// rank orders tri values for Kleene AND (min) / OR (max): no < unknown < yes.
func rank(v tri) int {
	switch v {
	case triNo:
		return 0
	case triUnknown:
		return 1
	}
	return 2
}

func not(v tri) tri {
	switch v {
	case triYes:
		return triNo
	case triNo:
		return triYes
	}
	return triUnknown
}

// rule evaluates a rule's (root) match.
func (e *evaluator) rule(m model.RuleMatch) evalOut {
	if m.IsEmpty() {
		return evalOut{v: triNo}
	}
	return e.match(m)
}

func (e *evaluator) match(m model.RuleMatch) evalOut {
	var o evalOut
	if m.Logical != nil {
		o = e.logical(*m.Logical)
	} else {
		o = e.leaf(m)
	}
	if m.Invert {
		o.v = not(o.v)
		switch o.v {
		case triYes:
			o.why = "不满足取反的条件"
		case triNo:
			o.why = ""
		}
		o.ipOnly = false
	}
	if o.v != triUnknown {
		o.cats = 0
	}
	return o
}

func (e *evaluator) logical(lg model.LogicalMatch) evalOut {
	and := lg.Mode != model.LogicalOr
	out := evalOut{v: triYes}
	if !and {
		out.v = triNo
	}
	var whys []string
	for _, c := range lg.Rules {
		co := e.match(c)
		out.ipOnly = out.ipOnly || co.ipOnly
		if co.v == triUnknown {
			out.cats |= co.cats
		}
		if and {
			if rank(co.v) < rank(out.v) {
				out.v = co.v
			}
			if co.v == triYes && co.why != "" {
				whys = append(whys, co.why)
			}
		} else {
			if rank(co.v) > rank(out.v) {
				out.v = co.v
			}
			if co.v == triYes && len(whys) == 0 && co.why != "" {
				whys = append(whys, co.why)
			}
		}
	}
	if out.v == triYes {
		out.why = strings.Join(whys, "，")
		if len(lg.Rules) > 1 {
			if and {
				out.why = "同时满足（" + out.why + "）"
			} else {
				out.why = "满足其中一组（" + out.why + "）"
			}
		}
	}
	return out
}

// leaf mirrors a sing-box default rule:
// (destination OR-group) && (port OR-group) && (source IP OR-group) &&
// (source port OR-group) && every other condition.
func (e *evaluator) leaf(m model.RuleMatch) evalOut {
	t := e.t
	var parts []string
	var cats uncCat
	ipOnly := false
	result := triYes
	and := func(v tri, why string, c uncCat) {
		if rank(v) < rank(result) {
			result = v
		}
		if v == triUnknown {
			cats |= c
		}
		if v == triYes && why != "" {
			parts = append(parts, why)
		}
	}

	// Destination.
	hasDest := len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+
		len(m.Geosite)+len(m.GeoIP)+len(m.IPCIDR) > 0 || m.IPIsPrivate
	if hasDest {
		dest, destWhy, c := triNo, "", uncCat(0)
		if t.isIP {
			for _, cidr := range m.IPCIDR {
				if p, ok := parseCIDR(cidr); ok && p.Contains(t.addr) {
					dest, destWhy = triYes, fmt.Sprintf("IP 段 %q", cidr)
					break
				}
			}
			if dest != triYes && m.IPIsPrivate && isPrivateAddr(t.addr) {
				dest, destWhy = triYes, "目标是局域网/内网地址"
			}
			if dest != triYes && len(m.GeoIP) > 0 {
				dest, c = triUnknown, uncGeo
			}
			if dest == triNo && len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+
				len(m.DomainRegex)+len(m.Geosite) > 0 {
				dest, c = triUnknown, uncSniffDomain
			}
		} else {
			if e.sniffOn && len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+len(m.Geosite) > 0 {
				e.sniffedName = true
			}
			if w := matchDomain(m, t.host); w != "" {
				dest, destWhy = triYes, w
			} else {
				if len(m.Geosite) > 0 {
					dest, c = triUnknown, uncGeo
				}
				if len(m.IPCIDR)+len(m.GeoIP) > 0 || m.IPIsPrivate {
					ipOnly = true
				}
			}
		}
		and(dest, destWhy, c)
	}
	// Ports.
	if len(m.Port)+len(m.PortRange) > 0 {
		v, why := matchPort(m.Port, m.PortRange, t.port, "端口")
		and(v, why, 0)
	}
	// Source IP.
	if len(m.SourceIPCIDR) > 0 || m.SourceIPIsPrivate {
		v, why := triUnknown, ""
		if e.srcKnown {
			v = triNo
			for _, cidr := range m.SourceIPCIDR {
				if p, ok := parseCIDR(cidr); ok && p.Contains(e.src) {
					v, why = triYes, fmt.Sprintf("来源 IP 段 %q", cidr)
					break
				}
			}
			if v != triYes && m.SourceIPIsPrivate && isPrivateAddr(e.src) {
				v, why = triYes, "来源是局域网设备"
			}
		}
		and(v, why, uncSource)
	}
	// Source port: never known offline.
	if len(m.SourcePort)+len(m.SourcePortRange) > 0 {
		and(triUnknown, "", uncSource)
	}
	// Network (connection is assumed tcp).
	if m.Network != "" {
		v := triNo
		if m.Network == "tcp" {
			v = triYes
		}
		and(v, "网络 "+m.Network, 0)
	}
	if m.IPVersion != 0 {
		v, why := triUnknown, ""
		if t.isIP {
			v = triNo
			if (m.IPVersion == 6) == t.addr.Is6() {
				v, why = triYes, fmt.Sprintf("IPv%d", m.IPVersion)
			}
		}
		and(v, why, uncNoDNS)
	}
	if len(m.Protocol)+len(m.Client) > 0 {
		and(triUnknown, "", uncSniff)
	}
	if len(m.RuleSet) > 0 {
		v, why, c := e.ruleSets(m.RuleSet)
		and(v, why, c)
	}
	out := evalOut{v: result, cats: cats, ipOnly: ipOnly && result == triNo}
	if result == triYes {
		out.why = strings.Join(parts, "，")
	}
	return out
}

// ruleSets evaluates rule_set (OR over the named sets): inline sets are
// expanded (OR over their headless rules), remote ones are unknown.
func (e *evaluator) ruleSets(names []string) (tri, string, uncCat) {
	v := triNo
	var cats uncCat
	for _, n := range names {
		rs, ok := e.sets[n]
		if !ok {
			continue
		}
		label := rs.Label
		if label == "" {
			label = rs.Name
		}
		if rs.Kind != model.RuleSetInline {
			if rank(triUnknown) > rank(v) {
				v = triUnknown
			}
			cats |= uncRemoteSet
			continue
		}
		for _, r := range rs.Rules {
			o := e.rule(r)
			switch o.v {
			case triYes:
				why := fmt.Sprintf("规则集「%s」", label)
				if o.why != "" {
					why += "：" + o.why
				}
				return triYes, why, 0
			case triUnknown:
				v = triUnknown
				cats |= o.cats
			}
		}
	}
	return v, "", cats
}

func matchPort(ports []int, ranges []string, port int, label string) (tri, string) {
	for _, p := range ports {
		if p == port {
			return triYes, fmt.Sprintf("%s %d", label, p)
		}
	}
	for _, pr := range ranges {
		if lo, hi, ok := parsePortRange(pr); ok && port >= lo && port <= hi {
			return triYes, fmt.Sprintf("%s范围 %q", label, pr)
		}
	}
	return triNo, ""
}

// isPrivateAddr mirrors sing-box ip_is_private (!N.IsPublicAddr).
func isPrivateAddr(a netip.Addr) bool {
	return a.IsPrivate() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() ||
		a.IsInterfaceLocalMulticast() || a.IsUnspecified()
}

func matchDomain(m model.RuleMatch, host string) string {
	for _, d := range m.Domain {
		if strings.ToLower(d) == host {
			return fmt.Sprintf("域名 %q", d)
		}
	}
	for _, s := range m.DomainSuffix {
		ls := strings.ToLower(s)
		if strings.HasPrefix(ls, ".") {
			if strings.HasSuffix(host, ls) {
				return fmt.Sprintf("域名后缀 %q", s)
			}
		} else if host == ls || strings.HasSuffix(host, "."+ls) {
			return fmt.Sprintf("域名后缀 %q", s)
		}
	}
	for _, k := range m.DomainKeyword {
		if k != "" && strings.Contains(host, strings.ToLower(k)) {
			return fmt.Sprintf("域名关键字 %q", k)
		}
	}
	for _, r := range m.DomainRegex {
		if re, err := regexp.Compile(r); err == nil && re.MatchString(host) {
			return fmt.Sprintf("域名正则 %q", r)
		}
	}
	return ""
}
