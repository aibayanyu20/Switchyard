package api

// 服务器实时状态 (GET /api/servers/status, live topic "servers"). v0.33: the
// servers push their status. A server deployed with 状态上报 runs sy-agent,
// which POSTs a sample to the subscription port (agentreport.go) every 30 s,
// every 3 s while anyone watches (the topic "servers" is subscribed, or a
// GET ?live=1 lease is live): the panel is often behind a home NAT, so the
// servers come to it through the published subscription address. SSH is
// only the fallback: while someone watches, a server that can be logged in
// to (statusEligible) and sent no report in the last agentFresh gets one
// streaming SSH session running relay.StatusScript; nobody watching = no SSH
// sessions at all. The last samples stay in memory only.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	statusTickEvery  = 2 * time.Second  // how often the set of sessions is checked
	statusOnlineTime = 10 * time.Second // an SSH sample this recent = 在线
	statusBackoffMin = 5 * time.Second
	statusBackoffMax = 60 * time.Second
	statusRateGap    = 30 * time.Second // no rate across a longer gap
	statusPermRetry  = 15 * time.Minute // a login refused is tried again this rarely

	// live topic "servers": at most one frame a second when something
	// changed, and one every statusPubEvery anyway (在线 ages out to 离线
	// without any new event).
	statusPubTick  = time.Second
	statusPubEvery = 5 * time.Second

	// watched: GET /api/servers/status?live=1 keeps the page watched this
	// long; after the last live subscriber left it stays watched this much
	// longer (a page reload does not stop and start the SSH sessions).
	statusLeaseTime  = 45 * time.Second
	statusWatchGrace = 30 * time.Second

	// 状态上报 (agentreport.go): the interval a report is answered with
	// (next), while anyone watches and otherwise; a report this recent =
	// report "ok" and no SSH fallback; an agent sample is 在线 within twice
	// its interval plus agentOnlineSlack.
	agentNextWatched = 3 * time.Second
	agentNextIdle    = 30 * time.Second
	agentFresh       = 90 * time.Second
	agentOnlineSlack = 5 * time.Second
	// agentNextDisabled: the interval a disabled server's report is
	// answered with (nothing recorded; it is back soon after enabling).
	agentNextDisabled = 60 * time.Second
)

// statusMon is the monitor state. workers (and pubVer / pubAt) are owned by
// RunServerStatus; ent (and gen) by mu.
type statusMon struct {
	tick, online           time.Duration
	backoffMin, backoffMax time.Duration
	permRetry              time.Duration
	pubTick, pubEvery      time.Duration
	lease, grace           time.Duration
	nextWatched, nextIdle  time.Duration
	agentFresh, agentSlack time.Duration
	// startGrace: after RunServerStatus started, a server with a report
	// token is not "waiting" (and gets no SSH fallback) until it reported
	// or this much time passed: the reports kept in memory are gone after
	// a restart of the panel, and the agents come back within their
	// interval (30 s) or backoff (60 s).
	startGrace time.Duration
	now        func() time.Time
	// subscribed: someone is on the live topic "servers" (Server sets it).
	subscribed func() bool

	// until: the ?live=1 lease ends (unix nanos of now()); seen: the last
	// time a live subscriber was seen (0 = never).
	until, seen atomic.Int64
	// kick wakes RunServerStatus (watching started, a server's first report).
	kick chan struct{}

	// running: RunServerStatus runs, so a server without an entry yet is
	// about to connect.
	running atomic.Bool
	// ver counts changes of what the views show (samples, errors,
	// connecting, servers added / removed); the publisher compares it.
	ver atomic.Uint64

	mu  sync.Mutex
	ent map[int64]*statusEntry
	gen uint64
	// agents: the last report of each server's sy-agent; agentSig is closed
	// and replaced on every report (waitAgent).
	agents   map[int64]*agentState
	agentSig chan struct{}
	// started: when RunServerStatus started (zero = not yet; startGrace).
	started time.Time
	// elig / hashed: the servers the SSH fallback can log in to and the
	// ones with a report token, as of the last reconcileStatus.
	elig, hashed map[int64]bool
	// tokens: every stored report token hash (as of the last
	// reconcileStatus), so a report from an IP that is sending bad tokens
	// is still told apart from the bad ones without a database lookup.
	tokens map[string]bool
	// pending: a report token hash of a server being deployed, accepted
	// next to the stored one until the deploy stores it (or gives up).
	pending map[int64]string

	workers map[int64]*statusWorker
	wg      sync.WaitGroup

	pubVer uint64
	pubAt  time.Time
}

