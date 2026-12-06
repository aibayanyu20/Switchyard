package api

// Tests of the r20 review fixes on the API side of 长期保存.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"switchyard/internal/connlog"
	"switchyard/internal/store"
)

// M3: settings that cannot be read at start: nothing is written or deleted
// (the defaults would delete what a user keeps longer); once they are read
// the log starts with them.
func TestConnHistoryWaitsForSettings(t *testing.T) {
	e, _ := newConnEnv(t)
	connClock(e, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	dir := filepath.Join(t.TempDir(), "logs", "connections")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "requests-2026-12-01.jsonl.gz") // 20 days old
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	disk := &histFake{}
	disk.set(50<<30, 100<<30)
	l := connlog.New(connlog.Options{Dir: dir, Now: func() time.Time { return e.srv.now() }, Location: time.UTC, DiskFree: disk.stat,
		Logger: e.srv.log, Prepare: e.srv.prepareHistRows, OnState: e.srv.histStateChanged, FlushEvery: 10 * time.Millisecond})
	e.srv.hist = l
	// the store fails: nothing loaded
	_ = e.st.Close()
	e.srv.connLog.mu.Lock()
	e.srv.connLog.loaded, e.srv.connLog.retryAt = false, time.Time{}
	e.srv.connLog.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.RunConnHistory(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	time.Sleep(300 * time.Millisecond)
	if l.Status().Running {
		t.Fatal("started with the defaults")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("deleted before the settings were read: %v", err)
	}
	rec := httptest.NewRecorder()
	e.srv.handleConnHistory(rec, httptest.NewRequest("GET", "/api/connections/history", nil))
	if rec.Code != http.StatusOK || !jsonHas(t, rec.Body.Bytes(), "state", "starting") {
		t.Fatalf("history: %d %s", rec.Code, rec.Body)
	}
	// readable now (as after a PUT): 30 days kept
	e.srv.connLog.mu.Lock()
	e.srv.connLog.loaded, e.srv.connLog.cfg = true, store.ConnLogSettings{Record: true, History: true, HistoryDays: 30, HistoryMaxMB: 4096}
	e.srv.connLog.record = true
	e.srv.connLog.mu.Unlock()
	e.srv.histStateChanged()
	for end := time.Now().Add(5 * time.Second); !l.Status().Running; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never started")
		}
	}
	fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer fcancel()
	_ = l.Flush(fctx)
	if s := l.Status(); s.Limits.KeepDays != 30 || s.Limits.MaxBytes != 4096<<20 {
		t.Fatalf("limits %+v", s.Limits)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("a day within 30 days deleted: %v", err)
	}
}

func jsonHas(t *testing.T, b []byte, key, want string) bool {
	t.Helper()
	var m map[string]any
	resp{body: b}.json(t, &m)
	return m[key] == want
}

// L1: two PUTs at the same time (后台记录 in the toolbar, 长期保存 in the
// drawer) both stick.
func TestConnSettingsConcurrentPuts(t *testing.T) {
	e, _ := newConnEnv(t)
	h := withConnHistory(t, e, nil)
	for range 10 {
		e.mustStatus(e.do("PUT", "/api/connections/settings", map[string]any{"record": true, "history": true}), 200)
		var wg sync.WaitGroup
		for _, body := range []map[string]any{{"record": false}, {"history": false}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.mustStatus(e.do("PUT", "/api/connections/settings", body), 200)
			}()
		}
		wg.Wait()
		var cs store.ConnLogSettings
		e.mustStatus(e.do("GET", "/api/connections/settings", nil), 200).json(t, &cs)
		if cs.Record || cs.History {
			t.Fatalf("a PUT was undone: %+v", cs)
		}
		if h.l.Status().Limits.Enabled {
			t.Fatal("the log still writes")
		}
	}
}

// L6: names that cannot be read are left out of the row (the day view
// then shows the current ones), never stored wrong.
func TestHistRowsWithoutNames(t *testing.T) {
	e, _ := newConnEnv(t)
	_ = e.st.Close()
	e.srv.connNameCache.mu.Lock()
	e.srv.connNameCache.n = nil
	e.srv.connNameCache.mu.Unlock()
	r := &connlog.Row{DevID: 3, DevName: "手机", Rule: "auth_user=x => route(node-7)", Route: connlog.Route{Tag: "node-7"}}
	e.srv.prepareHistRows(connlog.Requests, []*connlog.Row{r})
	if r.Route.Name != "" || r.Route.Kind != "" || r.Label != "" || r.Route.Ref != "node:7" || r.DevName != "手机" {
		t.Fatalf("row %+v", r)
	}
}

// L8: the 连接 page's /history poll and a saved day's reads keep the page
// counted as open (后台记录 off: recording goes on while it is shown).
func TestHistoryRenewsPageLease(t *testing.T) {
	e, _ := newConnEnv(t)
	withConnHistory(t, e, nil)
	e.srv.connPageUntil.Store(0)
	e.history()
	if !e.srv.connPageOpen() {
		t.Fatal("history did not renew the lease")
	}
	e.srv.connPageUntil.Store(0)
	d := e.logDay("?date=2026-12-01")
	if !e.srv.connPageOpen() {
		t.Fatal("a day read did not renew the lease")
	}
	if e.srv.connFast() {
		t.Fatal("the 1 s lease renewed by a static view")
	}
	_ = d
}

// N2: a saved day says the server's UTC offset of that day.
func TestHistoryDayOffset(t *testing.T) {
	e, _ := newConnEnv(t)
	withConnHistory(t, e, nil)
	var p struct {
		UTCOffsetMin *int `json:"utcOffsetMin"`
	}
	e.mustStatus(e.do("GET", "/api/connections/closed?date=2026-07-01", nil), 200).json(t, &p)
	if p.UTCOffsetMin == nil || *p.UTCOffsetMin != dayOffsetMin("2026-07-01", time.Local) {
		t.Fatalf("offset %v", p.UTCOffsetMin)
	}
	if m := dayOffsetMin("2026-12-06", time.FixedZone("X", 8*3600)); m != 480 {
		t.Fatalf("offset %d", m)
	}
	ny, err := time.LoadLocation("America/New_York")
	if err == nil {
		if a, b := dayOffsetMin("2026-07-01", ny), dayOffsetMin("2026-12-06", ny); a != -240 || b != -300 {
			t.Fatalf("New York %d %d", a, b)
		}
	}
}

// N4: 清空历史 reads the disk again at once: a pause that ended clears the
// alert, one that goes on keeps it.
func TestClearHistoryRechecksPause(t *testing.T) {
	e, _ := newConnEnv(t)
	e.srv.histAlertAfter = 0
	h := withConnHistory(t, e, nil)
	h.disk.set(500<<20, 100<<30)
	h.flush(t)
	waitAlerts(t, e, 1)
	e.mustStatus(e.do("DELETE", "/api/connections/history", nil), 200)
	if l := openAlerts(t, e); len(l) != 1 {
		t.Fatalf("still low, alert gone: %+v", l)
	}
	h.disk.set(50<<30, 100<<30)
	e.mustStatus(e.do("DELETE", "/api/connections/history", nil), 200)
	if l := openAlerts(t, e); len(l) != 0 {
		t.Fatalf("space back, alert kept: %+v", l)
	}
	if p := e.history(); p.State != "writing" {
		t.Fatalf("state %s", p.State)
	}
}
