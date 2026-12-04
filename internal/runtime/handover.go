package runtime

// Seamless handover (restart / upgrade of switchyard without restarting
// sing-box):
//
//   - install.sh writes WorkDir/handover just before it stops or restarts
//     the service for an install / upgrade. On SIGTERM switchyard sees the
//     fresh marker and calls Detach: sing-box keeps running (pidfile kept).
//   - The next switchyard calls Adopt at boot: a sing-box named by the
//     pidfile that runs our config path from the same binary file and
//     answers the Clash API with our (persisted) secret is tracked instead
//     of killed, and an Apply of the very config it runs is a no-op (as it
//     is for a sing-box this switchyard started).
//
// The unit has KillMode=process (systemd must not kill sing-box on such a
// stop), so whenever switchyard does not stop sing-box itself (crash, OOM,
// SIGKILL after TimeoutStopSec) the unit's ExecStopPost runs
// "switchyard reap-sing-box" (Reap): Detach leaves a WorkDir/detached marker
// for it, and without a fresh one the reaper stops the leftover sing-box.
//
// sing-box writes its output to WorkDir/sing-box.log (not a pipe: a Go
// program dies of SIGPIPE when it writes to a stdout pipe whose reader has
// exited), which switchyard follows into its ring log.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	handoverName = "handover"
	// detachedName is written by Detach (the handover marker is consumed
	// before) and read by Reap; Adopt removes a stale one.
	detachedName = "detached"
	// logOffName keeps the forwarded part of sing-box.log across a
	// handover ("offset dev inode").
	logOffName = "sing-box.log.off"
	// HandoverMaxAge is how long a handover marker counts after install.sh
	// wrote it.
	HandoverMaxAge = 5 * time.Minute

	logFileName = "sing-box.log"
	maxLogFile  = 8 << 20 // truncated once forwarded past this size
	logPoll     = 200 * time.Millisecond
	adoptPoll   = 500 * time.Millisecond
)

// ---------------------------------------------------------------------------
// Handover marker
// ---------------------------------------------------------------------------

func (m *Manager) handoverPath() string { return filepath.Join(m.opts.WorkDir, handoverName) }

func (m *Manager) detachedPath() string { return filepath.Join(m.opts.WorkDir, detachedName) }

func (m *Manager) logOffPath() string { return filepath.Join(m.opts.WorkDir, logOffName) }

// handoverRequested reports whether a fresh handover marker exists.
func (m *Manager) handoverRequested(now time.Time) bool { return markerFresh(m.handoverPath(), now) }

// markerFresh reports whether path is a regular file written (content: unix
// time) within HandoverMaxAge of now.
func markerFresh(path string, now time.Time) bool {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return handoverFresh(b, st.ModTime(), now, HandoverMaxAge)
}

func (m *Manager) clearHandover() { _ = os.Remove(m.handoverPath()) }

// writeMarker atomically writes now (unix seconds) to path.
func writeMarker(path string, now time.Time) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(now.Unix(), 10)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// handoverFresh decides whether a marker counts: its content is the unix
// time install.sh wrote it (`date +%s`); without a parseable time the file's
// mtime is used. Up to a minute in the future is tolerated (clock skew).
func handoverFresh(content []byte, mtime, now time.Time, maxAge time.Duration) bool {
	at := mtime
	if s := strings.TrimSpace(string(content)); s != "" {
		if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
			at = time.Unix(sec, 0)
		}
	}
	if at.IsZero() {
		return false
	}
	age := now.Sub(at)
	return age >= -time.Minute && age <= maxAge
}

// ---------------------------------------------------------------------------
// Adopt / Detach
// ---------------------------------------------------------------------------

