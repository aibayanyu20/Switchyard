package api

// 连接 page (v0.32, docs/API.md "Connections"): which connection uses the
// upload / download right now (连接), the ones that ended (已结束) and every
// request sing-box routed (请求日志).
//
// Nothing here talks to sing-box on its own: the live list is the body the
// activity poller (RunActivityPoller) already reads from the Clash API
// GET /connections, and the request log is fed by the one /logs reader of
// 待处理请求 (RunRequestLog). While the page asks (GET /api/connections) the
// poller runs every connFastEvery (1 s) instead of 10 s; the lease lapses
// connLease (60 s) after the last ask.
//
// 已结束 and 请求日志 live in memory in bounded rings that a restart clears
// (the live tabs). They are recorded while the page is open, and in the
// background too unless the user switched that off (store.ConnLogSettings).
// With 长期保存 on, every recorded row is also handed to the day files of
// internal/connlog (connhistory.go), at the moment it is recorded.
// Hosts are never logged (they say which sites people visit).

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/connlog"
	"switchyard/internal/model"
	"switchyard/internal/reqlog"
	"switchyard/internal/store"
)

const (
	connFastInterval = time.Second      // poll cadence while the page asks
	connLeaseTime    = 60 * time.Second // how long one ask keeps it
	// connWantCheck: how often a running /logs reader checks that someone
	// still wants it (待处理请求, background recording or an open page).
	connWantCheck = 5 * time.Second

	maxLiveConns    = 8192 // connections tracked per poll; more are left out
	maxClosedConns  = 2000 // 已结束 ring
	closedKept      = time.Hour
	maxLogRows      = 5000 // 请求日志 ring
	maxConnRows     = 5000 // rows of one response
	defConnRows     = 1000
	defClosedRows   = 500
	defLogRows      = 500
	maxCloseIDs     = 500
	connCloseTime   = 3 * time.Second
	maxConnHost     = 253
	maxConnRule     = 400
	maxConnChains   = 4
	maxConnChainLen = 64
	maxConnError    = 300
	maxConnQuery    = 200
	connNamesTTL    = 5 * time.Second
	connEndExact    = 2 * time.Second
)

// reConnID: a Clash API connection id (sing-box: a UUID).
var reConnID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// connEntry is one live connection as the last poll saw it, with the
// attribution of that poll. Names of nodes / relays are resolved when read.
type connEntry struct {
	id      string
	start   time.Time
	seenAt  time.Time // the last poll that saw it
	devID   int64     // 0 = no device
	devName string    // the device's name at that poll
	path    string    // proxy | gateway | other
	src     string    // client address ("" = unknown)
	network string
	host    string
	ip      string
	port    int
	rule    string // as sing-box prints it, " => action" included
	tag     string // outbound tag the bytes leave through (outboundTag)
	chains  []string
	up      int64
	down    int64
	// rates in bytes/s over the window since the poll before; rated is
	// false on the first poll that saw the connection
	upRate, downRate int64
	rated            bool
}

type closedEntry struct {
	seq uint64
	end time.Time
	connEntry
}

// logEntry is one line of the request log.
type logEntry struct {
	seq     uint64
	at      time.Time
	devID   int64
	devName string
	src     string
	network string
	host    string
	ip      string
	port    int
	rule    string // without the action
	tag     string // outbound tag; "block" for a reject
	result  string // proxy | direct | block | failed
	err     string
}

// ring keeps the last max items, oldest first.
type ring[T any] struct {
	buf  []T
	head int // index of the oldest once full
	max  int
}

func (r *ring[T]) push(x T) {
	if len(r.buf) < r.max {
		r.buf = append(r.buf, x)
		return
	}
	r.buf[r.head] = x
	r.head = (r.head + 1) % r.max
}

func (r *ring[T]) len() int { return len(r.buf) }

// at returns the i-th oldest item.
func (r *ring[T]) at(i int) T { return r.buf[(r.head+i)%len(r.buf)] }

func (r *ring[T]) reset() { r.buf, r.head = nil, 0 }

// keep drops the items keep reports false for, order kept.
func (r *ring[T]) keep(ok func(T) bool) {
	out := make([]T, 0, len(r.buf))
	for i := range r.len() {
		if x := r.at(i); ok(x) {
			out = append(out, x)
		}
	}
	r.buf, r.head = out, 0
}

// connTracker is the state behind the 连接 page.
type connTracker struct {
	mu        sync.Mutex
	polled    bool
	available bool
	reason    string
	polledAt  time.Time
	failed    bool // the last poll failed (live is what the one before saw)
	live      map[string]*connEntry
	truncated bool // the last poll had more than maxLiveConns
	closed    ring[closedEntry]
	closedSeq uint64
	pruned    time.Time
	log       ring[logEntry]
	logSeq    uint64
	// epoch names this process's rings: a page that kept rows from before a
	// restart is told to start over even when the new seq has passed its
	// cursor
	epoch string
	// sink gets every row the rings get, at the same moment (长期保存;
	// nil = none). Called under mu: it must not block.
	sink connSink
}

// connSink receives the recorded rows (connhistory.go).
type connSink interface {
	closed(c closedEntry)
	request(l logEntry)
}

func newConnTracker() *connTracker {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return &connTracker{live: map[string]*connEntry{}, epoch: hex.EncodeToString(b[:]),
		closed: ring[closedEntry]{max: maxClosedConns}, log: ring[logEntry]{max: maxLogRows}}
}

// connLogSwitch caches store.ConnLogSettings (record mirrors cfg.Record).
// A store error is warned about once; the default is used and read again
// after connLogRetry.
type connLogSwitch struct {
	mu      sync.Mutex
	loaded  bool
	record  bool
	cfg     store.ConnLogSettings
	retryAt time.Time
	warned  bool
}

const connLogRetry = 30 * time.Second

func cutStr(s string, n int) string { return cut(strings.ToValidUTF8(s, ""), n) }

func addrString(s string) string {
	a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(s), "[]"))
	if err != nil {
		return ""
	}
	return a.Unmap().WithZone("").String()
}

func connPath(c clashConnection) string {
	switch {
	case c.captured():
		return string(model.PathGateway)
	case strings.HasPrefix(c.Metadata.Type, "direct/"):
		return "other"
	}
	return string(model.PathProxy)
}

