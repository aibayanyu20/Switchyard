package api

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func TestSystemAddresses(t *testing.T) {
	e := newAuthedEnv(t)
	var r struct {
		Addresses []hostAddress `json:"addresses"`
		Hostname  *string       `json:"hostname"`
	}
	e.mustStatus(e.do("GET", "/api/system/addresses", nil), 200).json(t, &r)
	if r.Addresses == nil || r.Hostname == nil {
		t.Fatalf("shape: %s", mustJSON(r))
	}
	seen6 := false
	for _, a := range r.Addresses {
		ip := net.ParseIP(a.IP)
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || a.Interface == "" {
			t.Errorf("bad address %+v", a)
		}
		if (ip.To4() != nil) != (a.Family == "ipv4") {
			t.Errorf("family %+v", a)
		}
		if a.Family == "ipv6" {
			seen6 = true
		} else if seen6 {
			t.Errorf("ipv4 after ipv6: %+v", r.Addresses)
		}
	}
}

func TestSortAddresses(t *testing.T) {
	in := []hostAddress{
		{IP: "2001:db8::1", Family: "ipv6"},
		{IP: "203.0.113.1", Family: "ipv4"},
		{IP: "fd00::1", Family: "ipv6", Private: true},
		{IP: "10.0.0.1", Family: "ipv4", Private: true},
		{IP: "192.168.1.2", Family: "ipv4", Private: true},
	}
	sortAddresses(in)
	var got []string
	for _, a := range in {
		got = append(got, a.IP)
	}
	want := "10.0.0.1 192.168.1.2 203.0.113.1 fd00::1 2001:db8::1"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
}

