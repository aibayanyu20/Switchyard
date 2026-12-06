package api

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func newStatusEnv(t *testing.T) (*testEnv, *statusDialer, *fakeClock, context.CancelFunc, chan struct{}) {
	e := newAuthedEnv(t)
	d := &statusDialer{ex: map[string]*statusExec{}, err: map[string]error{}, dials: map[string]int{}}
	e.srv.dialer = d
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	m := e.srv.stat
	m.now = clk.now
	m.tick = 10 * time.Millisecond
	m.backoffMin, m.backoffMax = 20*time.Millisecond, 80*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunServerStatus(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e, d, clk, cancel, done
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

func TestServerStatusLeaseAndRates(t *testing.T) {
	e, d, clk, _, _ := newStatusEnv(t)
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
	un := mk("未信任", "203.0.113.3", nil)
	if r, err := e.st.GetRelay(context.Background(), un.ID); err != nil {
		t.Fatal(err)
	} else {
		r.HostKeyFingerprint = ""
		if _, err := e.st.UpdateRelay(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	aid := itoa(a.ID)

	// no lease: nothing dials, only the eligible server is listed
	time.Sleep(50 * time.Millisecond)
	st := e.status(false)
	if len(st.Servers) != 1 || st.Servers[aid].Online || st.Servers[aid].At != nil || d.count("203.0.113.1") != 0 {
		t.Fatalf("before lease: %+v dials %d", st, d.count("203.0.113.1"))
	}

	// ?live=1 starts one session
	e.status(true)
	statusWait(t, "dial", func() bool { return d.count("203.0.113.1") == 1 })
	x := d.exec("203.0.113.1")
	x.lines <- "cpu=12.5 mt=1000 ma=400 dt=5000 du=2000 rx=1000 tx=500 up=100 l1=0.25 l5=0.2 l15=0.1"
	statusWait(t, "sample", func() bool { return e.status(false).Servers[aid].At != nil })
	v := e.status(false).Servers[aid]
	if !v.Online || v.CPU != 12.5 || v.MemUsed != 600 || v.MemTotal != 1000 || v.DiskUsed != 2000 || v.DiskTotal != 5000 ||
		v.RxTotal != 1000 || v.TxTotal != 500 || v.RxRate != 0 || v.Uptime != 100 || v.Load1 != 0.25 ||
		v.Load5 != 0.2 || v.Load15 != 0.1 {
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

	// lease + grace over: the session closes, the last sample stays
	clk.add(statusLeaseTime + statusGraceTime)
	statusWait(t, "session closed", func() bool { return x.ended.Load() == 1 && x.closed.Load() })
	if v = e.status(false).Servers[aid]; v.At == nil || v.Online {
		t.Fatalf("after lease %+v", v)
	}
	time.Sleep(50 * time.Millisecond)
	if n := d.count("203.0.113.1"); n != 1 {
		t.Fatalf("redialled without a lease: %d", n)
	}

	// a new lease reconnects; editing the login restarts the session
	e.status(true)
	statusWait(t, "second dial", func() bool { return d.count("203.0.113.1") == 2 })
	e.mustStatus(e.do("PUT", "/api/relays/"+aid, map[string]any{"saveCredentials": true, "credentials": map[string]any{"password": "new"}}), 200)
	statusWait(t, "third dial", func() bool { return d.count("203.0.113.1") == 3 })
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
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "b", "host": "203.0.113.9", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	d.setErr("203.0.113.9", &relay.Error{Code: relay.CodeSSHTimeout, Msg: "连接超时：无法连到 203.0.113.9:22"})
	e.status(true)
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
	m.ent[1] = &statusEntry{gen: 2}
	m.record(1, 1, relay.StatusSample{CPU: 5}) // an old worker
	if m.view(1, false).At != nil {
		t.Fatal("stale worker wrote")
	}
	m.fail(1, 2, statusErrText(relay.ErrStatusNotLinux), true)
	if v := m.view(1, false); v.Error != relay.ErrStatusNotLinux.Msg {
		t.Fatalf("%+v", v)
	}
	if statusErrText(nil) == "" {
		t.Fatal("empty error text")
	}
}

// A refused login is not retried while the page stays open, nor by a new
// lease, until permRetry or an edit of the login.
func TestServerStatusPermanentError(t *testing.T) {
	e, d, clk, _, _ := newStatusEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "p", "host": "203.0.113.20", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "stale"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	d.setErr("203.0.113.20", &relay.Error{Code: relay.CodeSSHAuth, Msg: "登录失败：用户名或密码/私钥不正确"})
	if v := e.status(true).Servers[id]; !v.Connecting {
		t.Fatalf("first answer %+v", v)
	}
	statusWait(t, "error", func() bool { return strings.Contains(e.status(true).Servers[id].Error, "登录失败") })
	time.Sleep(300 * time.Millisecond) // many backoff periods
	if n := d.count("203.0.113.20"); n != 1 {
		t.Fatalf("auth failure retried %d times", n)
	}
	if v := e.status(true).Servers[id]; v.Connecting {
		t.Fatalf("parked shows connecting %+v", v)
	}
	// the lease lapses and comes back: still parked
	clk.add(statusLeaseTime + statusGraceTime + time.Second)
	statusWait(t, "stopped", func() bool {
		e.srv.stat.mu.Lock()
		defer e.srv.stat.mu.Unlock()
		return !e.srv.stat.ent[rj.Relay.ID].running
	})
	if v := e.status(true).Servers[id]; v.Connecting || v.Error == "" {
		t.Fatalf("after lapse %+v", v)
	}
	time.Sleep(200 * time.Millisecond)
	if n := d.count("203.0.113.20"); n != 1 {
		t.Fatalf("new lease retried a refused login: %d", n)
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

// A new login target starts from nothing; the same one keeps its last
// sample across leases and shows 连接中 rather than 离线 meanwhile.
func TestServerStatusRestartAndConnecting(t *testing.T) {
	e, d, clk, _, _ := newStatusEnv(t)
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
	// lease lapses: last sample kept; the next ?live=1 says connecting
	clk.add(statusLeaseTime + statusGraceTime + time.Second)
	statusWait(t, "closed", func() bool { return x.ended.Load() == 1 })
	if v := e.status(false).Servers[id]; v.Connecting || v.Online || v.At == nil {
		t.Fatalf("idle %+v", v)
	}
	if v := e.status(true).Servers[id]; !v.Connecting || v.At == nil || v.CPU != 2 {
		t.Fatalf("resumed %+v", v)
	}
	// a different machine: the old data is dropped
	statusWait(t, "resumed session", func() bool { return x.started.Load() == 2 })
	e.mustStatus(e.do("PUT", "/api/relays/"+id, map[string]any{"host": "203.0.113.31", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw2"}}), 200)
	statusWait(t, "new host", func() bool { return d.count("203.0.113.31") == 1 })
	if v := e.status(true).Servers[id]; v.At != nil || v.CPU != 0 || !v.Connecting {
		t.Fatalf("old machine's data kept %+v", v)
	}
}
