package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mk(id string, up, down int64, rule, ip string) conn {
	c := conn{ID: id, Upload: up, Download: down, Rule: rule}
	c.Metadata.SourceIP = ip
	return c
}

func TestCollectorDeltasHoursAndExport(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0) // inside some hour
	c := newCollector(dir, func() time.Time { return now })
	c.readNet = func() (int64, int64, bool) { return 0, 0, false }
	r12 := "inbound=[sy-trojan] auth_user=s12 => route(direct)"
	c.Observe([]conn{mk("a", 100, 1000, r12, "1.1.1.1"), mk("b", 5, 5, "auth_user=u => route(direct)", "2.2.2.2"), mk("x", 9, 9, "final", "")})
	c.Observe([]conn{mk("a", 150, 3000, r12, "1.1.1.1"), mk("c", 10, 10, r12, "3.3.3.3")})
	// a disappears; reappearing id must not double count
	c.Observe([]conn{mk("c", 20, 30, r12, "3.3.3.3")})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	// next hour
	now = now.Add(time.Hour)
	c.Observe([]conn{mk("c", 25, 40, r12, "3.3.3.3")})
	_ = c.Flush()

	// restart: a new collector continues the stored hour
	c2 := newCollector(dir, func() time.Time { return now })
	c2.readNet = c.readNet
	c2.Observe([]conn{mk("d", 1, 1, r12, "4.4.4.4")})
	_ = c2.Flush()

	var out bytes.Buffer
	if err := export([]string{"-dir", dir, "-since", "0"}, &out); err != nil {
		t.Fatal(err)
	}
	var lines []ExportLine
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		var l ExportLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, l)
	}
	if len(lines) != 2 {
		t.Fatalf("lines %d", len(lines))
	}
	h1 := lines[0].Users["s12"]
	if h1.Up != 170 || h1.Down != 3030 || h1.Conns != 2 || h1.IPs != 2 {
		t.Fatalf("hour1 s12 = %+v", h1)
	}
	if lines[0].Users["u"].Up != 5 {
		t.Fatalf("owner %+v", lines[0].Users["u"])
	}
	h2 := lines[1].Users["s12"]
	// c: +5 up +10 down (seen before the hour change), d: new conn after restart
	if h2.Up != 6 || h2.Down != 11 || h2.Conns != 1 || h2.IPs != 2 {
		t.Fatalf("hour2 s12 = %+v", h2)
	}
	var since bytes.Buffer
	_ = export([]string{"-dir", dir, "-since", "1800003600"}, &since)
	if bytes.Count(since.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("since filter: %s", since.String())
	}
}

func newTestCollector(t *testing.T, dir string, now time.Time) *Collector {
	t.Helper()
	c := newCollector(dir, func() time.Time { return now })
	c.readNet = func() (int64, int64, bool) { return 0, 0, false }
	return c
}

func snap(up, down int64, conns ...conn) snapshot {
	return snapshot{UploadTotal: up, DownloadTotal: down, Connections: conns}
}

const rS12 = "inbound=[sy-trojan] auth_user=s12 => route(direct)"

// Finding #4: restarting the agent must not re-add the bytes live
// connections already moved.
func TestRestartDoesNotDoubleCount(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	const gb8 = int64(8) << 30
	a := newTestCollector(t, dir, now)
	a.Observe([]conn{mk("q", gb8, gb8, rS12, "1.1.1.1")})
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	b := newTestCollector(t, dir, now)
	b.Observe([]conn{mk("q", gb8+1<<20, gb8+2<<20, rS12, "1.1.1.1"), mk("new", 7, 9, rS12, "1.1.1.1")})
	u := b.cur.Users["s12"]
	if u.Up != gb8+1<<20+7 || u.Down != gb8+2<<20+9 || u.Conns != 2 {
		t.Fatalf("after restart %+v", u)
	}
}

// Upgrading from an agent without a state file: the first snapshot is a
// baseline when buckets already exist.
func TestNoStateWithBucketsBaselines(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	a := newTestCollector(t, dir, now)
	a.Observe([]conn{mk("q", 1000, 1000, rS12, "")})
	_ = a.Flush()
	if err := os.Remove(filepath.Join(dir, stateFile)); err != nil {
		t.Fatal(err)
	}
	b := newTestCollector(t, dir, now)
	b.Observe([]conn{mk("q", 1500, 1200, rS12, "")})
	b.Observe([]conn{mk("q", 1600, 1300, rS12, "")})
	u := b.cur.Users["s12"]
	if u.Up != 1100 || u.Down != 1100 || u.Conns != 1 {
		t.Fatalf("baseline %+v", u)
	}
}

