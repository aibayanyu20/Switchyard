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
	"testing"
	"time"
)

// A big sing-box.log is only truncated when nothing was appended after it
// was forwarded; else the appended bytes would be lost.
func TestLogTruncateKeepsAppended(t *testing.T) {
	m := New(Options{WorkDir: t.TempDir()})
	f, err := m.openChildLog()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	big := strings.Repeat("x", 1000) + "\n"
	for i := 0; i < maxLogFile/len(big)+1; i++ {
		fmt.Fprint(f, big)
	}
	appended := false
	m.beforeTruncate = func() {
		if !appended {
			appended = true
			fmt.Fprint(f, "late line\n")
		}
	}
	m.pumpLog()
	if st, _ := os.Stat(m.logPath()); st.Size() == 0 {
		t.Fatal("truncated although a line was appended after the copy")
	}
	m.pumpLog() // forwards the late line, then truncates
	if got := m.log.since(0, 1); len(got) != 1 || got[0] != "late line" {
		t.Fatalf("late line lost: %q", got)
	}
	if st, _ := os.Stat(m.logPath()); st.Size() != 0 {
		t.Fatalf("not truncated on the next pump: %d", st.Size())
	}
}

func TestResumeLogOffset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sing-box.log")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	dev, ino, ok := fileIdentity(st)
	if !ok {
		t.Skip("no inode numbers on this system")
	}
	rec := func(off int64, ino uint64) []byte { return []byte(fmt.Sprintf("%d %d %d\n", off, dev, ino)) }
	cases := []struct {
		name  string
		saved []byte
		want  int64
	}{
		{"saved offset", rec(4, ino), 4},
		{"at end", rec(10, ino), 10},
		{"past the end (truncated since)", rec(11, ino), 10},
		{"other file", rec(4, ino+1), 10},
		{"nothing saved", nil, 10},
		{"garbage", []byte("x y z"), 10},
	}
	for _, tc := range cases {
		if got := resumeLogOffset(path, tc.saved); got != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, got, tc.want)
		}
	}
	if got := resumeLogOffset(filepath.Join(dir, "missing"), rec(4, ino)); got != 0 {
		t.Errorf("missing file: got %d", got)
	}
}

// stopProcess forwards what is left in the output file, so a log mark taken
// right after it (Apply / Start) never shows the previous process's lines.
func TestStopProcessForwardsOutput(t *testing.T) {
	m := New(Options{WorkDir: t.TempDir()})
	f, err := m.openChildLog()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprint(f, "last words of the old process\n")
	m.stopProcess()
	mark := m.log.mark()
	if got := m.log.since(mark, 10); len(got) != 0 {
		t.Fatalf("after the mark: %q", got)
	}
	if got := m.log.since(0, 10); len(got) != 1 {
		t.Fatalf("not forwarded: %q", got)
	}
}

