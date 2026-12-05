package relay

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// #0: the ShadowTLS inner port is probed (TCP only, not in the firewall
// set) and repicked when another program holds it.
func TestDeployServerRepicksBusyShadowTLSInnerPort(t *testing.T) {
	sp := model.InboundSpec{Key: "shadowtls", Protocol: "shadowtls", HandshakeSite: DefaultHandshakeSite, Port: 443, InnerPort: 34567}
	NormalizeInbound(&sp)
	r := testServer([]model.InboundSpec{sp})
	r.HostKeyFingerprint = testFP

	pp := probePorts(r)
	if len(pp) != 2 || pp[1] != (PortL4{Port: 34567, TCP: true}) {
		t.Fatalf("probePorts = %+v", pp)
	}
	for _, p := range ServerPorts(r) {
		if p.Port == 34567 {
			t.Fatal("inner port leaked into the firewall set")
		}
	}

	ex := &fakeExec{priv: PrivRoot, handle: scriptedServer(map[int]bool{34567: true})}
	sec := model.ServerSecrets{}
	var final DeployResult
	j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		final, err = Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7",
			Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP, Secrets: &sec})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s %s", j.Status, j.Code, j.Error)
	}
	got := final.Spec.Inbounds[0]
	if got.InnerPort == 34567 || got.InnerPort < RandomPortMin || got.InnerPort > RandomPortMax || got.Port != 443 {
		t.Fatalf("inner port not repicked: %+v", got)
	}
	if !strings.Contains(stepByID(j, StepSystem).Message, "内部端口 34567 已被占用") {
		t.Fatalf("system %q", stepByID(j, StepSystem).Message)
	}
}

// #1: relay-only deploy with FirewallAuto=false still closes the rules
// Switchyard recorded for ports no longer used.
func TestDeployRelayOnlyFirewallOptOutClosesStale(t *testing.T) {
	base := scripted(map[string]string{"installed": SingBoxSHA256["amd64"], "fw": "ufw"})
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if strings.HasPrefix(cmd, "[ -f "+fwRecord+" ]") || strings.Contains(cmd, "[ -f "+fwRecord+" ] ||") {
			return "added=0 removed=2\n", "", 0
		}
		return base(cmd, stdin)
	}}
	r := newRelay()
	r.FirewallAuto = false
	j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		_, err := Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: r.ListenPort, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: okTCP})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s", j.Status, j.Error)
	}
	fw := stepByID(j, StepFirewall)
	if fw.Status != StepSkipped || !strings.Contains(fw.Message, "已关闭不再使用的端口") {
		t.Fatalf("firewall %+v", fw)
	}
	sawClose := false
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, "ufw allow 34127") {
			t.Fatal("opened a port although the user opted out")
		}
		if strings.Contains(c.cmd, "[ -f "+fwRecord+" ]") {
			sawClose = true
		}
	}
	if !sawClose {
		t.Fatal("close script not run")
	}
}

// #2: ACME needs TCP 443.
func TestACMERequiresTCP443(t *testing.T) {
	acme := func(proto string, port int) model.InboundSpec {
		sp := model.InboundSpec{Key: "k", Protocol: proto, Security: "tls", TLSMode: "acme", Domain: "proxy.example.com",
			ACMEEmail: "me@example.com", Port: port}
		NormalizeInbound(&sp)
		return sp
	}
	has := func(p []string) bool { return strings.Contains(strings.Join(p, "|"), "TCP 443") }
	if p := ValidateInbound(acme("trojan", 8443), true); !has(p) {
		t.Fatalf("trojan acme 8443 accepted: %v", p)
	}
	if p := ValidateInbound(acme("hysteria2", 443), true); !has(p) {
		t.Fatalf("hysteria2 acme (udp) accepted: %v", p)
	}
	if p := ValidateInbound(acme("trojan", 443), true); has(p) {
		t.Fatalf("trojan acme 443 rejected: %v", p)
	}
	naive := model.InboundSpec{Key: "k", Protocol: "naive", Security: "tls", TLSMode: "acme", Domain: "proxy.example.com",
		ACMEEmail: "me@example.com", Port: 443}
	if p := ValidateInbound(naive, true); !strings.Contains(strings.Join(p, "|"), "Naive 只支持自签名证书") {
		t.Fatalf("naive acme accepted: %v", p)
	}
	// A new ACME inbound without a port gets 443 (not an auto port).
	r := testServer([]model.InboundSpec{acme("trojan", 0)})
	AssignPorts(&r)
	if r.Inbounds[0].Port != 443 || r.Inbounds[0].PortAuto {
		t.Fatalf("acme port %+v", r.Inbounds[0])
	}
	// A busy ACME port is never moved off 443.
	spec := testServer([]model.InboundSpec{acme("trojan", 443)})
	spec.Inbounds[0].PortAuto = true
	_, err := repickPorts(context.Background(), &fakeExec{handle: scripted(nil)}, &spec,
		ProbeResult{Ports: []PortState{{Port: 443, TCP: true, BusyTCP: true}}}, false)
	if e, ok := err.(*Error); !ok || e.Code != CodePortBusy || spec.Inbounds[0].Port != 443 {
		t.Fatalf("acme repick: %v %+v", err, spec.Inbounds[0])
	}
}

