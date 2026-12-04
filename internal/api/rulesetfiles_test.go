package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
)

// setServer serves rule sets by path; answer is called for every request.
type setServer struct {
	*httptest.Server
	mu     sync.Mutex
	files  map[string][]byte
	hits   atomic.Int32
	before func(n int32, r *http.Request)
}

func newSetServer(t *testing.T) *setServer {
	s := &setServer{files: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := s.hits.Add(1)
		if s.before != nil {
			s.before(n, r)
		}
		s.mu.Lock()
		b, ok := s.files[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *setServer) put(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path] = []byte(body)
}

func srsFile(t *testing.T, bin, source string) string {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "x.json"), filepath.Join(dir, "x.srs")
	if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(bin, "rule-set", "compile", "--output", out, in).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newSetEnv is an env with a real sing-box, a data dir and a proxy device
// whose default exit is a fake node.
func newSetEnv(t *testing.T) (*testEnv, string, model.OutboundRef) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	e := newEnv(t, bin, "127.0.0.1:"+strconv.Itoa(freePort(t)))
	e.srv.dataDir = t.TempDir()
	e.srv.rt = runtime.New(runtime.Options{Binary: bin, WorkDir: filepath.Join(e.srv.dataDir, "sing-box"), ClashAPI: e.srv.clash, Secret: "s3cret"})
	t.Cleanup(func() { _ = e.srv.rt.Stop() })
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.ProxyListen, st.ProxyPort = "127.0.0.1", freePort(t)
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	p := startFakeProxy(t, "node", "127.0.0.1:0")
	_, port, _ := strings.Cut(p.l.Addr().String(), ":")
	n, _ := strconv.Atoi(port)
	var nr struct {
		Node model.Node `json:"node"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": "n",
		"outbound": map[string]any{"type": "http", "server": "127.0.0.1", "server_port": n}}), 200).json(t, &nr)
	return e, bin, model.NodeRef(nr.Node.ID)
}

func (e *testEnv) setGeositeURL(u string) {
	e.t.Helper()
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.GeositeURL = u
	if err := e.st.SaveSettings(ctx, st); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) currentSets() string {
	e.t.Helper()
	cfg, err := e.srv.rt.CurrentConfig()
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, rs := range []string{"local", "remote"} {
		if strings.Contains(string(cfg), `"type": "`+rs+`"`) {
			out = append(out, rs)
		}
	}
	return strings.Join(out, ",")
}

// The reported case: a list that takes longer than sing-box may take to
// start. It is downloaded first, the running sing-box is only replaced then,
// and the copy is used again; a new address is a new download; sing-box reads
// a refreshed copy by itself.
func TestSlowRuleSetIsDownloadedBeforeApply(t *testing.T) {
	e, bin, node := newSetEnv(t)
	ctx := context.Background()
	up := newSetServer(t)
	up.put("/a/zz-slow.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	up.put("/b/zz-slow.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	e.setGeositeURL(up.URL + "/a/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	pid := e.srv.rt.Status().PID
	var during atomic.Int64
	up.before = func(int32, *http.Request) {
		time.Sleep(3500 * time.Millisecond) // the old limit was 3 s
		during.Store(int64(e.srv.rt.Status().PID))
	}
	var dr struct {
		Apply ApplyResult `json:"apply"`
	}
	rules := map[string]any{"rules": []map[string]any{{"match": map[string]any{"geosite": []string{"zz-slow"}}, "outbound": "block"}}}
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d.ID)+"/rules", rules), 200).json(t, &dr)
	if dr.Apply.Status != "applied" || up.hits.Load() != 1 || e.currentSets() != "local" {
		t.Fatalf("%+v, %d downloads, sets %s", dr.Apply, up.hits.Load(), e.currentSets())
	}
	if pid == 0 || during.Load() != int64(pid) {
		t.Fatalf("sing-box %d was replaced during the download (%d)", pid, during.Load())
	}
	up.before = nil
	if r := e.srv.Apply(ctx, "again"); r.Status != "applied" || up.hits.Load() != 1 {
		t.Fatalf("%+v, %d downloads", r, up.hits.Load())
	}

	// a preview or candidate check never downloads
	e.setGeositeURL(up.URL + "/b/{name}.srs")
	e.mustStatus(e.do("GET", "/api/config-graph?device="+itoa(d.ID), nil), 200)
	e.mustStatus(e.do("GET", "/api/config-check", nil), 200)
	if up.hits.Load() != 1 {
		t.Fatal("a preview downloaded a set")
	}
	if r := e.srv.Apply(ctx, "new address"); r.Status != "applied" || up.hits.Load() != 2 {
		t.Fatalf("%+v, %d downloads", r, up.hits.Load())
	}

	st, _ := e.st.GetSettings(ctx)
	pu := deviceProxyURL(st, d)
	get := func(host string) string {
		c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}, Timeout: 5 * time.Second}
		res, err := c.Get("http://" + host + "/")
		if err != nil {
			return "blocked"
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			return "blocked"
		}
		return string(b)
	}
	if a, b := get("one.test"), get("two.test"); a != "blocked" || b != "via node two.test" {
		t.Fatalf("one.test %q, two.test %q", a, b)
	}

	// refresh: only when due
	path := e.srv.setFilePath("geosite-zz-slow", up.URL+"/b/zz-slow.srs", "binary")
	info := setInfoPath(path)
	up.put("/b/zz-slow.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["two.test"]}]}`))
	e.srv.refreshRuleSets(ctx)
	if up.hits.Load() != 2 {
		t.Fatal("refreshed a current copy")
	}
	old := time.Now().Add(-25 * time.Hour)
	_ = os.Chtimes(info, old, old)
	pid = e.srv.rt.Status().PID
	e.srv.refreshRuleSets(ctx)
	if up.hits.Load() != 3 {
		t.Fatal("an old copy was not refreshed")
	}
	waitFor(t, "sing-box reads the new copy", func() bool { return get("two.test") == "blocked" && get("one.test") == "via node one.test" })
	if e.srv.rt.Status().PID != pid {
		t.Fatal("sing-box was restarted")
	}

	// the source is gone: the copy stays and later applies work
	good := srsFile(t, bin, `{"version":2,"rules":[{"domain":["two.test"]}]}`)
	up.put("/b/zz-slow.srs", "<html>not a rule set</html>")
	_ = os.Chtimes(info, old, old)
	e.srv.refreshRuleSets(ctx)
	if b, err := os.ReadFile(path); err != nil || string(b) != good {
		t.Fatalf("%v %q", err, b)
	}
	if r := e.srv.Apply(ctx, "offline"); r.Status != "applied" || e.currentSets() != "local" {
		t.Fatalf("%+v", r)
	}
}

