package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
)

// ---------------------------------------------------------------------------
// fake Clash API
// ---------------------------------------------------------------------------

type fakeClashAPI struct {
	mu      sync.Mutex
	delay   map[string]bool     // tag → test succeeds (missing = fails)
	ms      map[string]int      // tag → latency (missing = 120)
	now     map[string]string   // selector → current member
	members map[string][]string // selector → members
	down    bool                // every request fails at the transport level
	puts    []string            // "group=member"
	srv     *httptest.Server
}

func newFakeClashAPI(t *testing.T) *fakeClashAPI {
	f := &fakeClashAPI{delay: map[string]bool{}, ms: map[string]int{}, now: map[string]string{}, members: map[string][]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeClashAPI) addr() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakeClashAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		if hj, ok := w.(http.Hijacker); ok {
			c, _, _ := hj.Hijack()
			c.Close()
		}
		return
	}
	if r.Header.Get("Authorization") != "Bearer s3cret" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/proxies/")
	if tag, ok := strings.CutSuffix(path, "/delay"); ok {
		if f.delay[tag] {
			ms := f.ms[tag]
			if ms == 0 {
				ms = 120
			}
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": ms})
			return
		}
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = io.WriteString(w, `{"message":"An error occurred in the delay test"}`)
		return
	}
	mem, ok := f.members[path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"Resource not found"}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "Selector", "name": path, "now": f.now[path], "all": mem})
	case http.MethodPut:
		var b struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		if !slices.Contains(mem, b.Name) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.now[path] = b.Name
		f.puts = append(f.puts, path+"="+b.Name)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakeClashAPI) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeClashAPI) cur(group string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now[group]
}

func (f *fakeClashAPI) putCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.puts)
}

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuf) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

// foEnv: an authed env whose runtime talks to a fake Clash API, three nodes,
// and one failover group [n1, n2, n3] registered with the controller.
type foEnv struct {
	*testEnv
	clash *fakeClashAPI
	log   *syncBuf
	nodes []model.Node
	group compiler.FailoverGroup
	tags  []string
}