// Finding #5: bytes of connections that closed after their last poll, or
// opened and closed between polls, are recovered from the totals.
func TestClosedConnectionBytesFromTotals(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	c := newTestCollector(t, dir, now)
	c.estimateClosed = true
	c.ObserveSnapshot(snap(100, 1000, mk("a", 100, 1000, rS12, "")))
	// a closed after moving +50/+500 more
	c.ObserveSnapshot(snap(150, 1500))
	u := c.cur.Users["s12"]
	if u.Up != 150 || u.Down != 1500 {
		t.Fatalf("tail %+v", u)
	}
	// a short connection between polls (+1000/+1000) while s12 and an
	// unauthenticated connection move equal bytes: s12 gets half
	c.ObserveSnapshot(snap(150+20, 1500+20, mk("b", 10, 10, rS12, ""), mk("n", 10, 10, "final", "")))
	c.ObserveSnapshot(snap(170+20+1000, 1520+20+1000, mk("b", 20, 20, rS12, ""), mk("n", 20, 20, "final", "")))
	u = c.cur.Users["s12"]
	if u.Up != 150+20+500 || u.Down != 1500+20+500 {
		t.Fatalf("short %+v", u)
	}
	// b closed (last poll +10/+10) while n moved +30/+30 and others +300:
	// s12 gets 10/40 of the 300
	c.ObserveSnapshot(snap(1190+330, 2540+330, mk("n", 50, 50, "final", "")))
	u = c.cur.Users["s12"]
	if u.Up != 670+75 || u.Down != 2020+75 {
		t.Fatalf("closed weight %+v", u)
	}
	// n closed: its tail belongs to unauthenticated traffic, s12 unchanged
	c.ObserveSnapshot(snap(1560, 2910))
	// nothing live and nothing just closed: the hour's per-user share is used
	c.ObserveSnapshot(snap(1660, 3010))
	u = c.cur.Users["s12"]
	if u.Up != 745+100 || u.Down != 2095+100 {
		t.Fatalf("idle %+v", u)
	}
}

// Totals going down (sing-box restart) only re-baseline; skew between the
// totals and the per-connection counters nets out across polls.
func TestTotalsResetAndSkew(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	c := newTestCollector(t, dir, now)
	c.estimateClosed = true
	c.ObserveSnapshot(snap(1000, 1000, mk("a", 1000, 1000, rS12, "")))
	c.ObserveSnapshot(snap(10, 10, mk("z", 10, 10, rS12, "")))
	u := c.cur.Users["s12"]
	if u.Up != 1010 || u.Down != 1010 {
		t.Fatalf("reset %+v", u)
	}
	// totals ahead of the per-connection counter by 5, then caught up
	c.ObserveSnapshot(snap(25, 25, mk("z", 20, 20, rS12, "")))
	c.ObserveSnapshot(snap(30, 30, mk("z", 30, 30, rS12, "")))
	c.ObserveSnapshot(snap(40, 40, mk("z", 35, 35, rS12, "")))
	u = c.cur.Users["s12"]
	if u.Up != 1040 || u.Down != 1040 {
		t.Fatalf("skew %+v", u)
	}
	// first snapshot after a restart: totals are only a baseline
	_ = c.Flush()
	c2 := newTestCollector(t, dir, now)
	c2.ObserveSnapshot(snap(5000, 5000, mk("z", 45, 45, rS12, "")))
	if u := c2.cur.Users["s12"]; u.Up != 1050 || u.Down != 1050 {
		t.Fatalf("restart totals %+v", u)
	}
}

func TestShare(t *testing.T) {
	got := share(10, map[string]int64{"a": 1, "b": 2, "": 2})
	if got["a"] != 2 || got["b"] != 4 || len(got) != 2 {
		t.Fatalf("share %v", got)
	}
	if len(share(5, map[string]int64{"": 3})) != 0 || len(share(5, nil)) != 0 {
		t.Fatal("unowned share")
	}
}

// Production default: bytes no live connection explains are not split
// among subscribers (they could be unattributed relay traffic).
func TestClosedBytesNotEstimatedByDefault(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_800_000_000, 0)
	c := newTestCollector(t, dir, now)
	c.ObserveSnapshot(snap(100, 1000, mk("a", 100, 1000, rS12, "")))
	c.ObserveSnapshot(snap(5_000_000, 5_000_000, mk("a", 110, 1010, rS12, "")))
	u := c.cur.Users["s12"]
	if u.Up != 110 || u.Down != 1010 {
		t.Fatalf("unexplained bytes charged to s12: %+v", u)
	}
}
