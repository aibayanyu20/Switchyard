package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// statusExec streams the lines sent on lines until ctx ends or lines closes.
type statusExec struct {
	lines   chan string
	closed  atomic.Bool
	started atomic.Int32
	ended   atomic.Int32
}

func (x *statusExec) Run(context.Context, string, io.Reader, bool) (string, string, int, error) {
	return "", "", 0, nil
}
func (x *statusExec) Close() error { x.closed.Store(true); return nil }

func (x *statusExec) Stream(ctx context.Context, cmd string, onLine func(string)) error {
	x.started.Add(1)
	defer x.ended.Add(1)
	if cmd != relay.StatusScript {
		return errors.New("wrong command")
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case l, ok := <-x.lines:
			if !ok {
				return errors.New("EOF")
			}
			onLine(l)
		}
	}
}

type statusDialer struct {
	mu    sync.Mutex
	ex    map[string]*statusExec // by host
	err   map[string]error
	dials map[string]int
	creds []relay.Credentials
}

func (d *statusDialer) Dial(ctx context.Context, t relay.Target, c relay.Credentials, wantFP string) (relay.Executor, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dials[t.Host]++
	d.creds = append(d.creds, c)
	if err := d.err[t.Host]; err != nil {
		return nil, "", err
	}
	if wantFP != apiTestFP {
		return nil, "", &relay.Error{Code: relay.CodeHostKeyMismatch, Msg: "主机指纹不匹配"}
	}
	x := d.ex[t.Host]
	if x == nil {
		x = &statusExec{lines: make(chan string, 16)}
		d.ex[t.Host] = x
	}
	return x, apiTestFP, nil
}

func (d *statusDialer) exec(host string) *statusExec {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.ex[host]
	if x == nil {
		x = &statusExec{lines: make(chan string, 16)}
		d.ex[host] = x
	}
	return x
}

func (d *statusDialer) count(host string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials[host]
}

func (d *statusDialer) setErr(host string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err[host] = err
}

// fakeClock is a settable now().
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type statusJSON struct {
	Servers map[string]serverStatusView `json:"servers"`
}

func statusWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// newStatusEnv runs the monitor with the page always watched (v0.33: the SSH
// fallback runs only then).
func newStatusEnv(t *testing.T) (*testEnv, *statusDialer, *fakeClock, context.CancelFunc, chan struct{}) {
	w := &atomic.Bool{}
	w.Store(true)
	return newStatusEnvWatch(t, w)
}

// shortenStatus makes m fast and fake-clocked; watched = w.
func shortenStatus(m *statusMon, clk *fakeClock, w *atomic.Bool) {
	m.now = clk.now
	m.tick = 10 * time.Millisecond
	m.backoffMin, m.backoffMax = 20*time.Millisecond, 80*time.Millisecond
	m.pubTick, m.pubEvery = 10*time.Millisecond, 200*time.Millisecond
	m.startGrace = 0 // TestAgentReportStartGrace tests it
	if w != nil {
		m.subscribed = w.Load
	}
}

