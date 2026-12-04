package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
)

// sshHost is a real SSH server: password "pw", every command prints 0, and
// TCP forwarding through forward (nil = forbidden).
type sshHost struct {
	addr    string
	fp      string
	open    atomic.Int32 // connections
	mu      sync.Mutex
	asked   []string // forwarded addresses
	forward func(addr string) (net.Conn, *ssh.OpenChannelError)
}

func newSSHHost(t *testing.T, forward func(string) (net.Conn, *ssh.OpenChannelError)) *sshHost {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) != "pw" {
			return nil, errors.New("no")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	h := &sshHost{addr: l.Addr().String(), fp: ssh.FingerprintSHA256(signer.PublicKey()), forward: forward}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go h.serve(c, cfg)
		}
	}()
	return h
}

func (h *sshHost) serve(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	h.open.Add(1)
	defer h.open.Add(-1)
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		switch nc.ChannelType() {
		case "session":
			ch, rs, err := nc.Accept()
			if err != nil {
				return
			}
			go func() {
				for r := range rs {
					_ = r.Reply(r.Type == "exec", nil)
					if r.Type == "exec" {
						_, _ = io.WriteString(ch, "0\n")
						_, _ = ch.SendRequest("exit-status", false, make([]byte, 4))
						ch.Close()
					}
				}
			}()
		case "direct-tcpip":
			var d struct {
				Host  string
				Port  uint32
				OHost string
				OPort uint32
			}
			_ = ssh.Unmarshal(nc.ExtraData(), &d)
			addr := net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port)))
			h.mu.Lock()
			h.asked = append(h.asked, addr)
			h.mu.Unlock()
			if h.forward == nil {
				_ = nc.Reject(ssh.Prohibited, "open failed")
				continue
			}
			go func() {
				out, oe := h.forward(addr)
				if oe != nil {
					_ = nc.Reject(oe.Reason, oe.Message)
					return
				}
				ch, rs, err := nc.Accept()
				if err != nil {
					out.Close()
					return
				}
				go ssh.DiscardRequests(rs)
				go func() { _, _ = io.Copy(out, ch); out.Close() }()
				_, _ = io.Copy(ch, out)
				ch.Close()
			}()
		}
	}
}

func (h *sshHost) target() Target {
	host, p, _ := net.SplitHostPort(h.addr)
	port, _ := strconv.Atoi(p)
	return Target{Host: host, Port: port, User: "root", AuthType: model.RelayAuthPassword}
}

func (h *sshHost) jump(name string) *Jump {
	return &Jump{Name: name, Target: h.target(), Credentials: Credentials{Password: "pw"}, Fingerprint: h.fp}
}

func waitClosed(t *testing.T, hs ...*sshHost) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		n := int32(0)
		for _, h := range hs {
			n += h.open.Load()
		}
		if n == 0 {
			return
		}
	}
	t.Fatal("a connection stays open")
}