type statusEntry struct {
	gen            uint64 // the worker allowed to write it
	key            string // statusKey of the login the data came from
	has            bool
	s              relay.StatusSample
	at             time.Time
	rxRate, txRate float64
	err            string
	running        bool      // a worker is running for it
	waiting        bool      // the worker is connecting: no sample and no error yet
	permAt         time.Time // when err became permanent (zero = it is not)
	// fwd is the worker's live SSH connection while it is logged in (nil
	// otherwise): 经中转测延迟 (serverping.go) opens its TCP connections
	// through it instead of logging in again.
	fwd relay.Forwarder
}

// agentState is the last report of a server's sy-agent (状态上报).
type agentState struct {
	s              relay.StatusSample
	at             time.Time     // when the panel received it (never the agent's clock)
	rxRate, txRate float64       // bytes/s, computed by the agent (0 = none yet)
	ver            string        // sy-agent version
	next           time.Duration // the interval it was answered with
	// extra: the answer also carried probes: the agent dials them before
	// it reports again (agentProbeTime), so the next report comes later.
	extra time.Duration
}

type statusWorker struct {
	key    string
	cancel context.CancelFunc
}

func newStatusMon() *statusMon {
	return &statusMon{
		tick: statusTickEvery, online: statusOnlineTime,
		backoffMin: statusBackoffMin, backoffMax: statusBackoffMax, permRetry: statusPermRetry,
		pubTick: statusPubTick, pubEvery: statusPubEvery, now: time.Now,
		lease: statusLeaseTime, grace: statusWatchGrace,
		nextWatched: agentNextWatched, nextIdle: agentNextIdle, agentFresh: agentFresh, agentSlack: agentOnlineSlack,
		startGrace: agentFresh,
		kick:       make(chan struct{}, 1),
		ent:        map[int64]*statusEntry{}, workers: map[int64]*statusWorker{},
		agents: map[int64]*agentState{}, agentSig: make(chan struct{}),
		elig: map[int64]bool{}, hashed: map[int64]bool{}, tokens: map[string]bool{}, pending: map[int64]string{},
	}
}

// changed notes that a view changed (the publisher picks it up).
func (m *statusMon) changed() { m.ver.Add(1) }

// wake makes RunServerStatus look at the sessions now.
func (m *statusMon) wake() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// watched: someone looks at the 服务器 page (a live subscriber of
// "servers", a ?live=1 lease, or the grace after the last subscriber left).
func (m *statusMon) watched() bool {
	now := m.now().UnixNano()
	if m.subscribed != nil && m.subscribed() {
		m.seen.Store(now)
		return true
	}
	if now < m.until.Load() {
		return true
	}
	seen := m.seen.Load()
	return seen != 0 && now >= seen && now < seen+int64(m.grace)
}

// renew extends the ?live=1 lease and wakes the monitor when nobody was
// watching.
func (m *statusMon) renew() {
	was := m.watched()
	m.until.Store(m.now().Add(m.lease).UnixNano())
	if !was {
		m.wake()
	}
}

// nextInterval is what a report is answered with: how soon the next one
// is wanted.
func (m *statusMon) nextInterval() time.Duration {
	if m.watched() {
		return m.nextWatched
	}
	return m.nextIdle
}

// agentRecentLocked: id reported within agentFresh (m.mu held).
func (m *statusMon) agentRecentLocked(id int64, now time.Time) bool {
	a := m.agents[id]
	return a != nil && now.Sub(a.at) <= m.agentFresh && !now.Before(a.at)
}

// graceLocked: id has not reported since RunServerStatus started less
// than startGrace ago (m.mu held): its report is still on its way.
func (m *statusMon) graceLocked(id int64, now time.Time) bool {
	return m.agents[id] == nil && !m.started.IsZero() && !now.Before(m.started) && now.Sub(m.started) < m.startGrace
}

