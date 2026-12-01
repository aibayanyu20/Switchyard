package api

// v0.16 流量统计 (docs/API.md "流量统计"): the whole gateway's traffic and
// per outbound node, accumulated by the activity poller from the same
// GET /connections body it already reads (no second Clash API reader).
//
//   - The gateway total is exact: the delta of sing-box's cumulative
//     uploadTotal / downloadTotal (they include closed connections).
//   - Per node: each live connection's byte delta since the previous poll
//     is credited to the outbound it leaves through (outboundTag: for a
//     备用节点 selector chains[0] is the active member, so members are
//     credited and selectors never). A node dialled through a relay also
//     credits the relay's "hop" bytes (never added to gateway totals).
//   - A connection's bytes after the last poll that saw it are only in the
//     total. The residual max(0, total − attributed) is credited to the
//     nodes (and devices) of the connections that closed since the previous
//     poll, weighted by what each moved in its last window: exact when they
//     all used one node. What is left (no connection closed, or only
//     unknown outbounds) is "unattributed" (短连接 / 未归属): connections
//     that opened and closed between two polls.
//
// Deltas live in memory and are flushed to SQLite in hourly buckets every
// 10 minutes, on an hour change and at shutdown. The counter state stored
// with each flush lets a restarted switchyard bridge its own downtime while
// sing-box kept running (install.sh handover).

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	trafficFlushEvery = 10 * time.Minute
	refDirect         = "direct"
	refUnattributed   = "unattributed"
	cfgCacheTTL       = 60 * time.Second
)

type upDown struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

type rateJSON struct {
	UpRate   int64 `json:"upRate"`
	DownRate int64 `json:"downRate"`
}

// GatewayLive is the "gateway" live topic and GET /api/traffic/live's
// gateway part.
type gatewayLive struct {
	Available   bool       `json:"available"`
	PolledAt    *time.Time `json:"polledAt"`
	IntervalSec int        `json:"intervalSec"`
	UpRate      int64      `json:"upRate"`
	DownRate    int64      `json:"downRate"`
	Connections int        `json:"connections"`
	Today       upDown     `json:"today"`
	Split       struct {
		Direct  rateJSON `json:"direct"`
		Proxied rateJSON `json:"proxied"`
		Other   rateJSON `json:"other"`
	} `json:"split"`
	SinceStart upDown `json:"sinceStart"`
}

type hopLive struct {
	UpRate   int64  `json:"upRate"`
	DownRate int64  `json:"downRate"`
	Today    upDown `json:"today"`
}

type nodeLiveStat struct {
	Connections int      `json:"connections"`
	UpRate      int64    `json:"upRate"`
	DownRate    int64    `json:"downRate"`
	Today       upDown   `json:"today"`
	Hop         *hopLive `json:"hop,omitempty"`
}

type nodesLive struct {
	Available    bool                    `json:"available"`
	PolledAt     *time.Time              `json:"polledAt"`
	IntervalSec  int                     `json:"intervalSec"`
	Nodes        map[string]nodeLiveStat `json:"nodes"`
	Unattributed hopLive                 `json:"unattributed"`
}

// nodePoll is one ref's share of one poll.
type nodePoll struct {
	conns                  int
	up, down, hopUp, hopDn int64
}

// trafficPoll collects the per-connection deltas of one poll (filled by
// activityTracker.recordPoll under its lock, before prevConn moves on).
type trafficPoll struct {
	relayOf map[int64]int64 // node id -> relay it is dialled through
	nodes   map[string]*nodePoll
	direct  [2]int64
	proxied [2]int64
	rated   bool

	// connections seen by the previous poll and gone now: weight per
	// outbound ref and per device (connMeta.w summed)
	vanishedRefs map[string]int64
	vanishedDevs map[deviceKey]int64
	// set by trafficAcc.record: the residual bytes credited per device and
	// the poll window in seconds (activityTracker.creditVanished)
	deviceShares map[deviceKey][2]int64
	el           float64
}

// deviceKey is one device's proxy or captured (旁路由) path.
type deviceKey struct {
	user string
	gw   bool
}

// vanish notes a connection of the previous poll that is gone now.
func (p *trafficPoll) vanish(m connMeta) {
	if p == nil {
		return
	}
	if m.ref != "" {
		if p.vanishedRefs == nil {
			p.vanishedRefs = map[string]int64{}
		}
		p.vanishedRefs[m.ref] += m.w
	}
	if m.user != "" {
		if p.vanishedDevs == nil {
			p.vanishedDevs = map[deviceKey]int64{}
		}
		p.vanishedDevs[deviceKey{m.user, m.gw}] += m.w
	}
}

