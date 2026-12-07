package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// agentPost POSTs body to /sub/agent/report on the subscription handler
// from ip with "Authorization: auth" ("" = none).
func agentPost(t *testing.T, e *testEnv, ip, auth, body string) (int, agentReportOut, string) {
	t.Helper()
	r := httptest.NewRequest("POST", agentReportPath, strings.NewReader(body))
	r.RemoteAddr = ip + ":40000"
	r.Header.Set("Content-Type", "application/json")
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	e.srv.SubHandler().ServeHTTP(w, r)
	var out agentReportOut
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("answer %s: %v", w.Body, err)
		}
	}
	return w.Code, out, w.Body.String()
}

const agentBody = `{"v":1,"agent":"0.33.0","cpu":12.5,"memTotal":1000,"memAvail":400,"diskTotal":5000,"diskUsed":2000,` +
	`"rx":1000,"tx":500,"rxRate":100,"txRate":50,"uptime":100,"load1":0.25,"load5":0.2,"load15":0.1,"os":"ubuntu","arch":"x86_64"}`

func withReportHash(t *testing.T, e *testEnv, id int64) string {
	t.Helper()
	tok, h := newAgentToken()
	if err := e.st.SetRelayReportHash(context.Background(), id, h); err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestAgentReportEndpoint(t *testing.T) {
	e := newAuthedEnv(t)
	logs := &syncBuf{}
	e.srv.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rl := mkPingServer(t, e, "r", "198.51.100.4", nil)
	tok := withReportHash(t, e, rl.ID)
	bearer := "Bearer " + tok
	ip := "198.51.100.4"

	// a report: answered with the idle interval, sanitised into the view
	body := `{"v":1,"agent":"0.33.0<b>` + strings.Repeat("x", 60) + `","cpu":150,"memTotal":1000,"memAvail":2000,` +
		`"diskTotal":-5,"diskUsed":3,"rx":10,"tx":-1,"rxRate":12.4,"uptime":100,"load1":-1,"load5":1e300,` +
		`"os":"ubu ntu\n<script>","arch":"x86_64","extra":{"x":1}}`
	code, out, raw := agentPost(t, e, ip, bearer, body)
	if code != 200 || out.Next != 30 || out.Probe != nil || strings.Contains(raw, "probe") {
		t.Fatalf("report %d %s", code, raw)
	}
	rls, _ := e.st.ListRelays(context.Background())
	v := e.srv.stat.views(rls, "")[itoa(rl.ID)]
	wantAgent := ("0.33.0b" + strings.Repeat("x", 60))[:agentStrMax]
	if !v.Online || v.Source != statusSourceAgent || v.Report != reportOK || v.Agent != wantAgent || v.CPU != 100 ||
		v.MemTotal != 1000 || v.MemUsed != 0 || v.DiskTotal != 0 || v.DiskUsed != 0 || v.RxTotal != 10 || v.TxTotal != 0 ||
		v.RxRate != 12 || v.TxRate != 0 || v.Load1 != 0 || v.Load5 != 1e6 || v.OS != "ubuntuscript" || v.Arch != "amd64" ||
		v.Connecting || v.Error != "" {
		t.Fatalf("view %+v", v)
	}

	// a ?live=1 lease: reports every 3 s
	e.status(true)
	if code, out, _ := agentPost(t, e, ip, bearer, agentBody); code != 200 || out.Next != 3 {
		t.Fatalf("watched %d %+v", code, out)
	}

	// the same answer whatever is wrong with the token
	unknown, _ := newAgentToken()
	var bodies []string
	for _, auth := range []string{"", "Basic " + tok, "Bearer", "Bearer " + tok[:63], "Bearer " + strings.ToUpper(tok), "Bearer " + unknown} {
		code, _, raw := agentPost(t, e, "203.0.113.200", auth, agentBody)
		if code != http.StatusUnauthorized {
			t.Fatalf("auth %q: %d", auth, code)
		}
		bodies = append(bodies, raw)
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Fatalf("answers differ: %q %q", b, bodies[0])
		}
	}

	// limits of the body
	big := `{"v":1,"os":"` + strings.Repeat("a", agentReportMax) + `"}`
	if code, _, _ := agentPost(t, e, ip, bearer, big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body %d", code)
	}
	r := httptest.NewRequest("POST", agentReportPath, strings.NewReader(big))
	r.RemoteAddr, r.ContentLength = ip+":1", -1 // chunked: no length up front
	r.Header.Set("Authorization", bearer)
	w := httptest.NewRecorder()
	e.srv.SubHandler().ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big chunked body %d", w.Code)
	}
	for _, b := range []string{"", "{", "[]", `{"v":0}`, `{}`, `{"v":1,"cpu":"x"}`} {
		if code, _, _ := agentPost(t, e, ip, bearer, b); code != http.StatusBadRequest {
			t.Fatalf("body %q: %d", b, code)
		}
	}
	// GET is not a report (and no token in a path)
	r = httptest.NewRequest("GET", agentReportPath, nil)
	r.Header.Set("Authorization", bearer)
	w = httptest.NewRecorder()
	e.srv.SubHandler().ServeHTTP(w, r)
	if w.Code == 200 {
		t.Fatal("GET answered")
	}

	// a disabled server: answered with a long interval (its agent is back
	// soon after enabling, not after a 5-minute token backoff), nothing
	// recorded, not counted as a bad token
	rl2 := mkPingServer(t, e, "off", "198.51.100.5", nil)
	tok2 := withReportHash(t, e, rl2.ID)
	r2, _ := e.st.GetRelay(context.Background(), rl2.ID)
	r2.Enabled = false
	if _, err := e.st.UpdateRelay(context.Background(), r2); err != nil {
		t.Fatal(err)
	}
	for range subFailMax + 2 {
		if code, out, _ := agentPost(t, e, "198.51.100.5", "Bearer "+tok2, agentBody); code != 200 || out.Next != 60 || out.Probe != nil {
			t.Fatalf("disabled %d %+v", code, out)
		}
	}
	e.srv.stat.mu.Lock()
	_, recorded := e.srv.stat.agents[rl2.ID]
	e.srv.stat.mu.Unlock()
	if recorded {
		t.Fatal("a disabled server's report recorded")
	}

	// unknown tokens count like bad /sub/ tokens: subFailMax of them block
	// the address for unknown tokens and subscriptions, but a token the
	// panel knows still gets through (behind an untrusted reverse proxy
	// every server shares one IP); another address is not blocked
	e.srv.reconcileStatus(context.Background())
	bad := "192.0.2.77"
	for i := range subFailMax {
		if code, _, _ := agentPost(t, e, bad, "Bearer "+unknown, agentBody); code != http.StatusUnauthorized {
			t.Fatalf("unknown #%d %d", i, code)
		}
		if i == subFailMax-2 {
			if code, _, _ := agentPost(t, e, bad, bearer, agentBody); code != 200 {
				t.Fatalf("below the limit %d", code)
			}
		}
	}
	if code, _, _ := agentPost(t, e, bad, "Bearer "+unknown, agentBody); code != http.StatusTooManyRequests {
		t.Fatalf("blocked address, unknown token %d", code)
	}
	if code, _, _ := agentPost(t, e, bad, bearer, agentBody); code != 200 {
		t.Fatalf("blocked address, known token %d", code)
	}
	tr := httptest.NewRequest("GET", "/sub/"+strings.Repeat("A", 43), nil)
	tr.RemoteAddr = bad + ":1"
	w = httptest.NewRecorder()
	e.srv.SubHandler().ServeHTTP(w, tr)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("subscriptions of the blocked address %d", w.Code)
	}
	if code, _, _ := agentPost(t, e, ip, bearer, agentBody); code != 200 {
		t.Fatalf("other address %d", code)
	}

	// a server's own reports never count towards subRateMax
	many := "192.0.2.88"
	for i := range subRateMax + 20 {
		if code, _, _ := agentPost(t, e, many, bearer, agentBody); code != 200 {
			t.Fatalf("report #%d: %d", i, code)
		}
	}
	e.srv.subLim.mu.Lock()
	n := len(e.srv.subLim.hits[many])
	e.srv.subLim.mu.Unlock()
	if n != 0 {
		t.Fatalf("reports counted: %d", n)
	}

	// not served on the panel's own listener
	e.srv.stat.mu.Lock()
	before := e.srv.stat.agents[rl.ID].at
	e.srv.stat.mu.Unlock()
	req, _ := http.NewRequest("POST", e.ts.URL+agentReportPath, strings.NewReader(agentBody))
	req.Header.Set("Authorization", bearer)
	req.Header.Set("Content-Type", "application/json")
	res, err := e.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var mb bytes.Buffer
	_, _ = mb.ReadFrom(res.Body)
	res.Body.Close()
	time.Sleep(5 * time.Millisecond)
	e.srv.stat.mu.Lock()
	after := e.srv.stat.agents[rl.ID].at
	e.srv.stat.mu.Unlock()
	if strings.Contains(mb.String(), `"next"`) || !after.Equal(before) {
		t.Fatalf("main listener took a report: %d %s", res.StatusCode, mb.String())
	}

	// no token in any log line
	if l := logs.String(); strings.Contains(l, tok) || strings.Contains(l, unknown) || strings.Contains(l, tok2) {
		t.Fatalf("token logged:\n%s", l)
	}
	if !strings.Contains(logs.String(), "agent report: server reporting") {
		t.Fatalf("first report not logged:\n%s", logs.String())
	}
}

