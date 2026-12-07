package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// panelFake answers reports with a scripted sequence of handlers.
type panelFake struct {
	mu     sync.Mutex
	bodies []reportBody
	auth   []string
	answer func(n int, w http.ResponseWriter)
}

func (p *panelFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var body reportBody
	_ = json.Unmarshal(b, &body)
	p.mu.Lock()
	p.bodies = append(p.bodies, body)
	p.auth = append(p.auth, r.Header.Get("Authorization")+"|"+r.Header.Get("Content-Type")+"|"+r.Method)
	n := len(p.bodies)
	p.mu.Unlock()
	if len(b) > maxReportBody {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	p.answer(n, w)
}

// testReporter returns a reporter against srv whose waits are recorded
// (and return at once); it stops after maxWaits waits.
func testReporter(t *testing.T, srvURL string, maxWaits int) (*reporter, *[]time.Duration, context.Context) {
	t.Helper()
	_, sr := fakeProc(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := newReporter(reportConfig{URL: srvURL, Token: testToken}, "")
	r.status = sr
	var waits []time.Duration
	var mu sync.Mutex
	r.wait = func(ctx context.Context, d time.Duration) bool {
		if d == probeGap {
			return ctx.Err() == nil // probe gaps are not part of the loop
		}
		mu.Lock()
		defer mu.Unlock()
		waits = append(waits, d)
		if len(waits) >= maxWaits {
			cancel()
			return false
		}
		return ctx.Err() == nil
	}
	var logs []string
	r.log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	t.Cleanup(func() {
		for _, l := range logs {
			if strings.Contains(l, testToken) {
				t.Errorf("token in log: %s", l)
			}
		}
	})
	return r, &waits, ctx
}

func TestReportNextAndBody(t *testing.T) {
	p := &panelFake{answer: func(n int, w http.ResponseWriter) {
		switch n {
		case 1:
			io.WriteString(w, `{"next":3}`)
		case 2:
			io.WriteString(w, `{"next":0.2}`) // clamped to 1 s
		case 3:
			io.WriteString(w, `{"next":9999}`) // clamped to 300 s
		default:
			io.WriteString(w, `{}`) // no next: 30 s
		}
	}}
	srv := httptest.NewServer(p)
	defer srv.Close()
	r, waits, ctx := testReporter(t, srv.URL+"/sub/agent/report", 5)
	r.run(ctx)
	want := []time.Duration{time.Second, 3 * time.Second, time.Second, 300 * time.Second, 30 * time.Second}
	if fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Fatalf("waits %v, want %v", *waits, want)
	}
	if len(p.bodies) != 4 {
		t.Fatalf("reports %d", len(p.bodies))
	}
	b := p.bodies[0]
	if b.V != 1 || b.Agent != version || b.OS != "ubuntu" || b.Arch != "x86_64" || b.MemTotal == 0 || b.Probes != nil {
		t.Fatalf("body %+v", b)
	}
	if b.CPU == nil || b.RXRate == nil {
		t.Fatal("the first report has CPU and rates (baseline sample)")
	}
	if p.auth[0] != "Bearer "+testToken+"|application/json|POST" {
		t.Fatalf("headers %q", p.auth[0])
	}
}

func TestReportBackoffAndAuth(t *testing.T) {
	p := &panelFake{answer: func(n int, w http.ResponseWriter) {
		switch {
		case n <= 5:
			w.WriteHeader(http.StatusBadGateway)
		case n == 6:
			io.WriteString(w, `{"next":3}`)
		case n <= 8:
			w.WriteHeader(http.StatusUnauthorized)
		case n == 9:
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}}
	srv := httptest.NewServer(p)
	defer srv.Close()
	r, waits, ctx := testReporter(t, srv.URL, 12)
	var logs []string
	r.log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	r.run(ctx)
	s, m := time.Second, time.Minute
	want := []time.Duration{s, 5 * s, 10 * s, 20 * s, 60 * s, 60 * s, 3 * s, 5 * m, 5 * m, 5 * m, 5 * s, 10 * s}
	if fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Fatalf("waits %v\nwant  %v", *waits, want)
	}
	// one line per state change: start, 502, ok, auth, 500
	if len(logs) != 5 || !strings.Contains(logs[1], "502") || !strings.Contains(logs[2], "ok") ||
		!strings.Contains(logs[3], "refused the token") || !strings.Contains(logs[4], "500") {
		t.Fatalf("logs %q", logs)
	}

	// network error: the same backoff
	srv.Close()
	r2, waits2, ctx2 := testReporter(t, srv.URL, 3)
	r2.run(ctx2)
	if fmt.Sprint(*waits2) != fmt.Sprint([]time.Duration{s, 5 * s, 10 * s}) {
		t.Fatalf("network waits %v", *waits2)
	}
}

func TestReportProbes(t *testing.T) {
	// an answering target and a refusing one (closed port); loopback only
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var accepted sync.WaitGroup
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() {
				defer accepted.Done()
				// nothing is ever sent by the prober
				c.SetReadDeadline(time.Now().Add(2 * time.Second))
				n, _ := c.Read(make([]byte, 1))
				if n != 0 {
					t.Error("probe sent data")
				}
				c.Close()
			}()
		}
	}()
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	openPort := l.Addr().(*net.TCPAddr).Port

	p := &panelFake{}
	p.answer = func(n int, w http.ResponseWriter) {
		if n == 1 {
			fmt.Fprintf(w, `{"next":3,"probe":[{"id":12,"host":"127.0.0.1","port":%d},{"id":13,"host":"127.0.0.1","port":%d},{"id":15,"host":"x","port":0}]}`,
				openPort, closedPort)
			return
		}
		io.WriteString(w, `{"next":3}`)
	}
	srv := httptest.NewServer(p)
	defer srv.Close()
	r, waits, ctx := testReporter(t, srv.URL, 3)
	r.run(ctx)
	// the results went out right away (no wait between report 1 and 2)
	if fmt.Sprint(*waits) != fmt.Sprint([]time.Duration{time.Second, 3 * time.Second, 3 * time.Second}) || len(p.bodies) != 3 {
		t.Fatalf("waits %v reports %d", *waits, len(p.bodies))
	}
	got := map[int64]probeResult{}
	for _, x := range p.bodies[1].Probes {
		got[x.ID] = x
	}
	if len(got) != 2 {
		t.Fatalf("probes %+v", p.bodies[1].Probes)
	}
	if x := got[12]; x.Sent != 3 || x.Lost != 0 || x.Err != "" || x.Ms < 0 {
		t.Fatalf("open %+v", x)
	}
	if x := got[13]; x.Sent != 3 || x.Lost != 0 || x.Err != "refused" {
		t.Fatalf("refused %+v", x)
	}
	if p.bodies[2].Probes != nil {
		t.Fatal("results are delivered once")
	}
	accepted.Wait()
}

