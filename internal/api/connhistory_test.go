package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/connlog"
	"switchyard/internal/model"
	"switchyard/internal/reqlog"
	"switchyard/internal/store"
)

// histFake is a settable free-space source.
type histFake struct{ free, total atomic.Uint64 }

func (d *histFake) set(free, total uint64) { d.free.Store(free); d.total.Store(total) }

func (d *histFake) stat(string) (connlog.DiskStat, error) {
	return connlog.DiskStat{Free: d.free.Load(), Total: d.total.Load()}, nil
}

type histFixture struct {
	dir  string
	disk *histFake
	l    *connlog.Log
}

// withConnHistory attaches day files in a temp dir (days in UTC, fake
// disk, s.now) and runs RunConnHistory until the test ends.
func withConnHistory(t *testing.T, e *testEnv, mod func(*connlog.Options)) *histFixture {
	t.Helper()
	h := &histFixture{dir: filepath.Join(t.TempDir(), "logs", "connections"), disk: &histFake{}}
	h.disk.set(50<<30, 100<<30)
	o := connlog.Options{Dir: h.dir, Now: func() time.Time { return e.srv.now() }, Location: time.UTC, DiskFree: h.disk.stat,
		Logger: e.srv.log, Prepare: e.srv.prepareHistRows, OnState: e.srv.histStateChanged,
		FlushEvery: 10 * time.Millisecond, DiskEvery: time.Nanosecond}
	if mod != nil {
		mod(&o)
	}
	h.l = connlog.New(o)
	e.srv.hist = h.l
	e.srv.conns.mu.Lock()
	e.srv.conns.sink = histSink{e.srv}
	e.srv.conns.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.RunConnHistory(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	for end := time.Now().Add(5 * time.Second); !h.l.Status().Running; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("history never started")
		}
	}
	return h
}

func (h *histFixture) flush(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.l.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

// settle waits until the past days are compressed (no .tmp, no plain
// file of a day before today).
func (h *histFixture) settle(t *testing.T) {
	t.Helper()
	today := h.l.Status().Today
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		busy := false
		for _, n := range h.names(t) {
			date := strings.SplitN(strings.SplitN(n, "-", 2)[1], ".", 2)[0]
			if strings.HasSuffix(n, ".tmp") || (strings.HasSuffix(n, ".jsonl") && date < today) {
				busy = true
			}
		}
		if !busy {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("not settled: %v", h.names(t))
		}
	}
}

