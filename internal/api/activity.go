package api

// Device activity (docs/API.md "Device activity (online status)").
//
// sing-box 1.14.6's Clash API does NOT put the inbound user in a
// connection's "metadata" (verified against a real instance: metadata only
// has network/type/sourceIP/sourcePort/destinationIP/destinationPort/host/
// dnsMode/processPath). It does report the route rule that matched, e.g.
//
//	"rule": "auth_user=dev-01 => route(direct)"
//	"rule": "network=tcp auth_user=dev-01 domain_suffix=example.com port=443 => route(node-3)"
//
// Every device route rule the compiler emits carries exactly one auth_user
// (per-device rules and the per-device fallback), so the user is read from
// that rule string. If live connections exist but none can be attributed
// (a future sing-box changed the format), activity reports available:false.
//
// v0.5 旁路由: captured connections (metadata.type "tun/in-tun") are
// attributed by metadata.sourceIP against device sourceIps (exact or CIDR),
// then by the host neighbour-table MAC against sourceMacs — never by parsing
// source_* out of the rule string. Unattributed LAN sources become
// "discovered clients" (GET /api/gateway/clients).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

const (
	activityInterval    = 10 * time.Second
	activityOnlineGrace = 5 * time.Minute
	activityPollTimeout = 5 * time.Second
	maxConnectionsBody  = 32 << 20
)

// v0.16: poll interval while a device page asks for live speed
// (GET /api/devices/activity?fast=1) and how long one such request keeps
// the fast cadence alive.
const (
	activityFastInterval  = 2 * time.Second
	activityFastLeaseTime = 15 * time.Second
)

// reAuthUser extracts the single auth_user of a Clash API rule string.
// A multi-user rule is printed as "auth_user=[a b]" and is not attributed.
var reAuthUser = regexp.MustCompile(`(?:^|\s)auth_user=([a-z0-9][a-z0-9_-]{0,63})(?:\s|$)`)

type clashConnections struct {
	Connections []clashConnection `json:"connections"`
	// v0.16: cumulative bytes since sing-box started, closed connections
	// included (reset when sing-box restarts).
	UploadTotal   int64 `json:"uploadTotal"`
	DownloadTotal int64 `json:"downloadTotal"`
}

type clashConnection struct {
	ID       string        `json:"id"`
	Chains   []string      `json:"chains"`
	Upload   int64         `json:"upload"`
	Download int64         `json:"download"`
	Rule     string        `json:"rule"`
	Metadata clashMetadata `json:"metadata"`
	// Start (v0.32 连接 page): when sing-box opened the connection.
	Start clashTime `json:"start"`
}

// clashMetadata is the part of a Clash API connection's metadata we use.
// Captured (旁路由) connections have type "tun/in-tun" and the LAN client's
// address in sourceIP; proxy connections have type "mixed/in-proxy".
type clashMetadata struct {
	Type     string `json:"type"`
	SourceIP string `json:"sourceIP"`
	// v0.32 连接 page. sing-box 1.14.6 prints the ports as strings; numbers
	// are read too, and anything else as 0 (never a failed poll).
	Network         string    `json:"network"`
	Host            string    `json:"host"`
	DestinationIP   string    `json:"destinationIP"`
	DestinationPort clashPort `json:"destinationPort"`
	SourcePort      clashPort `json:"sourcePort"`
}

// clashPort is a port printed as a string or a number; 0 when it is neither.
type clashPort int

func (p *clashPort) UnmarshalJSON(b []byte) error {
	*p = 0
	s := strings.Trim(string(b), `"`)
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 65535 {
		*p = clashPort(n)
	}
	return nil
}

// clashTime is an RFC 3339 time; zero when it is anything else.
type clashTime struct{ time.Time }

func (t *clashTime) UnmarshalJSON(b []byte) error {
	t.Time = time.Time{}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	if v, err := time.Parse(time.RFC3339Nano, s); err == nil {
		t.Time = v
	}
	return nil
}

