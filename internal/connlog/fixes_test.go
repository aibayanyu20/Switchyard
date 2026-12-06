package connlog

// Tests of the r20 review / verify fixes.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// dayRows reads every row of a day (all pages).
func dayRows(t *testing.T, l *Log, k Kind, date string) []Row {
	t.Helper()
	rows, _ := readAll(t, l, Query{Kind: k, Date: date, Limit: 1000})
	return rows
}

// M1 (writer): the clock steps back across midnight after the rollover
// queued yesterday for compression: the next row goes to the new day's file,
// yesterday's file is never reopened, and no row is lost.
func TestClockStepBackAfterRollover(t *testing.T) {
	clk := newClock(time.Date(2026, 12, 5, 23, 59, 50, 0, cst))
	l := startLog(t, filepath.Join(t.TempDir(), "c"), clk, newDisk(50*gib, 100*gib), nil)
	for i := range 50 {
		l.Add(Requests, reqRow(clk.now(), hostN(i), 443))
	}
	l.flush()
	clk.set(time.Date(2026, 12, 6, 0, 0, 5, 0, cst)) // rollover, no row of the new day yet
	l.flush()
	clk.set(time.Date(2026, 12, 5, 23, 59, 55, 0, cst)) // NTP steps back
	l.Add(Requests, reqRow(clk.now(), "after-step-back.example", 443))
	l.flush()
	l.waitCompressed()
	clk.set(time.Date(2026, 12, 6, 0, 0, 20, 0, cst))
	l.flush()
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz", "requests-2026-12-06.jsonl"}) {
		t.Fatalf("files %v", got)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"after-step-back.example"}) {
		t.Fatalf("new day: %v", h)
	}
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-05.jsonl.gz")); len(h) != 50 {
		t.Fatalf("yesterday: %d rows", len(h))
	}
}

// M1 (compressor): rows appended to a plain part while it is being copied
// are never lost: the copy is dropped and the job runs again.
func TestCompressRechecksBeforeRename(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "requests-2026-12-05.jsonl", []Row{reqRow(t0.Add(-24*time.Hour), "a.example.com", 443)}, false)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	plain := filepath.Join(dir, "requests-2026-12-05.jsonl")
	testHook = func(step string) bool {
		if step == "tmp-written" {
			f, err := os.OpenFile(plain, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Error(err)
				return false
			}
			_, _ = f.Write(line(reqRow(t0.Add(-23*time.Hour), "late.example.com", 443)))
			_ = f.Close()
		}
		return false
	}
	t.Cleanup(func() { testHook = nil })
	done, again := l.compressOne(context.Background(), "requests-2026-12-05.jsonl")
	if done || !again {
		t.Fatalf("done %v again %v", done, again)
	}
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl"}) {
		t.Fatalf("files after the dropped copy: %v", got)
	}
	testHook = nil
	if done, _ := l.compressOne(context.Background(), "requests-2026-12-05.jsonl"); !done {
		t.Fatal("not compressed")
	}
	if h := fileHosts(t, plain+".gz"); !slices.Equal(h, []string{"a.example.com", "late.example.com"}) {
		t.Fatalf("compressed rows %v", h)
	}
	// and the writer never reopens a part the compressor has queued
	l.cq.add("requests-2026-12-06.jsonl")
	writeFile(t, dir, "requests-2026-12-06.jsonl", []Row{reqRow(t0, "q.example.com", 443)}, false)
	p := l.openPart(Requests, "2026-12-06")
	if p == nil || p.name != "requests-2026-12-06.1.jsonl" {
		t.Fatalf("opened %+v", p)
	}
	l.closeAll(false)
}

