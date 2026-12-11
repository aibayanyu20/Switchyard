package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/relay"
)

const statusTestPassword = "status-test-password"

type statusExec struct {
	closed atomic.Bool
}

func (x *statusExec) Run(context.Context, string, io.Reader, bool) (string, string, int, error) {
	return "", "", 0, errors.New("SSH check must not run commands")
}
func (x *statusExec) Close() error { x.closed.Store(true); return nil }

type statusDialer struct {
	mu    sync.Mutex
	ex    map[string]*statusExec
	err   map[string]error
	dials map[string]int
	wait  <-chan struct{}
}

func (d *statusDialer) Dial(_ context.Context, t relay.Target, _ relay.Credentials, _ string) (relay.Executor, string, error) {
	d.mu.Lock()
	d.dials[t.Host]++
	d.mu.Unlock()
	return nil, "", errors.New("SSH check must use a plain login")
}

func (d *statusDialer) DialPlain(ctx context.Context, t relay.Target, c relay.Credentials, wantFP string) (relay.Executor, string, error) {
	d.mu.Lock()
	d.dials[t.Host]++
	x, err := &statusExec{}, d.err[t.Host]
	d.ex[t.Host] = x
	d.mu.Unlock()
	if d.wait != nil {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-d.wait:
		}
	}
	if err != nil {
		return nil, "", err
	}
	if c.Password != statusTestPassword || wantFP != apiTestFP {
		return nil, "", errors.New("wrong SSH credentials or fingerprint")
	}
	return x, apiTestFP, nil
}

