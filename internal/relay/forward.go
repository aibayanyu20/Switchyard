package relay

// v0.31.2 经中转测延迟: an exit whose nodes go through a relay is often not
// reachable from home at all, so the latency strip measures it the way the
// traffic goes: from home over the SSH connection the panel already keeps to
// the relay (实时状态), the relay opens a TCP connection to the exit
// (direct-tcpip, like `ssh -W`). Nothing runs on the relay and no new login
// is made.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

// Forwarder is a live SSH connection that can open TCP connections from the
// server side and time a round trip to the server. The real SSH executor
// implements it.
type Forwarder interface {
	// DialTCP opens a TCP connection from the server to addr (host:port; a
	// host name is resolved by the server). The returned error is
	// ErrForwardProhibited when the server's sshd does not allow it
	// (AllowTcpForwarding no), ErrForwardBusy when too many earlier opens
	// are still unanswered (nothing was sent), ErrForwardClosed when the
	// SSH connection is closed; when the server's own connect failed it
	// wraps syscall.ECONNREFUSED (nothing listens), ECONNRESET,
	// EHOSTUNREACH / ENETUNREACH, a *net.DNSError (the server could not
	// resolve the name) or os.ErrDeadlineExceeded (its connect timed out).
	// ctx ending returns ctx.Err(); the open itself stays pending on the
	// server until its connect ends (and still counts towards
	// ErrForwardBusy), a late connection is closed at once.
	DialTCP(ctx context.Context, addr string) (net.Conn, error)
	// RoundTrip times one keepalive@openssh.com global request (any reply,
	// success or failure, counts): home → server and back over the same
	// connection. ErrForwardClosed when the connection is closed.
	RoundTrip(ctx context.Context) (time.Duration, error)
}

// ErrForwardProhibited: the server refused to open a TCP connection for us
// (sshd_config AllowTcpForwarding no / DisableForwarding yes).
var ErrForwardProhibited = errors.New("TCP forwarding is not allowed by the server's sshd")

// ErrForwardBusy: ForwardMaxPending opens through this connection are still
// waiting for the server's connect (an exit that never answers keeps one
// pending for minutes: sshd waits for the kernel's SYN retries).
var ErrForwardBusy = errors.New("too many TCP opens through this server are still pending")

// ErrForwardClosed: the SSH connection is closed (the session ended).
var ErrForwardClosed = errors.New("the SSH connection is closed")

// ForwardMaxPending caps the unanswered direct-tcpip opens of one connection.
const ForwardMaxPending = 12

// DialTCP implements Forwarder.
func (e *sshExecutor) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-e.done:
		return nil, ErrForwardClosed
	default:
	}
	if e.opens.Add(1) > ForwardMaxPending {
		e.opens.Add(-1)
		return nil, ErrForwardBusy
	}
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res) // unbuffered: a send means the caller took it
	go func() {
		c, err := e.client.Dial("tcp", addr)
		e.opens.Add(-1) // the server answered (or the connection closed)
		select {
		case ch <- res{c, err}:
		case <-ctx.Done():
			if c != nil {
				c.Close()
			}
		}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, mapForwardErr(r.err)
		}
		return r.c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// RoundTrip implements Forwarder. A reply that never comes leaves the
// request waiting until the connection closes (the status session closes a
// silent connection by itself); meanwhile x/crypto serialises further
// requests behind it, so callers should not send another after a timeout.
func (e *sshExecutor) RoundTrip(ctx context.Context) (time.Duration, error) {
	type res struct {
		d   time.Duration
		err error
	}
	ch := make(chan res, 1)
	start := time.Now()
	go func() {
		_, _, err := e.client.SendRequest("keepalive@openssh.com", true, nil)
		ch <- res{time.Since(start), err}
	}()
	select {
	case r := <-ch:
		if r.err != nil && connClosed(r.err) {
			return r.d, ErrForwardClosed
		}
		return r.d, r.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// connClosed: err is what x/crypto returns on a closed connection.
func connClosed(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

// mapForwardErr turns the server's channel-open failure into the errors
// documented on Forwarder.DialTCP. OpenSSH sends strerror() of its connect
// (「Connection refused」, 「No route to host」…) or the resolver's text.
func mapForwardErr(err error) error {
	var oe *ssh.OpenChannelError
	if !errors.As(err, &oe) {
		if connClosed(err) {
			return ErrForwardClosed
		}
		return err
	}
	if oe.Reason == ssh.Prohibited {
		return fmt.Errorf("%w (%s)", ErrForwardProhibited, oe.Message)
	}
	low := strings.ToLower(oe.Message)
	has := func(subs ...string) bool {
		return slices.ContainsFunc(subs, func(s string) bool { return strings.Contains(low, s) })
	}
	sys := func(errno syscall.Errno) error {
		return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}
	}
	switch {
	case has("refused"):
		return sys(syscall.ECONNREFUSED)
	case has("reset"):
		return sys(syscall.ECONNRESET)
	case has("network is unreachable"):
		return sys(syscall.ENETUNREACH)
	case has("no route", "unreachable"):
		return sys(syscall.EHOSTUNREACH)
	case has("timed out", "timeout"):
		return fmt.Errorf("%s: %w", oe.Message, os.ErrDeadlineExceeded)
	case has("not known", "name resolution", "no address", "unknown host", "no such host", "name does not resolve", "non-recoverable", "nodename"):
		return &net.DNSError{Err: oe.Message, IsNotFound: true}
	}
	return err
}
