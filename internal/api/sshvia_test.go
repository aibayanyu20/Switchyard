package api

import (
	"context"
	"strings"
	"testing"

	"switchyard/internal/relay"
)

// 连接方式: every SSH login of a server goes through the chosen one (its
// saved login, read at the time), never directly; bad choices are refused.
func TestSSHVia(t *testing.T) {
	e, d := newRelayEnv(t)
	last := func() relay.Target {
		t.Helper()
		d.mu.Lock()
		defer d.mu.Unlock()
		if len(d.tgts) == 0 {
			t.Fatal("no login")
		}
		return d.tgts[len(d.tgts)-1]
	}
	mk := func(name, host string, extra map[string]any) relayView {
		t.Helper()
		b := map[string]any{"name": name, "host": host, "hostKeyFingerprint": apiTestFP, "saveCredentials": true,
			"credentials": map[string]any{"password": name + "-pw"}}
		for k, v := range extra {
			b[k] = v
		}
		var rj relayJSON
		e.mustStatus(e.do("POST", "/api/relays", b), 200).json(t, &rj)
		return rj.Relay
	}
	refuse := func(method, path string, body map[string]any, want string) {
		t.Helper()
		if r := e.do(method, path, body); r.status != 400 || !strings.Contains(string(r.body), want) {
			t.Fatalf("%v: %d %s, want %q", body, r.status, r.body, want)
		}
	}
	tw := mk("台湾", "203.0.113.1", nil)
	bare := mk("无凭据", "203.0.113.2", map[string]any{"saveCredentials": false})

	// probe: the choice of the form, before anything is saved
	probe := map[string]any{"host": "nat.example.invalid", "sshPort": 17007, "credentials": map[string]any{"password": "nat-pw"}, "sshViaId": tw.ID}
	e.mustStatus(e.do("POST", "/api/servers/probe", probe), 200)
	if g := last(); g.Host != "nat.example.invalid" || g.Via == nil || g.Via.Name != "台湾" || g.Via.Target.Host != "203.0.113.1" ||
		g.Via.Credentials.Password != "台湾-pw" || g.Via.Fingerprint != apiTestFP {
		t.Fatalf("probe target %+v via %+v", g, g.Via)
	}
	for id, want := range map[any]string{bare.ID: "没有保存 SSH 凭据", 999: "不存在", "x": "sshViaId"} {
		probe["sshViaId"] = id
		refuse("POST", "/api/servers/probe", probe, want)
	}

	nat := mk("NAT", "nat.example.invalid", map[string]any{"sshPort": 17007, "sshViaId": tw.ID})
	if nat.SSHViaID == nil || *nat.SSHViaID != tw.ID || nat.SSHViaName != "台湾" {
		t.Fatalf("created %v %q", nat.SSHViaID, nat.SSHViaName)
	}
	natPath, twPath := "/api/relays/"+itoa(nat.ID), "/api/relays/"+itoa(tw.ID)

	// one hop, not through itself
	refuse("POST", "/api/relays", map[string]any{"host": "203.0.113.9", "hostKeyFingerprint": apiTestFP, "sshViaId": nat.ID}, "它自己也要经由别的服务器连接")
	refuse("PUT", twPath, map[string]any{"sshViaId": bare.ID}, "NAT 经由这台连接")
	refuse("PUT", "/api/relays/"+itoa(bare.ID), map[string]any{"sshViaId": bare.ID}, "不能经由自己连接")

	// a probe, a job and the usage export use the stored choice
	e.mustStatus(e.do("POST", "/api/servers/probe", map[string]any{"relayId": nat.ID}), 200)
	if g := last(); g.Via == nil || g.Via.Name != "台湾" {
		t.Fatalf("stored choice not used: %+v", g)
	}
	// the jump's login is read when it is needed
	e.mustStatus(e.do("PUT", twPath, map[string]any{"saveCredentials": true, "credentials": map[string]any{"password": "changed"}}), 200)
	var jj jobJSON
	e.mustStatus(e.do("POST", natPath+"/uninstall", map[string]any{}), 202).json(t, &jj)
	j := e.waitJob(jj.Job.ID)
	if g := last(); g.Via == nil || g.Via.Credentials.Password != "changed" {
		t.Fatalf("uninstall %s: %+v", j.Status, g.Via)
	}
	if len(j.Steps) == 0 || !strings.Contains(j.Steps[0].Message, "经由「台湾」") || strings.Contains(mustJSON(j), "changed") {
		t.Fatalf("job %s", mustJSON(j))
	}
	rl, err := e.st.GetRelay(context.Background(), nat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.dialerFor(context.Background(), rl).Dial(context.Background(), relay.Target{Host: rl.Host}, relay.Credentials{}, ""); err != nil || last().Via == nil {
		t.Fatalf("dial %v", err)
	}

	// an unrelated edit keeps everything; changing only the way in keeps the login
	var rj relayJSON
	e.mustStatus(e.do("PUT", natPath, map[string]any{"name": "NAT2"}), 200).json(t, &rj)
	if rj.Relay.SSHViaID == nil || !rj.Relay.HasCredentials {
		t.Fatalf("rename %+v", rj.Relay)
	}

	// in use: not deletable
	if r := e.do("DELETE", twPath, nil); r.status != 409 || !strings.Contains(string(r.body), "连接方式") {
		t.Fatalf("delete %d %s", r.status, r.body)
	}
	if err := e.st.DeleteRelay(context.Background(), tw.ID, true); err == nil || !strings.Contains(err.Error(), "连接方式") {
		t.Fatalf("store delete %v", err)
	}

	// without the jump's login: its own error, and no direct login
	e.mustStatus(e.do("PUT", twPath, map[string]any{"saveCredentials": false}), 200)
	d.mu.Lock()
	n := len(d.tgts)
	d.mu.Unlock()
	r := e.mustStatus(e.do("POST", "/api/servers/probe", map[string]any{"relayId": nat.ID}), 200)
	if !strings.Contains(string(r.body), `"ssh_via"`) || !strings.Contains(string(r.body), "没有保存 SSH 凭据") || len(d.tgts) != n {
		t.Fatalf("unusable jump: %s", r.body)
	}
	// still editable, and back to a direct login
	e.mustStatus(e.do("PUT", natPath, map[string]any{"name": "NAT3", "sshViaId": tw.ID}), 200)
	rj = relayJSON{}
	e.mustStatus(e.do("PUT", natPath, map[string]any{"sshViaId": nil}), 200).json(t, &rj)
	if rj.Relay.SSHViaID != nil || rj.Relay.SSHViaName != "" || !rj.Relay.HasCredentials || rj.Relay.HostKeyFingerprint != apiTestFP {
		t.Fatalf("direct again %+v", rj.Relay)
	}
	e.mustStatus(e.do("POST", "/api/servers/probe", map[string]any{"relayId": nat.ID}), 200)
	if last().Via != nil {
		t.Fatal("still through the other server")
	}
	e.mustStatus(e.do("DELETE", twPath, nil), 200)
}
