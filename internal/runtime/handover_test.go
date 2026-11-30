package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHandoverFresh(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	sec := func(d time.Duration) []byte { return []byte(strconv.FormatInt(now.Add(d).Unix(), 10) + "\n") }
	cases := []struct {
		name    string
		content []byte
		mtime   time.Time
		want    bool
	}{
		{"just written", sec(0), now, true},
		{"4 minutes old", sec(-4 * time.Minute), now, true},
		{"6 minutes old", sec(-6 * time.Minute), now, false},
		{"content wins over mtime", sec(-time.Hour), now, false},
		{"small clock skew", sec(30 * time.Second), now, true},
		{"far future", sec(time.Hour), now, false},
		{"empty, fresh mtime", nil, now.Add(-time.Minute), true},
		{"empty, old mtime", nil, now.Add(-time.Hour), false},
		{"garbage, fresh mtime", []byte("yes"), now, true},
		{"no time at all", nil, time.Time{}, false},
	}
	for _, tc := range cases {
		if got := handoverFresh(tc.content, tc.mtime, now, HandoverMaxAge); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestHandoverMarkerFile(t *testing.T) {
	m := New(Options{WorkDir: t.TempDir()})
	now := time.Now()
	if m.HandoverRequested(now) {
		t.Fatal("no marker yet")
	}
	write := func(s string) {
		if err := os.WriteFile(m.handoverPath(), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(strconv.FormatInt(now.Unix(), 10))
	if !m.HandoverRequested(now) {
		t.Fatal("fresh marker not seen")
	}
	write(strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10))
	if m.HandoverRequested(now) {
		t.Fatal("stale marker counted")
	}
	m.ClearHandover()
	if _, err := os.Stat(m.handoverPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("marker not removed")
	}
	// A directory is not a marker.
	if err := os.Mkdir(m.handoverPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if m.HandoverRequested(now) {
		t.Fatal("directory counted as marker")
	}
}

// runLeftover starts a sing-box as an earlier switchyard would have left it
// (own process group, pidfile) and reaps it as soon as it exits (on Linux
// init does that for a real leftover). The returned channel closes on exit.
func runLeftover(t *testing.T, m *Manager, cfgPath string, cfg []byte) (int, <-chan struct{}) {
	t.Helper()
	for _, d := range []string{filepath.Dir(cfgPath), m.opts.WorkDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	bin, _ := m.bin()
	cmd := exec.Command(bin, "--disable-color", "run", "-c", cfgPath, "-D", filepath.Dir(cfgPath))
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = signalKill(cmd); <-done })
	if err := os.WriteFile(m.pidPath(), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := &Manager{}
	probe.opts.ClashAPI = m.opts.ClashAPI
	probe.opts.Secret = clashSecretOf(cfg)
	deadline := time.Now().Add(3 * time.Second)
	for !probe.probe(context.Background(), httpClient()) {
		if time.Now().After(deadline) {
			t.Fatal("leftover sing-box did not come up")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cmd.Process.Pid, done
}

func clashSecretOf(cfg []byte) string {
	if strings.Contains(string(cfg), `"secret": "`+testSecret+`"`) {
		return testSecret
	}
	return "other"
}

// adoptable makes m treat any pid as running its own sing-box binary (on
// Linux that is /proc/<pid>/exe; elsewhere adoption is off by default).
func adoptable(m *Manager) {
	bin, _ := m.bin()
	m.exeOf = func(int) (string, error) { return bin, nil }
	m.adoptPoll = 50 * time.Millisecond
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestAdoptRefused(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(m *Manager) // after adoptable
		otherPath bool             // leftover runs a different config path
		secret    string           // leftover's Clash secret
	}{
		{"binary deleted", func(m *Manager) {
			m.exeOf = func(int) (string, error) {
				return "", errors.New("its binary was replaced or deleted since it started")
			}
		}, false, testSecret},
		{"different binary", func(m *Manager) {
			m.exeOf = func(int) (string, error) { return "/bin/sh", nil }
		}, false, testSecret},
		{"different config path", nil, true, testSecret},
		{"different secret", nil, false, "other"},
	}
	if goruntime.GOOS != "linux" {
		cases = append(cases, struct {
			name      string
			setup     func(m *Manager)
			otherPath bool
			secret    string
		}{"not linux (default exe lookup)", func(m *Manager) { m.exeOf = processExe }, false, testSecret})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, clash := newTestManager(t)
			adoptable(m)
			if tc.setup != nil {
				tc.setup(m)
			}
			cfg := testConfig(clash, 0)
			if tc.secret != testSecret {
				cfg = []byte(strings.Replace(string(cfg), `"secret": "`+testSecret+`"`, `"secret": "`+tc.secret+`"`, 1))
			}
			path := m.configPath()
			if tc.otherPath {
				path = filepath.Join(t.TempDir(), "other.json")
			}
			pid, done := runLeftover(t, m, path, cfg)
			ok, why := m.Adopt()
			if ok || why == "" {
				t.Fatalf("Adopt = %v %q, want a refusal", ok, why)
			}
			if m.Status().Running {
				t.Fatal("status running after refused adoption")
			}
			if tc.otherPath {
				return // a foreign process: Apply would fail on the port
			}
			// The leftover is replaced by our own child as before.
			if err := m.Apply(context.Background(), testConfig(clash, 0)); err != nil {
				t.Fatalf("Apply: %v", err)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("leftover not killed")
			}
			if st := m.Status(); !st.Running || st.PID == pid {
				t.Fatalf("status %+v", st)
			}
		})
	}
}

func TestAdoptThenApply(t *testing.T) {
	m, clash := newTestManager(t)
	adoptable(m)
	cfg := testConfig(clash, 0)
	pid, done := runLeftover(t, m, m.configPath(), cfg)
	if ok, why := m.Adopt(); !ok {
		t.Fatalf("Adopt refused: %s", why)
	}
	if st := m.Status(); !st.Running || st.PID != pid {
		t.Fatalf("status after adopt: %+v", st)
	}
	// A second Adopt does nothing.
	if ok, _ := m.Adopt(); ok {
		t.Fatal("adopted twice")
	}

	// Boot apply of the same bytes: no restart.
	start := time.Now()
	if err := m.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("no-op apply took %s", d)
	}
	if st := m.Status(); !st.Running || st.PID != pid || st.LastError != "" {
		t.Fatalf("status after identical apply: %+v", st)
	}
	// Start at boot (after a failed apply) keeps it as well.
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.PID != pid {
		t.Fatalf("Start restarted the adopted process: %+v", st)
	}
	select {
	case <-done:
		t.Fatal("adopted process exited")
	default:
	}

	// Any difference: normal stop + start.
	cfg2 := testConfig(clash, freePort(t))
	if err := m.Apply(context.Background(), cfg2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("adopted process not stopped by a changed apply")
	}
	st := m.Status()
	if !st.Running || st.PID == pid {
		t.Fatalf("status after changed apply: %+v", st)
	}
	b, _ := os.ReadFile(m.pidPath())
	if strings.TrimSpace(string(b)) != strconv.Itoa(st.PID) {
		t.Fatalf("pidfile = %q, want %d", b, st.PID)
	}
	// Our own child with identical config still restarts (unchanged
	// behaviour outside adoption).
	if err := m.Apply(context.Background(), cfg2); err != nil {
		t.Fatal(err)
	}
	if m.Status().PID == st.PID {
		t.Fatal("identical apply on a child should restart it")
	}
}

func TestAdoptedDeathRestarts(t *testing.T) {
	m, clash := newTestManager(t)
	adoptable(m)
	pid, done := runLeftover(t, m, m.configPath(), testConfig(clash, 0))
	if ok, why := m.Adopt(); !ok {
		t.Fatalf("Adopt refused: %s", why)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-done
	waitFor(t, 5*time.Second, "restart", func() bool {
		st := m.Status()
		return st.Running && st.PID != pid
	})
	if st := m.Status(); !strings.Contains(st.LastError, "exited unexpectedly") {
		t.Fatalf("LastError = %q", st.LastError)
	}
}

func TestAdoptedStop(t *testing.T) {
	m, clash := newTestManager(t)
	adoptable(m)
	_, done := runLeftover(t, m, m.configPath(), testConfig(clash, 0))
	if ok, why := m.Adopt(); !ok {
		t.Fatalf("Adopt refused: %s", why)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop left the adopted process running")
	}
	time.Sleep(200 * time.Millisecond)
	if st := m.Status(); st.Running {
		t.Fatalf("restarted after Stop: %+v", st)
	}
}

// Detach + Adopt by the next manager: the full handover.
func TestDetachThenAdopt(t *testing.T) {
	m, clash := newTestManager(t)
	cfg := testConfig(clash, 0)
	if err := m.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	pid := m.Status().PID
	t.Cleanup(func() { killPID(pid, time.Second) })
	m.Detach()
	if m.Status().Running {
		t.Fatal("status running after Detach")
	}
	time.Sleep(300 * time.Millisecond)
	if !pidAlive(pid) {
		t.Fatal("Detach stopped sing-box")
	}
	if b, _ := os.ReadFile(m.pidPath()); strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		t.Fatalf("pidfile = %q, want %d", b, pid)
	}
	_ = m.Stop() // nothing to stop any more
	if !pidAlive(pid) {
		t.Fatal("Stop after Detach killed sing-box")
	}
	if !markerFresh(m.detachedPath(), time.Now()) {
		t.Fatal("Detach wrote no detached marker for the reaper")
	}
	if _, err := os.Stat(m.logOffPath()); err != nil {
		t.Fatalf("Detach saved no log offset: %v", err)
	}
	forwarded := m.log.since(0, 1000)
	// Output written between Detach and Adopt (the child appends).
	lf, err := os.OpenFile(m.logPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(lf, "between detach and adopt\n")
	lf.Close()

	m2 := New(Options{WorkDir: m.opts.WorkDir, ClashAPI: clash, Secret: testSecret})
	t.Cleanup(func() { _ = m2.Stop() })
	adoptable(m2)
	if ok, why := m2.Adopt(); !ok {
		t.Fatalf("Adopt refused: %s", why)
	}
	for _, p := range []string{m.detachedPath(), m.logOffPath()} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left after Adopt", p)
		}
	}
	m2.pumpLog()
	got := m2.log.since(0, 1000)
	if len(got) == 0 || got[0] != "between detach and adopt" {
		t.Fatalf("adopter's log starts with %q, want the line written after Detach (previous switchyard forwarded %d lines)", got, len(forwarded))
	}
	if err := m2.Apply(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if st := m2.Status(); st.PID != pid || !st.Running {
		t.Fatalf("handover restarted sing-box: %+v (was %d)", st, pid)
	}
	// Output of the adopted process is still followed: an apply failure
	// shows sing-box's own error text.
	err = m2.Apply(context.Background(), testConfig(clash, holdPort(t)))
	var se *StartError
	if !errors.As(err, &se) || !strings.Contains(se.Output, "listen") {
		t.Fatalf("want StartError with sing-box output, got %v", err)
	}
	if pidAlive(pid) {
		t.Fatal("adopted process survived a changed apply")
	}
	if st := m2.Status(); !st.Running {
		t.Fatalf("rollback did not restart: %+v", st)
	}
}

// The sing-box output file is forwarded into the ring log and truncated
// once large.
func TestLogFileFollow(t *testing.T) {
	m := New(Options{WorkDir: t.TempDir()})
	f, err := m.openChildLog()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprint(f, "one\ntwo\n")
	m.pumpLog()
	fmt.Fprint(f, "three\n")
	m.pumpLog()
	if got := strings.Join(m.log.since(0, 10), "|"); got != "one|two|three" {
		t.Fatalf("log = %q", got)
	}
	// New child: the file starts over without losing anything.
	fmt.Fprint(f, "four\n")
	f2, err := m.openChildLog()
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	fmt.Fprint(f2, "five\n")
	m.pumpLog()
	if got := strings.Join(m.log.since(0, 10), "|"); got != "one|two|three|four|five" {
		t.Fatalf("log = %q", got)
	}
	// Rotation past maxLogFile.
	big := strings.Repeat("x", 1000) + "\n"
	for i := 0; i < maxLogFile/len(big)+1; i++ {
		fmt.Fprint(f2, big)
	}
	m.pumpLog()
	if st, _ := os.Stat(m.logPath()); st.Size() != 0 {
		t.Fatalf("log not truncated: %d", st.Size())
	}
	fmt.Fprint(f2, "six\n")
	m.pumpLog()
	if got := m.log.since(0, 1); len(got) != 1 || got[0] != "six" {
		t.Fatalf("after rotation: %q", got)
	}
}
