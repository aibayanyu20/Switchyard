package relay

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
)

const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 20 * time.Second
	viaDialTimeout   = 15 * time.Second
	keepaliveEvery   = 15 * time.Second
	privCheckTimeout = 30 * time.Second
)

// Privilege values.
const (
	PrivRoot         = "root"
	PrivSudoNoPasswd = "sudo-nopasswd"
	PrivSudoPassword = "sudo-password"
)

type sshDialer struct{}

// NewSSHDialer returns the real SSH dialer (golang.org/x/crypto/ssh).
func NewSSHDialer() Dialer { return sshDialer{} }

// ParseSigner parses c.PrivateKey (with c.Passphrase when encrypted) into
// an ssh.Signer, mapping failures to key_invalid / key_encrypted /
// key_passphrase.
func ParseSigner(c Credentials) (ssh.Signer, error) {
	pem := []byte(strings.TrimSpace(c.PrivateKey) + "\n")
	signer, err := ssh.ParsePrivateKey(pem)
	var pm *ssh.PassphraseMissingError
	if errors.As(err, &pm) {
		if c.Passphrase == "" {
			return nil, newErr(CodeKeyEncrypted, "私钥已加密，需要提供私钥密码")
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(c.Passphrase))
		if err != nil {
			if errors.Is(err, x509.IncorrectPasswordError) || strings.Contains(err.Error(), "decryption password incorrect") {
				return nil, newErr(CodeKeyPassphrase, "私钥密码不正确")
			}
			return nil, newErr(CodeKeyInvalid, "私钥格式无法识别（支持 OpenSSH / PEM 格式）")
		}
		return signer, nil
	}
	if err != nil {
		return nil, newErr(CodeKeyInvalid, "私钥格式无法识别（支持 OpenSSH / PEM 格式）")
	}
	return signer, nil
}

func hostPort(t Target) string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

// mapDialErr maps a TCP dial error.
func mapDialErr(err error, t Target) *Error {
	hp := hostPort(t)
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		return newErr(CodeSSHDNS, "无法解析主机名 %s", t.Host)
	case errors.Is(err, syscall.ECONNREFUSED):
		return newErr(CodeSSHRefused, "连接被拒绝：%s 上没有 SSH 服务", hp)
	}
	return newErr(CodeSSHTimeout, "连接超时：无法连到 %s（检查地址、SSH 端口和服务器防火墙）", hp)
}

// dialTarget opens the TCP connection to t, through t.Via when set.
func dialTarget(ctx context.Context, t Target) (net.Conn, error) {
	if t.Via == nil {
		d := net.Dialer{Timeout: dialTimeout}
		conn, err := d.DialContext(ctx, "tcp", hostPort(t))
		if err != nil {
			return nil, mapDialErr(err, t)
		}
		return conn, nil
	}
	tun, err := DialTunnel(ctx, t.Via.Target, t.Via.Credentials, t.Via.Fingerprint)
	if err != nil {
		return nil, viaErr(err, t.Via.Name)
	}
	dctx, cancel := context.WithTimeout(ctx, viaDialTimeout)
	defer cancel()
	conn, err := tun.DialContext(dctx, "tcp", hostPort(t))
	if err != nil {
		tun.Close()
		return nil, mapViaDialErr(err, t)
	}
	return &viaConn{Conn: conn, tun: tun}, nil
}

// viaConn closes the tunnel it runs through with it.
type viaConn struct {
	net.Conn
	tun *Tunnel
}

func (c *viaConn) Close() error {
	err := c.Conn.Close()
	c.tun.Close()
	return err
}

// viaErr is a failed login to the server in between. It has its own code:
// the others are about the login (or host key) of the server asked for.
func viaErr(err error, name string) *Error {
	var e *Error
	if !errors.As(err, &e) {
		return newErr(CodeSSHVia, "登录不了「%s」：%s", name, truncate(err.Error(), 200))
	}
	switch e.Code {
	case CodeCanceled:
		return e
	case CodeHostKeyMismatch:
		return newErr(CodeSSHVia, "登录不了「%s」：它的主机指纹变了，请先到它的「编辑」里重新信任", name)
	}
	return newErr(CodeSSHVia, "登录不了「%s」：%s", name, e.Msg)
}

