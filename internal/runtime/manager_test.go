package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testSecret = "s3cret"

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func testConfig(clash string, inboundPort int) []byte {
	inbounds := "[]"
	if inboundPort > 0 {
		inbounds = fmt.Sprintf(`[{"type":"mixed","tag":"in","listen":"127.0.0.1","listen_port":%d}]`, inboundPort)
	}
	return []byte(fmt.Sprintf(`{
  "log": {"level": "info"},
  "inbounds": %s,
  "outbounds": [{"type": "direct", "tag": "direct"}],
  "experimental": {"clash_api": {"external_controller": %q, "secret": %q}}
}`, inbounds, clash, testSecret))
}

func newTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	if _, err := exec.LookPath("sing-box"); err != nil {
		t.Skip("sing-box not installed")
	}
	clash := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	m := New(Options{WorkDir: filepath.Join(t.TempDir(), "work"), ClashAPI: clash, Secret: testSecret})
	t.Cleanup(func() { _ = m.Stop() })
	return m, clash
}

func TestUnavailable(t *testing.T) {
	m := New(Options{Binary: "/nonexistent/sing-box", WorkDir: t.TempDir()})
	if ok, _ := m.Available(); ok {
		t.Fatal("expected unavailable")
	}
	if err := m.Apply(context.Background(), []byte("{}")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Apply err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.opts.WorkDir, configName)); err == nil {
		t.Fatal("config written while unavailable")
	}
}

func TestStartWithoutConfig(t *testing.T) {
	m, _ := newTestManager(t)
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Status().Running {
		t.Fatal("should not be running")
	}
}

func TestApplyLifecycle(t *testing.T) {
	m, clash := newTestManager(t)
	ctx := context.Background()

	ok, ver := m.Available()
	if !ok || !strings.HasPrefix(ver, "sing-box version") {
		t.Fatalf("Available = %v %q", ok, ver)
	}

	good := testConfig(clash, 0)
	if err := m.Apply(ctx, good); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	st := m.Status()
	if !st.Running || st.PID == 0 || st.StartedAt.IsZero() || st.LastError != "" {
		t.Fatalf("status after apply: %+v", st)
	}
	pid := st.PID

	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port

	cases := []struct {
		name      string
		config    []byte
		wantCheck bool
		wantNewPI bool // a restart happens even on failure (rollback)
	}{
		{"invalid json", []byte(`{"outbounds":`), true, false},
		{"unknown outbound type", []byte(`{"outbounds":[{"type":"nope","tag":"x"}]}`), true, false},
		{"runtime bind failure", testConfig(clash, busyPort), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := m.Apply(ctx, tc.config)
			var ce *CheckError
			var se *StartError
			switch {
			case tc.wantCheck:
				if !errors.As(err, &ce) || ce.Output == "" {
					t.Fatalf("want CheckError, got %v", err)
				}
			default:
				if !errors.As(err, &se) || se.Output == "" {
					t.Fatalf("want StartError, got %v", err)
				}
				if !strings.Contains(se.Output, "address already in use") {
					t.Logf("start output: %s", se.Output)
				}
			}
			st := m.Status()
			if !st.Running || st.LastError == "" {
				t.Fatalf("status after failed apply: %+v", st)
			}
			if !tc.wantNewPI && st.PID != pid {
				t.Fatalf("pid changed %d -> %d", pid, st.PID)
			}
			pid = st.PID
			b, _ := os.ReadFile(filepath.Join(m.opts.WorkDir, configName))
			if string(b) != string(good) {
				t.Fatalf("config.json not restored: %s", b)
			}
			if err := m.waitReady(ctx, currentProc(m), nil); err != nil {
				t.Fatalf("clash api not answering after rollback: %v", err)
			}
		})
	}

	// A successful apply clears LastError.
	if err := m.Apply(ctx, good); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.LastError != "" || !st.Running {
		t.Fatalf("status: %+v", st)
	}

	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.Running {
		t.Fatalf("still running after Stop: %+v", st)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("process %d still alive", pid)
	}

	// Start at boot reuses config.json.
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if !m.Status().Running {
		t.Fatal("not running after Start")
	}
}