// Who may report: a valid token whatever the limiter tracks (a flood from
// many addresses cannot lock the servers out), a deploy's new token only
// while it is pending, and never the old machine's token after the host
// changed.
func TestAgentReportAdmission(t *testing.T) {
	e := newAuthedEnv(t)
	rl := mkPingServer(t, e, "r", "198.51.100.4", nil)
	tok := withReportHash(t, e, rl.ID)

	// the limiter tracks subLimHardCap other addresses (hits and fails)
	now := e.srv.now()
	e.srv.subLim.mu.Lock()
	e.srv.subLim.init()
	for i := range subLimHardCap {
		ip := fmt.Sprintf("2001:db8::%x", i)
		e.srv.subLim.hits[ip] = []time.Time{now}
		e.srv.subLim.fail[ip] = []time.Time{now}
	}
	e.srv.subLim.lastSweep = now
	e.srv.subLim.mu.Unlock()
	if code, _, _ := agentPost(t, e, "198.51.100.4", "Bearer "+tok, agentBody); code != 200 {
		t.Fatalf("valid report refused under the hard cap: %d", code)
	}
	unknown, _ := newAgentToken()
	if code, _, _ := agentPost(t, e, "198.51.100.9", "Bearer "+unknown, agentBody); code != http.StatusTooManyRequests {
		t.Fatalf("unknown token from a new address under the hard cap: %d", code)
	}
	e.srv.subLim.mu.Lock()
	_, tracked := e.srv.subLim.hits["198.51.100.4"]
	e.srv.subLim.hits, e.srv.subLim.fail = nil, nil
	e.srv.subLim.mu.Unlock()
	if tracked {
		t.Fatal("a report added an entry")
	}

	// a deploy's new token: accepted while pending, next to the stored one
	tok2, h2 := newAgentToken()
	if code, _, _ := agentPost(t, e, "198.51.100.4", "Bearer "+tok2, agentBody); code != http.StatusUnauthorized {
		t.Fatalf("new token before the deploy %d", code)
	}
	e.srv.stat.setPending(rl.ID, h2)
	for _, k := range []string{tok, tok2} {
		if code, _, _ := agentPost(t, e, "198.51.100.4", "Bearer "+k, agentBody); code != 200 {
			t.Fatalf("pending: %d", code)
		}
	}
	e.srv.stat.clearPending(rl.ID, "")
	if code, _, _ := agentPost(t, e, "198.51.100.4", "Bearer "+tok2, agentBody); code != http.StatusUnauthorized {
		t.Fatalf("new token after the deploy gave up %d", code)
	}
}

