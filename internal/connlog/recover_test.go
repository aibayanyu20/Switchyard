package connlog

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func yesterdayRows(n int) []Row {
	var rows []Row
	for i := range n {
		rows = append(rows, reqRow(t0.Add(-24*time.Hour+time.Duration(i)*time.Millisecond), hostN(i), 443))
	}
	return rows
}

func TestRecoveryTmp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	orig := writeFile(t, dir, "requests-2026-12-05.jsonl", yesterdayRows(20), false)
	if err := os.WriteFile(filepath.Join(dir, "requests-2026-12-05.jsonl.gz.tmp"), []byte("half a gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.waitCompressed()
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
		t.Fatalf("files %v", got)
	}
	if !bytes.Equal(content(t, filepath.Join(dir, "requests-2026-12-05.jsonl.gz")), orig) {
		t.Fatal("content differs")
	}
}

func TestRecoveryBothPlainAndGz(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	rows := yesterdayRows(10)
	writeFile(t, dir, "requests-2026-12-05.jsonl", rows, false)
	writeFile(t, dir, "requests-2026-12-05.jsonl.gz", rows, true)
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
		t.Fatalf("files %v", got)
	}
	got, _ := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-05", Limit: 3})
	if len(got) != 10 {
		t.Fatalf("rows %d", len(got))
	}
}

func TestRecoveryPastDayPlain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	orig := writeFile(t, dir, "closed-2026-12-01.1.jsonl", []Row{closedRow(t0.AddDate(0, 0, -5), "a.example.com")}, false)
	writeFile(t, dir, "closed-2026-12-01.jsonl.gz", []Row{closedRow(t0.AddDate(0, 0, -5), "b.example.com")}, true)
	todayOrig := writeFile(t, dir, "closed-2026-12-06.jsonl", []Row{closedRow(t0, "c.example.com")}, false)
	if err := os.WriteFile(filepath.Join(dir, "requests-2026-12-02.jsonl"), nil, 0o600); err != nil { // empty past day
		t.Fatal(err)
	}
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.waitCompressed()
	want := []string{"closed-2026-12-01.1.jsonl.gz", "closed-2026-12-01.jsonl.gz", "closed-2026-12-06.jsonl"}
	if got := l.names(); !slices.Equal(got, want) {
		t.Fatalf("files %v", got)
	}
	if !bytes.Equal(content(t, filepath.Join(dir, "closed-2026-12-01.1.jsonl.gz")), orig) ||
		!bytes.Equal(content(t, filepath.Join(dir, "closed-2026-12-06.jsonl")), todayOrig) {
		t.Fatal("content")
	}
}

func TestRecoveryTornTail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	path := filepath.Join(dir, "requests-2026-12-06.jsonl")
	writeFile(t, dir, "requests-2026-12-06.jsonl", nil, false)
	var b bytes.Buffer
	b.Write(line(reqRow(t0, hostN(0), 443)))
	b.WriteString("this is not json\n")
	b.Write(line(reqRow(t0, hostN(1), 443)))
	b.Write(line(reqRow(t0, hostN(2), 443)))
	good := b.Len()
	b.WriteString(`{"v":1,"at":"2026-12-06T02:0`)
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	if st, _ := os.Stat(path); st.Size() != int64(good) {
		t.Fatalf("not cut: %d, want %d", st.Size(), good)
	}
	l.Add(Requests, reqRow(t0, hostN(3), 443))
	l.flush()
	pg, err := l.Read(context.Background(), Query{Kind: Requests, Date: "2026-12-06"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(hosts(pg.Rows), []string{hostN(3), hostN(2), hostN(1), hostN(0)}) || pg.Skipped != 1 || pg.Next != "" {
		t.Fatalf("read %v skipped %d next %q", hosts(pg.Rows), pg.Skipped, pg.Next)
	}
}

func TestCompressCrashEachStep(t *testing.T) {
	for _, step := range []string{"tmp-written", "renamed", "removed"} {
		t.Run(step, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "c")
			orig := writeFile(t, dir, "requests-2026-12-05.jsonl", yesterdayRows(50), false)
			crashed := make(chan struct{}, 1)
			testHook = func(s string) bool {
				if s == step {
					crashed <- struct{}{}
					return true
				}
				return false
			}
			t.Cleanup(func() { testHook = nil })
			clk, disk := newClock(t0), newDisk(50*gib, 100*gib)
			l := makeLog(t, dir, clk, disk, func(o *Options) { o.MemberBytes = 2 << 10 })
			if err := l.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-crashed:
			case <-time.After(5 * time.Second):
				t.Fatal("never reached the step")
			}
			l.waitCompressed()
			l.close()
			testHook = nil
			after := map[string][]string{
				"tmp-written": {"requests-2026-12-05.jsonl", "requests-2026-12-05.jsonl.gz.tmp"},
				"renamed":     {"requests-2026-12-05.jsonl", "requests-2026-12-05.jsonl.gz"},
				"removed":     {"requests-2026-12-05.jsonl.gz"},
			}[step]
			if got := dirNames(t, dir); !slices.Equal(got, after) {
				t.Fatalf("after the crash %v, want %v", got, after)
			}
			// a reader in the crash state sees every row once
			rows, _ := readAll(t, l.Log, Query{Kind: Requests, Date: "2026-12-05", Limit: 7})
			if len(rows) != 50 {
				t.Fatalf("rows in the crash state: %d", len(rows))
			}
			l2 := startLog(t, dir, clk, disk, nil)
			l2.waitCompressed()
			if got := l2.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz"}) {
				t.Fatalf("after restart: %v", got)
			}
			if !bytes.Equal(content(t, filepath.Join(dir, "requests-2026-12-05.jsonl.gz")), orig) {
				t.Fatal("content differs")
			}
		})
	}
}
