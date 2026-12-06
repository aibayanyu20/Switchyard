package api

// 服务器实时状态 (GET /api/servers/status): while the 服务器 page asks with
// ?live=1, one streaming SSH session per server runs relay.StatusScript.
// Pulled over SSH because the panel is often behind a home NAT; nothing
// listens on the servers. The last sample stays in memory only.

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
)

const (
	statusLeaseTime  = 45 * time.Second // one ?live=1 keeps the sessions this long
	statusGraceTime  = 60 * time.Second // then they stay open this much longer
	statusTickEvery  = 2 * time.Second  // how often the set of sessions is checked
	statusOnlineTime = 10 * time.Second // a sample this recent = 在线
	statusBackoffMin = 5 * time.Second
	statusBackoffMax = 60 * time.Second
	statusRateGap    = 30 * time.Second // no rate across a longer gap
	statusPermRetry  = 15 * time.Minute // a login refused is tried again this rarely
)

// statusMon is the monitor state. workers is owned by RunServerStatus;
// ent (and gen) by mu.
type statusMon struct {
	lease, grace, tick, online time.Duration
	backoffMin, backoffMax     time.Duration
	permRetry                  time.Duration
	now                        func() time.Time

	until atomic.Int64 // lease end, unix nanos of now()
	kick  chan struct{}

	mu  sync.Mutex
	ent map[int64]*statusEntry
	gen uint64

	workers map[int64]*statusWorker
	wg      sync.WaitGroup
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

type statusWorker struct {
	key    string
	cancel context.CancelFunc
}

func newStatusMon() *statusMon {
	return &statusMon{
		lease: statusLeaseTime, grace: statusGraceTime, tick: statusTickEvery, online: statusOnlineTime,
		backoffMin: statusBackoffMin, backoffMax: statusBackoffMax, permRetry: statusPermRetry, now: time.Now,
		kick: make(chan struct{}, 1), ent: map[int64]*statusEntry{}, workers: map[int64]*statusWorker{},
	}
}

// renew extends the lease and wakes the monitor when it was not live.
func (m *statusMon) renew() {
	now := m.now()
	prev := m.until.Swap(now.Add(m.lease).UnixNano())
	if now.UnixNano() < prev {
		return
	}
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// active: the lease (plus grace) is live.
func (m *statusMon) active() bool {
	return m.now().UnixNano() < m.until.Load()+int64(m.grace)
}

// statusEligible: a server live data can come from.
func statusEligible(r model.Relay) bool {
	return r.Enabled && len(r.Credentials) > 0 && r.HostKeyFingerprint != ""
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

// RunServerStatus keeps the status sessions in step with the lease and the
// servers until ctx ends; then it closes them all and waits for them.
func (s *Server) RunServerStatus(ctx context.Context) {
	m := s.stat
	t := time.NewTicker(m.tick)
	defer t.Stop()
	defer m.wg.Wait()
	defer m.stopAll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.kick:
		}
		s.reconcileStatus(ctx)
	}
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
	}
}

// reconcileStatus starts / stops / restarts the per-server sessions.
func (s *Server) reconcileStatus(ctx context.Context) {
	m := s.stat
	if !m.active() || ctx.Err() != nil {
		m.stopAll()
		return
	}
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	want := map[int64]model.Relay{}
	for _, r := range rls {
		if statusEligible(r) {
			want[r.ID] = r
		}
	}
	for id, w := range m.workers {
		if r, ok := want[id]; !ok || statusKey(r) != w.key {
			w.cancel()
			delete(m.workers, id)
			m.stopped(id)
		}
	}
	m.mu.Lock()
	for id := range m.ent {
		if _, ok := want[id]; !ok {
			delete(m.ent, id)
		}
	}
	m.mu.Unlock()
	for id, r := range want {
		if _, ok := m.workers[id]; ok {
			continue
		}
		key := statusKey(r)
		m.mu.Lock()
		m.gen++
		gen := m.gen
		e := m.ent[id]
		if e == nil || e.key != key {
			// a new login target: nothing of the old one may show
			e = &statusEntry{key: key}
			m.ent[id] = e
		}
		e.gen = gen
		// a login refused before is not tried again before permRetry,
		// not even by a new lease (fail2ban, faillock)
		var wait time.Duration
		if !e.permAt.IsZero() {
			wait = m.permRetry - m.now().Sub(e.permAt)
		}
		e.running, e.waiting = true, wait <= 0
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
				m.record(r.ID, gen, x)
			})
		}
		if ctx.Err() != nil {
			return
		}
		if got {
			backoff = m.backoffMin
		}
		perm := statusPermanent(err)
		m.fail(r.ID, gen, statusErrText(err), perm)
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

