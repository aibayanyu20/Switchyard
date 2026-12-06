package connlog

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNames(t *testing.T) {
	for _, c := range []struct {
		k    Kind
		date string
		part int
		gz   bool
		want string
	}{
		{Closed, "2026-12-06", 0, false, "closed-2026-12-06.jsonl"},
		{Requests, "2026-12-06", 1, false, "requests-2026-12-06.1.jsonl"},
		{Closed, "2026-12-05", 2, true, "closed-2026-12-05.2.jsonl.gz"},
		{Requests, "2026-02-28", 9999, true, "requests-2026-02-28.9999.jsonl.gz"},
	} {
		n := fileName(c.k, c.date, c.part, c.gz)
		if n != c.want {
			t.Fatalf("name %q want %q", n, c.want)
		}
		f, ok := parseName(n)
		if !ok || f.Kind != c.k || f.Date != c.date || f.Part != c.part || f.GZ != c.gz || f.Tmp {
			t.Fatalf("parse %q: %+v %v", n, f, ok)
		}
	}
	if f, ok := parseName("requests-2026-12-05.jsonl.gz.tmp"); !ok || !f.Tmp || !f.GZ {
		t.Fatalf("tmp: %+v %v", f, ok)
	}
	for _, bad := range []string{"closed-2026-13-40.jsonl", "closed-2026-02-30.jsonl", "../closed-2026-12-06.jsonl",
		"closed-2026-12-06.01.jsonl", "closed-2026-12-06.0.jsonl", "closed-2026-12-06.10000.jsonl",
		"closed-2026-12-06.jsonl.bak", "closed-2026-12-06.json", "other-2026-12-06.jsonl", "closed-26-12-06.jsonl",
		"closed-2026-12-06.jsonl.tmp.gz", ".closed-2026-12-06.jsonl", "closed-2026-12-06.jsonl "} {
		if f, ok := parseName(bad); ok {
			t.Fatalf("%q parsed: %+v", bad, f)
		}
	}
	// foreign files: not listed, never deleted (retention, Clear)
	l := newTestLog(t, nil)
	foreign := []string{"notes.txt", "closed-2026-01-01.jsonl.bak", "requests-2020-01-01.json"}
	for _, n := range foreign {
		if err := os.WriteFile(filepath.Join(l.dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if fs, _ := listFiles(l.dir); len(fs) != 0 {
		t.Fatalf("listed: %+v", fs)
	}
	l.SetLimits(Limits{Enabled: true, KeepDays: 1, MaxBytes: 1})
	l.flush()
	if _, _, err := l.Clear(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if got := l.names(); !slices.Equal(got, []string{"closed-2026-01-01.jsonl.bak", "notes.txt", "requests-2020-01-01.json"}) {
		t.Fatalf("foreign files: %v", got)
	}
}

func goid() string {
	b := make([]byte, 64)
	b = b[:runtime.Stack(b, false)]
	f := strings.Fields(string(b))
	return f[1]
}

func TestWriteBothKinds(t *testing.T) {
	test := goid()
	var onTest, calls atomic.Int32
	l := newTestLog(t, func(o *Options) {
		o.Prepare = func(k Kind, rows []*Row) {
			calls.Add(1)
			if goid() == test {
				onTest.Add(1)
			}
			for _, r := range rows {
				r.DevName = "名字-" + k.String()
				r.Label = "网站 example.com"
			}
		}
	})
	at := t0.Add(time.Second)
	if !l.Add(Requests, reqRow(at, "a.example.com", 443)) || !l.Add(Closed, closedRow(at, "b.example.com")) ||
		!l.Add(Requests, reqRow(at.Add(time.Millisecond), "c.example.com", 80)) {
		t.Fatal("not queued")
	}
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"closed-2026-12-06.jsonl", "requests-2026-12-06.jsonl"}) {
		t.Fatalf("files: %v", got)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"a.example.com", "c.example.com"}) {
		t.Fatalf("requests: %v", h)
	}
	b := content(t, filepath.Join(l.dir, "closed-2026-12-06.jsonl"))
	if !bytes.HasPrefix(b, []byte(`{"v":1,`)) || !bytes.Contains(b, []byte(`"devName":"名字-closed"`)) ||
		!bytes.Contains(b, []byte(`"route":{"kind":"node","ref":"node:7","name":"东京"`)) || !bytes.HasSuffix(b, []byte("\n")) {
		t.Fatalf("closed line: %s", b)
	}
	if calls.Load() == 0 || onTest.Load() != 0 {
		t.Fatalf("Prepare: %d calls, %d on the caller's goroutine", calls.Load(), onTest.Load())
	}
	for _, n := range l.names() {
		if st, _ := os.Stat(filepath.Join(l.dir, n)); st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", n, st.Mode())
		}
	}
	if st, _ := os.Stat(l.dir); st.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", st.Mode())
	}
	if s := l.Status(); !s.Running || s.Paused != "" || !s.DiskKnown || s.Today != "2026-12-06" || s.Dropped != 0 {
		t.Fatalf("status %+v", s)
	}
}

