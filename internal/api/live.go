package api

// v0.16 实时推送 (docs/API.md "实时推送 /api/live"): one authenticated
// WebSocket per browser tab that multiplexes topics (device speed, gateway
// total, per-node traffic, failover state, this host's NIC, open alerts,
// 我的服务器 live status and home → server latency).
//
// Publishers never block: each client keeps at most one pending frame per
// topic (a newer snapshot replaces an unsent one) and its own writer
// goroutine drains them. A slow or stuck client therefore only ever delays
// itself; after liveWriteTimeout its socket is closed. Nobody subscribed to
// a topic = publish returns before even building the payload.

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Live topics. Order = the order pending frames are written in.
const (
	topicDevices = iota
	topicGateway
	topicNodes
	topicFailover
	topicHost
	topicAlerts
	topicServers    // 服务器实时状态 (serverstatus.go)
	topicServerPing // 家到服务器的延迟 (serverping.go)
	nTopics
)

// Extra frame slots after the topics (coalesced like topics).
const (
	slotError = nTopics + iota
	slotPong
	nSlots
)

var topicNames = [nTopics]string{"devices", "gateway", "nodes", "failover", "host", "alerts", "servers", "serverPing"}

// fastTopics need the 2 s activity poll while anyone watches them.
const fastTopicMask = 1<<topicDevices | 1<<topicGateway | 1<<topicNodes

const liveProtocolVersion = 1

// WebSocket close codes beyond the standard ones.
const (
	liveCloseSessionEnded = websocket.StatusCode(4401)
	liveCloseHeartbeat    = websocket.StatusCode(4408)
)

const (
	liveMaxConns      = 32
	liveMaxPerSession = 8
	liveReadLimit     = 4096
	liveWriteTimeout  = 5 * time.Second
	liveHeartbeat     = 25 * time.Second
	livePingTimeout   = 10 * time.Second
	liveAlertsSafety  = 60 * time.Second
)

func topicIndex(name string) (int, bool) {
	for i, n := range topicNames {
		if n == name {
			return i, true
		}
	}
	return 0, false
}

type liveEnvelope struct {
	T    string    `json:"t"`
	At   time.Time `json:"at"`
	Data any       `json:"data,omitempty"`
}

func marshalEnvelope(t string, at time.Time, data any) []byte {
	b, err := json.Marshal(liveEnvelope{T: t, At: at.UTC(), Data: data})
	if err != nil {
		b, _ = json.Marshal(liveEnvelope{T: "error", At: at.UTC(), Data: map[string]string{"code": "internal", "message": err.Error()}})
	}
	return b
}

// liveClient is one accepted socket.
type liveClient struct {
	tok    string
	conn   *websocket.Conn
	topics atomic.Uint32 // bitset of subscribed topics
	opened time.Time

	mu      sync.Mutex
	pending [nSlots][]byte
	notify  chan struct{} // cap 1
	done    chan struct{} // closed when the reader (handler) exits

	closeOnce sync.Once
}

// queue stores frame b in slot i (replacing an unsent one) and wakes the
// writer. Never blocks.
func (c *liveClient) queue(i int, b []byte) {
	c.mu.Lock()
	c.pending[i] = b
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// take swaps out the pending frames.
func (c *liveClient) take() [nSlots][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending
	c.pending = [nSlots][]byte{}
	return p
}

// closeAsync closes the socket with code from a new goroutine (the close
// handshake can take seconds; callers may hold locks).
func (c *liveClient) closeAsync(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		go func() { _ = c.conn.Close(code, reason) }()
	})
}

// liveHub tracks the sockets and the per-topic subscriber counts.
type liveHub struct {
	mu      sync.Mutex
	clients map[*liveClient]struct{}
	perTok  map[string]int
	total   int // accepted + reserved slots

	fastSubs  atomic.Int32 // clients subscribed to at least one fast topic
	topicSubs [nTopics]atomic.Int32
	onFast    func() // called on the 0 -> 1 transition of fastSubs
	// onFirstSub is called when a topic gets its first subscriber.
	onFirstSub func(topic int)

	// snapshot builds a topic's current payload (no Clash call).
	snapshot func(topic int) any
	now      func() time.Time

	maxConns, maxPerSession             int
	writeTimeout, heartbeat, pingTimout time.Duration
	alertsSafety                        time.Duration
	closed                              bool
}