type applyRes struct {
	Device model.Device `json:"device"`
	Apply  ApplyResult  `json:"apply"`
}

func (e *testEnv) putRules(d model.Device, out string, match map[string]any) ApplyResult {
	e.t.Helper()
	var r applyRes
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d.ID)+"/rules",
		map[string]any{"rules": []map[string]any{{"match": match, "outbound": out}}}), 200).json(e.t, &r)
	return r.Apply
}

// A set that cannot be had never stops the running sing-box: the apply ends in
// time and says which one, later applies do not wait again, and the saved
// rules are applied once the download is through.
func TestMissingRuleSetKeepsSingBoxRunning(t *testing.T) {
	e, bin, node := newSetEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.srv.RunRuleSetFiles(ctx)
	e.srv.sets.wait = time.Second
	up := newSetServer(t)
	up.put("/zz-slow.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	release := make(chan struct{})
	up.before = func(int32, *http.Request) { <-release }
	e.setGeositeURL(up.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	pid := e.srv.rt.Status().PID
	held := func(a ApplyResult) {
		t.Helper()
		if a.Status != "start_failed" || a.OK || !a.Held || !strings.Contains(a.Error, "geosite:zz-slow") || !strings.Contains(a.Error, up.URL+"/zz-slow.srs") ||
			!strings.Contains(a.Error, "按原来的配置运行") {
			t.Fatalf("%+v", a)
		}
		if now := e.srv.rt.Status(); !now.Running || now.PID != pid {
			t.Fatalf("sing-box %d was touched: %+v", pid, now)
		}
	}
	held(e.putRules(d, "block", map[string]any{"geosite": []string{"zz-slow"}}))
	lastHeld := func() bool {
		t.Helper()
		var r struct {
			LastVersion model.ConfigVersion `json:"lastVersion"`
		}
		e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &r)
		return r.LastVersion.Held
	}
	if !lastHeld() {
		t.Error("the status does not say that the change waits")
	}
	start := time.Now()
	for range 3 {
		held(e.srv.Apply(ctx, "unrelated"))
	}
	if took := time.Since(start); took > 900*time.Millisecond {
		t.Errorf("three unrelated applies took %s", took)
	}
	close(release)
	waitFor(t, "the saved rules to be applied", func() bool { return e.currentSets() == "local" && !lastHeld() })
	e.srv.mu.Lock()
	defer e.srv.mu.Unlock()
	if v, _ := e.st.ListConfigVersions(ctx, 1); v[0].Status != "applied" || v[0].Reason != "规则集已下载到本机" {
		t.Fatalf("%+v", v[0])
	}
}

// A failed set says why, is not waited for again, and 重新应用配置 tries at once.
func TestFailedRuleSetRetry(t *testing.T) {
	e, bin, node := newSetEnv(t)
	up := newSetServer(t)
	e.setGeositeURL(up.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	pid := e.srv.rt.Status().PID
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"zz-x"}}); a.Status != "start_failed" || !strings.Contains(a.Error, "404") {
		t.Fatalf("%+v", a)
	}
	if a := e.srv.Apply(context.Background(), "again"); a.Status != "start_failed" || up.hits.Load() != 1 {
		t.Fatalf("%+v %d", a, up.hits.Load())
	}
	// long after the failure it is tried again, but nobody waits
	e.srv.sets.mu.Lock()
	for k, f := range e.srv.sets.failed {
		f.at = f.at.Add(-time.Hour)
		e.srv.sets.failed[k] = f
	}
	e.srv.sets.mu.Unlock()
	release := make(chan struct{})
	up.before = func(int32, *http.Request) { <-release }
	start := time.Now()
	if a := e.srv.Apply(context.Background(), "later"); a.Status != "start_failed" || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v after %s", a, time.Since(start))
	}
	close(release)
	waitFor(t, "the retry to end", func() bool {
		e.srv.sets.mu.Lock()
		defer e.srv.sets.mu.Unlock()
		return up.hits.Load() == 2 && len(e.srv.sets.fetching) == 0
	})
	if e.srv.rt.Status().PID != pid {
		t.Fatal("sing-box was restarted")
	}
	up.put("/zz-x.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	var r applyRes
	e.mustStatus(e.do("POST", "/api/apply", nil), 200).json(t, &r)
	if r.Apply.Status != "applied" || e.currentSets() != "local" {
		t.Fatalf("%+v", r.Apply)
	}
}