func TestMidnightRollover(t *testing.T) {
	clk := newClock(time.Date(2026, 12, 5, 23, 59, 59, 500e6, cst))
	l := startLog(t, filepath.Join(t.TempDir(), "c"), clk, newDisk(50*gib, 100*gib), nil)
	for i := range 3 {
		l.Add(Requests, reqRow(clk.now(), hostN(i), 443))
	}
	l.Add(Closed, closedRow(clk.now(), "x.example.com"))
	l.flush()
	reqY := content(t, filepath.Join(l.dir, "requests-2026-12-05.jsonl"))
	closedY := content(t, filepath.Join(l.dir, "closed-2026-12-05.jsonl"))

	clk.set(time.Date(2026, 12, 6, 0, 0, 0, 200e6, cst))
	l.Add(Requests, reqRow(clk.now(), hostN(9), 443))
	l.flush()
	l.waitCompressed()
	want := []string{"closed-2026-12-05.jsonl.gz", "requests-2026-12-05.jsonl.gz", "requests-2026-12-06.jsonl"}
	if got := l.names(); !slices.Equal(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	if !bytes.Equal(content(t, filepath.Join(l.dir, "requests-2026-12-05.jsonl.gz")), reqY) ||
		!bytes.Equal(content(t, filepath.Join(l.dir, "closed-2026-12-05.jsonl.gz")), closedY) {
		t.Fatal("compressed content differs")
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{hostN(9)}) {
		t.Fatalf("today: %v", h)
	}
}

func TestRolloverWithoutRows(t *testing.T) {
	clk := newClock(time.Date(2026, 12, 5, 23, 59, 59, 0, cst))
	l := startLog(t, filepath.Join(t.TempDir(), "c"), clk, newDisk(50*gib, 100*gib), nil)
	l.Add(Requests, reqRow(clk.now(), "a.example.com", 443))
	l.flush()
	clk.set(time.Date(2026, 12, 6, 0, 0, 1, 0, cst))
	// no row, no Flush: the 10 ms tick rolls the day over
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got := l.names(); slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("not rolled: %v", l.names())
		}
	}
}

func TestStraggler(t *testing.T) {
	clk := newClock(time.Date(2026, 12, 5, 23, 59, 59, 0, cst))
	l := startLog(t, filepath.Join(t.TempDir(), "c"), clk, newDisk(50*gib, 100*gib), nil)
	l.Add(Requests, reqRow(clk.now(), "y.example.com", 443))
	l.flush()
	clk.set(time.Date(2026, 12, 6, 0, 0, 0, 300e6, cst))
	l.flush()
	l.waitCompressed()
	// a row of 23:59:59.9 recorded after the rollover
	l.Add(Requests, reqRow(time.Date(2026, 12, 5, 23, 59, 59, 900e6, cst), "late.example.com", 443))
	l.flush()
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz", "requests-2026-12-06.jsonl"}) {
		t.Fatalf("files: %v", got)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"late.example.com"}) {
		t.Fatalf("today: %v", h)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-05.jsonl.gz")); !slices.Equal(h, []string{"y.example.com"}) {
		t.Fatalf("yesterday: %v", h)
	}
}

func TestPartSplit(t *testing.T) {
	l := newTestLog(t, func(o *Options) { o.PartBytes = 1024 })
	n := 30
	for i := range n {
		l.Add(Requests, reqRow(t0.Add(time.Duration(i)*time.Millisecond), hostN(i), 443))
	}
	l.flush()
	names := l.names()
	if len(names) < 3 || names[0] != "requests-2026-12-06.1.jsonl" || !slices.Contains(names, "requests-2026-12-06.jsonl") ||
		!slices.Contains(names, "requests-2026-12-06.2.jsonl") {
		t.Fatalf("parts: %v", names)
	}
	var all []string
	parts, _ := l.dayParts(Requests, "2026-12-06")
	for _, p := range parts {
		path := filepath.Join(l.dir, p.name)
		b := content(t, path)
		if len(b) > 1024 && bytes.Count(b, []byte("\n")) > 1 {
			t.Fatalf("%s: %d bytes", p.name, len(b))
		}
		if !bytes.HasSuffix(b, []byte("\n")) || !bytes.HasPrefix(b, []byte(`{"v":1`)) {
			t.Fatalf("%s: a line spans parts", p.name)
		}
		all = append(all, fileHosts(t, path)...)
	}
	var want []string
	for i := range n {
		want = append(want, hostN(i))
	}
	if !slices.Equal(all, want) {
		t.Fatalf("file order: %v", all)
	}
	rows, _ := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-06", Limit: 7})
	if !slices.Equal(hosts(rows), reversed(want)) {
		t.Fatalf("read: %v", hosts(rows))
	}
}

