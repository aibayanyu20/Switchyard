package relay

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

const legacyDomain = "t.example.com"

// testCert returns a certificate for name plus its key in PEM.
func testCert(t *testing.T, name string, from, to time.Time, selfSigned bool) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: from, NotAfter: to}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: from, NotAfter: to}
	if selfSigned {
		ca = leaf
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(key)
	var b bytes.Buffer
	_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	_ = pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	return b.Bytes()
}

func TestParseLegacy(t *testing.T) {
	pw := base64.StdEncoding.EncodeToString([]byte("a\nb"))
	l := ParseLegacy("legacy=A4\ndomain=T.example.com\nport=443\npasswords_b64=" + pw + "\nservice=trojan\nwebroot=/usr/share/nginx/html\ndownload_dir=0123456789abcdef\n" +
		"cert_path=/usr/src/trojan-cert/fullchain.cer\nkey_path=/usr/src/trojan-cert/private.key\n")
	if !l.Adoptable() || l.PasswordN != 2 || l.Domain != legacyDomain || l.DownloadDir != "/usr/share/nginx/html/0123456789abcdef" || l.certPath == "" {
		t.Fatalf("%+v", l)
	}
	for _, bad := range []string{"webroot=/a/../etc\ndownload_dir=0123456789abcdef", "webroot=/srv/$(id)\ndownload_dir=0123456789abcdef", "webroot=/srv\ndownload_dir=../../etc"} {
		if l := ParseLegacy("legacy=A1\n" + bad); l.DownloadDir != "" {
			t.Fatalf("%q accepted: %s", bad, l.DownloadDir)
		}
	}
}

func TestReusableCert(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	good := testCert(t, legacyDomain, now.Add(-day), now.Add(30*day), false)
	other := testCert(t, legacyDomain, now.Add(-day), now.Add(30*day), false)
	i := bytes.Index(good, []byte("-----BEGIN PRIVATE"))
	j := bytes.Index(other, []byte("-----BEGIN PRIVATE"))
	mixed := append(append([]byte(nil), good[:i]...), other[j:]...)
	for _, tc := range []struct {
		name string
		pem  []byte
		want string
	}{
		{"valid", good, ""},
		{"key of another certificate", mixed, "不匹配"},
		{"other domain", testCert(t, "x.example.com", now.Add(-day), now.Add(30*day), false), "不是"},
		{"expired", testCert(t, legacyDomain, now.Add(-90*day), now.Add(-day), false), "已经过期"},
		{"almost expired", testCert(t, legacyDomain, now.Add(-90*day), now.Add(day), false), "快过期"},
		{"self-signed", testCert(t, legacyDomain, now.Add(-day), now.Add(30*day), true), "自签名"},
		{"garbage", []byte("nope"), "读不出来"},
	} {
		_, why := reusableCert(tc.pem, legacyDomain, now)
		if (why == "") != (tc.want == "") || !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q", tc.name, why)
		}
	}
}

func TestCertReason(t *testing.T) {
	here, there := []string{"203.0.113.5"}, []string{"198.51.100.9"}
	for _, tc := range []struct {
		name    string
		dom, me []string
		log     string
		want    string
	}{
		{"wrong address", there, here, "403 urn:ietf:params:acme:error:unauthorized", "不是这台服务器"},
		{"no DNS", nil, here, "urn:ietf:params:acme:error:dns DNS problem: NXDOMAIN looking up A", "没有解析"},
		{"no way out", here, here, `performing request: Get "https://acme-v02.api.letsencrypt.org/directory": dial tcp: i/o timeout`, "连不上 Let's Encrypt"},
		{"closed port", here, here, "400 urn:ietf:params:acme:error:connection Timeout during connect (likely firewall problem)", "443 端口"},
		{"limit", here, here, "429 urn:ietf:params:acme:error:rateLimited too many certificates", "太多"},
		{"mail address", here, here, "HTTP 400 urn:ietf:params:acme:error:invalidContact - contact email has forbidden domain", "邮箱"},
		{"hosts file", []string{"127.0.1.1"}, here, "", "原因看日志"},
		{"behind NAT", there, []string{"10.0.0.5", "100.64.0.9"}, "400 urn:ietf:params:acme:error:connection Timeout during connect", "443 端口"},
	} {
		if msg, hint := certReason(legacyDomain, tc.dom, tc.me, tc.log); !strings.Contains(msg, tc.want) || hint == "" {
			t.Errorf("%s: %q %q", tc.name, msg, hint)
		}
	}
}

