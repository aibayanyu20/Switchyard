package connlog

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var cst = time.FixedZone("CST", 8*3600)

const gib = 1 << 30

// fakeClock is a settable clock.
type fakeClock struct{ ns atomic.Int64 }

func newClock(t time.Time) *fakeClock {
	c := &fakeClock{}
	c.ns.Store(t.UnixNano())
	return c
}

func (c *fakeClock) now() time.Time      { return time.Unix(0, c.ns.Load()) }
func (c *fakeClock) set(t time.Time)     { c.ns.Store(t.UnixNano()) }
func (c *fakeClock) add(d time.Duration) { c.ns.Add(int64(d)) }
func (c *fakeClock) date(days int) string {
	return c.now().In(cst).AddDate(0, 0, days).Format(dateLayout)
}
func (c *fakeClock) at(days int, hms string) time.Time {
	d := c.date(days)
	t, err := time.ParseInLocation("2006-01-02 15:04:05.000", d+" "+hms, cst)
	if err != nil {
		panic(err)
	}
	return t
}

// fakeDisk is a settable free-space source.
type fakeDisk struct {
	free, total atomic.Uint64
	fail        atomic.Bool
}

func newDisk(free, total uint64) *fakeDisk {
	d := &fakeDisk{}
	d.set(free, total)
	return d
}

func (d *fakeDisk) set(free, total uint64) { d.free.Store(free); d.total.Store(total) }

func (d *fakeDisk) stat(string) (DiskStat, error) {
	if d.fail.Load() {
		return DiskStat{}, ErrDiskUnknown
	}
	return DiskStat{Free: d.free.Load(), Total: d.total.Load()}, nil
}

type testLog struct {
	*Log
	t    *testing.T
	dir  string
	clk  *fakeClock
	disk *fakeDisk
}

// t0 is the default start: 2026-12-06 10:00 CST.
var t0 = time.Date(2026, 12, 6, 10, 0, 0, 0, cst)

// makeLog returns a Log on dir (not started).
func makeLog(t *testing.T, dir string, clk *fakeClock, disk *fakeDisk, mod func(*Options)) *testLog {
	t.Helper()
	o := Options{Dir: dir, Now: clk.now, Location: cst, DiskFree: disk.stat, Logger: slog.New(slog.DiscardHandler),
		FlushEvery: 10 * time.Millisecond, DiskEvery: time.Nanosecond, RetentionEvery: time.Hour, CompressRetry: time.Hour}
	if mod != nil {
		mod(&o)
	}
	return &testLog{Log: New(o), t: t, dir: dir, clk: clk, disk: disk}
}

// newTestLog starts a Log in a new temp dir.
func newTestLog(t *testing.T, mod func(*Options)) *testLog {
	t.Helper()
	return startLog(t, filepath.Join(t.TempDir(), "logs", "connections"), newClock(t0), newDisk(50*gib, 100*gib), mod)
}

func startLog(t *testing.T, dir string, clk *fakeClock, disk *fakeDisk, mod func(*Options)) *testLog {
	t.Helper()
	l := makeLog(t, dir, clk, disk, mod)
	if err := l.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close(context.Background()) })
	return l
}

func (l *testLog) flush() {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Flush(ctx); err != nil {
		l.t.Fatal(err)
	}
}

func (l *testLog) close() {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Close(ctx); err != nil {
		l.t.Fatal(err)
	}
}

// waitCompressed waits until the compressor has nothing left.
func (l *testLog) waitCompressed() {
	l.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if l.cq.pending() == 0 {
			return
		}
	}
	l.t.Fatal("compression never finished")
}

func (l *testLog) names() []string {
	l.t.Helper()
	return dirNames(l.t, l.dir)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func reqRow(at time.Time, host string, port int) Row {
	return Row{At: at, Result: "proxy", DevID: 3, DevName: "手机", Src: "10.0.0.5", Net: "tcp", Host: host, Port: port,
		Rule: "domain_suffix=example.com", Route: Route{Kind: "direct", Ref: "direct", Name: "直连", Tag: "direct"}}
}

func closedRow(end time.Time, host string) Row {
	return Row{ID: "id-" + host, Start: end.Add(-time.Minute), End: end, Path: "proxy", Up: 10, Down: 20, Net: "tcp", Host: host,
		Port: 443, Route: Route{Kind: "node", Ref: "node:7", Name: "东京", Tag: "node-7", Chains: []string{"node-7"}}}
}

// line encodes a row as the writer does.
func line(r Row) []byte {
	r.V = RowVersion
	r.normTimes()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(r)
	return b.Bytes()
}

// writeFile writes a file of rows (gz: one gzip member per memberBytes).
func writeFile(t *testing.T, dir, name string, rows []Row, gz bool) []byte {
	t.Helper()
	var plain bytes.Buffer
	for _, r := range rows {
		plain.Write(line(r))
	}
	data := plain.Bytes()
	if gz {
		var z bytes.Buffer
		zw := gzip.NewWriter(&z)
		_, _ = zw.Write(data)
		_ = zw.Close()
		data = z.Bytes()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return plain.Bytes()
}

// content returns a file's bytes (decompressed when .gz).
func content(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(path, ".gz") {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if b, err = io.ReadAll(zr); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// lines returns the hosts of the rows in a file, in file order.
func fileHosts(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for _, ln := range strings.Split(strings.TrimSuffix(string(content(t, path)), "\n"), "\n") {
		if ln == "" {
			continue
		}
		var r Row
		if err := json.Unmarshal([]byte(ln), &r); err != nil {
			t.Fatalf("%s: bad line %q: %v", path, ln, err)
		}
		if r.V != RowVersion {
			t.Fatalf("%s: v %d", path, r.V)
		}
		out = append(out, r.Host)
	}
	return out
}

// readAll pages through a day; it fails on a duplicate key.
func readAll(t *testing.T, l *Log, q Query) ([]Row, []Page) {
	t.Helper()
	var rows []Row
	var pages []Page
	seen := map[int64]bool{}
	for i := 0; ; i++ {
		if i > 100000 {
			t.Fatal("no end")
		}
		pg, err := l.Read(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for j, k := range pg.Keys {
			if seen[k] {
				t.Fatalf("key %d twice (row %s)", k, pg.Rows[j].Host)
			}
			seen[k] = true
		}
		rows = append(rows, pg.Rows...)
		pages = append(pages, pg)
		if pg.Next == "" {
			return rows, pages
		}
		q.Cursor = pg.Next
	}
}

func hosts(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Host
	}
	return out
}

func reversed(s []string) []string {
	s = slices.Clone(s)
	slices.Reverse(s)
	return s
}

func hostN(i int) string { return fmt.Sprintf("h%04d.example.com", i) }

// compressed is compressOne's done.
func compressed(done, _ bool) bool { return done }