// split divides b by the weights (largest remainder goes to the heaviest
// key, so the parts add up to b).
func split[K comparable](b [2]int64, weights map[K]int64) map[K][2]int64 {
	var total int64
	var top K
	for k, w := range weights {
		if total == 0 || w > weights[top] {
			top = k
		}
		total += w
	}
	if total <= 0 {
		return nil
	}
	out := make(map[K][2]int64, len(weights))
	var given [2]int64
	for k, w := range weights {
		var part [2]int64
		for i := range 2 {
			part[i] = int64(float64(b[i]) * float64(w) / float64(total))
			given[i] += part[i]
		}
		out[k] = part
	}
	t := out[top]
	t[0] += b[0] - given[0]
	t[1] += b[1] - given[1]
	out[top] = t
	return out
}

func newTrafficPoll(relayOf map[int64]int64) *trafficPoll {
	return &trafficPoll{relayOf: relayOf, nodes: map[string]*nodePoll{}}
}

func (p *trafficPoll) node(ref string) *nodePoll {
	n := p.nodes[ref]
	if n == nil {
		n = &nodePoll{}
		p.nodes[ref] = n
	}
	return n
}

// conn credits one live connection. up/down are its byte delta since the
// previous poll; rated is false on the first poll after start or a failed
// poll (deltas would re-count long-lived connections, so only the
// connection is counted).
func (p *trafficPoll) conn(c clashConnection, up, down int64, rated bool) {
	if p == nil {
		return
	}
	p.rated = p.rated || rated
	ref, ok := compiler.RefFromTag(c.outboundTag())
	if !ok || ref.IsReject() {
		return // unknown: falls into the residual; block moves ~0 bytes
	}
	p.node(string(ref)).conns++
	if !rated {
		return
	}
	p.credit(ref, up, down)
}

// credit adds bytes to one outbound ref (and its relay's hop bytes).
func (p *trafficPoll) credit(ref model.OutboundRef, up, down int64) {
	n := p.node(string(ref))
	n.up += up
	n.down += down
	if ref == model.OutboundDirect {
		p.direct[0] += up
		p.direct[1] += down
		return
	}
	p.proxied[0] += up
	p.proxied[1] += down
	if id, ok := ref.NodeID(); ok {
		if rid, ok := p.relayOf[id]; ok && rid > 0 {
			h := p.node(string(model.RelayRef(rid)))
			h.hopUp += up
			h.hopDn += down
		}
	}
}

type nodeLiveState struct {
	conns           int
	rate, hopRate   [2]int64
	hasHop, isRelay bool
}

// trafficAcc is the in-memory accounting. record/fail run on the poller
// goroutine; the host sampler adds host deltas; readers (REST, publish) take
// mu. flushMu serialises flushes (ticker, hour change, shutdown).
type trafficAcc struct {
	mu      sync.Mutex
	flushMu sync.Mutex
	// hostSampleMu serializes sampleHost (held across the counter read).
	hostSampleMu sync.Mutex
	st           *store.Store
	now          func() time.Time

	stateLoaded bool
	saved       store.TrafficState
	savedOK     bool

	gwPrev   [2]int64
	gwPrevOK bool
	prevAt   time.Time
	lastHour int64

	available bool
	polledAt  time.Time
	conns     int
	rate      [2]int64
	split     [3][2]int64 // direct, proxied, other
	live      map[string]nodeLiveState
	unattr    [2]int64

	pGw    map[int64]store.GatewayBucket
	pNodes map[store.NodeHourKey]store.NodeBucket
	pHost  map[int64]store.HostBucket

	todayDate  string
	todayGw    store.GatewayBucket
	todayNodes map[string]store.NodeBucket
	todayHost  [2]int64

	host hostCounters
}

func newTrafficAcc(st *store.Store, now func() time.Time) *trafficAcc {
	return &trafficAcc{st: st, now: now, live: map[string]nodeLiveState{},
		pGw: map[int64]store.GatewayBucket{}, pNodes: map[store.NodeHourKey]store.NodeBucket{}, pHost: map[int64]store.HostBucket{},
		todayNodes: map[string]store.NodeBucket{}}
}

