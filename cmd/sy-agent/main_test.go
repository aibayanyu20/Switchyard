package main

import (
	"bufio"
	"bytes"
	"encoding/json"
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
