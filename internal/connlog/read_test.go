package connlog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func smallChunks(t *testing.T, n int64) {
	old := plainChunk
	plainChunk = n
	t.Cleanup(func() { plainChunk = old })
}

func everyThird(r *Row) bool { return r.Port%3 == 0 }

func TestReadCursorPlain(t *testing.T) {
	smallChunks(t, 3000) // many blocks, lines across chunk edges
	l := newTestLog(t, nil)
	var want []string
	for i := range 1000 {
		l.Add(Requests, reqRow(t0.Add(time.Duration(i)*time.Millisecond), hostN(i), i))
		if i%3 == 0 {
			want = append(want, hostN(i))
		}
	}
	l.flush()
	q := Query{Kind: Requests, Date: "2026-12-06", Limit: 37, Match: everyThird}
	var got []string
	var lastKey int64 = 1 << 62
	for pages := 0; ; pages++ {
		pg, err := l.Read(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range pg.Rows {
			if pg.Keys[i] >= lastKey {
				t.Fatalf("not newest first at %s", r.Host)
			}
			lastKey = pg.Keys[i]
			got = append(got, r.Host)
		}
		if pg.Next == "" {
			break
		}
		if pages == 2 { // rows appended meanwhile do not disturb older pages
			for i := 1000; i < 1100; i++ {
				l.Add(Requests, reqRow(t0.Add(time.Duration(i)*time.Millisecond), hostN(i), i))
			}
			l.flush()
		}
		q.Cursor = pg.Next
	}
	if !slices.Equal(got, reversed(want)) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
}

// pastDay writes n rows of yesterday as a plain file and returns them
// newest first.
func pastDay(t *testing.T, dir string, n int) []string {
	t.Helper()
	var want []string
	var rows []Row
	for i := range n {
		rows = append(rows, reqRow(t0.Add(-24*time.Hour+time.Duration(i)*time.Millisecond), hostN(i), i))
		if i%3 == 0 {
			want = append(want, hostN(i))
		}
	}
	writeFile(t, dir, "requests-2026-12-05.jsonl", rows, false)
	return reversed(want)
}

func TestReadCursorSurvivesCompression(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	want := pastDay(t, dir, 600)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), func(o *Options) { o.MemberBytes = 4 << 10 })
	ctx := context.Background()
	date := "2026-12-05"
	q := Query{Kind: Requests, Date: date, Limit: 23, Match: everyThird}
	pg, err := l.Read(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	got := hosts(pg.Rows)
	keys := slices.Clone(pg.Keys)
	// before compression: from a cursor at each of the newest 60 rows, the next 7
	all, err := l.Read(ctx, Query{Kind: Requests, Date: date, Limit: 60})
	if err != nil {
		t.Fatal(err)
	}
	base := map[string][]string{}
	for _, k := range all.Keys {
		c := cursorOf(int(k>>keyShift), k&offMask)
		p, err := l.Read(ctx, Query{Kind: Requests, Date: date, Limit: 7, Cursor: c})
		if err != nil {
			t.Fatal(err)
		}
		base[c] = hosts(p.Rows)
	}
	if !compressed(l.compressOne(ctx, "requests-2026-12-05.jsonl")) {
		t.Fatal("not compressed")
	}
	if names := l.names(); !slices.Equal(names, []string{"requests-2026-12-05.jsonl.gz"}) {
		t.Fatalf("files %v", names)
	}
	q.Cursor = pg.Next
	rest, _ := readAll(t, l.Log, q)
	got = append(got, hosts(rest)...)
	if !slices.Equal(got, want) {
		t.Fatalf("after compression: %d rows, want %d", len(got), len(want))
	}
	q.Cursor = ""
	pg2, err := l.Read(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pg2.Keys, keys) {
		t.Fatalf("keys changed: %v vs %v", pg2.Keys, keys)
	}
	// every cursor (most of them in the middle of a member) continues the same
	for c, w := range base {
		p, err := l.Read(ctx, Query{Kind: Requests, Date: date, Limit: 7, Cursor: c})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(hosts(p.Rows), w) {
			t.Fatalf("cursor %s: %v, want %v", c, hosts(p.Rows), w)
		}
	}
}

