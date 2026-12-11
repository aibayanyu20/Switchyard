package api

// 服务器实时状态 comes from sy-agent reports. Viewing the page increases
// the reporting frequency. Only the explicit SSH check logs in to a server.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

const (
	statusTickEvery  = 2 * time.Second // refresh the report token cache
	statusSSHTimeout = 20 * time.Second
	statusSSHLimit   = 3

	// live topic "servers": at most one frame a second when something
	// changed, and one every statusPubEvery anyway (在线 ages out to 离线
	// without any new event).
	statusPubTick  = time.Second
	statusPubEvery = 5 * time.Second

	// watched: GET /api/servers/status?live=1 keeps the page watched this
	// long; after the last live subscriber left it stays watched this much
	// longer (to keep the reporting interval steady across reloads).
	statusLeaseTime  = 45 * time.Second
	statusWatchGrace = 30 * time.Second

	// 状态上报 (agentreport.go): the interval a report is answered with
	// (next), while anyone watches and otherwise; a report this recent =
	// report "ok"; an agent sample is 在线 within twice
	// its interval plus agentOnlineSlack.
	agentNextWatched = 3 * time.Second
	agentNextIdle    = 30 * time.Second
	agentFresh       = 90 * time.Second
	agentOnlineSlack = 5 * time.Second
	// agentNextDisabled: the interval a disabled server's report is
	// answered with (nothing recorded; it is back soon after enabling).
	agentNextDisabled = 60 * time.Second
)

// statusMon tracks server reports and limits explicit SSH checks.
type statusMon struct {
	tick                   time.Duration
	pubTick, pubEvery      time.Duration
	lease, grace           time.Duration
	nextWatched, nextIdle  time.Duration
	agentFresh, agentSlack time.Duration
	// startGrace: after RunServerStatus started, a server with a report
	// token is not "waiting" until it reported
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

	// ver counts changes to the published report views.
	ver atomic.Uint64

	mu       sync.Mutex
	checking map[int64]bool
	// agents: the last report of each server's sy-agent; agentSig is closed
	// and replaced on every report (waitAgent).
	agents   map[int64]*agentState
	agentSig chan struct{}
	// started: when RunServerStatus started (zero = not yet; startGrace).
	started time.Time
	// tokens: every stored report token hash (as of the last
	// reconcileStatus), so a report from an IP that is sending bad tokens
	// is still told apart from the bad ones without a database lookup.
	tokens map[string]bool
	// pending: a report token hash of a server being deployed, accepted
	// next to the stored one until the deploy stores it (or gives up).
	pending map[int64]string

	pubVer uint64
	pubAt  time.Time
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

func newStatusMon() *statusMon {
	return &statusMon{
		tick:    statusTickEvery,
		pubTick: statusPubTick, pubEvery: statusPubEvery, now: time.Now,
		lease: statusLeaseTime, grace: statusWatchGrace,
		nextWatched: agentNextWatched, nextIdle: agentNextIdle, agentFresh: agentFresh, agentSlack: agentOnlineSlack,
		startGrace: agentFresh,
		checking:   map[int64]bool{},
		agents:     map[int64]*agentState{}, agentSig: make(chan struct{}),
		tokens: map[string]bool{}, pending: map[int64]string{},
	}
}

// changed notes that a view changed (the publisher picks it up).
func (m *statusMon) changed() { m.ver.Add(1) }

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

// renew extends the ?live=1 lease.
func (m *statusMon) renew() {
	m.until.Store(m.now().Add(m.lease).UnixNano())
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

// statusEligible is whether a manual check can use a saved, trusted login.
func statusEligible(r model.Relay) bool {
	return r.Enabled && len(r.Credentials) > 0 && r.HostKeyFingerprint != ""
}

// RunServerStatus maintains the report token cache and publishes status views.
func (s *Server) RunServerStatus(ctx context.Context) {
	m := s.stat
	m.mu.Lock()
	m.started = m.now()
	m.mu.Unlock()
	t := time.NewTicker(m.tick)
	defer t.Stop()
	pub := time.NewTicker(m.pubTick)
	defer pub.Stop()
	s.reconcileStatus(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.watched() // retain the reporting grace after the last subscriber leaves
		case <-pub.C:
			s.publishServers(ctx)
			continue
		}
		s.reconcileStatus(ctx)
	}
}

// publishServers pushes the live topic "servers" when a view changed since
// the last push, or pubEvery passed. Called only by RunServerStatus.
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
	out := map[string]serverStatusView{}
	for _, rl := range rls {
		if rl.Enabled {
			out[fmt.Sprint(rl.ID)] = m.view(rl, off)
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

// reconcileStatus refreshes stored report tokens and drops reports for
// disabled, deleted or no longer reporting servers.
func (s *Server) reconcileStatus(ctx context.Context) {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	tokens := map[string]bool{}
	reports := map[int64]bool{}
	for _, r := range rls {
		if r.ReportHash != "" {
			tokens[r.ReportHash] = true
			reports[r.ID] = r.Enabled
		}
	}
	m := s.stat
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens = tokens
	for id := range m.agents {
		if !reports[id] {
			delete(m.agents, id)
			m.changed()
		}
	}
}

func (s *Server) handleServerSSHCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if !statusEligible(rl) {
		writeError(w, http.StatusBadRequest, "SSH 检测需要启用服务器、保存 SSH 凭据并信任主机指纹")
		return
	}
	if s.jobs.Active(id) != "" {
		writeError(w, http.StatusConflict, msgRelayBusy)
		return
	}

	m := s.stat
	m.mu.Lock()
	switch {
	case m.checking[id]:
		m.mu.Unlock()
		writeError(w, http.StatusConflict, "这台服务器正在进行 SSH 检测")
		return
	case len(m.checking) >= statusSSHLimit:
		m.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "正在检测的服务器过多，请稍后再试")
		return
	}
	m.checking[id] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.checking, id)
		m.mu.Unlock()
	}()

	creds, err := s.sealer.Open(rl.Credentials)
	if err != nil {
		writeError(w, http.StatusBadRequest, "保存的 SSH 凭据无法解密，请在「编辑」里重新填写")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, statusSSHTimeout)
	defer cancel()
	d := s.dialerFor(ctx, rl)
	dial := d.Dial
	if plain, ok := d.(relay.PlainDialer); ok {
		dial = plain.DialPlain
	}
	target := relay.Target{Host: rl.Host, Port: rl.SSHPort, User: rl.SSHUser, AuthType: rl.AuthType}
	ex, _, err := dial(ctx, target, creds, rl.HostKeyFingerprint)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, "SSH 检测超时")
			return
		}
		var sshErr *relay.Error
		if errors.As(err, &sshErr) {
			writeError(w, http.StatusBadGateway, relay.Redact(sshErr.Msg, creds.Secrets()...))
		} else {
			writeError(w, http.StatusBadGateway, "SSH 连接失败")
		}
		return
	}
	_ = ex.Close()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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