// fallbackLocked: id gets an SSH fallback session while anyone watches
// (m.mu held): it can be logged in to (elig) and sent no report within
// agentFresh, nor is one still expected after a start of the panel
// (hashed: it has a report token).
func (m *statusMon) fallbackLocked(id int64, elig, hashed bool, now time.Time) bool {
	return elig && !m.agentRecentLocked(id, now) && !(hashed && m.graceLocked(id, now))
}

// setPending accepts hash for server id next to its stored one (a deploy
// restarts its agent with a new token); clearPending stops that (hash ""
// = whatever is pending); pendingID is the server hash is pending for.
func (m *statusMon) setPending(id int64, hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pending[id] = hash
}

func (m *statusMon) clearPending(id int64, hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h, ok := m.pending[id]; ok && (hash == "" || h == hash) {
		delete(m.pending, id)
	}
}

// knownToken: hash is a stored or pending report token hash.
func (m *statusMon) knownToken(hash string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens[hash] {
		return true
	}
	for _, h := range m.pending {
		if h == hash {
			return true
		}
	}
	return false
}

func (m *statusMon) pendingID(hash string) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, h := range m.pending {
		if h == hash {
			return id, true
		}
	}
	return 0, false
}

// forgetAgent drops what server id reported (its report token changed or
// is gone: nothing sent with the old one may show).
func (m *statusMon) forgetAgent(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.agents[id]; ok {
		delete(m.agents, id)
		m.changed()
	}
	delete(m.pending, id)
}

// statusEligible: a server the SSH fallback can log in to.
func statusEligible(r model.Relay) bool {
	return r.Enabled && len(r.Credentials) > 0 && r.HostKeyFingerprint != ""
}

// statusShown: a server listed in the status views: an SSH login, or
// deployed with 状态上报.
func statusShown(r model.Relay) bool {
	return r.Enabled && (statusEligible(r) || r.ReportHash != "")
}

// statusKey changes whenever the way to log in to r changes.
func statusKey(r model.Relay) string {
	h := sha256.New()
	via := int64(0)
	if r.SSHViaID != nil {
		via = *r.SSHViaID
	}
	fmt.Fprintf(h, "%s\x00%d\x00%s\x00%s\x00%s\x00%d\x00", r.Host, r.SSHPort, r.SSHUser, r.AuthType, r.HostKeyFingerprint, via)
	h.Write(r.Credentials)
	return hex.EncodeToString(h.Sum(nil))
}

// RunServerStatus keeps the SSH fallback sessions in step with the servers,
// their reports and whether anyone watches, until ctx ends; then it closes
// them all and waits for them. It also publishes the live topic "servers"
// while anyone watches it.
func (s *Server) RunServerStatus(ctx context.Context) {
	m := s.stat
	m.mu.Lock()
	m.started = m.now()
	m.mu.Unlock()
	m.running.Store(true)
	defer m.running.Store(false)
	t := time.NewTicker(m.tick)
	defer t.Stop()
	pub := time.NewTicker(m.pubTick)
	defer pub.Stop()
	defer m.wg.Wait()
	defer m.stopAll()
	s.reconcileStatus(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.kick:
		case <-pub.C:
			s.publishServers(ctx)
			continue
		}
		s.reconcileStatus(ctx)
	}
}

// publishServers pushes the live topic "servers" when a view changed since
// the last push, or pubEvery passed. Called only by RunServerStatus. The
// workers only bump ver: they never wait for a push.
func (s *Server) publishServers(ctx context.Context) {
	m := s.stat
	if !s.live.subscribed(topicServers) {
		return
	}
	v, now := m.ver.Load(), time.Now()
	if v == m.pubVer && now.Sub(m.pubAt) < m.pubEvery {
		return
	}
	m.pubVer, m.pubAt = v, now
	s.live.publish(topicServers, func() any { return s.serversPayload(ctx) })
}

// serversPayload is the live topic "servers": the `servers` map of GET
// /api/servers/status.
type serversPayload struct {
	Servers map[string]serverStatusView `json:"servers"`
}