// M2: under a small 最多占用 a busy day keeps most of its rows: parts are an
// eighth of the limit and only the oldest parts go, never the whole day.
func TestSmallCapKeepsTodaysRows(t *testing.T) {
	old := minPartBytes
	minPartBytes = 1 << 10
	t.Cleanup(func() { minPartBytes = old })
	l := newTestLog(t, nil)
	const capBytes = 64 << 10
	l.SetLimits(Limits{Enabled: true, KeepDays: 7, MaxBytes: capBytes})
	host := strings.Repeat("h", 150)
	rowLen := len(line(reqRow(t0, host+"-0000", 443)))
	minRows := (capBytes - 3*capBytes/8) / rowLen
	for i := range 2000 {
		l.clk.add(10 * time.Millisecond)
		for !l.Add(Requests, reqRow(l.clk.now(), host+"-"+hostN(i)[1:5], 443)) {
			time.Sleep(time.Millisecond)
		}
		if i%100 == 99 {
			l.flush()
			n := len(dayRows(t, l.Log, Requests, l.clk.date(0)))
			if i >= 500 && n < minRows {
				t.Fatalf("after %d rows only %d of today readable (want ≥ %d); files %v", i+1, n, minRows, l.names())
			}
			if _, u, _ := l.Days(); u.Bytes > capBytes {
				t.Fatalf("over the cap: %d", u.Bytes)
			}
		}
	}
}

// M2: two open files that only together pass the limit are both kept.
func TestOpenFilesTogetherOverCap(t *testing.T) {
	l := newTestLog(t, nil)
	for i := range 20 {
		l.Add(Requests, reqRow(t0, hostN(i), 443))
		l.Add(Closed, closedRow(t0, hostN(i)))
	}
	l.flush()
	var each int64
	for _, n := range l.names() {
		st, _ := os.Stat(filepath.Join(l.dir, n))
		each = max(each, st.Size())
	}
	// each alone is under the new limit, both together over it
	l.SetLimits(Limits{Enabled: true, KeepDays: 7, MaxBytes: each + 100})
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"closed-2026-12-06.jsonl", "requests-2026-12-06.jsonl"}) {
		t.Fatalf("files %v", got)
	}
	if n := len(dayRows(t, l.Log, Requests, "2026-12-06")); n != 20 {
		t.Fatalf("requests %d", n)
	}
}

// F2: when today's open requests file alone is over the limit, it goes
// first; today's small closed file (not open after a restart) stays.
func TestOpenFileAloneOverCapGoesFirst(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	writeFile(t, dir, "closed-2026-12-06.jsonl", []Row{closedRow(t0, "kept.example.com")}, false)
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	for i := range 100 {
		l.Add(Requests, reqRow(t0, hostN(i), 443))
	}
	l.flush()
	l.SetLimits(Limits{Enabled: true, KeepDays: 7, MaxBytes: 4096})
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"closed-2026-12-06.jsonl"}) {
		t.Fatalf("files %v", got)
	}
	l.Add(Requests, reqRow(t0, "next.example.com", 443))
	l.flush()
	if got := l.names(); !slices.Equal(got, []string{"closed-2026-12-06.jsonl", "requests-2026-12-06.1.jsonl"}) {
		t.Fatalf("next part: %v", got)
	}
}

// N5: a part with both its plain file and its finished .gz counts once.
func TestDaysCountPartOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	rows := []Row{reqRow(t0.Add(-24*time.Hour), "a.example.com", 443)}
	writeFile(t, dir, "requests-2026-12-05.jsonl", rows, false)
	writeFile(t, dir, "requests-2026-12-05.jsonl.gz", rows, true)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	st, _ := os.Stat(filepath.Join(dir, "requests-2026-12-05.jsonl.gz"))
	days, u, err := l.Days()
	if err != nil || u.Files != 1 || u.Bytes != st.Size() || len(days) != 1 || !days[0].Compressed || days[0].Files != 1 {
		t.Fatalf("days %+v usage %+v err %v", days, u, err)
	}
}

