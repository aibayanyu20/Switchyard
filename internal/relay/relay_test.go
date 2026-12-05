package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

// ---------------------------------------------------------------------------
// fakes
// ---------------------------------------------------------------------------

type call struct {
	cmd    string
	stdin  string
	asRoot bool
}

type fakeExec struct {
	mu     sync.Mutex
	calls  []call
	priv   string
	handle func(cmd, stdin string) (string, string, int)
	block  chan struct{} // when set, Run on a "service" script blocks until ctx done
	closed bool
	err    func() error // the connection, after handle (nil = fine)
}

func (f *fakeExec) Privilege() string { return f.priv }

func (f *fakeExec) Run(ctx context.Context, cmd string, stdin io.Reader, asRoot bool) (string, string, int, error) {
	var in []byte
	if stdin != nil {
		in, _ = io.ReadAll(stdin)
	}
	f.mu.Lock()
	f.calls = append(f.calls, call{cmd, string(in), asRoot})
	f.mu.Unlock()
	if f.block != nil && strings.Contains(cmd, "switchyard-relay.service.new") {
		select {
		case <-ctx.Done():
			return "", "", -1, ctx.Err()
		case <-f.block:
		}
	}
	out, errOut, code := f.handle(cmd, string(in))
	if f.err != nil {
		if err := f.err(); err != nil {
			return "", "", -1, err
		}
	}
	return out, errOut, code, nil
}

func (f *fakeExec) Close() error { f.closed = true; return nil }

type fakeDialer struct {
	ex  *fakeExec
	fp  string
	err error
}

func (d *fakeDialer) Dial(_ context.Context, _ Target, _ Credentials, wantFP string) (Executor, string, error) {
	if d.err != nil {
		return nil, d.fp, d.err
	}
	if wantFP != "" && wantFP != d.fp {
		return nil, d.fp, mismatchErr(d.fp, wantFP)
	}
	return d.ex, d.fp, nil
}

const testFP = "SHA256:u7DfrG+TZb+ybViq/rfJyOtefojSdfUB+XOujwEk9SQ"

