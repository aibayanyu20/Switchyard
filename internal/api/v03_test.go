package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

type batchJSON struct {
	Done   []int64 `json:"done"`
	Failed []struct {
		ID    int64  `json:"id"`
		Error string `json:"error"`
	} `json:"failed"`
	Apply   *ApplyResult `json:"apply"`
	Results []struct {
		ID    int64       `json:"id"`
		Check checkResult `json:"check"`
	} `json:"results"`
}

func (b batchJSON) failMap() map[int64]string {
	m := map[int64]string{}
	for _, f := range b.Failed {
		m[f.ID] = f.Error
	}
	return m
}

func (e *testEnv) mkNode(name string) int64 {
	e.t.Helper()
	var nr struct {
		Node struct {
			ID int64 `json:"id"`
		} `json:"node"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{
		"name": name, "outbound": map[string]any{"type": "socks", "server": "192.0.2.1", "server_port": 1080},
	}), 200).json(e.t, &nr)
	return nr.Node.ID
}

func (e *testEnv) mkDevice(body map[string]any) model.Device {
	e.t.Helper()
	var dr struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", body), 200).json(e.t, &dr)
	return dr.Device
}

func (e *testEnv) versionCount() int {
	e.t.Helper()
	vs, err := e.st.ListConfigVersions(context.Background(), 50)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(vs)
}

// ---------------------------------------------------------------------------
// version
// ---------------------------------------------------------------------------

func TestStatusVersion(t *testing.T) {
	e := newAuthedEnv(t)
	var st map[string]any
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &st)
	if st["version"] != "dev" {
		t.Fatalf("default version %v", st["version"])
	}

	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := New(Options{Store: s, Runtime: runtime.New(runtime.Options{Binary: "/nonexistent", WorkDir: dir}), Version: "v0.3.0"})
	if srv.ver != "v0.3.0" {
		t.Fatalf("ver %q", srv.ver)
	}
}

// ---------------------------------------------------------------------------
// batch validation
// ---------------------------------------------------------------------------

func TestBatchValidation(t *testing.T) {
	e := newAuthedEnv(t)
	many := make([]int64, 501)
	for i := range many {
		many[i] = int64(i + 1)
	}
	for _, path := range []string{"/api/nodes/batch", "/api/devices/batch"} {
		for _, body := range []any{
			map[string]any{"ids": []int64{}, "action": "enable"},
			map[string]any{"action": "enable"},
			map[string]any{"ids": many, "action": "delete"},
			map[string]any{"ids": []int64{1}, "action": "explode"},
			map[string]any{"ids": []int64{1}},
			"{bad json",
		} {
			r := e.do("POST", path, body)
			if r.status != 400 {
				t.Fatalf("%s %v: status %d %s", path, body, r.status, r.body)
			}
		}
		// node batch has no "check"
		if path == "/api/nodes/batch" {
			e.mustStatus(e.do("POST", path, map[string]any{"ids": []int64{1}, "action": "check"}), 400)
		}
		// exactly 500 is fine (all unknown)
		var b batchJSON
		e.mustStatus(e.do("POST", path, map[string]any{"ids": many[:500], "action": "disable"}), 200).json(t, &b)
		if len(b.Failed) != 500 || len(b.Done) != 0 || b.Apply != nil {
			t.Fatalf("%s 500 unknown: done %d failed %d apply %v", path, len(b.Done), len(b.Failed), b.Apply)
		}
	}
	// not logged in
	e.mustStatus(e.do("POST", "/api/auth/logout", nil), 204)
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{1}, "action": "enable"}), 401)
}

// ---------------------------------------------------------------------------
// nodes batch
// ---------------------------------------------------------------------------

func TestNodesBatch(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	n1, n2, n3 := e.mkNode("n1"), e.mkNode("n2"), e.mkNode("n3")
	e.mkDevice(map[string]any{"name": "dev 01", "username": "dev-01", "defaultOutbound": "node:" + itoa(n2)})
	e.mkDevice(map[string]any{"name": "dev 02", "username": "dev-02", "defaultOutbound": "direct",
		"rules": []map[string]any{{"match": map[string]any{"domain": []string{"a.com"}}, "outbound": "node:" + itoa(n2)}}})

	// disable: n1, n2 change, 99 unknown, duplicate id counted once
	before := e.versionCount()
	var b batchJSON
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1, 99, n2, n1}, "action": "disable"}), 200).json(t, &b)
	if fmt.Sprint(b.Done) != fmt.Sprint([]int64{n1, n2}) || len(b.Failed) != 1 || b.Failed[0].ID != 99 || b.Failed[0].Error != "不存在" {
		t.Fatalf("disable %+v", b)
	}
	if b.Apply == nil || b.Apply.Status != "skipped" || e.versionCount() != before+1 {
		t.Fatalf("disable apply %+v versions %d->%d", b.Apply, before, e.versionCount())
	}
	for id, want := range map[int64]bool{n1: false, n2: false, n3: true} {
		if n, _ := e.st.GetNode(ctx, id); n.Enabled != want {
			t.Fatalf("node %d enabled=%v", id, n.Enabled)
		}
	}

	// disabling again: done, but nothing changed -> no apply
	before = e.versionCount()
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1}, "action": "disable"}), 200).json(t, &b)
	if len(b.Done) != 1 || b.Apply != nil || e.versionCount() != before {
		t.Fatalf("no-op disable %+v", b)
	}
	if !strings.Contains(string(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1}, "action": "disable"}).body), `"failed":[]`) {
		t.Fatal("failed must be [] not null")
	}

	// enable
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1, n2}, "action": "enable"}), 200).json(t, &b)
	if len(b.Done) != 2 || b.Apply == nil {
		t.Fatalf("enable %+v", b)
	}
	if n, _ := e.st.GetNode(ctx, n1); !n.Enabled {
		t.Fatal("n1 not re-enabled")
	}

	// delete: n2 referenced (default of dev-01 and a rule of dev-02) -> failed,
	// n1 and n3 deleted, 77 unknown; one apply.
	before = e.versionCount()
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1, n2, n3, 77}, "action": "delete"}), 200).json(t, &b)
	fm := b.failMap()
	if fmt.Sprint(b.Done) != fmt.Sprint([]int64{n1, n3}) || len(fm) != 2 || fm[77] != "不存在" ||
		fm[n2] != "被设备 dev-01, dev-02 使用，无法删除" {
		t.Fatalf("delete %+v", b)
	}
	if b.Apply == nil || e.versionCount() != before+1 {
		t.Fatalf("delete apply %+v", b.Apply)
	}
	if _, err := e.st.GetNode(ctx, n1); err == nil {
		t.Fatal("n1 still exists")
	}
	if _, err := e.st.GetNode(ctx, n2); err != nil {
		t.Fatal("n2 deleted")
	}

	// all failed -> no apply
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n2}, "action": "delete"}), 200).json(t, &b)
	if len(b.Done) != 0 || b.Apply != nil {
		t.Fatalf("all failed %+v", b)
	}

	// settings ruleSetDetour reference
	st, _ := e.st.GetSettings(ctx)
	n4 := e.mkNode("n4")
	st.RuleSetDetour = model.NodeRef(n4)
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n4}, "action": "delete"}), 200).json(t, &b)
	if fm := b.failMap(); !strings.Contains(fm[n4], "规则集下载出口") {
		t.Fatalf("detour ref %+v", b)
	}
}

func TestNodeRefMessage(t *testing.T) {
	devs := []model.Device{
		{Username: "b", DefaultOutbound: "node:3"},
		{Username: "a", Rules: []model.Rule{{Outbound: "node:03"}}}, // non-canonical spelling
		{Username: "c", DefaultOutbound: "node:30"},
	}
	if got := nodeRefMessage(3, devs, nil, nil, model.Settings{}); got != "被设备 a, b 使用，无法删除" {
		t.Fatalf("got %q", got)
	}
	if got := nodeRefMessage(3, devs, nil, nil, model.Settings{RuleSetDetour: "node:3"}); got != "被设备 a, b、设置「规则集下载出口」 使用，无法删除" {
		t.Fatalf("got %q", got)
	}
	if got := nodeRefMessage(9, devs, nil, nil, model.Settings{}); got != "" {
		t.Fatalf("got %q", got)
	}
}

// ---------------------------------------------------------------------------
// devices batch
// ---------------------------------------------------------------------------

func TestDevicesBatch(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	d1 := e.mkDevice(map[string]any{"name": "d1"})
	d2 := e.mkDevice(map[string]any{"name": "d2"})
	d3 := e.mkDevice(map[string]any{"name": "d3", "enabled": false})

	before := e.versionCount()
	var b batchJSON
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d1.ID, d2.ID, 404}, "action": "disable"}), 200).json(t, &b)
	if fmt.Sprint(b.Done) != fmt.Sprint([]int64{d1.ID, d2.ID}) || b.failMap()[404] != "不存在" || b.Apply == nil || e.versionCount() != before+1 {
		t.Fatalf("disable %+v", b)
	}
	if d, _ := e.st.GetDevice(ctx, d1.ID); d.Enabled {
		t.Fatal("d1 still enabled")
	}

	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d3.ID, d1.ID}, "action": "enable"}), 200).json(t, &b)
	if len(b.Done) != 2 || b.Apply == nil {
		t.Fatalf("enable %+v", b)
	}
	if d, _ := e.st.GetDevice(ctx, d3.ID); !d.Enabled {
		t.Fatal("d3 not enabled")
	}

	// no-op enable -> no apply
	before = e.versionCount()
	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d1.ID}, "action": "enable"}), 200).json(t, &b)
	if len(b.Done) != 1 || b.Apply != nil || e.versionCount() != before {
		t.Fatalf("no-op enable %+v", b)
	}

	// enable keeps lastCheck / password / rules intact
	if err := e.st.SetDeviceCheck(ctx, d2.ID, &model.DeviceCheck{OK: true, ExitIP: "1.2.3.4"}); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d2.ID}, "action": "enable"}), 200)
	if d, _ := e.st.GetDevice(ctx, d2.ID); !d.Enabled || d.LastCheck == nil || d.Password != d2.Password {
		t.Fatalf("d2 after enable %+v", d)
	}

	b = batchJSON{}
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d1.ID, d3.ID, 0}, "action": "delete"}), 200).json(t, &b)
	if len(b.Done) != 2 || b.failMap()[0] != "不存在" || b.Apply == nil {
		t.Fatalf("delete %+v", b)
	}
	ds, _ := e.st.ListDevices(ctx)
	if len(ds) != 1 || ds[0].ID != d2.ID {
		t.Fatalf("remaining %+v", ds)
	}
}

// Without a running sing-box every check fails per item; unknown and
// disabled devices are reported too. No apply.
func TestDevicesBatchCheckNotRunning(t *testing.T) {
	e := newAuthedEnv(t)
	on := e.mkDevice(map[string]any{"name": "on"})
	off := e.mkDevice(map[string]any{"name": "off", "enabled": false})
	before := e.versionCount()
	var b batchJSON
	r := e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{on.ID, off.ID, 55}, "action": "check"}), 200)
	r.json(t, &b)
	fm := b.failMap()
	if len(b.Done) != 0 || fm[on.ID] != "sing-box 未运行" || fm[off.ID] != "设备已停用" || fm[55] != "不存在" || b.Apply != nil {
		t.Fatalf("check %s", r.body)
	}
	if !strings.Contains(string(r.body), `"results":[]`) || e.versionCount() != before {
		t.Fatalf("results must be [] and no apply: %s", r.body)
	}
	if d, _ := e.st.GetDevice(context.Background(), on.ID); d.LastCheck != nil {
		t.Fatal("not-run check was persisted")
	}
}

// ---------------------------------------------------------------------------
// activity
// ---------------------------------------------------------------------------

// fakeClash serves canned /connections JSON; body is swapped with set.
type fakeClash struct {
	mu     sync.Mutex
	body   string
	status int
	hits   atomic.Int32
	auth   atomic.Value
}

func (f *fakeClash) set(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.mu.Unlock()
}

func (f *fakeClash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	f.auth.Store(r.Header.Get("Authorization"))
	if r.URL.Path != "/connections" {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	st, body := f.status, f.body
	f.mu.Unlock()
	w.WriteHeader(st)
	_, _ = w.Write([]byte(body))
}

// Shape copied from a real sing-box 1.14.6 response.
const connsJSON = `{"connections":[
 {"chains":["direct"],"download":192,"id":"1","metadata":{"destinationIP":"127.0.0.1","destinationPort":"28999","dnsMode":"normal","host":"","network":"tcp","processPath":"","sourceIP":"127.0.0.1","sourcePort":"57525","type":"mixed/in-mixed"},"rule":"auth_user=dev-01 => route(direct)","rulePayload":"","start":"2026-11-28T04:21:22.209195-08:00","upload":78},
 {"chains":["node-3"],"download":1000,"id":"2","metadata":{"destinationIP":"","destinationPort":"443","dnsMode":"normal","host":"a.example.com","network":"tcp","processPath":"","sourceIP":"127.0.0.1","sourcePort":"57526","type":"mixed/in-mixed"},"rule":"network=tcp auth_user=dev-01 domain_suffix=example.com port=443 => route(node-3)","rulePayload":"","start":"2026-11-28T04:21:22.21-08:00","upload":22},
 {"chains":["node-3"],"download":5,"id":"3","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => route(node-3)","upload":6},
 {"chains":["direct"],"download":9,"id":"4","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=[x y] => route(direct)","upload":9},
 {"chains":["direct"],"download":9,"id":"5","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=ghost => route(direct)","upload":9}
],"downloadTotal":0,"uploadTotal":0,"memory":1}`

type activityJSON struct {
	Available   bool       `json:"available"`
	IntervalSec int        `json:"intervalSec"`
	PolledAt    *time.Time `json:"polledAt"`
	Devices     map[string]struct {
		Online      bool       `json:"online"`
		Connections int        `json:"connections"`
		Upload      int64      `json:"upload"`
		Download    int64      `json:"download"`
		LastSeen    *time.Time `json:"lastSeen"`
		UpRate      int64      `json:"upRate"`
		DownRate    int64      `json:"downRate"`
	} `json:"devices"`
}

func newActivityEnv(t *testing.T) (*testEnv, *fakeClash, *atomic.Int64) {
	fc := &fakeClash{status: 200, body: `{"connections":[]}`}
	cs := httptest.NewServer(fc)
	t.Cleanup(cs.Close)
	e := newEnv(t, "/nonexistent/sing-box", strings.TrimPrefix(cs.URL, "http://"))
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 28, 11, 40, 2, 0, time.UTC).UnixNano())
	e.srv.now = func() time.Time { return time.Unix(0, clock.Load()) }
	return e, fc, &clock
}

func TestActivity(t *testing.T) {
	e, fc, clock := newActivityEnv(t)
	e.mkDevice(map[string]any{"name": "d1", "username": "dev-01"})
	e.mkDevice(map[string]any{"name": "d2", "username": "dev_2"})
	e.mkDevice(map[string]any{"name": "d3", "username": "dev-3"})

	get := func() activityJSON {
		var a activityJSON
		e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
		return a
	}

	// Never polled: unavailable, empty map (not null). The poller is not
	// started by New, so no request has reached the fake.
	r := e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200)
	if !strings.Contains(string(r.body), `"available":false`) || !strings.Contains(string(r.body), `"devices":{}`) {
		t.Fatalf("before poll %s", r.body)
	}
	if fc.hits.Load() != 0 {
		t.Fatal("poller ran without being started")
	}

	fc.set(200, connsJSON)
	e.srv.pollActivity(context.Background())
	if fc.auth.Load() != "Bearer s3cret" {
		t.Fatalf("auth header %v", fc.auth.Load())
	}
	a := get()
	if !a.Available || len(a.Devices) != 2 {
		t.Fatalf("after poll %+v", a)
	}
	d1 := a.Devices["dev-01"]
	if !d1.Online || d1.Connections != 2 || d1.Upload != 100 || d1.Download != 1192 || d1.LastSeen == nil ||
		!d1.LastSeen.Equal(time.Unix(0, clock.Load())) {
		t.Fatalf("dev-01 %+v", d1)
	}
	if d2 := a.Devices["dev_2"]; !d2.Online || d2.Connections != 1 || d2.Upload != 6 || d2.Download != 5 {
		t.Fatalf("dev_2 %+v", d2)
	}
	if _, ok := a.Devices["dev-3"]; ok {
		t.Fatal("never-seen device present")
	}
	if _, ok := a.Devices["ghost"]; ok {
		t.Fatal("unknown username reported")
	}

	// dev-01 closes its connections; still online within 5 minutes.
	fc.set(200, `{"connections":[{"rule":"auth_user=dev_2 => route(node-3)","upload":1,"download":2}]}`)
	seen := time.Unix(0, clock.Load())
	clock.Add(int64(4 * time.Minute))
	e.srv.pollActivity(context.Background())
	a = get()
	if d1 := a.Devices["dev-01"]; !d1.Online || d1.Connections != 0 || d1.Upload != 0 || !d1.LastSeen.Equal(seen) {
		t.Fatalf("dev-01 after close %+v", d1)
	}
	if d2 := a.Devices["dev_2"]; !d2.LastSeen.Equal(time.Unix(0, clock.Load())) || d2.Upload != 1 {
		t.Fatalf("dev_2 lastSeen not refreshed %+v", d2)
	}
	// ... and offline after 5 minutes, but still present with lastSeen.
	clock.Add(int64(61 * time.Second))
	a = get()
	if d1, ok := a.Devices["dev-01"]; !ok || d1.Online || !d1.LastSeen.Equal(seen) {
		t.Fatalf("dev-01 after grace %+v", d1)
	}
	if !a.Devices["dev_2"].Online {
		t.Fatal("dev_2 with live connection must be online")
	}

	// Clash API errors -> unavailable, lastSeen kept for the next success.
	fc.set(500, "boom")
	e.srv.pollActivity(context.Background())
	if a = get(); a.Available || len(a.Devices) != 0 {
		t.Fatalf("after 500 %+v", a)
	}
	fc.set(200, "not json")
	e.srv.pollActivity(context.Background())
	if a = get(); a.Available {
		t.Fatal("bad json must be unavailable")
	}
	fc.set(200, `{"connections":[]}`)
	e.srv.pollActivity(context.Background())
	if a = get(); !a.Available || !a.Devices["dev-01"].LastSeen.Equal(seen) {
		t.Fatalf("recovered %+v", a)
	}

	// Connections none of which carry an auth_user -> the format is not
	// understood: unavailable.
	fc.set(200, `{"connections":[{"rule":"final","upload":1},{"rule":"","upload":1}]}`)
	e.srv.pollActivity(context.Background())
	if a = get(); a.Available || len(a.Devices) != 0 {
		t.Fatalf("unattributable %+v", a)
	}

	// Renamed / deleted device: its old username disappears.
	ds, _ := e.st.ListDevices(context.Background())
	for _, d := range ds {
		if d.Username == "dev-01" {
			e.mustStatus(e.do("DELETE", "/api/devices/"+itoa(d.ID), nil), 200)
		}
	}
	fc.set(200, `{"connections":[]}`)
	e.srv.pollActivity(context.Background())
	if a = get(); !a.Available {
		t.Fatal("not available")
	} else if _, ok := a.Devices["dev-01"]; ok {
		t.Fatal("deleted device still reported")
	}
}

// v0.16 live speed through the API: first poll rate 0, then byte deltas per
// second over the poll window; a failed poll resets the window; intervalSec
// and polledAt are reported.
func TestActivityRates(t *testing.T) {
	e, fc, clock := newActivityEnv(t)
	e.mkDevice(map[string]any{"name": "d1", "username": "dev-01"})
	e.mkDevice(map[string]any{"name": "d2", "username": "dev_2"})
	get := func() activityJSON {
		var a activityJSON
		e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
		return a
	}
	if a := get(); a.PolledAt != nil || a.IntervalSec != 10 {
		t.Fatalf("before poll polledAt=%v intervalSec=%d", a.PolledAt, a.IntervalSec)
	}
	r := e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200)
	if !strings.Contains(string(r.body), `"polledAt":null`) {
		t.Fatalf("polledAt must be null before the first poll: %s", r.body)
	}

	fc.set(200, connsJSON)
	e.srv.pollActivity(context.Background())
	a := get()
	if d := a.Devices["dev-01"]; d.UpRate != 0 || d.DownRate != 0 {
		t.Fatalf("first poll must have rate 0: %+v", d)
	}
	first := time.Unix(0, clock.Load())
	if a.PolledAt == nil || !a.PolledAt.Equal(first) {
		t.Fatalf("polledAt %v want %v", a.PolledAt, first)
	}

	// +10 s: dev-01 conn 1 +100/+1000, conn 2 +0/+2000 → 10 / 300 B/s;
	// dev_2 conn 3 closed, new conn 9 50/80 → 5 / 8 B/s.
	clock.Add(int64(10 * time.Second))
	fc.set(200, `{"connections":[
 {"chains":["direct"],"id":"1","rule":"auth_user=dev-01 => route(direct)","upload":178,"download":1192},
 {"chains":["node-3"],"id":"2","rule":"auth_user=dev-01 => route(node-3)","upload":22,"download":3000},
 {"chains":["node-3"],"id":"9","rule":"auth_user=dev_2 => route(node-3)","upload":50,"download":80}]}`)
	e.srv.pollActivity(context.Background())
	a = get()
	if d := a.Devices["dev-01"]; d.UpRate != 10 || d.DownRate != 300 {
		t.Fatalf("dev-01 rate %+v", d)
	}
	if d := a.Devices["dev_2"]; d.UpRate != 5 || d.DownRate != 8 {
		t.Fatalf("dev_2 rate %+v", d)
	}
	if !a.PolledAt.Equal(time.Unix(0, clock.Load())) {
		t.Fatalf("polledAt not advanced %v", a.PolledAt)
	}

	// Failure resets the rate window; polledAt keeps the last success.
	last := time.Unix(0, clock.Load())
	clock.Add(int64(2 * time.Second))
	fc.set(500, "boom")
	e.srv.pollActivity(context.Background())
	if a = get(); a.Available || a.PolledAt == nil || !a.PolledAt.Equal(last) {
		t.Fatalf("after failure %+v", a)
	}
	clock.Add(int64(2 * time.Second))
	fc.set(200, `{"connections":[{"chains":["direct"],"id":"1","rule":"auth_user=dev-01 => route(direct)","upload":5000,"download":9000}]}`)
	e.srv.pollActivity(context.Background())
	if d := get().Devices["dev-01"]; d.UpRate != 0 || d.DownRate != 0 || d.Connections != 1 {
		t.Fatalf("first poll after a failure must have rate 0: %+v", d)
	}
	// No live connections → rate 0 (online within the grace period).
	clock.Add(int64(2 * time.Second))
	fc.set(200, `{"connections":[]}`)
	e.srv.pollActivity(context.Background())
	if d := get().Devices["dev-01"]; !d.Online || d.UpRate != 0 || d.DownRate != 0 {
		t.Fatalf("idle device %+v", d)
	}
}

// Rate math on the tracker: closed connections, counter resets, id-less
// connections, sub-second windows and a frozen clock.
func TestActivityRateMath(t *testing.T) {
	a := newActivityTracker()
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	conn := func(id string, up, down int64) clashConnection {
		return clashConnection{ID: id, Rule: "auth_user=u1 => route(direct)", Upload: up, Download: down}
	}
	rate := func(now time.Time) (int64, int64) {
		_, m := a.snapshot(now, nil)
		return m["u1"].UpRate, m["u1"].DownRate
	}
	a.record(t0, []clashConnection{conn("a", 1000, 1000), conn("b", 500, 500), conn("", 7, 7)})
	if up, down := rate(t0); up != 0 || down != 0 {
		t.Fatalf("first poll %d/%d", up, down)
	}
	// 2 s later: a +200/+4000; b closed (gone, not negative); c new 100/0;
	// the id-less connection is never rated.
	t1 := t0.Add(2 * time.Second)
	a.record(t1, []clashConnection{conn("a", 1200, 5000), conn("c", 100, 0), conn("", 900, 900)})
	if up, down := rate(t1); up != 150 || down != 2000 {
		t.Fatalf("delta poll %d/%d want 150/2000", up, down)
	}
	// Counter reset (a went backwards) counts as 0, not negative.
	t2 := t1.Add(time.Second)
	a.record(t2, []clashConnection{conn("a", 10, 10), conn("c", 300, 50)})
	if up, down := rate(t2); up != 200 || down != 50 {
		t.Fatalf("reset poll %d/%d want 200/50", up, down)
	}
	// Then a grows again from its reset value.
	t3 := t2.Add(500 * time.Millisecond)
	a.record(t3, []clashConnection{conn("a", 60, 10), conn("c", 300, 50)})
	if up, down := rate(t3); up != 100 || down != 0 {
		t.Fatalf("half-second window %d/%d want 100/0", up, down)
	}
	// A frozen clock (elapsed 0) reports 0 instead of dividing by zero.
	a.record(t3, []clashConnection{conn("a", 9999, 9999)})
	if up, down := rate(t3); up != 0 || down != 0 {
		t.Fatalf("zero window %d/%d", up, down)
	}
	// Bytes are summed per device before dividing, so many small
	// connections are not truncated to 0 each.
	t4 := t3.Add(10 * time.Second)
	many := []clashConnection{conn("a", 9999, 9999)}
	for i := range 10 {
		many = append(many, conn("m"+itoa(int64(i)), 5, 9))
	}
	a.record(t4, many)
	if up, down := rate(t4); up != 5 || down != 9 {
		t.Fatalf("summed small conns %d/%d want 5/9", up, down)
	}
}

func TestActivityClashDown(t *testing.T) {
	e := newAuthedEnv(t) // clash 127.0.0.1:1: nothing listens
	e.srv.pollActivity(context.Background())
	var a activityJSON
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
	if a.Available || a.Devices == nil || len(a.Devices) != 0 {
		t.Fatalf("%+v", a)
	}
}

func TestRunActivityPoller(t *testing.T) {
	e, fc, _ := newActivityEnv(t)
	e.srv.activityEvery = 10 * time.Millisecond
	fc.set(200, connsJSON)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunActivityPoller(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for fc.hits.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("poller did not poll repeatedly")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// concurrent reads while polling (race detector)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				e.srv.act.snapshot(time.Now(), nil)
			}
		}()
	}
	wg.Wait()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("poller did not stop on cancel")
	}
	hits := fc.hits.Load()
	time.Sleep(50 * time.Millisecond)
	if fc.hits.Load() != hits {
		t.Fatal("poller kept running after cancel")
	}
}

func TestUserFromRule(t *testing.T) {
	cases := map[string]string{
		"auth_user=dev-01 => route(direct)":                                         "dev-01",
		"network=tcp auth_user=dev-01 domain=localhost port=28999 => route(node-3)": "dev-01",
		"inbound=in-mixed auth_user=a_b rule_set=[geosite-cn] => reject":            "a_b",
		"auth_user=[a b] => route(direct)":                                          "",
		"final":                                                                     "",
		"":                                                                          "",
		"xauth_user=dev-01 => route(direct)":                                        "",
		"auth_user=Dev => route(direct)":                                            "",
		"auth_user=dev-01":                                                          "dev-01",
	}
	for in, want := range cases {
		got, ok := userFromRule(in)
		if got != want || ok != (want != "") {
			t.Errorf("userFromRule(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

// Activity JSON must be keyed by username and use the documented field names.
func TestActivityJSONShape(t *testing.T) {
	a := newActivityTracker()
	now := time.Date(2026, 11, 28, 11, 40, 2, 0, time.UTC)
	a.record(now, []clashConnection{{Rule: "auth_user=dev-01 => route(direct)", Upload: 1024, Download: 20480}})
	avail, m := a.snapshot(now, nil)
	b, _ := json.Marshal(map[string]any{"available": avail, "devices": m})
	want := `{"available":true,"devices":{"dev-01":{"online":true,"connections":1,"upload":1024,"download":20480,"lastSeen":"2026-11-28T11:40:02Z",` +
		`"proxyConnections":1,"gatewayConnections":0,"sourceIp":"","gatewayLastSeen":null,` + // v0.5 fields
		`"upRate":0,"downRate":0}}}` // v0.16 live speed`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}
