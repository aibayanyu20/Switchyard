// Package dnsspec parses the DNS server addresses users type into settings
// ("223.5.5.5", "tls://1.1.1.1", "https://dns.google/dns-query", …) into
// the parts of a sing-box (1.12+) DNS server.
package dnsspec

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Server is one parsed DNS server address.
type Server struct {
	Type string // udp | tcp | tls | quic | https | h3
	Host string // IP or hostname
	Port int    // 0 = the protocol's default
	Path string // https / h3 only; "" = /dns-query
}

// IsName reports whether Host is a hostname (it then needs a bootstrap
// resolver: sing-box domain_resolver).
func (s Server) IsName() bool { return net.ParseIP(s.Host) == nil }

// Parse parses spec. bare is the type of an address without "://" (e.g.
// "udp"); schemes are the accepted URL schemes and hint is appended to the
// unsupported-scheme error, e.g. "支持 udp/tcp/tls/quic/https/h3".
func Parse(spec, bare string, schemes []string, hint string) (Server, error) {
	spec = strings.TrimSpace(spec)
	var srv Server
	var host, port string
	if !strings.Contains(spec, "://") {
		srv.Type = bare
		host, port = SplitHostPortLoose(spec)
	} else {
		u, err := url.Parse(spec)
		if err != nil {
			return srv, err
		}
		ok := false
		for _, s := range schemes {
			if u.Scheme == s {
				ok = true
			}
		}
		if !ok {
			return srv, fmt.Errorf("不支持的协议 %q（%s）", u.Scheme, hint)
		}
		srv.Type = u.Scheme
		host, port = u.Hostname(), u.Port()
		if u.Scheme == "https" || u.Scheme == "h3" {
			if u.Path != "" && u.Path != "/dns-query" {
				srv.Path = u.Path
			}
		} else if u.Path != "" && u.Path != "/" {
			return srv, fmt.Errorf("%s 地址不能带路径", u.Scheme)
		}
	}
	if host == "" {
		return srv, fmt.Errorf("缺少主机")
	}
	srv.Host = host
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return srv, fmt.Errorf("端口 %q 无效", port)
		}
		srv.Port = p
	}
	if srv.IsName() && !ValidHostname(host) {
		return srv, fmt.Errorf("主机 %q 无效", host)
	}
	return srv, nil
}

// SplitHostPortLoose splits "host:port" / "[v6]:port", or returns s (without
// brackets) as the host.
func SplitHostPortLoose(s string) (host, port string) {
	if h, p, err := net.SplitHostPort(s); err == nil {
		return h, p
	}
	return strings.Trim(s, "[]"), ""
}

// ValidHostname reports whether h is a plain DNS name (letters, digits, '-').
func ValidHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
