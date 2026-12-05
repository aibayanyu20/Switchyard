package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

func sbBinary(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("sing-box"); err == nil {
		return p
	}
	if _, err := os.Stat("/opt/homebrew/bin/sing-box"); err == nil {
		return "/opt/homebrew/bin/sing-box"
	}
	t.Skip("sing-box not installed")
	return ""
}

func sbCheck(t *testing.T, cfg []byte) string {
	t.Helper()
	bin := sbBinary(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "check", "-c", p, "-D", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("sing-box check failed: %v\n%s\nconfig:\n%s", err, out, cfg)
	}
	return string(out)
}

func TestRelayConfigGolden(t *testing.T) {
	for _, c := range []struct {
		file string
		port int
		key  string
		ipv6 bool
	}{{"relayconfig-v4.golden", 34567, "AAAAAAAAAAAAAAAAAAAAAA==", false}, {"relayconfig-v6.golden", 20001, "BBBBBBBBBBBBBBBBBBBBBB==", true}} {
		want, err := os.ReadFile(filepath.Join("testdata", c.file))
		if err != nil {
			t.Fatal(err)
		}
		if got := RelayConfig(c.port, c.key, c.ipv6); !bytes.Equal(got, want) {
			t.Fatalf("%s: RelayConfig changed:\n%s", c.file, got)
		}
		got, err := BuildServerConfig(model.Relay{RoleRelay: true, ListenPort: c.port, Key: c.key,
			ExitAllowPrivate: false}, model.ServerSecrets{}, c.ipv6)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: relay-only BuildServerConfig differs: %v\n%s", c.file, err, got)
		}
	}
}

// allVariants covers every catalog entry and the protocol variants.
func allVariants() []model.InboundSpec {
	var out []model.InboundSpec
	port := 21000
	add := func(sp model.InboundSpec) {
		NormalizeInbound(&sp)
		sp.Port = port
		if sp.TLSMode == "acme" {
			sp.Port = 443 // ACME needs TCP 443
		}
		port++
		out = append(out, sp)
	}
	for _, e := range Catalog(true) {
		if e.ID == "trojan-domain" {
			continue // ACME on 443 as well: covered by TestMultiUserServerConfig
		}
		add(e.Preset)
	}
	vs := []model.InboundSpec{
		{Protocol: "vless", Security: "reality", Transport: "grpc"},
		{Protocol: "vless", Security: "reality", Transport: "http"},
		{Protocol: "vless", Security: "tls", Transport: "grpc"},
		{Protocol: "vless", Security: "tls", Transport: "httpupgrade"},
		{Protocol: "vless", Security: "tls", Transport: "http"},
		{Protocol: "vless", Security: "tls", Transport: "tcp", Flow: "xtls-rprx-vision"},
		{Protocol: "vless", Security: "none", Transport: "tcp"},
		{Protocol: "vless", Security: "tls", TLSMode: "acme", Domain: "proxy.example.com", ACMEEmail: "me@example.com"},
		{Protocol: "vmess", Security: "none", Transport: "tcp"},
		{Protocol: "vmess", Security: "none", Transport: "ws"},
		{Protocol: "vmess", Security: "tls", Transport: "grpc"},
		{Protocol: "vmess", Security: "tls", Transport: "tcp"},
		{Protocol: "trojan", Transport: "ws"},
		{Protocol: "trojan", Transport: "grpc"},
		{Protocol: "anytls", Security: "reality"},
		{Protocol: "snell", Version: 6},
		{Protocol: "hysteria2", Obfs: "gecko", Masquerade: "https://www.bing.com"},
		{Protocol: "hysteria2"},
		{Protocol: "tuic", Congestion: "cubic"},
	}
	for _, m := range ShadowsocksMethods {
		vs = append(vs, model.InboundSpec{Protocol: "shadowsocks", Method: m})
	}
	for _, sp := range vs {
		add(sp)
	}
	AssignKeys(out, nil)
	return out
}

func testServer(inbounds []model.InboundSpec) model.Relay {
	return model.Relay{ID: 7, Name: "东京VPS", Host: "203.0.113.9", SSHPort: 22, Inbounds: inbounds,
		FirewallAuto: true, Key: "c2VjcmV0LXBzay0xNmJ5dA=="}
}