func (c clashConnection) captured() bool { return strings.HasPrefix(c.Metadata.Type, "tun/") }

var (
	reConnOutTag  = regexp.MustCompile(`^(direct|block|node-[1-9][0-9]*(-stls)?|relay-[1-9][0-9]*)$`)
	reRouteTarget = regexp.MustCompile(`=> route\(([^)]+)\)$`)
	reRejectRule  = regexp.MustCompile(`=> reject(\([a-z]+\))?$`) // "reject" or "reject(drop)" (v0.9)
)

// outboundTag returns the sing-box outbound tag a connection leaves
// through: the first chain element that is a node (a node chained through a
// relay stays attributed to the node), else a relay (v0.7, relay used as an
// exit), else direct/block, else the route(...) target of the matched rule
// ("=> reject" counts as "block"), else "".
func (c clashConnection) outboundTag() string {
	for _, prefix := range []string{"node-", "relay-", ""} {
		for _, ch := range c.Chains {
			if strings.HasPrefix(ch, prefix) && reConnOutTag.MatchString(ch) {
				return strings.TrimSuffix(ch, "-stls") // v0.9 ShadowTLS wrapper = its node
			}
		}
	}
	if m := reRouteTarget.FindStringSubmatch(c.Rule); m != nil {
		return m[1]
	}
	if reRejectRule.MatchString(c.Rule) {
		return "block"
	}
	return ""
}

// userFromRule returns the device username a connection belongs to.
func userFromRule(rule string) (string, bool) {
	m := reAuthUser.FindStringSubmatch(rule)
	if m == nil {
		return "", false
	}
	return m[1], true
}

type liveStats struct {
	conns            int
	upload, download int64
	// v0.16: bytes/s over the last poll window, from per-connection byte
	// deltas (0 on the first poll after start or a failed poll).
	upRate, downRate int64
}

func (l *liveStats) add(c clashConnection) {
	l.conns++
	l.upload += max(c.Upload, 0)
	l.download += max(c.Download, 0)
}

const (
	discoveredTTL = 24 * time.Hour
	maxDiscovered = 256
)

// gatewayAttribution is what the poller needs to attribute captured
// connections: devices in ascending id order (the compiler's order), the
// resolved LAN prefixes, and lazy neighbour-table / lease lookups.
type gatewayAttribution struct {
	devices []model.Device
	lan     []netip.Prefix
	neigh   *neighbours
	leases  func() map[netip.Addr]string
}

// device returns the username of the first device whose sourceIps contain
// ip, else whose sourceMacs contain ip's neighbour-table MAC; mac is the
// looked-up MAC ("" if not needed / unknown).
func (g *gatewayAttribution) device(ip netip.Addr) (user string, ok bool) {
	for _, d := range g.devices {
		if d.MatchesSourceIP(ip) {
			return d.Username, true
		}
	}
	hasMAC := false
	for _, d := range g.devices {
		hasMAC = hasMAC || len(d.SourceMACs) > 0
	}
	if !hasMAC {
		return "", false
	}
	mac := g.neigh.lookup(ip)
	if mac == "" {
		return "", false
	}
	for _, d := range g.devices {
		if d.MatchesSourceMAC(mac) {
			return d.Username, true
		}
	}
	return "", false
}