func (d *statusDialer) count(host string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials[host]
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

// newStatusEnv runs the report monitor with the page always watched.
func newStatusEnv(t *testing.T) (*testEnv, *statusDialer, *fakeClock, context.CancelFunc, chan struct{}) {
	w := &atomic.Bool{}
	w.Store(true)
	return newStatusEnvWatch(t, w)
}

// shortenStatus makes m fast and fake-clocked; watched = w.
func shortenStatus(m *statusMon, clk *fakeClock, w *atomic.Bool) {
	m.now = clk.now
	m.tick = 10 * time.Millisecond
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

func addSSHCheckServer(t *testing.T, e *testEnv, host string, save bool) int64 {
	t.Helper()
	var r relayJSON
	e.mustStatus(e.do("POST", "/api/servers", map[string]any{
		"name": host, "host": host, "hostKeyFingerprint": apiTestFP,
		"saveCredentials": save, "credentials": map[string]any{"password": statusTestPassword},
	}), http.StatusCreated).json(t, &r)
	return r.Relay.ID
}

func TestServerStatusManualSSHCheck(t *testing.T) {
	e, d, _, _, _ := newStatusEnv(t)
	const host, otherHost, noLoginHost = "203.0.113.14", "203.0.113.15", "203.0.113.16"
	id := addSSHCheckServer(t, e, host, true)
	addSSHCheckServer(t, e, otherHost, true)
	noLogin := addSSHCheckServer(t, e, noLoginHost, false)

	for i := 0; i < 3; i++ {
		views := e.status(true).Servers
		if len(views) != 3 || views[itoa(id)].Online || views[itoa(id)].At != nil || views[itoa(noLogin)].Online {
			t.Fatalf("expected unreported servers offline: %+v", views)
		}
		time.Sleep(15 * time.Millisecond) // allow multiple monitor ticks
	}
	if d.count(host) != 0 || d.count(otherHost) != 0 {
		t.Fatal("status polling triggered SSH")
	}

	path := "/api/servers/" + itoa(id) + "/ssh-check"
	e.mustStatus(e.do("POST", path, nil), http.StatusOK)
	if d.count(host) != 1 || d.count(otherHost) != 0 || !d.ex[host].closed.Load() {
		t.Fatal("check must connect to only the requested server and close the connection")
	}
	if v := e.status(true).Servers[itoa(id)]; v.Online || v.At != nil {
		t.Fatalf("SSH success replaced reporting status: %+v", v)
	}
	e.mustStatus(e.do("POST", "/api/servers/"+itoa(noLogin)+"/ssh-check", nil), http.StatusBadRequest)
	if d.count(noLoginHost) != 0 {
		t.Fatal("connected without saved credentials")
	}

	d.mu.Lock()
	d.err[host] = &relay.Error{Code: relay.CodeSSHAuth, Msg: "SSH 登录失败 " + statusTestPassword}
	d.mu.Unlock()
	res := e.mustStatus(e.do("POST", path, nil), http.StatusBadGateway)
	if body := string(res.body); strings.Contains(body, statusTestPassword) || !strings.Contains(body, "SSH 登录失败") {
		t.Fatalf("expected a redacted error: %s", body)
	}
	time.Sleep(50 * time.Millisecond)
	if d.count(host) != 2 {
		t.Fatal("failed check retried without a click")
	}
}

func TestServerStatusDuplicateSSHCheck(t *testing.T) {
	e, d, _, _, _ := newStatusEnv(t)
	const host = "203.0.113.18"
	id := addSSHCheckServer(t, e, host, true)
	path := "/api/servers/" + itoa(id) + "/ssh-check"
	release := make(chan struct{})
	d.wait = release
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	done := make(chan int, 1)
	go func() { done <- e.do("POST", path, nil).status }()
	statusWait(t, "manual SSH login", func() bool { return d.count(host) == 1 })
	e.mustStatus(e.do("POST", path, nil), http.StatusConflict)
	unblock()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("first check returned %d", code)
	}
	if d.count(host) != 1 {
		t.Fatal("duplicate check opened another connection")
	}
}

func TestServerStatusLiveTopic(t *testing.T) {
	e, d, _, _, _ := newStatusEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "l", "host": "203.0.113.40", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": statusTestPassword}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	token := withReportHash(t, e, rj.Relay.ID)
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
	if err := json.Unmarshal(f.Data, &p); err != nil || len(p.Servers) != 1 || p.Servers[id].Online || p.Servers[id].At != nil {
		t.Fatalf("snapshot %s", f.Data)
	}
	if code, _, _ := agentPost(t, e, "203.0.113.40", "Bearer "+token, agentBody); code != http.StatusOK {
		t.Fatalf("report: %d", code)
	}
	for {
		f = readUntil(t, c, "servers")
		_ = json.Unmarshal(f.Data, &p)
		if v := p.Servers[id]; v.Online {
			if v.CPU != 12.5 {
				t.Fatalf("pushed %+v", v)
			}
			break
		}
	}
	if d.count("203.0.113.40") != 0 {
		t.Fatal("live subscription triggered SSH")
	}
	// nothing changes: still pushed every pubEvery (so 在线 can age out)
	start := time.Now()
	readUntil(t, c, "servers")
	readUntil(t, c, "servers")
	if el := time.Since(start); el < 150*time.Millisecond || el > 3*time.Second {
		t.Fatalf("two idle frames took %v", el)
	}
}

// Live subscriptions increase the frequency of reports until the grace period ends.
func TestServerStatusLiveSubscriptionWatches(t *testing.T) {
	e, d, clk, _, _ := newStatusEnvWatch(t, nil)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "s", "host": "203.0.113.80", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": statusTestPassword}}), 200).json(t, &rj)
	tok := withReportHash(t, e, rj.Relay.ID)
	time.Sleep(50 * time.Millisecond)
	if d.count("203.0.113.80") != 0 {
		t.Fatal("SSH while nobody watches")
	}
	if _, out, _ := agentPost(t, e, "203.0.113.80", "Bearer "+tok, agentBody); out.Next != 30 {
		t.Fatalf("idle %+v", out)
	}
	clk.add(agentFresh + time.Second)
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c) // hello
	send(t, c, map[string]any{"op": "sub", "topics": []string{"servers"}})
	readUntil(t, c, "servers")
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
	if d.count("203.0.113.80") != 0 {
		t.Fatal("stale report triggered SSH")
	}
}