func (h *histFixture) names(t *testing.T) []string {
	t.Helper()
	ents, _ := os.ReadDir(h.dir)
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// rows decodes every line of a day's files of one kind.
func (h *histFixture) rows(t *testing.T, kind, date string) []connlog.Row {
	t.Helper()
	var out []connlog.Row
	for _, n := range h.names(t) {
		if !strings.HasPrefix(n, kind+"-"+date) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(h.dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(n, ".gz") {
			zr, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			b, _ = io.ReadAll(zr)
		}
		for _, ln := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
			if len(ln) == 0 {
				continue
			}
			var r connlog.Row
			if err := json.Unmarshal(ln, &r); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
	}
	return out
}

type closedDay struct {
	Date       string    `json:"date"`
	Rows       []connRow `json:"rows"`
	NextCursor string    `json:"nextCursor"`
	Stopped    string    `json:"stopped"`
	Damaged    bool      `json:"damaged"`
	Gone       bool      `json:"gone"`
	Facets     dayFacets `json:"facets"`
}

type logDay struct {
	Date       string      `json:"date"`
	Rows       []reqLogRow `json:"rows"`
	NextCursor string      `json:"nextCursor"`
	Facets     dayFacets   `json:"facets"`
}

func (e *testEnv) closedDay(q string) closedDay {
	e.t.Helper()
	var p closedDay
	e.mustStatus(e.do("GET", "/api/connections/closed"+q, nil), 200).json(e.t, &p)
	return p
}

func (e *testEnv) logDay(q string) logDay {
	e.t.Helper()
	var p logDay
	e.mustStatus(e.do("GET", "/api/requests/log"+q, nil), 200).json(e.t, &p)
	return p
}

func (e *testEnv) history() histPayload {
	e.t.Helper()
	var p histPayload
	e.mustStatus(e.do("GET", "/api/connections/history", nil), 200).json(e.t, &p)
	return p
}

// visit records one request of the /logs stream.
func visit(e *testEnv, user, host string, port int, outbound, rule string, kind reqlog.Kind, network string) {
	ev := reqlog.Event{Kind: kind, User: user, Host: host, Port: port, Network: network, Outbound: outbound, Rule: rule,
		Source: netip.MustParseAddr("10.0.0.5")}
	if kind == reqlog.Failed {
		ev.Error = "dial tcp: connection refused"
	}
	e.srv.logRequest(context.Background(), ev)
}

func TestConnHistorySettings(t *testing.T) {
	e, _ := newConnEnv(t)
	h := withConnHistory(t, e, nil)
	var cs store.ConnLogSettings
	e.mustStatus(e.do("GET", "/api/connections/settings", nil), 200).json(t, &cs)
	if cs != store.DefaultConnLog() {
		t.Fatalf("defaults: %+v", cs)
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"historyDays": 3}), 200).json(t, &cs)
	if cs != (store.ConnLogSettings{Record: true, History: true, HistoryDays: 3, HistoryMaxMB: 512}) {
		t.Fatalf("partial PUT: %+v", cs)
	}
	for body, want := range map[string]string{
		`{"historyDays":0}`: "保留天数要在 1-30 天之间", `{"historyDays":31}`: "保留天数要在 1-30 天之间",
		`{"historyMaxMB":63}`: "最多占用要在 64-4096 MB 之间", `{"historyMaxMB":4097}`: "最多占用要在 64-4096 MB 之间",
		`{}`: "缺少 record",
	} {
		r := e.mustStatus(e.do("PUT", "/api/connections/settings", body), 400)
		var eb errorBody
		r.json(t, &eb)
		if eb.Error != want || len(eb.Problems) == 0 {
			t.Fatalf("%s: %+v", body, eb)
		}
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", `{"historyDays":2.5}`), 400)
	// stored: a fresh server reads them back
	srv2 := New(Options{Store: e.st, Logger: slog.New(slog.DiscardHandler)})
	if c := srv2.connLogCfg(); c.HistoryDays != 3 || !c.History || !c.Record || c.HistoryMaxMB != 512 {
		t.Fatalf("stored: %+v", c)
	}
	if s := h.l.Status(); s.Limits.KeepDays != 3 || s.Limits.MaxBytes != 512<<20 || !s.Limits.Enabled {
		t.Fatalf("limits: %+v", s.Limits)
	}
	// lowering deletes at once
	day := func(n int) string { return e.srv.now().UTC().AddDate(0, 0, -n).Format("2006-01-02") }
	if err := os.WriteFile(filepath.Join(h.dir, "requests-"+day(1)+".jsonl.gz"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir, "closed-"+day(2)+".jsonl.gz"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"historyDays": 2, "historyMaxMB": 64}), 200)
	if got := h.names(t); !slices.Equal(got, []string{"requests-" + day(1) + ".jsonl.gz"}) {
		t.Fatalf("after lowering: %v", got)
	}
	// 长期保存 off: nothing queued, files kept
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"history": false}), 200).json(t, &cs)
	if cs.History || !cs.Record || cs.HistoryDays != 2 || cs.HistoryMaxMB != 64 {
		t.Fatalf("off: %+v", cs)
	}
	if h.l.Add(connlog.Requests, connlog.Row{At: e.srv.now(), Host: "x.example.com"}) {
		t.Fatal("queued while off")
	}
	if p := e.history(); p.State != "off" || p.Enabled || p.KeepDays != 2 || p.MaxMB != 64 || len(p.Days) != 1 {
		t.Fatalf("history while off: %+v", p)
	}
}