func newFoEnv(t *testing.T) *foEnv {
	clash := newFakeClashAPI(t)
	e := newEnv(t, "/nonexistent/sing-box", clash.addr())
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	lb := &syncBuf{}
	e.srv.log = slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ns, err := e.st.CreateNodes(context.Background(), []model.Node{
		{Name: "香港01", Outbound: json.RawMessage(`{"type":"socks","server":"10.0.0.1","server_port":1080}`), Enabled: true},
		{Name: "香港02", Outbound: json.RawMessage(`{"type":"socks","server":"10.0.0.2","server_port":1080}`), Enabled: true},
		{Name: "日本01", Outbound: json.RawMessage(`{"type":"socks","server":"10.0.0.3","server_port":1080}`), Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	members := []model.OutboundRef{model.NodeRef(ns[0].ID), model.NodeRef(ns[1].ID), model.NodeRef(ns[2].ID)}
	g := compiler.FailoverGroup{Tag: compiler.FailoverTag(members), Members: members}
	var tags []string
	for _, m := range members {
		tags = append(tags, compiler.OutboundTag(m))
	}
	clash.set(func() {
		clash.members[g.Tag] = tags
		clash.now[g.Tag] = tags[0]
		for _, tag := range tags {
			clash.delay[tag] = true
		}
	})
	e.srv.fo.setGroups([]compiler.FailoverGroup{g})
	return &foEnv{testEnv: e, clash: clash, log: lb, nodes: ns, group: g, tags: tags}
}

func (e *foEnv) tick() { e.srv.failoverTick(context.Background()) }

// warm runs the two ticks that take fresh (unknown) members to up.
func (e *foEnv) warm() { e.tick(); e.tick() }

func (e *foEnv) setDelay(i int, ok bool) {
	e.clash.set(func() { e.clash.delay[e.tags[i]] = ok })
}

func (e *foEnv) wantNow(i int) {
	e.t.Helper()
	if got := e.clash.cur(e.group.Tag); got != e.tags[i] {
		e.t.Fatalf("selector on %q, want %q", got, e.tags[i])
	}
}

func (e *foEnv) status() failoverGroupStatus {
	e.t.Helper()
	var body struct {
		IntervalSec int                   `json:"intervalSec"`
		Groups      []failoverGroupStatus `json:"groups"`
	}
	e.mustStatus(e.do("GET", "/api/failover", nil), 200).json(e.t, &body)
	if body.IntervalSec != 20 || len(body.Groups) != 1 {
		e.t.Fatalf("status %+v", body)
	}
	return body.Groups[0]
}

// ---------------------------------------------------------------------------
// controller
// ---------------------------------------------------------------------------

func TestFailoverOrderedSwitchAndBack(t *testing.T) {
	e := newFoEnv(t)
	e.warm() // all up
	e.wantNow(0)
	if e.clash.putCount() != 0 {
		t.Fatal("no switch expected while the primary is up")
	}
	st := e.status()
	if st.ActiveIndex != 0 || st.Active != e.group.Members[0] || st.AllDown || st.Since == nil ||
		st.Key != string(e.group.Members[0])+","+string(e.group.Members[1])+","+string(e.group.Members[2]) {
		t.Fatalf("status %+v", st)
	}
	for _, h := range st.Health {
		if h.State != "up" || h.LatencyMs != 120 || h.CheckedAt == nil {
			t.Fatalf("health %+v", h)
		}
	}

	// One failure: no switch (hysteresis).
	e.setDelay(0, false)
	e.tick()
	e.wantNow(0)
	// Second failure: fail over to 备用1.
	e.tick()
	e.wantNow(1)
	if l := e.log.String(); !strings.Contains(l, "failover: switched") || !strings.Contains(l, "reason=主节点不可用") ||
		!strings.Contains(l, "to=node:") {
		t.Fatalf("log %s", l)
	}
	st = e.status()
	if st.ActiveIndex != 1 || st.Health[0].State != "down" || st.Health[0].LatencyMs != -1 || st.Health[0].Error == "" {
		t.Fatalf("status after failover %+v", st)
	}

	// Primary recovers: one success is not enough.
	e.setDelay(0, true)
	e.tick()
	e.wantNow(1)
	e.log.Reset()
	e.tick()
	e.wantNow(0)
	if !strings.Contains(e.log.String(), "已恢复，切回更高优先级") {
		t.Fatalf("log %s", e.log.String())
	}
}

func TestFailoverAllDownStaysOnPrimary(t *testing.T) {
	e := newFoEnv(t)
	e.tick()
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(1)
	e.setDelay(1, false)
	e.setDelay(2, false)
	e.tick()
	e.wantNow(1) // one failure each: the backups are still up
	e.log.Reset()
	e.tick()
	e.wantNow(0) // everything down: back on the primary, never direct
	st := e.status()
	if !st.AllDown || st.ActiveIndex != 0 {
		t.Fatalf("status %+v", st)
	}
	if !strings.Contains(e.log.String(), "all members down, staying on primary") {
		t.Fatalf("log %s", e.log.String())
	}
	// logged once per episode
	e.log.Reset()
	e.tick()
	if strings.Contains(e.log.String(), "all members down") {
		t.Fatal("all-down warning repeated")
	}
	// 备用2 recovers (2 good checks): it is the best healthy member
	e.setDelay(2, true)
	e.tick()
	e.tick()
	e.wantNow(2)
}

// Regression: a fresh member (unknown health: after a restart, an adopted
// sing-box, a newly added backup) is not switched on by a single failure.
func TestFailoverUnknownNeedsTwoResults(t *testing.T) {
	e := newFoEnv(t)
	e.setDelay(0, false) // one blip right after the start
	e.tick()
	e.wantNow(0)
	if e.clash.putCount() != 0 || e.status().Health[0].State != "unknown" {
		t.Fatalf("one failure of an unknown primary switched: puts=%d %+v", e.clash.putCount(), e.status())
	}
	e.setDelay(0, true) // it was a blip
	e.tick()
	e.tick()
	e.wantNow(0)
	if e.clash.putCount() != 0 || e.status().Health[0].State != "up" {
		t.Fatalf("puts=%d %+v", e.clash.putCount(), e.status())
	}

	// A really dead primary still fails over after two failures.
	e2 := newFoEnv(t)
	e2.setDelay(0, false)
	e2.tick()
	e2.wantNow(0)
	e2.tick()
	e2.wantNow(1)

	// After a restart the cache file restored 备用1: it is kept until the
	// primary has proven itself up, not switched on the first success.
	e3 := newFoEnv(t)
	e3.clash.set(func() { e3.clash.now[e3.group.Tag] = e3.tags[1] })
	e3.tick()
	e3.wantNow(1)
	e3.tick()
	e3.wantNow(0)
	if e3.clash.putCount() != 1 {
		t.Fatalf("puts %d", e3.clash.putCount())
	}
}

// Regression: the switch back to a dead primary when every member is down
// is not logged as a recovery.
func TestFailoverAllDownReason(t *testing.T) {
	e := newFoEnv(t)
	e.warm()
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(1)
	e.setDelay(1, false)
	e.setDelay(2, false)
	e.tick()
	e.log.Reset()
	e.tick()
	e.wantNow(0)
	l := e.log.String()
	if strings.Contains(l, "已恢复") || !strings.Contains(l, "reason=所有节点都不可用，回到主节点") {
		t.Fatalf("log %s", l)
	}
	if st := e.status(); !st.AllDown {
		t.Fatalf("status %+v", st)
	}
}

func TestFailoverSkipsDisabledBackup(t *testing.T) {
	e := newFoEnv(t)
	n := e.nodes[1]
	n.Enabled = false
	if _, err := e.st.UpdateNode(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	e.tick()
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(2) // 备用1 is disabled: 备用2
	// a disabled primary keeps its meaning
	p := e.nodes[0]
	p.Enabled = false
	if _, err := e.st.UpdateNode(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	e.setDelay(0, true)
	e.tick()
	e.tick()
	e.wantNow(0)
}

func TestFailoverTransportErrorLeavesStateAlone(t *testing.T) {
	e := newFoEnv(t)
	e.warm()
	e.setDelay(0, false)
	e.tick() // failRun 1
	before := e.status()
	e.clash.set(func() { e.clash.down = true })
	e.tick()
	e.tick()
	e.clash.set(func() { e.clash.down = false })
	after := e.status()
	if after.Health[0].State != "up" || *after.Health[0].CheckedAt != *before.Health[0].CheckedAt {
		t.Fatalf("transport errors changed health: %+v → %+v", before.Health[0], after.Health[0])
	}
	e.wantNow(0)
	e.tick() // second real failure
	e.wantNow(1)
}

func TestFailoverCorrectsRestoredSelector(t *testing.T) {
	e := newFoEnv(t)
	e.tick()
	// sing-box restarted and its cache file restored 备用2
	e.clash.set(func() { e.clash.now[e.group.Tag] = e.tags[2] })
	e.log.Reset()
	e.tick()
	e.wantNow(0)
	if !strings.Contains(e.log.String(), "同步运行状态") {
		t.Fatalf("log %s", e.log.String())
	}
	// failed over, then sing-box restarts with the default (primary) while
	// the primary is still down: corrected within one tick, health kept
	// across the apply that restarted it.
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(1)
	e.srv.fo.setGroups([]compiler.FailoverGroup{e.group})
	e.clash.set(func() { e.clash.now[e.group.Tag] = e.tags[0] })
	e.tick()
	e.wantNow(1)
}

func TestFailoverMissingGroupSkipped(t *testing.T) {
	e := newFoEnv(t)
	other := []model.OutboundRef{e.group.Members[1], e.group.Members[0]}
	gone := compiler.FailoverGroup{Tag: compiler.FailoverTag(other), Members: other}
	e.srv.fo.setGroups([]compiler.FailoverGroup{e.group, gone})
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(1) // the existing group still switches
	var body struct {
		Groups []failoverGroupStatus `json:"groups"`
	}
	e.mustStatus(e.do("GET", "/api/failover", nil), 200).json(t, &body)
	if len(body.Groups) != 2 {
		t.Fatalf("groups %+v", body.Groups)
	}
	for _, g := range body.Groups {
		if g.Tag == gone.Tag && (g.Active != "" || g.ActiveIndex != -1 || g.Since != nil) {
			t.Fatalf("missing group must stay unknown: %+v", g)
		}
	}
}

func TestFailoverStatusEmpty(t *testing.T) {
	e := newAuthedEnv(t)
	r := e.mustStatus(e.do("GET", "/api/failover", nil), 200)
	if !bytes.Contains(r.body, []byte(`"groups":[]`)) || !bytes.Contains(r.body, []byte(`"intervalSec":20`)) {
		t.Fatalf("body %s", r.body)
	}
	// unknown member health renders as unknown / -1 / null
	n := model.NodeRef(1)
	g := compiler.FailoverGroup{Tag: compiler.FailoverTag([]model.OutboundRef{n, model.NodeRef(2)}), Members: []model.OutboundRef{n, model.NodeRef(2)}}
	e.srv.fo.setGroups([]compiler.FailoverGroup{g})
	r = e.mustStatus(e.do("GET", "/api/failover", nil), 200)
	for _, want := range []string{`"active":""`, `"activeIndex":-1`, `"since":null`, `"state":"unknown"`, `"latencyMs":-1`, `"checkedAt":null`, `"key":"node:1,node:2"`} {
		if !bytes.Contains(r.body, []byte(want)) {
			t.Fatalf("missing %s in %s", want, r.body)
		}
	}
}

func TestRunFailoverLoop(t *testing.T) {
	e := newFoEnv(t)
	e.setDelay(0, false) // unknown → down after two results
	e.srv.fo.first, e.srv.fo.interval, e.srv.fo.settle = 5*time.Millisecond, 5*time.Millisecond, 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunFailover(ctx); close(done) }()
	e.srv.fo.kick()
	deadline := time.Now().Add(5 * time.Second)
	for e.clash.cur(e.group.Tag) != e.tags[1] {
		if time.Now().After(deadline) {
			t.Fatal("loop never switched")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

// ---------------------------------------------------------------------------
// apply hook + REST bodies
// ---------------------------------------------------------------------------

func mkNodes(t *testing.T, e *testEnv, n int) []model.Node {
	t.Helper()
	var in []model.Node
	for i := 0; i < n; i++ {
		in = append(in, model.Node{Name: "n" + itoa(int64(i+1)),
			Outbound: json.RawMessage(`{"type":"socks","server":"10.0.0.` + itoa(int64(i+1)) + `","server_port":1080}`), Enabled: true})
	}
	ns, err := e.st.CreateNodes(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return ns
}

type deviceResp struct {
	Device struct {
		ID              int64               `json:"id"`
		DefaultOutbound model.OutboundRef   `json:"defaultOutbound"`
		BackupOutbounds []model.OutboundRef `json:"backupOutbounds"`
		Rules           []json.RawMessage   `json:"rules"`
	} `json:"device"`
	Apply ApplyResult `json:"apply"`
}

func wantProblem(t *testing.T, r resp, sub string) {
	t.Helper()
	var eb errorBody
	r.json(t, &eb)
	if !strings.Contains(eb.Error+"\n"+strings.Join(eb.Problems, "\n"), sub) {
		t.Fatalf("want %q in %s", sub, r.body)
	}
}

func TestDeviceBackupOutboundsAPI(t *testing.T) {
	e := newAuthedEnv(t)
	ns := mkNodes(t, e, 3)
	n1, n2, n3 := model.NodeRef(ns[0].ID), model.NodeRef(ns[1].ID), model.NodeRef(ns[2].ID)

	// create without the key: [] (always present in JSON)
	var dr deviceResp
	r := e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "plain", "defaultOutbound": string(n1)}), 200)
	r.json(t, &dr)
	if dr.Device.BackupOutbounds == nil || len(dr.Device.BackupOutbounds) != 0 || !bytes.Contains(r.body, []byte(`"backupOutbounds":[]`)) {
		t.Fatalf("create: %s", r.body)
	}
	if len(e.srv.fo.snapshotGroups()) != 0 {
		t.Fatal("no backups → no groups")
	}

	// create with backups: applied ("skipped" without sing-box) → groups
	dr = deviceResp{}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "tv", "defaultOutbound": string(n1),
		"backupOutbounds": []string{" " + string(n2) + " ", string(n3)}}), 200).json(t, &dr)
	if !slices.Equal(dr.Device.BackupOutbounds, []model.OutboundRef{n2, n3}) || dr.Apply.Status != "skipped" {
		t.Fatalf("create with backups: %+v", dr)
	}
	groups := e.srv.fo.snapshotGroups()
	if len(groups) != 1 || !slices.Equal(groups[0].Members, []model.OutboundRef{n1, n2, n3}) {
		t.Fatalf("groups after apply: %+v", groups)
	}
	id := itoa(dr.Device.ID)

	// strict validation of a present list (400, device default label)
	bad := []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"name": "tv", "defaultOutbound": "direct", "backupOutbounds": []string{string(n2)}}, "设备 tv 默认出口: 只有走节点（或中转机）时才能设置备用节点"},
		{map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{string(n2), string(n2)}}, "备用节点 2 与备用节点 1 重复"},
		{map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{string(n1)}}, "备用节点 1 和主节点相同"},
		{map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{"block"}}, "只能选节点或中转机"},
		{map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{"node:999"}}, "备用节点 1 引用的节点 #999 不存在"},
		{map[string]any{"name": "tv", "enabled": false, "defaultOutbound": string(n1), "backupOutbounds": []string{"direct"}}, "只能选节点或中转机"},
	}
	for _, b := range bad {
		wantProblem(t, e.mustStatus(e.do("PUT", "/api/devices/"+id, b.body), 400), b.want)
	}

	// absent on update: kept, then sanitized against the new default
	dr = deviceResp{}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv", "defaultOutbound": string(n1)}), 200).json(t, &dr)
	if !slices.Equal(dr.Device.BackupOutbounds, []model.OutboundRef{n2, n3}) {
		t.Fatalf("kept: %+v", dr.Device.BackupOutbounds)
	}
	dr = deviceResp{}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv", "defaultOutbound": string(n2)}), 200).json(t, &dr)
	if !slices.Equal(dr.Device.BackupOutbounds, []model.OutboundRef{n3}) {
		t.Fatalf("new primary dropped from backups: %+v", dr.Device.BackupOutbounds)
	}
	dr = deviceResp{}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv", "defaultOutbound": "direct"}), 200).json(t, &dr)
	if dr.Device.BackupOutbounds == nil || len(dr.Device.BackupOutbounds) != 0 {
		t.Fatalf("全部直连 clears backups: %+v", dr.Device.BackupOutbounds)
	}
	if len(e.srv.fo.snapshotGroups()) != 0 {
		t.Fatal("groups not cleared after apply")
	}
	// present [] replaces
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{string(n2)}}), 200)
	// effective-rules carries the default's 备用节点 (the 生效规则预览 default row)
	r = e.mustStatus(e.do("GET", "/api/devices/"+id+"/effective-rules", nil), 200)
	if !bytes.Contains(r.body, []byte(`"backupOutbounds":["`+string(n2)+`"]`)) {
		t.Fatalf("effective-rules: %s", r.body)
	}
	dr = deviceResp{}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv", "defaultOutbound": string(n1), "backupOutbounds": []string{}}), 200).json(t, &dr)
	if len(dr.Device.BackupOutbounds) != 0 {
		t.Fatalf("[] must clear: %+v", dr.Device.BackupOutbounds)
	}
	// GET always carries the key
	r = e.mustStatus(e.do("GET", "/api/devices/"+id, nil), 200)
	if !bytes.Contains(r.body, []byte(`"backupOutbounds":[]`)) {
		t.Fatalf("get: %s", r.body)
	}
	// effective-rules omits it without backups (unchanged body)
	r = e.mustStatus(e.do("GET", "/api/devices/"+id+"/effective-rules", nil), 200)
	if bytes.Contains(r.body, []byte(`backupOutbounds`)) {
		t.Fatalf("effective-rules: %s", r.body)
	}
}