// hangServer is a set server that never answers; gone counts the requests the
// other side gave up.
func hangServer(t *testing.T) (up *setServer, gone *atomic.Int32) {
	up, gone = newSetServer(t), &atomic.Int32{}
	end := make(chan struct{})
	t.Cleanup(func() { close(end) })
	up.before = func(_ int32, r *http.Request) {
		select {
		case <-r.Context().Done():
			gone.Add(1)
		case <-end:
		}
	}
	return up, gone
}

// Another exit or mirror is tried at once, not after the download that hangs;
// checks and previews leave that one alone.
func TestChangedExitReplacesRunningDownload(t *testing.T) {
	e, bin, node := newSetEnv(t)
	ctx := context.Background()
	hang, gone := hangServer(t)
	good := newSetServer(t)
	good.put("/zz-x.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	_, dl, connects := e.mkDownloadNode(strings.TrimPrefix(hang.URL, "http://"), good)
	e.setGeositeURL(hang.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	e.srv.sets.wait = time.Second
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"zz-x"}}); !a.Held {
		t.Fatalf("%+v", a)
	}
	e.mustStatus(e.do("GET", "/api/config-graph?device="+itoa(d.ID), nil), 200)
	e.mustStatus(e.do("GET", "/api/config-check", nil), 200)
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d.ID)+"/rules", map[string]any{"rules": []map[string]any{{"outbound": "nope"}}}), 400)
	if a := e.srv.Apply(ctx, "unrelated"); !a.Held || hang.hits.Load() != 1 || gone.Load() != 0 {
		t.Fatalf("%+v, %d downloads, %d given up", a, hang.hits.Load(), gone.Load())
	}
	st, _ := e.st.GetSettings(ctx)
	st.RuleSetDetour = dl
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	e.srv.sets.wait = setFileWait
	if a := e.srv.Apply(ctx, "another exit"); a.Status != "applied" || e.currentSets() != "local" || connects.Load() != 1 {
		t.Fatalf("%+v, %d connections through the node", a, connects.Load())
	}
	waitFor(t, "the old download to end", func() bool { return gone.Load() == 1 })
	e.srv.sets.mu.Lock()
	defer e.srv.sets.mu.Unlock()
	if len(e.srv.sets.failed) != 0 {
		t.Errorf("a cancelled download counts as failed: %v", e.srv.sets.failed)
	}
}