// F1: a day ends while 长期保存 is off, or while writing is paused: that
// day is still compressed (no file was open at midnight).
func TestPastDayCompressedWithoutOpenFile(t *testing.T) {
	for _, how := range []string{"off", "paused"} {
		t.Run(how, func(t *testing.T) {
			clk := newClock(time.Date(2026, 12, 5, 22, 0, 0, 0, cst))
			disk := newDisk(50*gib, 100*gib)
			l := startLog(t, filepath.Join(t.TempDir(), "c"), clk, disk, nil)
			lim := Limits{Enabled: true, KeepDays: 7, MaxBytes: 512 << 20}
			l.Add(Requests, reqRow(clk.now(), "a.example.com", 443))
			l.flush()
			if how == "off" {
				lim.Enabled = false
				l.SetLimits(lim)
			} else {
				disk.set(500<<20, 100*gib) // paused, above CompressFloor
			}
			l.flush()
			clk.set(time.Date(2026, 12, 6, 8, 0, 0, 0, cst))
			l.flush()
			l.waitCompressed()
			if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
				t.Fatalf("files %v", got)
			}
			if how == "off" {
				lim.Enabled = true
				l.SetLimits(lim)
			} else {
				disk.set(50*gib, 100*gib)
			}
			l.flush()
			l.Add(Requests, reqRow(clk.now(), "b.example.com", 443))
			l.flush()
			if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz", "requests-2026-12-06.jsonl"}) {
				t.Fatalf("files %v", got)
			}
		})
	}
}

// L7: a clock briefly far ahead deletes nothing by age and does not trap
// rows in a future file; a date that holds for ClockSettle does age files.
func TestClockFarAhead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	pastFiles(t, dir, 3)
	clk := newClock(t0)
	l := startLog(t, dir, clk, newDisk(50*gib, 100*gib), func(o *Options) { o.ClockSettle = 300 * time.Millisecond })
	l.Add(Requests, reqRow(clk.now(), "today.example.com", 443))
	l.flush()
	future := t0.AddDate(1, 0, 0)
	clk.set(future)
	l.Add(Requests, reqRow(clk.now(), "future.example.com", 443))
	l.flush()
	if got := datesOf(l.names()); len(got) != 5 || got[0] != "2026-12-03" {
		t.Fatalf("deleted by a jumped clock: %v", got)
	}
	// put right: rows go to today again (today's file was queued for
	// compression meanwhile: a new part)
	clk.set(t0.Add(time.Minute))
	l.flush()
	l.Add(Requests, reqRow(clk.now(), "back.example.com", 443))
	l.flush()
	l.waitCompressed()
	rows := dayRows(t, l.Log, Requests, "2026-12-06")
	if len(rows) != 2 || rows[0].Host != "back.example.com" || rows[1].Host != "today.example.com" {
		t.Fatalf("today: %v (files %v)", hosts(rows), l.names())
	}
	if got := datesOf(l.names()); len(got) != 5 || got[0] != "2026-12-03" {
		t.Fatalf("after the clock came back: %v", got)
	}
	// a date that holds: aged after ClockSettle
	clk.set(future)
	l.flush()
	if got := datesOf(l.names()); len(got) != 5 {
		t.Fatalf("aged at once: %v", got)
	}
	time.Sleep(350 * time.Millisecond)
	l.flush()
	if got := datesOf(l.names()); !slices.Equal(got, []string{future.In(cst).Format(dateLayout)}) {
		t.Fatalf("not aged after the date held: %v", got)
	}
}