// record stores one successful poll taken at now. owners: device username
// by connection id; devs: the devices by username; keepClosed: the
// connections that ended since go to 已结束.
func (t *connTracker) record(now time.Time, conns []clashConnection, owners map[string]string, devs map[string]model.Device, keepClosed bool) {
	// Every id of the body is still open, also the ones past maxLiveConns
	// that are not tracked (they must not show up in 已结束). Past the cap
	// the busiest are tracked.
	present := make(map[string]struct{}, len(conns))
	for _, c := range conns {
		if reConnID.MatchString(c.ID) {
			present[c.ID] = struct{}{}
		}
	}
	truncated := len(present) > maxLiveConns
	if truncated {
		conns = slices.Clone(conns)
		slices.SortStableFunc(conns, func(a, b clashConnection) int {
			return cmp.Compare(b.Upload+b.Download, a.Upload+a.Download)
		})
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	next := make(map[string]*connEntry, min(len(present), maxLiveConns))
	t.truncated = truncated
	for _, c := range conns {
		if !reConnID.MatchString(c.ID) {
			continue
		}
		if len(next) >= maxLiveConns {
			break
		}
		e := &connEntry{id: c.ID, start: c.Start.Time, seenAt: now, path: connPath(c),
			src: addrString(c.Metadata.SourceIP), network: cutStr(strings.ToLower(c.Metadata.Network), 8),
			host: cutStr(strings.ToLower(c.Metadata.Host), maxConnHost), ip: addrString(c.Metadata.DestinationIP),
			port: int(c.Metadata.DestinationPort), rule: cutStr(c.Rule, maxConnRule), tag: cutStr(c.outboundTag(), maxConnChainLen),
			up: max(c.Upload, 0), down: max(c.Download, 0)}
		for _, ch := range c.Chains {
			if len(e.chains) == maxConnChains {
				break
			}
			e.chains = append(e.chains, cutStr(ch, maxConnChainLen))
		}
		if u, ok := owners[c.ID]; ok {
			if d, ok := devs[u]; ok {
				e.devID, e.devName = d.ID, d.Name
			}
		}
		if p, ok := t.live[c.ID]; ok {
			if e.start.IsZero() {
				e.start = p.start
			}
			if el := now.Sub(p.seenAt).Seconds(); el > 0 {
				e.upRate = int64(float64(max(e.up-p.up, 0)) / el)
				e.downRate = int64(float64(max(e.down-p.down, 0)) / el)
				e.rated = true
			}
		}
		if e.start.IsZero() || e.start.After(now) {
			e.start = now
		}
		next[c.ID] = e
	}
	if keepClosed {
		var gone []*connEntry
		for id, p := range t.live {
			if _, still := present[id]; !still {
				gone = append(gone, p)
			}
		}
		// oldest first, so the newest ends up last in the ring
		slices.SortFunc(gone, func(a, b *connEntry) int {
			return cmp.Or(a.start.Compare(b.start), cmp.Compare(a.id, b.id))
		})
		for _, p := range gone {
			t.closedSeq++
			c := closedEntry{seq: t.closedSeq, end: t.endOf(p, now), connEntry: *p}
			t.closed.push(c)
			if t.sink != nil {
				t.sink.closed(c)
			}
		}
	}
	t.live = next
	t.polled, t.available, t.reason, t.failed = true, true, "", false
	t.polledAt = now
	if now.Sub(t.pruned) >= time.Minute {
		t.pruned = now
		cutoff := now.Add(-closedKept)
		if t.closed.len() > 0 && t.closed.at(0).end.Before(cutoff) {
			t.closed.keep(func(c closedEntry) bool { return !c.end.Before(cutoff) })
		}
	}
}

// endOf estimates when p ended: it was seen alive at p.seenAt and was gone
// at now. Up to connEndExact apart (the page is open) that is now; with the
// 10 s background cadence the middle (at most half a poll off instead of a
// whole one). After a failed poll: when it was last seen alive.
func (t *connTracker) endOf(p *connEntry, now time.Time) time.Time {
	gap := now.Sub(p.seenAt)
	switch {
	case t.failed:
		return p.seenAt
	case gap <= connEndExact:
		return now
	}
	return p.seenAt.Add(gap / 2).Truncate(time.Millisecond)
}

// fail records a poll that could not read the connection list. The last
// list is kept to tell later which of its connections ended.
func (t *connTracker) fail(reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.polled, t.available, t.reason, t.failed = true, false, reason, true
}

// addLog appends one request-log line.
func (t *connTracker) addLog(e logEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.logSeq++
	e.seq = t.logSeq
	t.log.push(e)
	if t.sink != nil {
		t.sink.request(e)
	}
}

// isLive reports whether the last poll saw connection id; readable is
// false while the list cannot be read (sing-box restarting: its ids may be
// gone, and sing-box answers 204 for an unknown id too).
func (t *connTracker) isLive(id string) (live, readable bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, live = t.live[id]
	return live, t.available
}

// ---------------------------------------------------------------------------
// names
// ---------------------------------------------------------------------------

type connNode struct {
	name  string
	relay int64 // 0 = dialled directly
}

// connNames resolves ids to the names the panel shows.
type connNames struct {
	st      model.Settings
	devices map[int64]string
	nodes   map[int64]connNode
	relays  map[int64]string
}

type connNamesCache struct {
	mu  sync.Mutex
	gen uint64
	at  time.Time
	n   *connNames
}

// connNames returns the names, re-read when the config changed or after
// connNamesTTL. The store is read without the request's context (a page
// that goes away must not leave empty names behind). On a store error the
// names read before are kept (and asked again next time); with none yet,
// what could be read is returned and not cached.
func (s *Server) connNames(ctx context.Context) *connNames {
	n, _ := s.connNamesOK(ctx)
	return n
}

// connNamesOK is connNames; ok false: nothing could be read (the names are
// incomplete).
func (s *Server) connNamesOK(ctx context.Context) (*connNames, bool) {
	c := &s.connNameCache
	c.mu.Lock()
	defer c.mu.Unlock()
	gen := s.cfgGen.Load()
	if c.n != nil && c.gen == gen && time.Since(c.at) < connNamesTTL {
		return c.n, true
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n := &connNames{devices: map[int64]string{}, nodes: map[int64]connNode{}, relays: map[int64]string{}}
	st, err := s.st.GetSettings(ctx)
	n.st = st
	devs, err2 := s.st.ListDevices(ctx)
	for _, d := range devs {
		n.devices[d.ID] = d.Name
	}
	nodes, err3 := s.st.ListNodes(ctx)
	for _, x := range nodes {
		cn := connNode{name: x.Name}
		if x.RelayID != nil {
			cn.relay = *x.RelayID
		}
		n.nodes[x.ID] = cn
	}
	rls, err4 := s.st.ListRelays(ctx)
	for _, r := range rls {
		n.relays[r.ID] = r.Name
	}
	if err := errors.Join(err, err2, err3, err4); err != nil {
		s.log.Debug("connections: names", "err", err)
		if c.n != nil {
			return c.n, true
		}
		return n, false
	}
	c.n, c.gen, c.at = n, gen, time.Now()
	return n, true
}

type connDevice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Missing (day view of 长期保存 only): the device was deleted since;
	// Name is the one it had.
	Missing bool `json:"missing,omitempty"`
}

// connRoute is where a connection leaves (线路).
type connRoute struct {
	// Kind: node | relay (a server used as the exit) | direct | block | other
	Kind string `json:"kind"`
	// Ref: node:<id> | relay:<id> | direct | block | other (the 线路 filter)
	Ref     string   `json:"ref"`
	NodeID  *int64   `json:"nodeId"`
	RelayID *int64   `json:"relayId"`
	Name    string   `json:"name"`
	ViaID   *int64   `json:"viaId"` // the node is dialled through this relay (经 X)
	ViaName string   `json:"viaName,omitempty"`
	Text    string   `json:"text"`              // Name, plus " 经 <ViaName>"
	Missing bool     `json:"missing,omitempty"` // the node / server is deleted (Name says so)
	Tag     string   `json:"tag,omitempty"`     // sing-box outbound tag
	Chains  []string `json:"chains,omitempty"`  // as the Clash API reports them
}

func routeRef(tag string) string {
	ref, ok := compiler.RefFromTag(tag)
	if !ok {
		return "other"
	}
	if ref.IsReject() {
		return string(model.OutboundBlock)
	}
	return string(ref)
}

func (n *connNames) route(tag string, chains []string) connRoute {
	r := connRoute{Ref: routeRef(tag), Tag: tag, Chains: chains}
	ref := model.OutboundRef(r.Ref)
	if id, ok := ref.NodeID(); ok {
		r.Kind, r.NodeID = "node", &id
		x, known := n.nodes[id]
		r.Name = x.name
		if !known {
			r.Name, r.Missing = "已删除的节点 #"+strconv.FormatInt(id, 10), true
		}
		if x.relay > 0 {
			via := x.relay
			r.ViaID = &via
			r.ViaName = n.relays[via]
			if r.ViaName == "" {
				r.ViaName = "#" + strconv.FormatInt(via, 10)
			}
		}
	} else if id, ok := ref.RelayID(); ok {
		r.Kind, r.RelayID = "relay", &id
		r.Name = n.relays[id]
		if r.Name == "" {
			r.Name, r.Missing = "已删除的服务器 #"+strconv.FormatInt(id, 10), true
		}
	} else {
		switch r.Ref {
		case string(model.OutboundDirect):
			r.Kind, r.Name = "direct", "直连"
		case string(model.OutboundBlock):
			r.Kind, r.Name = "block", "拦截"
		default:
			r.Kind, r.Name = "other", "其他"
			if strings.HasPrefix(tag, compiler.FailoverTagPrefix) {
				r.Name = "备用节点组"
			} else if tag == "" {
				r.Name = "未知"
			}
		}
	}
	r.Text = r.Name
	if r.ViaName != "" {
		r.Text += " 经 " + r.ViaName
	}
	return r
}

func (n *connNames) device(id int64, name string) *connDevice {
	if id <= 0 {
		return nil
	}
	return &connDevice{ID: id, Name: n.deviceName(id, name)}
}

// deviceName is the device's current name, else the one it had.
func (n *connNames) deviceName(id int64, name string) string {
	if cur, ok := n.devices[id]; ok {
		return cur
	}
	return name
}

// ruleLabel names a matched rule in words: 默认出口 for the source's
// fallback rule (or sing-box's final), else its rule sets and conditions.
func ruleLabel(rule string, st model.Settings) string {
	cond := rule
	if i := strings.LastIndex(cond, "=> "); i >= 0 {
		cond = cond[:i]
	}
	cond = strings.TrimSpace(cond)
	if cond == "" {
		return ""
	}
	if cond == "final" {
		return "默认出口"
	}
	if loopbackGuard(cond) {
		return "不让代理用户访问本机"
	}
	if _, inner, ok := strings.Cut(cond, " && "); ok {
		cond = inner
	}
	var parts []string
	add := func(s string) {
		if s != "" && !slices.Contains(parts, s) {
			parts = append(parts, s)
		}
	}
	other := false
	var network string
	for _, tok := range splitRule(cond) {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			other = true
			continue
		}
		v = strings.Trim(v, "[]")
		switch k {
		case "inbound", "auth_user", "source_ip_cidr", "source_mac_address":
		case "rule_set":
			for _, t := range strings.Fields(v) {
				add(setLabel(t, st))
			}
		case "domain", "domain_suffix", "domain_keyword", "domain_regex":
			add("网站 " + v)
		case "ip_cidr", "ip_is_private":
			add("IP " + v)
		case "port", "port_range":
			add("端口 " + v)
		case "protocol":
			add("协议 " + v)
		case "network":
			network = v
		default:
			other = true
		}
	}
	if len(parts) == 0 {
		switch {
		case network != "":
			parts = append(parts, strings.ToUpper(network))
		case !other && !strings.Contains(cond, "("):
			return "默认出口" // only who: the source's fallback rule
		default:
			return cut(cond, 80)
		}
	}
	return cut(strings.Join(parts, " · "), 120)
}