// adopt takes over a running sing-box left by the previous switchyard. It
// returns whether it did, and why not otherwise ("" when there was nothing
// to adopt).
func (m *Manager) adopt() (bool, string) {
	// Boot: a detached marker the reaper did not consume is stale (and must
	// not make a later reaper spare a sing-box nobody watches).
	_ = os.Remove(m.detachedPath())
	saved, _ := os.ReadFile(m.logOffPath())
	_ = os.Remove(m.logOffPath())

	bin, ok := m.bin()
	if !ok {
		return false, ""
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stMu.Lock()
	busy := m.proc != nil && !isDone(m.proc.done)
	m.stMu.Unlock()
	if busy {
		return false, "a sing-box is already managed"
	}
	b, err := os.ReadFile(m.pidPath())
	if err != nil {
		return false, ""
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || !pidAlive(pid) {
		return false, ""
	}
	if !processMatches(pid, m.configPath()) {
		return false, fmt.Sprintf("pid %d is not a sing-box run of %s", pid, m.configPath())
	}
	exe, err := m.exeOf(pid)
	if err != nil {
		return false, fmt.Sprintf("pid %d: %v", pid, err)
	}
	if !sameFile(exe, bin) {
		return false, fmt.Sprintf("pid %d runs %s, not %s", pid, exe, bin)
	}
	cfg, err := os.ReadFile(m.configPath())
	if err != nil {
		return false, fmt.Sprintf("read %s: %v", m.configPath(), err)
	}
	client := &http.Client{Timeout: time.Second}
	if !m.probe(context.Background(), client) {
		return false, fmt.Sprintf("pid %d: clash api at %s does not answer with our secret", pid, m.opts.ClashAPI)
	}
	if !pidAlive(pid) {
		return false, fmt.Sprintf("pid %d exited", pid)
	}

	p := &proc{pid: pid, startedAt: time.Now(), done: make(chan struct{}),
		quit: make(chan struct{}), adopted: true, config: cfg}
	m.stMu.Lock()
	m.gen++
	p.gen = m.gen
	m.proc = p
	m.stopped = false
	m.failures = 0
	m.lastError = ""
	m.stMu.Unlock()

	// Continue where the previous switchyard stopped forwarding.
	m.logMu.Lock()
	m.logOff = resumeLogOffset(m.logPath(), saved)
	m.logMu.Unlock()
	go m.followLog(p)
	go m.watchAdopted(bin, p)
	return true, ""
}

// sameFile reports whether a and b name the same file (symlinks resolved).
func sameFile(a, b string) bool {
	ra, err1 := resolvePath(a)
	rb, err2 := resolvePath(b)
	if err1 != nil || err2 != nil {
		return false
	}
	if ra == rb {
		return true
	}
	sa, err1 := os.Stat(ra)
	sb, err2 := os.Stat(rb)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// watchAdopted polls an adopted (not our child) process until it exits.
func (m *Manager) watchAdopted(bin string, p *proc) {
	t := time.NewTicker(m.adoptPoll)
	defer t.Stop()
	for {
		select {
		case <-p.quit:
			return
		case <-t.C:
		}
		if !pidAlive(p.pid) {
			break
		}
	}
	p.waitErr = errors.New("adopted sing-box exited")
	m.exited(bin, p)
}

// detach forgets the running sing-box without signalling it: the pidfile
// stays so the next switchyard can adopt it (handover). Auto-restart is off
// afterwards, like after Stop.
func (m *Manager) detach() {
	m.stopHelpers()
	m.stMu.Lock()
	m.stopped = true
	m.stMu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stMu.Lock()
	m.stopped = true
	m.gen++
	p := m.proc
	m.proc = nil
	if p != nil && p.quit != nil {
		select {
		case <-p.quit:
		default:
			close(p.quit)
		}
	}
	m.stMu.Unlock()
	m.pumpLog()
	if p == nil || isDone(p.done) {
		return
	}
	// For the next switchyard (Adopt): where its log forwarding resumes.
	m.saveLogOffset()
	// For the unit's ExecStopPost (Reap): leave this sing-box running.
	if err := writeMarker(m.detachedPath(), time.Now()); err != nil {
		fmt.Fprintf(m.log, "switchyard: write %s: %v\n", m.detachedPath(), err)
	}
}

// saveLogOffset records the forwarded part of sing-box.log and the file's
// identity in WorkDir/sing-box.log.off.
func (m *Manager) saveLogOffset() {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	st, err := os.Stat(m.logPath())
	if err != nil {
		return
	}
	dev, ino, ok := fileIdentity(st)
	if !ok {
		return
	}
	tmp := m.logOffPath() + ".tmp"
	if os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d %d\n", m.logOff, dev, ino)), 0o600) == nil {
		if os.Rename(tmp, m.logOffPath()) != nil {
			_ = os.Remove(tmp)
		}
	}
}

// resumeLogOffset is where forwarding of logPath continues after an
// adoption: the saved offset when it belongs to this very file and still
// fits, else the current end (what the previous switchyard forwarded is
// unknown: skip it rather than repeat it).
func resumeLogOffset(logPath string, saved []byte) int64 {
	st, err := os.Stat(logPath)
	if err != nil {
		return 0
	}
	var off int64
	var dev, ino uint64
	if n, _ := fmt.Sscanf(strings.TrimSpace(string(saved)), "%d %d %d", &off, &dev, &ino); n == 3 && off >= 0 && off <= st.Size() {
		if d, i, ok := fileIdentity(st); ok && d == dev && i == ino {
			return off
		}
	}
	return st.Size()
}

// ---------------------------------------------------------------------------
// Reaper (unit ExecStopPost)
// ---------------------------------------------------------------------------

// reap stops a sing-box left running from WorkDir after switchyard ended,
// unless a fresh detached marker says it was handed over on purpose. It
// signals only a live (not zombie) process named by the pidfile whose
// command line runs our config.json, and waits for it to be gone so the
// unit's next ExecStopPost (gateway cleanup) sees it stopped.
func (m *Manager) reap(now time.Time, grace time.Duration) string {
	if _, err := os.Lstat(m.detachedPath()); err == nil {
		fresh := markerFresh(m.detachedPath(), now)
		_ = os.Remove(m.detachedPath())
		if fresh {
			return "sing-box was handed over to the next switchyard; leaving it running"
		}
	}
	b, err := os.ReadFile(m.pidPath())
	if err != nil {
		return "no sing-box pidfile; nothing to stop"
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return "invalid sing-box pidfile; nothing to stop"
	}
	if !pidAlive(pid) {
		return fmt.Sprintf("sing-box (pid %d) is not running", pid)
	}
	if !processMatches(pid, m.configPath()) {
		return fmt.Sprintf("pid %d is not a sing-box run of %s; left alone", pid, m.configPath())
	}
	killPID(pid, grace)
	deadline := time.Now().Add(3 * time.Second)
	for pidAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if pidAlive(pid) {
		return fmt.Sprintf("sing-box (pid %d) is still running after SIGKILL", pid)
	}
	if m.pidPathMatches(pid) {
		_ = os.Remove(m.pidPath())
	}
	return fmt.Sprintf("stopped the leftover sing-box (pid %d)", pid)
}

// ---------------------------------------------------------------------------
// sing-box output file
// ---------------------------------------------------------------------------

func (m *Manager) logPath() string { return filepath.Join(m.opts.WorkDir, logFileName) }

// openChildLog truncates the output file for a new child (after forwarding
// what the previous one wrote) and returns it for stdout/stderr.
func (m *Manager) openChildLog() (*os.File, error) {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	m.pumpLocked()
	f, err := os.OpenFile(m.logPath(), os.O_WRONLY|os.O_CREATE|os.O_TRUNC|os.O_APPEND, 0o600)
	m.logOff = 0
	return f, err
}

// pumpLog forwards new output into the ring log.
func (m *Manager) pumpLog() {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	m.pumpLocked()
}

func (m *Manager) pumpLocked() {
	f, err := os.Open(m.logPath())
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	if st.Size() < m.logOff { // truncated
		m.logOff = 0
	}
	if st.Size() == m.logOff {
		return
	}
	if _, err := f.Seek(m.logOff, io.SeekStart); err != nil {
		return
	}
	n, _ := io.Copy(m.log, f)
	m.logOff += n
	if m.logOff >= maxLogFile {
		if m.beforeTruncate != nil {
			m.beforeTruncate()
		}
		// Only when nothing was appended since the copy (else the next
		// tick tries again). The child appends (O_APPEND), so it continues
		// at the new end.
		if st, err := f.Stat(); err == nil && st.Size() == m.logOff && os.Truncate(m.logPath(), 0) == nil {
			m.logOff = 0
		}
	}
}

// followLog forwards p's output until it exits or is detached.
func (m *Manager) followLog(p *proc) {
	t := time.NewTicker(logPoll)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			m.pumpLog()
			return
		case <-p.quit:
			return
		case <-t.C:
			m.pumpLog()
		}
	}
}

// alreadyRuns reports whether applying config changes nothing: the live
// process was started with (or adopted on) exactly these bytes, config.json
// still holds them, and it answers its Clash API. A process that never got
// ready fails the last test and is replaced. Files the config names by path
// (rule lists) are watched and reloaded by sing-box itself. Caller holds
// opMu.
func (m *Manager) alreadyRuns(ctx context.Context, config []byte) bool {
	m.stMu.Lock()
	p := m.proc
	ok := p != nil && !isDone(p.done) && bytes.Equal(p.config, config)
	m.stMu.Unlock()
	if !ok || !pidAlive(p.pid) {
		return false
	}
	// An automatic restart does not wait for the tun, whose setup may still
	// fail just after the API is up (settleTun).
	if !p.adopted && time.Since(p.startedAt) < m.tunSettle && hasTunInbound(config) {
		return false
	}
	disk, err := os.ReadFile(m.configPath())
	if err != nil || !bytes.Equal(disk, config) {
		return false
	}
	return m.probe(ctx, &http.Client{Timeout: 2 * time.Second}) && !isDone(p.done)
}