// codeCut as the exit code of an override: the connection is gone from here.
const codeCut = -99

// adoptRun deploys an adoption of a server with a running trojan on 443.
// old is what the old certificate files hold, presented what our service
// answers with after the switch.
func adoptRun(t *testing.T, detect string, old, presented []byte, dialErr error, override func(cmd string) (string, int, bool)) (Job, *fakeExec, bool) {
	t.Helper()
	defer func(d time.Duration) { AdoptCertWait = d }(AdoptCertWait)
	AdoptCertWait = 10 * time.Millisecond
	base := scriptedServer(map[int]bool{443: true})
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if override != nil {
			if out, code, ok := override(cmd); ok {
				return out, "", code
			}
		}
		switch {
		case cmd == "bash -s":
			return detect, "", 0
		case strings.Contains(cmd, "echo saved"):
			return "held=1\nbackup=/var/backups/trojan-adopt-1.tgz\nsaved\n", "", 0
		case cmd == readCertScript:
			return string(old), "", 0
		case cmd == checkCertScript:
			return string(presented), "", 0
		case cmd == certWhyScript:
			return "dom=198.51.100.9 \nme=203.0.113.5 \nlog=obtain failed\n", "", 0
		case strings.Contains(cmd, "echo committed"):
			return "committed\n", "", 0
		case strings.Contains(cmd, "echo restored"):
			return "restored\n", "", 0
		}
		return base(cmd, stdin)
	}}
	cut := false
	inner := ex.handle
	ex.handle = func(cmd, stdin string) (string, string, int) {
		out, errOut, code := inner(cmd, stdin)
		cut = cut || code == codeCut
		return out, errOut, code
	}
	ex.err = func() error {
		if cut {
			return errors.New("connection lost")
		}
		return nil
	}
	r := testServer([]model.InboundSpec{{Key: "trojan", Protocol: "trojan", Security: "tls", TLSMode: "acme", Transport: "tcp", Fallback: FallbackNginx,
		Port: 443, Domain: legacyDomain, ACMEEmail: "me@example.com"}})
	r.HostKeyFingerprint = testFP
	deployed := false
	sec := model.ServerSecrets{}
	j := runJob(t, NewJobStore(), KindDeploy, DeployStepsFor(r, false, true), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, BinarySource: SourceAuto, Owner: "abc:7",
			Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP}, Secrets: &sec, Legacy: &LegacyInfo{},
			DialTCP: func(string, time.Duration) error { return dialErr },
			Hooks:   ServerHooks{Deployed: func(context.Context, DeployResult) error { deployed = true; return nil }}})
		return err
	})
	return j, ex, deployed
}

// normalJob runs a deploy without takeover, or an uninstall, on a server
// where handle answers first.
func normalJob(t *testing.T, kind JobKind, handle func(cmd string) (string, int, bool)) (Job, *fakeExec) {
	t.Helper()
	base := scriptedServer(map[int]bool{443: true})
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if out, code, ok := handle(cmd); ok {
			return out, "", code
		}
		return base(cmd, stdin)
	}}
	r := testServer([]model.InboundSpec{{Key: "trojan", Protocol: "trojan", Security: "tls", TLSMode: "acme", Transport: "tcp", Fallback: FallbackNginx,
		Port: 443, Domain: legacyDomain, ACMEEmail: "me@example.com"}})
	r.HostKeyFingerprint = testFP
	steps := DeployStepsFor(r, false, false)
	if kind == KindUninstall {
		steps = UninstallSteps()
	}
	return runJob(t, NewJobStore(), kind, steps, func(ctx context.Context, run *Run) error {
		if kind == KindUninstall {
			return Uninstall(ctx, run, UninstallRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7", Dialer: &fakeDialer{ex: ex, fp: testFP}})
		}
		sec := model.ServerSecrets{}
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, BinarySource: SourceAuto, Owner: "abc:7",
			Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP}, Secrets: &sec, DialTCP: func(string, time.Duration) error { return nil }})
		return err
	}), ex
}