// loopbackGuard: the panel's own first rule of the proxy port (compiler:
// devices never reach the router host's loopback services).
func loopbackGuard(cond string) bool {
	var local, loop bool
	for _, tok := range splitRule(cond) {
		k, v, _ := strings.Cut(tok, "=")
		vals := strings.Fields(strings.Trim(v, "[]"))
		switch k {
		case "auth_user", "source_ip_cidr", "source_mac_address":
			return false
		case "domain":
			local = slices.Contains(vals, "localhost")
		case "ip_cidr":
			loop = slices.Contains(vals, "127.0.0.0/8")
		}
	}
	return local && loop
}

// ---------------------------------------------------------------------------
// leases and the recording switch
// ---------------------------------------------------------------------------

// connFast reports whether the 连接 page asked for the live list within
// the lease.
func (s *Server) connFast() bool { return s.now().UnixNano() < s.connFastUntil.Load() }

// connPageOpen reports whether any part of the 连接 page asked within the
// lease.
func (s *Server) connPageOpen() bool { return s.now().UnixNano() < s.connPageUntil.Load() }

// connRecording returns the background-recording switch (loaded once).
func (s *Server) connRecording() bool { return s.connLogCfg().Record }

// connLogCfg returns the 连接 page's recording settings (loaded once; the
// defaults while the store fails).
func (s *Server) connLogCfg() store.ConnLogSettings {
	c := &s.connLog
	c.mu.Lock()
	defer c.mu.Unlock()
	return s.connLogCfgLocked()
}