func TestApplyFailureWithoutPrevious(t *testing.T) {
	m, clash := newTestManager(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	err = m.Apply(context.Background(), testConfig(clash, busy.Addr().(*net.TCPAddr).Port))
	var se *StartError
	if !errors.As(err, &se) {
		t.Fatalf("want StartError, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.opts.WorkDir, configName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("config.json should be removed")
	}
	if m.Status().Running {
		t.Fatal("should not be running")
	}
}

func TestAutoRestart(t *testing.T) {
	m, clash := newTestManager(t)
	if err := m.Apply(context.Background(), testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	pid := m.Status().PID
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status()
		if st.Running && st.PID != pid {
			if st.LastError == "" {
				t.Fatal("LastError not recorded")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("not restarted: %+v", m.Status())
}

// TestDelayClient checks the Clash API request/response handling against a
// fake API (path escaping, query, bearer auth, error messages).
func TestDelayClient(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotAuth = r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("Authorization")
		switch {
		case strings.Contains(r.URL.Path, "missing"):
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Resource not found"}`)
		case strings.Contains(r.URL.Path, "slow"):
			w.WriteHeader(http.StatusGatewayTimeout)
			fmt.Fprint(w, `{"message":"Timeout"}`)
		case strings.Contains(r.URL.Path, "zero"):
			fmt.Fprint(w, `{"delay":0}`)
		default:
			fmt.Fprint(w, `{"delay":58}`)
		}
	}))
	defer api.Close()
	m := New(Options{ClashAPI: strings.TrimPrefix(api.URL, "http://"), Secret: testSecret})

	cases := []struct {
		name, tag string
		want      int
		wantErr   string
		wantPath  string
	}{
		{"ok", "node-1", 58, "", "/proxies/node-1/delay"},
		{"escaped tag", "a b/c", 58, "", "/proxies/a%20b%2Fc/delay"},
		{"sub-ms", "zero", 1, "", "/proxies/zero/delay"},
		{"not found", "missing", 0, "Resource not found", "/proxies/missing/delay"},
		{"timeout", "slow", 0, "Timeout", "/proxies/slow/delay"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ms, err := m.Delay(context.Background(), tc.tag, "https://example.com/gen?x=1", 1500*time.Millisecond)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil || ms != tc.want {
				t.Fatalf("Delay = %d, %v; want %d", ms, err, tc.want)
			}
			if gotPath != tc.wantPath {
				t.Errorf("path = %q, want %q", gotPath, tc.wantPath)
			}
			if gotQuery != "timeout=1500&url=https%3A%2F%2Fexample.com%2Fgen%3Fx%3D1" {
				t.Errorf("query = %q", gotQuery)
			}
			if gotAuth != "Bearer "+testSecret {
				t.Errorf("auth = %q", gotAuth)
			}
		})
	}
}

// TestDelaySingBox exercises Delay against the real sing-box Clash API.
//
// sing-box 1.14 replaces any http:// test URL with its built-in
// https://www.gstatic.com/generate_204 and verifies TLS against system roots
// only (the clash handler ignores the config's "certificate" section), so a
// local httptest server can only be used for the failure path. The success
// path needs internet access and runs only with SWITCHYARD_NET_TEST=1.
func TestDelaySingBox(t *testing.T) {
	m, clash := newTestManager(t)
	ctx := context.Background()
	if err := m.Apply(ctx, testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	cases := []struct {
		name, tag, url string
		wantErr        bool
		needNet        bool
	}{
		{"unknown tag", "no such/tag", "https://www.gstatic.com/generate_204", true, false},
		{"untrusted tls", "direct", tlsSrv.URL + "/generate_204", true, false},
		{"direct internet", "direct", "https://www.gstatic.com/generate_204", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.needNet && os.Getenv("SWITCHYARD_NET_TEST") != "1" {
				t.Skip("set SWITCHYARD_NET_TEST=1 to run")
			}
			ms, err := m.Delay(ctx, tc.tag, tc.url, 3*time.Second)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %d", ms)
				}
				return
			}
			if err != nil || ms <= 0 {
				t.Fatalf("Delay = %d, %v", ms, err)
			}
		})
	}
}

