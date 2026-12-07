package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeProc(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const netDev1 = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 99999     10    0    0    0     0          0         0  99999     10    0    0    0     0       0          0
  eth0: 1000      10    0    0    0     0          0         0   2000     20    0    0    0     0       0          0
  ens5: 500       10    0    0    0     0          0         0    100     20    0    0    0     0       0          0
docker0: 7777     10    0    0    0     0          0         0   7777     10    0    0    0     0       0          0
virbr0: 7777      10    0    0    0     0          0         0   7777     10    0    0    0     0       0          0
sy-tun: 7777      10    0    0    0     0          0         0   7777     10    0    0    0     0       0          0
`

func fakeProc(t *testing.T) (string, *statusReader) {
	t.Helper()
	dir := t.TempDir()
	writeProc(t, dir, map[string]string{
		"stat":    "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 50 0 50 350 50 0 0 0 0 0\n",
		"meminfo": "MemTotal:        2000000 kB\nMemFree:          100000 kB\nMemAvailable:    1500000 kB\nBuffers: 1 kB\nCached: 2 kB\n",
		"net/dev": netDev1,
		"uptime":  "527571.42 1000.00\n",
		"loadavg": "0.08 0.04 0.01 1/123 4567\n",
	})
	osr := filepath.Join(t.TempDir(), "os-release")
	writeProc(t, filepath.Dir(osr), map[string]string{"os-release": "NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n"})
	r := newStatusReader(dir)
	r.osRelease = osr
	r.disk = func() (int64, int64, bool) { return 100 << 30, 40 << 30, true }
	r.machine = func() string { return "x86_64" }
	return dir, r
}

func TestStatusFromFakeProc(t *testing.T) {
	dir, r := fakeProc(t)
	t0 := time.Now()
	a := r.read(t0)
	if !a.cpuOK || a.cpuTotal != 1000 || a.cpuIdle != 800 {
		t.Fatalf("cpu %+v", a)
	}
	if a.memTotal != 2000000*1024 || a.memAvail != 1500000*1024 {
		t.Fatalf("mem %+v", a)
	}
	if a.rx != 1500 || a.tx != 2100 || a.uptime != 527571 || a.load1 != 0.08 || a.load15 != 0.01 {
		t.Fatalf("net/uptime/load %+v", a)
	}
	if a.os != "ubuntu" || a.arch != "x86_64" || a.diskTotal != 100<<30 || a.diskUsed != 40<<30 {
		t.Fatalf("os/arch/disk %+v", a)
	}
	first := buildStatus(nil, a)
	if first.CPU != nil || first.RXRate != nil || first.TXRate != nil {
		t.Fatalf("first sample has no rates: %+v", first)
	}
	// 2 s later: +100 busy of 400 jiffies, +4000 rx / +1000 tx bytes
	writeProc(t, dir, map[string]string{
		"stat":    "cpu  150 0 150 950 150 0 0 0 0 0\n",
		"net/dev": strings.Replace(strings.Replace(netDev1, "  eth0: 1000 ", "  eth0: 5000 ", 1), "   2000     20", "   3000     20", 1),
		// old kernel: no MemAvailable
		"meminfo": "MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 20 kB\nCached: 30 kB\n",
	})
	b := r.read(t0.Add(2 * time.Second))
	st := buildStatus(&a, b)
	if st.CPU == nil || *st.CPU != 25 {
		t.Fatalf("cpu %v", st.CPU)
	}
	if st.RXRate == nil || *st.RXRate != 2000 || *st.TXRate != 500 {
		t.Fatalf("rates %v %v", st.RXRate, st.TXRate)
	}
	if st.MemTotal != 1000*1024 || st.MemAvail != 150*1024 {
		t.Fatalf("mem fallback %+v", st)
	}
	// counters going back (interface reset): no rate rather than a negative one
	if st := buildStatus(&b, a); st.RXRate != nil {
		t.Fatal("negative rate")
	}
	js, _ := json.Marshal(st)
	for _, k := range []string{`"cpu":25`, `"memTotal":`, `"diskUsed":`, `"rxRate":2000`, `"load1":0.08`, `"os":"ubuntu"`, `"arch":"x86_64"`, `"uptime":527571`} {
		if !strings.Contains(string(js), k) {
			t.Fatalf("missing %s in %s", k, js)
		}
	}
}

func TestStatusMissingProc(t *testing.T) {
	r := newStatusReader(filepath.Join(t.TempDir(), "nope"))
	r.osRelease = "/nonexistent"
	r.disk = nil
	r.machine = func() string { return "" }
	s := r.read(time.Now())
	if s.cpuOK || s.netOK || s.memTotal != 0 || s.arch == "" {
		t.Fatalf("%+v", s)
	}
	if sanitize(`ub"un;tu $(x)`) != "ubuntux" || len(sanitize(strings.Repeat("a", 50))) != 32 {
		t.Fatal("sanitize")
	}
}
