package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Real client IP behind a reverse proxy (v0.10.2).
//
// The subscription limiter and fetch log key on the client IP. Behind nginx
// every request comes from the proxy's address, so all clients would share
// one bucket. Settings.TrustedProxies lists the proxies whose
// X-Forwarded-For is believed on the subscription listener; for anybody else
// the header is ignored (it could be forged). The panel listener never
// believes forwarded headers (see peerIP).

const (
	maxTrustedProxies = 32
	// trustedProxyTTL bounds how long a settings change made outside
	// PUT /api/settings (e.g. a restore) takes to reach clientIP.
	trustedProxyTTL = 5 * time.Second
	// maxForwardedHops caps the X-Forwarded-For entries examined.
	maxForwardedHops = 32
)

// parseTrustedProxy parses one Settings.TrustedProxies entry: an IP or a
// CIDR prefix, normalised (IPv4-mapped IPv6 unmapped, host bits masked).
func parseTrustedProxy(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		a := p.Addr()
		if a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("zone not allowed")
		}
		bits := p.Bits()
		if a.Is4In6() {
			if bits < 96 {
				return netip.Prefix{}, fmt.Errorf("invalid prefix")
			}
			a, bits = a.Unmap(), bits-96
		}
		return netip.PrefixFrom(a, bits).Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if a.Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("zone not allowed")
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// validateTrustedProxies returns the problems of a Settings.TrustedProxies
// list (nil = valid).
func validateTrustedProxies(list []string) []string {
	var p []string
	if len(list) > maxTrustedProxies {
		p = append(p, fmt.Sprintf("设置: 可信反向代理最多 %d 个", maxTrustedProxies))
	}
	for _, s := range list {
		pf, err := parseTrustedProxy(s)
		if err != nil || len(s) > 64 {
			p = append(p, fmt.Sprintf("设置: 可信反向代理 %q 不是有效的 IP 或网段（例如 127.0.0.1、192.168.1.0/24）", trimForMsg(s)))
			continue
		}
		if pf.Bits() == 0 {
			p = append(p, fmt.Sprintf("设置: 可信反向代理不能是 %s（相当于相信所有人，谁都能伪造来源 IP）", trimForMsg(s)))
		}
	}
	return p
}

func trimForMsg(s string) string {
	if len(s) > 64 {
		return s[:64] + "…"
	}
	return s
}

