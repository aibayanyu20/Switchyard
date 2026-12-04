// Package runtime manages the sing-box child process and talks to its
// Clash API.
//
// CONTRACT (used by internal/api and cmd/switchyard):
package runtime

import (
	"context"
	"os"
	"time"
)

type Options struct {
	Binary    string                                  // path to sing-box; "" = look up "sing-box" in PATH
	WorkDir   string                                  // directory for config.json, cache.db and rule-set cache; created if missing
	ClashAPI  string                                  // "127.0.0.1:9090" — must match compiler.Input.ClashAPIListen
	Secret    string                                  // must match compiler.Input.ClashAPISecret
	LogWriter interface{ Write([]byte) (int, error) } // sing-box stdout/stderr go here (may be nil)
}

// Manager is safe for concurrent use. All methods are serialised internally.
type Manager struct{ impl }

func New(opts Options) *Manager { return newManager(opts) }

// Available reports whether the sing-box binary exists, and its version
// string (first line of `sing-box version`).
func (m *Manager) Available() (ok bool, version string) { return m.available() }

// Apply runs `sing-box check` on config; if it fails returns *CheckError
// (stderr text) and leaves the running process untouched. If it passes,
// writes WorkDir/config.json atomically and (re)starts sing-box, then waits
// up to 3s for the Clash API to answer. If the new process exits or never
// answers, it restores the previous config.json, restarts that, and returns
// *StartError. If the binary is missing it returns ErrUnavailable without
// writing anything.
//
// When sing-box is up and was started with exactly these bytes, nothing
// changes and nothing is restarted: Apply returns nil (as for any success).
func (m *Manager) Apply(ctx context.Context, config []byte) error { return m.apply(ctx, config, false) }

// Reapply is Apply without that shortcut: sing-box is always restarted.
func (m *Manager) Reapply(ctx context.Context, config []byte) error {
	return m.apply(ctx, config, true)
}

// Start starts sing-box with the existing WorkDir/config.json (used at boot).
// Returns nil and does nothing if config.json does not exist.
func (m *Manager) Start(ctx context.Context) error { return m.start(ctx) }

// Stop stops the child process (SIGTERM, then SIGKILL after 5s).
func (m *Manager) Stop() error { return m.stop() }

// Adopt (boot, before the first Apply) takes over a sing-box left running
// by the previous switchyard instead of killing it: only when the pidfile
// names a live sing-box run of WorkDir/config.json, started from the same
// binary file (Linux /proc/<pid>/exe; never on other systems), whose Clash
// API answers with Options.Secret. An adopted process is watched like a
// child (auto-restart when it dies) and Stop terminates it. A following
// Apply of byte-identical config is a no-op, as for a child; anything else
// restarts it as usual. why explains a refusal ("" when there was nothing
// to adopt).
func (m *Manager) Adopt() (adopted bool, why string) { return m.adopt() }

// Detach forgets the running sing-box without stopping it and keeps the
// pidfile, so the next switchyard can Adopt it (handover on upgrade). When
// a sing-box was running it also writes WorkDir/detached (for Reap) and
// WorkDir/sing-box.log.off (where Adopt resumes forwarding its output).
func (m *Manager) Detach() { m.detach() }

// HandoverRequested reports whether WorkDir/handover exists and was written
// (by install.sh, content `date +%s`) within HandoverMaxAge of now.
func (m *Manager) HandoverRequested(now time.Time) bool { return m.handoverRequested(now) }

// ClearHandover removes the handover marker.
func (m *Manager) ClearHandover() { m.clearHandover() }

// Reap is the unit's ExecStopPost ("switchyard reap-sing-box"), run after
// switchyard ended: a fresh WorkDir/detached marker (written by Detach)
// is consumed and sing-box left running; otherwise the pidfile's sing-box
// (only a live process running WorkDir/config.json) gets SIGTERM, then
// SIGKILL after grace, and Reap waits until it is gone. It returns what it
// did, for the journal. Only Options.WorkDir is used.
func (m *Manager) Reap(grace time.Duration) string { return m.reap(time.Now(), grace) }

type Status struct {
	Available bool      `json:"available"`
	Version   string    `json:"version"`
	Running   bool      `json:"running"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
	Stopped   bool      `json:"stopped"`   // Stop or Detach was called (or a failed Apply left it off): do not start it in the background
	LastError string    `json:"lastError"` // last check/start error, "" after a success
}

func (m *Manager) Status() Status { return m.status() }

// Delay asks the Clash API to test one outbound tag. Returns ms, or an error
// on timeout / failure.
func (m *Manager) Delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error) {
	return m.delay(ctx, tag, testURL, timeout)
}

// SelectProxy (v0.16) switches the selector outbound group to member
// through the Clash API (PUT /proxies/{group} {"name": member}); no restart.
// ErrNoSuchProxy (wrapped) when the running config has no such group.
func (m *Manager) SelectProxy(ctx context.Context, group, member string) error {
	return m.selectProxy(ctx, group, member)
}

// Proxy (v0.16) reads a selector through the Clash API (GET
// /proxies/{group}): its current member ("now") and its members in config
// order ("all"). ErrNoSuchProxy (wrapped) when there is no such outbound.
func (m *Manager) Proxy(ctx context.Context, group string) (now string, all []string, err error) {
	return m.proxy(ctx, group)
}

// CurrentConfig (v0.16) returns the config.json on disk: the config the
// running sing-box was started with (after a failed Apply it is the
// previous one again). os.ErrNotExist (wrapped) when there is none.
func (m *Manager) CurrentConfig() ([]byte, error) { return os.ReadFile(m.configPath()) }

// ProbeDelays (v0.7) runs a throw-away sing-box (same binary) with config in
// a temp dir under WorkDir/probe-*, Clash API on clashListen (a free
// 127.0.0.1 port chosen by the caller), waits ≤3s for the API, runs Delay for
// every tag with ≤16 in parallel, kills the process and removes the dir.
// Results are keyed by tag; Ms=-1 + Err text on failure. Returns
// ErrUnavailable if the binary is missing. It never touches the main
// process or its config.json.
func (m *Manager) ProbeDelays(ctx context.Context, config []byte, clashListen, secret string,
	tags []string, testURL string, timeout time.Duration) (map[string]ProbeResult, error) {
	return m.probeDelays(ctx, config, clashListen, secret, tags, testURL, timeout)
}

// RunHelper runs a throw-away sing-box (same binary) with config, which
// listens on listen, in a temp dir of its own, and returns once it accepts
// connections. stop kills it and removes the dir; so do Stop and Detach. It
// never touches the main process or its config.json.
func (m *Manager) RunHelper(ctx context.Context, config []byte, listen string) (stop func(), err error) {
	return m.runHelper(ctx, config, listen)
}

// ProbeResult is one ProbeDelays result.
type ProbeResult struct {
	Ms  int
	Err string
}

var ErrUnavailable = errUnavailable

type CheckError struct{ Output string }

func (e *CheckError) Error() string { return "sing-box check failed: " + e.Output }

type StartError struct{ Output string }

func (e *StartError) Error() string { return "sing-box failed to start: " + e.Output }