// mapViaDialErr maps a TCP dial the server in between made. OpenSSH sends
// the resolver's or the system's error text.
func mapViaDialErr(err error, t Target) *Error {
	name, hp := t.Via.Name, hostPort(t)
	var oe *ssh.OpenChannelError
	if errors.As(err, &oe) {
		low := strings.ToLower(oe.Message)
		has := func(subs ...string) bool {
			return slices.ContainsFunc(subs, func(s string) bool { return strings.Contains(low, s) })
		}
		switch {
		case oe.Reason == ssh.Prohibited:
			return newErr(CodeSSHVia, "「%s」不允许经由它连接别的服务器：请在它的 /etc/ssh/sshd_config 里把 AllowTcpForwarding 设为 yes，再重启 SSH 服务", name)
		case has("refused"):
			return newErr(CodeSSHRefused, "「%s」连接 %s 被拒绝：那里没有 SSH 服务", name, hp)
		case has("not known", "name resolution", "no address", "unknown host", "no such host", "name does not resolve", "non-recoverable"):
			return newErr(CodeSSHDNS, "「%s」也解析不了主机名 %s", name, t.Host)
		}
	}
	return newErr(CodeSSHTimeout, "「%s」连不上 %s（检查地址、SSH 端口和服务器防火墙）", name, hp)
}

func mismatchErr(got, want string) *Error {
	e := newErr(CodeHostKeyMismatch, "主机指纹不匹配：服务器返回 %s，之前信任的是 %s。如果服务器重装过系统，请点「重新信任」；否则可能存在中间人攻击，请勿继续", got, want)
	e.Got, e.Want = got, want
	return e
}

func (sshDialer) Dial(ctx context.Context, t Target, c Credentials, wantFP string) (Executor, string, error) {
	cl, seen, err := sshConnect(ctx, t, c, wantFP)
	if err != nil {
		return nil, seen, err
	}
	ex := newSSHExecutor(cl)

	sudoPW := c.SudoPassword
	if sudoPW == "" && t.AuthType != model.RelayAuthKey {
		sudoPW = c.Password
	}
	if err := ex.detectPrivilege(ctx, t.User, sudoPW); err != nil {
		ex.Close()
		return nil, seen, err
	}
	return ex, seen, nil
}

// DialPlain implements PlainDialer: the login only, with no privilege check
// (no id -u / sudo round trips, nothing in the auth log beyond the login).
func (sshDialer) DialPlain(ctx context.Context, t Target, c Credentials, wantFP string) (Executor, string, error) {
	cl, seen, err := sshConnect(ctx, t, c, wantFP)
	if err != nil {
		return nil, seen, err
	}
	return newSSHExecutor(cl), seen, nil
}

func newSSHExecutor(cl *ssh.Client) *sshExecutor {
	ex := &sshExecutor{client: cl, done: make(chan struct{})}
	go ex.keepalive()
	return ex
}

// Tunnel is an SSH connection used only to open TCP connections from the
// server (下载订阅经由服务器): no commands run, no privilege check.
type Tunnel struct {
	client *ssh.Client
}

// DialContext opens network/addr from the server side; a host name in addr
// is resolved by the server. It has the net.Dialer.DialContext signature so
// it can serve as an http.Transport.DialContext.
func (t *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return t.client.DialContext(ctx, network, addr)
}

// Close closes the SSH connection (and every connection opened through it).
func (t *Tunnel) Close() error { return t.client.Close() }