func TestConnHistoryWritesRecordedRows(t *testing.T) {
	e, fc := newConnEnv(t)
	dev := e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	relayID, nodeID := relayNode(t, e)
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	step := connClock(e, t0)
	h := withConnHistory(t, e, nil)
	ctx := context.Background()
	node := fmt.Sprintf("node-%d", nodeID)
	rule := "network=tcp auth_user=dev-a domain_suffix=example.com port=443 => route(" + node + ")"
	fc.set(sbConn("aaaa-1", "mixed/in-proxy", "10.0.0.5", "a.example.com", "", "443", rule, []string{node}, t0.Add(-5*time.Second), 300, 5000))
	e.srv.pollActivity(ctx)
	step(time.Second)
	fc.set()
	e.srv.pollActivity(ctx)
	visit(e, "dev-a", "www.example.com", 443, node, "auth_user=dev-a domain_suffix=example.com", reqlog.Routed, "tcp")
	h.flush(t)

	cl := h.rows(t, "closed", "2026-12-06")
	if len(cl) != 1 {
		t.Fatalf("closed rows: %+v", cl)
	}
	c := cl[0]
	if c.ID != "aaaa-1" || c.DevID != dev.ID || c.DevName != "手机" || c.Host != "a.example.com" || c.Port != 443 || c.Up != 300 ||
		c.Down != 5000 || c.Label != "网站 example.com · 端口 443" || c.Route.Name != "东京" || c.Route.ViaName != "香港中转" ||
		c.Route.ViaID != relayID || c.Route.Ref != fmt.Sprintf("node:%d", nodeID) || c.Route.Kind != "node" || c.Path != "proxy" ||
		!c.End.Equal(t0.Add(time.Second)) || !slices.Equal(c.Route.Chains, []string{node}) {
		t.Fatalf("closed row: %+v", c)
	}
	rq := h.rows(t, "requests", "2026-12-06")
	if len(rq) != 1 || rq[0].DevName != "手机" || rq[0].Host != "www.example.com" || rq[0].Result != "proxy" ||
		rq[0].Route.Name != "东京" || rq[0].Label != "网站 example.com" || !rq[0].At.Equal(t0.Add(time.Second)) {
		t.Fatalf("request rows: %+v", rq)
	}

	// renamed, then the node and the device deleted: the day view keeps the
	// names the rows had
	d, err := e.st.GetDevice(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.Name = "新名字"
	if _, err := e.st.UpdateDevice(ctx, d); err != nil {
		t.Fatal(err)
	}
	e.srv.bumpCfg()
	if p := e.closedDay("?date=2026-12-06"); len(p.Rows) != 1 || p.Rows[0].Device.Name != "手机" || p.Rows[0].Device.Missing {
		t.Fatalf("renamed: %+v", p.Rows)
	}
	if err := e.st.DeleteNode(ctx, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteDevice(ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	e.srv.bumpCfg()
	p := e.closedDay("?date=2026-12-06")
	if len(p.Rows) != 1 {
		t.Fatalf("rows %+v", p)
	}
	r := p.Rows[0]
	if r.Device == nil || r.Device.Name != "手机" || !r.Device.Missing || r.Route.Name != "东京" || !r.Route.Missing ||
		r.Route.Text != "东京 经 香港中转" || r.Route.NodeID == nil || *r.Route.NodeID != nodeID || r.Route.ViaID == nil ||
		r.RuleLabel != "网站 example.com · 端口 443" || r.End == nil || r.DurationSec != 6 || r.UpRate != nil || r.Seq == 0 {
		t.Fatalf("day row: %+v route %+v", r, r.Route)
	}
	l := e.logDay("?date=2026-12-06")
	if len(l.Rows) != 1 || l.Rows[0].Device == nil || l.Rows[0].Device.Name != "手机" || !l.Rows[0].Device.Missing ||
		l.Rows[0].Route.Text != "东京 经 香港中转" || !l.Rows[0].Route.Missing || l.Rows[0].Result != "proxy" {
		t.Fatalf("log day: %+v", l.Rows)
	}
}

func TestConnHistoryFollowsRecordSwitch(t *testing.T) {
	e, _ := newConnEnv(t)
	e.mkDevice(map[string]any{"name": "电脑", "defaultOutbound": "direct", "username": "dev-a"})
	h := withConnHistory(t, e, nil)
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"record": false}), 200)
	e.srv.connPageUntil.Store(0)
	visit(e, "dev-a", "off.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	e.srv.conns.mu.Lock()
	n := e.srv.conns.log.len()
	e.srv.conns.mu.Unlock()
	if n != 0 || len(h.names(t)) != 0 {
		t.Fatalf("recorded while off: memory %d files %v", n, h.names(t))
	}
	e.srv.renewConnPage(false) // the page is open
	visit(e, "dev-a", "open.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	e.srv.conns.mu.Lock()
	n = e.srv.conns.log.len()
	e.srv.conns.mu.Unlock()
	rows := h.rows(t, "requests", localDateUTC(e.srv.now()))
	if n != 1 || len(rows) != 1 || rows[0].Host != "open.example.com" {
		t.Fatalf("page open: memory %d rows %+v", n, rows)
	}
}

func localDateUTC(t time.Time) string { return t.UTC().Format("2006-01-02") }

func TestConnHistoryDayEndpoints(t *testing.T) {
	e, fc := newConnEnv(t)
	devA := e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	e.mkDevice(map[string]any{"name": "电脑", "defaultOutbound": "direct", "username": "dev-b"})
	_, nodeID := relayNode(t, e)
	node := fmt.Sprintf("node-%d", nodeID)
	d1 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	step := connClock(e, d1)
	h := withConnHistory(t, e, nil)
	ctx := context.Background()
	// yesterday: 6 requests, 2 closed connections
	visit(e, "dev-a", "a1.example.com", 443, node, "auth_user=dev-a domain_suffix=example.com", reqlog.Routed, "tcp")
	step(time.Second)
	visit(e, "dev-a", "a2.example.org", 443, "direct", "auth_user=dev-a domain_suffix=example.org", reqlog.Routed, "udp")
	step(time.Second)
	visit(e, "dev-b", "ads.example.net", 443, "block", "auth_user=dev-b rule_set=ads", reqlog.Blocked, "tcp")
	step(time.Second)
	visit(e, "dev-b", "down.example.org", 8443, "direct", "auth_user=dev-b domain_suffix=example.org", reqlog.Failed, "tcp")
	step(time.Second)
	visit(e, "", "nobody.example.com", 443, "direct", "", reqlog.Routed, "tcp")
	step(time.Second)
	visit(e, "dev-a", "a3.example.com", 443, node, "auth_user=dev-a domain_suffix=example.com", reqlog.Routed, "tcp")
	fc.set(sbConn("c-1", "mixed/in-proxy", "10.0.0.5", "c1.example.com", "", "443", "auth_user=dev-a => route("+node+")", []string{node}, d1, 1, 2),
		sbConn("c-2", "mixed/in-proxy", "10.0.0.6", "c2.example.com", "", "80", "auth_user=dev-b => route(direct)", []string{"direct"}, d1, 1, 2))
	e.srv.pollActivity(ctx)
	step(time.Second)
	fc.set()
	e.srv.pollActivity(ctx)
	h.flush(t)
	// today
	step(24 * time.Hour)
	visit(e, "dev-a", "today.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)

	hp := e.history()
	if !hp.Available || hp.State != "writing" || hp.Today != "2026-12-06" || len(hp.Days) != 2 || hp.Days[0].Date != "2026-12-06" ||
		!hp.Days[0].Today || hp.Days[1].Date != "2026-12-05" || hp.Days[1].ClosedBytes == 0 || hp.Days[1].RequestsBytes == 0 ||
		hp.Usage.Days != 2 || hp.Usage.Oldest == nil || *hp.Usage.Oldest != "2026-12-05" || !hp.Disk.Known ||
		hp.Disk.MinFreeBytes != 1<<30 || hp.Disk.MinFreePct != 10 || hp.KeepDays != 7 || hp.MaxMB != 512 || hp.Dir != h.dir {
		t.Fatalf("history: %+v", hp)
	}
	h.flush(t) // yesterday compressed meanwhile or not: both read the same

	hostsOf := func(rows []reqLogRow) string {
		var s []string
		for _, r := range rows {
			s = append(s, r.Host)
		}
		return strings.Join(s, " ")
	}
	all := e.logDay("?date=2026-12-05")
	if hostsOf(all.Rows) != "a3.example.com nobody.example.com down.example.org ads.example.net a2.example.org a1.example.com" ||
		all.NextCursor != "" || all.Date != "2026-12-05" {
		t.Fatalf("all: %s next %q", hostsOf(all.Rows), all.NextCursor)
	}
	if r := all.Rows[2]; r.Result != "failed" || r.Error != "对方拒绝连接" || r.ErrorDetail == "" || r.Port != 8443 {
		t.Fatalf("failed row: %+v", r)
	}
	if len(all.Facets.Devices) != 3 || all.Facets.Devices[2].Value != "none" || len(all.Facets.Routes) != 3 {
		t.Fatalf("facets: %+v", all.Facets)
	}
	for q, want := range map[string]string{
		"&device=" + fmt.Sprint(devA.ID):    "a3.example.com a2.example.org a1.example.com",
		"&device=none":                      "nobody.example.com",
		"&route=node:" + fmt.Sprint(nodeID): "a3.example.com a1.example.com",
		"&route=block":                      "ads.example.net",
		"&network=udp":                      "a2.example.org",
		"&q=EXAMPLE.ORG":                    "down.example.org a2.example.org",
		"&q=电脑":                             "down.example.org ads.example.net",
		"&q=org:8443":                       "down.example.org",
		"&result=failed":                    "down.example.org",
		"&result=proxy":                     "a3.example.com a1.example.com",
		"&result=direct":                    "nobody.example.com a2.example.org",
	} {
		if got := hostsOf(e.logDay("?date=2026-12-05" + q).Rows); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	// paging
	var paged []string
	cur := ""
	for range 10 {
		p := e.logDay("?date=2026-12-05&limit=4&cursor=" + cur)
		paged = append(paged, hostsOf(p.Rows))
		if cur = p.NextCursor; cur == "" {
			break
		}
	}
	if strings.Join(paged, " ") != hostsOf(all.Rows) || len(paged) != 2 {
		t.Fatalf("paged: %q", paged)
	}
	cd := e.closedDay("?date=2026-12-05")
	if len(cd.Rows) != 2 || cd.Rows[0].Device == nil || cd.Rows[0].Seq == 0 || cd.Rows[0].Seq == cd.Rows[1].Seq {
		t.Fatalf("closed day: %+v", cd)
	}
	if p := e.closedDay("?date=2026-12-05&route=direct"); len(p.Rows) != 1 || p.Rows[0].ID != "c-2" || p.Rows[0].Route.Text != "直连" {
		t.Fatalf("closed by route: %+v", p.Rows)
	}
	if p := e.closedDay("?date=2026-12-05&q=c1.example"); len(p.Rows) != 1 || p.Rows[0].ID != "c-1" {
		t.Fatalf("closed by q: %+v", p.Rows)
	}
	// today's file (rows of the last second flushed first)
	if p := e.logDay("?date=2026-12-06"); hostsOf(p.Rows) != "today.example.com" {
		t.Fatalf("today: %+v", p.Rows)
	}
	if p := e.logDay("?date=2026-11-01"); len(p.Rows) != 0 || p.NextCursor != "" {
		t.Fatalf("a day without files: %+v", p)
	}
	for _, q := range []string{"?date=2026-13-01", "?date=", "?date=2026-12-5", "?date=2026-12-05&cursor=x", "?date=2026-12-05&limit=-1"} {
		e.mustStatus(e.do("GET", "/api/requests/log"+q, nil), 400)
		e.mustStatus(e.do("GET", "/api/connections/closed"+q, nil), 400)
	}
	// the day view keeps the page counted as open (r20 review L8), not the
	// 1 s poll
	e.srv.connPageUntil.Store(0)
	e.srv.connFastUntil.Store(0)
	e.logDay("?date=2026-12-05")
	if !e.srv.connPageOpen() || e.srv.connFast() {
		t.Fatal("the day view's lease")
	}
}

func keysOf(t *testing.T, raw []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(m))
}

func TestConnHistoryLiveResponsesUnchanged(t *testing.T) {
	e, fc := newConnEnv(t)
	e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	withConnHistory(t, e, nil)
	ctx := context.Background()
	t0 := time.Now()
	fc.set(sbConn("aaaa-1", "mixed/in-proxy", "10.0.0.5", "a.example.com", "", "443", "auth_user=dev-a => route(direct)", []string{"direct"}, t0, 1, 2))
	e.srv.pollActivity(ctx)
	fc.set()
	e.srv.pollActivity(ctx)
	visit(e, "dev-a", "www.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	golden := map[string]string{
		"/api/connections":        "available connections facets intervalSec matched polledAt recording top totals truncated",
		"/api/connections/closed": "count epoch lastSeq recording reset rows truncated",
		"/api/requests/log":       "count epoch lastSeq reading recording reset rows truncated",
	}
	for path, want := range golden {
		r := e.mustStatus(e.do("GET", path, nil), 200)
		if got := strings.Join(keysOf(t, r.body), " "); got != want {
			t.Errorf("%s: %s\nwant %s", path, got, want)
		}
	}
	var cp struct {
		Rows []json.RawMessage `json:"rows"`
	}
	e.mustStatus(e.do("GET", "/api/connections/closed", nil), 200).json(t, &cp)
	if len(cp.Rows) != 1 {
		t.Fatalf("closed rows %d", len(cp.Rows))
	}
	want := "device down downRate durationSec end host id ip network path port route rule ruleLabel seq sourceIp start up upRate"
	if got := strings.Join(keysOf(t, cp.Rows[0]), " "); got != want {
		t.Fatalf("closed row keys: %s", got)
	}
	var dev struct {
		Device json.RawMessage `json:"device"`
	}
	_ = json.Unmarshal(cp.Rows[0], &dev)
	if got := strings.Join(keysOf(t, dev.Device), " "); got != "id name" {
		t.Fatalf("device keys: %s", got)
	}
	var lp struct {
		Rows []json.RawMessage `json:"rows"`
	}
	e.mustStatus(e.do("GET", "/api/requests/log", nil), 200).json(t, &lp)
	want = "device host ip network port result route rule ruleLabel seq sourceIp time"
	if len(lp.Rows) != 1 || strings.Join(keysOf(t, lp.Rows[0]), " ") != want {
		t.Fatalf("log rows: %s", lp.Rows)
	}
}

func TestConnHistoryDelete(t *testing.T) {
	e, _ := newConnEnv(t)
	e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	step := connClock(e, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	h := withConnHistory(t, e, nil)
	visit(e, "dev-a", "y.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	step(24 * time.Hour)
	visit(e, "dev-a", "t.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	h.settle(t)
	if got := h.names(t); len(got) != 2 {
		t.Fatalf("files %v", got)
	}
	var res struct {
		Files int   `json:"files"`
		Bytes int64 `json:"bytes"`
	}
	e.mustStatus(e.do("DELETE", "/api/connections/history?date=2026-12-05", nil), 200).json(t, &res)
	if res.Files != 1 || res.Bytes <= 0 {
		t.Fatalf("day: %+v", res)
	}
	if got := h.names(t); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("after the day: %v", got)
	}
	if p := e.reqLog(""); p.Count != 2 {
		t.Fatalf("memory touched by a day delete: %+v", p)
	}
	e.mustStatus(e.do("DELETE", "/api/connections/history?date=2026-13-01", nil), 400)
	e.mustStatus(e.do("DELETE", "/api/connections/history?date=", nil), 400)
	e.mustStatus(e.do("DELETE", "/api/connections/history", nil), 200).json(t, &res)
	if res.Files != 1 || len(h.names(t)) != 0 {
		t.Fatalf("all: %+v %v", res, h.names(t))
	}
	if p := e.reqLog(""); p.Count != 0 || len(p.Rows) != 0 || p.LastSeq != 2 {
		t.Fatalf("memory not cleared: %+v", p)
	}
	if p := e.closedConns(""); p.Count != 0 {
		t.Fatalf("closed not cleared: %+v", p)
	}
	// writing goes on
	visit(e, "dev-a", "again.example.com", 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	if got := h.names(t); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("after clearing: %v", got)
	}
	// a live connection id is not mistaken for the history route
	e.mustStatus(e.do("DELETE", "/api/connections/aaaa-1", nil), 503)
}

func openAlerts(t *testing.T, e *testEnv) []model.Alert {
	t.Helper()
	var l []model.Alert
	e.mustStatus(e.do("GET", "/api/alerts", nil), 200).json(t, &l)
	return slices.DeleteFunc(l, func(a model.Alert) bool { return a.Kind != histAlertKind })
}

func waitAlerts(t *testing.T, e *testEnv, n int) []model.Alert {
	t.Helper()
	var l []model.Alert
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if l = openAlerts(t, e); len(l) == n {
			return l
		}
	}
	t.Fatalf("alerts: %+v, want %d", l, n)
	return nil
}

func TestConnHistoryAlert(t *testing.T) {
	e, _ := newConnEnv(t)
	e.srv.histAlertAfter = 0
	h := withConnHistory(t, e, nil)
	h.disk.set(500<<20, 100<<30)
	h.flush(t)
	l := waitAlerts(t, e, 1)
	if a := l[0]; a.Ref != "connlog" || a.Level != model.AlertWarn || !strings.Contains(a.Message, "硬盘剩余空间不足（剩余 500.0 MB，共 100.0 GB；少于 1 GB 或不到 10% 时暂停）") {
		t.Fatalf("alert %+v", a)
	}
	if p := e.history(); p.State != "paused" || p.PausedReason != "disk_low" || p.PausedSince == nil {
		t.Fatalf("history %+v", p)
	}
	h.disk.set(50<<30, 100<<30)
	h.flush(t)
	waitAlerts(t, e, 0)
	if p := e.history(); p.State != "writing" || p.PausedReason != "" || p.PausedSince != nil {
		t.Fatalf("history %+v", p)
	}
	// paused again, then 长期保存 turned off: cleared
	h.disk.set(500<<20, 100<<30)
	h.flush(t)
	waitAlerts(t, e, 1)
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"history": false}), 200)
	waitAlerts(t, e, 0)
	// a short pause does not alert
	e.srv.histAlert.mu.Lock()
	e.srv.histAlertAfter = time.Hour
	e.srv.histAlert.mu.Unlock()
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"history": true}), 200)
	h.flush(t)
	time.Sleep(50 * time.Millisecond)
	if l := openAlerts(t, e); len(l) != 0 {
		t.Fatalf("alerted at once: %+v", l)
	}
}