func (g *gatewayAttribution) inLAN(ip netip.Addr) bool {
	for _, p := range g.lan {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// activityTracker is the in-memory state behind GET /api/devices/activity
// and GET /api/gateway/clients.
type activityTracker struct {
	mu        sync.Mutex
	polled    bool                 // at least one poll has run
	available bool                 // last poll succeeded and connections were attributable
	live      map[string]liveStats // username -> currently open proxy connections (last poll)
	lastSeen  map[string]time.Time // username -> last poll that saw a connection (either path)

	gwLive     map[string]liveStats // username -> currently open captured connections
	gwLastSeen map[string]time.Time // username -> last poll that saw captured traffic
	gwSource   map[string]string    // username -> source IP of the last captured connection
	gwActive   bool                 // last poll saw the gateway as active

	discovered map[netip.Addr]*model.DiscoveredClient

	// Topology (GET /api/topology): per client→outbound flows of the last
	// poll, with approximate rates from per-connection byte deltas.
	flows    map[flowKey]*flowStat
	prevConn map[string][2]int64 // conn id -> {upload, download} at last poll
	// prevMeta: conn id -> where the connection's bytes went at the last
	// poll (traffic accounting only), for crediting the last bytes of
	// connections that closed since (see trafficPoll.vanish).
	prevMeta map[string]connMeta
	prevAt   time.Time
	polledAt time.Time
	unmapped int // live conns whose outbound tag could not be mapped
}

// flowKey identifies one live flow. client: "u:<username>" | "ip:<addr>";
// out: model.OutboundRef string; via: "proxy" | "gateway".
type flowKey struct{ client, out, via string }

// flowConn is one attributed live connection of a poll.
type flowConn struct {
	key flowKey
	c   clashConnection
}

// rateConn is one connection attributed to a device for its live speed.
type rateConn struct {
	user string
	gw   bool // captured (旁路由) path, else proxy
	c    clashConnection
}

// connMeta is one live connection's attribution at a poll: its outbound
// ref ("" = unknown / reject), the device it belongs to ("" = none) and its
// weight, the bytes it moved in that poll's window plus one.
type connMeta struct {
	ref  string
	user string
	gw   bool
	w    int64
}

type flowStat struct {
	conns                      int
	up, down, upRate, downRate int64
}

func newActivityTracker() *activityTracker {
	return &activityTracker{live: map[string]liveStats{}, lastSeen: map[string]time.Time{},
		gwLive: map[string]liveStats{}, gwLastSeen: map[string]time.Time{}, gwSource: map[string]string{},
		discovered: map[netip.Addr]*model.DiscoveredClient{},
		flows:      map[flowKey]*flowStat{}, prevConn: map[string][2]int64{}}
}

// record stores one successful poll taken at now (proxy attribution only).
func (a *activityTracker) record(now time.Time, conns []clashConnection) {
	a.recordAll(now, conns, nil)
}

// recordAll stores one successful poll. gw is nil when gateway mode is not
// active (captured connections are then ignored).
func (a *activityTracker) recordAll(now time.Time, conns []clashConnection, gw *gatewayAttribution) {
	a.recordPoll(now, conns, gw, nil)
}

// recordPoll is recordAll that also hands every connection's byte delta
// since the previous poll to tp (v0.16 traffic accounting), computed
// against the same prevConn the device rates use. It returns the device
// username of every attributed connection by id (v0.32 连接 page).
func (a *activityTracker) recordPoll(now time.Time, conns []clashConnection, gw *gatewayAttribution, tp *trafficPoll) map[string]string {
	live := map[string]liveStats{}
	gwLive := map[string]liveStats{}
	gwSource := map[string]string{}
	disc := map[netip.Addr]*liveStats{}
	unattributed := 0
	// Flows are built in the same pass; the per-connection byte deltas
	// against the previous poll need prevConn, read under the lock.
	var fcs []flowConn
	var rcs []rateConn
	unmapped := 0
	addFlow := func(client, via string, c clashConnection) {
		ref, ok := compiler.RefFromTag(c.outboundTag())
		if !ok {
			unmapped++
			return
		}
		fcs = append(fcs, flowConn{flowKey{client, string(ref), via}, c})
	}
	for _, c := range conns {
		if c.captured() {
			// Captured (tun) connections are never "unattributed proxy
			// traffic"; they are attributed by source address.
			if gw == nil {
				continue
			}
			ip, err := netip.ParseAddr(c.Metadata.SourceIP)
			if err != nil {
				continue
			}
			ip = ip.Unmap()
			if u, ok := gw.device(ip); ok {
				l := gwLive[u]
				l.add(c)
				gwLive[u] = l
				gwSource[u] = ip.String()
				rcs = append(rcs, rateConn{u, true, c})
				addFlow("u:"+u, string(model.PathGateway), c)
				continue
			}
			if gw.inLAN(ip) {
				l := disc[ip]
				if l == nil {
					l = &liveStats{}
					disc[ip] = l
				}
				l.add(c)
				addFlow("ip:"+ip.String(), string(model.PathGateway), c)
			}
			continue
		}
		if strings.HasPrefix(c.Metadata.Type, "direct/") {
			// The 旁路由 DNS fallback listener: not proxy traffic.
			continue
		}
		u, ok := userFromRule(c.Rule)
		if !ok {
			unattributed++
			continue
		}
		l := live[u]
		l.add(c)
		live[u] = l
		rcs = append(rcs, rateConn{u, false, c})
		addFlow("u:"+u, string(model.PathProxy), c)
	}
	var leases map[netip.Addr]string
	if gw != nil && len(disc) > 0 && gw.leases != nil {
		leases = gw.leases()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polled = true
	a.available = !(unattributed > 0 && len(live) == 0)
	a.live = live
	a.gwLive = gwLive
	a.gwActive = gw != nil
	// Per-device rates and the flow rates share the pre-poll prevConn;
	// the new prevConn covers every live connection with an id (also
	// unmapped-outbound and unattributed ones), so a connection that is
	// attributed only later is not counted from zero again.
	next := make(map[string][2]int64, len(conns))
	for _, c := range conns {
		if c.ID != "" {
			next[c.ID] = [2]int64{max(c.Upload, 0), max(c.Download, 0)}
		}
	}
	a.recordRates(now, rcs, live, gwLive)
	a.recordFlows(now, fcs, unmapped)
	var meta map[string]connMeta
	if tp != nil {
		_, rated := a.rateWindow(now)
		tp.rated = tp.rated || rated // also with no live connection left
		owner := make(map[string]rateConn, len(rcs))
		for _, r := range rcs {
			if r.c.ID != "" {
				owner[r.c.ID] = r
			}
		}
		meta = make(map[string]connMeta, len(conns))
		for _, c := range conns {
			var up, down int64
			if rated && c.ID != "" {
				up, down = a.connDelta(c)
			}
			tp.conn(c, up, down, rated && c.ID != "")
			if c.ID == "" {
				continue
			}
			m := connMeta{w: up + down + 1}
			if ref, ok := compiler.RefFromTag(c.outboundTag()); ok && !ref.IsReject() {
				m.ref = string(ref)
			}
			if r, ok := owner[c.ID]; ok {
				m.user, m.gw = r.user, r.gw
			}
			meta[c.ID] = m
		}
		if rated {
			for id, m := range a.prevMeta {
				if _, still := next[id]; !still {
					tp.vanish(m)
				}
			}
		}
	}
	a.prevMeta = meta
	a.prevConn = next
	a.prevAt = now
	a.polledAt = now
	for u := range live {
		a.lastSeen[u] = now
	}
	for u, ip := range gwSource {
		a.lastSeen[u] = now
		a.gwLastSeen[u] = now
		a.gwSource[u] = ip
	}
	owners := make(map[string]string, len(rcs))
	for _, r := range rcs {
		if r.c.ID != "" {
			owners[r.c.ID] = r.user
		}
	}
	if gw == nil {
		return owners
	}
	// Discovery: refresh seen clients, zero the stats of the others, drop
	// clients that now belong to a device, expire and cap.
	for ip, dc := range a.discovered {
		if _, owned := gw.device(ip); owned {
			delete(a.discovered, ip)
			continue
		}
		dc.Connections, dc.Upload, dc.Download = 0, 0, 0
		if now.Sub(dc.LastSeen) > discoveredTTL {
			delete(a.discovered, ip)
		}
	}
	for ip, l := range disc {
		dc := a.discovered[ip]
		if dc == nil {
			dc = &model.DiscoveredClient{IP: ip.String(), FirstSeen: now.UTC()}
			a.discovered[ip] = dc
		}
		dc.LastSeen = now.UTC()
		dc.Connections, dc.Upload, dc.Download = l.conns, l.upload, l.download
		if mac := gw.neigh.lookup(ip); mac != "" {
			dc.MAC = mac
		}
		if h := leases[ip]; h != "" {
			dc.Hostname = h
		}
	}
	for len(a.discovered) > maxDiscovered {
		var oldest netip.Addr
		var ot time.Time
		for ip, dc := range a.discovered {
			if !oldest.IsValid() || dc.LastSeen.Before(ot) {
				oldest, ot = ip, dc.LastSeen
			}
		}
		delete(a.discovered, oldest)
	}
	return owners
}

// connDelta returns the bytes a connection moved since the previous poll:
// its whole count when the id is new, never negative (a counter that went
// backwards counts as 0). Must be called with a.mu held.
func (a *activityTracker) connDelta(c clashConnection) (up, down int64) {
	up, down = max(c.Upload, 0), max(c.Download, 0)
	if p, ok := a.prevConn[c.ID]; ok {
		up, down = max(up-p[0], 0), max(down-p[1], 0)
	}
	return up, down
}

// rateWindow returns the seconds since the previous successful poll and
// whether rates can be computed (false on the first poll after start or
// after a failed poll). Must be called with a.mu held.
func (a *activityTracker) rateWindow(now time.Time) (float64, bool) {
	el := now.Sub(a.prevAt).Seconds()
	return el, !a.prevAt.IsZero() && el > 0
}

// recordRates sets upRate/downRate of the poll's per-device stats: the
// device's summed byte deltas (proxy and gateway kept apart) divided by the
// elapsed time. Connections closed since the previous poll are gone from
// the list, so their last bytes are not counted. Must be called with a.mu
// held, before prevConn is replaced.
func (a *activityTracker) recordRates(now time.Time, rcs []rateConn, live, gwLive map[string]liveStats) {
	el, rated := a.rateWindow(now)
	if !rated {
		return
	}
	type sum struct{ up, down int64 }
	proxy, gw := map[string]*sum{}, map[string]*sum{}
	for _, r := range rcs {
		if r.c.ID == "" {
			continue
		}
		m := proxy
		if r.gw {
			m = gw
		}
		s := m[r.user]
		if s == nil {
			s = &sum{}
			m[r.user] = s
		}
		up, down := a.connDelta(r.c)
		s.up += up
		s.down += down
	}
	apply := func(dst map[string]liveStats, src map[string]*sum) {
		for u, s := range src {
			l := dst[u]
			l.upRate = int64(float64(s.up) / el)
			l.downRate = int64(float64(s.down) / el)
			dst[u] = l
		}
	}
	apply(live, proxy)
	apply(gwLive, gw)
}

// recordFlows replaces the flow state with one poll's attributed
// connections. Rates are byte deltas per connection id since the previous
// poll divided by the elapsed time (0 on the first poll). Must be called
// with a.mu held, before prevConn is replaced (recordAll does that).
func (a *activityTracker) recordFlows(now time.Time, fcs []flowConn, unmapped int) {
	el, rated := a.rateWindow(now)
	flows := map[flowKey]*flowStat{}
	for _, f := range fcs {
		st := flows[f.key]
		if st == nil {
			st = &flowStat{}
			flows[f.key] = st
		}
		up, down := max(f.c.Upload, 0), max(f.c.Download, 0)
		st.conns++
		st.up += up
		st.down += down
		if f.c.ID == "" || !rated {
			continue
		}
		dUp, dDown := a.connDelta(f.c)
		st.upRate += int64(float64(dUp) / el)
		st.downRate += int64(float64(dDown) / el)
	}
	a.flows = flows
	a.unmapped = unmapped
}

// fail records a poll that could not read the connection list.
func (a *activityTracker) fail() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polled = true
	a.available = false
	a.live = map[string]liveStats{}
	a.gwLive = map[string]liveStats{}
	a.flows = map[flowKey]*flowStat{}
	a.prevConn = map[string][2]int64{}
	a.prevMeta = nil
	a.prevAt = time.Time{}
	a.unmapped = 0
}

// creditVanished adds the bytes credited to devices whose connections
// closed since the previous poll (trafficAcc.record's share of the
// residual) to their live rates over el seconds. Called right after the
// poll that recorded them.
func (a *activityTracker) creditVanished(shares map[deviceKey][2]int64, el float64) {
	if len(shares) == 0 || el <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, b := range shares {
		m := a.live
		if k.gw {
			m = a.gwLive
		}
		l := m[k.user]
		l.upRate += int64(float64(b[0]) / el)
		l.downRate += int64(float64(b[1]) / el)
		m[k.user] = l
	}
}

// flowSnapshot returns a copy of the last poll's flows. available is false
// (and flows empty) before the first poll or after a failed / unattributable
// one.
func (a *activityTracker) flowSnapshot() (available bool, polledAt time.Time, flows map[flowKey]flowStat, unmapped int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	flows = map[flowKey]flowStat{}
	if !a.polled || !a.available {
		return false, time.Time{}, flows, 0
	}
	for k, v := range a.flows {
		flows[k] = *v
	}
	return true, a.polledAt, flows, a.unmapped
}

type deviceActivity struct {
	Online      bool       `json:"online"`
	Connections int        `json:"connections"`
	Upload      int64      `json:"upload"`
	Download    int64      `json:"download"`
	LastSeen    *time.Time `json:"lastSeen"`
	// v0.5: split by access path (proxy + gateway = connections).
	ProxyConnections   int        `json:"proxyConnections"`
	GatewayConnections int        `json:"gatewayConnections"`
	SourceIP           string     `json:"sourceIp"`
	GatewayLastSeen    *time.Time `json:"gatewayLastSeen"`
	// v0.16: live speed in bytes/s over the last poll window, proxy +
	// gateway; 0 without live connections.
	UpRate   int64 `json:"upRate"`
	DownRate int64 `json:"downRate"`
}

// snapshot returns (available, per-username activity). When known is
// non-nil, only those usernames are reported.
func (a *activityTracker) snapshot(now time.Time, known map[string]bool) (bool, map[string]deviceActivity) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]deviceActivity{}
	if !a.polled || !a.available {
		return false, out
	}
	for u, seen := range a.lastSeen {
		if known != nil && !known[u] {
			continue
		}
		l, g := a.live[u], a.gwLive[u]
		t := seen.UTC()
		da := deviceActivity{
			Online:             l.conns+g.conns > 0 || now.Sub(seen) <= activityOnlineGrace,
			Connections:        l.conns + g.conns,
			Upload:             l.upload + g.upload,
			Download:           l.download + g.download,
			LastSeen:           &t,
			ProxyConnections:   l.conns,
			GatewayConnections: g.conns,
			SourceIP:           a.gwSource[u],
			UpRate:             l.upRate + g.upRate,
			DownRate:           l.downRate + g.downRate,
		}
		if gs, ok := a.gwLastSeen[u]; ok {
			gt := gs.UTC()
			da.GatewayLastSeen = &gt
		}
		out[u] = da
	}
	return true, out
}

