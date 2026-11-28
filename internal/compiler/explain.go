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

func explain(d model.Device, target string) ExplainResult {
	t := parseTarget(target)
	res := ExplainResult{Host: t.host, Port: t.port, IsIP: t.isIP, RuleIndex: -1,
		Outbound: d.DefaultOutbound, Uncertain: []int{}}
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
	var geoUnc, sniffUnc []int
	for i, r := range d.Rules {
		if !r.Enabled {
			continue
		}
		outcome, why, ipOnly, sniff := evalRule(r.Match, t)
		if ipOnly {
			ipOnlySkipped = true
		}
		switch outcome {
		case triYes:
			res.RuleIndex = i
			res.Outbound = r.Outbound
			res.Reason = fmt.Sprintf("命中规则 #%d：%s", i+1, why)
			if ipOnlySkipped {
				res.Reason += ipOnlyNote
			}
			res.Reason += uncertainNote(geoUnc, sniffUnc)
			return res
		case triUnknown:
			res.Uncertain = append(res.Uncertain, i)
			if sniff {
				sniffUnc = append(sniffUnc, i)
			} else {
				geoUnc = append(geoUnc, i)
			}
		}
	}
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

func ruleNums(idx []int) string {
	nums := make([]string, len(idx))
	for i, n := range idx {
		nums[i] = "#" + strconv.Itoa(n+1)
	}
	return strings.Join(nums, "、")
}

func uncertainNote(geo, sniff []int) string {
	s := ""
	if len(geo) > 0 {
		s += fmt.Sprintf("；规则 %s 依赖 geosite/geoip，无法离线判断，按未命中处理", ruleNums(geo))
	}
	if len(sniff) > 0 {
		s += fmt.Sprintf("；规则 %s 含域名条件：目标为 IP 时 sing-box 会嗅探 HTTP Host / TLS SNI，可能按嗅探到的域名命中，按未命中处理", ruleNums(sniff))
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