func TestServerConfigsPassSingBoxCheck(t *testing.T) {
	all := allVariants()
	for i := 0; i < len(all); i += 24 {
		t.Run(fmt.Sprint(i), func(t *testing.T) { checkVariants(t, all[i:min(i+24, len(all))]) })
	}
}

func checkVariants(t *testing.T, list []model.InboundSpec) {
	r := testServer(list)
	AssignPorts(&r)
	if p := ValidateServer(r, true); p != nil {
		t.Fatalf("variants invalid: %v", p)
	}
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(r, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	cfg, err := BuildServerConfig(r, sec, true)
	if err != nil {
		t.Fatal(err)
	}
	out := sbCheck(t, cfg)
	if strings.Contains(strings.ToLower(out), "deprecated") {
		t.Fatalf("server config uses deprecated options:\n%s", out)
	}
	again, _ := BuildServerConfig(r, sec, true)
	if !bytes.Equal(cfg, again) {
		t.Fatal("server config not deterministic")
	}
	// relay + exit on one host: ss-in stays first and byte-identical.
	both := r
	both.RoleRelay, both.ListenPort = true, 34567
	bcfg, err := BuildServerConfig(both, sec, false)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Inbounds []map[string]any `json:"inbounds"`
		Route    struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(bcfg, &doc); err != nil || doc.Inbounds[0]["tag"] != "ss-in" {
		t.Fatalf("ss-in not first: %v", err)
	}
	if len(doc.Route.Rules) != 3 || doc.Route.Rules[1]["action"] != "resolve" || doc.Route.Rules[2]["ip_is_private"] != true {
		t.Fatalf("private rules missing: %+v", doc.Route.Rules)
	}
	// every inbound (ss-in, shadowtls detour inbounds) is guarded.
	guarded := map[string]bool{}
	for _, tg := range doc.Route.Rules[2]["inbound"].([]any) {
		guarded[tg.(string)] = true
	}
	for _, in := range doc.Inbounds {
		if !guarded[in["tag"].(string)] {
			t.Fatalf("inbound %v not covered by the private guard", in["tag"])
		}
	}
	if !guarded["ss-in"] {
		t.Fatal("ss-in not guarded")
	}
	sbCheck(t, bcfg)

	// client outbounds: one per inbound, all in one config.
	outbounds := []json.RawMessage{json.RawMessage(`{"type":"direct","tag":"direct"}`)}
	for i, sp := range r.Inbounds {
		ob, wr, err := ClientOutbound(r, sp, sec)
		if err != nil {
			t.Fatalf("%s: %v", sp.Key, err)
		}
		if err := linkparse.CheckOutbound(ob); err != nil {
			t.Fatalf("%s: CheckOutbound: %v\n%s", sp.Key, err, ob)
		}
		var m map[string]any
		_ = json.Unmarshal(ob, &m)
		tag := fmt.Sprintf("c-%d", i)
		m["tag"] = tag
		if wr != nil {
			if err := linkparse.CheckWrapper(wr); err != nil {
				t.Fatalf("%s: CheckWrapper: %v", sp.Key, err)
			}
			var w map[string]any
			_ = json.Unmarshal(wr, &w)
			w["tag"] = tag + "-stls"
			m["detour"] = tag + "-stls"
			b, _ := json.Marshal(w)
			outbounds = append(outbounds, b)
		}
		b, _ := json.Marshal(m)
		outbounds = append(outbounds, b)
	}
	ccfg, _ := json.Marshal(map[string]any{"log": map[string]any{"level": "warn"}, "outbounds": outbounds,
		"route": map[string]any{"final": "direct"}})
	if out := sbCheck(t, ccfg); strings.Contains(strings.ToLower(out), "deprecated") {
		t.Fatalf("client config uses deprecated options:\n%s", out)
	}
}

func TestMaterial(t *testing.T) {
	priv, pub, err := NewRealityKeypair()
	if err != nil || len(priv) != 43 || len(pub) != 43 {
		t.Fatalf("keypair %q %q %v", priv, pub, err)
	}
	if got, _ := RealityPublicKey(priv); got != pub {
		t.Fatal("public key derivation mismatch")
	}
	if id := NewShortID(); len(id) != 16 {
		t.Fatal(id)
	}
	for _, m := range ShadowsocksMethods {
		if !validSSKey(m, NewSS2022Key(m)) {
			t.Fatalf("bad key for %s", m)
		}
	}
	c, err := NewServerCert([]string{CertDNSName, "203.0.113.9"}, NaiveCertValidity, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode([]byte(c.CertPEM))
	x, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(x.RawSubjectPublicKeyInfo)
	if base64.StdEncoding.EncodeToString(sum[:]) != c.SPKI {
		t.Fatal("SPKI pin mismatch")
	}
	if len(x.IPAddresses) != 1 || x.DNSNames[0] != CertDNSName || x.NotAfter.Sub(x.NotBefore) > 200*24*time.Hour {
		t.Fatalf("cert %v %v %v", x.IPAddresses, x.DNSNames, x.NotAfter)
	}
	// renew keeps the key (pin) and extends validity
	r, err := renewCert(c, []string{CertDNSName}, NaiveCertValidity, time.Now().Add(100*24*time.Hour))
	if err != nil || r.SPKI != c.SPKI || !r.NotAfter.After(c.NotAfter) {
		t.Fatalf("renew %v", err)
	}
}

func TestEnsureMaterialLifecycle(t *testing.T) {
	r := testServer([]model.InboundSpec{{Key: "vless-reality", Protocol: "vless", Security: "reality", Port: 443, RealityTarget: "www.microsoft.com"},
		{Key: "naive", Protocol: "naive", Security: "tls", Port: 8443}})
	sec := model.ServerSecrets{}
	now := time.Now()
	if ch, err := EnsureMaterial(r, &sec, now, true); err != nil || !ch {
		t.Fatal(err)
	}
	keep := sec.Inbounds["vless-reality"]
	if ch, _ := EnsureMaterial(r, &sec, now, true); ch {
		t.Fatal("second run changed material")
	}
	// naive renew below 30 days
	if ch, _ := EnsureMaterial(r, &sec, now.Add(155*24*time.Hour), false); !ch {
		t.Fatal("naive cert not renewed")
	}
	r.Inbounds = r.Inbounds[:1]
	if ch, _ := EnsureMaterial(r, &sec, now, true); !ch || sec.NaiveCert != nil || len(sec.Inbounds) != 1 {
		t.Fatal("prune failed")
	}
	if sec.Inbounds["vless-reality"] != keep {
		t.Fatal("existing material regenerated")
	}
	s, _ := NewSealer("")
	blob, _ := s.SealSecrets(7, sec)
	if _, err := s.OpenSecrets(8, blob); err == nil {
		t.Fatal("AAD not bound to the server id")
	}
	if got, err := s.OpenSecrets(7, blob); err != nil || got.Inbounds["vless-reality"] != keep {
		t.Fatal(err)
	}
	vals := SecretValues(sec)
	if len(vals) < 3 {
		t.Fatal(vals)
	}
}

func TestValidateServer(t *testing.T) {
	bad := []model.InboundSpec{
		{Key: "a", Protocol: "vless", Security: "tls", Transport: "ws", Flow: "xtls-rprx-vision", Port: 1000, Path: "/x"},
		{Key: "b", Protocol: "vmess", Security: "none", Transport: "grpc", ServiceName: "x", Port: 1001},
		{Key: "c", Protocol: "vless", Security: "reality", RealityTarget: "1.2.3.4", Port: 1002},
		{Key: "d", Protocol: "hysteria2", Security: "tls", Port: 22},
		{Key: "e", Protocol: "shadowsocks", Method: "rc4-md5", Port: 1003},
	}
	p := ValidateServer(testServer(bad), true)
	for _, want := range []string{"Vision", "VMess + gRPC", "伪装网站", "SSH 端口", "加密方式"} {
		if !strings.Contains(strings.Join(p, "\n"), want) {
			t.Fatalf("missing %q in %v", want, p)
		}
	}
	conflict := []model.InboundSpec{{Key: "a", Protocol: "hysteria2", Security: "tls", Port: 443},
		{Key: "b", Protocol: "vless", Security: "reality", RealityTarget: "www.apple.com", Port: 443}}
	if p := ValidateServer(testServer(conflict), true); p != nil {
		t.Fatalf("tcp/udp on 443 must not conflict: %v", p)
	}
	conflict = append(conflict, model.InboundSpec{Key: "c", Protocol: "shadowsocks", Method: "aes-128-gcm", Port: 443})
	if p := ValidateServer(testServer(conflict), true); len(p) != 2 {
		t.Fatalf("want tcp+udp conflicts: %v", p)
	}
	if p := ValidateServer(testServer([]model.InboundSpec{{Key: "n", Protocol: "naive", Security: "tls", Port: 9}}), false); p == nil {
		t.Fatal("naive must be gated")
	}
}

func TestServerScriptsSyntax(t *testing.T) {
	set := []PortL4{{Port: 443, TCP: true, UDP: true}, {Port: 8443, TCP: true}}
	for name, sc := range map[string]string{
		"probe":     probeScriptPorts(20000, set),
		"probe0":    probeScriptPorts(0, set),
		"busy":      portsBusyScript([]int{1, 2}),
		"reality":   realityProbeScript,
		"service":   serverServiceScript([]int{443}, []int{443}, ""),
		"ufw":       firewallSetScript("ufw", set),
		"firewalld": firewallSetScript("firewalld", set),
		"fwclose":   firewallCloseScript(set),
		"fwclose0":  firewallCloseScript(nil),
	} {
		if out, err := exec.Command("sh", "-n", "-c", sc).CombinedOutput(); err != nil {
			t.Fatalf("%s: sh -n: %v %s\n%s", name, err, out, sc)
		}
	}
	if probeScriptPorts(1234, nil) != probeScript(1234) {
		t.Fatal("probe without extra ports changed")
	}
	if !strings.Contains(unitFileFor(true), "AmbientCapabilities=CAP_NET_BIND_SERVICE\n") ||
		!strings.Contains(unitFileFor(true), "CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n") || unitFileFor(false) != unitFile {
		t.Fatal("unit capability variant")
	}
	// Hostnames never reach the reality script text.
	if strings.Contains(realityProbeScript, "microsoft") {
		t.Fatal("hostname interpolated")
	}
}

// TestFirewallKeepSet runs the ufw script against a fake ufw: a second
// deploy with a changed set keeps the still-wanted rule and removes only
// the recorded rule that is gone.
func TestFirewallKeepSet(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	_ = os.Mkdir(bin, 0o755)
	log := filepath.Join(dir, "ufw.log")
	fake := "#!/bin/sh\necho \"$@\" >> " + log + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "ufw"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "firewall")
	run := func(set []PortL4) string {
		sc := strings.ReplaceAll(firewallSetScript("ufw", set), fwRecord, rec)
		cmd := exec.Command("sh", "-c", sc)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	run([]PortL4{{Port: 443, TCP: true}, {Port: 31000, TCP: true, UDP: true}})
	b, _ := os.ReadFile(rec)
	if string(b) != "ufw 31000/tcp\nufw 31000/udp\nufw 443/tcp\n" {
		t.Fatalf("record after first deploy: %q", b)
	}
	out := run([]PortL4{{Port: 443, TCP: true}, {Port: 443, UDP: true}})
	b, _ = os.ReadFile(rec)
	if string(b) != "ufw 443/tcp\nufw 443/udp\n" || !strings.Contains(out, "removed=2") {
		t.Fatalf("record after second deploy: %q (%s)", b, out)
	}
	l, _ := os.ReadFile(log)
	if !strings.Contains(string(l), "delete allow 31000/tcp") || strings.Contains(string(l), "delete allow 443") {
		t.Fatalf("ufw calls: %s", l)
	}
	// FirewallAuto off: only recorded rules outside the set are closed,
	// nothing is opened.
	sc := strings.ReplaceAll(firewallCloseScript([]PortL4{{Port: 443, TCP: true}, {Port: 8443, TCP: true}}), fwRecord, rec)
	cmd := exec.Command("sh", "-c", sc)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "removed=1") {
		t.Fatalf("close: %v %s", err, out)
	}
	b, _ = os.ReadFile(rec)
	l, _ = os.ReadFile(log)
	if string(b) != "ufw 443/tcp\n" || !strings.Contains(string(l), "delete allow 443/udp") || strings.Contains(string(l), "allow 8443") {
		t.Fatalf("after close: %q\n%s", b, l)
	}
}

// scriptedServer answers a healthy server; busy lists ports reported busy
// by the probe (tcp).
func scriptedServer(busy map[int]bool) func(cmd, stdin string) (string, string, int) {
	base := scripted(nil)
	return func(cmd, stdin string) (string, string, int) {
		switch {
		case strings.Contains(cmd, "echo kernel="):
			var b strings.Builder
			b.WriteString(probeOut(map[string]string{"port_busy": "", "port_ours": ""}))
			for p := range busy {
				fmt.Fprintf(&b, "port_busy_tcp_%d=1\nport_busy_udp_%d=1\n", p, p)
			}
			return b.String(), "", 0
		case strings.Contains(cmd, "echo busy_tcp_"):
			return "", "", 0
		case strings.Contains(cmd, "reality_$i"):
			return "reality_0=ok\nreality_ms_0=12\n", "", 0
		}
		return base(cmd, stdin)
	}
}

func TestDeployServer(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scriptedServer(map[int]bool{21000: true})}
	cache := seededCache(t)
	js := NewJobStore()
	r := testServer([]model.InboundSpec{
		{Key: "vless-reality", Protocol: "vless", Security: "reality", Transport: "tcp", Flow: "xtls-rprx-vision", Port: 443, RealityTarget: "www.microsoft.com"},
		{Key: "ss2022", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 21000, PortAuto: true},
		{Key: "hysteria2", Protocol: "hysteria2", Security: "tls", TLSMode: "self", Obfs: "salamander", Port: 443},
	})
	r.HostKeyFingerprint = testFP
	sec := model.ServerSecrets{}
	var saved, deployed, noded bool
	var final DeployResult
	j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		final, err = Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw-secret"},
			BinarySource: SourceAuto, Owner: "abc:7", Cache: cache, Dialer: &fakeDialer{ex: ex, fp: testFP},
			DialTCP: okTCP, Secrets: &sec, Hooks: ServerHooks{
				SaveSecrets: func(context.Context, model.ServerSecrets) error { saved = true; return nil },
				Deployed:    func(context.Context, DeployResult) error { deployed = true; return nil },
				Nodes: func(_ context.Context, res DeployResult, _ model.ServerSecrets) (map[string]int64, string, error) {
					noded = true
					return map[string]int64{"vless-reality": 1, "ss2022": 2, "hysteria2": 3}, "新增 3 个节点", nil
				},
				Delays: func(context.Context, DeployResult, map[string]int64) (map[string]int, map[string]string, int, bool) {
					return map[string]int{"vless-reality": 50, "ss2022": 40, "hysteria2": -1}, map[string]string{"hysteria2": "timeout"}, -1, false
				},
			}})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s %s", j.Status, j.Code, j.Error)
	}
	var order []string
	for _, s := range j.Steps {
		order = append(order, s.ID+":"+string(s.Status))
	}
	want := "connect:done system:warn binary:done upload:done material:done config:done service:done firewall:skipped nodes:done verify:warn"
	if strings.Join(order, " ") != want {
		t.Fatalf("steps = %s", strings.Join(order, " "))
	}
	if !saved || !deployed || !noded {
		t.Fatal("hooks not called")
	}
	for _, sp := range final.Spec.Inbounds {
		if sp.Key == "ss2022" && sp.Port == 21000 {
			t.Fatal("busy auto port not re-picked")
		}
	}
	if !strings.Contains(stepByID(j, StepVerify).Message, "2/3") {
		t.Fatalf("verify %q", stepByID(j, StepVerify).Message)
	}
	// unit with CAP for port 443, secrets only via stdin
	sawCap := false
	for _, c := range ex.calls {
		for _, v := range SecretValues(sec) {
			if strings.Contains(c.cmd, v) || strings.Contains(string(j.Result), v) {
				t.Fatal("secret leaked into a command or the result")
			}
		}
		if strings.Contains(c.stdin, "AmbientCapabilities=CAP_NET_BIND_SERVICE") {
			sawCap = true
		}
	}
	if !sawCap {
		t.Fatal("low port without CAP_NET_BIND_SERVICE")
	}

	// explicit busy port: error, no re-pick
	r.Inbounds[1].PortAuto = false
	r.Inbounds[1].Port = 21000
	j = runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7",
			Cache: cache, Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP, Secrets: &sec})
		return err
	})
	if j.Status != JobFailed || j.Code != CodePortBusy {
		t.Fatalf("explicit busy: %s %s", j.Status, j.Code)
	}

	// nothing reachable → unreachable_port with the security-group list
	ex2 := &fakeExec{priv: PrivRoot, handle: scriptedServer(nil)}
	j = runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7",
			Cache: cache, Dialer: &fakeDialer{ex: ex2, fp: testFP}, Secrets: &sec,
			DialTCP: func(string, time.Duration) error { return fmt.Errorf("refused") },
			Hooks: ServerHooks{Delays: func(context.Context, DeployResult, map[string]int64) (map[string]int, map[string]string, int, bool) {
				return map[string]int{}, nil, -1, false
			}}})
		return err
	})
	if j.Code != CodeUnreachablePort || !strings.Contains(j.Hint, "TCP/UDP 443") {
		t.Fatalf("unreachable: %s %q", j.Code, j.Hint)
	}
}

