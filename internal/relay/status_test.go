package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
)

func TestParseStatusLine(t *testing.T) {
	s, ok := ParseStatusLine("cpu=12.5 mt=33101234176 ma=25156608000 dt=105088483328 du=7944916992 rx=123 tx=456 up=527571 l1=0.08 l5=0.04 l15=0.01")
	if !ok {
		t.Fatal("not parsed")
	}
	want := StatusSample{CPU: 12.5, MemTotal: 33101234176, MemAvail: 25156608000, DiskTotal: 105088483328, DiskUsed: 7944916992, RX: 123, TX: 456, Uptime: 527571, Load1: 0.08, Load5: 0.04, Load15: 0.01}
	if s != want {
		t.Fatalf("got %+v", s)
	}
	// the system, once known
	if s, _ = ParseStatusLine("cpu=1 os=debian ar=aarch64"); s.OS != "debian" || s.Arch != "arm64" {
		t.Fatalf("os/arch: %+v", s)
	}
	if _, ok = ParseStatusLine("os=debian ar=x86_64"); ok {
		t.Fatal("no status in it")
	}
	// missing pieces (no df) still parse; garbage is ignored
	s, ok = ParseStatusLine("cpu=0 mt=100 ma=200 junk dt= rx=-5 zz=1")
	if !ok || s.MemAvail != 100 || s.DiskTotal != 0 || s.RX != 0 {
		t.Fatalf("partial: %+v %v", s, ok)
	}
	if s, _ := ParseStatusLine("cpu=250"); s.CPU != 100 {
		t.Fatalf("cpu cap: %v", s.CPU)
	}
	for _, l := range []string{"", "hello", "err=notlinux", "a=b c=d"} {
		if _, ok := ParseStatusLine(l); ok {
			t.Fatalf("%q parsed", l)
		}
	}
}

