package relay

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
)

// The SSH executor opens TCP connections from the server (direct-tcpip)
// and maps the server's refusals.
func TestForwarderDialTCP(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hi"))
			c.Close()
		}
	}()
	h := newSSHHost(t, func(addr string) (net.Conn, *ssh.OpenChannelError) {
		switch addr {
		case "refused.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection refused"}
		case "noroute.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "No route to host"}
		case "nonet.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Network is unreachable"}
		case "slow.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection timed out"}
		case "nxdomain.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Name or service not known"}
		case "odd.example:1":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "something else"}
		case "hang.example:1":
			time.Sleep(2 * time.Second)
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection refused"}
		}
		c, err := net.Dial("tcp", target.Addr().String())
		if err != nil {
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: err.Error()}
		}
		return c, nil
	})
	ex, _, err := NewSSHDialer().(PlainDialer).DialPlain(context.Background(), h.target(), Credentials{Password: "pw"}, h.fp)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	f, ok := ex.(Forwarder)
	if !ok {
		t.Fatal("not a Forwarder")
	}
	ctx := context.Background()
	if d, err := f.RoundTrip(ctx); err != nil || d <= 0 {
		t.Fatalf("round trip %v %v", d, err)
	}
	c, err := f.DialTCP(ctx, "exit.example:443")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := c.Read(buf); err != nil || string(buf) != "hi" {
		t.Fatalf("read %q %v", buf, err)
	}
	c.Close()
	h.mu.Lock()
	if h.asked[0] != "exit.example:443" {
		t.Fatalf("asked %v", h.asked)
	}
	h.mu.Unlock()

	check := func(addr string, ok func(error) bool) {
		t.Helper()
		if _, err := f.DialTCP(ctx, addr); !ok(err) {
			t.Errorf("%s: %v", addr, err)
		}
	}
	check("refused.example:1", func(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) })
	check("noroute.example:1", func(err error) bool { return errors.Is(err, syscall.EHOSTUNREACH) })
	check("nonet.example:1", func(err error) bool { return errors.Is(err, syscall.ENETUNREACH) })
	check("slow.example:1", func(err error) bool { return errors.Is(err, os.ErrDeadlineExceeded) })
	check("nxdomain.example:1", func(err error) bool { var de *net.DNSError; return errors.As(err, &de) })
	check("odd.example:1", func(err error) bool {
		var oe *ssh.OpenChannelError
		return errors.As(err, &oe) && !errors.Is(err, ErrForwardProhibited)
	})
	// ctx ending: ctx.Err(), promptly
	tctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	start := time.Now()
	_, err = f.DialTCP(tctx, "hang.example:1")
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("hang: %v after %v", err, time.Since(start))
	}

	// AllowTcpForwarding no
	h2 := newSSHHost(t, nil)
	ex2, _, err := NewSSHDialer().(PlainDialer).DialPlain(ctx, h2.target(), Credentials{Password: "pw"}, h2.fp)
	if err != nil {
		t.Fatal(err)
	}
	defer ex2.Close()
	if _, err := ex2.(Forwarder).DialTCP(ctx, "exit.example:443"); !errors.Is(err, ErrForwardProhibited) {
		t.Fatalf("prohibited: %v", err)
	}
	// a closed connection fails at once, as ErrForwardClosed
	ex2.Close()
	if _, err := ex2.(Forwarder).RoundTrip(ctx); !errors.Is(err, ErrForwardClosed) {
		t.Fatalf("round trip on a closed connection: %v", err)
	}
	if _, err := ex2.(Forwarder).DialTCP(ctx, "exit.example:443"); !errors.Is(err, ErrForwardClosed) {
		t.Fatalf("dial on a closed connection: %v", err)
	}
}

// Opens the caller gave up on still count until the server answers them:
// at ForwardMaxPending nothing more is sent (an exit that never answers
// must not pile up opens on the relay).
func TestForwarderPendingCap(t *testing.T) {
	release := make(chan struct{})
	h := newSSHHost(t, func(addr string) (net.Conn, *ssh.OpenChannelError) {
		if addr == "dead.example:1" {
			<-release
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection timed out"}
		}
		return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection refused"}
	})
	ctx := context.Background()
	ex, _, err := NewSSHDialer().(PlainDialer).DialPlain(ctx, h.target(), Credentials{Password: "pw"}, h.fp)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	f := ex.(Forwarder)
	for range ForwardMaxPending {
		tctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		_, err := f.DialTCP(tctx, "dead.example:1")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dead: %v", err)
		}
	}
	waitAsked := func(n int) {
		t.Helper()
		end := time.Now().Add(2 * time.Second)
		for {
			h.mu.Lock()
			got := len(h.asked)
			h.mu.Unlock()
			if got == n {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("asked %d, want %d", got, n)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitAsked(ForwardMaxPending)
	if _, err := f.DialTCP(ctx, "live.example:1"); !errors.Is(err, ErrForwardBusy) {
		t.Fatalf("at the cap: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	waitAsked(ForwardMaxPending) // nothing was sent
	// the server answers the pending opens: room again
	close(release)
	end := time.Now().Add(2 * time.Second)
	for {
		_, err := f.DialTCP(ctx, "live.example:1")
		if errors.Is(err, syscall.ECONNREFUSED) {
			break
		}
		if !errors.Is(err, ErrForwardBusy) || time.Now().After(end) {
			t.Fatalf("after release: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The status session lends its connection while it is up.
func TestStreamServerStatusConn(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	fakeProc(t, dir, "cpu  1 0 1 8 0 0 0 0 0 0")
	h := shHost(t, dir, make(chan error, 4), false)
	host, p, _ := net.SplitHostPort(h.addr)
	port, _ := strconv.Atoi(p)
	r := model.Relay{ID: 1, Name: "x", Host: host, SSHPort: port, SSHUser: "root", AuthType: model.RelayAuthPassword, HostKeyFingerprint: h.fp}
	ctx, cancel := context.WithCancel(context.Background())
	conns := make(chan Forwarder, 4)
	samples := make(chan StatusSample, 8)
	res := make(chan error, 1)
	go func() {
		res <- StreamServerStatusConn(ctx, NewSSHDialer(), r, Credentials{Password: "pw"}, func(f Forwarder) { conns <- f }, func(s StatusSample) {
			select {
			case samples <- s:
			default:
			}
		})
	}()
	select {
	case f := <-conns:
		if f == nil {
			t.Fatal("nil connection first")
		}
		if _, err := f.RoundTrip(ctx); err != nil {
			t.Fatalf("round trip on the lent connection: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no connection lent")
	}
	select {
	case <-samples:
	case <-time.After(10 * time.Second):
		t.Fatal("no sample")
	}
	cancel()
	select {
	case <-res:
	case <-time.After(5 * time.Second):
		t.Fatal("did not return")
	}
	if f := <-conns; f != nil {
		t.Fatal("not taken back")
	}
	waitClosed(t, h)
}
