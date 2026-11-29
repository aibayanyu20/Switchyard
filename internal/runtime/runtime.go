// Package runtime manages the sing-box child process and talks to its
// Clash API.
//
// CONTRACT (used by internal/api and cmd/switchyard):
package runtime

import (
	"context"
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
func (m *Manager) Apply(ctx context.Context, config []byte) error { return m.apply(ctx, config) }

// Start starts sing-box with the existing WorkDir/config.json (used at boot).
// Returns nil and does nothing if config.json does not exist.
func (m *Manager) Start(ctx context.Context) error { return m.start(ctx) }

// Stop stops the child process (SIGTERM, then SIGKILL after 5s).
func (m *Manager) Stop() error { return m.stop() }

type Status struct {
	Available bool      `json:"available"`
	Version   string    `json:"version"`
	Running   bool      `json:"running"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
	LastError string    `json:"lastError"` // last check/start error, "" after a success
}

func (m *Manager) Status() Status { return m.status() }

// Delay asks the Clash API to test one outbound tag. Returns ms, or an error
// on timeout / failure.
func (m *Manager) Delay(ctx context.Context, tag, testURL string, timeout time.Duration) (int, error) {
	return m.delay(ctx, tag, testURL, timeout)
}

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