// fakeProc writes a /proc lookalike with the given cpu line.
func fakeProc(t *testing.T, dir, cpu string) {
	t.Helper()
	files := map[string]string{
		"stat": cpu + "\ncpu0 1 2 3 4 5 6 7 8 0 0\nintr 1 2 3\n",
		"meminfo": "MemTotal:       32325424 kB\nMemFree:          958912 kB\nMemAvailable:   24567008 kB\n" +
			"Buffers:          123456 kB\nCached:         20000000 kB\n",
		"uptime":  "527571.42 4000000.10\n",
		"loadavg": "0.08 0.12 0.10 1/345 12345\n",
		"net/dev": "Inter-|   Receive                                                |  Transmit\n" +
			" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n" +
			"    lo: 9999999     100    0    0    0     0          0         0  9999999     100    0    0    0     0       0          0\n" +
			"  eth0: 1000000    2000    0    0    0     0          0         0   500000    1500    0    0    0     0       0          0\n" +
			"  ens5:3000 20 0 0 0 0 0 0 7000 15 0 0 0 0 0 0\n" +
			"docker0: 777777 1 0 0 0 0 0 0 777777 1 0 0 0 0 0 0\n" +
			"veth12ab: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\n" +
			"sy-tun: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestStatusScriptRuns runs the script under the local sh against a fake
// /proc: the parsed line, the CPU over the interval, the interfaces left
// out, and that it exits when its stdin closes.
func TestStatusScriptRuns(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk")
	}
	dir := t.TempDir()
	fakeProc(t, dir, "cpu  100 0 100 700 100 0 0 0 0 0") // total 1000, idle 800
	cmd := exec.Command(sh, "-c", StatusScript)
	cmd.Env = append(os.Environ(), "SY_PROC="+dir, "SY_EVERY=1")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	// after the first sample: 1000 more jiffies, 350 of them idle → 65 % busy
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "stat"), []byte("cpu  500 0 350 1000 150 0 0 0 0 0\n"), 0o644)
	}()
	lines := make(chan string, 8)
	go func() {
		buf := make([]byte, 4096)
		var acc string
		for {
			n, err := stdout.Read(buf)
			acc += string(buf[:n])
			for {
				i := strings.IndexByte(acc, '\n')
				if i < 0 {
					break
				}
				lines <- acc[:i]
				acc = acc[i+1:]
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	var l string
	select {
	case l = <-lines:
	case <-time.After(10 * time.Second):
		t.Fatal("no line")
	}
	s, ok := ParseStatusLine(l)
	if !ok {
		t.Fatalf("line %q", l)
	}
	if s.CPU != 65 || s.MemTotal != 32325424*1024 || s.MemAvail != 24567008*1024 ||
		s.RX != 1003000 || s.TX != 507000 || s.Uptime != 527571 || s.Load1 != 0.08 ||
		s.Load5 != 0.12 || s.Load15 != 0.10 || !strings.Contains(l, " l5=0.12 l15=0.10 ") {
		t.Fatalf("sample %+v from %q", s, l)
	}
	if s.DiskTotal <= 0 || s.DiskUsed <= 0 {
		t.Fatalf("disk %+v from %q", s, l)
	}
	// closing stdin ends it
	stdin.Close()
	done := make(chan error, 1)
	go func() {
		for range lines {
		}
		done <- cmd.Wait()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("script still running after stdin closed")
	}
}

func TestStatusScriptMemFallbackAndNotLinux(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	// not Linux
	out, err := exec.Command(sh, "-c", "SY_PROC=/nonexistent; export SY_PROC; "+StatusScript).Output()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 || strings.TrimSpace(string(out)) != "err=notlinux" {
		t.Fatalf("notlinux: %q %v", out, err)
	}
	// old kernels: no MemAvailable → MemFree+Buffers+Cached
	dir := t.TempDir()
	fakeProc(t, dir, "cpu  1 0 1 8 0 0 0 0 0 0")
	_ = os.WriteFile(filepath.Join(dir, "meminfo"), []byte("MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 20 kB\nCached: 300 kB\n"), 0o644)
	cmd := exec.Command(sh, "-c", StatusScript)
	cmd.Env = append(os.Environ(), "SY_PROC="+dir, "SY_EVERY=1")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	buf := make([]byte, 4096)
	got := ""
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(got, "\n") && time.Now().Before(deadline) {
		n, err := stdout.Read(buf)
		got += string(buf[:n])
		if err == io.EOF {
			break
		}
	}
	s, ok := ParseStatusLine(strings.SplitN(got, "\n", 2)[0])
	if !ok || s.MemTotal != 1000*1024 || s.MemAvail != 420*1024 || s.CPU != 0 {
		t.Fatalf("fallback %+v from %q", s, got)
	}
}

type streamExec struct {
	fakeExec
	lines []string
	err   error
}

func (f *streamExec) Stream(ctx context.Context, cmd string, onLine func(string)) error {
	if cmd != StatusScript {
		return errors.New("wrong cmd")
	}
	for _, l := range f.lines {
		onLine(l)
	}
	if f.err != nil {
		return f.err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestStreamStatus(t *testing.T) {
	// not a Streamer
	if err := StreamStatus(context.Background(), &fakeExec{}, func(StatusSample) {}); err == nil {
		t.Fatal("plain executor accepted")
	}
	ex := &streamExec{lines: []string{"cpu=1 mt=10 ma=5", "junk", "cpu=2 mt=10 ma=4"}, err: errors.New("EOF")}
	var got []StatusSample
	err := StreamStatus(context.Background(), ex, func(s StatusSample) { got = append(got, s) })
	var re *Error
	if !errors.As(err, &re) || re.Code != CodeSSHTimeout || len(got) != 2 || got[1].CPU != 2 {
		t.Fatalf("err %v samples %+v", err, got)
	}
	ex = &streamExec{lines: []string{"err=notlinux"}, err: errors.New("exit 3")}
	if err := StreamStatus(context.Background(), ex, func(StatusSample) {}); err != ErrStatusNotLinux {
		t.Fatalf("notlinux: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ex = &streamExec{}
	if err := StreamStatus(ctx, ex, func(StatusSample) {}); !errors.As(err, &re) || re.Code != CodeCanceled {
		t.Fatalf("canceled: %v", err)
	}
}

// shHost is a real SSH server that runs commands with the local sh (id -u
// answers 0) against a fake /proc, wiring the channel to stdin / stdout.
// Commands are recorded in h.asked. hang: accept the command and never
// answer (a dead connection).
func shHost(t *testing.T, proc string, exited chan<- error, hang bool) *sshHost {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(key)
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
	h := &sshHost{addr: l.Addr().String(), fp: ssh.FingerprintSHA256(signer.PublicKey())}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			h.open.Add(1)
			go func() {
				defer h.open.Add(-1)
				defer c.Close()
				conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range rs {
							if r.Type != "exec" {
								_ = r.Reply(false, nil)
								continue
							}
							var p struct{ Command string }
							_ = ssh.Unmarshal(r.Payload, &p)
							_ = r.Reply(true, nil)
							h.mu.Lock()
							h.asked = append(h.asked, p.Command)
							h.mu.Unlock()
							status := make([]byte, 4)
							if hang {
								_ = conn.Wait()
								ch.Close()
								continue
							}
							if p.Command == "id -u" {
								_, _ = io.WriteString(ch, "0\n")
							} else {
								cmd := exec.Command("sh", "-c", p.Command)
								cmd.Env = append(os.Environ(), "SY_PROC="+proc, "SY_EVERY=1")
								cmd.Stdin, cmd.Stdout = ch, ch
								cmd.WaitDelay = 3 * time.Second
								err := cmd.Run()
								exited <- err
								if err != nil {
									status[3] = 1
								}
							}
							_, _ = ch.SendRequest("exit-status", false, status)
							ch.Close()
						}
					}()
				}
			}()
		}
	}()
	return h
}

// The real executor streams the script over SSH, and ending ctx makes the
// remote script exit (its stdin closes).
func TestStreamServerStatusSSH(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	fakeProc(t, dir, "cpu  1 0 1 8 0 0 0 0 0 0")
	exited := make(chan error, 4)
	h := shHost(t, dir, exited, false)
	host, p, _ := net.SplitHostPort(h.addr)
	port, _ := strconv.Atoi(p)
	r := model.Relay{ID: 1, Name: "x", Host: host, SSHPort: port, SSHUser: "root", AuthType: model.RelayAuthPassword, HostKeyFingerprint: h.fp}
	ctx, cancel := context.WithCancel(context.Background())
	samples := make(chan StatusSample, 8)
	res := make(chan error, 1)
	go func() {
		res <- StreamServerStatus(ctx, NewSSHDialer(), r, Credentials{Password: "pw"}, func(s StatusSample) { samples <- s })
	}()
	for i := 0; i < 2; i++ {
		select {
		case s := <-samples:
			if s.MemTotal != 32325424*1024 || s.RX != 1003000 {
				t.Fatalf("sample %+v", s)
			}
		case err := <-res:
			t.Fatalf("ended: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("no sample")
		}
	}
	cancel()
	select {
	case err := <-res:
		var e *Error
		if !errors.As(err, &e) || e.Code != CodeCanceled {
			t.Fatalf("result %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StreamServerStatus did not return")
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("remote script still running")
	}
	waitClosed(t, h)
	// login only: none of the privilege checks of Dial ran
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.asked) != 1 || !strings.Contains(h.asked[0], "sh -c") {
		t.Fatalf("commands run: %q", h.asked)
	}
}

// A connection that goes silent is closed after statusStallTimeout, and
// ending ctx ends a read on such a connection too.
func TestStreamServerStatusStall(t *testing.T) {
	dir := t.TempDir()
	fakeProc(t, dir, "cpu  1 0 1 8 0 0 0 0 0 0")
	h := shHost(t, dir, make(chan error, 4), true)
	host, p, _ := net.SplitHostPort(h.addr)
	port, _ := strconv.Atoi(p)
	r := model.Relay{ID: 1, Name: "x", Host: host, SSHPort: port, SSHUser: "root", AuthType: model.RelayAuthPassword, HostKeyFingerprint: h.fp}
	old := statusStallTimeout
	statusStallTimeout = 300 * time.Millisecond
	defer func() { statusStallTimeout = old }()

	start := time.Now()
	err := StreamServerStatus(context.Background(), NewSSHDialer(), r, Credentials{Password: "pw"}, func(StatusSample) {})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeSSHTimeout || !strings.Contains(e.Msg, "没有收到数据") || time.Since(start) > 5*time.Second {
		t.Fatalf("stall: %v after %v", err, time.Since(start))
	}
	waitClosed(t, h)

	statusStallTimeout = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() {
		res <- StreamServerStatus(ctx, NewSSHDialer(), r, Credentials{Password: "pw"}, func(StatusSample) {})
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		h.mu.Lock()
		n := len(h.asked)
		h.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no second session")
		}
	}
	cancel()
	select {
	case err := <-res:
		if !errors.As(err, &e) || e.Code != CodeCanceled {
			t.Fatalf("canceled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not end the read")
	}
	waitClosed(t, h)
}

// plainDialer has both login paths; StreamServerStatus takes the plain one.
type plainDialer struct{ plain, full int }

func (d *plainDialer) Dial(context.Context, Target, Credentials, string) (Executor, string, error) {
	d.full++
	return nil, "", newErr(CodeSudoPassword, "sudo 需要密码")
}

func (d *plainDialer) DialPlain(context.Context, Target, Credentials, string) (Executor, string, error) {
	d.plain++
	return &streamExec{lines: []string{"cpu=1"}, err: errors.New("EOF")}, "", nil
}

func TestStreamServerStatusPlainDial(t *testing.T) {
	d := &plainDialer{}
	n := 0
	err := StreamServerStatus(context.Background(), d, model.Relay{HostKeyFingerprint: "SHA256:x"}, Credentials{}, func(StatusSample) { n++ })
	if d.plain != 1 || d.full != 0 || n != 1 || err == nil {
		t.Fatalf("plain %d full %d samples %d err %v", d.plain, d.full, n, err)
	}
}
