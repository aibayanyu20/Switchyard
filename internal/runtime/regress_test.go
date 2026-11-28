package runtime

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startForeign runs a sing-box outside the Manager using cfgPath and
// returns its cmd; it is killed at test cleanup.
func startForeign(t *testing.T, cfgPath string, cfg []byte, clash string) *exec.Cmd {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sing-box", "run", "-c", cfgPath, "-D", filepath.Dir(cfgPath))
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalKill(cmd); _ = cmd.Wait() })
	tmp := &Manager{}
	tmp.opts.ClashAPI, tmp.opts.Secret = clash, testSecret
	deadline := time.Now().Add(3 * time.Second)
	for !tmp.probe(context.Background(), httpClient()) {
		if time.Now().After(deadline) {
			t.Fatal("foreign sing-box did not come up")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cmd
}

func httpClient() *http.Client { return &http.Client{Timeout: 500 * time.Millisecond} }

// holdPort listens on a free port for the rest of the test.
func holdPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestClashPortHeldByOtherProcess(t *testing.T) {
	cases := []struct {
		name       string
		asOrphan   bool // foreign process uses our config path and is in our pidfile
		wantErr    bool
		wantKilled bool
	}{
		{"foreign process", false, true, false},
		{"orphan from previous run", true, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, clash := newTestManager(t)
			cfg := testConfig(clash, 0)
			path := filepath.Join(t.TempDir(), "other.json")
			if tc.asOrphan {
				path = m.configPath()
			}
			foreign := startForeign(t, path, cfg, clash)
			if tc.asOrphan {
				_ = os.WriteFile(m.pidPath(), []byte(strconv.Itoa(foreign.Process.Pid)), 0o600)
			}
			err := m.Apply(context.Background(), cfg)
			if tc.wantErr {
				var se *StartError
				if !errors.As(err, &se) || !strings.Contains(se.Output, "in use") {
					t.Fatalf("want port-in-use StartError, got %v", err)
				}
				if m.Status().Running {
					t.Fatal("should not report running")
				}
			} else if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if tc.wantKilled {
				st := m.Status()
				if !st.Running || st.PID == foreign.Process.Pid {
					t.Fatalf("status: %+v", st)
				}
				time.Sleep(500 * time.Millisecond)
				if st2 := m.Status(); !st2.Running || st2.PID != st.PID {
					t.Fatalf("child died after Apply: %+v", st2)
				}
				b, _ := os.ReadFile(m.pidPath())
				if strings.TrimSpace(string(b)) != strconv.Itoa(st.PID) {
					t.Fatalf("pidfile = %q, want %d", b, st.PID)
				}
			}
		})
	}
}

func TestApplyIgnoresCallerCancellation(t *testing.T) {
	m, clash := newTestManager(t)
	m.Available() // warm the binary cache so the ctx is still live on entry
	cases := []struct {
		name    string
		timeout time.Duration
	}{
		{"cancel during check", 30 * time.Millisecond},
		{"cancel during readiness", 200 * time.Millisecond},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			cfg := testConfig(clash, freePort(t))
			if err := m.Apply(ctx, cfg); err != nil {
				t.Fatalf("Apply %d: %v", i, err)
			}
			b, _ := os.ReadFile(m.configPath())
			if string(b) != string(cfg) {
				t.Fatal("config rolled back")
			}
			if st := m.Status(); !st.Running || st.LastError != "" {
				t.Fatalf("status: %+v", st)
			}
		})
	}

	// An already-cancelled ctx is honoured without touching LastError.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Apply(ctx, []byte("{bad")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if st := m.Status(); st.LastError != "" {
		t.Fatalf("LastError set: %q", st.LastError)
	}
}

func TestOutputHasNoANSI(t *testing.T) {
	m, clash := newTestManager(t)
	cases := []struct {
		name string
		cfg  []byte
	}{
		{"check error", []byte(`{"outbounds":`)},
		{"start error", testConfig(clash, holdPort(t))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := m.Apply(context.Background(), tc.cfg)
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), "\x1b[") {
				t.Fatalf("ANSI escapes in output: %q", err.Error())
			}
		})
	}
}

func TestStopThenFailingApplyStaysStopped(t *testing.T) {
	m, clash := newTestManager(t)
	good := testConfig(clash, 0)
	if err := m.Apply(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.pidPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pidfile left after Stop")
	}
	err := m.Apply(context.Background(), testConfig(clash, holdPort(t)))
	var se *StartError
	if !errors.As(err, &se) {
		t.Fatalf("want StartError, got %v", err)
	}
	if st := m.Status(); st.Running {
		t.Fatalf("old config restarted after Stop: %+v", st)
	}
	b, _ := os.ReadFile(m.configPath())
	if string(b) != string(good) {
		t.Fatal("config.json not restored")
	}
}

func TestAutoRestartRetriesFailedStart(t *testing.T) {
	m0, clash := newTestManager(t)
	real, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "sing-box")
	script := []byte("#!/bin/sh\nexec " + real + " \"$@\"\n")
	if err := os.WriteFile(wrapper, script, 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Binary: wrapper, WorkDir: m0.opts.WorkDir, ClashAPI: clash, Secret: testSecret})
	t.Cleanup(func() { _ = m.Stop() })
	if err := m.Apply(context.Background(), testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	pid := m.Status().PID
	// Binary vanishes (e.g. mid-upgrade), then the child crashes.
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // first restart attempt fails
	if st := m.Status(); st.Running || !strings.Contains(st.LastError, "restart failed") {
		t.Fatalf("status after failed restart: %+v", st)
	}
	if err := os.WriteFile(wrapper, script, 0o755); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if st := m.Status(); st.Running && st.PID != pid {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("never restarted: %+v", m.Status())
}