// A new host: the old machine's token no longer reports for the record.
func TestAgentReportHostChange(t *testing.T) {
	e := newAuthedEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "a", "host": "203.0.113.50", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := rj.Relay.ID
	tok := withReportHash(t, e, id)
	if code, _, _ := agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody); code != 200 {
		t.Fatal(code)
	}
	e.srv.ping.queueProbe(id, "192.0.2.1", 443)
	// the SSH port alone: the same machine, the token stays
	e.mustStatus(e.do("PUT", "/api/relays/"+itoa(id), map[string]any{"sshPort": 2222}), 200)
	if r, _ := e.st.GetRelay(context.Background(), id); r.ReportHash == "" {
		t.Fatal("token dropped on an SSH port change")
	}
	e.mustStatus(e.do("PUT", "/api/relays/"+itoa(id), map[string]any{"host": "203.0.113.51", "hostKeyFingerprint": apiTestFP}), 200)
	if r, _ := e.st.GetRelay(context.Background(), id); r.ReportHash != "" {
		t.Fatal("report token kept for another machine")
	}
	e.srv.stat.mu.Lock()
	_, kept := e.srv.stat.agents[id]
	e.srv.stat.mu.Unlock()
	e.srv.ping.mu.Lock()
	_, queued := e.srv.ping.probes[id]
	e.srv.ping.mu.Unlock()
	if kept || queued {
		t.Fatalf("old machine's report %v / probes %v kept", kept, queued)
	}
	if code, _, _ := agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody); code != http.StatusUnauthorized {
		t.Fatalf("old machine's token %d", code)
	}
}