// Downloads that nothing needs any more do not keep the others waiting.
func TestUnusedDownloadsAreCancelled(t *testing.T) {
	e, bin, node := newSetEnv(t)
	hang, gone := hangServer(t)
	good := newSetServer(t)
	good.put("/good.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	e.setGeositeURL(hang.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	e.srv.sets.wait = time.Second
	names := []string{"a", "b", "c", "d", "e", "f"}
	if a := e.putRules(d, "block", map[string]any{"geosite": names}); !a.Held || len(names) != setFileParallel {
		t.Fatalf("%+v", a)
	}
	e.srv.sets.wait = setFileWait
	e.setGeositeURL(good.URL + "/{name}.srs")
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"good"}}); a.Status != "applied" || e.currentSets() != "local" {
		t.Fatalf("%+v", a)
	}
	waitFor(t, "the old downloads to end", func() bool { return int(gone.Load()) == len(names) })
}

// A download without data ends soon; a slow one goes on.
func TestStalledDownload(t *testing.T) {
	old := downloadStall
	downloadStall = 500 * time.Millisecond
	defer func() { downloadStall = old }()
	hang, _ := hangServer(t)
	ctx := context.Background()
	start := time.Now()
	if _, err := downloadRuleset(ctx, downloadClient(nil), hang.URL+"/x", 1<<20); err == nil || !strings.Contains(err.Error(), "没有收到数据") || time.Since(start) > 5*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
	slow := func(n int, after time.Duration) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for range n {
				_, _ = w.Write([]byte("x"))
				_ = http.NewResponseController(w).Flush()
				time.Sleep(100 * time.Millisecond)
			}
			select {
			case <-time.After(after):
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(s.Close)
		return s
	}
	if b, err := downloadRuleset(ctx, downloadClient(nil), slow(10, 0).URL, 1<<20); err != nil || len(b) != 10 {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := downloadRuleset(ctx, downloadClient(nil), slow(1, time.Minute).URL, 1<<20); err == nil || !strings.Contains(err.Error(), "没有收到数据") {
		t.Fatalf("stopped in the middle: %v", err)
	}
}

// sing-box needs several hundred MB to convert a large list: one at a time,
// and the downloads do not wait for it.
func TestConversionsRunOneAtATime(t *testing.T) {
	e, bin, _ := newSetEnv(t)
	ctx := context.Background()
	up := newSetServer(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "sing-box")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nmkdir '"+dir+"/busy' || touch '"+dir+"/twice'\nsleep 0.1\n'"+bin+"' \"$@\"\nr=$?\nrmdir '"+dir+"/busy'\nexit $r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.srv.sbBin = script
	st, _ := e.st.GetSettings(ctx)
	e.srv.sets.convert <- struct{}{} // one that takes long
	var all []*setFetch
	for i := range setFileParallel + 2 {
		name := "/" + itoa(int64(i)) + ".srs"
		up.put(name, srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"],"ip_cidr":["203.0.113.0/24"]}]}`))
		all = append(all, e.srv.startSetFetch(st, compiler.RemoteRuleSet{Tag: "user-s" + itoa(int64(i)), URL: up.URL + name, Format: "binary"}, setFileRetry, false))
	}
	waitFor(t, "all downloads", func() bool { return int(up.hits.Load()) == len(all) })
	<-e.srv.sets.convert
	for _, f := range all {
		if <-f.done; f.err != nil {
			t.Error(f.err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "twice")); err == nil {
		t.Error("two conversions ran at once")
	}
}

// What the running sing-box has as a remote set (an upgrade) is in its cache:
// its download neither holds nor delays an apply.
func TestRemoteSetOfRunningConfig(t *testing.T) {
	e, bin, node := newSetEnv(t)
	up := newSetServer(t)
	up.put("/zz-x.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	e.setGeositeURL(up.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	dir := e.srv.dataDir
	e.srv.dataDir = "" // an older version: no copies
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"zz-x"}}); a.Status != "applied" || e.currentSets() != "remote" {
		t.Fatalf("%+v %s", a, e.currentSets())
	}
	e.srv.dataDir = dir
	release := make(chan struct{})
	defer close(release)
	up.before = func(int32, *http.Request) { <-release }
	for i := range 2 {
		start := time.Now()
		if a := e.srv.Apply(context.Background(), "x"); a.Status != "applied" || time.Since(start) > 5*time.Second {
			t.Fatalf("%+v after %s", a, time.Since(start))
		}
		e.mkDevice(map[string]any{"name": "other " + itoa(int64(i)), "defaultOutbound": string(node)}) // a new config
	}
}

// At boot the last config that worked serves while a saved set is missing.
func TestBootWithMissingRuleSet(t *testing.T) {
	e, _, node := newSetEnv(t)
	e.setGeositeURL("http://127.0.0.1:1/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	e.putRules(d, "block", map[string]any{"geosite": []string{"zz-x"}})
	_ = e.srv.rt.Stop()
	a := e.srv.Apply(context.Background(), "启动")
	if a.Status != "start_failed" || !strings.Contains(a.Error, "按原来的配置运行") || !e.srv.rt.Status().Running {
		t.Fatalf("%+v %+v", a, e.srv.rt.Status())
	}
	// without one sing-box gets its chance, and the error names the set
	_ = e.srv.rt.Stop()
	_ = os.Remove(filepath.Join(e.srv.dataDir, "sing-box", "config.json"))
	if a = e.srv.Apply(context.Background(), "启动"); a.Status != "start_failed" || a.Held || !strings.HasPrefix(a.Error, "规则集「geosite:zz-x」") || e.srv.rt.Status().Running {
		t.Fatalf("%+v", a)
	}
}

// 旁路由 at boot: the previous config with its tun runs on, and the panel says so.
func TestBootWithMissingRuleSetGateway(t *testing.T) {
	e := newGwWatchEnv(t)
	e.srv.dataDir = t.TempDir()
	e.enable()
	if a := e.srv.Apply(context.Background(), "启动"); !a.OK || !a.Gateway.Active {
		t.Fatalf("%+v", a)
	}
	e.setGeositeURL("http://127.0.0.1:1/{name}.srs")
	if _, err := e.st.SetGlobalRules(context.Background(), []model.Rule{{Enabled: true, Outbound: "block", Match: model.RuleMatch{Geosite: []string{"zz-x"}}}}); err != nil {
		t.Fatal(err)
	}
	_ = e.srv.rt.Stop()
	e.srv.gw.set(false, "", nil) // a new process
	a := e.srv.Apply(context.Background(), "启动")
	if a.Status != "start_failed" || a.Gateway == nil || !a.Gateway.Active || !strings.Contains(a.Gateway.Error, "geosite:zz-x") || !e.srv.rt.Status().Running {
		t.Fatalf("%+v %+v", a, a.Gateway)
	}
	if v := e.versions(); len(v) != 2 {
		t.Fatalf("%v", v)
	}
}

// A damaged, empty or missing file is no copy: it is downloaded again.
func TestDamagedRuleSetFile(t *testing.T) {
	e, bin, node := newSetEnv(t)
	ctx := context.Background()
	up := newSetServer(t)
	up.put("/zz-x.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	e.setGeositeURL(up.URL + "/{name}.srs")
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"zz-x"}}); a.Status != "applied" {
		t.Fatalf("%+v", a)
	}
	path := e.srv.setFilePath("geosite-zz-x", up.URL+"/zz-x.srs", "binary")
	for i, damage := range []func() error{
		func() error { return os.Truncate(path, 0) },
		func() error { return os.WriteFile(path, make([]byte, 40), 0o600) },
		func() error { return os.Remove(path) },
		func() error { return os.Truncate(setInfoPath(path), 0) },
	} {
		_ = e.srv.rt.Stop()
		if err := damage(); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			e.srv.refreshRuleSets(ctx)
		}
		if a := e.srv.Apply(ctx, "启动"); a.Status != "applied" || e.currentSets() != "local" || up.hits.Load() != int32(i+2) {
			t.Fatalf("%d: %+v, %s, %d downloads", i, a, e.currentSets(), up.hits.Load())
		}
	}
}