func TestRuleBackupsAPI(t *testing.T) {
	e := newAuthedEnv(t)
	ns := mkNodes(t, e, 3)
	n1, n2, n3 := model.NodeRef(ns[0].ID), model.NodeRef(ns[1].ID), model.NodeRef(ns[2].ID)
	var dr deviceResp
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "pc", "defaultOutbound": string(n1)}), 200).json(t, &dr)
	id := itoa(dr.Device.ID)
	rule := func(out model.OutboundRef, backups []model.OutboundRef, enabled bool) map[string]any {
		m := map[string]any{"enabled": enabled, "match": map[string]any{"domainSuffix": []string{"example.com"}}, "outbound": out}
		if backups != nil {
			m["backups"] = backups
		}
		return m
	}

	// device rules
	r := e.mustStatus(e.do("PUT", "/api/devices/"+id+"/rules", map[string]any{"rules": []any{
		rule(n1, []model.OutboundRef{n2, n3}, true), rule("direct", nil, true), rule(n2, []model.OutboundRef{}, true)}}), 200)
	dr = deviceResp{}
	r.json(t, &dr)
	var r0, r1, r2 model.Rule
	_ = json.Unmarshal(dr.Device.Rules[0], &r0)
	_ = json.Unmarshal(dr.Device.Rules[1], &r1)
	_ = json.Unmarshal(dr.Device.Rules[2], &r2)
	if !slices.Equal(r0.Backups, []model.OutboundRef{n2, n3}) || bytes.Contains(dr.Device.Rules[1], []byte("backups")) ||
		bytes.Contains(dr.Device.Rules[2], []byte("backups")) {
		t.Fatalf("device rules: %s", r.body)
	}
	if g := e.srv.fo.snapshotGroups(); len(g) != 1 || !slices.Equal(g[0].Members, []model.OutboundRef{n1, n2, n3}) {
		t.Fatalf("groups %+v", g)
	}
	// disabled rules are validated too
	wantProblem(t, e.mustStatus(e.do("PUT", "/api/devices/"+id+"/rules", map[string]any{"rules": []any{
		rule("direct", []model.OutboundRef{n2}, false)}}), 400), "设备 pc 规则 #1: 只有走节点（或中转机）时才能设置备用节点")

	// node rules
	wantProblem(t, e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(ns[0].ID)+"/rules", map[string]any{"rules": []any{
		rule(n1, []model.OutboundRef{n1}, false)}}), 400), "备用节点 1 和主节点相同")
	var nr struct {
		Node model.Node `json:"node"`
	}
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(ns[0].ID)+"/rules", map[string]any{"rules": []any{
		rule(n2, []model.OutboundRef{n3}, true)}}), 200).json(t, &nr)
	if !slices.Equal(nr.Node.Rules[0].Backups, []model.OutboundRef{n3}) {
		t.Fatalf("node rules %+v", nr.Node.Rules)
	}

	// global rules
	wantProblem(t, e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		rule(n1, []model.OutboundRef{"relay:77"}, true)}}), 400), "备用节点 1 引用的中转机 #77 不存在")
	var gr struct {
		Rules []model.Rule `json:"rules"`
	}
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		rule(n3, []model.OutboundRef{n1}, true)}}), 200).json(t, &gr)
	if !slices.Equal(gr.Rules[0].Backups, []model.OutboundRef{n1}) {
		t.Fatalf("global rules %+v", gr.Rules)
	}

	// explain: the matched rule's backups
	var ex compiler.ExplainResult
	e.mustStatus(e.do("POST", "/api/devices/"+id+"/explain", map[string]any{"target": "www.example.com"}), 200).json(t, &ex)
	if ex.Outbound != n1 || !slices.Equal(ex.Backups, []model.OutboundRef{n2, n3}) {
		t.Fatalf("explain %+v", ex)
	}
}