// After a start of the panel the reports kept in memory are gone: a server
// with a report token is not "waiting" (and gets no SSH fallback) until it
// reported or startGrace passed.
func TestAgentReportStartGrace(t *testing.T) {
	w := &atomic.Bool{}
	e := newAuthedEnv(t)
	d := &statusDialer{ex: map[string]*statusExec{}, err: map[string]error{}, dials: map[string]int{}}
	e.srv.dialer = d
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	shortenStatus(e.srv.stat, clk, w)
	e.srv.stat.startGrace = agentFresh
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "a", "host": "203.0.113.50", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	withReportHash(t, e, rj.Relay.ID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunServerStatus(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	w.Store(true)
	e.srv.stat.wake()
	id := itoa(rj.Relay.ID)
	time.Sleep(50 * time.Millisecond)
	if v := e.status(false).Servers[id]; v.Report != reportOK || v.Connecting || d.count("203.0.113.50") != 0 {
		t.Fatalf("just started: %+v, %d SSH logins", v, d.count("203.0.113.50"))
	}
	if _, waiting, _ := e.srv.stat.forwarder(rj.Relay.ID); waiting {
		t.Fatal("a session said to be starting")
	}
	clk.add(agentFresh)
	statusWait(t, "fallback after the grace", func() bool { return d.count("203.0.113.50") == 1 })
	if v := e.status(false).Servers[id]; v.Report != reportWaiting {
		t.Fatalf("after the grace %+v", v)
	}
}

// v0.33: reports feed the monitor; the SSH fallback runs only while the page
// is watched and the server sent no report within agentFresh.
func TestAgentReportMonitor(t *testing.T) {
	w := &atomic.Bool{}
	w.Store(true)
	e, d, clk, _, _ := newStatusEnvWatch(t, w)
	setSubBase(t, e, "https://sub.example.com") // a redeploy would turn 状态上报 on: "none", not "off"
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "a", "host": "203.0.113.50", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]any{"password": "pw"}}), 200).json(t, &rj)
	id := itoa(rj.Relay.ID)
	view := func() serverStatusView { return e.status(false).Servers[id] }
	statusWait(t, "ssh session", func() bool { return d.count("203.0.113.50") == 1 })
	if v := view(); v.Report != reportNone || !v.Connecting {
		t.Fatalf("no reporting %+v", v)
	}
	tok := withReportHash(t, e, rj.Relay.ID)
	if v := view(); v.Report != reportWaiting || v.Source != "" || !v.Connecting {
		t.Fatalf("waiting %+v", v)
	}
	x := d.exec("203.0.113.50")
	x.lines <- "cpu=5 mt=10 ma=5 rx=1 tx=1 up=50"
	statusWait(t, "ssh sample", func() bool { return view().Source == statusSourceSSH })

	// the first report: the SSH session stops, the agent's data shows
	clk.add(time.Second)
	if code, out, _ := agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody); code != 200 || out.Next != 3 {
		t.Fatalf("report %d %+v", code, out)
	}
	statusWait(t, "ssh stopped", func() bool { return x.ended.Load() == 1 })
	v := view()
	if v.Source != statusSourceAgent || v.Report != reportOK || v.Agent != "0.33.0" || !v.Online || v.CPU != 12.5 ||
		v.RxRate != 100 || v.TxRate != 50 || v.Arch != "amd64" || v.Connecting {
		t.Fatalf("agent %+v", v)
	}
	// 在线 within 2 × 3 s + 5 s
	clk.add(11 * time.Second)
	if v = view(); !v.Online || v.Uptime != 111 {
		t.Fatalf("11 s %+v", v)
	}
	clk.add(time.Second)
	if v = view(); v.Online || v.RxRate != 0 || v.Connecting || v.Report != reportOK {
		t.Fatalf("12 s %+v", v)
	}
	time.Sleep(50 * time.Millisecond)
	if d.count("203.0.113.50") != 1 {
		t.Fatal("SSH while reports are recent")
	}
	// no report for agentFresh: 等待上报, the SSH fallback is back
	clk.add(agentFresh - 11*time.Second)
	statusWait(t, "ssh again", func() bool { return d.count("203.0.113.50") == 2 })
	if v = view(); v.Report != reportWaiting || v.Source != statusSourceAgent || !v.Connecting {
		t.Fatalf("stale %+v", v)
	}
	x.lines <- "cpu=7 mt=10 ma=5 rx=1 tx=1 up=50"
	statusWait(t, "ssh newer", func() bool { return view().Source == statusSourceSSH })
	if v = view(); v.CPU != 7 || !v.Online || v.Agent != "0.33.0" {
		t.Fatalf("ssh newer %+v", v)
	}
	clk.add(time.Second)
	agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody)
	statusWait(t, "ssh stopped again", func() bool { return x.ended.Load() == 2 })

	// nobody watches: answered with 30 s, 在线 within 2 × 30 s + 5 s, and
	// no SSH however long the reports stay away
	w.Store(false)
	clk.add(statusWatchGrace)
	_, out, _ := agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody)
	if out.Next != 30 {
		t.Fatalf("idle next %+v", out)
	}
	clk.add(65 * time.Second)
	if v = view(); !v.Online {
		t.Fatalf("65 s idle %+v", v)
	}
	clk.add(time.Second)
	if v = view(); v.Online || v.Connecting {
		t.Fatalf("66 s idle %+v", v)
	}
	clk.add(time.Hour)
	time.Sleep(50 * time.Millisecond)
	if v = view(); d.count("203.0.113.50") != 2 || v.Report != reportWaiting || v.Connecting {
		t.Fatalf("SSH while nobody watches: %d %+v", d.count("203.0.113.50"), v)
	}

	// reporting switched off (uninstall): none, the agent's data goes
	if err := e.st.SetRelayReportHash(context.Background(), rj.Relay.ID, ""); err != nil {
		t.Fatal(err)
	}
	statusWait(t, "report none", func() bool { v := view(); return v.Report == reportNone && v.Agent == "" })
	if v = view(); v.Source != statusSourceSSH || v.CPU != 7 {
		t.Fatalf("after uninstall %+v", v)
	}
	// the old token no longer works
	if code, _, _ := agentPost(t, e, "203.0.113.50", "Bearer "+tok, agentBody); code != http.StatusUnauthorized {
		t.Fatalf("old token %d", code)
	}
}