// #3: ownership only excuses the transport our unit holds.
func TestPortStateBusyPerTransport(t *testing.T) {
	kv := map[string]string{"port_busy_udp_8443": "1", "port_ours_tcp_8443": "1", "port_ours_udp_8443": "0"}
	ps := parsePortLines(kv, []PortL4{{Port: 8443, UDP: true}})
	if !ps[0].Busy() || !ps[0].Ours {
		t.Fatalf("udp held by another program excused: %+v", ps[0])
	}
	kv["port_ours_udp_8443"] = "1"
	if ps := parsePortLines(kv, []PortL4{{Port: 8443, UDP: true}}); ps[0].Busy() {
		t.Fatalf("our udp socket reported busy: %+v", ps[0])
	}
}

// runFakeSS runs sc with fake systemctl (active, MainPID=100) and ss
// (tcp held by pid tcpPID, udp by udpPID; withUsers=false drops the
// process info), the config path pointed at cfg.
func runFakeSS(t *testing.T, sc string, tcpPID, udpPID int, withUsers bool, cfg string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "config.json")
	if err := os.WriteFile(conf, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	users := func(pid int) string {
		if !withUsers {
			return ""
		}
		return fmt.Sprintf(` users:(("x",pid=%d,fd=3))`, pid)
	}
	ss := fmt.Sprintf(`#!/bin/sh
case "$1" in
-ltnp) echo State; echo "LISTEN 0 4096 *:8443 *:*%s";;
-lunp) echo State; echo "UNCONN 0 0 *:8443 *:*%s";;
-ltn) echo State; echo "LISTEN 0 4096 *:8443 *:*";;
-lun) echo State; echo "UNCONN 0 0 *:8443 *:*";;
esac
`, users(tcpPID), users(udpPID))
	sysctl := `#!/bin/sh
case "$1" in
is-active) exit 0;;
show) echo MainPID=100;;
esac
`
	for name, body := range map[string]string{"ss": ss, "systemctl": sysctl} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", strings.ReplaceAll(sc, "/etc/switchyard-relay/config.json", conf))
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script: %v %s", err, out)
	}
	return parseKV(string(out))
}

func TestPortsOwnershipScripts(t *testing.T) {
	cfg := `{"inbounds":[{"type":"vless","listen_port": 8443}]}`
	// ss -p available: TCP is ours (pid 100), UDP belongs to pid 200.
	kv := runFakeSS(t, portsBusyScript([]int{8443}), 100, 200, true, cfg)
	if kv["busy_tcp_8443"] != "0" || kv["busy_udp_8443"] != "1" {
		t.Fatalf("busy script per transport: %v", kv)
	}
	extra := []PortL4{{Port: 8443, UDP: true}}
	sc := svcLines + oursLines(8443) + "echo port_ours_tcp_8443=$ot; echo port_ours_udp_8443=$ou\n"
	kv = runFakeSS(t, sc, 100, 200, true, cfg)
	kv["port_busy_udp_8443"] = "1"
	if ps := parsePortLines(kv, extra); !ps[0].Busy() || !ps[0].OursTCP || ps[0].OursUDP {
		t.Fatalf("probe ownership: %v %+v", kv, ps[0])
	}
	// No process info from ss: fall back to the config listen_port.
	kv = runFakeSS(t, portsBusyScript([]int{8443}), 100, 200, false, cfg)
	if kv["busy_tcp_8443"] != "0" || kv["busy_udp_8443"] != "0" {
		t.Fatalf("fallback: %v", kv)
	}
	kv = runFakeSS(t, portsBusyScript([]int{8443}), 100, 200, false, `{}`)
	if kv["busy_tcp_8443"] != "1" || kv["busy_udp_8443"] != "1" {
		t.Fatalf("fallback without config entry: %v", kv)
	}
	// The full probe script still parses.
	if out, err := exec.Command("sh", "-n", "-c", probeScriptPorts(0, extra)).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}
}