// A takeover that was cut off is undone before any other job, whose result
// its timer would undo later.
func TestUnfinishedTakeoverSettled(t *testing.T) {
	cut := func(cmd string) (string, int, bool) { return "restored\nresumed=1\n", 0, cmd == legacyResumeScript }
	j, ex := normalJob(t, KindDeploy, cut)
	if j.Status == JobSucceeded || !strings.Contains(j.Error, "上次接管没有完成") || !strings.Contains(j.Hint, "接管旧安装") || callIndex(ex, "config.json.new") >= 0 {
		t.Fatalf("%s %q %q", j.Status, j.Error, j.Hint)
	}
	if j, ex = normalJob(t, KindUninstall, cut); j.Status != JobSucceeded || callIndex(ex, "resumed=1") > callIndex(ex, stopScript) {
		t.Fatalf("%s %q", j.Status, j.Error)
	}
}

// The old service must not be stopped by hand because a deploy needs 443.
func TestDeployNamesOldService(t *testing.T) {
	for det, want := range map[string]string{detectA1: "接管旧安装", "legacy=none\n": "停掉占用"} {
		j, _ := normalJob(t, KindDeploy, func(cmd string) (string, int, bool) { return det, 0, cmd == "bash -s" })
		if j.Code != CodePortBusy || !strings.Contains(j.Hint, want) {
			t.Errorf("%s: %s %q %q", det, j.Code, j.Error, j.Hint)
		}
	}
}

// The answer to the commit is lost: the new service may well be running.
func TestAdoptCommitLost(t *testing.T) {
	good := testCert(t, legacyDomain, time.Now().Add(-time.Hour), time.Now().Add(720*time.Hour), false)
	j, _, _ := adoptRun(t, detectA1, good, good, nil, func(cmd string) (string, int, bool) {
		return "", codeCut, strings.Contains(cmd, "echo committed") || strings.Contains(cmd, "echo restored")
	})
	if m := stepByID(j, StepLegacy).Message; j.Status == JobSucceeded || !strings.Contains(m, "最后一步") {
		t.Fatalf("%s %q", j.Status, m)
	}
}

// callIndex is the first call containing s, -1 = none.
func callIndex(ex *fakeExec, s string) int {
	for i, c := range ex.calls {
		if strings.Contains(c.cmd, s) {
			return i
		}
	}
	return -1
}

const detectA1 = "legacy=A1\ndomain=" + legacyDomain + "\nport=443\nservice=trojan\ncert_path=/c\nkey_path=/k\n"