// A server with 状态上报 and no SSH login is listed too (data only from
// its reports, never 连接中).
func TestAgentReportWithoutLogin(t *testing.T) {
	e, d, _, _, _ := newStatusEnv(t)
	rl := mkPingServer(t, e, "nologin", "203.0.113.60", func(r *model.Relay) { r.Credentials = nil })
	if _, ok := e.status(false).Servers[itoa(rl.ID)]; ok {
		t.Fatal("listed without a login or reporting")
	}
	tok := withReportHash(t, e, rl.ID)
	if v, ok := e.status(false).Servers[itoa(rl.ID)]; !ok || v.Connecting || v.Report != reportWaiting {
		t.Fatalf("listed %+v %v", v, ok)
	}
	agentPost(t, e, "203.0.113.60", "Bearer "+tok, agentBody)
	if v := e.status(false).Servers[itoa(rl.ID)]; !v.Online || v.Source != statusSourceAgent {
		t.Fatalf("reported %+v", v)
	}
	time.Sleep(30 * time.Millisecond)
	if d.count("203.0.113.60") != 0 {
		t.Fatal("dialled a server without a login")
	}
}

func TestAgentReportURLAndWait(t *testing.T) {
	e := newAuthedEnv(t)
	for _, c := range []struct {
		base, want string
		ok         bool
		why        string
	}{
		{"", "", false, "先在设置里填订阅的公网地址"},
		{"https://sub.example.com", "https://sub.example.com/sub/agent/report", true, ""},
		{"https://sub.example.com/", "https://sub.example.com/sub/agent/report", true, ""},
		{"https://sub.example.com:8443/proxy/", "https://sub.example.com:8443/proxy/sub/agent/report", true, ""},
		{"http://192.168.1.10:8881", "http://192.168.1.10:8881/sub/agent/report", true, ""},
		{"http://[fd00::1]:8881", "http://[fd00::1]:8881/sub/agent/report", true, ""},
		{"http://100.64.1.2:8881", "http://100.64.1.2:8881/sub/agent/report", true, ""},
		{"http://sub.example.com", "", false, "改成 https"},
		{"http://203.0.113.5:8881", "", false, "明文"},
		{"ftp://sub.example.com", "", false, "不是有效的"},
		{"https://sub.example.com/?a=1", "", false, "不是有效的"},
		{"https://user:pw@sub.example.com", "", false, "不是有效的"},
		{"sub.example.com", "", false, "不是有效的"},
	} {
		u, ok, why := e.srv.agentReportURL(model.Settings{SubscriptionBaseURL: c.base})
		if u != c.want || ok != c.ok || !strings.Contains(why, c.why) || (ok && why != "") {
			t.Errorf("%q: %q %v %q", c.base, u, ok, why)
		}
		if !ok && !strings.Contains(why, "SSH") {
			t.Errorf("%q: why %q does not say what happens meanwhile", c.base, why)
		}
	}

	rl := mkPingServer(t, e, "w", "203.0.113.70", nil)
	tok := withReportHash(t, e, rl.ID)
	ctx := context.Background()
	start := time.Now()
	if e.srv.waitAgentReport(ctx, rl.ID, time.Now(), 50*time.Millisecond) || time.Since(start) < 40*time.Millisecond {
		t.Fatal("no report: false after d")
	}
	since := time.Now()
	go func() {
		time.Sleep(20 * time.Millisecond)
		agentPost(t, e, "203.0.113.70", "Bearer "+tok, agentBody)
	}()
	if !e.srv.waitAgentReport(ctx, rl.ID, since, 5*time.Second) {
		t.Fatal("report not seen")
	}
	// an earlier report does not count
	if e.srv.waitAgentReport(ctx, rl.ID, time.Now().Add(time.Second), 30*time.Millisecond) {
		t.Fatal("old report counted")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if e.srv.waitAgentReport(cctx, rl.ID, time.Now().Add(time.Second), 5*time.Second) {
		t.Fatal("cancelled")
	}
	if tok2, h := newAgentToken(); !reAgentToken.MatchString(tok2) || h != agentTokenHash(tok2) || len(h) != 64 || tok2 == tok {
		t.Fatalf("token %q %q", tok2, h)
	}
}

// 经中转测延迟 through the relay's sy-agent: the targets go out with the
// answer to its report, the panel measures home → relay itself, the round
// is the sum; no results in time = a skipped round; a relay without
// reports (and no SSH session) = skipped with why.
func TestPingViaAgentRound(t *testing.T) {
	e, clk := newPingEnv(t)
	f := &fakeProbe{}
	e.srv.ping.probe = f.probe
	m := e.srv.ping
	m.agentMaxWait = 3 * time.Second
	rl := mkPingServer(t, e, "relay", "198.51.100.4", func(r *model.Relay) {
		r.Inbounds, r.RoleRelay, r.ListenPort = nil, true, 34127
		r.Credentials = nil // no SSH login: only 状态上报
	})
	exit := mkPingServer(t, e, "exit", "203.0.113.7", func(r *model.Relay) { r.ViaRelayID = &rl.ID })
	tok := withReportHash(t, e, rl.ID)
	auth := "Bearer " + tok
	rls, _ := e.st.ListRelays(context.Background())
	if pv := m.views(rls, nil)[itoa(exit.ID)]; pv.Kind != pingKindVia {
		t.Fatalf("a relay with reports and no login is measured through: %+v", pv)
	}
	if code, out, _ := agentPost(t, e, "198.51.100.4", auth, agentBody); code != 200 || out.Probe != nil {
		t.Fatalf("first report %d %+v", code, out)
	}
	last := func() (pingRound, bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		en := m.ent[exit.ID]
		if en == nil || len(en.rounds) == 0 {
			return pingRound{}, false
		}
		return en.rounds[len(en.rounds)-1], true
	}
	round := func() chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.srv.pingRun(context.Background(), map[int64]bool{exit.ID: true}, true, clk.now())
		}()
		return done
	}
	// the agent polls until the target comes with an answer
	poll := func() agentProbe {
		t.Helper()
		var got []agentProbe
		statusWait(t, "probe handed out", func() bool {
			_, out, _ := agentPost(t, e, "198.51.100.4", auth, agentBody)
			got = out.Probe
			return len(got) > 0
		})
		if len(got) != 1 {
			t.Fatalf("probes %+v", got)
		}
		return got[0]
	}

	done := round()
	p := poll()
	if p.Host != "203.0.113.7" || p.Port != 443 || p.ID <= 0 {
		t.Fatalf("probe %+v", p)
	}
	res := fmt.Sprintf(`{"v":1,"probes":[{"id":%d,"ms":40.4,"sent":3,"lost":1,"err":"timeout"},{"id":99999,"ms":1,"sent":1}]}`, p.ID)
	if code, out, _ := agentPost(t, e, "198.51.100.4", auth, res); code != 200 || out.Probe != nil {
		t.Fatalf("results %d %+v", code, out)
	}
	<-done
	rd, ok := last()
	if !ok || rd.ms != 50 || rd.relayMs != 10 || rd.sent != 3 || rd.lost != 1 || rd.err != pingErrTimeout {
		t.Fatalf("round %+v", rd)
	}
	f.mu.Lock()
	calls := append([]string(nil), f.calls...)
	f.mu.Unlock()
	if len(calls) != 3 || calls[0] != "198.51.100.4:34127|relay" {
		t.Fatalf("home → relay dials %v", calls)
	}

	// the agent never answers: skipped (sent 0), the queue is emptied
	m.agentMaxWait = 100 * time.Millisecond
	clk.add(time.Minute)
	agentPost(t, e, "198.51.100.4", auth, agentBody)
	<-round()
	if rd, _ = last(); rd.sent != 0 || rd.err != pingErrViaAgentNoResult || rd.relayMs != 10 || rd.ms != -1 {
		t.Fatalf("no result %+v", rd)
	}
	m.mu.Lock()
	nq := len(m.probes)
	m.mu.Unlock()
	if nq != 0 {
		t.Fatalf("probes left queued: %d", nq)
	}
	// its results come later: dropped
	if code, _, _ := agentPost(t, e, "198.51.100.4", auth, res); code != 200 {
		t.Fatal(code)
	}

	// reports stopped (agentFresh ago) and no SSH session: skipped with why
	clk.add(agentFresh + time.Second)
	<-round()
	if rd, _ = last(); rd.sent != 0 || rd.err != pingErrViaAgentSilent {
		t.Fatalf("silent %+v", rd)
	}
	// the same while the page is watched: no SSH login to wait for (the
	// relay has none), at once the same text
	d := &statusDialer{ex: map[string]*statusExec{}, err: map[string]error{}, dials: map[string]int{}}
	e.srv.dialer = d
	e.srv.stat.subscribed = func() bool { return true }
	e.srv.stat.running.Store(true)
	sctx, scancel := context.WithCancel(context.Background())
	e.srv.reconcileStatus(sctx) // knows who can be logged in to (the exit, not the relay)
	clk.add(time.Minute)
	start := time.Now()
	<-round()
	if rd, _ = last(); rd.sent != 0 || rd.err != pingErrViaAgentSilent || time.Since(start) > m.viaWait/2 {
		t.Fatalf("silent while watched %+v after %s", rd, time.Since(start))
	}
	scancel()
	e.srv.stat.stopAll()
	e.srv.stat.wg.Wait()
	e.srv.stat.running.Store(false)
	e.srv.stat.subscribed = nil
	// never deployed with reporting (an SSH login, no session), and no
	// subscription address to turn it on: a redeploy alone would not help
	if err := e.st.SetRelayReportHash(context.Background(), rl.ID, ""); err != nil {
		t.Fatal(err)
	}
	r, _ := e.st.GetRelay(context.Background(), rl.ID)
	r.Credentials = []byte("x")
	if _, err := e.st.UpdateRelay(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Minute)
	<-round()
	if rd, _ = last(); rd.sent != 0 || rd.err != pingErrViaReportOff {
		t.Fatalf("report off %+v", rd)
	}
	// with one: a redeploy turns it on
	setSubBase(t, e, "https://sub.example.com")
	clk.add(time.Minute)
	<-round()
	if rd, _ = last(); rd.sent != 0 || rd.err != pingErrViaNoAgent {
		t.Fatalf("no agent %+v", rd)
	}
}