func (s *Server) serversPayload(ctx context.Context) serversPayload {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return serversPayload{Servers: map[string]serverStatusView{}}
	}
	return serversPayload{Servers: s.stat.views(rls, s.reportOffWhy(ctx))}
}

// views is the `servers` map: every shown server of rls; off: why
// 状态上报 cannot be turned on ("" = it can; reportOffWhy).
func (m *statusMon) views(rls []model.Relay, off string) map[string]serverStatusView {
	watched := m.watched()
	out := map[string]serverStatusView{}
	for _, rl := range rls {
		if statusShown(rl) {
			out[fmt.Sprint(rl.ID)] = m.view(rl, watched, off)
		}
	}
	return out
}

// reportOffWhy is why 状态上报 cannot be turned on by a deploy now
// (agentReportURL), "" when it can (or the settings cannot be read).
func (s *Server) reportOffWhy(ctx context.Context) string {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return ""
	}
	_, ok, why := s.agentReportURL(st)
	if ok {
		return ""
	}
	return why
}

func (m *statusMon) stopAll() {
	for id, w := range m.workers {
		w.cancel()
		delete(m.workers, id)
		m.stopped(id)
	}
}

// stopped marks id as having no worker.
func (m *statusMon) stopped(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil {
		e.running, e.waiting = false, false
		e.fwd = nil
		m.changed()
	}
}

// reconcileStatus starts / stops / restarts the per-server SSH sessions:
// one for each server that can be logged in to and sent no report within
// agentFresh, only while anyone watches. The last SSH sample (and a refused
// login) of a server stays when its session stops; it goes when the server
// can no longer be logged in to, its report when it has no report token.
func (s *Server) reconcileStatus(ctx context.Context) {
	m := s.stat
	if ctx.Err() != nil {
		return
	}
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	watched := m.watched()
	elig := map[int64]model.Relay{}
	want := map[int64]model.Relay{}
	m.mu.Lock()
	now := m.now()
	reports := map[int64]bool{}
	m.elig, m.hashed, m.tokens = map[int64]bool{}, map[int64]bool{}, map[string]bool{}
	for _, r := range rls {
		if r.ReportHash != "" {
			m.tokens[r.ReportHash] = true
		}
		hashed := statusShown(r) && r.ReportHash != ""
		if hashed {
			reports[r.ID] = true
			m.hashed[r.ID] = true
		}
		if !statusEligible(r) {
			continue
		}
		elig[r.ID] = r
		m.elig[r.ID] = true
		if watched && m.fallbackLocked(r.ID, true, hashed, now) {
			want[r.ID] = r
		}
	}
	for id := range m.agents {
		if !reports[id] {
			delete(m.agents, id)
			m.changed()
		}
	}
	m.mu.Unlock()
	for id, w := range m.workers {
		if r, ok := want[id]; !ok || statusKey(r) != w.key {
			w.cancel()
			delete(m.workers, id)
			m.stopped(id)
		}
	}
	m.mu.Lock()
	for id, e := range m.ent {
		// gone, or a new login target with no session yet: nothing of the
		// old one may show
		if r, ok := elig[id]; !ok || (!e.running && statusKey(r) != e.key) {
			delete(m.ent, id)
			m.changed()
		}
	}
	m.mu.Unlock()
	for id, r := range want {
		if _, ok := m.workers[id]; ok {
			continue
		}
		key := statusKey(r)
		m.mu.Lock()
		e := m.ent[id]
		fresh := e == nil || e.key != key
		m.mu.Unlock()
		// a new entry (the process just started, the server came back):
		// a login refused by an earlier run still holds (kept in the store)
		var held store.StatusRefused
		if fresh {
			if h, ok, err := s.st.GetStatusRefused(ctx, id); err == nil && ok && h.Key == key {
				held = h
			}
		}
		m.mu.Lock()
		m.gen++
		gen := m.gen
		e = m.ent[id]
		if e == nil || e.key != key {
			// a new login target: nothing of the old one may show
			e = &statusEntry{key: key}
			if !held.At.IsZero() {
				e.err, e.permAt = held.Err, held.At
			}
			m.ent[id] = e
		}
		e.gen = gen
		// a login refused before is not tried again before permRetry,
		// not even by a restarted worker or process (fail2ban, faillock)
		var wait time.Duration
		if !e.permAt.IsZero() {
			wait = m.permRetry - m.now().Sub(e.permAt)
		}
		e.running, e.waiting = true, wait <= 0
		m.changed()
		m.mu.Unlock()
		wctx, cancel := context.WithCancel(ctx)
		m.workers[id] = &statusWorker{key: key, cancel: cancel}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			s.statusWorker(wctx, r, gen, wait)
		}()
	}
}