// mkDownloadNode adds a node whose proxy connects host to the set server up
// and nothing else; connects counts.
func (e *testEnv) mkDownloadNode(host string, up *setServer) (px *httptest.Server, node model.OutboundRef, connects *atomic.Int32) {
	e.t.Helper()
	connects = &atomic.Int32{}
	px = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != host {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		connects.Add(1)
		out, err := net.Dial("tcp", strings.TrimPrefix(up.URL, "http://"))
		if err != nil {
			http.Error(w, "no", http.StatusBadGateway)
			return
		}
		defer out.Close()
		w.WriteHeader(http.StatusOK)
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		go func() { _, _ = io.Copy(out, c); out.Close() }()
		_, _ = io.Copy(c, out)
	}))
	e.t.Cleanup(px.Close)
	port, _ := strconv.Atoi(px.URL[strings.LastIndex(px.URL, ":")+1:])
	var nr struct {
		Node model.Node `json:"node"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": "dl",
		"outbound": map[string]any{"type": "http", "server": "127.0.0.1", "server_port": port}}), 200).json(e.t, &nr)
	return px, model.NodeRef(nr.Node.ID), connects
}

// A set is downloaded through its exit and nowhere else, with one sing-box per
// exit that is gone afterwards.
func TestRuleSetDownloadThroughNode(t *testing.T) {
	e, bin, node := newSetEnv(t)
	ctx := context.Background()
	up := newSetServer(t)
	up.put("/zz-a.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["one.test"]}]}`))
	up.put("/zz-b.srs", srsFile(t, bin, `{"version":2,"rules":[{"domain":["two.test"]}]}`))
	probes := func() int {
		m, _ := filepath.Glob(filepath.Join(e.srv.dataDir, "sing-box", "probe-*"))
		return len(m)
	}
	var most atomic.Int32
	up.before = func(int32, *http.Request) {
		time.Sleep(200 * time.Millisecond)
		most.Store(max(most.Load(), int32(probes())))
	}
	// the node: lists.invalid only exists behind it
	px, dl, connects := e.mkDownloadNode("lists.invalid:80", up)
	st, _ := e.st.GetSettings(ctx)
	st.RuleSetDetour = dl
	st.GeositeURL = "http://lists.invalid/{name}.srs"
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": string(node)})
	if a := e.putRules(d, "block", map[string]any{"geosite": []string{"zz-a", "zz-b"}}); a.Status != "applied" || e.currentSets() != "local" {
		t.Fatalf("%+v %s", a, e.currentSets())
	}
	if connects.Load() != 2 || most.Load() != 1 || probes() != 0 {
		t.Fatalf("%d connections, %d helpers at once, %d left", connects.Load(), most.Load(), probes())
	}
	// an exit that cannot be used: no direct request instead
	px.Close()
	st.GeositeURL = up.URL + "/{name}.srs"
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	if a := e.srv.Apply(ctx, "dead exit"); a.Status != "start_failed" || up.hits.Load() != 2 || !e.srv.rt.Status().Running || probes() != 0 {
		t.Fatalf("%+v, %d downloads", a, up.hits.Load())
	}
}