// serverStatusView is one server in GET /api/servers/status.
type serverStatusView struct {
	Online    bool       `json:"online"`
	At        *time.Time `json:"at"`      // last report, null = none yet
	CPU       float64    `json:"cpu"`     // percent busy
	MemUsed   int64      `json:"memUsed"` // bytes, total - available
	MemTotal  int64      `json:"memTotal"`
	DiskUsed  int64      `json:"diskUsed"` // bytes of /
	DiskTotal int64      `json:"diskTotal"`
	RxTotal   int64      `json:"rxTotal"` // bytes since boot
	TxTotal   int64      `json:"txTotal"`
	RxRate    int64      `json:"rxRate"` // bytes/s
	TxRate    int64      `json:"txRate"`
	Uptime    int64      `json:"uptime"` // seconds
	Load1     float64    `json:"load1"`
	Load5     float64    `json:"load5"`        // v0.31
	Load15    float64    `json:"load15"`       // v0.31
	OS        string     `json:"os,omitempty"` // as seen live (a server never deployed has none saved)
	Arch      string     `json:"arch,omitempty"`
	// Source and Agent describe the last sy-agent report.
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

// Values of serverStatusView.Source and Report.
const (
	statusSourceAgent = "agent"
	reportOK          = "ok"
	reportWaiting     = "waiting"
	reportNone        = "none"
	reportOff         = "off"
)

// view is r's reported status. off explains why reporting cannot be enabled.
func (m *statusMon) view(r model.Relay, off string) serverStatusView {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.agents[r.ID]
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
	if a == nil {
		return v
	}
	v.Source, v.Agent = statusSourceAgent, a.ver
	x, at := a.s, a.at
	age := now.Sub(at)
	v.At = &at
	v.Online = age >= 0 && age <= 2*a.next+a.extra+m.agentSlack
	v.CPU = math.Round(x.CPU*10) / 10
	v.MemTotal, v.MemUsed = x.MemTotal, x.MemTotal-x.MemAvail
	v.DiskTotal, v.DiskUsed = x.DiskTotal, x.DiskUsed
	v.RxTotal, v.TxTotal = x.RX, x.TX
	v.Uptime, v.Load1, v.Load5, v.Load15 = x.Uptime, x.Load1, x.Load5, x.Load15
	v.OS, v.Arch = x.OS, x.Arch
	if v.Online {
		v.RxRate, v.TxRate = int64(math.Round(a.rxRate)), int64(math.Round(a.txRate))
		v.Uptime += int64(age / time.Second)
	}
	return v
}

// handleServerStatus is GET /api/servers/status[?live=1]: the HTTP
// fallback of the live topics "servers" and "serverPing". ?live=1 keeps the
// page watched for statusLeaseTime (reports every 3 s).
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