// connLogStored returns the settings and whether they were read from the
// store (read again now when not yet: no connLogRetry wait).
func (s *Server) connLogStored() (store.ConnLogSettings, bool) {
	c := &s.connLog
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		c.retryAt = time.Time{}
	}
	cfg := s.connLogCfgLocked()
	return cfg, c.loaded
}

// connLogCfgLocked is connLogCfg with s.connLog.mu held.
func (s *Server) connLogCfgLocked() store.ConnLogSettings {
	c := &s.connLog
	if !c.loaded && time.Now().After(c.retryAt) {
		cfg, err := s.st.GetConnLog(context.Background())
		if err != nil {
			if !c.warned {
				s.log.Warn("connection log settings", "err", err)
				c.warned = true
			}
			c.cfg, c.retryAt = cfg, time.Now().Add(connLogRetry) // the default meanwhile
			c.record = cfg.Record
		} else {
			c.loaded, c.cfg, c.record = true, cfg, cfg.Record
		}
	}
	cfg := c.cfg
	if cfg.HistoryDays == 0 { // never read (a test reset the cache)
		cfg = store.DefaultConnLog()
	}
	cfg.Record = c.record
	return cfg
}

// connWanted: 已结束 and 请求日志 are recorded now.
func (s *Server) connWanted() bool { return s.connPageOpen() || s.connRecording() }

// requestStreamWanted: the /logs reader has something to do.
func (s *Server) requestStreamWanted() bool {
	s.reqs.mu.Lock()
	on := s.reqs.cfg.Enabled
	s.reqs.mu.Unlock()
	return on || s.connWanted()
}

// wakeRequestStream starts the /logs reader when it is idle; a running one
// is left alone (it notices within connWantCheck when nobody wants it).
func (s *Server) wakeRequestStream() {
	select {
	case s.reqs.wake <- struct{}{}:
	default:
	}
}

// renewConnPage extends the page lease (and with fast the 1 s poll
// lease). A lease that starts wakes the poller, and an idle /logs reader.
// It never blocks.
func (s *Server) renewConnPage(fast bool) {
	now := s.now()
	until := now.Add(s.connLease).UnixNano()
	if prev := s.connPageUntil.Swap(until); now.UnixNano() >= prev {
		s.wakeRequestStream()
	}
	if !fast {
		return
	}
	if prev := s.connFastUntil.Swap(until); now.UnixNano() < prev {
		return
	}
	select {
	case s.actKick <- struct{}{}:
	default:
	}
}

// recordConns hands one successful poll to the 连接 page.
func (s *Server) recordConns(ctx context.Context, now time.Time, conns []clashConnection, owners map[string]string) {
	devs, _, err := s.cachedCfg(ctx)
	if err != nil {
		s.log.Debug("connections: devices", "err", err)
	}
	byUser := make(map[string]model.Device, len(devs))
	for _, d := range devs {
		byUser[d.Username] = d
	}
	s.conns.record(now, conns, owners, byUser, s.connWanted())
}

// ---------------------------------------------------------------------------
// the request log
// ---------------------------------------------------------------------------

// logRequest adds one request of the /logs stream to 请求日志. Only called
// from the stream's goroutine.
func (s *Server) logRequest(ctx context.Context, e reqlog.Event) {
	if !s.connWanted() {
		return
	}
	l := logEntry{at: s.now(), network: e.Network, host: cutStr(e.Host, maxConnHost), port: e.Port,
		rule: cutStr(e.Rule, maxConnRule), tag: cutStr(e.Outbound, maxConnChainLen)}
	if e.Source.IsValid() {
		l.src = e.Source.String()
	}
	if e.IP.IsValid() {
		l.ip = e.IP.String()
	}
	switch e.Kind {
	case reqlog.Blocked, reqlog.Unmatched:
		l.result, l.tag = "block", "block"
	case reqlog.Failed:
		l.result, l.err = "failed", cutStr(e.Error, maxConnError)
	default:
		l.result = "proxy"
		if e.Outbound == "direct" {
			l.result = "direct"
		}
	}
	if d, ok := s.logDevice(ctx, e); ok {
		l.devID, l.devName = d.ID, d.Name
	}
	s.conns.addLog(l)
}