// User sets are two files; content sing-box cannot read never replaces a copy.
func TestUserRuleSetFiles(t *testing.T) {
	e, bin, _ := newSetEnv(t)
	ctx := context.Background()
	const base = "http://lists.invalid/"
	store := func(name, format, body string) (compiler.RuleSetFile, bool, error) {
		rs := compiler.RemoteRuleSet{Tag: "user-mine", URL: base + name, Format: format}
		changed, err := e.srv.storeRuleSet(ctx, rs, []byte(body))
		f, _ := e.srv.ruleSetFile(rs.Tag, rs.URL, rs.Format)
		return f, changed, err
	}
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		src, err := e.srv.decompileRuleset(ctx, b, t.TempDir())
		if err != nil {
			return err.Error()
		}
		return strings.Join(strings.Fields(string(src)), "")
	}

	mixed := `{"version":2,"rules":[{"domain":["a.test"],"ip_cidr":["203.0.113.0/24"],"port":[443]}]}`
	for _, format := range []string{"source", "binary"} {
		body := mixed
		if format == "binary" {
			body = srsFile(t, bin, mixed)
		}
		f, changed, err := store("mixed."+format, format, body)
		if err != nil || !changed || f.NoDomain {
			t.Fatalf("%s: %+v %v %v", format, f, changed, err)
		}
		if d, ip := read(f.Path), read(f.IPPath); strings.Contains(d, "ip_cidr") || !strings.Contains(d, "a.test") || !strings.Contains(d, "443") ||
			strings.Contains(ip, "a.test") || !strings.Contains(ip, "203.0.113.0/24") || !strings.Contains(ip, "443") {
			t.Fatalf("%s:\n%s\n%s", format, d, ip)
		}
	}
	f, changed, err := store("ip.json", "source", `{"version":3,"rules":[{"ip_cidr":["203.0.113.0/24"]}]}`)
	if err != nil || !changed || !f.NoDomain {
		t.Fatalf("%+v %v %v", f, changed, err)
	}
	// the same content again: the config stays; with a domain it changes
	if _, changed, err = store("ip.json", "source", `{"version":3,"rules":[{"ip_cidr":["203.0.113.0/24"]}]}`); err != nil || changed {
		t.Fatalf("%v %v", changed, err)
	}
	if f, changed, err = store("ip.json", "source", `{"version":3,"rules":[{"domain":["a.test"]}]}`); err != nil || !changed || f.NoDomain {
		t.Fatalf("%+v %v %v", f, changed, err)
	}
	for _, bad := range []string{`<html>`, `{"message":"not found"}`, `{"version":3,"rules":[{"no_such_field":1}]}`, `{"version":3,"rules":[{"domain_regex":["("]}]}`} {
		if f, _, err = store("ip.json", "source", bad); err == nil || !strings.Contains(read(f.Path), "a.test") {
			t.Errorf("%s: %v, copy %s", bad, err, read(f.Path))
		}
	}
	// sing-box's JSON may have comments
	if f, _, err = store("comment.json", "source", "{\"version\":3, // mine\n\"rules\":[{\"domain\":[\"c.test\"]}]}"); err != nil || !strings.Contains(read(f.Path), "c.test") {
		t.Errorf("%v %s", err, read(f.Path))
	}
	// an AdGuard list cannot be converted back: it is the domain half as it is
	txt, srs := filepath.Join(t.TempDir(), "x.txt"), filepath.Join(t.TempDir(), "x.srs")
	_ = os.WriteFile(txt, []byte("||ads.test^\n@@||ok.ads.test^\n"), 0o600)
	if b, err := exec.Command(bin, "rule-set", "convert", "-t", "adguard", "-o", srs, txt).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	ads, _ := os.ReadFile(srs)
	f, _, err = store("ads.srs", "binary", string(ads))
	if got, _ := os.ReadFile(f.Path); err != nil || f.NoDomain || string(got) != string(ads) || !strings.Contains(read(f.IPPath), `{"version":1}`) {
		t.Errorf("AdGuard: %+v %v %s", f, err, read(f.IPPath))
	}
	f, _ = e.srv.ruleSetFile("user-mine", base+"ip.json", "source")
	// one half alone, or a damaged one, is not a copy
	_ = os.Truncate(f.IPPath, 5)
	if _, ok := e.srv.ruleSetFile("user-mine", base+"ip.json", "source"); ok {
		t.Error("a set without its IP half counts as downloaded")
	}
}

