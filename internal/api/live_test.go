package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type liveFrame struct {
	T    string          `json:"t"`
	At   time.Time       `json:"at"`
	Data json.RawMessage `json:"data"`
}

func (e *testEnv) wsURL() string { return "ws" + strings.TrimPrefix(e.ts.URL, "http") + "/api/live" }

// dialLive opens /api/live with the env's session cookie and a same-origin
// Origin (hdr overrides / adds headers).
func (e *testEnv) dialLive(t *testing.T, hdr http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := http.Header{"Origin": {e.ts.URL}}
	for k, v := range hdr {
		h[k] = v
	}
	if v, ok := hdr["Origin"]; ok && len(v) == 1 && v[0] == "" {
		h.Del("Origin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, e.wsURL(), &websocket.DialOptions{HTTPClient: e.c, HTTPHeader: h})
	if c != nil {
		t.Cleanup(func() { _ = c.CloseNow() })
	}
	return c, res, err
}

func readFrame(t *testing.T, c *websocket.Conn) liveFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var f liveFrame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("frame %s: %v", b, err)
	}
	return f
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// readUntil reads frames until one of topic arrives.
func readUntil(t *testing.T, c *websocket.Conn, topic string) liveFrame {
	t.Helper()
	for range 20 {
		if f := readFrame(t, c); f.T == topic {
			return f
		}
	}
	t.Fatalf("no %s frame", topic)
	return liveFrame{}
}

func TestLiveHandshakeRejections(t *testing.T) {
	e := newAuthedEnv(t)
	// plain GET: 426
	e.mustStatus(e.do("GET", "/api/live", nil), 426)
	// missing Origin: 403
	if _, res, err := e.dialLive(t, http.Header{"Origin": {""}}); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("no origin: %v %v", err, res)
	}
	// foreign Origin: 403
	if _, res, err := e.dialLive(t, http.Header{"Origin": {"http://evil.example"}}); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("foreign origin: %v %v", err, res)
	}
	// cross-site fetch metadata: 403
	if _, res, err := e.dialLive(t, http.Header{"Sec-Fetch-Site": {"cross-site"}}); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("cross-site: %v %v", err, res)
	}
	// behind a proxy: X-Forwarded-Host names the browser's host
	if c, _, err := e.dialLive(t, http.Header{"Origin": {"https://router.example"}, "X-Forwarded-Host": {"router.example"}}); err != nil {
		t.Fatalf("proxied: %v", err)
	} else {
		_ = c.Close(websocket.StatusNormalClosure, "")
	}
	// no session: 401
	anon := &testEnv{t: t, srv: e.srv, ts: e.ts, c: &http.Client{}, st: e.st}
	if _, res, err := anon.dialLive(t, nil); err == nil || res == nil || res.StatusCode != 401 {
		t.Fatalf("anon: %v %v", err, res)
	}
	// limits: 429
	e.srv.live.maxPerSession = 1
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c) // hello
	if _, res, err := e.dialLive(t, nil); err == nil || res == nil || res.StatusCode != 429 {
		t.Fatalf("limit: %v %v", err, res)
	}
}

