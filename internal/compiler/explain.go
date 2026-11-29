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

func explain(d model.Device, nodes []model.Node, global []model.Rule, target string) ExplainResult {
	res := explainRoute(d, nodes, global, target)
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

func explainRoute(d model.Device, nodes []model.Node, global []model.Rule, target string) ExplainResult {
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
	ipOnlySkipped := false
	var geoUnc, sniffUnc []model.EffectiveRule
	for ei, er := range model.EffectiveRules(d, nodes, global) {
		r := er.Rule
		if !r.Enabled {
			continue
		}
		outcome, why, ipOnly, sniff := evalRule(r.Match, t)
		if ipOnly {
			ipOnlySkipped = true
		}
		switch outcome {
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
			switch er.Layer {
			case model.LayerNode:
				res.Reason = fmt.Sprintf("命中节点「%s」规则 #%d：%s", er.Source.NodeName, er.Index+1, why)
			case model.LayerGlobal:
				res.Reason = fmt.Sprintf("命中全局规则 #%d：%s", er.Index+1, why)
			default:
				res.Reason = fmt.Sprintf("命中规则 #%d：%s", er.Index+1, why)
			}
			if ipOnlySkipped {
				res.Reason += ipOnlyNote
			}
			res.Reason += uncertainNote(geoUnc, sniffUnc)
			return res
		case triUnknown:
			res.UncertainEffective = append(res.UncertainEffective, ei)
			if er.Layer == model.LayerDevice {
				res.Uncertain = append(res.Uncertain, er.Index)
			}
			if sniff {
				sniffUnc = append(sniffUnc, er)
			} else {
				geoUnc = append(geoUnc, er)
			}
		}
	}
	res.Layer = model.LayerDefault
	res.Reason = "无规则命中，使用默认出口"
	if ipOnlySkipped {
		res.Reason += ipOnlyNote
	}
	res.Reason += uncertainNote(geoUnc, sniffUnc)
	return res
}

const (
	ipOnlyNote   = "（目标为域名，前面规则中的 IP 段 / GeoIP 条件不会匹配：服务端不做 DNS 解析）"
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

func uncertainNote(geo, sniff []model.EffectiveRule) string {
	s := ""
	if len(geo) > 0 {
		s += fmt.Sprintf("；%s 依赖 geosite/geoip，无法离线判断，按未命中处理", ruleNums(geo))
	}
	if len(sniff) > 0 {
		s += fmt.Sprintf("；%s 含域名条件：目标为 IP 时 sing-box 会嗅探 HTTP Host / TLS SNI，可能按嗅探到的域名命中，按未命中处理", ruleNums(sniff))
	}
	return s
}

// evalRule mirrors sing-box default-rule semantics. ipOnly reports that the
// rule had IP-only destination matchers (ip_cidr / geoip) that were ignored
// because the target is a domain. sniff reports that an unknown outcome is
// due to domain/geosite matchers that may match a sniffed Host/SNI on an IP
// target (the compiled config sniffs before routing).
func evalRule(m model.RuleMatch, t explainTarget) (outcome tri, why string, ipOnly, sniff bool) {
	if m.IsEmpty() {
		return triNo, "", false, false
	}
	// Network (connection is assumed tcp).
	if m.Network != "" && m.Network != "tcp" {
		return triNo, "", false, false
	}
	// Ports.
	portWhy := ""
	if len(m.Port)+len(m.PortRange) > 0 {
		for _, p := range m.Port {
			if p == t.port {
				portWhy = fmt.Sprintf("端口 %d", p)
				break
			}
		}
		if portWhy == "" {
			for _, pr := range m.PortRange {
				if lo, hi, ok := parsePortRange(pr); ok && t.port >= lo && t.port <= hi {
					portWhy = fmt.Sprintf("端口范围 %q", pr)
					break
				}
			}
		}
		if portWhy == "" {
			return triNo, "", false, false
		}
	}
	// Destination.
	hasDest := len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+len(m.DomainRegex)+
		len(m.Geosite)+len(m.GeoIP)+len(m.IPCIDR) > 0
	destWhy := ""
	dest := triYes
	if hasDest {
		dest = triNo
		if t.isIP {
			for _, c := range m.IPCIDR {
				if p, ok := parseCIDR(c); ok && p.Contains(t.addr) {
					dest, destWhy = triYes, fmt.Sprintf("IP 段 %q", c)
					break
				}
			}
			if dest != triYes && len(m.GeoIP) > 0 {
				dest = triUnknown
			}
			if dest == triNo && len(m.Domain)+len(m.DomainSuffix)+len(m.DomainKeyword)+
				len(m.DomainRegex)+len(m.Geosite) > 0 {
				dest, sniff = triUnknown, true
			}
		} else {
			destWhy = matchDomain(m, t.host)
			if destWhy != "" {
				dest = triYes
			} else {
				if len(m.Geosite) > 0 {
					dest = triUnknown
				}
				if len(m.IPCIDR)+len(m.GeoIP) > 0 {
					ipOnly = true
				}
			}
		}
	}
	switch dest {
	case triNo:
		return triNo, "", ipOnly, false
	case triUnknown:
		return triUnknown, "", false, sniff
	}
	parts := []string{}
	if destWhy != "" {
		parts = append(parts, destWhy)
	}
	if portWhy != "" {
		parts = append(parts, portWhy)
	}
	if m.Network != "" {
		parts = append(parts, "网络 "+m.Network)
	}
	return triYes, strings.Join(parts, "，"), false, false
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