func TestDownloadMirrored(t *testing.T) {
	up := newSetServer(t)
	up.put("/mirror/x", "mirror")
	ctx := context.Background()
	if b, err := downloadMirrored(ctx, downloadClient(nil), up.URL+"/x", up.URL+"/mirror/x", 1<<20); err != nil || string(b) != "mirror" {
		t.Fatalf("%s %v", b, err)
	}
	if _, err := downloadMirrored(ctx, downloadClient(nil), up.URL+"/x", up.URL+"/y", 1<<20); err == nil {
		t.Fatal("both are missing")
	}
	if _, err := downloadMirrored(ctx, downloadClient(nil), up.URL+"/mirror/x", up.URL+"/mirror/x", 3); err == nil {
		t.Fatal("a cut off file was taken")
	}
	// the address itself hangs
	release := make(chan struct{})
	defer close(release)
	up.before = func(_ int32, r *http.Request) {
		if r.URL.Path == "/x" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}
	cctx, cancel := context.WithTimeout(ctx, mirrorAfter+5*time.Second)
	defer cancel()
	if b, err := downloadMirrored(cctx, downloadClient(nil), up.URL+"/x", up.URL+"/mirror/x", 1<<20); err != nil || string(b) != "mirror" {
		t.Fatalf("%s %v", b, err)
	}
}

