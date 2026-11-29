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
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"switchyard/internal/model"
)

const (
	activityInterval    = 10 * time.Second
	activityOnlineGrace = 5 * time.Minute
	activityPollTimeout = 5 * time.Second
	maxConnectionsBody  = 32 << 20
)

// reAuthUser extracts the single auth_user of a Clash API rule string.
// A multi-user rule is printed as "auth_user=[a b]" and is not attributed.
var reAuthUser = regexp.MustCompile(`(?:^|\s)auth_user=([a-z0-9][a-z0-9_-]{0,63})(?:\s|$)`)

type clashConnections struct {
	Connections []clashConnection `json:"connections"`
}

type clashConnection struct {
	Upload   int64         `json:"upload"`
	Download int64         `json:"download"`
	Rule     string        `json:"rule"`
	Metadata clashMetadata `json:"metadata"`
}

// clashMetadata is the part of a Clash API connection's metadata we use.
// Captured (旁路由) connections have type "tun/in-tun" and the LAN client's
// address in sourceIP; proxy connections have type "mixed/in-proxy".
type clashMetadata struct {
	Type     string `json:"type"`
	SourceIP string `json:"sourceIP"`
}

func (c clashConnection) captured() bool { return strings.HasPrefix(c.Metadata.Type, "tun/") }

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
}

func newActivityTracker() *activityTracker {
	return &activityTracker{live: map[string]liveStats{}, lastSeen: map[string]time.Time{},
		gwLive: map[string]liveStats{}, gwLastSeen: map[string]time.Time{}, gwSource: map[string]string{},
		discovered: map[netip.Addr]*model.DiscoveredClient{}}
}

// record stores one successful poll taken at now (proxy attribution only).
func (a *activityTracker) record(now time.Time, conns []clashConnection) {
	a.recordAll(now, conns, nil)
}

// recordAll stores one successful poll. gw is nil when gateway mode is not
// active (captured connections are then ignored).
func (a *activityTracker) recordAll(now time.Time, conns []clashConnection, gw *gatewayAttribution) {
	live := map[string]liveStats{}
	gwLive := map[string]liveStats{}
	gwSource := map[string]string{}
	disc := map[netip.Addr]*liveStats{}
	unattributed := 0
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
				continue
			}
			if gw.inLAN(ip) {
				l := disc[ip]
				if l == nil {
					l = &liveStats{}
					disc[ip] = l
				}
				l.add(c)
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
	for u := range live {
		a.lastSeen[u] = now
	}
	for u, ip := range gwSource {
		a.lastSeen[u] = now
		a.gwLastSeen[u] = now
		a.gwSource[u] = ip
	}
	if gw == nil {
		return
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
}

// fail records a poll that could not read the connection list.
func (a *activityTracker) fail() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polled = true
	a.available = false
	a.live = map[string]liveStats{}
	a.gwLive = map[string]liveStats{}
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
		}
		if gs, ok := a.gwLastSeen[u]; ok {
			gt := gs.UTC()
			da.GatewayLastSeen = &gt
		}
		out[u] = da
	}
	return true, out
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
func (s *Server) fetchConnections(ctx context.Context) ([]clashConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, activityPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.clash+"/connections", nil)
	if err != nil {
		return nil, err
	}
	if s.secret != "" {
		req.Header.Set("Authorization", "Bearer "+s.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return nil, fmt.Errorf("clash api /connections: HTTP %d", res.StatusCode)
	}
	var body clashConnections
	if err := json.NewDecoder(io.LimitReader(res.Body, maxConnectionsBody)).Decode(&body); err != nil {
		return nil, fmt.Errorf("clash api /connections: %w", err)
	}
	return body.Connections, nil
}

// pollActivity runs one poll and updates the tracker.
func (s *Server) pollActivity(ctx context.Context) {
	// No sing-box running simply fails the request (connection refused).
	if s.clash == "" {
		s.act.fail()
		return
	}
	conns, err := s.fetchConnections(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Debug("activity poll", "err", err)
		}
		s.act.fail()
		return
	}
	s.act.recordAll(s.now(), conns, s.gatewayAttribution(ctx, conns))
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
	// drops discovered clients that now belong to a device.
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.log.Debug("activity: list devices", "err", err)
		return g
	}
	slices.SortStableFunc(devs, func(a, b model.Device) int { return cmp.Compare(a.ID, b.ID) })
	for _, d := range devs {
		if d.GatewayIdentified() {
			g.devices = append(g.devices, d)
		}
	}
	return g
}

// RunActivityPoller polls the sing-box Clash API every 10 s (once
// immediately) until ctx is cancelled. It is not started by New: call it
// in its own goroutine.
func (s *Server) RunActivityPoller(ctx context.Context) {
	t := time.NewTicker(s.activityEvery)
	defer t.Stop()
	for {
		s.pollActivity(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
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
	avail, m := s.act.snapshot(s.now(), known)
	active, _, _ := s.gw.get()
	writeJSON(w, http.StatusOK, map[string]any{"available": avail, "devices": m, "gatewayActive": active})
}