func hourOf(t time.Time) int64 { return t.Unix() / 3600 * 3600 }

func localDate(t time.Time) string { return t.In(time.Local).Format("2006-01-02") }

func localMidnight(t time.Time) time.Time {
	lt := t.In(time.Local)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, time.Local)
}

// loadState reads the counter state of the last flush once per process.
func (a *trafficAcc) loadState(ctx context.Context) {
	a.mu.Lock()
	loaded := a.stateLoaded
	a.mu.Unlock()
	if loaded || a.st == nil {
		return
	}
	st, ok, err := a.st.TrafficState(ctx)
	if err != nil {
		return // retried on the next poll
	}
	a.mu.Lock()
	if !a.stateLoaded {
		a.saved, a.savedOK, a.stateLoaded = st, ok, true
	}
	a.mu.Unlock()
}

// ensureToday rebuilds the today totals when the local date changed (and
// once at start): persisted hours since local midnight plus pending.
func (a *trafficAcc) ensureToday(ctx context.Context, now time.Time) {
	date := localDate(now)
	a.mu.Lock()
	same := a.todayDate == date
	a.mu.Unlock()
	if same || a.st == nil {
		return
	}
	// flushMu: no flush may move pending into the DB between the two reads.
	a.flushMu.Lock()
	defer a.flushMu.Unlock()
	mid := localMidnight(now)
	gw, err := a.st.GatewayTrafficSince(ctx, mid)
	if err != nil {
		return
	}
	rx, tx, err := a.st.HostTrafficSince(ctx, mid)
	if err != nil {
		return
	}
	// NodeTrafficTotals' from is exact; align it to the midnight hour like
	// the other two (hour buckets are UTC hours).
	nodes, err := a.st.NodeTrafficTotals(ctx, time.Unix(hourOf(mid), 0), now.Add(24*time.Hour))
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	h0 := hourOf(mid)
	for h, b := range a.pGw {
		if h >= h0 {
			gw.Add(b)
		}
	}
	for k, b := range a.pNodes {
		if k.Hour >= h0 {
			x := nodes[k.Ref]
			x.Add(b)
			nodes[k.Ref] = x
		}
	}
	for h, b := range a.pHost {
		if h >= h0 {
			rx += b.RX
			tx += b.TX
		}
	}
	a.todayDate, a.todayGw, a.todayNodes, a.todayHost = date, gw, nodes, [2]int64{rx, tx}
}

