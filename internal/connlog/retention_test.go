package connlog

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// pastFiles writes one small file per kind for each of the n days before
// t0 (plain for odd days, gz for even ones).
func pastFiles(t *testing.T, dir string, n int) {
	t.Helper()
	for d := 1; d <= n; d++ {
		at := t0.AddDate(0, 0, -d)
		date := at.Format(dateLayout)
		gz := d%2 == 0
		writeFile(t, dir, fileName(Requests, date, 0, gz), []Row{reqRow(at, "r.example.com", 443)}, gz)
		writeFile(t, dir, fileName(Closed, date, 0, gz), []Row{closedRow(at, "c.example.com")}, gz)
	}
}

func datesOf(names []string) []string {
	var out []string
	for _, n := range names {
		if f, ok := parseName(n); ok && !slices.Contains(out, f.Date) {
			out = append(out, f.Date)
		}
	}
	slices.Sort(out)
	return out
}

func TestRetentionDays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	pastFiles(t, dir, 10)
	l := startLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.Add(Requests, reqRow(t0, "today.example.com", 443))
	l.flush()
	l.waitCompressed()
	want := []string{"2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06"}
	if got := datesOf(l.names()); !slices.Equal(got, want) {
		t.Fatalf("7 days: %v", got)
	}
	l.SetLimits(Limits{Enabled: true, KeepDays: 3, MaxBytes: 512 << 20})
	l.flush()
	if got := datesOf(l.names()); !slices.Equal(got, []string{"2026-12-04", "2026-12-05", "2026-12-06"}) {
		t.Fatalf("3 days: %v", got)
	}
	// both kinds of a kept day are still there
	if got := l.names(); !slices.Contains(got, "closed-2026-12-04.jsonl.gz") || !slices.Contains(got, "requests-2026-12-04.jsonl.gz") {
		t.Fatalf("kinds: %v", got)
	}
}

func TestRetentionSizeOldestFirst(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name string, size int) {
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("requests-2026-12-03.jsonl", 100)       // 2nd (day, part 0, requests)
	put("closed-2026-12-03.jsonl.gz", 100)      // 1st (day, part 0, closed): compressed size counts
	put("closed-2026-12-04.1.jsonl", 100)       // 4th
	put("closed-2026-12-04.jsonl", 100)         // 3rd
	put("requests-2026-12-05.jsonl", 100)       // kept
	put("closed-2026-12-05.jsonl.gz.tmp", 1000) // not counted, not deleted by size
	put("notes.txt", 1000)                      // foreign
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.SetLimits(Limits{Enabled: true, KeepDays: 30, MaxBytes: 250})
	l.retention()
	want := []string{"closed-2026-12-04.1.jsonl", "closed-2026-12-05.jsonl.gz.tmp", "notes.txt", "requests-2026-12-05.jsonl"}
	if got := l.names(); !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}
	l.SetLimits(Limits{Enabled: true, KeepDays: 30, MaxBytes: 100})
	l.retention()
	want = []string{"closed-2026-12-05.jsonl.gz.tmp", "notes.txt", "requests-2026-12-05.jsonl"}
	if got := l.names(); !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}
	if _, u, _ := l.Days(); u.Bytes != 100 || u.Files != 1 {
		t.Fatalf("usage %+v", u)
	}
}

func TestRetentionOpenFileAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "requests-2026-12-05.jsonl.gz"), bytes.Repeat([]byte("x"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	rowLen := len(line(reqRow(t0, hostN(0), 443)))
	// the writer's own calls, one batch per add (deterministic batches)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.SetLimits(Limits{Enabled: true, KeepDays: 7, MaxBytes: 4096})
	l.retention()
	t.Cleanup(func() { l.closeAll(false) })
	i := 0
	add := func(n int) {
		batch := make([]item, 0, n)
		for range n {
			batch = append(batch, item{k: Requests, r: reqRow(t0, hostN(i), 443)})
			i++
		}
		l.write(batch)
		l.flushAll()
	}
	under := (4096 - 1000) / rowLen // fits next to yesterday's file
	add(under)
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-05.jsonl.gz", "requests-2026-12-06.jsonl"}) {
		t.Fatalf("under the cap: %v", got)
	}
	add(3) // over: yesterday goes first, the open file stays
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-06.jsonl"}) {
		t.Fatalf("older first: %v", got)
	}
	// the open file alone over the cap: rotated, its older part deleted
	first := i
	add(4096/rowLen + 2)
	if got := l.names(); len(got) != 0 && !slices.Equal(got, []string{"requests-2026-12-06.1.jsonl"}) {
		t.Fatalf("after rotation: %v", got)
	}
	add(2)
	if got := l.names(); !slices.Equal(got, []string{"requests-2026-12-06.1.jsonl"}) {
		t.Fatalf("writing goes on in the next part: %v", got)
	}
	h := fileHosts(t, filepath.Join(dir, "requests-2026-12-06.1.jsonl"))
	if len(h) != 2 || h[0] != hostN(first+4096/rowLen+2) {
		t.Fatalf("new part: %v", h)
	}
}

func TestRetentionWhileOffOrPaused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c")
	pastFiles(t, dir, 10)
	l := makeLog(t, dir, newClock(t0), newDisk(50*gib, 100*gib), nil)
	l.SetLimits(Limits{Enabled: false, KeepDays: 7, MaxBytes: 512 << 20})
	if err := l.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if got := datesOf(l.names()); len(got) != 6 || got[0] != "2026-11-30" {
		t.Fatalf("off: %v", got)
	}
	if l.Add(Requests, reqRow(t0, "a.example.com", 443)) {
		t.Fatal("queued while off")
	}
	// paused (disk low) and on: aging still deletes
	l.disk.set(100<<20, 100*gib)
	l.SetLimits(Limits{Enabled: true, KeepDays: 2, MaxBytes: 512 << 20})
	l.flush()
	if s := l.Status(); s.Paused != PauseDiskLow {
		t.Fatalf("not paused: %+v", s)
	}
	if got := datesOf(l.names()); !slices.Equal(got, []string{"2026-12-05"}) {
		t.Fatalf("paused: %v", got)
	}
}