func probeOut(extra map[string]string) string {
	kv := map[string]string{"kernel": "Linux", "arch": "x86_64", "os_id": "debian", "os_ver": "12",
		"os_pretty": "Debian GNU/Linux 12 (bookworm)", "systemd": "1", "freekb": "20000000",
		"tool_sha256sum": "1", "tool_tar": "1", "tool_gzip": "1", "tool_useradd": "1", "tool_ss": "1",
		"tool_curl": "1", "tool_systemctl": "1", "port_ours": "0", "port_busy": "0",
		"now": fmt.Sprint(time.Now().Unix()), "ipv6": "1"}
	for k, v := range extra {
		if v == "" {
			delete(kv, k)
		} else {
			kv[k] = v
		}
	}
	var b strings.Builder
	for k, v := range kv {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	return b.String()
}

// scripted returns a handler for a healthy relay.
func scripted(probeExtra map[string]string) func(cmd, stdin string) (string, string, int) {
	return func(cmd, stdin string) (string, string, int) {
		switch {
		case strings.Contains(cmd, "echo kernel="):
			return probeOut(probeExtra), "", 0
		case strings.Contains(cmd, "echo busy="):
			return "busy=0\n", "", 0
		case strings.Contains(cmd, "config.json.new"):
			return "ok\n", "", 0
		case strings.Contains(cmd, "switchyard-relay.service.new"):
			return "ok\n", "", 0
		case strings.Contains(cmd, "sb.tgz"):
			return "sing-box version 1.14.6\n", "", 0
		}
		return "", "", 0
	}
}

func newRelay() model.Relay {
	return model.Relay{ID: 3, Name: "东京", Host: "203.0.113.7", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: testFP, ListenPort: 34127,
		Key: "c2VjcmV0LXBzay0xNmJ5dA==", Method: model.RelaySS2022Method, FirewallAuto: true}
}

func seededCache(t *testing.T) *Cache {
	t.Helper()
	dir := t.TempDir()
	c := &Cache{Dir: dir}
	// Fake the pin for a fake tarball so tests need no real download.
	data := []byte("fake tarball")
	sum := sha256.Sum256(data)
	old := SingBoxSHA256["amd64"]
	SingBoxSHA256["amd64"] = hex.EncodeToString(sum[:])
	t.Cleanup(func() { SingBoxSHA256["amd64"] = old })
	if err := os.WriteFile(c.Path("amd64"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return c
}

func runJob(t *testing.T, js *JobStore, kind JobKind, steps []Step, fn func(ctx context.Context, r *Run) error) Job {
	t.Helper()
	j, err := js.Start(3, kind, steps, nil, fn)
	if err != nil {
		t.Fatal(err)
	}
	js.Wait()
	got, ok := js.Get(j.ID)
	if !ok {
		t.Fatal("job vanished")
	}
	return got
}

func stepByID(j Job, id string) Step {
	for _, s := range j.Steps {
		if s.ID == id {
			return s
		}
	}
	return Step{}
}

func okTCP(string, time.Duration) error { return nil }

// ---------------------------------------------------------------------------
// probe
// ---------------------------------------------------------------------------

func TestParseProbe(t *testing.T) {
	now := time.Now()
	p := parseProbe(parseKV(probeOut(nil)), 34127, "abc:3", PrivRoot, now)
	if !p.Systemd || p.Arch != "amd64" || p.OS != "debian" || len(p.Blockers) != 0 || p.PortBusy || p.OtherOwner {
		t.Fatalf("healthy probe: %+v", p)
	}
	if p.FreeMB != 20000000/1024 || !p.IPv6 {
		t.Fatalf("free/ipv6: %+v", p)
	}
	p = parseProbe(parseKV(probeOut(map[string]string{"systemd": "0", "tool_systemctl": "", "arch": "armv7l"})), 1, "", PrivRoot, now)
	codes := map[string]bool{}
	for _, b := range p.Blockers {
		codes[b.Code] = true
	}
	if !codes[CodeNoSystemd] || !codes[CodeUnsupportedArch] || codes[CodeMissingTools] {
		t.Fatalf("blockers: %+v", p.Blockers)
	}
	if parseProbe(parseKV(probeOut(map[string]string{"arch": "aarch64"})), 1, "", PrivRoot, now).Arch != "arm64" {
		t.Fatal("aarch64")
	}
	skew := parseProbe(parseKV(probeOut(map[string]string{"now": fmt.Sprint(now.Unix() + 45)})), 1, "", PrivRoot, now)
	if skew.ClockSkewSec != 45 || len(skew.Warnings) == 0 || skew.Warnings[0].Code != "clock_skew" {
		t.Fatalf("skew: %+v", skew)
	}
	other := parseProbe(parseKV(probeOut(map[string]string{"owner": "zzz:9"})), 1, "abc:3", PrivRoot, now)
	if !other.OtherOwner {
		t.Fatal("other owner")
	}
	mine := parseProbe(parseKV(probeOut(map[string]string{"owner": "abc:3"})), 1, "abc:3", PrivRoot, now)
	if mine.OtherOwner {
		t.Fatal("own marker flagged")
	}
	busy := parseProbe(parseKV(probeOut(map[string]string{"port_busy": "1"})), 1, "", PrivRoot, now)
	ours := parseProbe(parseKV(probeOut(map[string]string{"port_busy": "1", "port_ours": "1"})), 1, "", PrivRoot, now)
	if !busy.PortBusy || ours.PortBusy {
		t.Fatal("port busy / ours")
	}
	inst := parseProbe(parseKV(probeOut(map[string]string{"installed": SingBoxSHA256["arm64"]})), 1, "", PrivRoot, now)
	if inst.InstalledVersion != SingBoxVersion {
		t.Fatal("installed version")
	}
	low := parseProbe(parseKV(probeOut(map[string]string{"freekb": "1000", "tool_tar": "", "kernel": "FreeBSD"})), 1, "", PrivRoot, now)
	codes = map[string]bool{}
	for _, b := range low.Blockers {
		codes[b.Code] = true
	}
	if !codes[CodeDiskFull] || !codes[CodeMissingTools] || !codes[CodeUnsupportedOS] {
		t.Fatalf("blockers: %+v", low.Blockers)
	}
}

// ---------------------------------------------------------------------------
// deploy
// ---------------------------------------------------------------------------

func TestDeployHappyPath(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(nil)}
	cache := seededCache(t)
	js := NewJobStore()
	r := newRelay()
	creds := Credentials{Password: "rootpw-secret"}
	var verified DeployResult
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: creds, ListenPort: r.ListenPort,
			BinarySource: SourceAuto, Owner: "abc:3", Cache: cache, Dialer: &fakeDialer{ex: ex, fp: testFP},
			DialTCP: okTCP, Verify: func(_ context.Context, res DeployResult) (int, StepStatus, string) {
				verified = res
				return 182, StepDone, "经中转机访问测速地址 182 ms"
			}})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s: %s %s", j.Status, j.Code, j.Error)
	}
	var order []string
	for _, s := range j.Steps {
		order = append(order, s.ID+":"+string(s.Status))
	}
	want := "connect:done system:done binary:done upload:done material:skipped config:done service:done firewall:skipped nodes:skipped verify:done"
	if strings.Join(order, " ") != want {
		t.Fatalf("steps = %s", strings.Join(order, " "))
	}
	if verified.ListenPort != r.ListenPort || !verified.TCPOk || verified.Arch != "amd64" {
		t.Fatalf("verify got %+v", verified)
	}
	if !strings.Contains(string(j.Result), `"delayMs":182`) {
		t.Fatalf("result %s", j.Result)
	}
	// The key is only ever sent over stdin, never in a command.
	sawKey := false
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, r.Key) || strings.Contains(c.cmd, creds.Password) {
			t.Fatalf("secret in command: %s", c.cmd)
		}
		if !c.asRoot {
			t.Fatalf("non-root call %q", c.cmd)
		}
		if strings.Contains(c.stdin, r.Key) {
			sawKey = true
			if !strings.Contains(c.cmd, "config.json.new") {
				t.Fatal("key sent to unexpected script")
			}
		}
	}
	if !sawKey {
		t.Fatal("key never sent")
	}
	if !ex.closed {
		t.Fatal("executor not closed")
	}
}