func newLiveHub() *liveHub {
	return &liveHub{
		clients: map[*liveClient]struct{}{}, perTok: map[string]int{},
		now: time.Now, maxConns: liveMaxConns, maxPerSession: liveMaxPerSession,
		writeTimeout: liveWriteTimeout, heartbeat: liveHeartbeat, pingTimout: livePingTimeout,
		alertsSafety: liveAlertsSafety,
	}
}

// subscribed reports whether anyone watches topic.
func (h *liveHub) subscribed(topic int) bool { return h.topicSubs[topic].Load() > 0 }

// fast reports whether anyone watches a fast topic.
func (h *liveHub) fast() bool { return h.fastSubs.Load() > 0 }

// reserve takes a connection slot for tok (false when over a limit).
func (h *liveHub) reserve(tok string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.total >= h.maxConns || h.perTok[tok] >= h.maxPerSession {
		return false
	}
	h.total++
	h.perTok[tok]++
	return true
}

// release gives back a reserved slot.
func (h *liveHub) release(tok string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.total--
	if h.perTok[tok]--; h.perTok[tok] <= 0 {
		delete(h.perTok, tok)
	}
}

func (h *liveHub) add(c *liveClient) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.clients[c] = struct{}{}
	return true
}

// remove unregisters c and drops its subscriptions from the counters.
func (h *liveHub) remove(c *liveClient) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	h.setTopics(c, 0)
}

// setTopics replaces c's subscription bitset and updates the counters.
// It returns the newly added topics.
func (h *liveHub) setTopics(c *liveClient, next uint32) (added uint32) {
	prev := c.topics.Swap(next)
	for i := range nTopics {
		bit := uint32(1) << i
		switch {
		case prev&bit == 0 && next&bit != 0:
			if h.topicSubs[i].Add(1) == 1 && h.onFirstSub != nil {
				h.onFirstSub(i)
			}
		case prev&bit != 0 && next&bit == 0:
			h.topicSubs[i].Add(-1)
		}
	}
	wasFast, isFast := prev&fastTopicMask != 0, next&fastTopicMask != 0
	switch {
	case !wasFast && isFast:
		if h.fastSubs.Add(1) == 1 && h.onFast != nil {
			h.onFast()
		}
	case wasFast && !isFast:
		h.fastSubs.Add(-1)
	}
	return next &^ prev
}

// publish sends topic's current payload to its subscribers. build runs only
// when someone is subscribed, once per publish. Never blocks on a socket.
func (h *liveHub) publish(topic int, build func() any) {
	if !h.subscribed(topic) {
		return
	}
	b := marshalEnvelope(topicNames[topic], h.now(), build())
	bit := uint32(1) << topic
	h.mu.Lock()
	targets := make([]*liveClient, 0, len(h.clients))
	for c := range h.clients {
		if c.topics.Load()&bit != 0 {
			targets = append(targets, c)
		}
	}
	h.mu.Unlock()
	for _, c := range targets {
		c.queue(topic, b)
	}
}

// closeWhere closes every socket matching pred (asynchronously).
func (h *liveHub) closeWhere(pred func(*liveClient) bool, code websocket.StatusCode, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if pred(c) {
			c.closeAsync(code, reason)
		}
	}
}

func (h *liveHub) closeSession(tok string, code websocket.StatusCode) {
	h.closeWhere(func(c *liveClient) bool { return c.tok == tok }, code, "session ended")
}

func (h *liveHub) closeOthers(keep string, code websocket.StatusCode) {
	h.closeWhere(func(c *liveClient) bool { return c.tok != keep }, code, "session ended")
}

// closeAll closes every socket and refuses new ones.
func (h *liveHub) closeAll(code websocket.StatusCode) {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.closeWhere(func(*liveClient) bool { return true }, code, "server shutting down")
}