// Logged in to through another server, nodes through a relay: nothing is
// dialled from here, the delays decide.
func TestDeployServerChained(t *testing.T) {
	two, one := int64(2), int64(1)
	run := func(via *int64, delays map[string]int, skipped bool) (Job, []string) {
		r := testServer([]model.InboundSpec{{Key: "ss2022", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 21000}})
		r.HostKeyFingerprint, r.SSHViaID, r.ViaRelayID = testFP, &two, via
		var dialed []string
		sec := model.ServerSecrets{}
		ex := &fakeExec{priv: PrivRoot, handle: scriptedServer(nil)}
		j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
			_, err := Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7",
				Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP}, Secrets: &sec, ViaRelayHost: "203.0.113.1",
				DialTCP: func(a string, _ time.Duration) error { dialed = append(dialed, a); return fmt.Errorf("timeout") },
				Hooks: ServerHooks{Delays: func(context.Context, DeployResult, map[string]int64) (map[string]int, map[string]string, int, bool) {
					return delays, nil, -1, skipped
				}}})
			return err
		})
		return j, dialed
	}
	j, dialed := run(&one, map[string]int{"ss2022": 80}, false)
	if j.Status != JobSucceeded || len(dialed) != 0 || !strings.Contains(string(j.Result), `"tcpOk":true`) || !strings.Contains(string(j.Result), `"tcpOk":null`) {
		t.Fatalf("works through the relay: %s %s dialed %v %s", j.Status, j.Error, dialed, j.Result)
	}
	if j, _ = run(&one, nil, true); j.Status != JobSucceeded {
		t.Fatalf("sing-box off: %s %s", j.Status, j.Error)
	}
	if j, _ = run(&one, map[string]int{"ss2022": -1}, false); j.Code != CodeChainUnreachable || strings.Contains(j.Error, "可以直连") || !strings.Contains(j.Hint, "203.0.113.1") {
		t.Fatalf("relay cannot reach it: %s %q %q", j.Code, j.Error, j.Hint)
	}
	// nodes dialled directly: say what to change
	if j, _ = run(nil, map[string]int{"ss2022": -1}, false); j.Code != CodeUnreachablePort || !strings.Contains(j.Hint, "经过哪台中转") {
		t.Fatalf("direct nodes: %s %q", j.Code, j.Hint)
	}
}
