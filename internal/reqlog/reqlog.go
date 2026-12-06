// Package reqlog reads the log stream of sing-box's Clash API (GET
// /logs?level=debug) and turns it into the requests worth a look (待处理请求):
// the ones no rule matched, the ones a site rule blocked and the ones that
// could not be connected.
//
// sing-box formats these lines anyway while the Clash API is on (its log level
// only filters the console), so reading them changes nothing in its config.
// The stream drops lines for a slow reader: every line may be missing.
package reqlog

import (
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Kind is why a request is listed.
type Kind string

const (
	// Unmatched: only the source's fallback rule matched (Outbound "block":
	// the default itself is to block).
	Unmatched Kind = "unmatched"
	// Blocked: a rule about sites rejected it.
	Blocked Kind = "blocked"
	// Failed: routed, but the connection or the DNS query failed here.
	Failed Kind = "failed"
	// Routed (请求日志, v0.32) is only handed to Parser.OnRequest: the request
	// was routed to Outbound. It is never one of the 待处理请求 kinds.
	Routed Kind = "routed"
)

// Valid reports whether k is one of the 待处理请求 kinds (Routed is not).
func (k Kind) Valid() bool { return k == Unmatched || k == Blocked || k == Failed }

// Event is one request. User, RuleNet or RuleMAC is the source the matched rule
// is for (they decide who made it); a DNS failure only has Source.
type Event struct {
	Kind    Kind
	User    string       // auth_user of the matched rule
	RuleNet netip.Prefix // first source_ip_cidr of the rule's scope
	RuleMAC string       // first source_mac_address of the rule's scope
	Source  netip.Addr   // the client, where the log names it

	Host     string     // lower-case name; "" = only IP is known
	IP       netip.Addr // destination address, if known
	Port     int
	Network  string // tcp | udp
	Outbound string // outbound tag; "block" for a reject
	Rule     string // the rule as sing-box prints it ("" for DNS)
	Error    string // Failed
	Fallback bool   // Rule is the source's fallback rule: nothing about the site

	// InboundUser is the proxy user sing-box names on the inbound line
	// ("[dev-01] inbound connection to …"), whatever rule matched; Inbound
	// is the inbound's type ("mixed", "tun", …; "" = not logged). 请求日志
	// (v0.32) attributes by them; 待处理请求 goes by the rule only.
	InboundUser string
	Inbound     string
}

const (
	maxConns = 4096
	connTTL  = 3 * time.Minute // long enough for a dial to time out
)

type conn struct {
	at       time.Time
	user     string // proxy user of the inbound line
	inbound  string // inbound type
	source   netip.Addr
	ip       netip.Addr
	host     string
	port     int
	network  string
	rule     string
	outbound string
	dns      bool
}

// Parser keeps the state of the connections the stream talks about. It is not
// safe for concurrent use.
type Parser struct {
	conns map[string]*conn
	// OnRequest (请求日志, v0.32), when set, is called from Feed with every
	// request the stream decides, whoever made it and wherever it goes: Kind
	// Routed (a route rule picked Outbound), Blocked (any reject, also by a
	// port / protocol rule or the source's fallback; Fallback tells) or Failed
	// (the connection could not be opened; the DNS queries of clients and
	// connections the client gave up on are left out). A failed request is
	// handed over twice: when it was routed and when it failed. Feed's own
	// result (待处理请求) does not change with it.
	OnRequest func(Event)
}

// NewParser returns an empty Parser (one per stream).
func NewParser() *Parser { return &Parser{conns: map[string]*conn{}} }

var (
	reLine     = regexp.MustCompile(`^\[(\d+) [^\]]*\] (.*)$`)
	reMatch    = regexp.MustCompile(`^router: (pre-)?match\[\d+\] (.*)$`)
	reUser     = regexp.MustCompile(`^\[([^\]]*)\] `)
	reRoute    = regexp.MustCompile(`^route\(([^),]+)`)
	reScope    = regexp.MustCompile(`(?:^|\s)(auth_user|source_ip_cidr|source_mac_address)=(\[[^\]]*\]|\S+)`)
	reFallback = regexp.MustCompile(`^(?:(?:inbound|auth_user|source_ip_cidr|source_mac_address)=(?:\[[^\]]*\]|\S+)\s*)+$`)
	reSite     = regexp.MustCompile(`(?:^|[\s(!])(?:domain|domain_suffix|domain_keyword|domain_regex|ip_cidr|rule_set)=`)
	reNoSite   = regexp.MustCompile(`(?:^|[\s(!])(?:protocol|network|client|port|port_range)=`)
	reOpen     = regexp.MustCompile(`^connection: open (?:packet )?connection to (.*?)(?: using outbound/\S+\[[^\]]*\])?: (.*)$`)
	reDNSFail  = regexp.MustCompile(`^dns: exchange failed for (\S+?)\.? IN (A|AAAA|HTTPS): (.*)$`)
)

// Feed reads one log payload received at now.
func (p *Parser) Feed(now time.Time, payload string) (Event, bool) {
	m := reLine.FindStringSubmatch(payload)
	if m == nil {
		return Event{}, false
	}
	id, msg := m[1], m[2]
	switch {
	case strings.HasPrefix(msg, "inbound/"):
		in, rest, ok := strings.Cut(msg, ": ")
		if !ok {
			return Event{}, false
		}
		c := p.conn(now, id)
		if typ, _, ok := strings.Cut(strings.TrimPrefix(in, "inbound/"), "["); ok && len(typ) <= 32 {
			c.inbound = typ
		}
		if u := reUser.FindStringSubmatch(rest); u != nil {
			if len(u[1]) <= 64 {
				c.user = u[1]
			}
			rest = rest[len(u[0]):]
		}
		if strings.HasPrefix(rest, "inbound DNS ") {
			c.dns = true
		}
		network := "tcp"
		if strings.Contains(rest, "packet") {
			network = "udp"
		}
		if _, a, ok := strings.Cut(rest, " from "); ok {
			if host, _ := splitAddr(a); host != "" {
				c.source = parseIP(host)
			}
		} else if _, a, ok := strings.Cut(rest, " to "); ok {
			c.network = network
			host, port := splitAddr(a)
			c.port = port
			if ip := parseIP(host); ip.IsValid() {
				c.ip = ip
			} else {
				c.host = cleanHost(host)
			}
		}
	case strings.HasPrefix(msg, "router: "):
		return p.router(now, id, msg)
	case strings.HasPrefix(msg, "connection: open "):
		x := reOpen.FindStringSubmatch(msg)
		c := p.conns[id]
		if x == nil || c == nil || c.dns || canceled(x[2]) {
			return Event{}, false
		}
		delete(p.conns, id)
		e := c.event(Failed)
		e.Error = x[2]
		p.request(e)
		return e, e.usable()
	case strings.HasPrefix(msg, "dns: exchange failed for "):
		x := reDNSFail.FindStringSubmatch(msg)
		c := p.conns[id]
		// only a client's own query: a lookup for an outbound is reported by
		// the connection that needed it
		if x == nil || c == nil || !c.dns || canceled(x[3]) {
			return Event{}, false
		}
		e := Event{Kind: Failed, Source: c.source, Host: cleanHost(x[1]), Network: "udp", Error: "dns: " + x[3]}
		return e, e.usable()
	}
	return Event{}, false
}

func (p *Parser) router(now time.Time, id, msg string) (Event, bool) {
	if _, d, ok := strings.Cut(msg, "domain: "); ok && (strings.HasPrefix(msg, "router: sniffed ") || strings.HasPrefix(msg, "router: found ")) {
		d, _, _ = strings.Cut(d, ",")
		if h := cleanHost(d); h != "" {
			p.conn(now, id).host = h
		}
		return Event{}, false
	}
	if strings.HasPrefix(msg, "router: pre-match: forward ") {
		// a flow forwarded without a connection: the rule was printed before
		c := p.conns[id]
		if c == nil || c.rule == "" {
			return Event{}, false
		}
		if _, a, ok := strings.Cut(msg, " connection from "); ok {
			from, to, _ := strings.Cut(a, " to ")
			c.source = parseIP(from)
			to, _, _ = strings.Cut(to, " via ")
			if ip := parseIP(to); ip.IsValid() {
				c.ip = ip
			}
		}
		if strings.Contains(msg, " icmp ") {
			return Event{}, false
		}
		c.network = "udp"
		return p.routed(id, c)
	}
	m := reMatch.FindStringSubmatch(msg)
	if m == nil {
		return Event{}, false
	}
	i := strings.LastIndex(m[2], "=> ")
	if i < 0 {
		return Event{}, false
	}
	rule, action := strings.TrimSpace(m[2][:i]), m[2][i+3:]
	pre := m[1] != ""
	switch {
	case action == "hijack-dns":
		p.conn(now, id).dns = true
		return Event{}, false
	case action == "reject" || strings.HasPrefix(action, "reject("):
		c := p.conn(now, id)
		if pre && c.network == "" {
			c.network = "udp" // TCP is never decided before the connection
		}
		c.rule, c.outbound = rule, "block"
		delete(p.conns, id)
		e := c.event(Blocked)
		if !c.dns {
			p.request(e)
		}
		if fallback(rule) {
			e.Kind = Unmatched
		} else if !siteRule(rule) {
			return Event{}, false
		}
		return e, !c.dns && e.usable()
	}
	r := reRoute.FindStringSubmatch(action)
	if r == nil {
		return Event{}, false // sniff, resolve, …
	}
	c := p.conn(now, id)
	c.rule, c.outbound = rule, r[1]
	if pre {
		return Event{}, false // decided again for the connection, or "forward" follows
	}
	return p.routed(id, c)
}

// routed is called once the final rule of a connection is known. The
// connection is kept: it may still fail.
func (p *Parser) routed(_ string, c *conn) (Event, bool) {
	if !c.dns && p.OnRequest != nil {
		p.request(c.event(Routed))
	}
	if c.dns || !fallback(c.rule) {
		return Event{}, false
	}
	e := c.event(Unmatched)
	return e, e.usable()
}

// request hands e to OnRequest when it names a destination.
func (p *Parser) request(e Event) {
	if p.OnRequest != nil && (e.Host != "" || e.IP.IsValid()) {
		p.OnRequest(e)
	}
}

func (p *Parser) conn(now time.Time, id string) *conn {
	if c := p.conns[id]; c != nil {
		return c
	}
	if len(p.conns) >= maxConns {
		p.evict(now)
	}
	c := &conn{at: now}
	p.conns[id] = c
	return c
}

// evict drops what is too old, and everything when that is not enough (a
// failure of one of them is then not reported).
func (p *Parser) evict(now time.Time) {
	for id, c := range p.conns {
		if now.Sub(c.at) > connTTL {
			delete(p.conns, id)
		}
	}
	if len(p.conns) >= maxConns*3/4 {
		clear(p.conns)
	}
}

func (c *conn) event(k Kind) Event {
	e := Event{Kind: k, Fallback: fallback(c.rule), Source: c.source, Host: c.host, IP: c.ip, Port: c.port, Network: c.network,
		Outbound: c.outbound, Rule: c.rule, InboundUser: c.user, Inbound: c.inbound}
	scope, _, _ := strings.Cut(c.rule, " && ")
	for _, m := range reScope.FindAllStringSubmatch(scope, -1) {
		v, _, _ := strings.Cut(strings.Trim(m[2], "[]"), " ")
		v = strings.TrimSuffix(v, "...")
		switch m[1] {
		case "auth_user":
			e.User = v
		case "source_mac_address":
			e.RuleMAC = v
		case "source_ip_cidr":
			if pfx, err := netip.ParsePrefix(v); err == nil {
				e.RuleNet = pfx.Masked()
			}
		}
	}
	return e
}

// usable: somebody asked for something outside the local network.
func (e Event) usable() bool {
	if e.User == "" && e.RuleMAC == "" && !e.RuleNet.IsValid() && !e.Source.IsValid() {
		return false
	}
	if e.Host == "" {
		return e.IP.IsValid() && public(e.IP)
	}
	if e.IP.IsValid() && !public(e.IP) && !fakeIP.Contains(e.IP) {
		return false
	}
	return !localName(e.Host)
}

var fakeIP = netip.MustParsePrefix("198.18.0.0/15")

func public(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !fakeIP.Contains(a) && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func localName(h string) bool {
	if !strings.Contains(h, ".") {
		return true
	}
	for _, s := range []string{".local", ".lan", ".localhost", ".arpa", ".home", ".internal", ".localdomain", ".invalid", ".test"} {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}

// fallback: the rule only says who, nothing about the destination.
func fallback(rule string) bool { return reFallback.MatchString(rule) }

// siteRule: the rule is about sites. Rules that also look at the port or the
// protocol (禁止发邮件端口, 拦截 QUIC) are left out: those requests are tried
// again in another way, or are not about a site at all.
func siteRule(rule string) bool { return reSite.MatchString(rule) && !reNoSite.MatchString(rule) }

func canceled(err string) bool {
	return strings.Contains(err, "context canceled") || strings.Contains(err, "operation was canceled") || strings.Contains(err, "use of closed network connection")
}

func splitAddr(s string) (string, int) {
	s = strings.TrimSpace(s)
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return s, 0
	}
	n, _ := strconv.Atoi(p)
	return h, n
}

func parseIP(s string) netip.Addr {
	a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(s), "[]"))
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap().WithZone("")
}

var reHost = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)*$`)

// cleanHost returns s as a name that may go into a rule, or "" (the client
// controls it: SNI, Host header, DNS question).
func cleanHost(s string) string {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if len(s) > 253 || !reHost.MatchString(s) || parseIP(s).IsValid() {
		return ""
	}
	return s
}

// CleanHost is cleanHost for names that come from elsewhere.
func CleanHost(s string) string { return cleanHost(s) }