func TestDeploySkipsBinaryWhenInstalled(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"installed": SingBoxSHA256["amd64"], "fw": "ufw"})}
	js := NewJobStore()
	r := newRelay()
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s", j.Status, j.Error)
	}
	if stepByID(j, StepBinary).Status != StepSkipped || stepByID(j, StepUpload).Status != StepSkipped {
		t.Fatal("binary/upload not skipped")
	}
	if stepByID(j, StepFirewall).Status != StepDone {
		t.Fatalf("firewall %+v", stepByID(j, StepFirewall))
	}
	fw := ""
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, "ufw allow") {
			fw = c.cmd
		}
		if strings.Contains(c.cmd, "sb.tgz") {
			t.Fatal("uploaded although installed")
		}
	}
	// Only recorded (Switchyard-added) rules are removed; pre-existing rules
	// are detected and left alone.
	if !strings.Contains(fw, `ufw delete allow "$spec"`) || !strings.Contains(fw, "/etc/switchyard-relay/firewall") ||
		!strings.Contains(fw, "ufw show added") || !strings.Contains(fw, "ufw allow 34127/$p comment switchyard-relay") ||
		strings.Contains(fw, "ufw delete allow 34127") {
		t.Fatalf("firewall script %q", fw)
	}
}

func TestDeployPortBusyRepick(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"port_busy": "1", "installed": SingBoxSHA256["amd64"]})}
	js := NewJobStore()
	r := newRelay()
	var got DeployResult
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		got, err = Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobSucceeded || got.ListenPort == r.ListenPort || got.ListenPort < RandomPortMin || got.ListenPort > RandomPortMax {
		t.Fatalf("job %s port %d", j.Status, got.ListenPort)
	}
	if sys := stepByID(j, StepSystem); sys.Status != StepWarn || !strings.Contains(sys.Message, "已自动换用端口") {
		t.Fatalf("system step %+v", sys)
	}
	// explicit port: fail
	j = runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, PortExplicit: true, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobFailed || j.Code != CodePortBusy || j.Hint == "" {
		t.Fatalf("explicit busy: %s %s", j.Status, j.Code)
	}
}