// count returns the number of registered sockets.
func (h *liveHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// ---------------------------------------------------------------------------
// handler
// ---------------------------------------------------------------------------

type liveRequest struct {
	Op     string   `json:"op"`
	Topics []string `json:"topics"`
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	if !headerHasToken(r.Header, "Upgrade", "websocket") {
		writeError(w, http.StatusUpgradeRequired, "需要 WebSocket")
		return
	}
	if msg := checkOrigin(r, true); msg != "" {
		writeError(w, http.StatusForbidden, msg)
		return
	}
	tok, ok := s.validSession(r)
	if !ok { // requireAuth ran; the session could have ended in between
		writeError(w, http.StatusUnauthorized, "未登录")
		return
	}
	h := s.live
	if !h.reserve(tok) {
		writeError(w, http.StatusTooManyRequests, "实时连接过多")
		return
	}
	defer h.release(tok)
	// Origin was checked above against Host / X-Forwarded-Host; the
	// library's own check only knows r.Host and breaks behind a proxy.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept wrote the error response
	}
	conn.SetReadLimit(liveReadLimit)
	c := &liveClient{tok: tok, conn: conn, opened: time.Now(), notify: make(chan struct{}, 1), done: make(chan struct{})}
	if !h.add(c) {
		_ = conn.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	s.log.Debug("live: open", "clients", h.count())
	defer func() {
		h.remove(c)
		close(c.done)
		// Free the socket unless a close (with its code) is under way.
		c.closeOnce.Do(func() { _ = conn.CloseNow() })
		s.log.Debug("live: close", "dur", time.Since(c.opened).Round(time.Second))
	}()

	// The request context is not used after the hijack (see Accept); the
	// reader unblocks when the socket closes.
	ctx := context.Background()
	hello := marshalEnvelope("hello", h.now(), map[string]any{
		"v": liveProtocolVersion, "topics": topicNames[:],
		"heartbeatSec":    int(h.heartbeat / time.Second),
		"fastIntervalSec": max(1, int(s.activityFastEvery.Round(time.Second)/time.Second)),
		"slowIntervalSec": max(1, int(s.activityEvery.Round(time.Second)/time.Second)),
	})
	wctx, cancel := context.WithTimeout(ctx, h.writeTimeout)
	err = conn.Write(wctx, websocket.MessageText, hello)
	cancel()
	if err != nil {
		_ = conn.CloseNow()
		return
	}
	go s.liveWriter(c)
	s.liveReader(ctx, c)
}

// liveReader handles client messages until the socket ends.
func (s *Server) liveReader(ctx context.Context, c *liveClient) {
	h := s.live
	for {
		typ, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		var req liveRequest
		if typ != websocket.MessageText || json.Unmarshal(data, &req) != nil {
			c.closeAsync(websocket.StatusPolicyViolation, "bad message")
			return
		}
		switch req.Op {
		case "ping":
			c.queue(slotPong, marshalEnvelope("pong", h.now(), nil))
			continue
		case "sub", "unsub":
		default:
			c.closeAsync(websocket.StatusPolicyViolation, "unknown op")
			return
		}
		var mask uint32
		var unknown []string
		for _, t := range req.Topics {
			if i, ok := topicIndex(t); ok {
				mask |= 1 << i
			} else {
				unknown = append(unknown, t)
			}
		}
		if len(unknown) > 0 {
			c.queue(slotError, marshalEnvelope("error", h.now(), map[string]string{
				"code": "unknown_topic", "message": "未知的主题：" + strings.Join(unknown, ", "), "topic": unknown[0]}))
		}
		cur := c.topics.Load()
		if req.Op == "unsub" {
			h.setTopics(c, cur&^mask)
			continue
		}
		added := h.setTopics(c, cur|mask)
		// Snapshot on subscribe: the current state, built from memory.
		for i := range nTopics {
			if added&(1<<i) != 0 && h.snapshot != nil {
				c.queue(i, marshalEnvelope(topicNames[i], h.now(), h.snapshot(i)))
			}
		}
	}
}

// liveWriter drains c's pending frames and runs the heartbeat.
func (s *Server) liveWriter(c *liveClient) {
	h := s.live
	hb := time.NewTicker(h.heartbeat)
	defer hb.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-hb.C:
			ctx, cancel := context.WithTimeout(context.Background(), h.pingTimout)
			err := c.conn.Ping(ctx)
			cancel()
			if err != nil {
				c.closeAsync(liveCloseHeartbeat, "heartbeat timeout")
				return
			}
			vctx, vcancel := context.WithTimeout(context.Background(), 5*time.Second)
			ok := s.sessionTokValid(vctx, c.tok)
			vcancel()
			if !ok {
				c.closeAsync(liveCloseSessionEnded, "session ended")
				return
			}
		case <-c.notify:
			frames := c.take()
			for _, b := range frames {
				if b == nil {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), h.writeTimeout)
				err := c.conn.Write(ctx, websocket.MessageText, b)
				cancel()
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						c.closeAsync(websocket.StatusInternalError, "write failed")
					}
					return
				}
			}
		}
	}
}