// record accounts one successful poll. It reports whether the hour bucket
// rolled over (the caller then flushes).
func (a *trafficAcc) record(ctx context.Context, now time.Time, upTotal, downTotal int64, nconns int, p *trafficPoll) (rolled bool) {
	a.loadState(ctx)
	a.ensureToday(ctx, now)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := [2]int64{max(upTotal, 0), max(downTotal, 0)}
	var d [2]int64
	reset := false // sing-box restarted: closed connections explain nothing
	switch {
	case a.gwPrevOK:
		if cur[0] >= a.gwPrev[0] && cur[1] >= a.gwPrev[1] {
			d = [2]int64{cur[0] - a.gwPrev[0], cur[1] - a.gwPrev[1]}
		} else {
			d = cur // sing-box restarted: everything since is new
			reset = true
		}
	case a.savedOK && a.saved.GwOK:
		// First poll of this process: bridge from the last flush.
		if a.saved.GwUp <= cur[0] && a.saved.GwDown <= cur[1] {
			d = [2]int64{cur[0] - a.saved.GwUp, cur[1] - a.saved.GwDown}
		} else {
			d = cur
		}
	}
	a.gwPrev, a.gwPrevOK = cur, true
	el := 0.0
	if !a.prevAt.IsZero() {
		el = now.Sub(a.prevAt).Seconds()
	}
	a.prevAt = now
	rate := func(v int64) int64 {
		if el <= 0 {
			return 0
		}
		return int64(float64(v) / el)
	}

	var attributed [2]int64
	if p != nil {
		attributed = [2]int64{p.direct[0] + p.proxied[0], p.direct[1] + p.proxied[1]}
	} else {
		p = newTrafficPoll(nil)
	}
	resid := [2]int64{max(d[0]-attributed[0], 0), max(d[1]-attributed[1], 0)}
	pollRated := p.rated && el > 0
	p.el = el
	if pollRated && !reset && resid != ([2]int64{}) {
		// the last bytes of connections closed since the previous poll
		p.deviceShares = split(resid, p.vanishedDevs)
		for ref, b := range split(resid, p.vanishedRefs) {
			p.credit(model.OutboundRef(ref), b[0], b[1])
		}
		attributed = [2]int64{p.direct[0] + p.proxied[0], p.direct[1] + p.proxied[1]}
		resid = [2]int64{max(d[0]-attributed[0], 0), max(d[1]-attributed[1], 0)}
	}

	a.available = true
	a.polledAt = now
	a.conns = nconns
	a.rate = [2]int64{rate(d[0]), rate(d[1])}
	a.split = [3][2]int64{}
	a.unattr = [2]int64{}
	if pollRated {
		a.split[0] = [2]int64{rate(p.direct[0]), rate(p.direct[1])}
		a.split[1] = [2]int64{rate(p.proxied[0]), rate(p.proxied[1])}
	}
	a.split[2] = [2]int64{max(a.rate[0]-a.split[0][0]-a.split[1][0], 0), max(a.rate[1]-a.split[0][1]-a.split[1][1], 0)}
	a.unattr = [2]int64{rate(resid[0]), rate(resid[1])}
	live := make(map[string]nodeLiveState, len(p.nodes))
	for ref, n := range p.nodes {
		ls := nodeLiveState{conns: n.conns, isRelay: strings.HasPrefix(ref, "relay:")}
		if pollRated {
			ls.rate = [2]int64{rate(n.up), rate(n.down)}
			ls.hopRate = [2]int64{rate(n.hopUp), rate(n.hopDn)}
		}
		ls.hasHop = n.hopUp+n.hopDn > 0
		live[ref] = ls
	}
	a.live = live

	h := hourOf(now)
	gb := store.GatewayBucket{Up: d[0], Down: d[1], DirectUp: p.direct[0], DirectDown: p.direct[1], ProxiedUp: p.proxied[0], ProxiedDown: p.proxied[1]}
	if gb != (store.GatewayBucket{}) {
		x := a.pGw[h]
		x.Add(gb)
		a.pGw[h] = x
		a.todayGw.Add(gb)
	}
	addNode := func(ref string, b store.NodeBucket) {
		if b == (store.NodeBucket{}) {
			return
		}
		k := store.NodeHourKey{Ref: ref, Hour: h}
		x := a.pNodes[k]
		x.Add(b)
		a.pNodes[k] = x
		t := a.todayNodes[ref]
		t.Add(b)
		a.todayNodes[ref] = t
	}
	for ref, n := range p.nodes {
		addNode(ref, store.NodeBucket{Up: n.up, Down: n.down, HopUp: n.hopUp, HopDown: n.hopDn})
	}
	addNode(refUnattributed, store.NodeBucket{Up: resid[0], Down: resid[1]})
	rolled = a.lastHour != 0 && h != a.lastHour
	a.lastHour = h
	return rolled
}

// fail records a failed poll: no live data, counters kept so the next
// success is exact.
func (a *trafficAcc) fail() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.available = false
	a.rate, a.split, a.unattr, a.conns = [2]int64{}, [3][2]int64{}, [2]int64{}, 0
	a.live = map[string]nodeLiveState{}
}