func TestDeployServiceFailureRedactedJournal(t *testing.T) {
	r := newRelay()
	h := scripted(map[string]string{"installed": SingBoxSHA256["amd64"]})
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if strings.Contains(cmd, "switchyard-relay.service.new") {
			return "FATAL decode password " + r.Key + " failed\n-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----", "", 7
		}
		return h(cmd, stdin)
	}}
	js := NewJobStore()
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobFailed || j.Code != CodeServiceFailed {
		t.Fatalf("%s %s", j.Status, j.Code)
	}
	st := stepByID(j, StepService)
	if st.Status != StepFailed || !strings.Contains(st.Log, "FATAL") || strings.Contains(st.Log, r.Key) || strings.Contains(st.Log, "BEGIN OPENSSH") {
		t.Fatalf("service log not redacted: %q", st.Log)
	}
}

func TestDeployUnreachablePort(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"installed": SingBoxSHA256["amd64"]})}
	js := NewJobStore()
	r := newRelay()
	var got DeployResult
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		got, err = Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: func(string, time.Duration) error { return errors.New("timeout") }})
		return err
	})
	if j.Code != CodeUnreachablePort || got.TCPOk || got.SingBoxVersion != SingBoxVersion || !strings.Contains(j.Error, "34127") {
		t.Fatalf("%s %s %+v", j.Code, j.Error, got)
	}
}

// Both closed: the 订阅中转 port is named, too, and its result is known.
func TestDeployUnreachableSubPort(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"installed": SingBoxSHA256["amd64"]})}
	r := newRelay()
	var got DeployResult
	j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		got, err = Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Options: ServerOptions{Hop: []HopUser{{Name: "r5", Key: "K5", Dests: []HopDest{{Host: "1.2.3.4", Port: 443}}}}},
			Dialer:  &fakeDialer{ex: ex, fp: testFP}, DialTCP: func(string, time.Duration) error { return errors.New("timeout") }})
		return err
	})
	sp := got.Spec.SubPort
	if j.Code != CodeUnreachablePort || sp == 0 || !got.SubBlocked || !strings.Contains(j.Hint, "34127、"+strconv.Itoa(sp)) {
		t.Fatalf("%s %q %+v", j.Code, j.Hint, got)
	}
}

// A relay logged in to through another server is still dialled from home.
func TestDeployUnreachableVia(t *testing.T) {
	for _, nat := range []bool{false, true} {
		ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"installed": SingBoxSHA256["amd64"]})}
		r := newRelay()
		two := int64(2)
		r.SSHViaID = &two
		want := "安全组"
		if nat {
			r.NATPorts = []model.NATPort{{Public: 30001, Local: r.ListenPort}}
			want = "端口映射"
		}
		j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
			_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
				Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: func(string, time.Duration) error { return errors.New("timeout") }})
			return err
		})
		if j.Code != CodeUnreachablePort || !strings.Contains(j.Hint, "只用于登录和安装") || !strings.Contains(j.Hint, want) {
			t.Fatalf("%v: %s %s", nat, j.Code, j.Hint)
		}
	}
}