// logDevice is the device a request of the log belongs to: by the matched
// rule's auth_user, else the proxy user of the inbound line (a rule that
// names nobody, like the loopback guard), the rule's MAC or address (exactly
// one of the device's); a request of the 旁路由 (tun, or an inbound the log
// did not name) else by the client's address, like the activity poller.
// Proxy-port requests are never attributed by address.
func (s *Server) logDevice(ctx context.Context, e reqlog.Event) (model.Device, bool) {
	devs, _, err := s.cachedCfg(ctx)
	if err != nil {
		return model.Device{}, false
	}
	find := func(is func(model.Device) bool) (model.Device, bool) {
		if i := slices.IndexFunc(devs, is); i >= 0 {
			return devs[i], true
		}
		return model.Device{}, false
	}
	switch {
	case e.User != "":
		return find(func(d model.Device) bool { return d.Username == e.User })
	case e.InboundUser != "":
		return find(func(d model.Device) bool { return d.Username == e.InboundUser })
	case e.RuleMAC != "":
		return find(func(d model.Device) bool { return d.MatchesSourceMAC(e.RuleMAC) })
	case e.RuleNet.IsValid():
		return find(func(d model.Device) bool {
			return slices.ContainsFunc(d.SourceIPs, func(x string) bool {
				p, err := model.SourcePrefix(x)
				return err == nil && p.Masked() == e.RuleNet
			})
		})
	case !e.Source.IsValid(), e.Inbound != "" && e.Inbound != "tun":
		return model.Device{}, false
	}
	c := s.reqs
	if c.neigh == nil || time.Since(c.neighAt) > neighbourRefresh {
		c.neigh, c.neighAt = s.host.newNeighbours(), time.Now()
	}
	g := &gatewayAttribution{neigh: c.neigh}
	for _, d := range devs {
		if d.GatewayIdentified() {
			g.devices = append(g.devices, d)
		}
	}
	u, ok := g.device(e.Source)
	if !ok {
		return model.Device{}, false
	}
	return find(func(d model.Device) bool { return d.Username == u })
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

// connRow is one connection of GET /api/connections and (with Seq / End)
// of GET /api/connections/closed.
type connRow struct {
	Seq         uint64      `json:"seq,omitempty"`
	ID          string      `json:"id"`
	Device      *connDevice `json:"device"`
	SourceIP    string      `json:"sourceIp"`
	Path        string      `json:"path"`
	Network     string      `json:"network"`
	Host        string      `json:"host"`
	IP          string      `json:"ip"`
	Port        int         `json:"port"`
	RuleLabel   string      `json:"ruleLabel"`
	Rule        string      `json:"rule"`
	Route       connRoute   `json:"route"`
	Start       time.Time   `json:"start"`
	End         *time.Time  `json:"end,omitempty"`
	DurationSec int64       `json:"durationSec"`
	Up          int64       `json:"up"`
	Down        int64       `json:"down"`
	UpRate      *int64      `json:"upRate"`
	DownRate    *int64      `json:"downRate"`
}

type connTotals struct {
	Count    int   `json:"count"`
	TCP      int   `json:"tcp"`
	UDP      int   `json:"udp"`
	Up       int64 `json:"up"`
	Down     int64 `json:"down"`
	UpRate   int64 `json:"upRate"`
	DownRate int64 `json:"downRate"`
}

// connFacet is one choice of a filter, with how many connections it has.
type connFacet struct {
	Value string `json:"value"` // device id | "none" ; route ref
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"` // routes: the route kind
	Count int    `json:"count"`
}

type connNetworks struct {
	TCP int `json:"tcp"`
	UDP int `json:"udp"`
}

// connFacets are the filter choices over every live connection (devices,
// 线路) and over the ones the device / 线路 / search filters keep (协议).
type connFacets struct {
	Devices  []connFacet  `json:"devices"`
	Routes   []connFacet  `json:"routes"`
	Networks connNetworks `json:"networks"`
}

// connTop is the device moving the most bytes now (a client with no
// device by its address).
type connTop struct {
	Device   *connDevice `json:"device"`
	SourceIP string      `json:"sourceIp"`
	DownRate int64       `json:"downRate"`
	UpRate   int64       `json:"upRate"`
	Count    int         `json:"count"`
}

type connListPayload struct {
	Available   bool       `json:"available"`
	Reason      string     `json:"reason,omitempty"`
	PolledAt    *time.Time `json:"polledAt"`
	IntervalSec int        `json:"intervalSec"`
	Recording   bool       `json:"recording"`
	Totals      connTotals `json:"totals"`
	Top         *connTop   `json:"top"`
	Facets      connFacets `json:"facets"`
	Matched     int        `json:"matched"`
	Truncated   bool       `json:"truncated"`
	Connections []connRow  `json:"connections"`
}

func (n *connNames) row(e *connEntry, now time.Time) connRow {
	r := connRow{ID: e.id, Device: n.device(e.devID, e.devName), SourceIP: e.src, Path: e.path, Network: e.network,
		Host: e.host, IP: e.ip, Port: e.port, RuleLabel: ruleLabel(e.rule, n.st), Rule: e.rule,
		Route: n.route(e.tag, e.chains), Start: e.start.UTC(), DurationSec: int64(max(now.Sub(e.start), 0) / time.Second),
		Up: e.up, Down: e.down}
	if e.rated {
		up, down := e.upRate, e.downRate
		r.UpRate, r.DownRate = &up, &down
	}
	return r
}

// connFilter is the query of the list endpoints.
type connFilter struct {
	device  int64 // -1 = any, 0 = no device
	route   string
	network string
	result  string
	q       string
}

func parseConnFilter(w http.ResponseWriter, r *http.Request, results bool) (connFilter, bool) {
	q := r.URL.Query()
	f := connFilter{device: -1, route: q.Get("route"), network: q.Get("network"), q: strings.ToLower(strings.TrimSpace(q.Get("q")))}
	switch d := q.Get("device"); d {
	case "":
	case "none", "0":
		f.device = 0
	default:
		id, err := strconv.ParseInt(d, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "设备参数无效")
			return f, false
		}
		f.device = id
	}
	if len(f.route) > 64 || len(f.q) > maxConnQuery {
		writeError(w, http.StatusBadRequest, "筛选条件过长")
		return f, false
	}
	if f.network != "" && f.network != "tcp" && f.network != "udp" {
		writeError(w, http.StatusBadRequest, "协议参数无效")
		return f, false
	}
	if results {
		f.result = q.Get("result")
		if f.result != "" && !slices.Contains([]string{"proxy", "direct", "block", "failed"}, f.result) {
			writeError(w, http.StatusBadRequest, "结果参数无效")
			return f, false
		}
	}
	return f, true
}

// connKeys is what the filters look at in one row.
type connKeys struct {
	devID                                          int64
	devName, route, src, host, ip, network, result string
	port                                           int
}

// matchBase applies the device, 线路, result and search filters.
func (f connFilter) matchBase(k connKeys) bool {
	if f.device >= 0 && k.devID != f.device {
		return false
	}
	if f.route != "" && k.route != f.route {
		return false
	}
	if f.result != "" && k.result != f.result {
		return false
	}
	if f.q != "" {
		hit := strings.Contains(k.host, f.q) || strings.Contains(k.ip, f.q) || strings.Contains(k.src, f.q) ||
			strings.Contains(strings.ToLower(k.devName), f.q)
		if !hit && k.port > 0 && strings.Contains(f.q, ":") {
			// the target as the page shows it: host:port, [v6]:port
			hit = strings.Contains(net.JoinHostPort(cmp.Or(k.host, k.ip), strconv.Itoa(k.port)), f.q)
		}
		if !hit {
			return false
		}
	}
	return true
}

// match is matchBase plus the 协议 filter.
func (f connFilter) match(k connKeys) bool {
	return (f.network == "" || k.network == f.network) && f.matchBase(k)
}

func (n *connNames) entryKeys(e *connEntry) connKeys {
	return connKeys{devID: e.devID, devName: n.deviceName(e.devID, e.devName), route: routeRef(e.tag), src: e.src,
		host: e.host, ip: e.ip, network: e.network, port: e.port}
}