// The login goes through the other server: it gets the host name as typed,
// the host key and the password are those of the target, and both
// connections close together.
func TestDialVia(t *testing.T) {
	target := newSSHHost(t, nil)
	jump := newSSHHost(t, func(string) (net.Conn, *ssh.OpenChannelError) {
		c, err := net.Dial("tcp", target.addr)
		if err != nil {
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: err.Error()}
		}
		return c, nil
	})
	tg := Target{Host: "only-abroad.invalid", Port: 17007, User: "root", AuthType: model.RelayAuthPassword, Via: jump.jump("东京")}
	ex, fp, err := NewSSHDialer().Dial(context.Background(), tg, Credentials{Password: "pw"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if fp != target.fp {
		t.Fatalf("fingerprint %s, want the target's %s", fp, target.fp)
	}
	if out, _, code, err := ex.Run(context.Background(), "id -u", nil, true); err != nil || code != 0 || out != "0\n" {
		t.Fatalf("run %q %d %v", out, code, err)
	}
	if len(jump.asked) != 1 || jump.asked[0] != "only-abroad.invalid:17007" {
		t.Fatalf("asked %v", jump.asked)
	}
	ex.Close()
	waitClosed(t, target, jump)

	// errors about the target keep their codes, and nothing stays open
	for _, c := range []struct {
		pw, fp, code string
	}{{"wrong", "", CodeSSHAuth}, {"pw", jump.fp, CodeHostKeyMismatch}} {
		_, seen, err := NewSSHDialer().Dial(context.Background(), tg, Credentials{Password: c.pw}, c.fp)
		var e *Error
		if !errors.As(err, &e) || e.Code != c.code || seen != target.fp {
			t.Fatalf("%s: %v (seen %s)", c.code, err, seen)
		}
		waitClosed(t, target, jump)
	}
}

func TestDialViaErrors(t *testing.T) {
	fail := func(r ssh.RejectionReason, msg string) func(string) (net.Conn, *ssh.OpenChannelError) {
		return func(string) (net.Conn, *ssh.OpenChannelError) {
			return nil, &ssh.OpenChannelError{Reason: r, Message: msg}
		}
	}
	dial := func(j *Jump) *Error {
		t.Helper()
		tg := Target{Host: "nat.example.com", Port: 17007, User: "root", AuthType: model.RelayAuthPassword, Via: j}
		_, seen, err := NewSSHDialer().Dial(context.Background(), tg, Credentials{Password: "pw"}, "")
		var e *Error
		if !errors.As(err, &e) {
			t.Fatalf("not a relay error: %v", err)
		}
		if seen != "" {
			t.Fatalf("%s: the fingerprint of the server in between was reported as the target's", e.Code)
		}
		return e
	}
	for _, c := range []struct {
		forward func(string) (net.Conn, *ssh.OpenChannelError)
		code    string
		want    string
	}{
		{nil, CodeSSHVia, "AllowTcpForwarding"},
		{fail(ssh.ConnectionFailed, "Connection refused"), CodeSSHRefused, "被拒绝"},
		{fail(ssh.ConnectionFailed, "Name or service not known"), CodeSSHDNS, "解析不了主机名 nat.example.com"},
		{fail(ssh.ConnectionFailed, "Temporary failure in name resolution"), CodeSSHDNS, "解析不了"},
		{fail(ssh.ConnectionFailed, "Connection timed out"), CodeSSHTimeout, "连不上 nat.example.com:17007"},
	} {
		h := newSSHHost(t, c.forward)
		if e := dial(h.jump("东京")); e.Code != c.code || !strings.Contains(e.Msg, c.want) || !strings.Contains(e.Msg, "「东京」") {
			t.Fatalf("got %s %q, want %s %q", e.Code, e.Msg, c.code, c.want)
		}
		waitClosed(t, h)
	}

	// the server in between itself: one code, whatever is wrong with it
	h := newSSHHost(t, nil)
	j := h.jump("东京")
	j.Credentials.Password = "old"
	if e := dial(j); e.Code != CodeSSHVia || !strings.Contains(e.Msg, "登录不了「东京」") {
		t.Fatalf("login: %s %q", e.Code, e.Msg)
	}
	j = h.jump("东京")
	j.Fingerprint = testFP
	if e := dial(j); e.Code != CodeSSHVia || e.Got != "" || !strings.Contains(e.Msg, "主机指纹变了") {
		t.Fatalf("host key: %s %q", e.Code, e.Msg)
	}
	j = h.jump("东京")
	j.Fingerprint = ""
	if e := dial(j); e.Code != CodeSSHVia {
		t.Fatalf("untrusted: %s %q", e.Code, e.Msg)
	}
	if len(h.asked) != 0 {
		t.Fatalf("forwarded anyway: %v", h.asked)
	}
	waitClosed(t, h)
}

// Canceling ends a login that hangs behind the other server.
func TestDialViaCancel(t *testing.T) {
	silent, far := net.Pipe() // accepts, never sends an SSH banner
	defer far.Close()
	go func() { _, _ = io.Copy(io.Discard, far) }()
	h := newSSHHost(t, func(string) (net.Conn, *ssh.OpenChannelError) { return silent, nil })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	_, _, err := NewSSHDialer().Dial(ctx, Target{Host: "x.example", Port: 22, User: "root", AuthType: model.RelayAuthPassword, Via: h.jump("东京")}, Credentials{Password: "pw"}, "")
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeCanceled || time.Since(start) > 3*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
	waitClosed(t, h)
}