func TestDeployCancel(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"installed": SingBoxSHA256["amd64"]}), block: make(chan struct{})}
	js := NewJobStore()
	r := newRelay()
	j, err := js.Start(3, KindDeploy, DeploySteps(), nil, func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Start(3, KindDeploy, DeploySteps(), nil, func(context.Context, *Run) error { return nil }); !errors.Is(err, ErrBusy) {
		t.Fatalf("second job: %v", err)
	}
	if js.Active(3) != j.ID {
		t.Fatal("active")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		g, _ := js.Get(j.ID)
		if g.Current == StepService {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never reached service step")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !js.Cancel(j.ID) {
		t.Fatal("cancel")
	}
	js.Wait()
	g, _ := js.Get(j.ID)
	if g.Status != JobCanceled || g.Code != CodeCanceled || stepByID(g, StepService).Status != StepFailed {
		t.Fatalf("after cancel: %s %s", g.Status, g.Code)
	}
	if js.Cancel(j.ID) || js.Active(3) != "" {
		t.Fatal("finished job still cancellable/active")
	}
}

func TestDeployHostKeyMismatchAndBlocker(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"systemd": "0"})}
	js := NewJobStore()
	r := newRelay()
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: "SHA256:other"}})
		return err
	})
	if j.Code != CodeHostKeyMismatch || stepByID(j, StepConnect).Status != StepFailed {
		t.Fatalf("%s %+v", j.Code, stepByID(j, StepConnect))
	}
	j = runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}})
		return err
	})
	if j.Code != CodeNoSystemd || stepByID(j, StepSystem).Status != StepFailed {
		t.Fatalf("no systemd: %s", j.Code)
	}
}

func TestDeployRemoteDownloadURLOverStdin(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(nil)}
	js := NewJobStore()
	r := newRelay()
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3", BinarySource: SourceRemote,
			Mirror: "https://ghfast.top/", Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("%s %s", j.Status, j.Error)
	}
	found := false
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, "read -r url") {
			found = true
			if strings.Contains(c.cmd, "ghfast") || !strings.HasPrefix(c.stdin, "https://ghfast.top/https://github.com/") {
				t.Fatalf("url handling: cmd has url or stdin %q", c.stdin)
			}
		}
	}
	if !found {
		t.Fatal("no remote download")
	}
}

// ---------------------------------------------------------------------------
// sudo / requiretty
// ---------------------------------------------------------------------------

func TestWrapSudo(t *testing.T) {
	full, in := wrapSudo("id -u", PrivSudoPassword, "pw", strings.NewReader("DATA"), true)
	if full != "sudo -k -S -p '' sh -c 'id -u'" {
		t.Fatalf("full = %q", full)
	}
	b, _ := io.ReadAll(in)
	if string(b) != "pw\nDATA" {
		t.Fatalf("stdin = %q", b)
	}
	full, in = wrapSudo("x", PrivSudoPassword, "pw", nil, true)
	b, _ = io.ReadAll(in)
	if !strings.HasPrefix(full, "sudo -k -S") || string(b) != "pw\n" {
		t.Fatal("nil stdin")
	}
	if full, _ := wrapSudo("x", PrivSudoNoPasswd, "", nil, true); full != "sudo -n sh -c 'x'" {
		t.Fatal(full)
	}
	if full, _ := wrapSudo("it's", PrivRoot, "", nil, true); full != `sh -c 'it'\''s'` {
		t.Fatal(full)
	}
	if full, _ := wrapSudo("x", PrivSudoPassword, "pw", nil, false); full != "sh -c 'x'" {
		t.Fatal(full)
	}
}

func TestRequireTTYMapping(t *testing.T) {
	ex := &fakeExec{priv: PrivSudoPassword, handle: func(string, string) (string, string, int) {
		return "", "sudo: sorry, you must have a tty to run sudo\n", 1
	}}
	_, _, _, err := runRoot(context.Background(), ex, "true", nil, time.Second)
	var re *Error
	if !errors.As(err, &re) || re.Code != CodeRequireTTY {
		t.Fatalf("err = %v", err)
	}
	if e := sudoErr("sudo: 1 incorrect password attempt", "u"); e.Code != CodeSudoWrong {
		t.Fatal(e.Code)
	}
	if e := sudoErr("deploy is not in the sudoers file.", "deploy"); e.Code != CodeNoRoot || !strings.Contains(e.Msg, "deploy") {
		t.Fatal(e.Code)
	}
}

// ---------------------------------------------------------------------------
// uninstall
// ---------------------------------------------------------------------------