func (m *statusMon) record(id int64, gen uint64, x relay.StatusSample) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil || e.gen != gen {
		return
	}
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
}

// setFwd lends out (f) or takes back (nil) the live connection of worker gen.
func (m *statusMon) setFwd(id int64, gen uint64, f relay.Forwarder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil && e.gen == gen {
		e.fwd = f
	}
}

// forwarder is the live SSH connection to server id (经中转测延迟), else
// nil and: waiting = a session is starting (worth waiting a moment for),
// msg = the last connection error ("" = none).
func (m *statusMon) forwarder(id int64) (f relay.Forwarder, waiting bool, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil {
		// the lease was just renewed and the session not started yet
		return nil, m.active(), ""
	}
	if e.fwd != nil {
		return e.fwd, false, ""
	}
	return nil, e.running && e.waiting, e.err
}

// connecting: the worker gen is (re)connecting.
func (m *statusMon) connecting(id int64, gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil && e.gen == gen && e.err == "" {
		e.waiting = true
	}
}

func (m *statusMon) fail(id int64, gen uint64, msg string, permanent bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.ent[id]; e != nil && e.gen == gen {
		e.err, e.waiting = msg, false
		e.permAt = time.Time{}
		if permanent {
			e.permAt = m.now()
		}
	}
}

// serverStatusView is one server in GET /api/servers/status.
type serverStatusView struct {
	Online bool `json:"online"`
	// Connecting: no live data yet but a session is starting (the page was
	// just opened); not 离线.
	Connecting bool       `json:"connecting,omitempty"`
	At         *time.Time `json:"at"`              // last sample, null = none yet
	Error      string     `json:"error,omitempty"` // last connection error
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
}

// view is id's status. live: the caller holds the lease, so a server with
// no session yet is about to connect.
func (m *statusMon) view(id int64, live bool) serverStatusView {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil {
		return serverStatusView{Connecting: live}
	}
	v := serverStatusView{Error: e.err}
	// connecting: the worker has not answered yet, or (with the lease
	// just renewed) is about to start, unless a refused login holds it
	idle := !e.running && (e.permAt.IsZero() || now.Sub(e.permAt) >= m.permRetry)
	connecting := live && (e.waiting || idle)
	if !e.has {
		v.Connecting = connecting
		return v
	}
	at := e.at
	age := now.Sub(at)
	v.At = &at
	v.Online = age >= 0 && age <= m.online
	x := e.s
	v.CPU = math.Round(x.CPU*10) / 10
	v.MemTotal, v.MemUsed = x.MemTotal, x.MemTotal-x.MemAvail
	v.DiskTotal, v.DiskUsed = x.DiskTotal, x.DiskUsed
	v.RxTotal, v.TxTotal = x.RX, x.TX
	v.Uptime, v.Load1, v.Load5, v.Load15 = x.Uptime, x.Load1, x.Load5, x.Load15
	v.OS, v.Arch = x.OS, x.Arch
	if v.Online {
		v.RxRate, v.TxRate = int64(math.Round(e.rxRate)), int64(math.Round(e.txRate))
		v.Uptime += int64(age / time.Second)
		v.Error = ""
	} else {
		v.Connecting = connecting
	}
	return v
}

// handleServerStatus is GET /api/servers/status[?live=1].
func (s *Server) handleServerStatus(w http.ResponseWriter, r *http.Request) {
	live := r.URL.Query().Get("live") == "1"
	if live {
		s.stat.renew()
	}
	rls, err := s.st.ListRelays(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]serverStatusView{}
	ping := map[string]serverPingView{} // v0.31 家到服务器的延迟 (serverping.go)
	all := pingIndex(rls)
	for _, rl := range rls {
		if statusEligible(rl) {
			out[fmt.Sprint(rl.ID)] = s.stat.view(rl.ID, live)
		}
		if pingEligible(rl) {
			ping[fmt.Sprint(rl.ID)] = s.ping.view(rl, all)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out, "ping": ping})
}
