package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

func natServer(ports []model.NATPort, ids ...string) model.Relay {
	r := testServer(nil)
	r.Host, r.SSHPort, r.NATPorts = "nat.example.com", 30000, ports
	for _, id := range ids {
		sp, _ := ApplyPreset(id, model.InboundSpec{}, true)
		sp.Port = 0
		NormalizeInbound(&sp)
		r.Inbounds = append(r.Inbounds, sp)
	}
	AssignKeys(r.Inbounds, ids)
	return r
}

func TestNATAssignPorts(t *testing.T) {
	// 30000 is SSH, 22 is sshd: never given to a service
	ports := []model.NATPort{{Public: 30000, Local: 22}, {Public: 30001, Local: 443}, {Public: 30002, Local: 30002}, {Public: 30003, Local: 30003}}
	r := natServer(ports, "vless-reality", "hysteria2")
	r.RoleRelay = true
	AssignPorts(&r)
	if p := ValidateServer(r, true); p != nil {
		t.Fatalf("valid: %v", p)
	}
	if r.ListenPort != 30002 || r.Inbounds[0].Port != 443 || r.Inbounds[1].Port != 30003 || !r.Inbounds[0].PortAuto {
		t.Fatalf("ports: relay %d %+v", r.ListenPort, r.Inbounds)
	}
	if got := SecurityGroupText(r); got != "外网 30002 → 内网 30002（TCP+UDP）、外网 30001 → 内网 443（TCP）、外网 30003 → 内网 30003（UDP）" {
		t.Fatal(got)
	}

	// one port: a TCP and a UDP protocol share it, a third one does not fit
	one := []model.NATPort{{Public: 30001, Local: 30001}}
	r = natServer(one, "vless-reality", "hysteria2")
	AssignPorts(&r)
	if p := ValidateServer(r, true); p != nil || r.Inbounds[0].Port != 30001 || r.Inbounds[1].Port != 30001 {
		t.Fatalf("shared: %v %+v", p, r.Inbounds)
	}
	r = natServer(one, "vless-reality", "hysteria2", "ss2022")
	AssignPorts(&r)
	if p := ValidateServer(r, true); len(p) != 1 || !strings.Contains(p[0], "不够用") {
		t.Fatalf("too few: %v", p)
	}
	// unmapped and SSH ports
	r = natServer(one, "vless-reality")
	for port, want := range map[int]string{443: "不在这台 NAT 机器", 22: "SSH"} {
		r.Inbounds[0].Port = port
		if p := ValidateServer(r, true); len(p) != 1 || !strings.Contains(p[0], want) {
			t.Fatalf("%d: %v", port, p)
		}
	}
	// the certificate needs public 443 → local 443
	acme := func(list ...model.NATPort) []string {
		r := natServer(list, "trojan-domain")
		r.Inbounds[0].Domain, r.Inbounds[0].ACMEEmail = "a.example.com", "a@example.com"
		AssignPorts(&r)
		return ValidateServer(r, true)
	}
	if p := acme(model.NATPort{Public: 30001, Local: 443}); len(p) != 1 || !strings.Contains(p[0], "外网 443") {
		t.Fatalf("acme: %v", p)
	}
	if p := acme(model.NATPort{Public: 443, Local: 443}); p != nil {
		t.Fatalf("acme 443: %v", p)
	}
	// the list itself
	for _, bad := range [][]model.NATPort{{{Public: 0, Local: 1}}, {{Public: 5, Local: 70000}}, {{Public: 5, Local: 5}, {Public: 5, Local: 6}}, {{Public: 5, Local: 5}, {Public: 6, Local: 5}}} {
		if len(ValidateNATPorts(bad)) != 1 {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestNATClientPortAndHash(t *testing.T) {
	for _, id := range []string{"vless-reality", "shadowtls"} {
		r := natServer([]model.NATPort{{Public: 30001, Local: 8443}}, id)
		AssignPorts(&r)
		sec := model.ServerSecrets{}
		if _, err := EnsureMaterial(r, &sec, time.Now(), true); err != nil {
			t.Fatal(err)
		}
		ob, wr, err := ClientOutbound(r, r.Inbounds[0], sec)
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range []json.RawMessage{ob, wr} {
			if raw != nil && !strings.Contains(string(raw), `"server_port":30001`) {
				t.Fatalf("client port: %s", raw)
			}
		}
		cfg, err := BuildServerConfig(r, sec, false)
		if err != nil || !strings.Contains(string(cfg), `"listen_port": 8443`) || strings.Contains(string(cfg), "30001") {
			t.Fatalf("server config: %v\n%s", err, cfg)
		}
		// a new public port changes the nodes; unused and 1:1 forwards do not
		h := SpecHash(r)
		r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30009, Local: 9})
		if SpecHash(r) != h {
			t.Fatal("unused forward changed the hash")
		}
		r.NATPorts[0].Public = 30002
		if SpecHash(r) == h {
			t.Fatal("public port not in the hash")
		}
		plain := r
		plain.NATPorts = nil
		r.NATPorts = []model.NATPort{{Public: 8443, Local: 8443}}
		if SpecHash(r) != SpecHash(plain) {
			t.Fatal("1:1 forward must keep the hash")
		}
	}
}

// A NAT deploy re-picks busy ports from the list only, listens on local
// ports and is verified on the public ones.
func TestNATDeploy(t *testing.T) {
	js := NewJobStore()
	ports := []model.NATPort{{Public: 30001, Local: 8001}, {Public: 30002, Local: 8002}, {Public: 30003, Local: 8003}}
	r := natServer(ports, "vless-reality")
	AssignPorts(&r)
	r.HostKeyFingerprint = testFP
	ex := &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		if strings.Contains(cmd, "echo busy_tcp_") {
			return "busy_tcp_8002=1\n", "", 0
		}
		return scriptedServer(map[int]bool{8001: true})(cmd, stdin)
	}}
	var mu sync.Mutex
	var dialed []string
	run := func(reach bool) (Job, DeployResult) {
		var res DeployResult
		j := runJob(t, js, KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
			var err error
			res, err = Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw"}, Owner: "abc:7",
				Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP}, Secrets: &model.ServerSecrets{},
				DialTCP: func(a string, _ time.Duration) error {
					mu.Lock()
					defer mu.Unlock()
					dialed = append(dialed, a)
					if !reach {
						return fmt.Errorf("refused")
					}
					return nil
				},
				Hooks: ServerHooks{Delays: func(context.Context, DeployResult, map[string]int64) (map[string]int, map[string]string, int, bool) {
					if reach {
						return map[string]int{"vless-reality": 30}, nil, -1, false
					}
					return map[string]int{}, nil, -1, false
				}}})
			return err
		})
		return j, res
	}
	j, res := run(true)
	if j.Status != JobSucceeded || res.Spec.Inbounds[0].Port != 8003 || res.Inbounds[0].Port != 30003 {
		t.Fatalf("%s %s: %+v", j.Status, j.Error, res)
	}
	if len(dialed) != 1 || dialed[0] != "nat.example.com:30003" {
		t.Fatalf("dialed %v", dialed)
	}
	if j, _ = run(false); j.Code != CodeUnreachablePort || !strings.Contains(j.Hint, "外网 30003 → 内网 8003（TCP）") {
		t.Fatalf("unreachable %s %q", j.Code, j.Hint)
	}
	// every listed port busy
	r.NATPorts = ports[:2]
	if j, _ = run(true); j.Code != CodePortBusy || !strings.Contains(j.Error, "都被占用") {
		t.Fatalf("exhausted %s %q", j.Code, j.Error)
	}
}

func TestNATRelayOnlyRepick(t *testing.T) {
	ex := &fakeExec{priv: PrivRoot, handle: scripted(map[string]string{"port_busy": "1", "installed": SingBoxSHA256["amd64"]})}
	r := newRelay()
	r.ListenPort = 8001
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 8001}, {Public: 30002, Local: 8002}}
	var got DeployResult
	var addr string
	j := runJob(t, NewJobStore(), KindDeploy, DeploySteps(), func(ctx context.Context, run *Run) error {
		var err error
		got, err = Deploy(ctx, run, DeployRequest{Relay: r, ListenPort: 8001, Owner: "abc:3",
			Dialer: &fakeDialer{ex: ex, fp: testFP}, DialTCP: func(a string, _ time.Duration) error { addr = a; return nil }})
		return err
	})
	if j.Status != JobSucceeded || got.ListenPort != 8002 || !strings.HasSuffix(addr, ":30002") {
		t.Fatalf("%s port %d dialed %s", j.Status, got.ListenPort, addr)
	}
}