// statusWorker streams r's status, reconnecting with backoff, until ctx
// ends. A permanent error (wrong password, host key changed …) is retried
// only every permRetry: repeated failed logins get the panel banned.
// wait > 0 = start by waiting that long (a permanent error of an earlier run).
func (s *Server) statusWorker(ctx context.Context, r model.Relay, gen uint64, wait time.Duration) {
	m := s.stat
	if wait > 0 && !sleepCtx(ctx, wait) {
		return
	}
	backoff := m.backoffMin
	key := statusKey(r)
	for {
		m.connecting(r.ID, gen)
		got := false
		var err error
		creds, oerr := s.sealer.Open(r.Credentials)
		if oerr != nil {
			err = errStatusCreds
		} else {
			err = relay.StreamServerStatusConn(ctx, s.dialerFor(ctx, r), r, creds, func(f relay.Forwarder) {
				m.setFwd(r.ID, gen, f)
			}, func(x relay.StatusSample) {
				got = true
				if m.record(r.ID, gen, x) {
					// the login works again: forget the refusal
					_ = s.st.SetStatusRefused(ctx, r.ID, nil)
				}
			})
		}
		if ctx.Err() != nil {
			return
		}
		if got {
			backoff = m.backoffMin
		}
		perm := statusPermanent(err)
		msg := statusErrText(err)
		if at, ok := m.fail(r.ID, gen, msg, perm); ok && perm {
			// kept across a process restart (crash loop, restarts by
			// hand): each would otherwise log in again at once
			_ = s.st.SetStatusRefused(ctx, r.ID, &store.StatusRefused{Key: key, At: at, Err: msg})
		}
		d := backoff
		if perm {
			d = m.permRetry
		} else {
			backoff = min(backoff*2, m.backoffMax)
		}
		if !sleepCtx(ctx, d) {
			return
		}
	}
}

var errStatusCreds = errors.New("保存的 SSH 凭据无法解密，请在「编辑」里重新填写")

// statusPermanent: err will not go away by trying again (until the login
// is edited, which restarts the worker).
func statusPermanent(err error) bool {
	if errors.Is(err, errStatusCreds) {
		return true
	}
	var re *relay.Error
	if !errors.As(err, &re) {
		return false
	}
	switch re.Code {
	case relay.CodeSSHAuth, relay.CodeSudoWrong, relay.CodeSudoPassword, relay.CodeKeyInvalid, relay.CodeKeyEncrypted,
		relay.CodeKeyPassphrase, relay.CodeHostKeyMismatch, relay.CodeNoRoot, relay.CodeUnsupportedOS:
		return true
	}
	return false
}

// sleepCtx waits d; false when ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func statusErrText(err error) string {
	var re *relay.Error
	if errors.As(err, &re) {
		return re.Msg
	}
	if err != nil {
		return err.Error()
	}
	return "实时状态连接已断开"
}

// record stores a sample of worker gen; true when it ended a refused-login
// hold (permAt was set).
func (m *statusMon) record(id int64, gen uint64, x relay.StatusSample) bool {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil || e.gen != gen {
		return false
	}
	held := !e.permAt.IsZero()
	e.rxRate, e.txRate = 0, 0
	// no rate across a long gap or a reboot (uptime went back)
	if e.has && now.After(e.at) && now.Sub(e.at) <= statusRateGap && x.Uptime >= e.s.Uptime {
		dt := now.Sub(e.at).Seconds()
		if x.RX >= e.s.RX {
			e.rxRate = float64(x.RX-e.s.RX) / dt
		}
		if x.TX >= e.s.TX {
			e.txRate = float64(x.TX-e.s.TX) / dt
		}
	}
	e.has, e.s, e.at, e.err = true, x, now, ""
	e.waiting, e.permAt = false, time.Time{}
	m.changed()
	return held
}

