package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errUnavailable = errors.New("sing-box binary not available")

// ErrDelayFailed (v0.16) is wrapped by Delay when the Clash API answered
// that the test itself failed or timed out (HTTP 503 / 504): the outbound
// is unusable right now. Transport errors (API down, sing-box restarting)
// are not wrapped, so callers can tell "member dead" from "cannot ask".
var ErrDelayFailed = errors.New("delay test failed")

// delayFailedError keeps the delay error text unchanged while matching
// ErrDelayFailed.
type delayFailedError struct{ msg string }

func (e delayFailedError) Error() string        { return e.msg }
func (e delayFailedError) Is(target error) bool { return target == ErrDelayFailed }

// ErrNoSuchProxy (v0.16) is returned by Proxy / SelectProxy when the
// running config has no outbound with that tag (HTTP 404).
var ErrNoSuchProxy = errors.New("no such proxy")

const (
	configName      = "config.json"
	checkConfigName = "config.check.json"
	pidFileName     = "sing-box.pid"
	checkTimeout    = 30 * time.Second
	reprobeDelay    = 150 * time.Millisecond
	maxCheckOutput  = 4096
	startErrLines   = 40
	readyTimeout    = 3 * time.Second
	setsTimeout     = 20 * time.Second // ready timeout with rule sets to load
	stopGrace       = 5 * time.Second
	maxBackoff      = 30 * time.Second
	stableRun       = 30 * time.Second
)

// impl holds the Manager state.
//
// opMu serialises long operations (Apply/Start/Stop/auto-restart).
// stMu guards the small state fields and is never held across blocking
// calls, so Status() stays responsive.
type impl struct {
	opts Options
	log  *ringLog

	availMu sync.Mutex
	binary  string
	version string

	opMu sync.Mutex

	stMu      sync.Mutex
	proc      *proc
	gen       uint64 // incremented on every deliberate start/stop
	stopped   bool   // Stop was called; suppresses auto-restart
	failures  int    // consecutive unexpected exits
	lastError string

	readyTimeout time.Duration // overridable in tests
	// setsTimeout is the readyTimeout of a config with rule-set files or
	// remote rule sets: sing-box reads them all, and downloads the remote
	// ones it has no copy of, before it opens the Clash API.
	setsTimeout time.Duration

	// tunSettle (v0.5 旁路由): extra time a config with a tun inbound must
	// stay up after the Clash API answers (tun setup is fatal and may come
	// just after the API is up). Overridable in tests.
	tunSettle time.Duration
	// nftCleanup runs after an unexpected exit of a process whose config had
	// a tun inbound (best effort; overridable in tests).
	nftCleanup func()

	// exeOf resolves the binary a pid runs (adoption); adoptPoll is how
	// often an adopted process is checked. Overridable in tests.
	exeOf     func(pid int) (string, error)
	adoptPoll time.Duration

	// logMu guards logOff, the part of WorkDir/sing-box.log already
	// forwarded into log.
	logMu  sync.Mutex
	logOff int64
	// helpers are the running throw-away processes (probe.go); noHelpers:
	// Stop or Detach was called, they end with us.
	helpMu    sync.Mutex
	helpers   map[*helper]struct{}
	noHelpers bool
	// beforeTruncate runs between forwarding and truncating a large
	// sing-box.log (tests only).
	beforeTruncate func()
}

type proc struct {
	cmd       *exec.Cmd // nil for an adopted process
	pid       int
	startedAt time.Time
	gen       uint64
	done      chan struct{} // closed when the process has exited
	expected  bool          // guarded by stMu: exit was requested by us
	waitErr   error         // valid after done is closed
	quit      chan struct{} // closed by Detach: stop watching
	adopted   bool          // started by an earlier switchyard (Adopt)
	config    []byte        // the config.json it was started with
}

func newManager(opts Options) *Manager {
	m := &Manager{}
	m.opts = opts
	m.log = newRingLog(400, opts.LogWriter)
	m.readyTimeout = readyTimeout
	m.setsTimeout = setsTimeout
	m.tunSettle = tunSettleDelay
	m.nftCleanup = deleteSingBoxNftTable
	m.exeOf = processExe
	m.adoptPoll = adoptPoll
	return m
}