func TestDeleteNodeUsedOnlyAsBackup(t *testing.T) {
	e := newAuthedEnv(t)
	ns := mkNodes(t, e, 3)
	n1, n2, n3 := model.NodeRef(ns[0].ID), model.NodeRef(ns[1].ID), model.NodeRef(ns[2].ID)
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "tv", "username": "tv", "defaultOutbound": string(n1),
		"backupOutbounds": []string{string(n2)}}), 200)
	r := e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(ns[1].ID), nil), 409)
	wantProblem(t, r, "设备 tv（备用）")
	// global rule backup
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{map[string]any{
		"match": map[string]any{"domain": []string{"x.example"}}, "outbound": n1, "backups": []string{string(n3)}}}}), 200)
	wantProblem(t, e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(ns[2].ID), nil), 409), "「全局规则」")
	// batch delete uses the same message
	var br batchResponse
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{ns[1].ID}, "action": "delete"}), 200).json(t, &br)
	if len(br.Failed) != 1 || !strings.Contains(br.Failed[0].Error, "（备用）") {
		t.Fatalf("batch %+v", br)
	}
}

func TestRefMessagesBackups(t *testing.T) {
	devs := []model.Device{
		{Username: "a", DefaultOutbound: model.NodeRef(1), BackupOutbounds: []model.OutboundRef{model.NodeRef(3)}},
		{Username: "b", DefaultOutbound: model.NodeRef(3)},
		{Username: "c", DefaultOutbound: model.NodeRef(1), Rules: []model.Rule{{Outbound: model.NodeRef(2), Backups: []model.OutboundRef{model.RelayRef(3)}}}},
	}
	if got := nodeRefMessage(3, devs, nil, nil, model.Settings{}); got != "被设备 a（备用）, b 使用，无法删除" {
		t.Fatalf("node: %q", got)
	}
	nodes := []model.Node{{ID: 5, Name: "x", Rules: []model.Rule{{Outbound: model.NodeRef(1), Backups: []model.OutboundRef{model.RelayRef(3)}}}}}
	if got := relayRefMessage(3, devs, nodes, nil, model.Settings{}); !strings.Contains(got, "设备 c（备用）、「节点 x 的规则」") {
		t.Fatalf("relay: %q", got)
	}
}