// queryInt reads an optional non-negative integer parameter.
func queryInt(w http.ResponseWriter, r *http.Request, name string, def, hi int64) (int64, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		writeError(w, http.StatusBadRequest, "参数 "+name+" 无效")
		return 0, false
	}
	return min(n, hi), true
}

// connSortKey is the value a live connection is sorted by; ok false (a
// rate not known yet) sorts last in either order.
var connSortKeys = map[string]func(e *connEntry) (v int64, ok bool){
	"downRate": func(e *connEntry) (int64, bool) { return e.downRate, e.rated },
	"upRate":   func(e *connEntry) (int64, bool) { return e.upRate, e.rated },
	"down":     func(e *connEntry) (int64, bool) { return e.down, true },
	"up":       func(e *connEntry) (int64, bool) { return e.up, true },
	"duration": func(e *connEntry) (int64, bool) { return -e.start.UnixNano(), true }, // longest = oldest start
	"start":    func(e *connEntry) (int64, bool) { return e.start.UnixNano(), true },
}

// sortConnEntries sorts by key (descending unless asc); equal values by
// start time (older first), then id: the same order on every poll, like
// the page's own sort.
func sortConnEntries(es []*connEntry, key func(*connEntry) (int64, bool), asc bool) {
	slices.SortFunc(es, func(a, b *connEntry) int {
		x, xok := key(a)
		y, yok := key(b)
		if xok != yok {
			if xok {
				return -1
			}
			return 1
		}
		c := cmp.Compare(y, x)
		if asc {
			c = -c
		}
		return cmp.Or(c, a.start.Compare(b.start), cmp.Compare(a.id, b.id))
	})
}

func (s *Server) connUnavailable() string {
	if s.clash == "" {
		return "sing-box 没有运行"
	}
	return "正在读取连接…"
}