func TestReadBudget(t *testing.T) {
	for _, gz := range []bool{false, true} {
		for _, by := range []string{"bytes", "time"} {
			name := by
			if gz {
				name += "-gz"
			}
			t.Run(name, func(t *testing.T) {
				smallChunks(t, 2000)
				dir := filepath.Join(t.TempDir(), "c")
				want := pastDay(t, dir, 400)
				l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), func(o *Options) {
					o.MemberBytes = 2 << 10
					if by == "bytes" {
						o.ReadMaxBytes = 1
					}
				})
				if by == "time" {
					var n atomic.Int64
					l.readNow = func() time.Time { return t0.Add(time.Duration(n.Add(1)) * 10 * time.Second) }
				}
				if gz && !compressed(l.compressOne(context.Background(), "requests-2026-12-05.jsonl")) {
					t.Fatal("not compressed")
				}
				rows, pages := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-05", Limit: 1000, Match: everyThird})
				if !slices.Equal(hosts(rows), want) {
					t.Fatalf("%d rows, want %d", len(rows), len(want))
				}
				stopped := 0
				for _, p := range pages {
					if p.Stopped != "" {
						stopped++
						if p.Stopped != by || p.Next == "" || p.Scanned == 0 {
							t.Fatalf("page %+v", p)
						}
					}
				}
				if stopped < 5 {
					t.Fatalf("stopped %d times", stopped)
				}
			})
		}
	}
}

func TestReadDamaged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	pastDay(t, dir, 300)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), func(o *Options) { o.MemberBytes = 2 << 10 })
	if !compressed(l.compressOne(context.Background(), "requests-2026-12-05.jsonl")) {
		t.Fatal("not compressed")
	}
	// a second, intact part
	writeFile(t, dir, "requests-2026-12-05.1.jsonl", []Row{reqRow(t0.Add(-time.Hour*20), "later.example.com", 3)}, false)
	path := filepath.Join(dir, "requests-2026-12-05.jsonl.gz")
	b, _ := os.ReadFile(path)
	f, _ := os.Open(path)
	ix := buildIndex(f, nil)
	f.Close()
	if len(ix.members) < 6 {
		t.Fatalf("members %d", len(ix.members))
	}
	mid := ix.members[len(ix.members)/2]
	for i := mid.cOff + 20; i < mid.cOff+60; i++ {
		b[i] ^= 0xff
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	rows, pages := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-05", Limit: 50})
	damaged := slices.ContainsFunc(pages, func(p Page) bool { return p.Damaged })
	if !damaged || len(rows) == 0 || rows[0].Host != "later.example.com" || len(rows) >= 301 {
		t.Fatalf("damaged %v rows %d first %v", damaged, len(rows), rows[0].Host)
	}
	// every row read is a real one
	for _, r := range rows {
		if r.V != 1 || r.Host == "" {
			t.Fatalf("row %+v", r)
		}
	}
}

func TestReadBadCursorAndDate(t *testing.T) {
	l := newTestLog(t, func(o *Options) { o.PartBytes = 1024 })
	for i := range 20 {
		l.Add(Requests, reqRow(t0, hostN(i), i))
	}
	l.flush()
	ctx := context.Background()
	for _, c := range []string{"x", "1-", "-1", "12345-1", "1-1234567890123", "1-2-3", " 1-2"} {
		if _, err := l.Read(ctx, Query{Kind: Requests, Date: "2026-12-06", Cursor: c}); !errors.Is(err, ErrBadCursor) {
			t.Fatalf("%q: %v", c, err)
		}
	}
	for _, d := range []string{"2026-13-01", "2026-12-6", "", "../x"} {
		if _, err := l.Read(ctx, Query{Kind: Requests, Date: d}); !errors.Is(err, ErrBadDate) {
			t.Fatalf("%q: %v", d, err)
		}
	}
	parts, _ := l.dayParts(Requests, "2026-12-06")
	last := parts[len(parts)-1].idx
	// an offset past the end clamps to the end of that part
	pg, err := l.Read(ctx, Query{Kind: Requests, Date: "2026-12-06", Cursor: cursorOf(last, 999999999), Limit: 1})
	if err != nil || len(pg.Rows) != 1 || pg.Rows[0].Host != hostN(19) || pg.Gone {
		t.Fatalf("clamped: %+v %v", pg, err)
	}
	// the cursor's part deleted: Gone, the older parts follow
	pg, _ = l.Read(ctx, Query{Kind: Requests, Date: "2026-12-06", Limit: 1})
	l.close()
	if err := os.Remove(filepath.Join(l.dir, fileName(Requests, "2026-12-06", last, false))); err != nil {
		t.Fatal(err)
	}
	pg, err = l.Read(ctx, Query{Kind: Requests, Date: "2026-12-06", Cursor: pg.Next, Limit: 100})
	if err != nil || !pg.Gone || len(pg.Rows) == 0 || pg.Rows[0].Host == hostN(19) {
		t.Fatalf("gone: %+v %v", pg, err)
	}
	// a day without files
	pg, err = l.Read(ctx, Query{Kind: Closed, Date: "2026-12-01"})
	if err != nil || len(pg.Rows) != 0 || pg.Next != "" {
		t.Fatalf("empty day: %+v %v", pg, err)
	}
}