func TestAdoptDeploy(t *testing.T) {
	now := time.Now()
	good := testCert(t, legacyDomain, now.Add(-time.Hour), now.Add(720*time.Hour), false)

	// the old certificate is reused; the old service stops last, after everything slow
	j, ex, deployed := adoptRun(t, detectA1, good, good, nil, nil)
	if j.Status != JobSucceeded || !deployed {
		t.Fatalf("%s %s %s", j.Status, j.Code, j.Error)
	}
	if m := stepByID(j, StepLegacy).Message; !strings.Contains(m, "直接沿用") {
		t.Fatalf("legacy step %q", m)
	}
	stop := callIndex(ex, `systemctl stop "$svc"`)
	for _, before := range []string{"sb.tgz", "switchyard-camouflage", "config.json.new", "issuer_data"} {
		if i := callIndex(ex, before); i < 0 || i >= stop {
			t.Fatalf("%s ran at %d, the old service stopped at %d", before, i, stop)
		}
	}
	if commit, retire := callIndex(ex, "echo committed"), callIndex(ex, "echo retired"); commit < stop || retire < commit || callIndex(ex, "echo restored") >= 0 {
		t.Fatalf("stop %d commit %d retire %d", stop, commit, retire)
	}

	// not reachable from the panel: no reason to go back
	if j, ex, _ = adoptRun(t, detectA1, good, good, context.DeadlineExceeded, nil); j.Status != JobSucceeded || stepByID(j, StepVerify).Status != StepWarn || callIndex(ex, "echo restored") >= 0 {
		t.Fatalf("%s %s %+v", j.Status, j.Error, stepByID(j, StepVerify))
	}

	// expired certificate and no new one: restored, never retired, not deployed
	expired := testCert(t, legacyDomain, now.Add(-720*time.Hour), now.Add(-time.Hour), false)
	for _, presented := range [][]byte{nil, expired, testCert(t, "x.example.com", now.Add(-time.Hour), now.Add(time.Hour), false)} {
		j, ex, deployed = adoptRun(t, detectA1, expired, presented, nil, nil)
		if j.Code != CodeACMEFailed || deployed || !strings.Contains(j.Error, "不是这台服务器") || j.Hint == "" {
			t.Fatalf("%s %s %q deployed=%v", j.Status, j.Code, j.Error, deployed)
		}
		if callIndex(ex, "issuer_data") >= 0 || callIndex(ex, "echo restored") < 0 || callIndex(ex, "echo committed") >= 0 || callIndex(ex, "echo retired") >= 0 {
			t.Fatal("expected only a restore")
		}
		if m := stepByID(j, StepLegacy).Message; !strings.Contains(m, "已恢复运行") {
			t.Fatalf("legacy step %q", m)
		}
	}

	// Let's Encrypt is out of reach and the old certificate is no use: nothing is touched
	offline := func(cmd string) (string, int, bool) { return "unreachable\n", 0, cmd == reachACMEScript }
	if j, ex, _ = adoptRun(t, detectA1, expired, good, nil, offline); j.Code != CodeACMEFailed || !strings.Contains(j.Hint, "没有动过") || callIndex(ex, "echo saved") >= 0 {
		t.Fatalf("%s %s %q", j.Status, j.Error, j.Hint)
	}
	if j, _, _ = adoptRun(t, detectA1, good, good, nil, offline); j.Status != JobSucceeded {
		t.Fatalf("%s %s", j.Status, j.Error)
	}

	// the camouflage site fails: the old service was never stopped
	j, ex, _ = adoptRun(t, detectA1, good, good, nil, func(cmd string) (string, int, bool) { return "", 9, cmd == camouflageScript })
	if j.Status == JobSucceeded || callIndex(ex, `systemctl stop "$svc"`) >= 0 && callIndex(ex, "switchyard-relay.service.new") >= 0 || callIndex(ex, "echo restored") < 0 {
		t.Fatalf("%s %s", j.Status, j.Error)
	}

	// 443 held by something else: refused before anything is stopped
	j, _, _ = adoptRun(t, detectA1, good, good, nil, func(cmd string) (string, int, bool) {
		return "backup=/b\nsaved\n", 0, strings.Contains(cmd, "echo saved")
	})
	if j.Code != CodePortBusy {
		t.Fatalf("%s %s", j.Status, j.Code)
	}
	// unknown installs and failed backups are refused
	for _, det := range []string{"legacy=unknown\n", "legacy=M\nservice=switchyard-relay\n"} {
		if j, ex, _ = adoptRun(t, det, nil, nil, nil, nil); j.Status == JobSucceeded || callIndex(ex, "echo saved") >= 0 {
			t.Fatalf("%q: %s", det, j.Status)
		}
	}
	j, ex, _ = adoptRun(t, detectA1, good, good, nil, func(cmd string) (string, int, bool) { return "", 1, strings.Contains(cmd, "echo saved") })
	if j.Status == JobSucceeded || callIndex(ex, "config.json.new") >= 0 {
		t.Fatal("takeover without a backup")
	}
}

