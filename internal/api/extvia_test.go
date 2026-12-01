package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
)

// fakeTunnel stands in for the SSH tunnel: every dial (whatever address
// the "server side" was asked for) reaches target; addrs records them.
type fakeTunnel struct {
	mu     sync.Mutex
	target string
	addrs  []string
	via    []int64
	fail   error
	closed atomic.Int32
}

func (f *fakeTunnel) open(_ context.Context, rl model.Relay) (dialFunc, io.Closer, error) {
	f.mu.Lock()
	f.via = append(f.via, rl.ID)
	f.mu.Unlock()
	if f.fail != nil {
		return nil, nil, f.fail
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		f.mu.Lock()
		f.addrs = append(f.addrs, addr)
		f.mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, f.target)
	}, closerFunc(func() error { f.closed.Add(1); return nil }), nil
}

func (f *fakeTunnel) dialed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.addrs...)
}

type closerFunc func() error

func (c closerFunc) Close() error { return c() }

func mkViaServer(t *testing.T, e *testEnv, name, host string, creds bool, exitOnly bool) model.Relay {
	t.Helper()
	r := model.Relay{Name: name, Host: host, SSHPort: 22, SSHUser: "root", AuthType: model.RelayAuthPassword,
		HostKeyFingerprint: "SHA256:x", ListenPort: 34127, Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true}
	if creds {
		r.Credentials = []byte{1, 2, 3}
	}
	if exitOnly {
		r.ListenPort = 0
		r.Inbounds = []model.InboundSpec{{Key: "ss2022", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 30000}}
	}
	saved, err := e.st.CreateRelay(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// Paste import: 下载订阅经由 changes only the download; 节点经由中转机
// (relayId) stays a separate choice. Without credentials or with a broken
// tunnel there is a clear error and no direct download.
func TestImportFetchViaServer(t *testing.T) {
	e := newAuthedEnv(t)
	var hits atomic.Int32
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, testVless+"\n")
	}))
	defer sub.Close()
	ft := &fakeTunnel{target: strings.TrimPrefix(sub.URL, "http://")}
	e.srv.serverTunnel = ft.open
	srv := mkViaServer(t, e, "东京", "203.0.113.21", true, false)
	bare := mkViaServer(t, e, "大阪", "203.0.113.22", false, false)

	// the name is resolved by the server side: the tunnel is asked for it
	subURL := "http://sub.example.invalid/s?token=x"
	var pr struct {
		Nodes []model.Node `json:"nodes"`
	}
	e.mustStatus(e.do("POST", "/api/nodes/parse", map[string]any{"url": subURL, "fetchServerId": srv.ID}), 200).json(t, &pr)
	if len(pr.Nodes) != 1 {
		t.Fatalf("parse %s", mustJSON(pr))
	}
	if d := ft.dialed(); len(d) != 1 || d[0] != "sub.example.invalid:80" || ft.closed.Load() != 1 {
		t.Fatalf("dials %v closed %d", d, ft.closed.Load())
	}
	// downloaded via the server, nodes connect directly
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]any{"url": subURL, "fetchServerId": srv.ID}), 200).json(t, &pr)
	if len(pr.Nodes) != 1 || pr.Nodes[0].RelayID != nil {
		t.Fatalf("import %s", mustJSON(pr))
	}
	// downloaded directly, nodes via the relay
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]any{"url": sub.URL, "relayId": srv.ID}), 200).json(t, &pr)
	if len(pr.Nodes) != 1 || pr.Nodes[0].RelayID == nil || *pr.Nodes[0].RelayID != srv.ID || len(ft.dialed()) != 2 {
		t.Fatalf("import via relay %s dials %v", mustJSON(pr), ft.dialed())
	}

	before := hits.Load()
	r := e.do("POST", "/api/nodes/import", map[string]any{"url": sub.URL, "fetchServerId": bare.ID})
	if r.status != 400 || !strings.Contains(string(r.body), "没有保存 SSH 凭据") {
		t.Fatalf("no creds: %d %s", r.status, r.body)
	}
	if r := e.do("POST", "/api/nodes/parse", map[string]any{"url": sub.URL, "fetchServerId": 999}); r.status != 400 || !strings.Contains(string(r.body), "不存在") {
		t.Fatalf("missing server: %d %s", r.status, r.body)
	}
	ft.fail = errors.New("登录失败：用户名或密码/私钥不正确")
	r = e.do("POST", "/api/nodes/import", map[string]any{"url": sub.URL, "fetchServerId": srv.ID})
	if r.status != 502 || !strings.Contains(string(r.body), "经服务器 东京 下载失败：登录失败") {
		t.Fatalf("ssh failure: %d %s", r.status, r.body)
	}
	if hits.Load() != before {
		t.Fatal("fell back to a direct download")
	}
}