func TestAgentRoundCombine(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	leg := pingRound{ms: 20, sent: 3}
	for _, c := range []struct {
		leg  pingRound
		r    *agentProbeResult
		want pingRound
	}{
		{leg, &agentProbeResult{MS: 30, Sent: 3}, pingRound{at: at, ms: 50, relayMs: 20, sent: 3}},
		{leg, &agentProbeResult{MS: 0.2, Sent: 3, Err: "refused"}, pingRound{at: at, ms: 21, relayMs: 20, sent: 3, err: pingErrRefused}},
		{leg, &agentProbeResult{Sent: 3, Lost: 3, Err: "unreachable"}, pingRound{at: at, ms: -1, relayMs: 20, sent: 3, lost: 3, err: pingErrUnreachable}},
		{leg, &agentProbeResult{Sent: 3, Lost: 3, Err: "resolve"}, pingRound{at: at, ms: -1, relayMs: 20, sent: 3, lost: 3, err: pingErrResolve}},
		{leg, &agentProbeResult{Sent: 2, Lost: 1, Err: "reset"}, pingRound{at: at, ms: 21, relayMs: 20, sent: 2, lost: 1, err: pingErrReset}},
		{leg, &agentProbeResult{Sent: 0}, pingRound{at: at, ms: -1, relayMs: 20, err: pingErrViaAgentNoResult}},
		{leg, nil, pingRound{at: at, ms: -1, relayMs: 20, err: pingErrViaAgentNoResult}},
		{pingRound{ms: -1, sent: 3, lost: 3}, &agentProbeResult{MS: 30, Sent: 3}, pingRound{at: at, ms: -1, relayMs: -1, sent: 1, lost: 1, err: pingErrViaRelay}},
	} {
		if got := agentRound(at, c.leg, c.r); got != c.want {
			t.Errorf("%+v %+v: %+v, want %+v", c.leg, c.r, got, c.want)
		}
	}
	if agentErrText("weird") != pingErrOther || agentErrText("") != "" {
		t.Fatal("agentErrText")
	}
	// probe results are clamped
	in := agentReportIn{Probes: []agentProbeResult{{ID: 0, Sent: 3}, {ID: 1, MS: -5, Sent: 50, Lost: 99, Err: "x\n"}}}
	for range agentProbeMax + 5 {
		in.Probes = append(in.Probes, agentProbeResult{ID: 2, Sent: 1})
	}
	got := in.probeResults()
	if len(got) != agentProbeMax || got[0] != (agentProbeResult{ID: 1, MS: 0, Sent: 10, Lost: 10, Err: "other"}) {
		t.Fatalf("clamped %+v", got[0])
	}
}