// Regression: when an apply fails (at boot main then starts the previous
// config.json), the controller follows the selectors of that config on
// disk instead of having no groups at all.
func TestFailoverGroupsFromRunningConfigAfterFailedApply(t *testing.T) {
	e := newFoEnv(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "sing-box")
	script := "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'sing-box version 1.14.0'; exit 0; fi\necho 'FATAL bad config' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "sb")
	rt := runtime.New(runtime.Options{Binary: bin, WorkDir: work, ClashAPI: e.clash.addr(), Secret: "s3cret"})
	t.Cleanup(func() { _ = rt.Stop() })
	e.srv.rt = rt
	// A fresh process: the controller knows nothing yet.
	e.srv.fo.setGroups(nil)
	// The previous config.json (from an earlier run) has the selector.
	prev := `{"outbounds":[{"type":"selector","tag":"` + e.group.Tag + `","outbounds":["` +
		strings.Join(e.tags, `","`) + `"],"default":"` + e.tags[0] + `","interrupt_exist_connections":true}]}`
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "config.json"), []byte(prev), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := e.srv.Apply(context.Background(), "启动"); res.Status != "check_failed" {
		t.Fatalf("apply %+v", res)
	}
	if got := e.srv.fo.snapshotGroups(); len(got) != 1 || got[0].Tag != e.group.Tag ||
		!slices.Equal(got[0].Members, e.group.Members) {
		t.Fatalf("groups %+v", got)
	}
	// and the controller acts on them
	e.setDelay(0, false)
	e.tick()
	e.tick()
	e.wantNow(1)

	// no config.json at all: no groups
	_ = os.Remove(filepath.Join(work, "config.json"))
	e.srv.FailoverFromRunningConfig()
	if got := e.srv.fo.snapshotGroups(); len(got) != 0 {
		t.Fatalf("groups %+v", got)
	}
}