// L2: a torn last line (a write error) is cut before the part is appended
// to again, so the next row is not glued to it.
func TestReopenCutsTornTail(t *testing.T) {
	l := newTestLog(t, nil)
	lim := Limits{Enabled: true, KeepDays: 7, MaxBytes: 512 << 20}
	l.Add(Requests, reqRow(t0, "a.example.com", 443))
	l.flush()
	lim.Enabled = false
	l.SetLimits(lim) // closes the file
	l.flush()
	f, err := os.OpenFile(filepath.Join(l.dir, "requests-2026-12-06.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"v":1,"at":"2026-12-06T02:00:00Z","host":"torn`)
	_ = f.Close()
	lim.Enabled = true
	l.SetLimits(lim)
	l.flush()
	l.Add(Requests, reqRow(t0, "b.example.com", 443))
	l.flush()
	if h := fileHosts(t, filepath.Join(l.dir, "requests-2026-12-06.jsonl")); !slices.Equal(h, []string{"a.example.com", "b.example.com"}) {
		t.Fatalf("rows %v", h)
	}
}

// L4: Close while Start is still recovering: nothing is left running, and
// Clear works without a writer.
func TestCloseDuringStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	pastFiles(t, dir, 2)
	block := make(chan struct{})
	var calls atomic.Int32
	disk := newDisk(50*gib, 100*gib)
	l := makeLog(t, dir, newClock(t0), disk, func(o *Options) {
		o.DiskFree = func(d string) (DiskStat, error) {
			if calls.Add(1) == 1 {
				<-block
			}
			return disk.stat(d)
		}
	})
	started := make(chan error, 1)
	go func() { started <- l.Start(context.Background()) }()
	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	closed := make(chan error, 1)
	go func() { closed <- l.Close(context.Background()) }()
	for {
		l.addMu.RLock()
		c := l.closed
		l.addMu.RUnlock()
		if c {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(block)
	if err := <-started; err != ErrClosed {
		t.Fatalf("Start: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if l.Status().Running || l.wasStarted() {
		t.Fatal("running after Close")
	}
	if n, _, err := l.Clear(context.Background(), ""); err != nil || n != 4 {
		t.Fatalf("clear: %d %v", n, err)
	}
}

// L4: Clear after a Close that gave up waiting waits for the writer.
func TestClearAfterCloseTimeout(t *testing.T) {
	l := newTestLog(t, nil)
	for i := range 200 {
		l.Add(Requests, reqRow(t0, hostN(i), 443))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = l.Close(ctx) // returns at once, the writer drains on
	n, _, err := l.Clear(context.Background(), "")
	if err != nil || n != 1 || len(l.names()) != 0 {
		t.Fatalf("clear: %d %v %v", n, err, l.names())
	}
}

// L5: a part's gzip index is not built once the read budget is gone; the
// next call builds it and goes on without gaps.
func TestReadIndexRespectsBudget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	var p0, p1 []Row
	for i := range 300 {
		r := reqRow(t0.Add(-24*time.Hour+time.Duration(i)*time.Millisecond), hostN(i), 3)
		if i < 150 {
			p0 = append(p0, r)
		} else {
			p1 = append(p1, r)
		}
	}
	writeFile(t, dir, "requests-2026-12-05.jsonl.gz", p0, true)
	writeFile(t, dir, "requests-2026-12-05.1.jsonl.gz", p1, true)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	var n atomic.Int64
	l.readNow = func() time.Time { return t0.Add(time.Duration(n.Add(1)) * 10 * time.Second) }
	pg, err := l.Read(context.Background(), Query{Kind: Requests, Date: "2026-12-05", Limit: 1000})
	if err != nil || len(pg.Rows) != 150 || pg.Stopped != "time" || pg.Next != cursorOf(0, offMask) {
		t.Fatalf("page 1: %d rows %+v %v", len(pg.Rows), pg.Next, err)
	}
	if l.cachedIndex(filepath.Join(dir, "requests-2026-12-05.jsonl.gz"), statSize(t, dir, "requests-2026-12-05.jsonl.gz"), statMod(t, dir, "requests-2026-12-05.jsonl.gz")) {
		t.Fatal("index of the older part built after the budget ran out")
	}
	rows, _ := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-05", Limit: 1000})
	if len(rows) != 300 || rows[0].Host != hostN(299) || rows[299].Host != hostN(0) {
		t.Fatalf("%d rows", len(rows))
	}
}

func statSize(t *testing.T, dir, name string) int64 {
	st, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func statMod(t *testing.T, dir, name string) time.Time {
	st, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return st.ModTime()
}

// L3: Linux counts blocks in f_frsize units.
func TestDiskOf(t *testing.T) {
	if d := diskOf(4096, 1<<20, 10, 100); d.Free != 40960 || d.Total != 409600 {
		t.Fatalf("%+v", d)
	}
	if d := diskOf(0, 512, 10, 100); d.Free != 5120 {
		t.Fatalf("%+v", d)
	}
}