func TestProxyDialHost(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0": "127.0.0.1", "": "127.0.0.1", "::": "::1", "127.0.0.1": "127.0.0.1",
		"192.168.10.2": "192.168.10.2", "::1": "::1", "[::]": "::1",
	} {
		if got := proxyDialHost(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	u := deviceProxyURL(model.Settings{ProxyListen: "::", ProxyPort: 1080}, model.Device{Username: "vm-1", Password: "a b%c#d"})
	if u.String() != "http://vm-1:a%20b%25c%23d@[::1]:1080" {
		t.Fatalf("proxy url %s", u)
	}
	if p, _ := u.User.Password(); p != "a b%c#d" {
		t.Fatalf("password round trip %q", p)
	}
}

func TestParseTrace(t *testing.T) {
	cases := []struct{ body, ip, loc, colo string }{
		{"fl=1\nh=www.cloudflare.com\nip=203.0.113.7\nts=1\nloc=US\ncolo=LAX\n", "203.0.113.7", "US", "LAX"},
		{"203.0.113.9\n", "203.0.113.9", "", ""},
		{"  2001:db8::7 ", "2001:db8::7", "", ""},
		{"<html>nope</html>", "", "", ""},
		{"ip=garbage\nloc=JP", "", "JP", ""},
	}
	for _, c := range cases {
		ip, loc, colo := parseTrace(c.body)
		if ip != c.ip || loc != c.loc || colo != c.colo {
			t.Errorf("%q: %q %q %q", c.body, ip, loc, colo)
		}
	}
}

func TestParseUserinfo(t *testing.T) {
	var info subscriptionInfo
	parseUserinfo("upload=1; download= 2 ;total=3;  expire=1767225600; junk; x=y", &info)
	if info.Upload != 1 || info.Download != 2 || info.Total != 3 || info.Expire != 1767225600 {
		t.Fatalf("%+v", info)
	}
	info = subscriptionInfo{}
	parseUserinfo("total=1.073741824e+10", &info)
	if info.Total != 10737418240 || info.Upload != 0 || info.Expire != 0 {
		t.Fatalf("%+v", info)
	}
	parseUserinfo("", &info)
	info = subscriptionInfo{}
	parseUserinfo("upload=inf; download=NaN; total=1e30; expire=-Infinity", &info)
	if info != (subscriptionInfo{}) {
		t.Fatalf("non-finite/out-of-range accepted: %+v", info)
	}
}

func TestClassifyProbe(t *testing.T) {
	node := model.NodeRef(3)
	cases := []struct {
		name string
		p    probeOutcome
		out  model.OutboundRef
		ok   bool
		want string
	}{
		{"ok", probeOutcome{status: 200, body: "ip=1.2.3.4\nloc=US"}, model.OutboundDirect, true, ""},
		{"407 response", probeOutcome{status: 407}, model.OutboundDirect, false, msgProxyAuth},
		{"block 502", probeOutcome{status: 502}, model.OutboundBlock, false, msgBlocked},
		{"block eof", probeOutcome{err: errEOF{}}, model.OutboundBlock, false, msgBlocked},
		{"node 502", probeOutcome{status: 502}, node, false, "节点连接失败：检测地址返回 HTTP 502"},
		{"node eof", probeOutcome{err: errEOF{}}, node, false, "节点连接失败：EOF"},
		{"no ip", probeOutcome{status: 200, body: "hello"}, node, false, msgNoIP},
		{"node 301", probeOutcome{status: 301}, node, false, "检测地址一直在跳转（HTTP 301），代理本身是通的；请在设置里把检测地址改成最终地址"},
		{"block 302", probeOutcome{status: 302}, model.OutboundBlock, false, msgBlocked},
	}
	for _, c := range cases {
		res := classifyProbe(c.p, c.out)
		if res.OK != c.ok || res.Error != c.want {
			t.Errorf("%s: %+v", c.name, res)
		}
	}
}

type errEOF struct{}

func (errEOF) Error() string { return "EOF" }

// TestProbeThroughFailures drives probeThrough against fake proxies.
func TestProbeThroughFailures(t *testing.T) {
	ctx := context.Background()
	// refused: nothing listens on the port
	port := freePort(t)
	proxy := deviceProxyURL(model.Settings{ProxyListen: "127.0.0.1", ProxyPort: port}, model.Device{Username: "u1", Password: "p1"})
	res := classifyProbe(probeThrough(ctx, proxy, "https://www.example.com/", 2*time.Second), model.OutboundDirect)
	if res.Error != msgProxyRefused {
		t.Errorf("refused: %+v", res)
	}

	// 407 from an HTTP proxy, both for CONNECT (https) and forward (http)
	p407 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer p407.Close()
	pu := *proxy
	pu.Host = strings.TrimPrefix(p407.URL, "http://")
	for _, target := range []string{"https://www.example.com/", "http://www.example.com/"} {
		res = classifyProbe(probeThrough(ctx, &pu, target, 2*time.Second), model.OutboundDirect)
		if res.Error != msgProxyAuth {
			t.Errorf("407 %s: %+v", target, res)
		}
	}

	// timeout: accepts but never answers
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		var conns []net.Conn
		defer func() {
			for _, c := range conns {
				c.Close()
			}
		}()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns = append(conns, c)
		}
	}()
	pu.Host = l.Addr().String()
	res = classifyProbe(probeThrough(ctx, &pu, "http://www.example.com/", 300*time.Millisecond), model.OutboundDirect)
	if res.Error != msgTimeout {
		t.Errorf("timeout: %+v", res)
	}

	// success via a forward proxy that answers with a trace body; also
	// checks credentials arrive URL-decoded.
	var gotAuth string
	okp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Proxy-Authorization")
		_, _ = w.Write([]byte("ip=198.51.100.4\nloc=SG\ncolo=SIN\n"))
	}))
	defer okp.Close()
	pu = *deviceProxyURL(model.Settings{ProxyListen: "127.0.0.1", ProxyPort: 1}, model.Device{Username: "vm", Password: "p%w d"})
	pu.Host = strings.TrimPrefix(okp.URL, "http://")
	res = classifyProbe(probeThrough(ctx, &pu, "http://trace.example/", 2*time.Second), model.OutboundDirect)
	if !res.OK || res.ExitIP != "198.51.100.4" || res.Location != "SG" || res.Colo != "SIN" {
		t.Errorf("ok probe: %+v", res)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("vm:p%w d")); gotAuth != want {
		t.Errorf("proxy auth %q want %q", gotAuth, want)
	}

	// redirects are followed through the same proxy
	rp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "old.example" {
			http.Redirect(w, r, "http://trace.example/final", http.StatusMovedPermanently)
			return
		}
		_, _ = w.Write([]byte("ip=198.51.100.5\n"))
	}))
	defer rp.Close()
	pu.Host = strings.TrimPrefix(rp.URL, "http://")
	res = classifyProbe(probeThrough(ctx, &pu, "http://old.example/", 2*time.Second), model.OutboundDirect)
	if !res.OK || res.ExitIP != "198.51.100.5" {
		t.Errorf("redirect probe: %+v", res)
	}
}