func TestConnHistoryNoDataDir(t *testing.T) {
	e, _ := newConnEnv(t)
	if e.srv.hist != nil {
		t.Fatal("history without a data dir")
	}
	p := e.history()
	if p.Available || p.State != "unavailable" || len(p.Days) != 0 || p.Usage.Oldest != nil || p.Today == "" || !p.Enabled {
		t.Fatalf("history: %+v", p)
	}
	if d := e.closedDay("?date=2026-12-05"); len(d.Rows) != 0 || d.Rows == nil || d.Facets.Devices == nil {
		t.Fatalf("closed day: %+v", d)
	}
	if d := e.logDay("?date=2026-12-05&cursor=0-10"); len(d.Rows) != 0 {
		t.Fatalf("log day: %+v", d)
	}
	var res map[string]int
	e.mustStatus(e.do("DELETE", "/api/connections/history", nil), 200).json(t, &res)
	if res["files"] != 0 || res["bytes"] != 0 {
		t.Fatalf("delete: %v", res)
	}
	e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"historyDays": 9}), 200)
	e.srv.RunConnHistory(context.Background()) // returns at once
	e.srv.CloseConnHistory(context.Background())
}

func TestConnHistoryNoHostsInServerLog(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	e, _ := newConnEnv(t)
	var buf syncBuf
	e.srv.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	step := connClock(e, time.Date(2026, 12, 5, 23, 59, 0, 0, time.UTC))
	h := withConnHistory(t, e, func(o *connlog.Options) { o.PartBytes = 600 })
	secret := "secret-host.example.org"
	for range 10 { // several parts
		visit(e, "dev-a", secret, 443, "direct", "auth_user=dev-a domain_suffix=example.org", reqlog.Failed, "tcp")
	}
	h.flush(t)
	step(2 * time.Minute) // rollover + compression
	visit(e, "dev-a", secret, 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	h.disk.set(1, 100) // pause
	h.flush(t)
	visit(e, "dev-a", secret, 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.disk.set(50<<30, 100<<30)
	h.flush(t)
	_ = os.Chmod(h.dir, 0o500) // write error
	step(24 * time.Hour)
	visit(e, "dev-a", secret, 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	h.flush(t)
	_ = os.Chmod(h.dir, 0o700)
	e.logDay("?date=2026-12-05&q=" + secret)
	e.mustStatus(e.do("DELETE", "/api/connections/history", nil), 200)
	out := buf.String()
	if !strings.Contains(out, "connection history") {
		t.Fatalf("nothing logged: %s", out)
	}
	if strings.Contains(out, "secret-host") {
		t.Fatalf("a host in the server log:\n%s", out)
	}
}

func TestConnHistoryShutdownFlush(t *testing.T) {
	e, _ := newConnEnv(t)
	e.mkDevice(map[string]any{"name": "手机", "defaultOutbound": "direct", "username": "dev-a"})
	h := withConnHistory(t, e, func(o *connlog.Options) { o.FlushEvery = time.Hour })
	for i := range 20 {
		visit(e, "dev-a", fmt.Sprintf("h%d.example.com", i), 443, "direct", "auth_user=dev-a", reqlog.Routed, "tcp")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	e.srv.CloseConnHistory(ctx)
	if rows := h.rows(t, "requests", localDateUTC(e.srv.now())); len(rows) != 20 {
		t.Fatalf("on disk: %d", len(rows))
	}
	if h.l.Status().Running {
		t.Fatal("still running")
	}
}