func TestLiveProtocol(t *testing.T) {
	e := newAuthedEnv(t)
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	hello := readFrame(t, c)
	var hd struct {
		V      int      `json:"v"`
		Topics []string `json:"topics"`
	}
	_ = json.Unmarshal(hello.Data, &hd)
	if hello.T != "hello" || hd.V != 1 || len(hd.Topics) != 8 {
		t.Fatalf("hello %+v", hello)
	}
	send(t, c, map[string]any{"op": "sub", "topics": []string{"devices", "gateway", "nope"}})
	got := map[string]liveFrame{}
	for len(got) < 3 {
		f := readFrame(t, c)
		got[f.T] = f
	}
	var dev struct {
		Available   bool           `json:"available"`
		Devices     map[string]any `json:"devices"`
		IntervalSec int            `json:"intervalSec"`
	}
	_ = json.Unmarshal(got["devices"].Data, &dev)
	if dev.Available || dev.Devices == nil || dev.IntervalSec != 2 {
		t.Fatalf("devices snapshot %s", got["devices"].Data)
	}
	if !strings.Contains(string(got["error"].Data), "unknown_topic") {
		t.Fatalf("error %s", got["error"].Data)
	}
	if !strings.Contains(string(got["gateway"].Data), `"available":false`) {
		t.Fatalf("gateway %s", got["gateway"].Data)
	}
	// A fast subscriber moves the poll cadence to 2 s; unsub drops it.
	if e.srv.activityIntervalSec() != 2 || !e.srv.live.fast() {
		t.Fatal("not fast with a subscriber")
	}
	send(t, c, map[string]any{"op": "unsub", "topics": []string{"devices", "gateway"}})
	send(t, c, map[string]any{"op": "ping"})
	readUntil(t, c, "pong")
	if e.srv.activityIntervalSec() != 10 || e.srv.live.fast() {
		t.Fatal("still fast after unsub")
	}
	// alerts topic: snapshot, then a push when the open set changes
	send(t, c, map[string]any{"op": "sub", "topics": []string{"alerts"}})
	if f := readUntil(t, c, "alerts"); !strings.Contains(string(f.Data), `"alerts":[]`) {
		t.Fatalf("alerts %s", f.Data)
	}
	_ = e.st.RaiseAlert(context.Background(), "host_quota", "host", "warn", "x")
	e.srv.publishAlertsIfChanged(context.Background())
	if f := readUntil(t, c, "alerts"); !strings.Contains(string(f.Data), "host_quota") {
		t.Fatalf("alerts push %s", f.Data)
	}
	// a bad message closes with 1008
	_ = c.Write(context.Background(), websocket.MessageText, []byte("{nope"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("close %v", err)
			}
			break
		}
	}
	liveWait(t, func() bool { return e.srv.live.count() == 0 && e.srv.live.topicSubs[topicAlerts].Load() == 0 })
}

func liveWait(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Logout closes the session's sockets with 4401.
func TestLiveSessionEnd(t *testing.T) {
	e := newAuthedEnv(t)
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c)
	e.mustStatus(e.do("POST", "/api/auth/logout", nil), 204)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != liveCloseSessionEnded {
		t.Fatalf("want 4401, got %v", err)
	}
}

// Heartbeat re-validates the session (here: the password changed under it).
func TestLiveHeartbeatRevalidates(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.live.heartbeat = 50 * time.Millisecond
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c)
	if err := e.st.SetAdminPasswordHash(context.Background(), "different-hash"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != liveCloseSessionEnded {
		t.Fatalf("want 4401, got %v", err)
	}
}

// The hub coalesces: a client that is not draining keeps only the newest
// frame per topic, and publish never blocks however slow the client is.
func TestLiveHubCoalescing(t *testing.T) {
	h := newLiveHub()
	c := &liveClient{notify: make(chan struct{}, 1), done: make(chan struct{})}
	h.add(c)
	h.setTopics(c, 1<<topicDevices|1<<topicNodes)
	start := time.Now()
	for i := range 10000 {
		h.publish(topicDevices, func() any { return map[string]int{"n": i} })
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("publish too slow: %v", d)
	}
	p := c.take()
	if !strings.Contains(string(p[topicDevices]), `"n":9999`) || p[topicGateway] != nil {
		t.Fatalf("pending %s / %s", p[topicDevices], p[topicGateway])
	}
	// Nobody subscribed: build never runs.
	h.publish(topicHost, func() any { t.Fatal("built without subscribers"); return nil })
	// Counters follow the bitset.
	if h.topicSubs[topicDevices].Load() != 1 || h.fastSubs.Load() != 1 {
		t.Fatal("counters")
	}
	h.remove(c)
	if h.topicSubs[topicDevices].Load() != 0 || h.topicSubs[topicNodes].Load() != 0 || h.fastSubs.Load() != 0 {
		t.Fatal("counters after remove")
	}
}