func TestProbeParallelAndCap(t *testing.T) {
	r := newReporter(reportConfig{URL: "http://127.0.0.1:1/x", Token: testToken}, "")
	r.wait = func(ctx context.Context, d time.Duration) bool { return true }
	var mu sync.Mutex
	cur, peak, dials := 0, 0, 0
	r.dial = func(ctx context.Context, addr string) (net.Conn, error) {
		mu.Lock()
		cur++
		dials++
		peak = max(peak, cur)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		cur--
		mu.Unlock()
		if strings.HasSuffix(addr, ":2") {
			return nil, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNRESET)}
		}
		return nil, context.DeadlineExceeded
	}
	var ts []probeTarget
	for i := range 40 {
		ts = append(ts, probeTarget{ID: int64(i), Host: "10.0.0.1", Port: 1 + i%2})
	}
	res := r.probe(context.Background(), validTargets(ts))
	if len(res) != maxProbeTargets || peak > probeParallel || dials != maxProbeTargets*probeTries {
		t.Fatalf("results %d peak %d dials %d", len(res), peak, dials)
	}
	if res[0].Err != "timeout" || res[1].Err != "reset" || res[0].Lost != 3 {
		t.Fatalf("codes %+v %+v", res[0], res[1])
	}
	if dialErrCode(&net.DNSError{Err: "no such host", IsNotFound: true}) != "resolve" ||
		dialErrCode(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}) != "unreachable" ||
		dialErrCode(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}) != "refused" {
		t.Fatal("error codes")
	}
	if median([]float64{5, 1, 3}) != 3 || median([]float64{4, 1}) != 2.5 {
		t.Fatal("median")
	}
}

func TestReportConfigAndRunFlags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "report.json")
	for _, bad := range []string{`{`, `{"url":"ftp://x/y","token":"` + testToken + `"}`, `{"url":"https://x/y","token":"abc"}`} {
		os.WriteFile(p, []byte(bad), 0o600)
		if _, err := readReportConfig(p); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	os.WriteFile(p, []byte(`{"url":"https://sub.example.com/sub/agent/report","token":"`+testToken+`"}`), 0o600)
	if c, err := readReportConfig(p); err != nil || c.Token != testToken {
		t.Fatal(err)
	}
	if err := run(nil); err == nil || !strings.Contains(err.Error(), "nothing to do") {
		t.Fatalf("run without -api/-report: %v", err)
	}
	if err := run([]string{"-report", filepath.Join(dir, "missing.json")}); err == nil {
		t.Fatal("missing report config")
	}
	// with -api the usage collection goes on without the report config (it
	// stops here at the missing secret, past the report config)
	secret := filepath.Join(dir, "missing.secret")
	err := run([]string{"-api", "127.0.0.1:1", "-secret-file", secret, "-dir", filepath.Join(dir, "usage"), "-report", filepath.Join(dir, "missing.json")})
	if err == nil || !strings.Contains(err.Error(), "missing.secret") {
		t.Fatalf("usage stopped by the report config: %v", err)
	}
}