// A failed Apply reports the new process's output only.
func TestStartErrorWithoutPreviousOutput(t *testing.T) {
	m, clash := newTestManager(t)
	if err := m.Apply(context.Background(), testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(m.logPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(lf, "OLD-PROCESS-TAIL\n")
	lf.Close()
	err = m.Apply(context.Background(), testConfig(clash, holdPort(t)))
	var se *StartError
	if !errors.As(err, &se) {
		t.Fatalf("want StartError, got %v", err)
	}
	if strings.Contains(se.Output, "OLD-PROCESS-TAIL") {
		t.Fatalf("StartError shows the previous process's output:\n%s", se.Output)
	}
}

func TestCmdlineMatches(t *testing.T) {
	cfg := "/var/lib/switchyard/sing-box/config.json"
	cases := []struct {
		raw  string
		want bool
	}{
		{"/opt/switchyard/sing-box\x00--disable-color\x00run\x00-c\x00" + cfg + "\x00-D\x00/var/lib/switchyard/sing-box\x00", true},
		{"sing-box\x00run\x00-c\x00" + cfg, true},
		{"/opt/switchyard/sing-box.prev\x00run\x00-c\x00" + cfg + "\x00", true},
		{"/opt/switchyard/sing-box\x00run\x00-c\x00" + cfg + ".bak\x00", false},
		{"/opt/switchyard/sing-box\x00run\x00-c\x00/other/config.json\x00", false},
		{"/usr/bin/vim\x00-c\x00" + cfg + "\x00", false},
		{"/usr/bin/grep\x00sing-box\x00" + cfg + "\x00", false},
		{"/opt/switchyard/sing-box\x00run\x00" + cfg + "\x00-c\x00", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := cmdlineMatches(splitCmdline([]byte(tc.raw)), cfg); got != tc.want {
			t.Errorf("%q: got %v want %v", tc.raw, got, tc.want)
		}
	}
}

// startSleep starts a process that is not sing-box and reaps it on exit.
func startSleep(t *testing.T) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return cmd.Process.Pid, done
}

func TestReap(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix only")
	}
	writeDetached := func(m *Manager, at time.Time) {
		if err := writeMarker(m.detachedPath(), at); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("nothing to do", func(t *testing.T) {
		m := New(Options{WorkDir: t.TempDir()})
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "no sing-box pidfile") {
			t.Fatalf("reap = %q", got)
		}
	})
	t.Run("pidfile names a foreign process", func(t *testing.T) {
		m := New(Options{WorkDir: t.TempDir()})
		pid, done := startSleep(t)
		_ = os.WriteFile(m.pidPath(), []byte(strconv.Itoa(pid)), 0o600)
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "left alone") {
			t.Fatalf("reap = %q", got)
		}
		select {
		case <-done:
			t.Fatal("foreign process killed")
		case <-time.After(100 * time.Millisecond):
		}
	})

	m, clash := newTestManager(t)
	cfg := testConfig(clash, 0)
	t.Run("fresh detached marker leaves sing-box", func(t *testing.T) {
		_, done := runLeftover(t, m, m.configPath(), cfg)
		writeDetached(m, time.Now())
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "handed over") {
			t.Fatalf("reap = %q", got)
		}
		if _, err := os.Stat(m.detachedPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("marker not consumed")
		}
		select {
		case <-done:
			t.Fatal("handed-over sing-box killed")
		case <-time.After(100 * time.Millisecond):
		}
		// The marker counts once: the next stop reaps.
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "stopped") {
			t.Fatalf("second reap = %q", got)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("not stopped")
		}
		if _, err := os.Stat(m.pidPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("pidfile of the reaped process left")
		}
	})
	t.Run("stale detached marker is ignored", func(t *testing.T) {
		_, done := runLeftover(t, m, m.configPath(), cfg)
		writeDetached(m, time.Now().Add(-10*time.Minute))
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "stopped") {
			t.Fatalf("reap = %q", got)
		}
		<-done
		if _, err := os.Stat(m.detachedPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("stale marker not removed")
		}
	})
	t.Run("other config path is left alone", func(t *testing.T) {
		_, done := runLeftover(t, m, filepath.Join(t.TempDir(), "config.json"), cfg)
		if got := m.reap(time.Now(), time.Second); !strings.Contains(got, "left alone") {
			t.Fatalf("reap = %q", got)
		}
		select {
		case <-done:
			t.Fatal("killed a sing-box of another config")
		case <-time.After(100 * time.Millisecond):
		}
	})
}

// Adopt (boot) removes a detached marker no reaper consumed.
func TestAdoptClearsStaleDetached(t *testing.T) {
	m := New(Options{WorkDir: t.TempDir(), Binary: "/nonexistent/sing-box"})
	if err := writeMarker(m.detachedPath(), time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(m.logOffPath(), []byte("1 2 3\n"), 0o600)
	m.Adopt()
	for _, p := range []string{m.detachedPath(), m.logOffPath()} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left", p)
		}
	}
}