func TestDiskGuardPauseResume(t *testing.T) {
	var states atomic.Int32
	l := newTestLog(t, func(o *Options) { o.OnState = func() { states.Add(1) } })
	l.disk.set(50*gib, 100*gib)
	l.Add(Requests, reqRow(t0, "a.example.com", 443))
	l.flush()
	path := filepath.Join(l.dir, "requests-2026-12-06.jsonl")
	size := func() int64 { st, _ := os.Stat(path); return st.Size() }
	before := size()

	l.disk.set(900<<20, 10*gib)
	l.flush()
	s := l.Status()
	if s.Paused != PauseDiskLow || s.PausedSince.IsZero() || states.Load() != 1 || s.Disk.Free != 900<<20 {
		t.Fatalf("not paused: %+v (states %d)", s, states.Load())
	}
	for range 3 {
		if l.Add(Requests, reqRow(t0, "b.example.com", 443)) {
			t.Fatal("queued while paused")
		}
	}
	l.flush()
	if s := l.Status(); s.NotSaved != 3 || size() != before {
		t.Fatalf("while paused: %+v size %d", s, size())
	}
	// between the thresholds (1.1 GiB, 11 %): still paused
	l.disk.set(gib+gib/10, 10*gib)
	l.flush()
	if l.Status().Paused != PauseDiskLow {
		t.Fatal("resumed below the resume threshold")
	}
	l.disk.set(2*gib, 10*gib)
	l.flush()
	if s := l.Status(); s.Paused != "" || !s.PausedSince.IsZero() || states.Load() != 2 {
		t.Fatalf("not resumed: %+v", s)
	}
	l.Add(Requests, reqRow(t0, "c.example.com", 443))
	l.flush()
	if h := fileHosts(t, path); !slices.Equal(h, []string{"a.example.com", "c.example.com"}) {
		t.Fatalf("rows: %v", h)
	}
	// the percent rule: 50 GiB free of 1000 GiB (5 %)
	l.disk.set(50*gib, 1000*gib)
	l.flush()
	if l.Status().Paused != PauseDiskLow {
		t.Fatal("5 % free did not pause")
	}
}

func TestDiskUnknown(t *testing.T) {
	l := newTestLog(t, nil)
	l.disk.fail.Store(true)
	l.flush()
	l.Add(Requests, reqRow(t0, "a.example.com", 443))
	l.flush()
	if s := l.Status(); s.DiskKnown || s.Paused != "" {
		t.Fatalf("status %+v", s)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); len(h) != 1 {
		t.Fatalf("not written: %v", h)
	}
}

func TestCompressionSkippedOnLowDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "requests-2026-12-05.jsonl", []Row{reqRow(t0.Add(-24*time.Hour), "y.example.com", 443)}, false)
	// paused for low disk, and the copy would leave less than CompressFloor
	l := startLog(t, dir, newClock(t0), newDisk(200<<20, 100*gib), nil)
	l.flush()
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl"}) || l.Status().Paused != PauseDiskLow {
		t.Fatalf("while low: %v %+v", got, l.Status())
	}
	l.disk.set(50*gib, 100*gib)
	l.flush()
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
		t.Fatalf("after recovery: %v", got)
	}
}

// r20 review N6: while writing is paused for low disk, a past day is still
// compressed when that leaves CompressFloor free (it frees most of it).
func TestCompressionWhilePausedAboveFloor(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "requests-2026-12-05.jsonl", []Row{reqRow(t0.Add(-24*time.Hour), "y.example.com", 443)}, false)
	l := startLog(t, dir, newClock(t0), newDisk(500<<20, 100*gib), nil)
	l.flush()
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) || l.Status().Paused != PauseDiskLow {
		t.Fatalf("paused, above the floor: %v %+v", got, l.Status())
	}
}