// setFwd lends out (f) or takes back (nil) the live connection of worker gen.
func (m *statusMon) setFwd(id int64, gen uint64, f relay.Forwarder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil && e.gen == gen {
		e.fwd = f
	}
}

// forwarder is the live SSH connection to server id (经中转测延迟 without
// 状态上报), else nil and: waiting = a session is starting (worth waiting a
// moment for), msg = the error of the running session or of a refused
// login ("" = none; a stopped session's old error is not news).
func (m *statusMon) forwarder(id int64) (f relay.Forwarder, waiting bool, msg string) {
	watched := m.watched()
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil {
		// someone watches and the monitor runs: a session is about to
		// start, if the server can be logged in to and does not report
		return nil, watched && m.running.Load() && m.fallbackLocked(id, m.elig[id], m.hashed[id], m.now()), ""
	}
	if e.fwd != nil {
		return e.fwd, false, ""
	}
	if !e.running && e.permAt.IsZero() {
		return nil, false, ""
	}
	return nil, e.running && e.waiting, e.err
}

// connecting: the worker gen is (re)connecting.
func (m *statusMon) connecting(id int64, gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil && e.gen == gen && e.err == "" && !e.waiting {
		e.waiting = true
		m.changed()
	}
}

// fail records worker gen's error; at = when (ok false: not its entry).
func (m *statusMon) fail(id int64, gen uint64, msg string, permanent bool) (at time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil || e.gen != gen {
		return time.Time{}, false
	}
	at = m.now()
	e.err, e.waiting = msg, false
	e.permAt = time.Time{}
	if permanent {
		e.permAt = at
	}
	m.changed()
	return at, true
}