// newStatusEnvWatch is newStatusEnv with the page watched while w is true
// (and statusWatchGrace of the fake clock after); w nil = while the live
// topic "servers" is subscribed (the real thing).
func newStatusEnvWatch(t *testing.T, w *atomic.Bool) (*testEnv, *statusDialer, *fakeClock, context.CancelFunc, chan struct{}) {
	e := newAuthedEnv(t)
	d := &statusDialer{ex: map[string]*statusExec{}, err: map[string]error{}, dials: map[string]int{}}
	e.srv.dialer = d
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	shortenStatus(e.srv.stat, clk, w)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunServerStatus(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e, d, clk, cancel, done
}

// restartStatus ends the running monitor (cancel / done) and starts a new
// one on the same state, like a restart of RunServerStatus.
func restartStatus(t *testing.T, e *testEnv, cancel context.CancelFunc, done chan struct{}) {
	t.Helper()
	cancel()
	<-done
	ctx, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { e.srv.RunServerStatus(ctx); close(done2) }()
	t.Cleanup(func() { cancel2(); <-done2 })
}

func (e *testEnv) status(live bool) statusJSON {
	e.t.Helper()
	p := "/api/servers/status"
	if live {
		p += "?live=1"
	}
	var out statusJSON
	e.mustStatus(e.do("GET", p, nil), 200).json(e.t, &out)
	return out
}

// v0.33: while the page is watched every eligible server without 状态上报 has
// an SSH session; nobody watching = none.
func TestServerStatusWatchedAndRates(t *testing.T) {
	w := &atomic.Bool{}
	w.Store(true)
	e, d, clk, _, _ := newStatusEnvWatch(t, w)
	mk := func(name, host string, extra map[string]any) relayView {
		t.Helper()
		b := map[string]any{"name": name, "host": host, "hostKeyFingerprint": apiTestFP, "saveCredentials": true,
			"credentials": map[string]any{"password": "pw-" + name}}
		for k, v := range extra {
			b[k] = v
		}
		var rj relayJSON
		e.mustStatus(e.do("POST", "/api/relays", b), 200).json(t, &rj)
		return rj.Relay
	}
	a := mk("a", "203.0.113.1", nil)
	mk("无凭据", "203.0.113.2", map[string]any{"saveCredentials": false})
	// a login whose host key was never confirmed (the API refuses that:
	// written to the store; no credentials until then, so never eligible)
	un := mk("未信任", "203.0.113.3", map[string]any{"saveCredentials": false})
	if r, err := e.st.GetRelay(context.Background(), un.ID); err != nil {
		t.Fatal(err)
	} else {
		r.HostKeyFingerprint, r.Credentials = "", []byte("sealed")
		if _, err := e.st.UpdateRelay(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	aid := itoa(a.ID)

	// a session starts without anyone asking; only the eligible server is
	// listed, 连接中 until the first sample. No subscription address yet:
	// a redeploy would not turn 状态上报 on (off, with why)
	statusWait(t, "dial", func() bool { return d.count("203.0.113.1") == 1 })
	st := e.status(false)
	if len(st.Servers) != 1 || st.Servers[aid].Online || st.Servers[aid].At != nil || !st.Servers[aid].Connecting ||
		st.Servers[aid].Report != reportOff || !strings.Contains(st.Servers[aid].ReportWhy, "订阅的公网地址") || st.Servers[aid].Source != "" {
		t.Fatalf("before the first sample: %+v", st)
	}
	setSubBase(t, e, "https://sub.example.com")
	if v := e.status(false).Servers[aid]; v.Report != reportNone || v.ReportWhy != "" {
		t.Fatalf("with an https subscription address: %+v", v)
	}
	x := d.exec("203.0.113.1")
	x.lines <- "cpu=12.5 mt=1000 ma=400 dt=5000 du=2000 rx=1000 tx=500 up=100 l1=0.25 l5=0.2 l15=0.1"
	statusWait(t, "sample", func() bool { return e.status(false).Servers[aid].At != nil })
	v := e.status(false).Servers[aid]
	if !v.Online || v.CPU != 12.5 || v.MemUsed != 600 || v.MemTotal != 1000 || v.DiskUsed != 2000 || v.DiskTotal != 5000 ||
		v.RxTotal != 1000 || v.TxTotal != 500 || v.RxRate != 0 || v.Uptime != 100 || v.Load1 != 0.25 ||
		v.Load5 != 0.2 || v.Load15 != 0.1 || v.Source != statusSourceSSH || v.Report != reportNone || v.Agent != "" {
		t.Fatalf("first sample %+v", v)
	}
	clk.add(3 * time.Second)
	x.lines <- "cpu=50 mt=1000 ma=400 dt=5000 du=2000 rx=4000 tx=2000 up=103 l1=0.3"
	statusWait(t, "second sample", func() bool { return e.status(false).Servers[aid].CPU == 50 })
	v = e.status(false).Servers[aid]
	if v.RxRate != 1000 || v.TxRate != 500 {
		t.Fatalf("rates %+v", v)
	}
	// counters went back (reboot): rate 0, not negative
	clk.add(3 * time.Second)
	x.lines <- "cpu=1 rx=10 tx=10 up=2"
	statusWait(t, "reboot sample", func() bool { return e.status(false).Servers[aid].CPU == 1 })
	if v = e.status(false).Servers[aid]; v.RxRate != 0 || v.TxRate != 0 {
		t.Fatalf("after reboot %+v", v)
	}
	// uptime ticks while online, offline after 10 s without samples
	clk.add(5 * time.Second)
	if v = e.status(false).Servers[aid]; !v.Online || v.Uptime != 7 {
		t.Fatalf("uptime %+v", v)
	}
	clk.add(6 * time.Second)
	if v = e.status(false).Servers[aid]; v.Online || v.RxRate != 0 || v.At == nil {
		t.Fatalf("stale %+v", v)
	}
	if d.count("203.0.113.2") != 0 || d.count("203.0.113.3") != 0 {
		t.Fatal("ineligible server dialled")
	}
	d.mu.Lock()
	if d.creds[0].Password != "pw-a" {
		t.Fatal("saved credentials not used")
	}
	d.mu.Unlock()

	// the session stays open as long as the page is watched
	clk.add(time.Hour)
	time.Sleep(50 * time.Millisecond)
	if x.ended.Load() != 0 || x.closed.Load() || d.count("203.0.113.1") != 1 {
		t.Fatalf("session ended without a reason: ended %d dials %d", x.ended.Load(), d.count("203.0.113.1"))
	}
	// nobody watches: the session stays for the grace, then ends; the last
	// sample stays, not 连接中
	w.Store(false)
	time.Sleep(50 * time.Millisecond)
	if x.ended.Load() != 0 {
		t.Fatal("session ended within the grace")
	}
	clk.add(statusWatchGrace)
	statusWait(t, "session ended", func() bool { return x.ended.Load() == 1 })
	if v = e.status(false).Servers[aid]; v.Connecting || v.Online || v.At == nil || v.CPU != 1 {
		t.Fatalf("unwatched %+v", v)
	}
	time.Sleep(50 * time.Millisecond)
	if d.count("203.0.113.1") != 1 {
		t.Fatal("dialled while nobody watches")
	}
	// ?live=1 watches the page again (a lease)
	e.status(true)
	statusWait(t, "redial", func() bool { return d.count("203.0.113.1") == 2 })
	if v = e.status(false).Servers[aid]; !v.Connecting {
		t.Fatalf("watched again %+v", v)
	}
	w.Store(true)

	// editing the login restarts the session
	e.mustStatus(e.do("PUT", "/api/relays/"+aid, map[string]any{"saveCredentials": true, "credentials": map[string]any{"password": "new"}}), 200)
	statusWait(t, "third dial", func() bool { return d.count("203.0.113.1") == 3 })
	statusWait(t, "old session closed", func() bool { return x.ended.Load() >= 2 })
	d.mu.Lock()
	if c := d.creds[len(d.creds)-1]; c.Password != "new" {
		d.mu.Unlock()
		t.Fatalf("restart used %q", c.Password)
	}
	d.mu.Unlock()

	// deleting the server drops it
	e.mustStatus(e.do("DELETE", "/api/relays/"+aid, nil), 200)
	statusWait(t, "removed", func() bool { _, ok := e.status(false).Servers[aid]; return !ok })
}

func TestServerStatusReconnectAndShutdown(t *testing.T) {
	e, d, clk, cancel, done := newStatusEnv(t)
	d.setErr("203.0.113.9", &relay.Error{Code: relay.CodeSSHTimeout, Msg: "连接超时：无法连到 203.0.113.9:22"})
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "b", "host": "203.0.113.9", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	statusWait(t, "error", func() bool { return strings.Contains(e.status(false).Servers[id].Error, "连接超时") })
	// retries with backoff (20, 40, 80, 80 ms …)
	statusWait(t, "retries", func() bool { return d.count("203.0.113.9") >= 4 })
	if v := e.status(false).Servers[id]; v.Online || v.At != nil {
		t.Fatalf("failing %+v", v)
	}
	// it comes back: the error clears with the first sample
	d.setErr("203.0.113.9", nil)
	x := d.exec("203.0.113.9")
	x.lines <- "cpu=3 mt=10 ma=5"
	statusWait(t, "recovered", func() bool { v := e.status(false).Servers[id]; return v.Online && v.Error == "" })
	// the stream breaks: error shown, reconnects
	n := d.count("203.0.113.9")
	close(x.lines)
	statusWait(t, "reconnect", func() bool { return d.count("203.0.113.9") > n })
	clk.add(statusOnlineTime + time.Second) // the error shows once the last sample is stale
	if v := e.status(false).Servers[id]; !strings.Contains(v.Error, "中断") {
		t.Fatalf("break error %+v", v)
	}
	// shutdown: RunServerStatus returns after every session ended
	d.mu.Lock()
	x2 := &statusExec{lines: make(chan string, 1)}
	d.ex["203.0.113.9"] = x2
	d.mu.Unlock()
	statusWait(t, "new session", func() bool { return x2.started.Load() == 1 })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunServerStatus did not return")
	}
	if x2.ended.Load() != 1 {
		t.Fatal("session still running after shutdown")
	}
}

func TestServerStatusNotLinuxAndBadCreds(t *testing.T) {
	m := newStatusMon()
	r := model.Relay{ID: 1, Enabled: true, Credentials: []byte("c"), HostKeyFingerprint: apiTestFP}
	m.ent[1] = &statusEntry{gen: 2}
	m.record(1, 1, relay.StatusSample{CPU: 5}) // an old worker
	if m.view(r, true, "").At != nil {
		t.Fatal("stale worker wrote")
	}
	m.fail(1, 2, statusErrText(relay.ErrStatusNotLinux), true)
	if v := m.view(r, true, ""); v.Error != relay.ErrStatusNotLinux.Msg || v.Connecting {
		t.Fatalf("%+v", v)
	}
	if statusErrText(nil) == "" {
		t.Fatal("empty error text")
	}
}

// A refused login is not retried by the running session, nor by a restart
// of the monitor, until permRetry or an edit of the login.
func TestServerStatusPermanentError(t *testing.T) {
	e, d, clk, cancel, done := newStatusEnv(t)
	d.setErr("203.0.113.20", &relay.Error{Code: relay.CodeSSHAuth, Msg: "登录失败：用户名或密码/私钥不正确"})
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "p", "host": "203.0.113.20", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "stale"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	statusWait(t, "error", func() bool { return strings.Contains(e.status(true).Servers[id].Error, "登录失败") })
	time.Sleep(300 * time.Millisecond) // many backoff periods
	if n := d.count("203.0.113.20"); n != 1 {
		t.Fatalf("auth failure retried %d times", n)
	}
	if v := e.status(true).Servers[id]; v.Connecting {
		t.Fatalf("parked shows connecting %+v", v)
	}
	// the monitor restarts: still parked
	clk.add(time.Minute)
	restartStatus(t, e, cancel, done)
	if v := e.status(false).Servers[id]; v.Connecting || v.Error == "" {
		t.Fatalf("after a restart %+v", v)
	}
	time.Sleep(200 * time.Millisecond)
	if n := d.count("203.0.113.20"); n != 1 {
		t.Fatalf("a restart retried a refused login: %d", n)
	}
	// editing the login tries again at once
	d.setErr("203.0.113.20", nil)
	e.mustStatus(e.do("PUT", "/api/relays/"+id, map[string]any{"saveCredentials": true, "credentials": map[string]any{"password": "new"}}), 200)
	statusWait(t, "redial", func() bool { return d.count("203.0.113.20") == 2 })
	statusWait(t, "error cleared", func() bool { return e.status(true).Servers[id].Error == "" })
	if !statusPermanent(&relay.Error{Code: relay.CodeHostKeyMismatch}) || statusPermanent(&relay.Error{Code: relay.CodeSSHTimeout}) ||
		!statusPermanent(errStatusCreds) || statusPermanent(errors.New("EOF")) {
		t.Fatal("statusPermanent")
	}
}

// A refused login is not retried by a restart of the whole process either
// (systemd restart loop, restarts by hand): the hold is kept in the store.
func TestServerStatusRefusedSurvivesProcessRestart(t *testing.T) {
	e, d, clk, cancel, done := newStatusEnv(t)
	d.setErr("203.0.113.21", &relay.Error{Code: relay.CodeSSHAuth, Msg: "登录失败：用户名或密码/私钥不正确"})
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "p", "host": "203.0.113.21", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "stale"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	statusWait(t, "error", func() bool { return strings.Contains(e.status(false).Servers[id].Error, "登录失败") })
	// a new process: fresh in-memory monitor, same database
	newMon := func() context.CancelFunc {
		cancel()
		<-done
		m := newStatusMon()
		w := &atomic.Bool{}
		w.Store(true)
		shortenStatus(m, clk, w)
		e.srv.stat = m
		ctx, c := context.WithCancel(context.Background())
		d2 := make(chan struct{})
		go func() { e.srv.RunServerStatus(ctx); close(d2) }()
		t.Cleanup(func() { c(); <-d2 })
		cancel, done = c, d2
		return c
	}
	clk.add(time.Minute)
	newMon()
	statusWait(t, "held error shown", func() bool { return strings.Contains(e.status(false).Servers[id].Error, "登录失败") })
	if v := e.status(false).Servers[id]; v.Connecting {
		t.Fatalf("held shows connecting %+v", v)
	}
	time.Sleep(200 * time.Millisecond)
	if n := d.count("203.0.113.21"); n != 1 {
		t.Fatalf("a process restart retried a refused login: %d", n)
	}
	// past the hold: a new process tries once, and a working login clears
	// the stored refusal
	clk.add(statusPermRetry)
	d.setErr("203.0.113.21", nil)
	newMon()
	statusWait(t, "retried", func() bool { return d.count("203.0.113.21") == 2 })
	x := d.exec("203.0.113.21")
	x.lines <- "cpu=1 rx=1 tx=1 up=5"
	statusWait(t, "cleared", func() bool {
		_, ok, err := e.srv.st.GetStatusRefused(context.Background(), rj.Relay.ID)
		return err == nil && !ok
	})
}

// A new login target starts from nothing; the same one keeps its last
// sample across leases and shows 连接中 rather than 离线 meanwhile.
func TestServerStatusRestartAndConnecting(t *testing.T) {
	e, d, clk, cancel, done := newStatusEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "r", "host": "203.0.113.30", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	e.status(true)
	x := d.exec("203.0.113.30")
	statusWait(t, "session", func() bool { return x.started.Load() == 1 })
	if v := e.status(true).Servers[id]; !v.Connecting || v.Online {
		t.Fatalf("connecting %+v", v)
	}
	x.lines <- "cpu=1 rx=1000 tx=1000 up=500"
	statusWait(t, "sample", func() bool { return e.status(true).Servers[id].Online })
	// rebooted with larger counters: uptime went back, no rate
	clk.add(3 * time.Second)
	x.lines <- "cpu=2 rx=900000 tx=900000 up=20"
	statusWait(t, "reboot", func() bool { return e.status(true).Servers[id].CPU == 2 })
	if v := e.status(true).Servers[id]; v.RxRate != 0 || v.TxRate != 0 {
		t.Fatalf("rate across reboot %+v", v)
	}
	// the monitor restarts: the last sample is kept and the server shows
	// 连接中 (not 离线) until the new session answers
	clk.add(statusOnlineTime + time.Second)
	restartStatus(t, e, cancel, done)
	if v := e.status(false).Servers[id]; !v.Connecting || v.Online || v.At == nil || v.CPU != 2 {
		t.Fatalf("resumed %+v", v)
	}
	statusWait(t, "resumed session", func() bool { return x.started.Load() == 2 })
	// a different machine: the old data is dropped
	e.mustStatus(e.do("PUT", "/api/relays/"+id, map[string]any{"host": "203.0.113.31", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw2"}}), 200)
	statusWait(t, "new host", func() bool { return d.count("203.0.113.31") == 1 })
	if v := e.status(true).Servers[id]; v.At != nil || v.CPU != 0 || !v.Connecting {
		t.Fatalf("old machine's data kept %+v", v)
	}
}

// The live topic "servers": a snapshot on subscribe, a frame soon after a
// sample, and frames every pubEvery even when nothing changed.
func TestServerStatusLiveTopic(t *testing.T) {
	e, d, _, _, _ := newStatusEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "l", "host": "203.0.113.40", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	x := d.exec("203.0.113.40")
	statusWait(t, "session", func() bool { return x.started.Load() == 1 })
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c) // hello
	send(t, c, map[string]any{"op": "sub", "topics": []string{"servers"}})
	var p struct {
		Servers map[string]serverStatusView `json:"servers"`
	}
	f := readUntil(t, c, "servers")
	if err := json.Unmarshal(f.Data, &p); err != nil || len(p.Servers) != 1 || !p.Servers[id].Connecting {
		t.Fatalf("snapshot %s", f.Data)
	}
	x.lines <- "cpu=7 mt=10 ma=5"
	for {
		f = readUntil(t, c, "servers")
		_ = json.Unmarshal(f.Data, &p)
		if v := p.Servers[id]; v.Online {
			if v.CPU != 7 {
				t.Fatalf("pushed %+v", v)
			}
			break
		}
	}
	// nothing changes: still pushed every pubEvery (so 在线 can age out)
	start := time.Now()
	readUntil(t, c, "servers")
	readUntil(t, c, "servers")
	if el := time.Since(start); el < 150*time.Millisecond || el > 3*time.Second {
		t.Fatalf("two idle frames took %v", el)
	}
}

// v0.33: subscribing to the live topic "servers" is what watches the page:
// the SSH fallback starts at once and reports are asked for every 3 s;
// after the last subscriber left (and the grace) it stops.
func TestServerStatusLiveSubscriptionWatches(t *testing.T) {
	e, d, clk, _, _ := newStatusEnvWatch(t, nil)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "s", "host": "203.0.113.80", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	tok := withReportHash(t, e, rj.Relay.ID)
	time.Sleep(50 * time.Millisecond)
	if d.count("203.0.113.80") != 0 {
		t.Fatal("SSH while nobody watches")
	}
	if _, out, _ := agentPost(t, e, "203.0.113.80", "Bearer "+tok, agentBody); out.Next != 30 {
		t.Fatalf("idle %+v", out)
	}
	clk.add(agentFresh + time.Second) // the report is old: SSH would be the fallback
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c) // hello
	send(t, c, map[string]any{"op": "sub", "topics": []string{"servers"}})
	readUntil(t, c, "servers")
	statusWait(t, "ssh on subscribe", func() bool { return d.count("203.0.113.80") == 1 })
	if _, out, _ := agentPost(t, e, "203.0.113.80", "Bearer "+tok, agentBody); out.Next != 3 {
		t.Fatalf("watched %+v", out)
	}
	send(t, c, map[string]any{"op": "unsub", "topics": []string{"servers"}})
	statusWait(t, "unsubscribed", func() bool { return !e.srv.live.subscribed(topicServers) })
	if _, out, _ := agentPost(t, e, "203.0.113.80", "Bearer "+tok, agentBody); out.Next != 3 {
		t.Fatalf("within the grace %+v", out)
	}
	clk.add(statusWatchGrace)
	if _, out, _ := agentPost(t, e, "203.0.113.80", "Bearer "+tok, agentBody); out.Next != 30 {
		t.Fatalf("after the grace %+v", out)
	}
}
