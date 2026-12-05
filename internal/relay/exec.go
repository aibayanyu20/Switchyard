package relay

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"switchyard/internal/model"
)

// Error is a deploy / SSH error with a stable code and Chinese text.
type Error struct {
	Code string `json:"code"`
	Msg  string `json:"error"`
	Hint string `json:"hint"`
	// Log is extra (redacted) output for the failed step, e.g. journalctl.
	Log string `json:"-"`
	// Got / Want are the fingerprints of a host_key_mismatch.
	Got, Want string `json:"-"`
}

func (e *Error) Error() string { return e.Msg }

func newErr(code, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Error codes (docs/API.md).
const (
	CodeSSHTimeout        = "ssh_timeout"
	CodeSSHRefused        = "ssh_refused"
	CodeSSHDNS            = "ssh_dns"
	CodeSSHAuth           = "ssh_auth"
	CodeSSHVia            = "ssh_via" // the server in between (Target.Via) cannot be used
	CodeKeyInvalid        = "key_invalid"
	CodeKeyEncrypted      = "key_encrypted"
	CodeKeyPassphrase     = "key_passphrase"
	CodeHostKeyMismatch   = "host_key_mismatch"
	CodeNoRoot            = "no_root"
	CodeSudoPassword      = "sudo_password"
	CodeSudoWrong         = "sudo_wrong"
	CodeRequireTTY        = "requiretty"
	CodeNoSystemd         = "no_systemd"
	CodeUnsupportedArch   = "unsupported_arch"
	CodeUnsupportedOS     = "unsupported_os"
	CodeMissingTools      = "missing_tools"
	CodeDiskFull          = "disk_full"
	CodePortBusy          = "port_busy"
	CodeDownloadFailed    = "download_failed"
	CodeChecksumMismatch  = "checksum_mismatch"
	CodeConfigCheckFailed = "config_check_failed"
	CodeServiceFailed     = "service_failed"
	CodeUnreachablePort   = "unreachable_port"
	CodeCanceled          = "canceled"
	CodeInternal          = "internal"
)

// Target is where to connect.
type Target struct {
	Host     string
	Port     int
	User     string
	AuthType model.RelayAuthType
	// Via: log in through this server (nil = directly).
	Via *Jump
}

// Jump is a server the login to another one goes through. It opens the TCP
// connection and resolves the other one's host name.
type Jump struct {
	Name        string
	Target      Target
	Credentials Credentials
	Fingerprint string // its trusted host key, required
}

// Executor runs commands on a connected relay.
type Executor interface {
	// Run executes `sh -c <cmd>`; when asRoot and the login user is not root it
	// is wrapped with sudo (-n when NOPASSWD, else -k -S -p '' with the sudo
	// password prepended to stdin). stdin may be nil. err is non-nil only
	// when the command could not run to completion (transport, ctx); a
	// non-zero exit status is reported in exit.
	Run(ctx context.Context, cmd string, stdin io.Reader, asRoot bool) (stdout, stderr string, exit int, err error)
	Close() error
}

// Privileged is implemented by executors that know how root is obtained:
// "root" | "sudo-nopasswd" | "sudo-password".
type Privileged interface{ Privilege() string }

// Dialer connects to a relay over SSH.
type Dialer interface {
	// wantFP "" = TOFU (accept and report); otherwise mismatch → *Error{Code:"host_key_mismatch"}.
	Dial(ctx context.Context, t Target, c Credentials, wantFP string) (ex Executor, fingerprint string, err error)
}

// PlainDialer is implemented by dialers that can log in without the
// privilege check of Dial (for commands that need no root, such as the
// 实时状态 stream). The executor's Run must then not be asked for root.
type PlainDialer interface {
	DialPlain(ctx context.Context, t Target, c Credentials, wantFP string) (ex Executor, fingerprint string, err error)
}

// shq single-quotes s for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var rePrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)

// redact replaces every secret (len ≥ 4) and any PEM private key block in s
// with "***".
func redact(s string, secrets ...string) string {
	if s == "" {
		return s
	}
	s = rePrivateKeyBlock.ReplaceAllString(s, "***")
	for _, sec := range secrets {
		if len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "***")
			// a multi-line secret (private key) may appear line by line
			if strings.Contains(sec, "\n") {
				for _, line := range strings.Split(sec, "\n") {
					if l := strings.TrimSpace(line); len(l) >= 16 {
						s = strings.ReplaceAll(s, l, "***")
					}
				}
			}
		}
	}
	return s
}

// Redact is redact for callers outside the package (API error texts).
func Redact(s string, secrets ...string) string { return redact(s, secrets...) }

// tail returns the last n bytes of s (on a rune boundary).
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return s[i:]
		}
	}
	return s
}