// handleConnections is GET /api/connections.
func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	f, ok := parseConnFilter(w, r, false)
	if !ok {
		return
	}
	limit, ok := queryInt(w, r, "limit", defConnRows, maxConnRows)
	if !ok {
		return
	}
	key, ok := connSortKeys[cmp.Or(r.URL.Query().Get("sort"), "downRate")]
	if !ok {
		writeError(w, http.StatusBadRequest, "排序参数无效")
		return
	}
	order := r.URL.Query().Get("order")
	if order != "" && order != "asc" && order != "desc" {
		writeError(w, http.StatusBadRequest, "排序参数无效")
		return
	}
	fast := r.URL.Query().Get("fast") != "0"
	s.renewConnPage(fast)
	now := s.now()
	names := s.connNames(r.Context())
	out := connListPayload{IntervalSec: s.activityIntervalSec(), Recording: s.connRecording(), Connections: []connRow{},
		Facets: connFacets{Devices: []connFacet{}, Routes: []connFacet{}}}
	// Entries are never changed once a poll stored them: the pointers are
	// read after the lock is released.
	var live []*connEntry
	t := s.conns
	t.mu.Lock()
	switch {
	case !t.polled:
		out.Reason = s.connUnavailable()
	case !t.available:
		out.Reason = t.reason
	default:
		out.Available = true
		out.PolledAt = optTime(t.polledAt)
		out.Truncated = t.truncated
		live = make([]*connEntry, 0, len(t.live))
		for _, e := range t.live {
			live = append(live, e)
		}
	}
	t.mu.Unlock()

	// one pass: totals, facets and the top device over all, the matches
	devices := map[string]*connFacet{}
	routes := map[string]*connFacet{}
	type topAcc struct {
		e                *connEntry
		downRate, upRate int64
		count            int
	}
	tops := map[string]*topAcc{}
	matched := make([]*connEntry, 0, len(live))
	for _, e := range live {
		k := names.entryKeys(e)
		out.Totals.Count++
		out.Totals.Up += e.up
		out.Totals.Down += e.down
		out.Totals.UpRate += e.upRate
		out.Totals.DownRate += e.downRate
		switch e.network {
		case "tcp":
			out.Totals.TCP++
		case "udp":
			out.Totals.UDP++
		}
		dk, dl := "none", "未添加的设备"
		if e.devID > 0 {
			dk, dl = strconv.FormatInt(e.devID, 10), k.devName
		}
		if d := devices[dk]; d != nil {
			d.Count++
		} else {
			devices[dk] = &connFacet{Value: dk, Label: dl, Count: 1}
		}
		if rf := routes[k.route]; rf != nil {
			rf.Count++
		} else {
			rt := names.route(e.tag, nil)
			routes[k.route] = &connFacet{Value: k.route, Label: rt.Text, Kind: rt.Kind, Count: 1}
		}
		tk := "d:" + dk
		if e.devID <= 0 {
			tk = "ip:" + e.src
		}
		a := tops[tk]
		if a == nil {
			a = &topAcc{e: e}
			tops[tk] = a
		}
		a.downRate += e.downRate
		a.upRate += e.upRate
		a.count++
		if !f.matchBase(k) {
			continue
		}
		switch e.network {
		case "tcp":
			out.Facets.Networks.TCP++
		case "udp":
			out.Facets.Networks.UDP++
		}
		if f.match(k) {
			matched = append(matched, e)
		}
	}
	for _, d := range devices {
		out.Facets.Devices = append(out.Facets.Devices, *d)
	}
	slices.SortFunc(out.Facets.Devices, func(a, b connFacet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	for _, r := range routes {
		out.Facets.Routes = append(out.Facets.Routes, *r)
	}
	slices.SortFunc(out.Facets.Routes, func(a, b connFacet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	var best *topAcc
	for _, a := range tops {
		v := a.downRate + a.upRate
		if v <= 0 {
			continue
		}
		if best == nil || v > best.downRate+best.upRate ||
			(v == best.downRate+best.upRate && a.e.id < best.e.id) {
			best = a
		}
	}
	if best != nil {
		out.Top = &connTop{Device: names.device(best.e.devID, best.e.devName), DownRate: best.downRate, UpRate: best.upRate, Count: best.count}
		if out.Top.Device == nil {
			out.Top.SourceIP = best.e.src
		}
	}

	// sorted on the entries; rows are built only for what is sent
	out.Matched = len(matched)
	sortConnEntries(matched, key, order == "asc")
	if int64(len(matched)) > limit {
		matched = matched[:limit]
		out.Truncated = true
	}
	for _, e := range matched {
		out.Connections = append(out.Connections, names.row(e, now))
	}
	writeJSON(w, http.StatusOK, out)
}

type closedPayload struct {
	Recording bool      `json:"recording"`
	Epoch     string    `json:"epoch"`
	Count     int       `json:"count"` // rows kept (before filters)
	LastSeq   uint64    `json:"lastSeq"`
	Reset     bool      `json:"reset"`
	Truncated bool      `json:"truncated"`
	Rows      []connRow `json:"rows"` // newest first
}

// sinceParam reads ?since= and ?epoch=: reset (start over) when the page's
// rows are from another process (its epoch differs, or its cursor is ahead
// of last).
func sinceParam(w http.ResponseWriter, r *http.Request, last uint64, epoch string) (since uint64, reset, ok bool) {
	v, ok := queryInt(w, r, "since", 0, 1<<62)
	if !ok {
		return 0, false, false
	}
	if e := r.URL.Query().Get("epoch"); uint64(v) > last || (e != "" && e != epoch) {
		return 0, true, true
	}
	return uint64(v), false, true
}

// handleClosedConnections is GET /api/connections/closed (with ?date= a
// saved day, connhistory.go).
func (s *Server) handleClosedConnections(w http.ResponseWriter, r *http.Request) {
	f, ok := parseConnFilter(w, r, false)
	if !ok {
		return
	}
	if r.URL.Query().Has("date") {
		s.handleHistoryDay(w, r, f, connlog.Closed)
		return
	}
	limit, ok := queryInt(w, r, "limit", defClosedRows, maxClosedConns)
	if !ok {
		return
	}
	s.renewConnPage(false)
	names := s.connNames(r.Context())
	out := closedPayload{Recording: s.connRecording(), Rows: []connRow{}}
	cutoff := s.now().Add(-closedKept)
	t := s.conns
	t.mu.Lock()
	out.LastSeq, out.Epoch = t.closedSeq, t.epoch
	since, reset, ok := sinceParam(w, r, t.closedSeq, t.epoch)
	if !ok {
		t.mu.Unlock()
		return
	}
	out.Reset = reset
	var rows []closedEntry // newest first
	for i := t.closed.len() - 1; i >= 0; i-- {
		c := t.closed.at(i)
		if c.end.Before(cutoff) {
			break // older ones are older still
		}
		out.Count++
		if c.seq > since {
			rows = append(rows, c)
		}
	}
	t.mu.Unlock()
	for i := range rows {
		c := &rows[i]
		if !f.match(names.entryKeys(&c.connEntry)) {
			continue
		}
		if int64(len(out.Rows)) >= limit {
			out.Truncated = true
			break
		}
		row := names.row(&c.connEntry, c.end)
		end := c.end.UTC()
		row.Seq, row.End = c.seq, &end
		row.UpRate, row.DownRate = nil, nil
		out.Rows = append(out.Rows, row)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleClearClosed is DELETE /api/connections/closed.
func (s *Server) handleClearClosed(w http.ResponseWriter, r *http.Request) {
	t := s.conns
	t.mu.Lock()
	n := t.closed.len()
	t.closed.reset()
	t.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"cleared": n})
}

// reqLogRow is one line of GET /api/requests/log.
type reqLogRow struct {
	Seq         uint64      `json:"seq"`
	Time        time.Time   `json:"time"`
	Device      *connDevice `json:"device"`
	SourceIP    string      `json:"sourceIp"`
	Network     string      `json:"network"`
	Host        string      `json:"host"`
	IP          string      `json:"ip"`
	Port        int         `json:"port"`
	RuleLabel   string      `json:"ruleLabel"`
	Rule        string      `json:"rule"`
	Result      string      `json:"result"`
	Route       connRoute   `json:"route"`
	Error       string      `json:"error,omitempty"`
	ErrorDetail string      `json:"errorDetail,omitempty"`
}

type reqLogPayload struct {
	Recording bool        `json:"recording"`
	Epoch     string      `json:"epoch"`
	Reading   bool        `json:"reading"`
	Count     int         `json:"count"`
	LastSeq   uint64      `json:"lastSeq"`
	Reset     bool        `json:"reset"`
	Truncated bool        `json:"truncated"`
	Rows      []reqLogRow `json:"rows"` // newest first
}

// handleRequestLog is GET /api/requests/log (with ?date= a saved day,
// connhistory.go).
func (s *Server) handleRequestLog(w http.ResponseWriter, r *http.Request) {
	f, ok := parseConnFilter(w, r, true)
	if !ok {
		return
	}
	if r.URL.Query().Has("date") {
		s.handleHistoryDay(w, r, f, connlog.Requests)
		return
	}
	limit, ok := queryInt(w, r, "limit", defLogRows, maxLogRows)
	if !ok {
		return
	}
	s.renewConnPage(false)
	names := s.connNames(r.Context())
	out := reqLogPayload{Recording: s.connRecording(), Rows: []reqLogRow{}}
	s.reqs.mu.Lock()
	out.Reading = s.reqs.connected
	s.reqs.mu.Unlock()
	t := s.conns
	t.mu.Lock()
	out.LastSeq, out.Epoch = t.logSeq, t.epoch
	since, reset, ok := sinceParam(w, r, t.logSeq, t.epoch)
	if !ok {
		t.mu.Unlock()
		return
	}
	out.Reset = reset
	out.Count = t.log.len()
	var rows []logEntry // newest first
	for i := t.log.len() - 1; i >= 0; i-- {
		l := t.log.at(i)
		if l.seq <= since {
			break
		}
		rows = append(rows, l)
	}
	t.mu.Unlock()
	for i := range rows {
		l := &rows[i]
		if !f.match(connKeys{devID: l.devID, devName: names.deviceName(l.devID, l.devName), route: routeRef(l.tag), src: l.src,
			host: l.host, ip: l.ip, network: l.network, result: l.result, port: l.port}) {
			continue
		}
		if int64(len(out.Rows)) >= limit {
			out.Truncated = true
			break
		}
		out.Rows = append(out.Rows, reqLogRow{Seq: l.seq, Time: l.at.UTC(), Device: names.device(l.devID, l.devName), SourceIP: l.src,
			Network: l.network, Host: l.host, IP: l.ip, Port: l.port, RuleLabel: ruleLabel(l.rule, names.st), Rule: l.rule,
			Result: l.result, Route: names.route(l.tag, nil), ErrorDetail: l.err, Error: failureText(l.err)})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleClearRequestLog is DELETE /api/requests/log.
func (s *Server) handleClearRequestLog(w http.ResponseWriter, r *http.Request) {
	t := s.conns
	t.mu.Lock()
	n := t.log.len()
	t.log.reset()
	t.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"cleared": n})
}

// connListDown: 断开 while the last poll failed.
const connListDown = "现在读不到 sing-box 的连接列表（可能正在重启），稍后再试"

// errClashDown: the Clash API could not be reached.
var errClashDown = errors.New("sing-box 没有响应")

// closeClashConn asks sing-box to close one connection.
func (s *Server) closeClashConn(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, connCloseTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "http://"+s.clash+"/connections/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	if s.secret != "" {
		req.Header.Set("Authorization", "Bearer "+s.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errClashDown
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("sing-box 返回 HTTP %d", res.StatusCode)
	}
	return nil
}

// pollSoon wakes the poller so a closed connection leaves the list.
func (s *Server) pollSoon() {
	select {
	case s.actKick <- struct{}{}:
	default:
	}
}

// handleCloseConnection is DELETE /api/connections/{id}.
func (s *Server) handleCloseConnection(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !reConnID.MatchString(id) {
		writeError(w, http.StatusBadRequest, "无效的连接 id")
		return
	}
	if s.clash == "" {
		writeErrorCode(w, http.StatusServiceUnavailable, "singbox_down", "sing-box 没有运行")
		return
	}
	live, readable := s.conns.isLive(id)
	if !readable {
		writeErrorCode(w, http.StatusServiceUnavailable, "singbox_down", connListDown)
		return
	}
	if !live {
		writeError(w, http.StatusNotFound, "这条连接已经结束")
		return
	}
	if err := s.closeClashConn(ctxNoCancel(r), id); err != nil {
		writeErrorCode(w, http.StatusBadGateway, "close_failed", "断开失败："+err.Error())
		return
	}
	s.pollSoon()
	writeJSON(w, http.StatusOK, map[string]any{"closed": 1})
}

// handleCloseConnections is POST /api/connections/close {ids}.
func (s *Server) handleCloseConnections(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []string `json:"ids"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if len(b.IDs) == 0 || len(b.IDs) > maxCloseIDs {
		writeProblems(w, fmt.Sprintf("请选择 1-%d 条连接", maxCloseIDs), nil)
		return
	}
	ids := make([]string, 0, len(b.IDs))
	for _, id := range b.IDs {
		if !reConnID.MatchString(id) {
			writeError(w, http.StatusBadRequest, "无效的连接 id")
			return
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if s.clash == "" {
		writeErrorCode(w, http.StatusServiceUnavailable, "singbox_down", "sing-box 没有运行")
		return
	}
	if _, readable := s.conns.isLive(""); !readable {
		writeErrorCode(w, http.StatusServiceUnavailable, "singbox_down", connListDown)
		return
	}
	ctx, cancel := context.WithTimeout(ctxNoCancel(r), 20*time.Second)
	defer cancel()
	closed, failed := 0, 0
	missing := []string{}
	var lastErr error
	for _, id := range ids {
		if live, _ := s.conns.isLive(id); !live {
			missing = append(missing, id)
			continue
		}
		if err := ctx.Err(); err != nil || errors.Is(lastErr, errClashDown) {
			failed++
			if lastErr == nil {
				lastErr = errClashDown
			}
			continue
		}
		if err := s.closeClashConn(ctx, id); err != nil {
			failed++
			lastErr = err
			continue
		}
		closed++
	}
	if closed > 0 {
		s.pollSoon()
	}
	if closed == 0 && failed > 0 {
		writeErrorCode(w, http.StatusBadGateway, "close_failed", "断开失败："+lastErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"closed": closed, "failed": failed, "missing": missing})
}

// handleGetConnSettings is GET /api/connections/settings.
func (s *Server) handleGetConnSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.connLogCfg())
}

// handlePutConnSettings is PUT /api/connections/settings: any of record,
// history, historyDays, historyMaxMB (the others are kept).
func (s *Server) handlePutConnSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Record       *bool `json:"record"`
		History      *bool `json:"history"`
		HistoryDays  *int  `json:"historyDays"`
		HistoryMaxMB *int  `json:"historyMaxMB"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if b.Record == nil && b.History == nil && b.HistoryDays == nil && b.HistoryMaxMB == nil {
		writeProblems(w, "缺少 record", nil)
		return
	}
	var problems []string
	if b.HistoryDays != nil && (*b.HistoryDays < store.HistoryDaysMin || *b.HistoryDays > store.HistoryDaysMax) {
		problems = append(problems, fmt.Sprintf("保留天数要在 %d-%d 天之间", store.HistoryDaysMin, store.HistoryDaysMax))
	}
	if b.HistoryMaxMB != nil && (*b.HistoryMaxMB < store.HistoryMBMin || *b.HistoryMaxMB > store.HistoryMBMax) {
		problems = append(problems, fmt.Sprintf("最多占用要在 %d-%d MB 之间", store.HistoryMBMin, store.HistoryMBMax))
	}
	if len(problems) > 0 {
		writeProblems(w, problems[0], problems)
		return
	}
	wanted := s.requestStreamWanted()
	// read, merge and save under the lock: two quick PUTs (the toolbar's
	// 后台记录, then the drawer's 长期保存) must not undo each other
	c := &s.connLog
	c.mu.Lock()
	cfg := s.connLogCfgLocked()
	if b.Record != nil {
		cfg.Record = *b.Record
	}
	if b.History != nil {
		cfg.History = *b.History
	}
	if b.HistoryDays != nil {
		cfg.HistoryDays = *b.HistoryDays
	}
	if b.HistoryMaxMB != nil {
		cfg.HistoryMaxMB = *b.HistoryMaxMB
	}
	cfg = cfg.Normalize()
	err := s.st.SetConnLog(ctxNoCancel(r), cfg)
	if err == nil {
		c.loaded, c.cfg, c.record, c.warned = true, cfg, cfg.Record, false
		if s.hist != nil {
			s.hist.SetLimits(histLimits(cfg)) // in the order saved
		}
	}
	c.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if cfg.Record && !wanted {
		// the reader starts; one that runs is left alone (turning it off is
		// noticed by the reader within connWantCheck)
		s.wakeRequestStream()
	}
	s.applyHistoryLimits(ctxNoCancel(r))
	writeJSON(w, http.StatusOK, cfg)
}