// At most agentProbeMax targets go out with one answer; the rest with the
// next ones.
func TestAgentProbeQueue(t *testing.T) {
	m := newPingMon()
	var chs []chan agentProbeResult
	var ids []int64
	for i := range agentProbeMax + 3 {
		id, ch := m.queueProbe(7, "h", i+1)
		ids, chs = append(ids, id), append(chs, ch)
	}
	if got := m.takeProbes(8, agentProbeMax); got != nil {
		t.Fatal("another relay's probes")
	}
	if got := m.takeProbes(7, agentProbeMax); len(got) != agentProbeMax || got[0].Port != 1 {
		t.Fatalf("first answer %d", len(got))
	}
	if got := m.takeProbes(7, agentProbeMax); len(got) != 3 {
		t.Fatalf("second answer %d", len(got))
	}
	m.agentResults(8, []agentProbeResult{{ID: ids[0], Sent: 1}}) // another relay: ignored
	m.agentResults(7, []agentProbeResult{{ID: ids[0], MS: 5, Sent: 1}})
	select {
	case r := <-chs[0]:
		if r.MS != 5 {
			t.Fatalf("%+v", r)
		}
	default:
		t.Fatal("result not delivered")
	}
	select {
	case <-chs[1]:
		t.Fatal("unanswered delivered")
	default:
	}
	for _, id := range ids {
		m.dropProbe(7, id)
	}
	if len(m.probes) != 0 {
		t.Fatal("queue left")
	}
}