func TestReadSeenFacets(t *testing.T) {
	l := newTestLog(t, nil)
	for i := range 50 {
		r := reqRow(t0, hostN(i), i)
		r.DevID = int64(i % 4)
		l.Add(Requests, r)
	}
	l.flush()
	var seen int
	devs := map[int64]bool{}
	pg, err := l.Read(context.Background(), Query{Kind: Requests, Date: "2026-12-06",
		Seen:  func(r *Row) { seen++; devs[r.DevID] = true },
		Match: func(r *Row) bool { return r.DevID == 1 }})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 50 || len(devs) != 4 || len(pg.Rows) != 13 {
		t.Fatalf("seen %d devs %v rows %d", seen, devs, len(pg.Rows))
	}
}

func TestReadConcurrencyLimit(t *testing.T) {
	l := newTestLog(t, nil)
	l.readWait = 100 * time.Millisecond
	l.Add(Requests, reqRow(t0, "a.example.com", 1))
	l.flush()
	// two reads in progress
	l.readSem <- struct{}{}
	l.readSem <- struct{}{}
	start := time.Now()
	if _, err := l.Read(context.Background(), Query{Kind: Requests, Date: "2026-12-06"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("third read: %v", err)
	}
	if time.Since(start) < 90*time.Millisecond {
		t.Fatal("did not wait")
	}
	<-l.readSem
	if pg, err := l.Read(context.Background(), Query{Kind: Requests, Date: "2026-12-06"}); err != nil || len(pg.Rows) != 1 {
		t.Fatalf("after one ended: %+v %v", pg, err)
	}
	<-l.readSem
}

func TestDaysAndUsage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	put := func(name string, size int) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("requests-2026-12-06.jsonl", 300)
	put("closed-2026-12-06.jsonl", 100)
	put("requests-2026-12-05.jsonl.gz", 50)
	put("closed-2026-12-05.jsonl.gz", 20)
	put("closed-2026-12-05.1.jsonl.gz", 5)
	put("requests-2026-12-03.jsonl", 7)
	put("requests-2026-12-03.jsonl.gz.tmp", 1000)
	put("readme.txt", 1000)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	days, u, err := l.Days()
	if err != nil {
		t.Fatal(err)
	}
	want := []Day{
		{Date: "2026-12-06", ClosedBytes: 100, RequestsBytes: 300, Files: 2},
		{Date: "2026-12-05", ClosedBytes: 25, RequestsBytes: 50, Files: 3, Compressed: true},
		{Date: "2026-12-03", RequestsBytes: 7, Files: 1},
	}
	if !slices.Equal(days, want) {
		t.Fatalf("days %+v", days)
	}
	if u != (Usage{Bytes: 482, Days: 3, Files: 6, Oldest: "2026-12-03"}) {
		t.Fatalf("usage %+v", u)
	}
	empty := makeLog(t, filepath.Join(t.TempDir(), "none"), newClock(t0), newDisk(1, 1), nil)
	if d, u, err := empty.Days(); err != nil || len(d) != 0 || u != (Usage{}) {
		t.Fatalf("missing dir: %v %+v %v", d, u, err)
	}
}