// headerHasToken reports whether a comma-separated header contains token
// (case-insensitive).
func headerHasToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// liveSnapshot builds topic's current payload for a new subscriber.
func (s *Server) liveSnapshot(topic int) any {
	switch topic {
	case topicDevices:
		return s.deviceActivityPayload()
	case topicGateway:
		return s.traffic.gatewayLive(s.activityIntervalSec())
	case topicNodes:
		return s.traffic.nodesLive(s.activityIntervalSec())
	case topicFailover:
		return s.failoverPayload()
	case topicHost:
		return s.hostStatus(context.Background())
	case topicAlerts:
		return s.alertsPayload(context.Background())
	case topicServers:
		return s.serversPayload(context.Background())
	case topicServerPing:
		return s.pingPayload(context.Background())
	}
	return nil
}

type alertsPayload struct {
	Alerts any `json:"alerts"`
}

func (s *Server) alertsPayload(ctx context.Context) alertsPayload {
	l, err := s.st.ListAlerts(ctx, false)
	if err != nil {
		return alertsPayload{Alerts: []any{}}
	}
	return alertsPayload{Alerts: l}
}

// publishAlertsIfChanged pushes the open alerts when the open set (ids and
// updated_at) differs from the last push. Only reads SQLite when someone
// is subscribed. Callers run concurrently (the safety tick, the poller's
// flush, the resolve handler, quota evaluations): read + compare + publish
// is serialized, so the last frame queued is always from the newest read
// (publish never blocks, so holding the lock across it is cheap).
func (s *Server) publishAlertsIfChanged(ctx context.Context) {
	if !s.live.subscribed(topicAlerts) {
		return
	}
	s.alertsPubMu.Lock()
	defer s.alertsPubMu.Unlock()
	l, err := s.st.ListAlerts(ctx, false)
	if err != nil {
		return
	}
	if s.hookAlertsRead != nil {
		s.hookAlertsRead()
	}
	hs := fnv.New64a()
	for _, a := range l {
		b, _ := json.Marshal([]any{a.ID, a.UpdatedAt, a.Level, a.Message})
		_, _ = hs.Write(b)
	}
	sum := hs.Sum64()
	if s.alertsHash.Swap(sum) == sum {
		return
	}
	s.live.publish(topicAlerts, func() any { return alertsPayload{Alerts: l} })
}

// publishFailoverIfChanged pushes the failover status when it changed.
func (s *Server) publishFailoverIfChanged() {
	if !s.live.subscribed(topicFailover) {
		return
	}
	p := s.failoverPayload()
	b, _ := json.Marshal(p)
	hs := fnv.New64a()
	_, _ = hs.Write(b)
	sum := hs.Sum64()
	if s.failoverHash.Swap(sum) == sum {
		return
	}
	s.live.publish(topicFailover, func() any { return p })
}

// RunLive runs the alerts safety check while anyone watches alerts and, when
// ctx ends, closes every socket with 1001. Start it in its own goroutine.
func (s *Server) RunLive(ctx context.Context) {
	t := time.NewTicker(s.live.alertsSafety)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.CloseLive()
			return
		case <-t.C:
			s.publishAlertsIfChanged(ctx)
			s.publishFailoverIfChanged()
		}
	}
}

// CloseLive closes every live socket (1001) and refuses new ones. main
// registers it with http.Server.RegisterOnShutdown.
func (s *Server) CloseLive() { s.live.closeAll(websocket.StatusGoingAway) }