// An answer that carries probes: the agent dials them before it reports
// again, so the server stays 在线 that much longer.
func TestAgentProbeTimeOnline(t *testing.T) {
	if agentProbeTime(0) != 0 || agentProbeTime(4) != 6600*time.Millisecond || agentProbeTime(5) != 13200*time.Millisecond {
		t.Fatalf("probe time %s %s %s", agentProbeTime(0), agentProbeTime(4), agentProbeTime(5))
	}
	m := newStatusMon()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	m.now = clk.now
	m.subscribed = func() bool { return true }
	r := model.Relay{ID: 1, Enabled: true, ReportHash: "h"}
	if next, _ := m.recordAgent(1, relay.StatusSample{Uptime: 1}, 0, 0, "2"); next != agentNextWatched {
		t.Fatal(next)
	}
	m.probing(1, 5)
	clk.add(2*agentNextWatched + agentOnlineSlack + agentProbeTime(5))
	if v := m.view(r, true, ""); !v.Online {
		t.Fatalf("while it probes %+v", v)
	}
	clk.add(time.Second)
	if v := m.view(r, true, ""); v.Online {
		t.Fatalf("after %+v", v)
	}
	// the next report without probes: back to the plain limit
	m.recordAgent(1, relay.StatusSample{Uptime: 1}, 0, 0, "2")
	clk.add(2*agentNextWatched + agentOnlineSlack + time.Second)
	if v := m.view(r, true, ""); v.Online {
		t.Fatalf("plain report %+v", v)
	}
}

// An SSH fallback that failed and then stopped (the server started
// reporting) leaves no error on the server once its reports stop too: the
// old SSH error has nothing to do with it.
func TestStatusStaleSSHErrorHidden(t *testing.T) {
	cases := []struct {
		name string
		e    *statusEntry
		want string
	}{
		{"none", nil, ""},
		{"stopped", &statusEntry{err: "SSH 握手失败"}, ""},
		{"running", &statusEntry{err: "SSH 握手失败", running: true}, "SSH 握手失败"},
		{"refused held", &statusEntry{err: "密码不对", permAt: time.Unix(1, 0)}, "密码不对"},
	}
	for _, c := range cases {
		if got := sshErrLocked(c.e); got != c.want {
			t.Fatalf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