// lastPolled returns the time of the last successful poll (zero before
// the first one).
func (a *activityTracker) lastPolled() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.polledAt
}

type gatewayDeviceInfo struct {
	conns    int
	sourceIP string
	lastSeen time.Time
}

// gatewayInfo returns the captured-traffic state of one device.
func (a *activityTracker) gatewayInfo(user string) gatewayDeviceInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return gatewayDeviceInfo{conns: a.gwLive[user].conns, sourceIP: a.gwSource[user], lastSeen: a.gwLastSeen[user]}
}

// discoveredList returns the discovered clients seen within 24 h, newest
// first.
func (a *activityTracker) discoveredList(now time.Time) []model.DiscoveredClient {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []model.DiscoveredClient{}
	for _, dc := range a.discovered {
		if now.Sub(dc.LastSeen) <= discoveredTTL {
			out = append(out, *dc)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return out[i].IP < out[j].IP
	})
	return out
}

// dismiss forgets one discovered client; false if unknown.
func (a *activityTracker) dismiss(ip netip.Addr) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.discovered[ip]; !ok {
		return false
	}
	delete(a.discovered, ip)
	return true
}

// fetchConnections reads GET /connections from the sing-box Clash API.
func (s *Server) fetchConnections(ctx context.Context) (clashConnections, error) {
	var body clashConnections
	ctx, cancel := context.WithTimeout(ctx, activityPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.clash+"/connections", nil)
	if err != nil {
		return body, err
	}
	if s.secret != "" {
		req.Header.Set("Authorization", "Bearer "+s.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return body, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return body, fmt.Errorf("clash api /connections: HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxConnectionsBody)).Decode(&body); err != nil {
		return clashConnections{}, fmt.Errorf("clash api /connections: %w", err)
	}
	return body, nil
}

// pollActivity runs one poll, updates the tracker and the traffic
// accounting, and reports whether the traffic hour bucket rolled over.
func (s *Server) pollActivity(ctx context.Context) (rolled bool) {
	// No sing-box running simply fails the request (connection refused).
	if s.clash == "" {
		s.act.fail()
		s.traffic.fail()
		s.conns.fail("sing-box 没有运行")
		return false
	}
	body, err := s.fetchConnections(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Debug("activity poll", "err", err)
		}
		s.act.fail()
		s.traffic.fail()
		s.conns.fail("读不到 sing-box 的连接列表（sing-box 可能没有运行或正在重启）")
		return false
	}
	now := s.now()
	_, relayOf, _ := s.cachedCfg(ctx)
	tp := newTrafficPoll(relayOf)
	owners := s.act.recordPoll(now, body.Connections, s.gatewayAttribution(ctx, body.Connections), tp)
	s.recordConns(ctx, now, body.Connections, owners)
	rolled = s.traffic.record(ctx, now, body.UploadTotal, body.DownloadTotal, len(body.Connections), tp)
	s.act.creditVanished(tp.deviceShares, tp.el)
	return rolled
}

// publishPoll pushes the poll's results to live subscribers (no-op for
// topics nobody watches).
func (s *Server) publishPoll() {
	iv := s.activityIntervalSec()
	s.live.publish(topicDevices, func() any { return s.deviceActivityPayload() })
	s.live.publish(topicGateway, func() any { return s.traffic.gatewayLive(iv) })
	s.live.publish(topicNodes, func() any { return s.traffic.nodesLive(iv) })
}

// gatewayAttribution builds the attribution context for captured
// connections, or nil when gateway mode is not active or nothing was
// captured.
func (s *Server) gatewayAttribution(ctx context.Context, conns []clashConnection) *gatewayAttribution {
	active, _, lan := s.gw.get()
	if !active {
		return nil
	}
	g := &gatewayAttribution{lan: lanPrefixes(lan), neigh: s.host.newNeighbours(), leases: s.host.leaseHostnames}
	// Devices are loaded even when nothing was captured: recordAll also
	// drops discovered clients that now belong to a device. v0.16: from
	// the config cache, so the 2 s cadence does not read SQLite each time.
	devs, _, err := s.cachedCfg(ctx)
	if err != nil {
		s.log.Debug("activity: list devices", "err", err)
		return g
	}
	for _, d := range devs {
		if d.GatewayIdentified() {
			g.devices = append(g.devices, d)
		}
	}
	return g
}

// RunActivityPoller polls the sing-box Clash API every activityEvery
// (10 s; once immediately) until ctx is cancelled, and every
// activityFastEvery (2 s) while a ?fast=1 lease is live (v0.16). It is not
// started by New: call it in its own goroutine. Polls run on this one
// goroutine, so they never overlap; ?fast=1 requests only extend the lease
// and wake it, they never poll themselves.
func (s *Server) RunActivityPoller(ctx context.Context) {
	tick := min(s.activityEvery, s.activityFastEvery, s.connFastEvery)
	slack := tick / 10
	t := time.NewTicker(tick)
	defer t.Stop()
	flush := time.NewTicker(s.trafficFlush)
	defer flush.Stop()
	rolled := s.pollActivity(ctx)
	s.publishPoll()
	last := time.Now()
	for {
		if rolled && ctx.Err() == nil {
			s.flushTraffic(ctx)
			rolled = false
		}
		var due bool
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			s.flushTraffic(ctx)
			continue
		case <-t.C:
			since := time.Since(last)
			due = since >= s.activityEvery-slack || (s.activityFast() && since >= s.activityFastEvery-slack) ||
				(s.connFast() && since >= s.connFastEvery-slack)
		case <-s.actKick:
			// A lease just started: poll now unless one ran very recently.
			due = time.Since(last) >= min(s.activityFastEvery, s.connFastEvery)/2
		}
		if due && ctx.Err() == nil {
			rolled = s.pollActivity(ctx)
			s.publishPoll()
			last = time.Now()
		}
	}
}