func TestWriteErrorPause(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	var states atomic.Int32
	l := newTestLog(t, func(o *Options) { o.OnState = func() { states.Add(1) } })
	if err := os.Chmod(l.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(l.dir, 0o700) })
	l.Add(Requests, reqRow(t0, "a.example.com", 443))
	l.flush()
	s := l.Status()
	if s.Paused != PauseWriteError || !strings.Contains(s.Err, "requests-2026-12-06.jsonl") || strings.Contains(s.Err, l.dir) ||
		strings.Contains(s.Err, "a.example.com") {
		t.Fatalf("status %+v", s)
	}
	since := s.PausedSince
	if l.Add(Requests, reqRow(t0, "b.example.com", 443)) {
		t.Fatal("queued while paused")
	}
	// fixed, but the retry waits for WriteRetry
	_ = os.Chmod(l.dir, 0o700)
	l.flush()
	if l.Add(Requests, reqRow(t0, "b.example.com", 443)) {
		t.Fatal("retried early")
	}
	// still broken after WriteRetry: the check fails, the pause goes on
	_ = os.Chmod(l.dir, 0o500)
	l.clk.add(61 * time.Second)
	l.flush()
	if s := l.Status(); s.Paused != PauseWriteError || !s.PausedSince.Equal(since) || l.Add(Requests, reqRow(t0, "b.example.com", 443)) {
		t.Fatalf("check passed on a read-only dir: %+v", s)
	}
	// fixed: the next try writes a check file and resumes without waiting
	// for a row (r20 review N8)
	_ = os.Chmod(l.dir, 0o700)
	l.clk.add(61 * time.Second)
	l.flush()
	if s := l.Status(); s.Paused != "" || s.Err != "" || states.Load() != 2 {
		t.Fatalf("not resumed: %+v states %d", s, states.Load())
	}
	if !l.Add(Requests, reqRow(t0, "c.example.com", 443)) {
		t.Fatal("not retried")
	}
	l.flush()
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"c.example.com"}) {
		t.Fatalf("rows %v", h)
	}
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("files %v", got)
	}
}

func TestCompressedIsMultiMember(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	var rows []Row
	for i := range 300 {
		rows = append(rows, reqRow(t0.Add(-24*time.Hour+time.Duration(i)*time.Millisecond), hostN(i), 443))
	}
	orig := writeFile(t, dir, "requests-2026-12-05.jsonl", rows, false)
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), func(o *Options) { o.MemberBytes = 4 << 10 })
	l.waitCompressed()
	path := filepath.Join(dir, "requests-2026-12-05.jsonl.gz")
	if !bytes.Equal(content(t, path), orig) {
		t.Fatal("content differs")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ix := buildIndex(f, nil)
	if ix.damaged || len(ix.members) < 5 || ix.size != int64(len(orig)) {
		t.Fatalf("index: %d members, size %d, damaged %v", len(ix.members), ix.size, ix.damaged)
	}
	for _, m := range ix.members {
		b, err := readMember(f, m, maxMember)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasSuffix(b, []byte("\n")) || !bytes.HasPrefix(b, []byte(`{"v":1`)) || !bytes.Equal(b, orig[m.uOff:m.uOff+m.uLen]) {
			t.Fatalf("member at %d: not whole lines", m.uOff)
		}
	}
}

func TestChannelFullDrops(t *testing.T) {
	gate, entered := make(chan struct{}), make(chan struct{}, 1)
	l := newTestLog(t, func(o *Options) {
		o.ChanSize = 4
		o.Prepare = func(Kind, []*Row) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-gate
		}
	})
	l.Add(Requests, reqRow(t0, hostN(0), 443))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("writer never took the row")
	}
	done := make(chan []bool)
	go func() {
		var res []bool
		for i := 1; i <= 7; i++ {
			res = append(res, l.Add(Requests, reqRow(t0, hostN(i), 443)))
		}
		done <- res
	}()
	select {
	case res := <-done:
		if !slices.Equal(res, []bool{true, true, true, true, false, false, false}) {
			t.Fatalf("Add: %v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("Add blocked")
	}
	if d := l.Status().Dropped; d != 3 {
		t.Fatalf("dropped %d", d)
	}
	close(gate)
	l.flush()
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); len(h) != 5 {
		t.Fatalf("written: %v", h)
	}
}