// DialTunnel logs in to t like Dialer.Dial and returns a Tunnel. wantFP
// must be the trusted host key ("" is refused: a tunnel never trusts on
// first use).
func DialTunnel(ctx context.Context, t Target, c Credentials, wantFP string) (*Tunnel, error) {
	if wantFP == "" {
		return nil, newErr(CodeInternal, "还没有确认这台服务器的主机指纹，请先在「我的服务器」里完成连接检查")
	}
	cl, _, err := sshConnect(ctx, t, c, wantFP)
	if err != nil {
		return nil, err
	}
	return &Tunnel{client: cl}, nil
}

// sshConnect dials t, verifies the host key against wantFP ("" = TOFU) and
// logs in. It returns the seen fingerprint even on failure when known.
func sshConnect(ctx context.Context, t Target, c Credentials, wantFP string) (*ssh.Client, string, error) {
	var auths []ssh.AuthMethod
	switch t.AuthType {
	case model.RelayAuthKey:
		signer, err := ParseSigner(c)
		if err != nil {
			return nil, "", err
		}
		auths = append(auths, ssh.PublicKeys(signer))
	default:
		pw := c.Password
		auths = append(auths, ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				a := make([]string, len(qs))
				for i := range qs {
					a[i] = pw
				}
				return a, nil
			}))
	}
	var seen string
	mismatch := false
	cfg := &ssh.ClientConfig{
		User: t.User, Auth: auths, Timeout: dialTimeout,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(k)
			if wantFP != "" && seen != wantFP {
				mismatch = true
				return errors.New("host key mismatch")
			}
			return nil
		},
	}
	addr := hostPort(t)
	conn, err := dialTarget(ctx, t)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", newErr(CodeCanceled, "已取消")
		}
		return nil, "", err
	}
	// Not a conn deadline: a connection through another server has none.
	hctx, hcancel := context.WithTimeout(ctx, handshakeTimeout)
	stop := context.AfterFunc(hctx, func() { conn.Close() })
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if !stop() && err == nil {
		err = hctx.Err()
	}
	timedOut := errors.Is(hctx.Err(), context.DeadlineExceeded)
	hcancel()
	if err != nil {
		conn.Close()
		switch {
		case mismatch:
			return nil, seen, mismatchErr(seen, wantFP)
		case ctx.Err() != nil:
			return nil, seen, newErr(CodeCanceled, "已取消")
		case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "no supported methods remain"):
			return nil, seen, newErr(CodeSSHAuth, "登录失败：用户名或密码/私钥不正确")
		case timedOut, isTimeout(err):
			return nil, seen, newErr(CodeSSHTimeout, "连接超时：无法连到 %s（检查地址、SSH 端口和服务器防火墙）", addr)
		}
		return nil, seen, newErr(CodeSSHTimeout, "SSH 握手失败：%s（检查地址和 SSH 端口）", truncate(err.Error(), 200))
	}
	return ssh.NewClient(cc, chans, reqs), seen, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout() || errors.Is(err, os.ErrDeadlineExceeded)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

type sshExecutor struct {
	client *ssh.Client
	priv   string
	sudoPW string
	done   chan struct{}
	once   sync.Once

	// opens: direct-tcpip opens (DialTCP) the server has not answered yet,
	// including ones whose caller gave up (forward.go).
	opens atomic.Int32
}

func (e *sshExecutor) keepalive() {
	tk := time.NewTicker(keepaliveEvery)
	defer tk.Stop()
	for {
		select {
		case <-e.done:
			return
		case <-tk.C:
			if _, _, err := e.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				e.client.Close()
				return
			}
		}
	}
}

func (e *sshExecutor) Privilege() string { return e.priv }

func (e *sshExecutor) Close() error {
	e.once.Do(func() { close(e.done) })
	return e.client.Close()
}