const tunSettleDelay = 800 * time.Millisecond

// hasTunInbound reports whether a compiled config declares a tun inbound.
func hasTunInbound(config []byte) bool {
	var doc struct {
		Inbounds []struct {
			Type string `json:"type"`
		} `json:"inbounds"`
	}
	if json.Unmarshal(config, &doc) != nil {
		return false
	}
	for _, ib := range doc.Inbounds {
		if ib.Type == "tun" {
			return true
		}
	}
	return false
}

// deleteSingBoxNftTable removes the nftables table sing-box's auto_redirect
// installs. A sing-box killed with SIGKILL leaves it behind, which
// blackholes LAN clients until the next start; the automatic restart also
// recreates/cleans it, so this is best effort and never fails.
func deleteSingBoxNftTable() {
	nft, err := exec.LookPath("nft")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, nft, "delete", "table", "inet", "sing-box").Run()
}

// settleTun waits tunSettle when config has a tun inbound and reports an
// error if the process exited meanwhile.
func (m *Manager) settleTun(ctx context.Context, p *proc, config []byte) error {
	if m.tunSettle <= 0 || !hasTunInbound(config) {
		return nil
	}
	select {
	case <-p.done:
		return fmt.Errorf("sing-box exited: %v", p.waitErr)
	case <-time.After(m.tunSettle):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (m *Manager) configPath() string { return filepath.Join(m.opts.WorkDir, configName) }

// ---------------------------------------------------------------------------
// Binary discovery
// ---------------------------------------------------------------------------

func (m *Manager) available() (bool, string) {
	m.availMu.Lock()
	defer m.availMu.Unlock()
	if m.binary != "" {
		return true, m.version
	}
	bin := m.opts.Binary
	if bin == "" {
		p, err := exec.LookPath("sing-box")
		if err != nil {
			return false, ""
		}
		bin = p
	} else if _, err := exec.LookPath(bin); err != nil {
		return false, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return false, ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	m.binary = bin
	m.version = strings.TrimSpace(line)
	return true, m.version
}

func (m *Manager) bin() (string, bool) {
	ok, _ := m.available()
	if !ok {
		return "", false
	}
	m.availMu.Lock()
	defer m.availMu.Unlock()
	return m.binary, true
}

// ---------------------------------------------------------------------------
// Public operations
// ---------------------------------------------------------------------------

func (m *Manager) apply(ctx context.Context, config []byte, force bool) error {
	bin, ok := m.bin()
	if !ok {
		return errUnavailable
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	// The caller's ctx is typically an HTTP request. Once we start, a
	// dropped client must not abort check/restart half-way (which would
	// misreport a valid config or roll back a good one), so the work runs
	// on a detached context with its own timeouts. A ctx that is already
	// done before we start is honoured.
	if err := ctx.Err(); err != nil {
		return err
	}
	m.allowHelpers()
	ctx = context.WithoutCancel(ctx)

	if err := os.MkdirAll(m.opts.WorkDir, 0o755); err != nil {
		return m.fail(err)
	}
	// sing-box already runs exactly this config: a restart would only cut
	// every connection.
	if !force && m.alreadyRuns(ctx, config) {
		m.stMu.Lock()
		m.stopped = false
		m.failures = 0
		m.lastError = ""
		m.stMu.Unlock()
		return nil
	}
	if err := m.check(ctx, bin, config); err != nil {
		return m.fail(err)
	}

	m.stMu.Lock()
	wasRunning := m.proc != nil && !isDone(m.proc.done) && !m.stopped
	m.stMu.Unlock()

	path := m.configPath()
	prev, err := os.ReadFile(path)
	hadPrev := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return m.fail(err)
	}
	if err := writeAtomic(path, config); err != nil {
		return m.fail(err)
	}

	m.stopProcess()
	mark := m.log.mark()
	p, err := m.startProcess(bin)
	if err == nil {
		err = m.waitReady(ctx, p, config)
	}
	if err == nil {
		err = m.settleTun(ctx, p, config)
	}
	if err == nil {
		m.stMu.Lock()
		m.stopped = false
		m.failures = 0
		m.lastError = ""
		m.stMu.Unlock()
		return nil
	}

	// Roll back.
	m.pumpLog()
	out := strings.Join(m.log.since(mark, startErrLines), "\n")
	if out == "" {
		out = err.Error()
	} else {
		out = err.Error() + "\n" + out
	}
	m.stopProcess()
	if hadPrev {
		_ = writeAtomic(path, prev)
		// Only bring the previous config back if it was actually running
		// (and not deliberately stopped) before this Apply.
		if wasRunning {
			if rp, rerr := m.startProcess(bin); rerr == nil {
				_ = m.waitReady(ctx, rp, prev)
			}
		} else {
			m.stMu.Lock()
			m.stopped = true
			m.stMu.Unlock()
		}
	} else {
		_ = os.Remove(path)
	}
	return m.fail(&StartError{Output: out})
}

func (m *Manager) start(ctx context.Context) error {
	bin, ok := m.bin()
	if !ok {
		return errUnavailable
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	m.allowHelpers()
	ctx = context.WithoutCancel(ctx)
	cur, err := os.ReadFile(m.configPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && m.alreadyRuns(ctx, cur) {
		m.stMu.Lock()
		m.stopped = false
		m.lastError = ""
		m.stMu.Unlock()
		return nil
	}
	m.stopProcess()
	m.stMu.Lock()
	m.stopped = false
	m.failures = 0
	m.stMu.Unlock()
	mark := m.log.mark()
	p, err := m.startProcess(bin)
	if err == nil {
		err = m.waitReady(ctx, p, cur)
	}
	if err != nil {
		// Leave the auto-restart watcher to retry if the process died.
		m.pumpLog()
		out := strings.Join(m.log.since(mark, startErrLines), "\n")
		if out != "" {
			out = err.Error() + "\n" + out
		} else {
			out = err.Error()
		}
		return m.fail(&StartError{Output: out})
	}
	m.stMu.Lock()
	m.lastError = ""
	m.stMu.Unlock()
	return nil
}

func (m *Manager) stop() error {
	m.stopHelpers()
	m.stMu.Lock()
	m.stopped = true
	m.stMu.Unlock()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stMu.Lock()
	m.stopped = true
	m.stMu.Unlock()
	m.stopProcess()
	return nil
}

func (m *Manager) status() Status {
	ok, ver := m.available()
	m.stMu.Lock()
	defer m.stMu.Unlock()
	s := Status{Available: ok, Version: ver, Stopped: m.stopped, LastError: m.lastError}
	if p := m.proc; p != nil && !isDone(p.done) {
		s.Running = true
		s.PID = p.pid
		s.StartedAt = p.startedAt
	}
	return s
}

func (m *Manager) delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error) {
	return delayAt(ctx, m.opts.ClashAPI, m.opts.Secret, tag, testURL, timeout)
}

// delayAt runs a Clash API delay test against the API at api.
func delayAt(ctx context.Context, api, secret, tag, testURL string, timeout time.Duration) (int, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ms := timeout.Milliseconds()
	if ms > 32767 { // sing-box parses timeout as int16
		ms = 32767
		timeout = time.Duration(ms) * time.Millisecond
	}
	u := fmt.Sprintf("http://%s/proxies/%s/delay?timeout=%d&url=%s",
		api, url.PathEscape(tag), ms, url.QueryEscape(testURL))
	ctx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var r struct {
		Delay   int    `json:"delay"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &r)
	if resp.StatusCode != http.StatusOK {
		msg := r.Message
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		if msg == "" {
			msg = resp.Status
		}
		if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			// Same text as before; errors.Is(err, ErrDelayFailed) holds.
			return 0, delayFailedError{fmt.Sprintf("delay test %q: %s", tag, msg)}
		}
		return 0, fmt.Errorf("delay test %q: %s", tag, msg)
	}
	if r.Delay <= 0 {
		// sing-box reports whole milliseconds; a sub-millisecond loopback
		// test yields 0, which callers would mistake for "no result".
		return 1, nil
	}
	return r.Delay, nil
}

// clashCall sends one Clash API request with the manager's secret and a
// short timeout; it returns the status and (limited) body.
func (m *Manager) clashCall(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+m.opts.ClashAPI+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	m.auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	return resp.StatusCode, b, nil
}

// clashMessage returns the Clash API error message of body, else status.
func clashMessage(status int, body []byte) string {
	var r struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &r)
	if r.Message != "" {
		return r.Message
	}
	if t := strings.TrimSpace(string(body)); t != "" {
		return t
	}
	return http.StatusText(status)
}

func (m *Manager) selectProxy(ctx context.Context, group, member string) error {
	body, _ := json.Marshal(map[string]string{"name": member})
	status, b, err := m.clashCall(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), body)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("select %q in %q: %w", member, group, ErrNoSuchProxy)
	}
	return fmt.Errorf("select %q in %q: %s", member, group, clashMessage(status, b))
}

func (m *Manager) proxy(ctx context.Context, group string) (string, []string, error) {
	status, b, err := m.clashCall(ctx, http.MethodGet, "/proxies/"+url.PathEscape(group), nil)
	if err != nil {
		return "", nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", nil, fmt.Errorf("proxy %q: %w", group, ErrNoSuchProxy)
	default:
		return "", nil, fmt.Errorf("proxy %q: %s", group, clashMessage(status, b))
	}
	var r struct {
		Now string   `json:"now"`
		All []string `json:"all"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", nil, fmt.Errorf("proxy %q: %w", group, err)
	}
	return r.Now, r.All, nil
}

// ---------------------------------------------------------------------------
// Internals
// ---------------------------------------------------------------------------

func (m *Manager) fail(err error) error {
	m.stMu.Lock()
	m.lastError = err.Error()
	m.stMu.Unlock()
	return err
}

func (m *Manager) auth(req *http.Request) {
	if m.opts.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+m.opts.Secret)
	}
}

func (m *Manager) check(ctx context.Context, bin string, config []byte) error {
	file := filepath.Join(m.opts.WorkDir, checkConfigName)
	if err := os.WriteFile(file, config, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--disable-color", "check", "-c", file, "-D", m.opts.WorkDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("sing-box check did not finish within %s", checkTimeout)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return fmt.Errorf("run sing-box check: %w", err)
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		s = err.Error()
	}
	if len(s) > maxCheckOutput {
		s = s[:maxCheckOutput]
	}
	return &CheckError{Output: s}
}

// startProcess launches sing-box with config.json. Caller holds opMu.
//
// Before launching it kills a sing-box orphan left in WorkDir by a previous
// switchyard instance (recorded in the pidfile) and makes sure the Clash API
// port is free; otherwise a foreign process would answer the readiness probe
// in place of our child.
func (m *Manager) startProcess(bin string) (*proc, error) {
	m.killOrphan()
	if err := m.checkClashPortFree(); err != nil {
		return nil, err
	}
	// Output goes to a file, not a pipe: the process may outlive us
	// (handover) and would die of SIGPIPE writing to a pipe nobody reads.
	out, err := m.openChildLog()
	if err != nil {
		return nil, fmt.Errorf("open sing-box log: %w", err)
	}
	defer out.Close()
	// Remembered for alreadyRuns; config.json only changes under opMu. An
	// unreadable file is sing-box's error to report (and never a no-op).
	config, _ := os.ReadFile(m.configPath())
	cmd := exec.Command(bin, "--disable-color", "run", "-c", m.configPath(), "-D", m.opts.WorkDir)
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = time.Second
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start sing-box: %w", err)
	}
	m.stMu.Lock()
	m.gen++
	p := &proc{cmd: cmd, pid: cmd.Process.Pid, startedAt: time.Now(), gen: m.gen,
		done: make(chan struct{}), quit: make(chan struct{}), config: config}
	m.proc = p
	m.stMu.Unlock()
	_ = os.WriteFile(m.pidPath(), []byte(strconv.Itoa(p.pid)), 0o600)
	go m.followLog(p)
	go m.watch(bin, p)
	return p, nil
}

func (m *Manager) pidPath() string { return filepath.Join(m.opts.WorkDir, pidFileName) }

// killOrphan terminates a sing-box left running from our WorkDir by an
// earlier switchyard process (e.g. after a crash or SIGKILL). The pid is
// only signalled if it is not our own child and its command line names our
// config path, so a recycled pid is never touched.
func (m *Manager) killOrphan() {
	b, err := os.ReadFile(m.pidPath())
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		_ = os.Remove(m.pidPath())
		return
	}
	m.stMu.Lock()
	own := m.proc != nil && m.proc.pid == pid && !isDone(m.proc.done)
	m.stMu.Unlock()
	if own {
		return
	}
	if processMatches(pid, m.configPath()) {
		killPID(pid, stopGrace)
	}
	_ = os.Remove(m.pidPath())
}