func TestCloseDrainsAndFlushes(t *testing.T) {
	l := newTestLog(t, func(o *Options) { o.FlushEvery = time.Hour })
	for i := range 100 {
		l.Add(Requests, reqRow(t0, hostN(i), 443))
	}
	l.close()
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); len(h) != 100 {
		t.Fatalf("on disk: %d", len(h))
	}
	if l.Add(Requests, reqRow(t0, "late.example.com", 443)) {
		t.Fatal("queued after Close")
	}
	if s := l.Status(); s.Dropped != 0 || s.NotSaved != 0 || s.Running {
		t.Fatalf("status %+v", s)
	}
	l.close()
	if err := l.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDisabled(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "requests-2026-12-06.jsonl", []Row{reqRow(t0, "old.example.com", 443)}, false)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.SetLimits(Limits{Enabled: false, KeepDays: 7, MaxBytes: 512 << 20})
	if err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close(context.Background()) })
	if l.Add(Requests, reqRow(t0, "a.example.com", 443)) || l.Add(Closed, closedRow(t0, "b.example.com")) {
		t.Fatal("queued while off")
	}
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("files %v", got)
	}
	if h := fileHosts(t, filepath.Join(dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"old.example.com"}) {
		t.Fatalf("rows %v", h)
	}
	if s := l.Status(); s.Dropped != 0 || s.NotSaved != 0 || s.Limits.Enabled {
		t.Fatalf("status %+v", s)
	}
	// on again
	l.SetLimits(Limits{Enabled: true, KeepDays: 7, MaxBytes: 512 << 20})
	if !l.Add(Requests, reqRow(t0, "a.example.com", 443)) {
		t.Fatal("not queued after turning on")
	}
}

func TestClear(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "requests-2026-12-04.jsonl.gz", []Row{reqRow(t0.Add(-48*time.Hour), "d2.example.com", 443)}, true)
	writeFile(t, dir, "closed-2026-12-04.jsonl.gz", []Row{closedRow(t0.Add(-48*time.Hour), "d2c.example.com")}, true)
	writeFile(t, dir, "requests-2026-12-05.jsonl", []Row{reqRow(t0.Add(-24*time.Hour), "d1.example.com", 443)}, false)
	release, reached := make(chan struct{}), make(chan struct{}, 1)
	testHook = func(step string) bool {
		if step == "tmp-written" {
			reached <- struct{}{}
			<-release
		}
		return false
	}
	t.Cleanup(func() { testHook = nil })
	gate, entered := make(chan struct{}), make(chan struct{}, 1)
	var gated atomic.Bool
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), func(o *Options) {
		o.Prepare = func(Kind, []*Row) {
			if gated.Load() {
				entered <- struct{}{}
				<-gate
			}
		}
	})
	select { // yesterday's compression is running
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("no compression")
	}
	l.Add(Requests, reqRow(t0, "today.example.com", 443))
	l.flush()
	if got := l.names(); !slices.Contains(got, "requests-2026-12-05.jsonl.gz.tmp") || !slices.Contains(got, "requests-2026-12-06.jsonl") {
		t.Fatalf("before: %v", got)
	}
	// Clear(date): that day only
	if n, b, err := l.Clear(context.Background(), "2026-12-04"); err != nil || n != 2 || b <= 0 {
		t.Fatalf("clear day: %d %d %v", n, b, err)
	}
	if got := l.names(); slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "2026-12-04") }) {
		t.Fatalf("day left: %v", got)
	}
	if _, _, err := l.Clear(context.Background(), "2026-13-01"); err != ErrBadDate {
		t.Fatalf("bad date: %v", err)
	}
	// rows queued before Clear("") are not written later
	gated.Store(true)
	l.Add(Requests, reqRow(t0, "first.example.com", 443))
	<-entered
	for i := range 3 {
		l.Add(Requests, reqRow(t0, hostN(i), 443))
	}
	type res struct {
		n   int
		err error
	}
	cleared := make(chan res, 1)
	go func() {
		n, _, err := l.Clear(context.Background(), "")
		cleared <- res{n, err}
	}()
	gated.Store(false)
	close(gate)
	time.Sleep(50 * time.Millisecond) // Clear is waiting for the running compression
	close(release)
	r := <-cleared
	if r.err != nil || r.n < 2 {
		t.Fatalf("clear all: %+v", r)
	}
	l.flush()
	l.waitCompressed()
	if got := l.names(); len(got) != 0 {
		t.Fatalf("left: %v", got)
	}
	l.Add(Requests, reqRow(t0, "again.example.com", 443))
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("after: %v", got)
	}
	if h := fileHosts(t, filepath.Join(dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"again.example.com"}) {
		t.Fatalf("rows: %v", h)
	}
}