// A real socket that never reads: the publisher (the activity poller) is
// never held up, and the stuck socket is closed after the write timeout.
func TestLiveSlowClientNeverBlocksPublisher(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.live.writeTimeout = 200 * time.Millisecond
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c)
	send(t, c, map[string]any{"op": "sub", "topics": []string{"nodes"}})
	liveWait(t, func() bool { return e.srv.live.subscribed(topicNodes) })
	big := strings.Repeat("x", 1<<20)
	start := time.Now()
	for i := range 200 { // ~200 MB offered to a client that reads nothing
		e.srv.live.publish(topicNodes, func() any { return map[string]string{"pad": big, "i": fmt.Sprint(i)} })
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("publisher blocked for %v", d)
	}
	liveWait(t, func() bool { return e.srv.live.count() == 0 })
}

// While a socket watches a fast topic the real poller runs at the fast
// cadence; when it leaves, the slow cadence resumes.
func TestLiveDrivesPollerCadence(t *testing.T) {
	e, fc := newFastEnv(t)
	e.srv.activityEvery = 400 * time.Millisecond
	e.srv.activityFastEvery = 40 * time.Millisecond
	startPoller(t, e)
	time.Sleep(100 * time.Millisecond)
	if n := hitsDuring(fc, 400*time.Millisecond); n > 3 {
		t.Fatalf("slow cadence: %d polls", n)
	}
	c, _, err := e.dialLive(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	readFrame(t, c)
	send(t, c, map[string]any{"op": "sub", "topics": []string{"gateway"}})
	readUntil(t, c, "gateway")
	if n := hitsDuring(fc, 400*time.Millisecond); n < 5 {
		t.Fatalf("fast cadence: %d polls", n)
	}
	// pushes arrive without asking
	readUntil(t, c, "gateway")
	_ = c.Close(websocket.StatusNormalClosure, "")
	liveWait(t, func() bool { return !e.srv.live.fast() })
	time.Sleep(450 * time.Millisecond)
	if n := hitsDuring(fc, 400*time.Millisecond); n > 3 {
		t.Fatalf("back to slow: %d polls", n)
	}
	if fc.maxIn.Load() > 1 {
		t.Fatal("polls overlapped")
	}
}

// Many sockets subscribing and unsubscribing while the poller publishes
// (run with -race).
func TestLiveHubConcurrency(t *testing.T) {
	e := newAuthedEnv(t)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			e.srv.publishPoll()
			e.srv.live.publish(topicHost, func() any { return e.srv.hostStatus(context.Background()) })
			time.Sleep(time.Millisecond)
		}
	}()
	var cw sync.WaitGroup
	for range 4 {
		c, _, err := e.dialLive(t, nil)
		if err != nil {
			t.Fatal(err)
		}
		cw.Add(1)
		go func() {
			defer cw.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for i := range 20 {
				op := "sub"
				if i%2 == 1 {
					op = "unsub"
				}
				b, _ := json.Marshal(map[string]any{"op": op, "topics": []string{"devices", "nodes", "host", "gateway"}})
				if c.Write(ctx, websocket.MessageText, b) != nil {
					return
				}
			}
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()
		go func() { // drain
			for {
				if _, _, err := c.Read(context.Background()); err != nil {
					return
				}
			}
		}()
	}
	cw.Wait()
	close(stop)
	wg.Wait()
	liveWait(t, func() bool { return e.srv.live.count() == 0 && !e.srv.live.fast() })
	e.srv.CloseLive()
	if _, res, err := e.dialLive(t, nil); err == nil || res == nil || res.StatusCode != 429 {
		t.Fatalf("after CloseLive: %v %v", err, res)
	}
}