// checkClashPortFree fails with a StartError if something already listens on
// the Clash API address.
func (m *Manager) checkClashPortFree() error {
	if m.opts.ClashAPI == "" {
		return nil
	}
	var l net.Listener
	var err error
	// The previous child may take a moment to release the socket.
	for i := 0; i < 10; i++ {
		l, err = net.Listen("tcp", m.opts.ClashAPI)
		if err == nil {
			l.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return &StartError{Output: fmt.Sprintf("clash api port %s in use (another sing-box or service is listening): %v", m.opts.ClashAPI, err)}
}

// stopProcess terminates the current child, if any, and forwards the rest
// of its output, so a log mark taken afterwards only sees what follows.
// Caller holds opMu.
func (m *Manager) stopProcess() {
	defer m.pumpLog()
	m.stMu.Lock()
	m.gen++
	p := m.proc
	if p != nil {
		p.expected = true
	}
	m.stMu.Unlock()
	if p == nil || isDone(p.done) {
		return
	}
	if p.adopted {
		// Not our child: signal by pid (only while it still is our
		// sing-box), the poller notices the exit.
		if processMatches(p.pid, m.configPath()) {
			killPID(p.pid, stopGrace)
		}
		select {
		case <-p.done:
		case <-time.After(2*m.adoptPoll + time.Second):
		}
		return
	}
	_ = signalTerm(p.cmd)
	select {
	case <-p.done:
	case <-time.After(stopGrace):
		_ = signalKill(p.cmd)
		<-p.done
	}
}

func (m *Manager) watch(bin string, p *proc) {
	p.waitErr = p.cmd.Wait()
	m.exited(bin, p)
}

// exited handles the end of process p (child or adopted): pidfile, done,
// and the automatic restart after an unexpected exit.
func (m *Manager) exited(bin string, p *proc) {
	if m.pidPathMatches(p.pid) {
		_ = os.Remove(m.pidPath())
	}
	close(p.done)

	m.stMu.Lock()
	if p.expected || m.stopped || m.gen != p.gen {
		m.stMu.Unlock()
		return
	}
	if time.Since(p.startedAt) >= stableRun {
		m.failures = 0
	}
	m.failures++
	backoff := time.Second << min(m.failures-1, 5)
	if backoff > maxBackoff {
		backoff = maxBackoff
	}
	m.lastError = fmt.Sprintf("sing-box exited unexpectedly (%v); restarting in %s", p.waitErr, backoff)
	gen := p.gen
	cleanup := m.nftCleanup
	m.stMu.Unlock()

	if cleanup != nil {
		if cfg, err := os.ReadFile(m.configPath()); err == nil && hasTunInbound(cfg) {
			cleanup()
		}
	}

	for {
		time.Sleep(backoff)

		m.opMu.Lock()
		m.stMu.Lock()
		abort := m.stopped || m.gen != gen
		m.stMu.Unlock()
		if abort {
			m.opMu.Unlock()
			return
		}
		_, err := m.startProcess(bin)
		if err == nil {
			m.opMu.Unlock()
			return // the new process has its own watcher
		}
		m.stMu.Lock()
		m.failures++
		backoff = min(time.Second<<min(m.failures-1, 5), maxBackoff)
		m.lastError = fmt.Sprintf("restart failed (%v); retrying in %s", err, backoff)
		m.stMu.Unlock()
		m.opMu.Unlock()
	}
}

func (m *Manager) pidPathMatches(pid int) bool {
	b, err := os.ReadFile(m.pidPath())
	return err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(pid)
}

// waitReady polls the Clash API until it answers, the process exits, or the
// timeout for config elapses. The error names remote rule sets: a download
// that fails ends the process (its last line says which), one that hangs is
// the likely reason for a timeout.
func (m *Manager) waitReady(ctx context.Context, p *proc, config []byte) error {
	timeout := m.readyTimeout
	remote, local := loadedRuleSets(config)
	if local || len(remote) > 0 {
		timeout = m.setsTimeout
	}
	err := m.waitReadyIn(ctx, p, timeout)
	if err != nil && len(remote) > 0 && !isDone(p.done) {
		return fmt.Errorf("rule-set download did not finish: %s (%w)", strings.Join(remote, ", "), err)
	}
	return err
}

// loadedRuleSets are the tags of the remote rule sets of a config, and
// whether it has rule-set files.
func loadedRuleSets(config []byte) (remote []string, local bool) {
	var doc struct {
		Route struct {
			RuleSet []struct {
				Type string `json:"type"`
				Tag  string `json:"tag"`
			} `json:"rule_set"`
		} `json:"route"`
	}
	_ = json.Unmarshal(config, &doc)
	for _, rs := range doc.Route.RuleSet {
		switch rs.Type {
		case "remote":
			remote = append(remote, rs.Tag)
		case "local":
			local = true
		}
	}
	return remote, local
}

func (m *Manager) waitReadyIn(ctx context.Context, p *proc, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for {
		if isDone(p.done) {
			return fmt.Errorf("sing-box exited: %v", p.waitErr)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+m.opts.ClashAPI+"/version", nil)
		m.auth(req)
		if resp, err := client.Do(req); err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				// Make sure it is our child answering, not a foreign
				// process that will make ours fail to bind and exit.
				select {
				case <-p.done:
					return fmt.Errorf("sing-box exited: %v", p.waitErr)
				case <-time.After(reprobeDelay):
				}
				if m.probe(ctx, client) && !isDone(p.done) {
					return nil
				}
				if isDone(p.done) {
					return fmt.Errorf("sing-box exited: %v", p.waitErr)
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("clash api at %s did not answer within %s", m.opts.ClashAPI, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (m *Manager) probe(ctx context.Context, client *http.Client) bool {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+m.opts.ClashAPI+"/version", nil)
	m.auth(req)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func isDone(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------------------
// Output ring buffer
// ---------------------------------------------------------------------------

type ringLog struct {
	mu      sync.Mutex
	fwd     io.Writer
	lines   []string
	size    int
	seq     uint64 // total complete lines ever written
	partial []byte
}

func newRingLog(size int, fwd interface{ Write([]byte) (int, error) }) *ringLog {
	r := &ringLog{size: size}
	if fwd != nil {
		r.fwd = fwd
	}
	return r
}

func (r *ringLog) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fwd != nil {
		_, _ = r.fwd.Write(b)
	}
	data := append(r.partial, b...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		r.push(strings.TrimRight(string(data[:i]), "\r"))
		data = data[i+1:]
	}
	if len(data) > 8192 { // flush very long unterminated lines
		r.push(string(data))
		data = nil
	}
	r.partial = append([]byte(nil), data...)
	return len(b), nil
}

func (r *ringLog) push(line string) {
	if len(r.lines) < r.size {
		r.lines = append(r.lines, line)
	} else {
		copy(r.lines, r.lines[1:])
		r.lines[len(r.lines)-1] = line
	}
	r.seq++
}

func (r *ringLog) mark() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// since returns up to n of the most recent lines written after mark,
// including any pending partial line.
func (r *ringLog) since(mark uint64, n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	avail := int(r.seq - mark)
	if avail > len(r.lines) {
		avail = len(r.lines)
	}
	out := append([]string(nil), r.lines[len(r.lines)-avail:]...)
	if len(r.partial) > 0 {
		out = append(out, string(r.partial))
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}