func TestCheckEndpointErrors(t *testing.T) {
	e := newAuthedEnv(t)
	e.mustStatus(e.do("POST", "/api/devices/99/check", nil), 404)
	var dr struct {
		Device struct {
			ID int64 `json:"id"`
		} `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "vm-off", "defaultOutbound": "direct", "enabled": false}), 200).json(t, &dr)
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(dr.Device.ID)+"/check", nil), 409)
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "vm-on", "defaultOutbound": "direct", "enabled": true}), 200).json(t, &dr)
	r := e.mustStatus(e.do("POST", "/api/devices/"+itoa(dr.Device.ID)+"/check", nil), 503)
	if !strings.Contains(string(r.body), "sing-box 未运行") {
		t.Fatalf("503 body %s", r.body)
	}
}

// nonLoopbackIPv4 returns a local address usable as a check target that the
// compiler's self-reject rule does not cover (proxy listens on 127.0.0.1).
func nonLoopbackIPv4(t *testing.T) string {
	addrs, err := listHostAddresses()
	if err != nil {
		t.Skip("no interfaces: ", err)
	}
	for _, a := range addrs {
		if a.Family == "ipv4" {
			return a.IP
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return ""
}

func TestRealSingBoxCheck(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	lan := nonLoopbackIPv4(t)
	l, err := net.Listen("tcp", net.JoinHostPort(lan, "0"))
	if err != nil {
		t.Skip("cannot listen on ", lan, ": ", err)
	}
	trace := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fl=1\nip=203.0.113.7\nloc=US\ncolo=LAX\n"))
	})}}
	trace.Start()
	defer trace.Close()

	clash := "127.0.0.1:" + strconv.Itoa(freePort(t))
	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	var sr struct {
		Settings map[string]any `json:"settings"`
		Apply    ApplyResult    `json:"apply"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	s := sr.Settings
	s["proxyListen"] = "127.0.0.1"
	s["proxyPort"] = freePort(t)
	s["exitCheckUrl"] = trace.URL + "/cdn-cgi/trace"
	e.mustStatus(e.do("PUT", "/api/settings", s), 200).json(t, &sr)
	if sr.Apply.Status != "applied" || sr.Settings["exitCheckUrl"] != trace.URL+"/cdn-cgi/trace" {
		t.Fatalf("settings %s", mustJSON(sr))
	}

	var nr struct {
		Node struct {
			ID int64 `json:"id"`
		} `json:"node"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{
		"name": "dead-socks", "outbound": map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": freePort(t)},
	}), 200).json(t, &nr)

	mkDev := func(name, def string) int64 {
		var dr struct {
			Device struct {
				ID int64 `json:"id"`
			} `json:"device"`
			Apply ApplyResult `json:"apply"`
		}
		e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": name, "defaultOutbound": def, "enabled": true}), 200).json(t, &dr)
		if !dr.Apply.OK {
			t.Fatalf("device apply %+v", dr.Apply)
		}
		return dr.Device.ID
	}
	direct := mkDev("vm-direct", "direct")
	block := mkDev("vm-block", "block")
	viaNode := mkDev("vm-node", "node:"+itoa(nr.Node.ID))

	check := func(id int64) checkResult {
		var cr checkResult
		e.mustStatus(e.do("POST", "/api/devices/"+itoa(id)+"/check", nil), 200).json(t, &cr)
		return cr
	}
	if cr := check(direct); !cr.OK || cr.ExitIP != "203.0.113.7" || cr.Location != "US" || cr.Colo != "LAX" ||
		cr.Outbound != model.OutboundDirect || cr.Target != lan || cr.Reason == "" {
		t.Fatalf("direct check %+v", cr)
	}
	if cr := check(block); cr.OK || cr.Error != msgBlocked || cr.Outbound != model.OutboundBlock {
		t.Fatalf("block check %+v", cr)
	}
	if cr := check(viaNode); cr.OK || !strings.HasPrefix(cr.Error, "节点连接失败：") {
		t.Fatalf("node check %+v", cr)
	}

	// v0.3: every completed check is persisted with checkedAt.
	for id, wantOK := range map[int64]bool{direct: true, block: false, viaNode: false} {
		d, err := e.st.GetDevice(context.Background(), id)
		if err != nil || d.LastCheck == nil || d.LastCheck.OK != wantOK || d.LastCheck.CheckedAt.IsZero() ||
			time.Since(d.LastCheck.CheckedAt) > time.Minute {
			t.Fatalf("device %d lastCheck %+v %v", id, d.LastCheck, err)
		}
		if wantOK && (d.LastCheck.ExitIP != "203.0.113.7" || d.LastCheck.Colo != "LAX" || d.LastCheck.Outbound != model.OutboundDirect) {
			t.Fatalf("direct lastCheck %+v", d.LastCheck)
		}
		if !wantOK && d.LastCheck.Error == "" {
			t.Fatalf("failed lastCheck without error %+v", d.LastCheck)
		}
	}
	var dl struct {
		Devices []model.Device `json:"devices"`
	}
	e.mustStatus(e.do("GET", "/api/devices", nil), 200).json(t, &dl)
	for _, d := range dl.Devices {
		if d.LastCheck == nil {
			t.Fatalf("GET /api/devices without lastCheck: %+v", d)
		}
	}

	// v0.3: batch check (concurrency-limited, persists each result).
	var bc batchJSON
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{direct, block, viaNode, 999}, "action": "check"}), 200).json(t, &bc)
	if len(bc.Done) != 3 || len(bc.Results) != 3 || bc.failMap()[999] != "不存在" || bc.Apply != nil {
		t.Fatalf("batch check %+v", bc)
	}
	for _, r := range bc.Results {
		if (r.ID == direct) != r.Check.OK || r.Check.CheckedAt.IsZero() {
			t.Fatalf("batch result %+v", r)
		}
	}
	if d, _ := e.st.GetDevice(context.Background(), direct); !d.LastCheck.CheckedAt.Equal(bc.Results[0].Check.CheckedAt) {
		t.Fatalf("batch check not persisted: %v vs %v", d.LastCheck.CheckedAt, bc.Results[0].Check.CheckedAt)
	}

	// wrong password through the real inbound
	d, err := e.st.GetDevice(context.Background(), direct)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := e.st.GetSettings(context.Background())
	d.Password = "wrong-password"
	if res := classifyProbe(probeThrough(context.Background(), deviceProxyURL(st, d), trace.URL, 5*time.Second), model.OutboundDirect); res.Error != msgProxyAuth {
		t.Fatalf("wrong password %+v", res)
	}

	// disabled → 409
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(block), map[string]any{"name": "vm-block", "defaultOutbound": "block", "enabled": false}), 200)
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(block)+"/check", nil), 409)

	// sing-box stopped → 503
	if err := e.srv.rt.Stop(); err != nil {
		t.Fatal(err)
	}
	before, _ := e.st.GetDevice(context.Background(), direct)
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(direct)+"/check", nil), 503)
	if after, _ := e.st.GetDevice(context.Background(), direct); !after.LastCheck.CheckedAt.Equal(before.LastCheck.CheckedAt) {
		t.Fatal("503 check overwrote lastCheck")
	}
}

func TestSubscriptionURLImport(t *testing.T) {
	e := newAuthedEnv(t)
	list := base64.StdEncoding.EncodeToString([]byte(testVless + "\n" + testTrojan + "\n"))
	var gotUA string
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sub":
			gotUA = r.UserAgent()
			w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=1000; expire=1767225600")
			_, _ = w.Write([]byte(list))
		case "/redir":
			http.Redirect(w, r, "/sub", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/big":
			chunk := []byte(strings.Repeat("a", 64<<10))
			for i := 0; i < (maxSubBody/len(chunk))+2; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/ftp":
			http.Redirect(w, r, "ftp://example.com/x", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer sub.Close()

	type subResp struct {
		Nodes []struct {
			ID     int64  `json:"id"`
			Source string `json:"source"`
		} `json:"nodes"`
		Errors       []any             `json:"errors"`
		Subscription *subscriptionInfo `json:"subscription"`
		Apply        *ApplyResult      `json:"apply"`
	}
	var pr subResp
	e.mustStatus(e.do("POST", "/api/nodes/parse", map[string]string{"url": sub.URL + "/redir"}), 200).json(t, &pr)
	if len(pr.Nodes) != 2 || pr.Subscription == nil || pr.Subscription.Upload != 100 || pr.Subscription.Download != 200 ||
		pr.Subscription.Total != 1000 || pr.Subscription.Expire != 1767225600 || pr.Subscription.Bytes != len(list) ||
		pr.Subscription.URL != sub.URL+"/redir" {
		t.Fatalf("parse url %s", mustJSON(pr))
	}
	if gotUA != "clash.meta" {
		t.Fatalf("user agent %q", gotUA)
	}

	// text input: no subscription object
	var raw map[string]any
	e.mustStatus(e.do("POST", "/api/nodes/parse", map[string]string{"text": testVless}), 200).json(t, &raw)
	if _, has := raw["subscription"]; has {
		t.Fatal("text parse has subscription")
	}

	// import with url and no source → source = host
	pr = subResp{}
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"url": sub.URL + "/sub"}), 200).json(t, &pr)
	if len(pr.Nodes) != 2 || pr.Nodes[0].ID == 0 || pr.Nodes[0].Source != "127.0.0.1" || pr.Subscription == nil || pr.Apply == nil {
		t.Fatalf("import url %s", mustJSON(pr))
	}
	pr = subResp{}
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"url": sub.URL + "/sub", "source": "机场A"}), 200).json(t, &pr)
	if pr.Nodes[0].Source != "机场A" {
		t.Fatalf("import source %s", mustJSON(pr))
	}

	// custom UA from settings
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["subscriptionUa"] = "v2rayN/6.0"
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)
	e.mustStatus(e.do("POST", "/api/nodes/parse", map[string]string{"url": sub.URL + "/sub"}), 200)
	if gotUA != "v2rayN/6.0" {
		t.Fatalf("custom UA %q", gotUA)
	}

	for _, c := range []struct {
		name string
		body map[string]string
		want int
	}{
		{"both", map[string]string{"url": sub.URL + "/sub", "text": testVless}, 400},
		{"neither", map[string]string{"source": "x"}, 400},
		{"ftp scheme", map[string]string{"url": "ftp://example.com/sub"}, 400},
		{"file scheme", map[string]string{"url": "file:///etc/passwd"}, 400},
		{"no host", map[string]string{"url": "https://"}, 400},
		{"404 upstream", map[string]string{"url": sub.URL + "/missing"}, 502},
		{"redirect loop", map[string]string{"url": sub.URL + "/loop"}, 502},
		{"redirect to ftp", map[string]string{"url": sub.URL + "/ftp"}, 502},
		{"oversize", map[string]string{"url": sub.URL + "/big"}, 413},
	} {
		for _, path := range []string{"/api/nodes/parse", "/api/nodes/import"} {
			r := e.do("POST", path, c.body)
			if r.status != c.want {
				t.Errorf("%s %s: status %d want %d (%s)", c.name, path, r.status, c.want, r.body)
			}
			if c.want == 502 && !strings.Contains(string(r.body), "订阅下载失败") {
				t.Errorf("%s: body %s", c.name, r.body)
			}
		}
	}
}

func TestSettingsEasyFields(t *testing.T) {
	e := newAuthedEnv(t)
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	if sr.Settings["exitCheckUrl"] != "https://www.cloudflare.com/cdn-cgi/trace" || sr.Settings["subscriptionUa"] != "clash.meta" {
		t.Fatalf("defaults %v", sr.Settings)
	}
	// empty → default
	s := sr.Settings
	s["exitCheckUrl"], s["subscriptionUa"] = "", " "
	e.mustStatus(e.do("PUT", "/api/settings", s), 200).json(t, &sr)
	if sr.Settings["exitCheckUrl"] != "https://www.cloudflare.com/cdn-cgi/trace" || sr.Settings["subscriptionUa"] != "clash.meta" {
		t.Fatalf("filled %v", sr.Settings)
	}
	for _, bad := range []map[string]any{
		{"exitCheckUrl": "ftp://x/trace"},
		{"exitCheckUrl": "not a url"},
		{"subscriptionUa": strings.Repeat("a", 201)},
		{"subscriptionUa": "bad\nua"},
		{"subscriptionUa": "中文"},
	} {
		b := map[string]any{"proxyPort": 1080}
		for k, v := range bad {
			b[k] = v
		}
		r := e.mustStatus(e.do("PUT", "/api/settings", b), 400)
		var eb errorBody
		r.json(t, &eb)
		if len(eb.Problems) == 0 {
			t.Errorf("%v: no problems", bad)
		}
	}
}