func TestUninstallIdempotent(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, _ string) (string, string, int) {
		if strings.Contains(cmd, "ufw delete") {
			return "fw=ufw\n", "", 0
		}
		return "", "", 0
	}}
	js := NewJobStore()
	r := newRelay()
	for i := 0; i < 2; i++ {
		j := runJob(t, js, KindUninstall, UninstallSteps(), func(ctx context.Context, run *Run) error {
			return Uninstall(ctx, run, UninstallRequest{Relay: r, Dialer: &fakeDialer{ex: ex, fp: testFP}})
		})
		if j.Status != JobSucceeded || stepByID(j, StepFirewall).Status != StepDone {
			t.Fatalf("run %d: %s %s", i, j.Status, j.Error)
		}
	}
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, "pkill") && !strings.Contains(c.cmd, "pkill -u sy-relay") && !strings.Contains(c.cmd, "pkill -9 -u sy-relay") {
			t.Fatalf("pkill without -u: %s", c.cmd)
		}
	}
}

// An uninstall never wipes a host that another record / Switchyard deployed
// later (owner marker differs); the matching owner uninstalls normally.
func TestUninstallOtherOwnerSkipped(t *testing.T) {
	for _, c := range []struct {
		marker  string
		removed bool
	}{{"other:9", false}, {"abc:3", true}, {"", true}} {
		ex := &fakeExec{priv: PrivRoot, handle: func(cmd, _ string) (string, string, int) {
			if strings.Contains(cmd, "head -c 128 /etc/switchyard-relay/owner") && c.marker != "" {
				return "owner=" + c.marker + "\n", "", 0
			}
			return "", "", 0
		}}
		j := runJob(t, NewJobStore(), KindUninstall, UninstallSteps(), func(ctx context.Context, run *Run) error {
			return Uninstall(ctx, run, UninstallRequest{Relay: newRelay(), Dialer: &fakeDialer{ex: ex, fp: testFP}, Owner: "abc:3"})
		})
		ran := false
		for _, call := range ex.calls {
			ran = ran || strings.Contains(call.cmd, "rm -rf /opt/switchyard-relay")
		}
		if j.Status != JobSucceeded || ran != c.removed || (stepByID(j, StepCleanup).Status == StepSkipped) == c.removed {
			t.Fatalf("marker %q: status %s removed=%v cleanup=%s", c.marker, j.Status, ran, stepByID(j, StepCleanup).Status)
		}
	}
}

// ---------------------------------------------------------------------------
// redaction, jobs, sealer, cache
// ---------------------------------------------------------------------------

func TestRedact(t *testing.T) {
	s := "pw=hunter22 psk=c2VjcmV0 key=-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY----- tail"
	got := redact(s, "hunter22", "c2VjcmV0", "abc")
	if strings.Contains(got, "hunter22") || strings.Contains(got, "c2VjcmV0") || strings.Contains(got, "AAAA") || !strings.Contains(got, "tail") {
		t.Fatalf("got %q", got)
	}
	if redact("abc", "abc") != "abc" { // < 4 chars are not redacted
		t.Fatal("short secret redacted")
	}
}

func TestJobRedactsEverything(t *testing.T) {
	js := NewJobStore()
	j, _ := js.Start(1, KindDeploy, DeploySteps(), []string{"rootpw"}, func(ctx context.Context, run *Run) error {
		run.AddSecrets("PSKPSKPSK")
		run.Begin(StepConnect, "msg rootpw")
		run.Log(StepConnect, "log PSKPSKPSK")
		run.End(StepConnect, StepDone, "done rootpw")
		run.SetResult(map[string]string{"x": "PSKPSKPSK"})
		run.Begin(StepSystem, "")
		return &Error{Code: CodeInternal, Msg: "bad rootpw", Hint: "hint PSKPSKPSK"}
	})
	js.Wait()
	g, _ := js.Get(j.ID)
	all := fmt.Sprintf("%+v %s", g, g.Result)
	if strings.Contains(all, "rootpw") || strings.Contains(all, "PSKPSKPSK") {
		t.Fatalf("leak: %s", all)
	}
	if !strings.HasPrefix(g.ID, "j") || len(g.ID) != 17 {
		t.Fatalf("id %q", g.ID)
	}
}

