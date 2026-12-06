package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/reqlog"
)

// connClash is a Clash API with a settable GET /connections body and a
// DELETE /connections/{id} that records what it was asked to close.
type connClash struct {
	mu      sync.Mutex
	body    string
	status  int // of DELETE (0 = 204)
	deleted []string
	polls   atomic.Int32
}

func (f *connClash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer s3cret" {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/connections":
		f.polls.Add(1)
		_, _ = w.Write([]byte(f.body))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
		f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/connections/"))
		w.WriteHeader(cmpOr(f.status, http.StatusNoContent))
	default:
		http.NotFound(w, r)
	}
}

func cmpOr(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

func (f *connClash) set(conns ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.body = `{"downloadTotal":0,"uploadTotal":0,"connections":[` + strings.Join(conns, ",") + `]}`
}

// sbConn is a connection the way sing-box 1.14.6 prints it (ports as
// strings).
func sbConn(id, typ, src, host, dstIP, port, rule string, chains []string, start time.Time, up, down int64) string {
	b, _ := json.Marshal(map[string]any{
		"id": id, "chains": chains, "upload": up, "download": down, "rule": rule, "rulePayload": "",
		"start": start.Format(time.RFC3339Nano),
		"metadata": map[string]any{"network": "tcp", "type": typ, "sourceIP": src, "sourcePort": "50000",
			"destinationIP": dstIP, "destinationPort": port, "host": host, "dnsMode": "normal", "processPath": ""},
	})
	return string(b)
}

func newConnEnv(t *testing.T) (*testEnv, *connClash) {
	t.Helper()
	fc := &connClash{}
	fc.set()
	cs := httptest.NewServer(fc)
	t.Cleanup(cs.Close)
	e := newEnv(t, "/nonexistent/sing-box", strings.TrimPrefix(cs.URL, "http://"))
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	return e, fc
}

// connClock makes s.now settable.
func connClock(e *testEnv, t0 time.Time) func(time.Duration) {
	var now atomic.Int64
	now.Store(t0.UnixNano())
	e.srv.now = func() time.Time { return time.Unix(0, now.Load()) }
	return func(d time.Duration) { now.Add(int64(d)) }
}

func (e *testEnv) conns(q string) connListPayload {
	e.t.Helper()
	var p connListPayload
	e.mustStatus(e.do("GET", "/api/connections"+q, nil), 200).json(e.t, &p)
	return p
}

func (e *testEnv) closedConns(q string) closedPayload {
	e.t.Helper()
	var p closedPayload
	e.mustStatus(e.do("GET", "/api/connections/closed"+q, nil), 200).json(e.t, &p)
	return p
}

func (e *testEnv) reqLog(q string) reqLogPayload {
	e.t.Helper()
	var p reqLogPayload
	e.mustStatus(e.do("GET", "/api/requests/log"+q, nil), 200).json(e.t, &p)
	return p
}

// relayNode creates a server and a node dialled through it.
func relayNode(t *testing.T, e *testEnv) (relayID, nodeID int64) {
	t.Helper()
	ctx := context.Background()
	rl, err := e.st.CreateRelay(ctx, model.Relay{Name: "香港中转", Host: "203.0.113.7", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", ListenPort: 34127,
		Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ns, err := e.st.CreateNodes(ctx, []model.Node{{Name: "东京", Enabled: true, RelayID: &rl.ID,
		Outbound: []byte(`{"type":"socks","server":"192.0.2.9","server_port":1080}`)}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.bumpCfg()
	return rl.ID, ns[0].ID
}

func TestConnectionsLiveAndClosed(t *testing.T) {
	e, fc := newConnEnv(t)
	dev := e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	relayID, nodeID := relayNode(t, e)
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	step := connClock(e, t0)
	ctx := context.Background()
	node := fmt.Sprintf("node-%d", nodeID)
	ruleA := "network=tcp auth_user=dev-a domain_suffix=example.com port=443 => route(" + node + ")"
	connA := func(up, down int64) string {
		return sbConn("aaaa-1", "mixed/in-proxy", "10.0.0.5", "a.example.com", "", "443", ruleA, []string{node}, t0.Add(-5*time.Second), up, down)
	}
	connB := `{"id":"bbbb-2","chains":["direct"],"upload":10,"download":10,"rule":"auth_user=dev-a => route(direct)","start":"bad",
		"metadata":{"network":"udp","type":"mixed/in-proxy","sourceIP":"::ffff:10.0.0.5","destinationIP":"1.2.3.4","destinationPort":80,"host":""}}`

	// before the first poll
	if p := e.conns(""); p.Available || p.Reason == "" || len(p.Connections) != 0 {
		t.Fatalf("before a poll: %+v", p)
	}

	fc.set(connA(100, 1000), connB)
	e.srv.pollActivity(ctx)
	p := e.conns("")
	if !p.Available || p.Totals.Count != 2 || len(p.Connections) != 2 || p.IntervalSec != 1 || !p.Recording {
		t.Fatalf("first poll: %+v", p)
	}
	for _, c := range p.Connections {
		if c.UpRate != nil || c.DownRate != nil {
			t.Fatalf("a rate on the first poll: %+v", c)
		}
	}

	step(2 * time.Second)
	fc.set(connA(300, 5000), connB)
	e.srv.pollActivity(ctx)
	p = e.conns("")
	if p.Totals.UpRate != 100 || p.Totals.DownRate != 2000 || p.Totals.Down != 5010 {
		t.Fatalf("totals: %+v", p.Totals)
	}
	a, b := p.Connections[0], p.Connections[1]
	if a.ID != "aaaa-1" || b.ID != "bbbb-2" {
		t.Fatalf("not by download speed: %s %s", a.ID, b.ID)
	}
	if a.Device == nil || a.Device.ID != dev.ID || a.Device.Name != "手机" || a.SourceIP != "10.0.0.5" || a.Path != "proxy" ||
		a.Host != "a.example.com" || a.IP != "" || a.Port != 443 || a.Network != "tcp" || a.Rule != ruleA ||
		a.RuleLabel != "网站 example.com · 端口 443" || *a.UpRate != 100 || *a.DownRate != 2000 ||
		!a.Start.Equal(t0.Add(-5*time.Second)) || a.DurationSec != 7 {
		t.Fatalf("A: %+v", a)
	}
	if r := a.Route; r.Kind != "node" || r.Ref != fmt.Sprintf("node:%d", nodeID) || *r.NodeID != nodeID || r.Name != "东京" ||
		r.ViaID == nil || *r.ViaID != relayID || r.ViaName != "香港中转" || r.Text != "东京 经 香港中转" {
		t.Fatalf("A route: %+v", r)
	}
	if b.Route.Kind != "direct" || b.Route.Text != "直连" || b.RuleLabel != "默认出口" || b.IP != "1.2.3.4" || b.Port != 80 ||
		b.Network != "udp" || b.SourceIP != "10.0.0.5" || *b.DownRate != 0 || !b.Start.Equal(t0) {
		t.Fatalf("B: %+v", b)
	}

	// filters, sort, limit
	for q, want := range map[string]string{
		"?device=" + fmt.Sprint(dev.ID): "aaaa-1 bbbb-2", "?device=none": "", "?route=direct": "bbbb-2",
		"?route=node:" + fmt.Sprint(nodeID): "aaaa-1", "?q=A.EXAMPLE": "aaaa-1", "?q=1.2.3": "bbbb-2", "?q=手机": "aaaa-1 bbbb-2",
		"?sort=duration": "aaaa-1 bbbb-2", "?sort=start": "bbbb-2 aaaa-1", "?limit=1": "aaaa-1",
	} {
		var ids []string
		for _, c := range e.conns(q).Connections {
			ids = append(ids, c.ID)
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	if p := e.conns("?limit=1"); !p.Truncated || p.Matched != 2 {
		t.Errorf("limit: %+v", p)
	}
	// more filters and orders: 协议, ascending, a target with its port
	for q, want := range map[string]string{
		"?network=udp": "bbbb-2", "?network=tcp": "aaaa-1", "?sort=down&order=asc": "bbbb-2 aaaa-1",
		"?q=a.example.com:443": "aaaa-1", "?q=1.2.3.4:80": "bbbb-2", "?q=example.com:80": "",
	} {
		var ids []string
		for _, c := range e.conns(q).Connections {
			ids = append(ids, c.ID)
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	// totals, facets and the top device cover every connection, whatever
	// the filters and the limit; the 协议 counts follow device / 线路 / search
	p = e.conns("?route=direct&limit=0")
	if len(p.Connections) != 0 || p.Matched != 1 || p.Totals.TCP != 1 || p.Totals.UDP != 1 {
		t.Fatalf("limit 0: %+v", p)
	}
	if f := p.Facets; len(f.Devices) != 1 || f.Devices[0] != (connFacet{Value: fmt.Sprint(dev.ID), Label: "手机", Count: 2}) ||
		len(f.Routes) != 2 || f.Networks != (connNetworks{UDP: 1}) {
		t.Fatalf("facets: %+v", f)
	}
	if r := p.Facets.Routes; r[0].Label+r[1].Label != "东京 经 香港中转直连" && r[0].Label+r[1].Label != "直连东京 经 香港中转" {
		t.Fatalf("route facets: %+v", r)
	}
	if top := p.Top; top == nil || top.Device == nil || top.Device.Name != "手机" || top.DownRate != 2000 || top.UpRate != 100 || top.Count != 2 {
		t.Fatalf("top: %+v", p.Top)
	}
	for _, q := range []string{"?sort=x", "?device=x", "?limit=-1", "?order=up", "?network=icmp"} {
		e.mustStatus(e.do("GET", "/api/connections"+q, nil), 400)
	}

	// A ends: 已结束 with its last totals
	step(2 * time.Second)
	fc.set(connB)
	e.srv.pollActivity(ctx)
	if p := e.conns(""); len(p.Connections) != 1 {
		t.Fatalf("after A ended: %+v", p)
	}
	cl := e.closedConns("")
	if len(cl.Rows) != 1 || cl.LastSeq != 1 || cl.Count != 1 {
		t.Fatalf("closed: %+v", cl)
	}
	c := cl.Rows[0]
	if c.ID != "aaaa-1" || c.Seq != 1 || c.Up != 300 || c.Down != 5000 || c.UpRate != nil || c.End == nil ||
		!c.End.Equal(t0.Add(4*time.Second)) || c.DurationSec != 9 || c.Route.Text != "东京 经 香港中转" || c.Device.Name != "手机" {
		t.Fatalf("closed row: %+v", c)
	}
	if cl := e.closedConns("?since=1"); len(cl.Rows) != 0 || cl.Reset {
		t.Fatalf("since: %+v", cl)
	}
	if cl := e.closedConns("?since=99"); len(cl.Rows) != 1 || !cl.Reset {
		t.Fatalf("since ahead (a restart): %+v", cl)
	}
	// a page that kept rows of another process starts over, also when its
	// cursor is not ahead
	if cl.Epoch == "" {
		t.Fatal("no epoch")
	}
	if c := e.closedConns("?since=1&epoch=" + cl.Epoch); c.Reset || len(c.Rows) != 0 {
		t.Fatalf("same epoch: %+v", c)
	}
	if c := e.closedConns("?since=1&epoch=0123456789ab"); !c.Reset || len(c.Rows) != 1 {
		t.Fatalf("other epoch: %+v", c)
	}
	if cl := e.closedConns("?route=direct"); len(cl.Rows) != 0 || cl.Count != 1 {
		t.Fatalf("closed filter: %+v", cl)
	}
	// a renamed device shows its new name
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/devices/%d", dev.ID), map[string]any{"name": "新手机", "defaultOutbound": "direct", "username": "dev-a"}), 200)
	e.srv.connNameCache.mu.Lock()
	e.srv.connNameCache.n = nil
	e.srv.connNameCache.mu.Unlock()
	if cl := e.closedConns(""); cl.Rows[0].Device.Name != "新手机" {
		t.Fatalf("renamed: %+v", cl.Rows[0].Device)
	}

	// failed poll: unavailable; what ended meanwhile ends when last seen
	at := e.srv.now()
	fc.mu.Lock()
	fc.body = "not json"
	fc.mu.Unlock()
	step(2 * time.Second)
	e.srv.pollActivity(ctx)
	if p := e.conns(""); p.Available || !strings.Contains(p.Reason, "sing-box") || len(p.Connections) != 0 {
		t.Fatalf("failed poll: %+v", p)
	}
	// 断开 while the list cannot be read: sing-box may have restarted (its
	// ids are gone, and it answers 204 for any id)
	if r := e.mustStatus(e.do("DELETE", "/api/connections/bbbb-2", nil), 503); !strings.Contains(string(r.body), "singbox_down") {
		t.Fatalf("close while unreadable: %s", r.body)
	}
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": []string{"bbbb-2"}}), 503)
	step(2 * time.Second)
	fc.set()
	e.srv.pollActivity(ctx)
	cl = e.closedConns("?since=1")
	if len(cl.Rows) != 1 || cl.Rows[0].ID != "bbbb-2" || !cl.Rows[0].End.Equal(at) {
		t.Fatalf("ended across a failed poll: %+v", cl)
	}

	e.mustStatus(e.do("DELETE", "/api/connections/closed", nil), 200)
	if cl := e.closedConns(""); len(cl.Rows) != 0 || cl.LastSeq != 2 {
		t.Fatalf("cleared: %+v", cl)
	}
}

func TestConnectionsUnavailable(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.pollActivity(context.Background())
	if p := e.conns(""); p.Available || !strings.Contains(p.Reason, "读不到") {
		t.Fatalf("no clash api: %+v", p)
	}
	e.srv.clash = ""
	e.srv.pollActivity(context.Background())
	if p := e.conns(""); p.Available || p.Reason != "sing-box 没有运行" {
		t.Fatalf("no sing-box: %+v", p)
	}
	e.mustStatus(e.do("DELETE", "/api/connections/abc", nil), 503)
}

func TestConnectionsGatewayAttribution(t *testing.T) {
	e, fc := newConnEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	e.srv.gw.set(true, "", []string{"10.10.10.0/24"})
	dev := e.mkDevice(map[string]any{"name": "电视", "access": "gateway", "sourceIps": []string{"10.10.10.50"}})
	now := time.Now()
	fc.set(
		sbConn("g-1", "tun/in-tun", "10.10.10.50", "tv.example.com", "93.184.216.34", "443", "inbound=in-tun source_ip_cidr=10.10.10.50/32 && rule_set=user-x => route(direct)", []string{"direct"}, now, 1, 2),
		sbConn("g-2", "tun/in-tun", "10.10.10.77", "", "93.184.216.34", "443", "inbound=in-tun source_ip_cidr=10.10.10.0/24 => reject", nil, now, 0, 0),
	)
	e.srv.pollActivity(context.Background())
	p := e.conns("?sort=start")
	by := map[string]connRow{}
	for _, c := range p.Connections {
		by[c.ID] = c
	}
	if c := by["g-1"]; c.Device == nil || c.Device.ID != dev.ID || c.Path != "gateway" || c.SourceIP != "10.10.10.50" || c.Route.Kind != "direct" {
		t.Fatalf("captured device: %+v", c)
	}
	if c := by["g-2"]; c.Device != nil || c.SourceIP != "10.10.10.77" || c.Route.Kind != "block" || c.Route.Text != "拦截" || c.RuleLabel != "默认出口" {
		t.Fatalf("LAN client: %+v", c)
	}
	if p := e.conns("?device=none"); len(p.Connections) != 1 || p.Connections[0].ID != "g-2" {
		t.Fatalf("no device: %+v", p.Connections)
	}
}

func TestConnectionsClose(t *testing.T) {
	e, fc := newConnEnv(t)
	now := time.Now()
	fc.set(sbConn("c-1", "mixed/in-proxy", "10.0.0.5", "a.example.com", "", "443", "auth_user=x => route(direct)", nil, now, 1, 1),
		sbConn("c-2", "mixed/in-proxy", "10.0.0.5", "b.example.com", "", "443", "auth_user=x => route(direct)", nil, now, 1, 1))
	e.srv.pollActivity(context.Background())

	e.mustStatus(e.do("DELETE", "/api/connections/c-1", nil), 200)
	e.mustStatus(e.do("DELETE", "/api/connections/gone-9", nil), 404)
	e.mustStatus(e.do("DELETE", "/api/connections/a%20b", nil), 400)
	fc.mu.Lock()
	fc.status = 500
	fc.mu.Unlock()
	if r := e.mustStatus(e.do("DELETE", "/api/connections/c-2", nil), 502); !strings.Contains(string(r.body), "close_failed") {
		t.Fatalf("clash error: %s", r.body)
	}
	fc.mu.Lock()
	fc.status = 0
	fc.mu.Unlock()

	var out struct {
		Closed  int      `json:"closed"`
		Failed  int      `json:"failed"`
		Missing []string `json:"missing"`
	}
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": []string{"c-1", "c-2", "c-2", "gone-9"}}), 200).json(t, &out)
	if out.Closed != 2 || out.Failed != 0 || len(out.Missing) != 1 || out.Missing[0] != "gone-9" {
		t.Fatalf("bulk: %+v", out)
	}
	fc.mu.Lock()
	got := strings.Join(fc.deleted, " ")
	fc.mu.Unlock()
	if got != "c-1 c-2 c-1 c-2" {
		t.Fatalf("asked sing-box to close %q", got)
	}
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": []string{}}), 400)
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": []string{"x y"}}), 400)
	many := make([]string, maxCloseIDs+1)
	for i := range many {
		many[i] = fmt.Sprint("id-", i)
	}
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": many}), 400)

	// sing-box went away
	e.srv.clash = "127.0.0.1:1"
	e.mustStatus(e.do("DELETE", "/api/connections/c-1", nil), 502)
	e.mustStatus(e.do("POST", "/api/connections/close", map[string]any{"ids": []string{"c-1"}}), 502)
}

// GET /api/connections polls every connFastEvery while asked, back to the
// normal cadence after the lease; the other page endpoints and ?fast=0 do
// not speed it up.
func TestConnectionsFastCadence(t *testing.T) {
	e, fc := newFastEnv(t)
	e.srv.activityEvery = 300 * time.Millisecond
	e.srv.connFastEvery = 30 * time.Millisecond
	e.srv.connLease = 200 * time.Millisecond
	startPoller(t, e)

	if n := hitsDuring(fc, 650*time.Millisecond); n < 1 || n > 4 {
		t.Fatalf("slow cadence: %d polls in 650 ms", n)
	}
	e.mustStatus(e.do("GET", "/api/connections/closed", nil), 200)
	e.mustStatus(e.do("GET", "/api/requests/log", nil), 200)
	e.mustStatus(e.do("GET", "/api/connections?fast=0", nil), 200)
	if n := hitsDuring(fc, 650*time.Millisecond); n > 4 {
		t.Fatalf("sped up without asking: %d polls in 650 ms", n)
	}
	before := fc.hits.Load()
	var p connListPayload
	e.mustStatus(e.do("GET", "/api/connections", nil), 200).json(t, &p)
	time.Sleep(180 * time.Millisecond)
	if n := fc.hits.Load() - before; n < 4 {
		t.Fatalf("fast cadence: only %d polls in 180 ms", n)
	}
	if p := e.conns("?fast=0"); p.IntervalSec != 1 {
		t.Fatalf("intervalSec %d", p.IntervalSec)
	}
	time.Sleep(250 * time.Millisecond)
	if n := hitsDuring(fc, 600*time.Millisecond); n > 3 {
		t.Fatalf("after the lease: %d polls in 600 ms", n)
	}
	if m := fc.maxIn.Load(); m > 1 {
		t.Fatalf("%d polls ran at once", m)
	}
}

func TestConnTrackerBounded(t *testing.T) {
	tr := newConnTracker()
	now := time.Unix(1000, 0)
	var conns []clashConnection
	for i := range maxClosedConns + 10 {
		conns = append(conns, clashConnection{ID: fmt.Sprint("c-", i), Metadata: clashMetadata{Host: strings.Repeat("h", 400)}, Rule: strings.Repeat("r", 1000),
			Chains: []string{"a", "b", "c", "d", "e", strings.Repeat("x", 100)}})
	}
	conns = append(conns, clashConnection{ID: "bad id"}, clashConnection{ID: ""})
	tr.record(now, conns, nil, nil, true)
	if len(tr.live) != maxClosedConns+10 {
		t.Fatal(len(tr.live))
	}
	for _, e := range tr.live {
		if len(e.host) > maxConnHost || len(e.rule) > maxConnRule || len(e.chains) > maxConnChains {
			t.Fatalf("not cut: %d %d %d", len(e.host), len(e.rule), len(e.chains))
		}
		break
	}
	tr.record(now.Add(time.Second), nil, nil, nil, true)
	if tr.closed.len() != maxClosedConns || tr.closedSeq != maxClosedConns+10 || tr.closed.at(0).seq != 11 || len(tr.live) != 0 {
		t.Fatalf("closed ring: %d seq %d first %d", tr.closed.len(), tr.closedSeq, tr.closed.at(0).seq)
	}
	// an hour later the old rows go
	tr.record(now.Add(closedKept+2*time.Minute), nil, nil, nil, true)
	if tr.closed.len() != 0 {
		t.Fatalf("kept %d rows older than an hour", tr.closed.len())
	}

	// not recording: nothing is kept of what ended
	tr.record(now, conns[:5], nil, nil, false)
	tr.record(now.Add(time.Second), nil, nil, nil, false)
	if tr.closed.len() != 0 || len(tr.live) != 0 {
		t.Fatalf("recorded while off: %d", tr.closed.len())
	}

	// live connections over the cap
	many := make([]clashConnection, maxLiveConns+5)
	for i := range many {
		many[i].ID = fmt.Sprint("m-", i)
	}
	tr.record(now, many, nil, nil, false)
	if len(tr.live) != maxLiveConns || !tr.truncated {
		t.Fatalf("live: %d %v", len(tr.live), tr.truncated)
	}

	for i := range maxLogRows + 10 {
		tr.addLog(logEntry{host: fmt.Sprint(i)})
	}
	if tr.log.len() != maxLogRows || tr.log.at(0).seq != 11 || tr.log.at(maxLogRows-1).seq != maxLogRows+10 {
		t.Fatalf("log ring: %d %d", tr.log.len(), tr.log.at(0).seq)
	}
}

func TestConnRouteAndRuleLabel(t *testing.T) {
	n := &connNames{devices: map[int64]string{1: "手机"}, nodes: map[int64]connNode{3: {name: "东京", relay: 2}, 4: {name: "直连东京"}, 5: {name: "x", relay: 9}},
		relays: map[int64]string{2: "香港"}}
	for tag, want := range map[string]string{
		"node-3": "node node:3 东京 经 香港", "node-4": "node node:4 直连东京", "node-5": "node node:5 x 经 #9",
		"node-8": "node node:8 已删除的节点 #8", "relay-2": "relay relay:2 香港", "relay-7": "relay relay:7 已删除的服务器 #7",
		"direct": "direct direct 直连", "block": "block block 拦截", "fo-abcdef": "other other 备用节点组", "": "other other 未知",
	} {
		r := n.route(tag, nil)
		if got := r.Kind + " " + r.Ref + " " + r.Text; got != want {
			t.Errorf("%q: %q, want %q", tag, got, want)
		}
	}
	if d := n.device(1, "old"); d == nil || d.Name != "手机" {
		t.Errorf("device: %+v", d)
	}
	if d := n.device(7, "gone"); d == nil || d.Name != "gone" {
		t.Errorf("deleted device keeps its name: %+v", d)
	}
	if n.device(0, "") != nil {
		t.Error("no device")
	}
	st := model.Settings{}
	for rule, want := range map[string]string{
		"":                                  "",
		"final":                             "默认出口",
		"auth_user=dev-01 => route(direct)": "默认出口",
		"inbound=in-tun source_ip_cidr=10.10.10.98/32 => route(node-3)":                                "默认出口",
		"network=tcp auth_user=dev-01 domain_suffix=example.com port=443 => route(node-3)":             "网站 example.com · 端口 443",
		"inbound=in-tun source_ip_cidr=10.0.0.1/32 && rule_set=[geosite-cn geoip-cn] => route(direct)": "geosite:cn · geoip:cn",
		"network=udp auth_user=dev-01 => reject":                                                       "UDP",
		"auth_user=dev-01 protocol=quic => reject(drop)":                                               "协议 quic",
		"auth_user=dev-01 ip_cidr=[10.0.0.0/8 192.168.0.0/16] => route(direct)":                        "IP 10.0.0.0/8 192.168.0.0/16",
		"auth_user=dev-01 (a || b) => route(direct)":                                                   "auth_user=dev-01 (a || b)",
	} {
		if got := ruleLabel(rule, st); got != want {
			t.Errorf("%q: %q, want %q", rule, got, want)
		}
	}
}

func (e *testEnv) streamReading() bool {
	e.srv.reqs.mu.Lock()
	defer e.srv.reqs.mu.Unlock()
	return e.srv.reqs.connected
}

func (e *testEnv) waitReading(want bool) {
	e.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if e.streamReading() == want {
			return
		}
	}
	e.t.Fatalf("reading never became %v", want)
}

func (e *testEnv) waitLog(what string, ok func(reqLogPayload) bool) reqLogPayload {
	e.t.Helper()
	var p reqLogPayload
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if p = e.reqLog(""); ok(p) {
			return p
		}
	}
	e.t.Fatalf("%s: %+v", what, p)
	return p
}

func TestRequestLogRing(t *testing.T) {
	addr, lines := logStream(t)
	e := newEnv(t, "/nonexistent/sing-box", addr)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	e.srv.connWantEvery = 20 * time.Millisecond
	dev := e.mkDevice(map[string]any{"name": "电脑", "defaultOutbound": "direct", "username": "dev-a"})
	_, nodeID := relayNode(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.RunRequestLog(ctx) }()
	defer func() { cancel(); <-done }()

	// background recording is on by default: the log is read although
	// 待处理请求 is off
	e.waitReading(true)
	n := 0
	visit := func(user, host, rule, action string, more ...string) {
		n++
		lines <- fmt.Sprintf("[%d 0ms] inbound/mixed[in-proxy]: inbound connection from 10.0.0.5:49741", n)
		lines <- fmt.Sprintf("[%d 0ms] inbound/mixed[in-proxy]: [%s] inbound connection to %s:443", n, user, host)
		lines <- fmt.Sprintf("[%d 1ms] router: match[3] auth_user=%s%s => %s", n, user, rule, action)
		for _, m := range more {
			lines <- fmt.Sprintf("[%d 2ms] %s", n, m)
		}
	}
	visit("dev-a", "www.example.com", " domain_suffix=example.com", fmt.Sprintf("route(node-%d)", nodeID))
	visit("dev-a", "x.doubleclick.net", " rule_set=user-builtin-ads", "reject")
	visit("dev-a", "down.example.org", " domain_suffix=example.org", "route(direct)",
		"connection: open connection to down.example.org:443 using outbound/direct[direct]: dial tcp: connection refused")
	n++
	lines <- fmt.Sprintf("[%d 0ms] inbound/tun[in-tun]: inbound connection from 10.10.10.98:50000", n)
	lines <- fmt.Sprintf("[%d 0ms] inbound/tun[in-tun]: inbound connection to 93.184.216.34:443", n)
	lines <- fmt.Sprintf("[%d 2ms] router: match[9] inbound=in-tun source_ip_cidr=10.10.10.0/24 => route(direct)", n)

	p := e.waitLog("rows", func(p reqLogPayload) bool { return len(p.Rows) >= 5 })
	if len(p.Rows) != 5 || p.LastSeq != 5 || !p.Recording || !p.Reading {
		t.Fatalf("log: %+v", p)
	}
	var got []string
	for _, r := range p.Rows {
		dn := "-"
		if r.Device != nil {
			dn = r.Device.Name
		}
		got = append(got, fmt.Sprintf("%d %s %s %s:%d %s %s %s", r.Seq, dn, r.SourceIP, cmpS(r.Host, r.IP), r.Port, r.Result, r.Route.Text, r.Error))
	}
	want := []string{
		"5 - 10.10.10.98 93.184.216.34:443 direct 直连 ",
		"4 电脑 10.0.0.5 down.example.org:443 failed 直连 对方拒绝连接",
		"3 电脑 10.0.0.5 down.example.org:443 direct 直连 ",
		"2 电脑 10.0.0.5 x.doubleclick.net:443 block 拦截 ",
		"1 电脑 10.0.0.5 www.example.com:443 proxy 东京 经 香港中转 ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if r := p.Rows[1]; r.ErrorDetail == "" || r.Device.ID != dev.ID || r.RuleLabel != "网站 example.org" || r.Network != "tcp" {
		t.Fatalf("failed row: %+v", r)
	}
	for q, wantSeqs := range map[string]string{
		"?since=3": "5 4", "?result=failed": "4", "?result=proxy": "1", "?device=none": "5",
		"?device=" + fmt.Sprint(dev.ID): "4 3 2 1", "?q=doubleclick": "2", "?q=电脑&limit=2": "4 3",
		"?route=direct": "5 4 3", "?route=block": "2",
	} {
		var seqs []string
		for _, r := range e.reqLog(q).Rows {
			seqs = append(seqs, fmt.Sprint(r.Seq))
		}
		if g := strings.Join(seqs, " "); g != wantSeqs {
			t.Errorf("%s: %q, want %q", q, g, wantSeqs)
		}
	}
	if p := e.reqLog("?since=99"); !p.Reset || len(p.Rows) != 5 {
		t.Fatalf("since ahead: %+v", p)
	}
	e.mustStatus(e.do("GET", "/api/requests/log?result=x", nil), 400)

	// 待处理请求 is unchanged: off, so nothing listed and not "reading"
	if l := e.requests(); l.Reading || len(l.Sites) != 0 {
		t.Fatalf("待处理请求 while off: %+v", l)
	}
	// on, both read from the one stream
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": true, "deviceIds": []int64{dev.ID}}), 200)
	e.waitRequests("reading", func(l requestList) bool { return l.Reading })
	visit("dev-a", "new.example.net", "", "route(direct)")
	e.waitRequests("unmatched", func(l requestList) bool { return strings.Contains(sites(l), "unmatched example.net") })
	e.waitLog("unmatched in the log", func(p reqLogPayload) bool { return len(p.Rows) > 0 && p.Rows[0].Host == "new.example.net" })
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": false, "deviceIds": []int64{dev.ID}}), 200)

	e.mustStatus(e.do("DELETE", "/api/requests/log", nil), 200)
	if p := e.reqLog(""); len(p.Rows) != 0 || p.LastSeq != 6 || p.Count != 0 {
		t.Fatalf("cleared: %+v", p)
	}

	// background recording off and the page closed: the reader stops and
	// nothing is recorded
	var cs struct {
		Record bool `json:"record"`
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"record": false}), 200).json(t, &cs)
	if cs.Record {
		t.Fatal("record still on")
	}
	e.srv.connPageUntil.Store(0)
	e.waitReading(false)
	e.srv.logRequest(ctx, reqlog.Event{Kind: reqlog.Routed, Host: "late.example.com", Outbound: "direct", Source: netip.MustParseAddr("10.0.0.5")})
	e.srv.conns.mu.Lock()
	kept := e.srv.conns.log.len()
	e.srv.conns.mu.Unlock()
	if kept != 0 {
		t.Fatalf("recorded while off: %d", kept)
	}
	// the page opens: read and recorded again
	e.reqLog("")
	e.waitReading(true)
	visit("dev-a", "open.example.com", "", "route(direct)")
	e.waitLog("page open", func(p reqLogPayload) bool {
		return len(p.Rows) == 1 && p.Rows[0].Host == "open.example.com" && !p.Recording
	})

	// the switch is stored
	if c, err := e.st.GetConnLog(context.Background()); err != nil || c.Record {
		t.Fatalf("stored: %+v %v", c, err)
	}
	e.srv.connLog.mu.Lock()
	e.srv.connLog.loaded = false
	e.srv.connLog.mu.Unlock()
	e.mustStatus(e.do("GET", "/api/connections/settings", nil), 200).json(t, &cs)
	if cs.Record {
		t.Fatal("not read back")
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{}), 400)
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"record": true}), 200)
	if c, _ := e.st.GetConnLog(context.Background()); !c.Record {
		t.Fatal("not turned on")
	}
}

func cmpS(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Readers, the poller, the log and the clearing run at once (go test -race).
func TestConnectionsConcurrent(t *testing.T) {
	e, fc := newConnEnv(t)
	e.srv.activityEvery = 5 * time.Millisecond
	e.srv.connFastEvery = 5 * time.Millisecond
	now := time.Now()
	var stop atomic.Bool
	feeder := make(chan struct{})
	go func() {
		defer close(feeder)
		for i := 0; !stop.Load(); i++ {
			fc.set(sbConn(fmt.Sprint("x-", i%7), "mixed/in-proxy", "10.0.0.5", "a.example.com", "", "443", "auth_user=x => route(direct)", nil, now, int64(i), int64(i)),
				sbConn(fmt.Sprint("y-", i%3), "mixed/in-proxy", "10.0.0.6", "b.example.com", "", "443", "auth_user=x => route(direct)", nil, now, int64(i), int64(i)))
			e.srv.conns.addLog(logEntry{at: time.Now(), host: "c.example.com", result: "direct", tag: "direct"})
			time.Sleep(time.Millisecond)
		}
	}()
	startPoller(t, e)
	var wg sync.WaitGroup
	for _, path := range []string{"/api/connections", "/api/connections/closed", "/api/requests/log?since=3"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				if r := e.do("GET", path, nil); r.status != 200 {
					t.Errorf("%s: %d", path, r.status)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 10 {
			e.do("DELETE", "/api/connections/closed", nil)
			e.do("DELETE", "/api/requests/log", nil)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	wg.Wait()
	stop.Store(true)
	<-feeder
	if cl := e.closedConns(""); cl.LastSeq == 0 {
		t.Fatalf("nothing ended: %+v", cl)
	}
}

// More connections than maxLiveConns: the busiest are tracked, and the ones
// past the cap are not taken for ended (whatever order sing-box lists them).
func TestConnTrackerCapNoFalseClosed(t *testing.T) {
	tr := newConnTracker()
	now := time.Unix(1000, 0)
	many := make([]clashConnection, maxLiveConns+50)
	for i := range many {
		many[i] = clashConnection{ID: fmt.Sprint("m-", i), Download: int64(i)}
	}
	tr.record(now, many, nil, nil, true)
	if len(tr.live) != maxLiveConns || !tr.truncated {
		t.Fatalf("live: %d %v", len(tr.live), tr.truncated)
	}
	if _, ok := tr.live["m-0"]; ok {
		t.Fatal("the quietest is tracked, the busiest left out")
	}
	if _, ok := tr.live[fmt.Sprint("m-", maxLiveConns+49)]; !ok {
		t.Fatal("the busiest is not tracked")
	}
	// another order and other byte counts: the tracked set changes, nothing ends
	slices.Reverse(many)
	for i := range many {
		many[i].Download = int64(i)
	}
	tr.record(now.Add(time.Second), many, nil, nil, true)
	if tr.closed.len() != 0 {
		t.Fatalf("%d connections that are still open went to 已结束", tr.closed.len())
	}
	// the busiest really ends (one past the cap that ends is not seen)
	last := len(many) - 1
	tr.record(now.Add(2*time.Second), many[:last], nil, nil, true)
	if tr.closed.len() != 1 || tr.closed.at(0).id != many[last].ID {
		t.Fatalf("closed: %d", tr.closed.len())
	}
}

// The end of a connection: the poll that missed it while polls are a
// second apart, the middle of the gap at the background cadence, when it
// was last seen after a failed poll.
func TestConnTrackerEndTime(t *testing.T) {
	tr := newConnTracker()
	t0 := time.Unix(1000, 0)
	c := []clashConnection{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	tr.record(t0, c, nil, nil, true)
	tr.record(t0.Add(time.Second), c[1:], nil, nil, true)
	tr.record(t0.Add(11*time.Second), c[2:], nil, nil, true)
	tr.fail("x")
	tr.record(t0.Add(31*time.Second), nil, nil, nil, true)
	var got []string
	for i := range tr.closed.len() {
		x := tr.closed.at(i)
		got = append(got, fmt.Sprintf("%s %v", x.id, x.end.Sub(t0)))
	}
	if g := strings.Join(got, ", "); g != "a 1s, b 6s, c 11s" {
		t.Fatalf("ends: %s", g)
	}
}

// A page that goes away mid-request (its context cancelled) or a store
// error never leaves empty names behind.
func TestConnNamesKeptOnError(t *testing.T) {
	e, _ := newConnEnv(t)
	_, nodeID := relayNode(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := e.srv.connNames(ctx)
	if n.nodes[nodeID].name != "东京" {
		t.Fatalf("cancelled request: %+v", n.nodes)
	}
	// store gone: the names read before stay
	e.srv.bumpCfg()
	_ = e.st.Close()
	if n := e.srv.connNames(context.Background()); n.nodes[nodeID].name != "东京" || n.relays[n.nodes[nodeID].relay] != "香港中转" {
		t.Fatalf("store error: %+v", n.nodes)
	}
	// the background-recording switch: the default, warned about once,
	// read again only after connLogRetry
	e.srv.connLog.mu.Lock()
	e.srv.connLog.loaded, e.srv.connLog.record = false, false
	e.srv.connLog.mu.Unlock()
	for range 3 {
		if !e.srv.connRecording() {
			t.Fatal("not the default (on) while the store fails")
		}
	}
	e.srv.connLog.mu.Lock()
	defer e.srv.connLog.mu.Unlock()
	if !e.srv.connLog.warned || e.srv.connLog.loaded || time.Until(e.srv.connLog.retryAt) < connLogRetry/2 {
		t.Fatalf("switch: warned %v loaded %v retry %v", e.srv.connLog.warned, e.srv.connLog.loaded, e.srv.connLog.retryAt)
	}
}

// 请求日志 attribution: a rule that names nobody goes by the proxy user of
// the inbound line; the client address is used for 旁路由 (tun) requests
// only, never for the proxy port.
func TestRequestLogDevice(t *testing.T) {
	e, _ := newConnEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	pc := e.mkDevice(map[string]any{"name": "电脑", "defaultOutbound": "direct", "username": "pc"})
	tv := e.mkDevice(map[string]any{"name": "电视", "access": "gateway", "sourceIps": []string{"192.168.1.50"}})
	ctx := context.Background()
	src := netip.MustParseAddr("192.168.1.50")
	guard := "inbound=in-proxy domain=localhost domain_suffix=.localhost ip_cidr=[127.0.0.0/8 ::1/128]"
	for i, c := range []struct {
		ev   reqlog.Event
		want int64
	}{
		{reqlog.Event{Kind: reqlog.Blocked, Rule: guard, InboundUser: "pc", Inbound: "mixed", Source: src, Host: "localhost"}, pc.ID},
		{reqlog.Event{Kind: reqlog.Routed, Rule: "auth_user=pc => route(direct)", User: "pc", InboundUser: "pc", Inbound: "mixed", Source: src, Host: "a.example.com"}, pc.ID},
		{reqlog.Event{Kind: reqlog.Blocked, Rule: guard, Inbound: "mixed", Source: src, Host: "localhost"}, 0},
		{reqlog.Event{Kind: reqlog.Routed, Rule: "inbound=in-tun => route(direct)", Inbound: "tun", Source: src, Host: "b.example.com"}, tv.ID},
		{reqlog.Event{Kind: reqlog.Routed, Rule: "inbound=in-tun => route(direct)", Source: src, Host: "c.example.com"}, tv.ID},
	} {
		d, ok := e.srv.logDevice(ctx, c.ev)
		if got := map[bool]int64{true: d.ID}[ok]; got != c.want {
			t.Errorf("%d: device %d, want %d", i, got, c.want)
		}
	}
	if l := ruleLabel(guard+" => reject", model.Settings{}); l != "不让代理用户访问本机" {
		t.Errorf("guard label %q", l)
	}
	if l := ruleLabel("auth_user=pc domain=localhost ip_cidr=127.0.0.0/8 => route(direct)", model.Settings{}); l == "不让代理用户访问本机" {
		t.Error("a device's own rule taken for the guard")
	}
}

// Opening the page while a /logs reader still runs (it has not noticed yet
// that nobody wanted it) does not restart it: no line and no parser state
// is lost.
func TestRequestLogPageOpenKeepsReader(t *testing.T) {
	addr, lines := logStream(t)
	e := newEnv(t, "/nonexistent/sing-box", addr)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	e.srv.connWantEvery = time.Hour // the reader never notices on its own here
	e.mkDevice(map[string]any{"name": "电脑", "defaultOutbound": "direct", "username": "dev-a"})
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"record": false}), 200)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.RunRequestLog(ctx) }()
	defer func() { cancel(); <-done }()

	e.reqLog("") // the page opens: the reader starts
	e.waitReading(true)
	e.srv.connPageUntil.Store(0) // the lease ran out; the reader still runs
	lines <- "[1 0ms] inbound/mixed[in-proxy]: inbound connection from 10.0.0.5:49741"
	lines <- "[1 0ms] inbound/mixed[in-proxy]: [dev-a] inbound connection to keep.example.com:443"
	for end := time.Now().Add(5 * time.Second); len(lines) > 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	time.Sleep(50 * time.Millisecond)
	e.reqLog("") // the page opens again: a new lease
	time.Sleep(100 * time.Millisecond)
	lines <- "[1 1ms] router: match[3] auth_user=dev-a => route(direct)"
	e.waitLog("the routed line with the host read before", func(p reqLogPayload) bool {
		return len(p.Rows) == 1 && p.Rows[0].Host == "keep.example.com" && p.Rows[0].Device != nil
	})
}
