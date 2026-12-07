package main

// Status collection for the report mode: the same numbers as
// relay.StatusScript (internal/relay/status.go), read in Go.

import (
	"bufio"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// statusReader reads the raw counters of one sample.
type statusReader struct {
	proc      string // /proc (the hidden -proc flag points it at a fake tree)
	osRelease string // /etc/os-release
	// disk returns total and used bytes of "/" (statfs; linux only).
	disk func() (total, used int64, ok bool)
	// machine returns uname -m ("" = unknown).
	machine func() string
}

func newStatusReader(proc string) *statusReader {
	return &statusReader{proc: proc, osRelease: "/etc/os-release", disk: diskRoot, machine: unameMachine}
}

// rawSample is one reading; cpuTotal / cpuIdle are jiffies since boot.
type rawSample struct {
	at                 time.Time // monotonic clock reading
	cpuOK              bool
	cpuTotal, cpuIdle  float64
	memTotal, memAvail int64
	diskTotal          int64
	diskUsed           int64
	netOK              bool
	rx, tx             int64
	uptime             int64
	load1, load5       float64
	load15             float64
	os, arch           string
}

func (r *statusReader) read(now time.Time) rawSample {
	s := rawSample{at: now}
	s.cpuTotal, s.cpuIdle, s.cpuOK = r.cpu()
	s.memTotal, s.memAvail = r.mem()
	if r.disk != nil {
		if t, u, ok := r.disk(); ok {
			s.diskTotal, s.diskUsed = t, u
		}
	}
	s.rx, s.tx, s.netOK = r.net()
	s.uptime = r.upt()
	s.load1, s.load5, s.load15 = r.loadavg()
	s.os = sanitize(r.osID())
	m := ""
	if r.machine != nil {
		m = r.machine()
	}
	if m == "" {
		m = goarchMachine(runtime.GOARCH)
	}
	s.arch = sanitize(m)
	return s
}

// cpu: total = the first 8 fields of the "cpu " line, idle = idle + iowait
// (as the awk of StatusScript).
func (r *statusReader) cpu() (total, idle float64, ok bool) {
	f, err := os.Open(filepath.Join(r.proc, "stat"))
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 5 || fs[0] != "cpu" {
			continue
		}
		for i := 1; i <= 8 && i < len(fs); i++ {
			v, _ := strconv.ParseFloat(fs[i], 64)
			total += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
		return total, idle, true
	}
	return 0, 0, false
}

// mem: MemTotal and MemAvailable (MemFree+Buffers+Cached on old kernels), bytes.
func (r *statusReader) mem() (total, avail int64) {
	f, err := os.Open(filepath.Join(r.proc, "meminfo"))
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	var t, a, free, buf, cached float64
	hasAvail := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(fs[1], 64)
		if err != nil {
			continue
		}
		switch fs[0] {
		case "MemTotal:":
			t = v
		case "MemAvailable:":
			a, hasAvail = v, true
		case "MemFree:":
			free = v
		case "Buffers:":
			buf = v
		case "Cached:":
			cached = v
		}
	}
	if !hasAvail {
		a = free + buf + cached
	}
	total, avail = int64(t*1024), int64(a*1024)
	if avail > total {
		avail = total
	}
	return total, avail
}

// skipIface: loopback and virtual interfaces (as StatusScript).
func skipIface(n string) bool {
	if n == "lo" {
		return true
	}
	for _, p := range []string{"docker", "veth", "br-", "virbr", "tun", "sy-"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// net sums rx/tx bytes of the real interfaces.
func (r *statusReader) net() (rx, tx int64, ok bool) {
	f, err := os.Open(filepath.Join(r.proc, "net", "dev"))
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, rest, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		name = strings.TrimSpace(name)
		if skipIface(name) {
			continue
		}
		fs := strings.Fields(rest)
		if len(fs) < 9 {
			continue
		}
		a, _ := strconv.ParseInt(fs[0], 10, 64)
		b, _ := strconv.ParseInt(fs[8], 10, 64)
		rx += a
		tx += b
	}
	return rx, tx, true
}

func (r *statusReader) firstFields(name string) []string {
	b, err := os.ReadFile(filepath.Join(r.proc, name))
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

func (r *statusReader) upt() int64 {
	fs := r.firstFields("uptime")
	if len(fs) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(fs[0], 64)
	if err != nil || v < 0 || math.IsNaN(v) {
		return 0
	}
	return int64(math.Round(v))
}

func (r *statusReader) loadavg() (l1, l5, l15 float64) {
	fs := r.firstFields("loadavg")
	p := func(i int) float64 {
		if i >= len(fs) {
			return 0
		}
		v, err := strconv.ParseFloat(fs[i], 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0
		}
		return v
	}
	return p(0), p(1), p(2)
}

// osID is ID= of /etc/os-release.
func (r *statusReader) osID() string {
	b, err := os.ReadFile(r.osRelease)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ID="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// sanitize keeps [A-Za-z0-9._-] (as tr -cd in StatusScript), at most 32.
func sanitize(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
			b.WriteRune(c)
			if b.Len() >= 32 {
				break
			}
		}
	}
	return b.String()
}

// goarchMachine maps GOARCH to the uname -m spelling (fallback only).
func goarchMachine(a string) string {
	switch a {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return a
}

// statusBody is the status part of a report.
type statusBody struct {
	CPU       *float64 `json:"cpu,omitempty"`
	MemTotal  int64    `json:"memTotal"`
	MemAvail  int64    `json:"memAvail"`
	DiskTotal int64    `json:"diskTotal"`
	DiskUsed  int64    `json:"diskUsed"`
	RX        int64    `json:"rx"`
	TX        int64    `json:"tx"`
	RXRate    *int64   `json:"rxRate,omitempty"` // bytes per second
	TXRate    *int64   `json:"txRate,omitempty"`
	Uptime    int64    `json:"uptime"`
	Load1     float64  `json:"load1"`
	Load5     float64  `json:"load5"`
	Load15    float64  `json:"load15"`
	OS        string   `json:"os"`
	Arch      string   `json:"arch"`
}

// buildStatus turns cur into a status body; CPU % and rates need prev
// (taken earlier by this process: the monotonic clock gives the interval).
func buildStatus(prev *rawSample, cur rawSample) statusBody {
	b := statusBody{MemTotal: cur.memTotal, MemAvail: cur.memAvail, DiskTotal: cur.diskTotal, DiskUsed: cur.diskUsed,
		RX: cur.rx, TX: cur.tx, Uptime: cur.uptime, Load1: round(cur.load1, 2), Load5: round(cur.load5, 2),
		Load15: round(cur.load15, 2), OS: cur.os, Arch: cur.arch}
	if prev == nil {
		return b
	}
	if prev.cpuOK && cur.cpuOK {
		var p float64
		if d := cur.cpuTotal - prev.cpuTotal; d > 0 {
			p = (d - (cur.cpuIdle - prev.cpuIdle)) * 100 / d
		}
		p = round(min(max(p, 0), 100), 1)
		b.CPU = &p
	}
	if dt := cur.at.Sub(prev.at).Seconds(); dt > 0 && prev.netOK && cur.netOK && cur.rx >= prev.rx && cur.tx >= prev.tx {
		rr := int64(math.Round(float64(cur.rx-prev.rx) / dt))
		tr := int64(math.Round(float64(cur.tx-prev.tx) / dt))
		b.RXRate, b.TXRate = &rr, &tr
	}
	return b
}

func round(x float64, digits int) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	p := math.Pow(10, float64(digits))
	return math.Round(x*p) / p
}