// 外部订阅: both choices are stored, refresh downloads through the
// server, nodes take the relay (also when it changes), bad choices are
// refused and a referenced server cannot be deleted.
func TestExternalSubFetchAndNodesRelay(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "proxies:\n  - {name: \"HK 01\", type: ss, server: hk.example.net, port: 8388, cipher: aes-256-gcm, password: \"p1\"}\n")
	}))
	defer sub.Close()
	ft := &fakeTunnel{target: strings.TrimPrefix(sub.URL, "http://")}
	e.srv.serverTunnel = ft.open
	srv := mkViaServer(t, e, "东京", "203.0.113.31", true, false)
	bare := mkViaServer(t, e, "大阪", "203.0.113.32", false, false)
	exit := mkViaServer(t, e, "出口", "203.0.113.33", true, true)

	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"fetchServerId": bare.ID}, "没有保存 SSH 凭据"},
		{map[string]any{"fetchServerId": 999}, "不存在"},
		{map[string]any{"nodesRelayId": exit.ID}, "没有开启「中转」功能"},
		{map[string]any{"nodesRelayId": "x"}, "nodesRelayId"},
	} {
		c.body["name"], c.body["url"] = "坏", "http://sub.example.invalid/a"
		if r := e.do("POST", "/api/external-subs", c.body); r.status != 400 || !strings.Contains(string(r.body), c.want) {
			t.Fatalf("%v: %d %s", c.body, r.status, r.body)
		}
	}

	var created struct {
		Subscription model.ExternalSub      `json:"subscription"`
		Result       model.ExtRefreshResult `json:"result"`
		Error        string                 `json:"error"`
	}
	e.mustStatus(e.do("POST", "/api/external-subs", map[string]any{"name": "机场", "url": "http://sub.example.invalid/a",
		"fetchServerId": srv.ID, "nodesRelayId": srv.ID}), 201).json(t, &created)
	es := created.Subscription
	if created.Error != "" || created.Result.Added != 1 || es.FetchServerID == nil || *es.FetchServerID != srv.ID || es.NodesRelayID == nil {
		t.Fatalf("%+v", created)
	}
	if d := ft.dialed(); len(d) != 1 || d[0] != "sub.example.invalid:80" {
		t.Fatalf("dials %v", d)
	}
	extNodes := func() []model.Node {
		nodes, _ := e.st.ListNodes(ctx)
		var out []model.Node
		for _, n := range nodes {
			if n.ExtSubID != nil {
				out = append(out, n)
			}
		}
		return out
	}
	if n := extNodes(); len(n) != 1 || n[0].RelayID == nil || *n[0].RelayID != srv.ID {
		t.Fatalf("nodes %+v", n)
	}

	// deleting / un-relaying the server is refused while referenced
	if r := e.do("DELETE", fmt.Sprintf("/api/servers/%d?detach=1", srv.ID), nil); r.status != 409 || !strings.Contains(string(r.body), "外部订阅 机场 的下载订阅经由和节点经由中转机") {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}

	// absent keeps, null clears (nodes follow)
	var upd struct {
		Subscription model.ExternalSub `json:"subscription"`
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/external-subs/%d", es.ID), map[string]any{"intervalMin": 60}), 200).json(t, &upd)
	if upd.Subscription.FetchServerID == nil || upd.Subscription.NodesRelayID == nil {
		t.Fatalf("absent did not keep: %+v", upd.Subscription)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/external-subs/%d", es.ID), map[string]any{"nodesRelayId": nil}), 200).json(t, &upd)
	if upd.Subscription.NodesRelayID != nil || upd.Subscription.FetchServerID == nil {
		t.Fatalf("null did not clear: %+v", upd.Subscription)
	}
	if n := extNodes(); len(n) != 1 || n[0].RelayID != nil {
		t.Fatalf("nodes still via relay: %+v", n)
	}

	// a failing tunnel fails the refresh with the server named
	ft.fail = errors.New("连接超时")
	var rr struct {
		Error string `json:"error"`
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/external-subs/%d/refresh", es.ID), nil), 200).json(t, &rr)
	if !strings.Contains(rr.Error, "经服务器 东京 下载失败：连接超时") {
		t.Fatalf("refresh error %q", rr.Error)
	}

	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/external-subs/%d", es.ID), map[string]any{"fetchServerId": 0}), 200)
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/servers/%d", srv.ID), nil), 200)
}

// Rule providers through a server: resolved here, private / loopback
// destinations refused, the checked IP is what the server dials.
func TestPublicOnlyDial(t *testing.T) {
	old := lookupNetIP
	defer func() { lookupNetIP = old }()
	lookupNetIP = func(_ context.Context, _ dialFunc, host string) ([]netip.Addr, error) {
		switch host {
		case "lan.example":
			return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("192.168.1.10")}, nil
		case "cgnat.example":
			return []netip.Addr{netip.MustParseAddr("100.64.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}, nil
	}
	var got []string
	dial := func(_ context.Context, _, addr string) (net.Conn, error) {
		got = append(got, addr)
		return nil, errors.New("stop")
	}
	var blocked atomic.Bool
	d := publicOnlyDial(dial, &blocked)
	if _, err := d(context.Background(), "tcp", "rules.example:443"); err == nil || blocked.Load() || len(got) != 1 || got[0] != "8.8.4.4:443" {
		t.Fatalf("public: %v %v %v", err, blocked.Load(), got)
	}
	for _, h := range []string{"lan.example", "cgnat.example"} {
		blocked.Store(false)
		if _, err := d(context.Background(), "tcp", h+":443"); err == nil || !blocked.Load() || len(got) != 1 {
			t.Fatalf("%s: %v %v %v", h, err, blocked.Load(), got)
		}
	}
	// the whole provider fetch reports the usual message
	u, _ := url.Parse("http://lan.example/r.yaml")
	if _, err := fetchProviderVia(context.Background(), u, "t", fetchVia{dial: dial, server: "东京"}); err == nil || err.Error() != msgProviderHost {
		t.Fatalf("provider err = %v", err)
	}
	for _, a := range []string{"10.0.0.1", "127.0.0.1", "169.254.1.1", "::1", "fd00::1"} {
		if tunnelPublicAddr(netip.MustParseAddr(a)) {
			t.Fatalf("%s allowed", a)
		}
	}
}

// Turning off the relay role is refused while an external subscription
// sends its nodes through the server; downloading through it is fine.
func TestExtSubsUsing(t *testing.T) {
	one, two := int64(1), int64(2)
	subs := []model.ExternalSub{{Name: "A", FetchServerID: &one}, {Name: "B", NodesRelayID: &one}, {Name: "C", FetchServerID: &two, NodesRelayID: &two}}
	if got := strings.Join(extSubsUsing(subs, 1, true, true), "、"); got != "「外部订阅 A 的下载订阅经由」、「外部订阅 B 的节点经由中转机」" {
		t.Fatal(got)
	}
	if got := extSubsUsing(subs, 1, false, true); len(got) != 1 || !strings.Contains(got[0], "B") {
		t.Fatal(got)
	}
	if got := extSubsUsing(subs, 2, true, true); len(got) != 1 || !strings.Contains(got[0], "下载订阅经由和节点经由中转机") {
		t.Fatal(got)
	}
}

// The provider host is looked up through the server first (DNS over TCP to
// a public resolver via the tunnel), the panel's resolver only as fallback.
func TestLookupThroughTunnel(t *testing.T) {
	var mu sync.Mutex // the resolver dials from several goroutines
	var dialed []string
	dial := func(_ context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, network+" "+addr)
		mu.Unlock()
		return nil, errors.New("tunnel down")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// the panel-side fallback may or may not resolve it here: only the
	// order of attempts matters
	_, _ = lookupNetIP(ctx, dial, "rules.example.com")
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) == 0 || dialed[0] != "tcp "+tunnelResolvers[0] {
		t.Fatalf("not tried through the tunnel first: %v", dialed)
	}
}