func TestRingLog(t *testing.T) {
	r := newRingLog(3, nil)
	m0 := r.mark()
	fmt.Fprint(r, "a\nb\r\nc")
	cases := []struct {
		name string
		mark uint64
		n    int
		want string
	}{
		{"all with partial", m0, 10, "a|b|c"},
		{"limit", m0, 2, "b|c"},
	}
	for _, tc := range cases {
		if got := strings.Join(r.since(tc.mark, tc.n), "|"); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	fmt.Fprint(r, "\nd\ne\n")
	if got := strings.Join(r.since(m0, 10), "|"); got != "c|d|e" {
		t.Errorf("overflow: got %q", got)
	}
	mk := r.mark()
	fmt.Fprint(r, "f\n")
	if got := strings.Join(r.since(mk, 10), "|"); got != "f" {
		t.Errorf("since mark: got %q", got)
	}
}

func currentProc(m *Manager) *proc {
	m.stMu.Lock()
	defer m.stMu.Unlock()
	return m.proc
}

// Applying what sing-box already runs must not restart it; Reapply must.
func TestApplyIdentical(t *testing.T) {
	m, clash := newTestManager(t)
	ctx := context.Background()
	cfg := testConfig(clash, 0)
	apply := func(what string, c []byte) int {
		t.Helper()
		if err := m.Apply(ctx, c); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		st := m.Status()
		if !st.Running || st.Stopped || st.LastError != "" {
			t.Fatalf("%s: status %+v", what, st)
		}
		return st.PID
	}
	pid := apply("first", cfg)
	if got := apply("identical", cfg); got != pid {
		t.Fatalf("identical apply restarted sing-box: %d -> %d", pid, got)
	}
	if err := m.Reapply(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if got := m.Status().PID; got == pid {
		t.Fatal("Reapply did not restart")
	}

	// A rollback runs the previous bytes: those are the no-op now, the
	// failed ones are not.
	bad := testConfig(clash, holdPort(t))
	var se *StartError
	if err := m.Apply(ctx, bad); !errors.As(err, &se) {
		t.Fatalf("bad apply = %v", err)
	}
	pid = m.Status().PID
	if got := apply("after rollback", cfg); got != pid {
		t.Fatal("restarted although the rollback runs this config")
	}
	if err := m.Apply(ctx, bad); !errors.As(err, &se) {
		t.Fatalf("second bad apply = %v", err)
	}

	// Someone else changed config.json: write and start ours.
	pid = apply("again", cfg)
	if err := os.WriteFile(m.configPath(), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := apply("config.json changed", cfg); got == pid {
		t.Fatal("no restart although config.json differs")
	}

	// Stopped on purpose, or crashed and waiting for the automatic restart.
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.Running || !st.Stopped {
		t.Fatalf("after Stop: %+v", st)
	}
	pid = apply("after Stop", cfg)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "exit", func() bool { return !m.Status().Running })
	if got := apply("after a crash", cfg); got == pid {
		t.Fatal("still the old pid")
	}
}

// A live process that does not answer (never got ready, hangs) is replaced.
func TestApplyIdenticalNotReady(t *testing.T) {
	m, clash := newTestManager(t)
	m.readyTimeout = 500 * time.Millisecond
	// Its Clash API is somewhere else, so it never becomes ready.
	cfg := testConfig(fmt.Sprintf("127.0.0.1:%d", freePort(t)), 0)
	if err := os.MkdirAll(m.opts.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.configPath(), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err == nil {
		t.Fatalf("Start succeeded without an API on %s", clash)
	}
	pid := m.Status().PID
	if pid == 0 {
		t.Fatal("not running")
	}
	var se *StartError
	if err := m.Apply(context.Background(), cfg); !errors.As(err, &se) {
		t.Fatalf("Apply = %v, want a start attempt", err)
	}
	if m.Status().PID == pid {
		t.Fatal("the process that never got ready was kept")
	}
}

// An automatic restart does not wait for the tun: until it had the time to
// fail, the same config is not a no-op.
func TestAlreadyRunsWaitsForTun(t *testing.T) {
	m, clash := newTestManager(t)
	ctx := context.Background()
	if err := m.Apply(ctx, testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	tun := []byte(`{"inbounds":[{"type":"tun"}]}`)
	if err := os.WriteFile(m.configPath(), tun, 0o600); err != nil {
		t.Fatal(err)
	}
	m.stMu.Lock()
	p := m.proc
	p.config, p.startedAt = tun, time.Now()
	m.stMu.Unlock()
	m.tunSettle = time.Minute
	if m.alreadyRuns(ctx, tun) {
		t.Fatal("no-op while the tun may still fail")
	}
	p.startedAt = time.Now().Add(-2 * time.Minute)
	if !m.alreadyRuns(ctx, tun) {
		t.Fatal("settled tun config should be a no-op")
	}
}