// Our own service is the old one (kind S): nothing else is stopped.
func TestAdoptStandalone(t *testing.T) {
	good := testCert(t, legacyDomain, time.Now().Add(-time.Hour), time.Now().Add(720*time.Hour), false)
	j, ex, _ := adoptRun(t, strings.Replace(strings.Replace(detectA1, "A1", "S", 1), "service=trojan", "service=switchyard-relay", 1), good, good, nil, func(cmd string) (string, int, bool) {
		if strings.Contains(cmd, "echo saved") {
			if !strings.Contains(cmd, "svc=''") {
				t.Error("standalone service treated as a separate old one")
			}
			return "held=1\nbackup=/b\nsaved\n", 0, true
		}
		return "", 0, false
	})
	if j.Status != JobSucceeded || callIndex(ex, "echo retired") >= 0 {
		t.Fatalf("%s %s", j.Status, j.Error)
	}
}

func TestLegacyScriptsSyntax(t *testing.T) {
	for name, sc := range map[string]string{
		"resume": legacyResumeScript, "backup": legacyScript(legacyBackupScript, "trojan"), "restore": legacyScript(legacyRestoreScript, "trojan"),
		"restore S": legacyScript(legacyRestoreScript, ""), "commit": legacyScript(legacyCommitScript, "trojan"), "retire": legacyRetire("trojan", legacyDomain),
		"switch": serverServiceScript([]int{443}, nil, legacyScript(legacySwitchScript, "trojan")), "read": readCertScript, "reach": reachACMEScript, "seed": seedCertScript,
		"check": checkCertScript, "why": certWhyScript, "camouflage": camouflageScript, "uninstall": cleanupScript,
	} {
		if strings.Contains(sc, "@SVC@") || strings.Contains(sc, "@WAIT@") {
			t.Errorf("%s: placeholder left", name)
		}
		if out, err := exec.Command("sh", "-n", "-c", sc).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

// fakeBin writes commands into a fresh directory put in front of PATH.
func fakeBin(t *testing.T, cmds map[string]string) []string {
	t.Helper()
	dir := t.TempDir()
	for n, body := range cmds {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
}

// systemd before 239 does not know @system-service.
func TestUnitFix(t *testing.T) {
	for ver, want := range map[string]bool{"systemd 237": false, "systemd 239 (239-82.el8)": true, "systemd 252 (252.39-1~deb12u1)": true, "": true} {
		f := filepath.Join(t.TempDir(), "unit")
		if err := os.WriteFile(f, []byte(unitFile), 0o600); err != nil {
			t.Fatal(err)
		}
		// BSD sed needs an argument to -i
		sc := strings.Replace(strings.ReplaceAll(unitFix, "/etc/systemd/system/switchyard-relay.service.new", f), "sed -i '", "sed -i.bak '", 1)
		c := exec.Command("sh", "-c", sc)
		c.Env = fakeBin(t, map[string]string{"systemctl": "echo '" + ver + "'"})
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "SystemCallFilter=") != want || !strings.Contains(string(b), "NoNewPrivileges=yes") {
			t.Errorf("%q: filter kept = %v", ver, !want)
		}
	}
}

// The main nginx.conf of the old script reads no conf.d: one line is added,
// and taken out again by the removal and by a failed check.
func TestCamouflageInclude(t *testing.T) {
	const main = "user root;\n# http { in a comment\nhttp {\n    include mime.types;\n    server { listen 80; }\n}\n"
	for _, tc := range []struct {
		name, conf string
		broken     bool
		code       int
		added      bool
	}{
		{"no include", main, false, 0, true},
		{"brace on its own line", "http\n{ server { listen 80; } }\n", false, 0, true},
		{"has include", strings.Replace(main, "include mime.types;", "include @D@/conf.d/*.conf;", 1), false, 0, false},
		{"nginx refuses the line", main, true, 9, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if err := os.MkdirAll(d+"/nginx/conf.d", 0o755); err != nil {
				t.Fatal(err)
			}
			mainConf := d + "/nginx/nginx.conf"
			conf := strings.ReplaceAll(tc.conf, "@D@", d+"/nginx")
			if err := os.WriteFile(mainConf, []byte(conf), 0o644); err != nil {
				t.Fatal(err)
			}
			nginx := `m=` + mainConf + `
if [ ` + map[bool]string{true: "1", false: "0"}[tc.broken] + ` = 1 ] && grep -q 'added by Switchyard' $m; then echo "nginx: configuration file $m test failed" >&2; exit 1; fi
echo "nginx: the configuration file $m syntax is ok" >&2
[ "$1" = -T ] || exit 0
cat $m; if grep -q 'include .*conf.d/' $m; then cat ` + d + `/nginx/conf.d/*.conf; fi`
			env := fakeBin(t, map[string]string{"nginx": nginx, "systemctl": "exit 0", "curl": "echo Hello there.", "sleep": "exit 0"})
			run := func(sc string) int {
				sc = strings.NewReplacer("/etc/nginx", d+"/nginx", "/usr/share/switchyard-relay", d+"/www").Replace(sc)
				c := exec.Command("sh", "-c", sc)
				c.Env, c.Stdin = env, strings.NewReader(camouflageHTML)
				out, err := c.CombinedOutput()
				if _, ok := err.(*exec.ExitError); err != nil && !ok {
					t.Fatalf("%v %s", err, out)
				}
				return c.ProcessState.ExitCode()
			}
			if got := run(camouflageScript); got != tc.code {
				t.Fatalf("exit %d", got)
			}
			b, _ := os.ReadFile(mainConf)
			if n := strings.Count(string(b), camouflageInclude); (n == 1) != tc.added || n > 1 {
				t.Fatalf("include lines: %d\n%s", n, b)
			}
			if tc.added {
				if strings.Index(string(b), camouflageInclude) < strings.LastIndex(string(b)[:strings.Index(string(b), "listen 80")], "http") {
					t.Fatalf("not inside http {}:\n%s", b)
				}
				if got := run(camouflageScript); got != 0 { // a redeploy adds nothing
					t.Fatalf("second run: exit %d", got)
				}
				if b, _ = os.ReadFile(mainConf); strings.Count(string(b), camouflageInclude) != 1 {
					t.Fatalf("added twice:\n%s", b)
				}
				run(camouflageRemove)
				b, _ = os.ReadFile(mainConf)
			}
			if strings.Join(strings.Fields(string(b)), " ") != strings.Join(strings.Fields(conf), " ") {
				t.Fatalf("main file not back as it was:\n%s", b)
			}
			left, _ := filepath.Glob(d + "/nginx/*switchyard*")
			if files, _ := filepath.Glob(d + "/nginx/conf.d/*"); len(left) > 0 || (tc.code != 0 || tc.added) && len(files) > 0 {
				t.Fatalf("left behind: %v %v", left, files)
			}
		})
	}
}

// A managed server with a running old service next to it is adoptable.
func TestDetectLegacyNextToManaged(t *testing.T) {
	for _, active := range []bool{true, false} {
		d := t.TempDir()
		for f, body := range map[string]string{
			"/etc/switchyard-relay/owner":        "abc123:4\n",
			"/usr/src/trojan/server.conf":        `{"local_port": 443, "password": ["pw1"], "ssl": {"cert": "/none", "key": "/none"}}`,
			"/usr/src/trojan/trojan":             "x",
			"/lib/systemd/system/trojan.service": "[Service]\nExecStart=" + d + "/usr/src/trojan/trojan -c x\n",
		} {
			if err := os.MkdirAll(filepath.Dir(d+f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(d+f, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		sc := detectLegacyScript
		for _, p := range []string{"/etc/switchyard-relay", "/usr/src/trojan", "/usr/local/", "/etc/systemd", "/lib/systemd", "/etc/nginx", "/root/"} {
			sc = strings.ReplaceAll(sc, " "+p, " "+d+p)
			sc = strings.ReplaceAll(sc, "="+p, "="+d+p)
		}
		code := "exit 3"
		if active {
			code = "exit 0"
		}
		c := exec.Command("bash", "-c", sc)
		c.Env = fakeBin(t, map[string]string{"systemctl": code})
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		l := ParseLegacy(string(out))
		if l.Adoptable() != active || l.Owner != "abc123:4" || active && (l.Kind != "A1" || l.Service != "trojan" || l.PasswordN != 1) {
			t.Fatalf("active=%v: %+v\n%s", active, l, out)
		}
	}
}

// A takeover cut off before the switch is undone, too, without saying that
// the old service was brought back (it never stopped).
func TestLegacyResumeMarkers(t *testing.T) {
	env := fakeBin(t, map[string]string{"systemctl": "exit 3", "sleep": "true"})
	for _, c := range []struct {
		files []string
		want  string // "" = restore.sh not run
	}{
		{nil, ""},
		{[]string{"open"}, "resumed=0"},
		{[]string{"open", "switched"}, "resumed=1"},
		{[]string{"switched"}, "resumed=1"}, // cut off under an older build
		{[]string{"open", "switched", "committed"}, ""},
	} {
		b := filepath.Join(t.TempDir(), "adopt")
		if err := os.Mkdir(b, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b, "restore.sh"), []byte("echo ran"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, f := range c.files {
			if err := os.WriteFile(filepath.Join(b, f), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		sc := strings.ReplaceAll(legacyResumeScript, adoptDir, b)
		sc = strings.ReplaceAll(sc, "rm -f /etc/systemd/system/", "true ")
		cmd := exec.Command("sh", "-c", sc)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", c.files, err, out)
		}
		ran := strings.Contains(string(out), "ran")
		if ran != (c.want != "") || (c.want != "" && !strings.Contains(string(out), c.want+"\n")) {
			t.Errorf("%v: %q", c.files, out)
		}
	}
}

func TestLegacyMarkersWritten(t *testing.T) {
	if !strings.Contains(legacyBackupScript, `touch "$b/open"`+"\necho saved") ||
		!strings.Contains(legacyRestoreScript, `rm -f "$b/open" "$b/switched" "$b/committed"`) ||
		!strings.Contains(legacyRestoreScript, `rm -rf "$b"; echo restored`) || !strings.Contains(cleanupScript, adoptDir) {
		t.Fatal("markers")
	}
	// v0.33: the agent unit from before comes back (the new one may run with
	// -report, whose report.json the restored /etc/switchyard-relay lacks)
	if !strings.Contains(legacyBackupScript, `cp -p /etc/systemd/system/switchyard-agent.service "$b/agent-unit"`) ||
		!strings.Contains(legacyRestoreScript, `cp -p "$b/agent-unit" /etc/systemd/system/switchyard-agent.service`) ||
		!strings.Contains(legacyRestoreScript, "systemctl try-restart switchyard-agent") {
		t.Fatal("agent unit not restored")
	}
	restore, etc := strings.Index(legacyRestoreScript, "systemctl try-restart switchyard-agent"), strings.Index(legacyRestoreScript, `mv /etc/switchyard-relay.adopt-new /etc/switchyard-relay`)
	if restore < etc {
		t.Fatal("agent restarted before its config was restored")
	}
}

// A takeover that fails before the switch did not stop the old service.
func TestLegacyFailedBeforeSwitch(t *testing.T) {
	now := time.Now()
	good := testCert(t, legacyDomain, now.Add(-time.Hour), now.Add(720*time.Hour), false)
	seedFails := func(cmd string) (string, int, bool) { return "", 1, cmd == seedCertScript }
	j, ex, deployed := adoptRun(t, detectA1, good, good, nil, seedFails)
	if j.Status != JobFailed || deployed || callIndex(ex, "echo restored") < 0 {
		t.Fatalf("%s %s deployed=%v", j.Status, j.Error, deployed)
	}
	if m := stepByID(j, StepLegacy).Message; !strings.Contains(m, "没有停过") || strings.Contains(m, "已恢复运行") {
		t.Fatalf("legacy step %q", m)
	}
}

// The timer restored the old service and removed the directory already.
func TestLegacyRestoreAfterTimer(t *testing.T) {
	for active, want := range map[string]string{"exit 0": "restored", "exit 3": "notrestored"} {
		sc := strings.ReplaceAll(legacyScript(legacyRestoreScript, "trojan"), adoptDir, filepath.Join(t.TempDir(), "gone"))
		sc = strings.ReplaceAll(sc, "rm -f /etc/systemd/system/", "true ")
		cmd := exec.Command("sh", "-c", sc)
		cmd.Env = fakeBin(t, map[string]string{"systemctl": `case "$1" in is-active) ` + active + `;; esac`})
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("%s: %v %q", active, err, out)
		}
	}
}