// serverStatusView is one server in GET /api/servers/status.
type serverStatusView struct {
	Online bool `json:"online"`
	// Connecting: no live data yet but an SSH session is starting (the page
	// was just opened, the login was edited); not 离线.
	Connecting bool       `json:"connecting,omitempty"`
	At         *time.Time `json:"at"`              // last sample, null = none yet
	Error      string     `json:"error,omitempty"` // last SSH connection error
	CPU        float64    `json:"cpu"`             // percent busy
	MemUsed    int64      `json:"memUsed"`         // bytes, total - available
	MemTotal   int64      `json:"memTotal"`
	DiskUsed   int64      `json:"diskUsed"` // bytes of /
	DiskTotal  int64      `json:"diskTotal"`
	RxTotal    int64      `json:"rxTotal"` // bytes since boot
	TxTotal    int64      `json:"txTotal"`
	RxRate     int64      `json:"rxRate"` // bytes/s
	TxRate     int64      `json:"txRate"`
	Uptime     int64      `json:"uptime"` // seconds
	Load1      float64    `json:"load1"`
	Load5      float64    `json:"load5"`        // v0.31
	Load15     float64    `json:"load15"`       // v0.31
	OS         string     `json:"os,omitempty"` // as seen live (a server never deployed has none saved)
	Arch       string     `json:"arch,omitempty"`
	// v0.33 状态上报. Source: where the sample shown came from, "agent" (the
	// server reported it) or "ssh" (the fallback session); omitted while
	// there is none. Agent: the sy-agent version of the last report.
	// Report: "ok" = a report within agentFresh (or the panel started
	// less than that ago and one is on its way), "waiting" = deployed with
	// reporting but nothing arrived within agentFresh (the server cannot
	// reach the subscription address?), "none" = not deployed with
	// reporting (a redeploy turns it on), "off" = not deployed with
	// reporting and a redeploy would not help: the subscription address
	// is missing or not https (ReportWhy says what to do, in Chinese).
	Source    string `json:"source,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Report    string `json:"report"`
	ReportWhy string `json:"reportWhy,omitempty"`
}

// Values of serverStatusView.Source / Report.
const (
	statusSourceAgent = "agent"
	statusSourceSSH   = "ssh"
	reportOK          = "ok"
	reportWaiting     = "waiting"
	reportNone        = "none"
	reportOff         = "off"
)

// view is r's status; watched: someone looks (statusMon.watched); off:
// why 状态上报 cannot be turned on ("" = it can, agentReportURL). The
// newer of the agent's and the SSH session's samples is shown.
func (m *statusMon) view(r model.Relay, watched bool, off string) serverStatusView {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, a := m.ent[r.ID], m.agents[r.ID]
	if r.ReportHash == "" {
		a = nil // reporting was switched off (reconcile drops it soon)
	}
	v := serverStatusView{Report: reportNone}
	recent := a != nil && now.Sub(a.at) <= m.agentFresh && !now.Before(a.at)
	switch {
	case r.ReportHash == "":
		if off != "" {
			v.Report, v.ReportWhy = reportOff, off
		}
	case recent || m.graceLocked(r.ID, now):
		// (just after a start of the panel its report is on its way)
		v.Report = reportOK
	default:
		v.Report = reportWaiting
	}
	if a != nil {
		v.Agent = a.ver
	}
	// an SSH session runs or is about to (reconcileStatus), unless a
	// refused login holds it
	sshWant := watched && m.fallbackLocked(r.ID, statusEligible(r), r.ReportHash != "", now)
	var connecting bool
	if e == nil {
		connecting = sshWant && m.running.Load()
	} else {
		idle := !e.running && (e.permAt.IsZero() || now.Sub(e.permAt) >= m.permRetry)
		connecting = e.waiting || (idle && sshWant && m.running.Load())
	}
	var (
		x              relay.StatusSample
		at             time.Time
		limit          time.Duration
		rxRate, txRate float64
	)
	switch {
	case a != nil && (e == nil || !e.has || !a.at.Before(e.at)):
		x, at, rxRate, txRate = a.s, a.at, a.rxRate, a.txRate
		limit = 2*a.next + a.extra + m.agentSlack
		v.Source = statusSourceAgent
	case e != nil && e.has:
		x, at, rxRate, txRate = e.s, e.at, e.rxRate, e.txRate
		limit = m.online
		v.Source = statusSourceSSH
	default:
		v.Error = sshErrLocked(e)
		v.Connecting = connecting
		return v
	}
	age := now.Sub(at)
	v.At = &at
	v.Online = age >= 0 && age <= limit
	v.CPU = math.Round(x.CPU*10) / 10
	v.MemTotal, v.MemUsed = x.MemTotal, x.MemTotal-x.MemAvail
	v.DiskTotal, v.DiskUsed = x.DiskTotal, x.DiskUsed
	v.RxTotal, v.TxTotal = x.RX, x.TX
	v.Uptime, v.Load1, v.Load5, v.Load15 = x.Uptime, x.Load1, x.Load5, x.Load15
	v.OS, v.Arch = x.OS, x.Arch
	if v.Online {
		v.RxRate, v.TxRate = int64(math.Round(rxRate)), int64(math.Round(txRate))
		v.Uptime += int64(age / time.Second)
	} else {
		v.Connecting = connecting
		v.Error = sshErrLocked(e)
	}
	return v
}

// sshErrLocked is the SSH error worth showing: that of a session still
// running (retrying) or of a refused login being held. A stopped session's
// old error (the server started reporting, nobody watches) is not news.
func sshErrLocked(e *statusEntry) string {
	if e == nil || (!e.running && e.permAt.IsZero()) {
		return ""
	}
	return e.err
}

// handleServerStatus is GET /api/servers/status[?live=1]: the HTTP
// fallback of the live topics "servers" and "serverPing". ?live=1 keeps the
// page watched for statusLeaseTime (reports every 3 s, the SSH fallback).
func (s *Server) handleServerStatus(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("live") == "1" {
		s.stat.renew()
	}
	rls, err := s.st.ListRelays(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// v0.31 家到服务器的延迟 (serverping.go)
	writeJSON(w, http.StatusOK, map[string]any{"servers": s.stat.views(rls, s.reportOffWhy(r.Context())), "ping": s.ping.views(rls, nil)})
}
