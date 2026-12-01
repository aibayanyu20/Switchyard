package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// slowClash is a /connections fake that counts hits, tracks how many
// requests run at once and can be slowed down.
type slowClash struct {
	hits     atomic.Int32
	inflight atomic.Int32
	maxIn    atomic.Int32
	delay    atomic.Int64 // nanoseconds
}

func (f *slowClash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	n := f.inflight.Add(1)
	defer f.inflight.Add(-1)
	for {
		m := f.maxIn.Load()
		if n <= m || f.maxIn.CompareAndSwap(m, n) {
			break
		}
	}
	if d := time.Duration(f.delay.Load()); d > 0 {
		time.Sleep(d)
	}
	_, _ = w.Write([]byte(`{"connections":[]}`))
}

func newFastEnv(t *testing.T) (*testEnv, *slowClash) {
	t.Helper()
	fc := &slowClash{}
	cs := httptest.NewServer(fc)
	t.Cleanup(cs.Close)
	e := newEnv(t, "/nonexistent/sing-box", strings.TrimPrefix(cs.URL, "http://"))
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	return e, fc
}

func startPoller(t *testing.T, e *testEnv) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunActivityPoller(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("poller did not stop")
		}
	})
}

// hitsDuring returns how many polls reached the fake during d.
func hitsDuring(fc *slowClash, d time.Duration) int32 {
	before := fc.hits.Load()
	time.Sleep(d)
	return fc.hits.Load() - before
}

// v0.16: without ?fast the poller keeps its slow cadence; a ?fast=1 request
// raises it at once, the lease lapses back to the slow cadence, and polls
// never overlap.
func TestActivityFastCadence(t *testing.T) {
	e, fc := newFastEnv(t)
	e.srv.activityEvery = 300 * time.Millisecond
	e.srv.activityFastEvery = 30 * time.Millisecond
	e.srv.activityFastLease = 200 * time.Millisecond
	fc.delay.Store(int64(2 * time.Millisecond))
	startPoller(t, e)

	// Slow: about one poll per 300 ms (the 30 ms ticks are no-ops).
	if n := hitsDuring(fc, 650*time.Millisecond); n < 1 || n > 4 {
		t.Fatalf("slow cadence: %d polls in 650 ms", n)
	}

	// Fast: the kick polls right away, then every 30 ms.
	before := fc.hits.Load()
	e.mustStatus(e.do("GET", "/api/devices/activity?fast=1", nil), 200)
	time.Sleep(180 * time.Millisecond)
	if n := fc.hits.Load() - before; n < 4 {
		t.Fatalf("fast cadence: only %d polls in 180 ms", n)
	}

	// The lease (200 ms from the request) lapses: back to slow.
	time.Sleep(150 * time.Millisecond)
	if n := hitsDuring(fc, 600*time.Millisecond); n > 3 {
		t.Fatalf("after the lease: %d polls in 600 ms", n)
	}
	if m := fc.maxIn.Load(); m > 1 {
		t.Fatalf("%d polls ran at once", m)
	}
}

// Renewing the lease on every request (as a device page does) keeps the
// fast cadence but never polls more often than it: requests do not poll.
func TestActivityFastRateLimit(t *testing.T) {
	e, fc := newFastEnv(t)
	e.srv.activityEvery = time.Hour
	e.srv.activityFastEvery = 40 * time.Millisecond
	e.srv.activityFastLease = time.Second
	startPoller(t, e)
	time.Sleep(20 * time.Millisecond) // the immediate first poll

	before := fc.hits.Load()
	start := time.Now()
	reqs := 0
	for time.Since(start) < 400*time.Millisecond {
		e.mustStatus(e.do("GET", "/api/devices/activity?fast=true", nil), 200)
		reqs++
	}
	el := time.Since(start)
	n := fc.hits.Load() - before
	// At most one poll per 40 ms tick plus the kick at the start.
	if limit := int32(el/(40*time.Millisecond)) + 2; n > limit {
		t.Fatalf("%d polls for %d requests in %v (limit %d)", n, reqs, el, limit)
	}
	if n < 3 {
		t.Fatalf("fast cadence not kept: %d polls in %v", n, el)
	}
	if m := fc.maxIn.Load(); m > 1 {
		t.Fatalf("%d polls ran at once", m)
	}
}

// The handler never waits for a poll, even while one is stuck and the kick
// channel is full.
func TestActivityFastNeverBlocks(t *testing.T) {
	e, fc := newFastEnv(t)
	e.srv.activityEvery = time.Hour
	e.srv.activityFastEvery = 20 * time.Millisecond
	e.srv.activityFastLease = 30 * time.Millisecond
	fc.delay.Store(int64(time.Second))
	startPoller(t, e) // the first poll hangs for 1 s
	time.Sleep(20 * time.Millisecond)
	for i := range 5 {
		start := time.Now()
		e.mustStatus(e.do("GET", "/api/devices/activity?fast=1", nil), 200)
		if d := time.Since(start); d > 300*time.Millisecond {
			t.Fatalf("request %d took %v", i, d)
		}
		time.Sleep(40 * time.Millisecond) // let the lease lapse so each one kicks
	}
	fc.delay.Store(0)
}

// Lease bookkeeping and the response fields, on the controllable clock and
// without a running poller.
func TestActivityFastLeaseAndShape(t *testing.T) {
	e, _, clock := newActivityEnv(t)
	get := func(path string) map[string]any {
		var m map[string]any
		e.mustStatus(e.do("GET", path, nil), 200).json(t, &m)
		return m
	}
	m := get("/api/devices/activity")
	for _, k := range []string{"available", "gatewayActive", "devices", "intervalSec", "polledAt"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing %q in %v", k, m)
		}
	}
	if m["intervalSec"] != float64(10) || m["polledAt"] != nil {
		t.Fatalf("idle %v", m)
	}
	if len(e.srv.actKick) != 0 {
		t.Fatal("plain request kicked the poller")
	}

	// fast=1 starts a 15 s lease and kicks once; renewing a live lease
	// does not kick again; other values are ignored.
	if m = get("/api/devices/activity?fast=1"); m["intervalSec"] != float64(2) {
		t.Fatalf("fast %v", m)
	}
	if len(e.srv.actKick) != 1 {
		t.Fatal("lease start did not kick")
	}
	<-e.srv.actKick
	clock.Add(int64(5 * time.Second))
	get("/api/devices/activity?fast=true")
	if len(e.srv.actKick) != 0 {
		t.Fatal("renewing a live lease kicked")
	}
	// Renewed at +5 s: still fast at +19 s, slow at +21 s.
	clock.Add(int64(14 * time.Second))
	if m = get("/api/devices/activity?fast=0"); m["intervalSec"] != float64(2) {
		t.Fatalf("renewed lease lapsed early %v", m)
	}
	clock.Add(int64(2 * time.Second))
	if m = get("/api/devices/activity"); m["intervalSec"] != float64(10) {
		t.Fatalf("lease did not lapse %v", m)
	}
	if len(e.srv.actKick) != 0 {
		t.Fatal("fast=0 kicked")
	}
	// A new lease after expiry kicks again; a full channel never blocks.
	get("/api/devices/activity?fast=1")
	clock.Add(int64(time.Minute))
	get("/api/devices/activity?fast=1")
	if len(e.srv.actKick) != 1 {
		t.Fatalf("kick channel %d", len(e.srv.actKick))
	}
}