// activityFast reports whether a ?fast=1 lease is live or (v0.16) a live
// socket watches a fast topic (devices, gateway, nodes).
func (s *Server) activityFast() bool {
	return s.live.fast() || s.now().UnixNano() < s.actFastUntil.Load()
}

// renewActivityFast extends the fast-poll lease and wakes the poller when
// the lease was not live before. It never blocks.
func (s *Server) renewActivityFast() {
	now := s.now()
	prev := s.actFastUntil.Swap(now.Add(s.activityFastLease).UnixNano())
	if now.UnixNano() < prev {
		return
	}
	select {
	case s.actKick <- struct{}{}:
	default:
	}
}

// activityIntervalSec is the effective poll interval in whole seconds
// (minimum 1): activityFastEvery while a lease is live, else activityEvery.
func (s *Server) activityIntervalSec() int {
	d := s.activityEvery
	if s.activityFast() {
		d = s.activityFastEvery
	}
	if s.connFast() {
		d = min(d, s.connFastEvery) // v0.32: the 连接 page is open
	}
	return max(1, int(d.Round(time.Second)/time.Second))
}

// deviceActivity is GET /api/devices/activity and the "devices" live topic.
type deviceActivityPayload struct {
	Available     bool                      `json:"available"`
	Devices       map[string]deviceActivity `json:"devices"`
	GatewayActive bool                      `json:"gatewayActive"`
	IntervalSec   int                       `json:"intervalSec"`
	PolledAt      *time.Time                `json:"polledAt"`
}

func (s *Server) activityPayload(known map[string]bool) deviceActivityPayload {
	avail, m := s.act.snapshot(s.now(), known)
	active, _, _ := s.gw.get()
	return deviceActivityPayload{Available: avail, Devices: m, GatewayActive: active,
		IntervalSec: s.activityIntervalSec(), PolledAt: optTime(s.act.lastPolled())}
}

// deviceActivityPayload builds the "devices" topic from the config cache.
func (s *Server) deviceActivityPayload() deviceActivityPayload {
	devs, _, err := s.cachedCfg(context.Background())
	var known map[string]bool
	if err == nil {
		known = make(map[string]bool, len(devs))
		for _, d := range devs {
			known[d.Username] = true
		}
	}
	return s.activityPayload(known)
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	devs, err := s.st.ListDevices(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	known := make(map[string]bool, len(devs))
	for _, d := range devs {
		known[d.Username] = true
	}
	if f := r.URL.Query().Get("fast"); f == "1" || f == "true" {
		s.renewActivityFast()
	}
	writeJSON(w, http.StatusOK, s.activityPayload(known))
}