func TestSetInterval(t *testing.T) {
	for v, want := range map[string]time.Duration{"1d": 24 * time.Hour, "12h": 12 * time.Hour, "7d": 7 * 24 * time.Hour, "": ruleListTTL} {
		if got := setInterval(v); got != want {
			t.Errorf("%q = %s", v, got)
		}
	}
}

// The request log names both halves of a set the same.
func TestRuleTextOfSplitSet(t *testing.T) {
	st := model.Settings{RuleSets: []model.UserRuleSet{{Name: "mine", Label: "我的"}, {Name: "plain"}}}
	for rule, want := range map[string]string{
		"rule_set=[user-mine user-mine.ip]":                                   "我的",
		"(inbound=in-tun source_ip_cidr=10.0.0.2) && rule_set=user-mine.ip":   "我的",
		"rule_set=[user-plain user-plain.ip user-builtin-social-ip geoip-cn]": "plain、" + categoryLabel(t, "builtin-social") + "、geoip:cn",
	} {
		if got := ruleText(rule, st); got != want {
			t.Errorf("%s = %q, want %q", rule, got, want)
		}
	}
}

func categoryLabel(t *testing.T, name string) string {
	t.Helper()
	c, ok := model.CatalogByName(name)
	if !ok {
		t.Fatal("no category " + name)
	}
	return c.Label
}