// flush writes pending deltas and the matching counter state in one
// transaction. On error the deltas stay pending (merged with new ones).
func (a *trafficAcc) flush(ctx context.Context) error {
	if a.st == nil {
		return nil
	}
	a.flushMu.Lock()
	defer a.flushMu.Unlock()
	a.mu.Lock()
	b := store.TrafficBatch{Gateway: a.pGw, Nodes: a.pNodes, Host: a.pHost}
	st := store.TrafficState{GwUp: a.gwPrev[0], GwDown: a.gwPrev[1], GwOK: a.gwPrevOK, At: a.now().UTC()}
	if !a.gwPrevOK && a.savedOK {
		st.GwUp, st.GwDown, st.GwOK = a.saved.GwUp, a.saved.GwDown, a.saved.GwOK
	}
	a.host.fillState(&st, a.saved, a.savedOK)
	write := a.stateLoaded && (!b.Empty() || st.GwOK || st.HostOK)
	a.pGw, a.pNodes, a.pHost = map[int64]store.GatewayBucket{}, map[store.NodeHourKey]store.NodeBucket{}, map[int64]store.HostBucket{}
	a.mu.Unlock()
	if !write {
		a.mu.Lock()
		a.mergePending(b)
		a.mu.Unlock()
		return nil
	}
	if err := a.st.AddTraffic(ctx, b, &st); err != nil {
		a.mu.Lock()
		a.mergePending(b)
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.saved, a.savedOK = st, true
	a.mu.Unlock()
	return nil
}

// mergePending adds b back into pending. Must hold mu.
func (a *trafficAcc) mergePending(b store.TrafficBatch) {
	for h, x := range b.Gateway {
		y := a.pGw[h]
		y.Add(x)
		a.pGw[h] = y
	}
	for k, x := range b.Nodes {
		y := a.pNodes[k]
		y.Add(x)
		a.pNodes[k] = y
	}
	for h, x := range b.Host {
		y := a.pHost[h]
		y.RX += x.RX
		y.TX += x.TX
		if x.Iface != "" {
			y.Iface = x.Iface
		}
		a.pHost[h] = y
	}
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func (a *trafficAcc) gatewayLive(intervalSec int) gatewayLive {
	a.mu.Lock()
	defer a.mu.Unlock()
	g := gatewayLive{Available: a.available, PolledAt: optTime(a.polledAt), IntervalSec: intervalSec,
		Connections: a.conns, Today: upDown{a.todayGw.Up, a.todayGw.Down}}
	if a.gwPrevOK {
		g.SinceStart = upDown{a.gwPrev[0], a.gwPrev[1]}
	}
	if !a.available {
		return g
	}
	g.UpRate, g.DownRate = a.rate[0], a.rate[1]
	g.Split.Direct = rateJSON{a.split[0][0], a.split[0][1]}
	g.Split.Proxied = rateJSON{a.split[1][0], a.split[1][1]}
	g.Split.Other = rateJSON{a.split[2][0], a.split[2][1]}
	return g
}

func (a *trafficAcc) nodesLive(intervalSec int) nodesLive {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := nodesLive{Available: a.available, PolledAt: optTime(a.polledAt), IntervalSec: intervalSec, Nodes: map[string]nodeLiveStat{}}
	ut := a.todayNodes[refUnattributed]
	out.Unattributed.Today = upDown{ut.Up, ut.Down}
	if a.available {
		out.Unattributed.UpRate, out.Unattributed.DownRate = a.unattr[0], a.unattr[1]
	}
	refs := map[string]bool{}
	for ref := range a.todayNodes {
		refs[ref] = true
	}
	if a.available {
		for ref := range a.live {
			refs[ref] = true
		}
	}
	delete(refs, refUnattributed)
	for ref := range refs {
		t := a.todayNodes[ref]
		st := nodeLiveStat{Today: upDown{t.Up, t.Down}}
		ls := a.live[ref]
		if a.available {
			st.Connections, st.UpRate, st.DownRate = ls.conns, ls.rate[0], ls.rate[1]
		}
		if strings.HasPrefix(ref, "relay:") && (t.HopUp+t.HopDown > 0 || ls.hasHop) {
			st.Hop = &hopLive{Today: upDown{t.HopUp, t.HopDown}}
			if a.available {
				st.Hop.UpRate, st.Hop.DownRate = ls.hopRate[0], ls.hopRate[1]
			}
		}
		out.Nodes[ref] = st
	}
	return out
}

// todaySnapshot returns copies of the today totals.
func (a *trafficAcc) todaySnapshot() (store.GatewayBucket, map[string]store.NodeBucket, [2]int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	nodes := make(map[string]store.NodeBucket, len(a.todayNodes))
	for k, v := range a.todayNodes {
		nodes[k] = v
	}
	return a.todayGw, nodes, a.todayHost
}

// pendingCopy returns a copy of the unflushed deltas.
func (a *trafficAcc) pendingCopy() store.TrafficBatch {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := store.TrafficBatch{Gateway: map[int64]store.GatewayBucket{}, Nodes: map[store.NodeHourKey]store.NodeBucket{}, Host: map[int64]store.HostBucket{}}
	for k, v := range a.pGw {
		b.Gateway[k] = v
	}
	for k, v := range a.pNodes {
		b.Nodes[k] = v
	}
	for k, v := range a.pHost {
		b.Host[k] = v
	}
	return b
}

// ---------------------------------------------------------------------------
// config cache (devices and node -> relay map for the 2 s poll)
// ---------------------------------------------------------------------------

type cfgCache struct {
	mu      sync.Mutex
	gen     uint64
	at      time.Time
	ok      bool
	devices []model.Device // ascending id
	relayOf map[int64]int64
}

// bumpCfg invalidates the config cache (devices / nodes changed).
func (s *Server) bumpCfg() { s.cfgGen.Add(1) }

// cachedCfg returns the devices (ascending id) and the node -> relay map,
// re-read when the config generation changed or after cfgCacheTTL.
func (s *Server) cachedCfg(ctx context.Context) ([]model.Device, map[int64]int64, error) {
	c := &s.cfgCache
	c.mu.Lock()
	defer c.mu.Unlock()
	gen := s.cfgGen.Load()
	if c.ok && c.gen == gen && time.Since(c.at) < cfgCacheTTL {
		return c.devices, c.relayOf, nil
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(devs, func(a, b model.Device) int { return cmp.Compare(a.ID, b.ID) })
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	relayOf := map[int64]int64{}
	for _, n := range nodes {
		if n.RelayID != nil {
			relayOf[n.ID] = *n.RelayID
		}
	}
	c.devices, c.relayOf, c.gen, c.at, c.ok = devs, relayOf, gen, time.Now(), true
	return devs, relayOf, nil
}

// flushTraffic flushes pending traffic and re-evaluates this host's quota.
func (s *Server) flushTraffic(ctx context.Context) {
	if err := s.traffic.flush(ctx); err != nil {
		s.log.Warn("traffic: flush", "err", err)
		return
	}
	s.quotaMu.Lock()
	s.evaluateHostQuota(ctx)
	s.quotaMu.Unlock()
	s.publishAlertsIfChanged(ctx)
}

// FlushTraffic takes a final host sample and flushes pending traffic. main
// calls it after the HTTP server stopped.
func (s *Server) FlushTraffic(ctx context.Context) {
	s.sampleHost(ctx)
	if err := s.traffic.flush(ctx); err != nil {
		s.log.Warn("traffic: final flush", "err", err)
	}
}

// ---------------------------------------------------------------------------
// REST
// ---------------------------------------------------------------------------

func (s *Server) handleTrafficLive(w http.ResponseWriter, r *http.Request) {
	if f := r.URL.Query().Get("fast"); f == "1" || f == "true" {
		s.renewActivityFast()
	}
	iv := s.activityIntervalSec()
	writeJSON(w, http.StatusOK, map[string]any{"gateway": s.traffic.gatewayLive(iv), "nodes": s.traffic.nodesLive(iv)})
}

func (s *Server) handleTrafficGateway(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	rg := parseRange(r.URL.Query().Get("range"), now)
	pts, err := s.st.GatewayTraffic(ctx, rg.From, rg.To, rg.Step)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	pend := s.traffic.pendingCopy()
	by := map[int64]int{}
	for i, p := range pts {
		by[p.At.Unix()] = i
	}
	for h, b := range pend.Gateway {
		if h < rg.From.Unix() || h >= rg.To.Unix() {
			continue
		}
		k := h / rg.Step * rg.Step
		i, ok := by[k]
		if !ok {
			pts = append(pts, store.GatewayTrafficPoint{At: time.Unix(k, 0).UTC()})
			i = len(pts) - 1
			by[k] = i
		}
		pts[i].Add(b)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
	var rangeT upDown
	for _, p := range pts {
		rangeT.Up += p.Up
		rangeT.Down += p.Down
	}
	today, _, _ := s.traffic.todaySnapshot()
	lt := now.In(time.Local)
	month := time.Date(lt.Year(), lt.Month(), 1, 0, 0, 0, 0, time.Local)
	mb, err := s.st.GatewayTrafficSince(ctx, month)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	for h, b := range pend.Gateway {
		if h >= hourOf(month) {
			mb.Add(b)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"step": rg.Step, "from": rg.From, "to": rg.To, "points": pts,
		"totals": map[string]upDown{"range": rangeT, "today": {today.Up, today.Down}, "month": {mb.Up, mb.Down}}})
}

type nodeTrafficRow struct {
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // node | relay | direct | unattributed
	Deleted  bool   `json:"deleted"`
	ServerID *int64 `json:"serverId"`
	Up       int64  `json:"up"`
	Down     int64  `json:"down"`
	HopUp    int64  `json:"hopUp"`
	HopDown  int64  `json:"hopDown"`
	Today    upDown `json:"today"`
}

// validTrafficRef reports whether ref is a ref traffic is kept under.
func validTrafficRef(ref string) bool {
	if ref == refDirect || ref == refUnattributed {
		return true
	}
	r := model.OutboundRef(ref)
	if _, ok := r.NodeID(); ok {
		return true
	}
	_, ok := r.RelayID()
	return ok
}

// trafficNames labels refs: node and relay names, 直连, 短连接 / 未归属,
// and deleted ones by id.
func (s *Server) trafficNames(ctx context.Context) func(ref string) (name, kind string, deleted bool, serverID *int64) {
	nodes, _ := s.st.ListNodes(ctx)
	rls, _ := s.st.ListRelays(ctx)
	nn := map[int64]model.Node{}
	for _, n := range nodes {
		nn[n.ID] = n
	}
	rn := map[int64]string{}
	for _, r := range rls {
		rn[r.ID] = r.Name
	}
	return func(ref string) (string, string, bool, *int64) {
		switch ref {
		case refDirect:
			return "直连", "direct", false, nil
		case refUnattributed:
			return "短连接 / 未归属", "unattributed", false, nil
		}
		r := model.OutboundRef(ref)
		if id, ok := r.NodeID(); ok {
			if n, ok := nn[id]; ok {
				return n.Name, "node", false, n.ServerID
			}
			return "已删除的节点 #" + strconv.FormatInt(id, 10), "node", true, nil
		}
		if id, ok := r.RelayID(); ok {
			if name, ok := rn[id]; ok {
				return name, "relay", false, &id
			}
			return "已删除的服务器 #" + strconv.FormatInt(id, 10), "relay", true, nil
		}
		return ref, "node", true, nil
	}
}

func (s *Server) handleTrafficNodes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rg := parseRange(r.URL.Query().Get("range"), s.now())
	tot, err := s.st.NodeTrafficTotals(ctx, rg.From, rg.To)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	for k, b := range s.traffic.pendingCopy().Nodes {
		if k.Hour >= rg.From.Unix() && k.Hour < rg.To.Unix() {
			x := tot[k.Ref]
			x.Add(b)
			tot[k.Ref] = x
		}
	}
	_, today, _ := s.traffic.todaySnapshot()
	refs := map[string]bool{}
	for k := range tot {
		refs[k] = true
	}
	for k := range today {
		refs[k] = true
	}
	label := s.trafficNames(ctx)
	rows := []nodeTrafficRow{}
	for ref := range refs {
		b, t := tot[ref], today[ref]
		if b == (store.NodeBucket{}) && t == (store.NodeBucket{}) {
			continue
		}
		name, kind, del, sid := label(ref)
		rows = append(rows, nodeTrafficRow{Ref: ref, Name: name, Kind: kind, Deleted: del, ServerID: sid,
			Up: b.Up, Down: b.Down, HopUp: b.HopUp, HopDown: b.HopDown, Today: upDown{t.Up, t.Down}})
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].Up+rows[i].Down, rows[j].Up+rows[j].Down
		if a != b {
			return a > b
		}
		return rows[i].Ref < rows[j].Ref
	})
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.From, "to": rg.To, "rows": rows})
}

func (s *Server) handleTrafficNodeSeries(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("ref")
	if !validTrafficRef(ref) {
		writeError(w, http.StatusBadRequest, "无效的节点")
		return
	}
	ctx := r.Context()
	rg := parseRange(r.URL.Query().Get("range"), s.now())
	pts, err := s.st.NodeTrafficSeries(ctx, ref, rg.From, rg.To, rg.Step)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	by := map[int64]int{}
	for i, p := range pts {
		by[p.At.Unix()] = i
	}
	for k, b := range s.traffic.pendingCopy().Nodes {
		if k.Ref != ref || k.Hour < rg.From.Unix() || k.Hour >= rg.To.Unix() {
			continue
		}
		at := k.Hour / rg.Step * rg.Step
		i, ok := by[at]
		if !ok {
			pts = append(pts, store.NodeTrafficPoint{At: time.Unix(at, 0).UTC()})
			i = len(pts) - 1
			by[at] = i
		}
		pts[i].Add(b)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
	writeJSON(w, http.StatusOK, map[string]any{"step": rg.Step, "points": pts})
}