// normTrustedProxies trims entries and drops empty ones and duplicates.
func normTrustedProxies(list []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// trustedProxySet is a parsed Settings.TrustedProxies list.
type trustedProxySet []netip.Prefix

func newTrustedProxySet(list []string) trustedProxySet {
	var set trustedProxySet
	for _, s := range list {
		if p, err := parseTrustedProxy(s); err == nil && p.Bits() > 0 {
			set = append(set, p)
		}
	}
	return set
}

func (t trustedProxySet) contains(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range t {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// trustedProxyCache caches the parsed set for trustedProxyTTL.
type trustedProxyCache struct {
	mu      sync.Mutex
	set     trustedProxySet
	fetched time.Time
	valid   bool
}

// trustedProxies returns the current trusted proxy set. A failed settings
// read keeps the previous set (empty before the first success).
func (s *Server) trustedProxies(ctx context.Context) trustedProxySet {
	c := &s.tp
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.now()
	if c.valid {
		if age := now.Sub(c.fetched); age >= 0 && age < trustedProxyTTL {
			return c.set
		}
	}
	if s.st == nil {
		return c.set
	}
	st, err := s.st.GetSettings(context.WithoutCancel(ctx))
	if err != nil {
		s.log.Warn("trusted proxies: read settings", "err", err)
		c.fetched, c.valid = now, true // retry after the TTL, not on every request
		return c.set
	}
	c.set, c.fetched, c.valid = newTrustedProxySet(st.TrustedProxies), now, true
	return c.set
}

// setTrustedProxies installs list immediately (after a settings save).
func (s *Server) setTrustedProxies(list []string) {
	c := &s.tp
	c.mu.Lock()
	c.set, c.fetched, c.valid = newTrustedProxySet(list), s.now(), true
	c.mu.Unlock()
}

// remoteAddr returns the IP of the TCP peer (r.RemoteAddr).
func remoteAddr(r *http.Request) (netip.Addr, string) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, host
	}
	return a.Unmap().WithZone(""), host
}

// peerIP is the client IP on the panel listener: always the TCP peer.
// Forwarded headers are never believed there — a panel exposed through a
// plain TCP tunnel (frp tcp, ssh -L …) arrives from 127.0.0.1 too, and
// trusting loopback would let anyone pick a fresh IP per login attempt.
func peerIP(r *http.Request) string {
	a, raw := remoteAddr(r)
	if !a.IsValid() {
		return raw
	}
	return a.String()
}

// parseForwardedIP parses one X-Forwarded-For entry. Accepts "1.2.3.4",
// "1.2.3.4:5678", "2001:db8::1", "[2001:db8::1]:5678".
func parseForwardedIP(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return a.Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil && ap.Addr().Zone() == "" {
		return ap.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}

// subClientIP returns the client IP on the subscription listener. The TCP
// peer is the client unless it is a trusted proxy (Settings.TrustedProxies);
// then X-Forwarded-For is walked from the right (the entry the nearest proxy
// appended) past further trusted proxies, and the first untrusted address is
// the client. Only X-Forwarded-For is read (never X-Real-IP): a proxy that
// sets just X-Real-IP passes the client's own X-Forwarded-For through, and
// falling back between headers would let the client choose. At most
// maxForwardedHops entries are examined, without splitting the whole header.
// A malformed entry stops the walk at the last genuine address.
func (s *Server) subClientIP(r *http.Request) string {
	peer, raw := remoteAddr(r)
	if !peer.IsValid() {
		return raw
	}
	trusted := s.trustedProxies(r.Context())
	if len(trusted) == 0 || !trusted.contains(peer) {
		s.warnUntrustedForwarder(r, peer)
		return peer.String()
	}
	vals := r.Header.Values("X-Forwarded-For")
	client, n := peer, 0
	for i := len(vals) - 1; i >= 0; i-- {
		v := vals[i]
		for {
			if n >= maxForwardedHops {
				return client.String()
			}
			n++
			hop := v
			j := strings.LastIndexByte(v, ',')
			if j >= 0 {
				hop, v = v[j+1:], v[:j]
			}
			if strings.TrimSpace(hop) != "" {
				a, ok := parseForwardedIP(hop)
				if !ok {
					return client.String()
				}
				client = a
				if !trusted.contains(a) {
					return client.String()
				}
			}
			if j < 0 {
				break
			}
		}
	}
	return client.String()
}

// forwarderWarned: the untrusted forwarders warnUntrustedForwarder has
// reported (at most forwarderWarnMax, each once per process).
var (
	forwarderWarned sync.Map // netip.Addr → struct{}
	forwarderWarnN  atomic.Int32
)

const forwarderWarnMax = 16

// warnUntrustedForwarder logs, once per address, a subscription request
// from a proxy on this network (or this machine) that is not in 可信反向代理
// but says whom it forwards for: then every client counts as that proxy (one
// rate-limit bucket for all, its address in 拉取记录).
func (s *Server) warnUntrustedForwarder(r *http.Request, peer netip.Addr) {
	if s.log == nil || r.Header.Get("X-Forwarded-For") == "" || !(peer.IsPrivate() || peer.IsLoopback()) {
		return
	}
	if _, seen := forwarderWarned.Load(peer); seen || forwarderWarnN.Load() >= forwarderWarnMax {
		return
	}
	if _, seen := forwarderWarned.LoadOrStore(peer, struct{}{}); seen {
		return
	}
	forwarderWarnN.Add(1)
	s.log.Warn("subscription: request forwarded by a proxy that is not trusted; every client behind it shares its address and rate limit — add it under 设置 → 高级 → 可信反向代理 if it is yours",
		"proxy", peer.String())
}