func TestJobEviction(t *testing.T) {
	js := NewJobStore()
	now := time.Now()
	js.now = func() time.Time { return now }
	var first string
	for i := 0; i < maxJobsKept+5; i++ {
		j, err := js.Start(int64(i), KindSuggest, nil, nil, func(context.Context, *Run) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = j.ID
		}
		js.Wait()
	}
	js.Start(9999, KindSuggest, nil, nil, func(context.Context, *Run) error { return nil })
	js.Wait()
	if _, ok := js.Get(first); ok {
		t.Fatal("oldest job not evicted")
	}
	if len(js.jobs) > maxJobsKept {
		t.Fatalf("%d jobs kept", len(js.jobs))
	}
	j, _ := js.Start(-1, KindSuggest, nil, nil, func(context.Context, *Run) error { return nil })
	js.Wait()
	now = now.Add(2 * time.Hour)
	if _, ok := js.Get(j.ID); ok {
		t.Fatal("expired job kept")
	}
}

func TestSealer(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSealer(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, SecretKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 32 {
		t.Fatalf("key file %v %v", fi, err)
	}
	c := Credentials{Password: "pw", PrivateKey: "k", Passphrase: "pp", SudoPassword: "sp"}
	blob, err := s.Seal(c)
	if err != nil || bytes.Contains(blob, []byte("pw")) && bytes.Contains(blob, []byte("sudo")) {
		t.Fatal(err)
	}
	s2, _ := NewSealer(dir) // same key file
	got, err := s2.Open(blob)
	if err != nil || got != c {
		t.Fatalf("%+v %v", got, err)
	}
	other, _ := NewSealer("")
	if _, err := other.Open(blob); err == nil {
		t.Fatal("other key opened blob")
	}
	if len(c.Secrets()) != 4 {
		t.Fatal("secrets")
	}
}

func TestCachePut(t *testing.T) {
	c := &Cache{Dir: t.TempDir()}
	if err := c.Put("amd64", strings.NewReader("not a tarball")); err == nil || !strings.Contains(err.Error(), "文件校验失败") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(c.Path("amd64")); !os.IsNotExist(err) {
		t.Fatal("bad file kept")
	}
	if err := c.Put("mips", strings.NewReader("")); err == nil {
		t.Fatal("bad arch accepted")
	}
	if c.Status("amd64").Cached {
		t.Fatal("cached")
	}
	seeded := seededCache(t)
	if st := seeded.Status("amd64"); !st.Cached || st.Size != int64(len("fake tarball")) {
		t.Fatalf("%+v", st)
	}
	if p, err := seeded.Ensure(context.Background(), "amd64", "", nil); err != nil || p != seeded.Path("amd64") {
		t.Fatal(err)
	}
}

func TestParseSignerErrors(t *testing.T) {
	if _, err := ParseSigner(Credentials{PrivateKey: "garbage"}); err == nil || err.(*Error).Code != CodeKeyInvalid {
		t.Fatalf("%v", err)
	}
	key, err := os.ReadFile("/private/tmp/sy-relay-proto/id_ed25519")
	if err != nil {
		t.Skip("no test key")
	}
	if _, err := ParseSigner(Credentials{PrivateKey: string(key)}); err == nil || err.(*Error).Code != CodeKeyEncrypted {
		t.Fatalf("%v", err)
	}
	if _, err := ParseSigner(Credentials{PrivateKey: string(key), Passphrase: "wrong"}); err == nil || err.(*Error).Code != CodeKeyPassphrase {
		t.Fatalf("%v", err)
	}
	if _, err := ParseSigner(Credentials{PrivateKey: string(key), Passphrase: "kpass"}); err != nil {
		t.Fatal(err)
	}
}

func TestScriptsOnlyValidatedValues(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("bad port accepted")
		}
	}()
	_ = probeScript(0)
}

func TestRelayConfig(t *testing.T) {
	b := string(RelayConfig(34127, "KEY", true))
	for _, want := range []string{`"listen": "::"`, `"listen_port": 34127`, `"method": "2022-blake3-aes-128-gcm"`, `"final": "direct"`} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %s in %s", want, b)
		}
	}
	if !strings.Contains(string(RelayConfig(1, "K", false)), `"listen": "0.0.0.0"`) {
		t.Fatal("v4")
	}
}