// detectPrivilege: `id -u`, then `sudo -n true`, then (with a password)
// a sudo -S round trip that verifies it.
func (e *sshExecutor) detectPrivilege(ctx context.Context, user, sudoPW string) error {
	ctx, cancel := context.WithTimeout(ctx, privCheckTimeout)
	defer cancel()
	out, _, code, err := e.runRaw(ctx, "id -u", nil)
	if err != nil {
		return transportErr(ctx, err)
	}
	if code == 0 && strings.TrimSpace(out) == "0" {
		e.priv = PrivRoot
		return nil
	}
	if _, _, code, err := e.runRaw(ctx, "sudo -n true", nil); err != nil {
		return transportErr(ctx, err)
	} else if code == 0 {
		e.priv = PrivSudoNoPasswd
		return nil
	}
	if _, _, code, _ := e.runRaw(ctx, "command -v sudo", nil); code != 0 {
		return newErr(CodeNoRoot, "账号 %s 没有 root 权限，也不能使用 sudo", user)
	}
	if sudoPW == "" {
		return newErr(CodeSudoPassword, "sudo 需要密码：请填写 sudo 密码")
	}
	e.priv, e.sudoPW = PrivSudoPassword, sudoPW
	out, stderr, code, err := e.Run(ctx, "id -u", nil, true)
	if err != nil {
		return transportErr(ctx, err)
	}
	if code == 0 && strings.TrimSpace(out) == "0" {
		return nil
	}
	return sudoErr(stderr, user)
}

// sudoErr maps a failed sudo -S run.
func sudoErr(stderr, user string) *Error {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "must have a tty"):
		return newErr(CodeRequireTTY, "服务器 sudo 配置了 requiretty，无法自动部署。请改用 root 账号登录，或在 /etc/sudoers 中去掉 Defaults requiretty")
	case strings.Contains(low, "incorrect password"), strings.Contains(low, "sorry, try again"):
		return newErr(CodeSudoWrong, "sudo 密码不正确")
	}
	return newErr(CodeNoRoot, "账号 %s 没有 root 权限，也不能使用 sudo", user)
}

func transportErr(ctx context.Context, err error) *Error {
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return newErr(CodeCanceled, "已取消")
		}
		return newErr(CodeSSHTimeout, "命令执行超时")
	}
	return newErr(CodeSSHTimeout, "SSH 连接中断：%s", truncate(err.Error(), 200))
}

// wrapSudo returns the remote command line and stdin for cmd under the
// given privilege. For sudo-password the password line is prepended to
// stdin and -k forces sudo to always consume it, so it never reaches the
// command's own stdin.
func wrapSudo(cmd, priv, sudoPW string, stdin io.Reader, asRoot bool) (string, io.Reader) {
	full := "sh -c " + shq(cmd)
	if !asRoot || priv == PrivRoot || priv == "" {
		return full, stdin
	}
	if priv == PrivSudoNoPasswd {
		return "sudo -n " + full, stdin
	}
	pw := strings.NewReader(sudoPW + "\n")
	if stdin != nil {
		return "sudo -k -S -p '' " + full, io.MultiReader(pw, stdin)
	}
	return "sudo -k -S -p '' " + full, pw
}

func (e *sshExecutor) Run(ctx context.Context, cmd string, stdin io.Reader, asRoot bool) (string, string, int, error) {
	full, in := wrapSudo(cmd, e.priv, e.sudoPW, stdin, asRoot)
	return e.runLine(ctx, full, in)
}

// runRaw runs a plain command line (no sh -c wrapping).
func (e *sshExecutor) runRaw(ctx context.Context, line string, stdin io.Reader) (string, string, int, error) {
	return e.runLine(ctx, line, stdin)
}

func (e *sshExecutor) runLine(ctx context.Context, line string, stdin io.Reader) (string, string, int, error) {
	sess, err := e.client.NewSession()
	if err != nil {
		return "", "", -1, err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errb
	if stdin != nil {
		sess.Stdin = stdin
	}
	done := make(chan error, 1)
	go func() { done <- sess.Run(line) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		sess.Close()
		return out.String(), errb.String(), -1, ctx.Err()
	}
	if err != nil {
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return out.String(), errb.String(), ee.ExitStatus(), nil
		}
		var em *ssh.ExitMissingError
		if errors.As(err, &em) {
			return out.String(), errb.String(), -1, err
		}
		return out.String(), errb.String(), -1, err
	}
	return out.String(), errb.String(), 0, nil
}
