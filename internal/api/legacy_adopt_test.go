package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

func adoptEnv(t *testing.T) (*testEnv, *v10Exec, relayView) {
	t.Helper()
	e := newAuthedEnv(t)
	pws := base64.StdEncoding.EncodeToString([]byte("old-pass-1\nold-pass-2"))
	ex := &v10Exec{detect: "legacy=A1\ndomain=t.example.com\nport=443\npasswords_b64=" + pws + "\ncert_path=\nkey_path=\ncert_not_after=\nservice=trojan\nwebroot=/usr/share/nginx/html\ndownload_dir=\nowner=\ndetails=trojan-gfw\n"}
	e.srv.dialer = &v10Dialer{ex: ex}
	srv := e.mkServer(map[string]any{"name": "老机器", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	return e, ex, srv
}

// adoptExec is a v10Exec on which a takeover gets as far as the certificate
// check, which finds none.
type adoptExec struct{ *v10Exec }

func (f adoptExec) Run(ctx context.Context, cmd string, stdin io.Reader, root bool) (string, string, int, error) {
	out, errOut, code, err := f.v10Exec.Run(ctx, cmd, stdin, root)
	switch {
	case strings.Contains(cmd, "echo saved"):
		out = "held=1\nbackup=/var/backups/trojan-adopt-1.tgz\nsaved\n"
	case strings.Contains(cmd, "echo restored"):
		out = "restored\n"
	}
	return out, errOut, code, err
}

type adoptDialer struct{ ex *v10Exec }

func (d adoptDialer) Dial(context.Context, relay.Target, relay.Credentials, string) (relay.Executor, string, error) {
	return adoptExec{d.ex}, apiTestFP, nil
}

// #16: repeating the adopt apply (e.g. after a failed deploy) must not
// create duplicate 旧客户端 subscribers carrying the same passwords.
func TestAdoptApplyIdempotent(t *testing.T) {
	e, _, srv := adoptEnv(t)
	body := map[string]any{"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"}
	var out map[string]any
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), body), 200).json(t, &out)
	if c, _ := out["created"].([]any); len(c) != 2 {
		t.Fatalf("%+v", out)
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), body), 200).json(t, &out)
	if c, _ := out["created"].([]any); len(c) != 0 || out["existing"] != float64(2) {
		t.Fatalf("second apply: %+v", out)
	}
	subs, _ := e.st.ListSubscribers(context.Background())
	if len(subs) != 2 {
		t.Fatalf("duplicates: %d subscribers", len(subs))
	}
}

// #13: an adoption deploy that gets no working certificate is rolled back to
// the old service, so the server must not stay marked deployed.
func TestAdoptFailedNotMarkedDeployed(t *testing.T) {
	defer func(d time.Duration) { relay.AdoptCertWait = d }(relay.AdoptCertWait)
	relay.AdoptCertWait = 10 * time.Millisecond
	e, ex, srv := adoptEnv(t)
	e.srv.dialer = adoptDialer{ex}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"}), 200)
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "binarySource": "remote", "adoptLegacy": true}), 202).json(t, &jj)
	job := e.waitJob(jj.Job.ID)
	if b, _ := json.Marshal(job); job.Code != relay.CodeACMEFailed {
		t.Fatalf("expected a certificate failure: %s", b)
	}
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
	rl, _ := e.st.GetRelay(context.Background(), srv.ID)
	if rl.DeployedAt != nil || rl.DeployedHash != "" || rl.Status != model.RelayFailed || !strings.Contains(rl.StatusMessage, "接管失败") {
		t.Fatalf("still marked deployed: at=%v hash=%q status=%s msg=%q", rl.DeployedAt, rl.DeployedHash, rl.Status, rl.StatusMessage)
	}
	restored := false
	ex.mu.Lock()
	for _, c := range ex.cmds {
		restored = restored || strings.Contains(c, "echo restored")
	}
	ex.mu.Unlock()
	if !restored {
		t.Fatal("old service not restored")
	}
}

// Another protocol planned on TCP 443 makes room for the old clients, and
// the keys of the server's protocols stay.
func TestAdoptMoves443(t *testing.T) {
	e, _, _ := adoptEnv(t)
	srv := e.mkServer(map[string]any{"name": "向导", "host": "127.0.0.2", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": 443}, {"catalogId": "hysteria2", "port": 443}}})
	before, _ := e.st.GetRelay(context.Background(), srv.ID)
	sec, err := e.srv.sealer.OpenSecrets(srv.ID, before.InboundSecrets)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"}), 200).json(t, &out)
	if m, _ := out["moved"].([]any); len(m) != 1 {
		t.Fatalf("%+v", out)
	}
	rl, _ := e.st.GetRelay(context.Background(), srv.ID)
	ports := map[string]int{}
	for _, sp := range rl.Inbounds {
		ports[sp.Protocol] = sp.Port
	}
	if ports["trojan"] != 443 || ports["hysteria2"] != 443 || ports["vless"] < 1024 {
		t.Fatalf("%v", ports)
	}
	now, err := e.srv.sealer.OpenSecrets(srv.ID, rl.InboundSecrets)
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range before.Inbounds {
		a, _ := json.Marshal(sec.Inbounds[sp.Key])
		b, _ := json.Marshal(now.Inbounds[sp.Key])
		if string(a) != string(b) {
			t.Fatalf("keys of %s changed", sp.Key)
		}
	}
}

func TestDetectLegacyWithoutRecord(t *testing.T) {
	e, ex, _ := adoptEnv(t)
	body := map[string]any{"host": "127.0.0.3", "credentials": map[string]string{"password": "pw"}, "hostKeyFingerprint": apiTestFP}
	var out struct {
		Adoptable bool
		Legacy    relay.Legacy
	}
	r := e.do("POST", "/api/servers/legacy", body)
	e.mustStatus(r, 200).json(t, &out)
	if !out.Adoptable || out.Legacy.Domain != "t.example.com" || out.Legacy.PasswordN != 2 {
		t.Fatalf("%+v", out)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), "old-pass") {
		t.Fatal("password in the response")
	}
	ex.mu.Lock()
	n := len(ex.cmds)
	ex.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d commands, want only the detection", n)
	}
	body["hostKeyFingerprint"] = ""
	e.mustStatus(e.do("POST", "/api/servers/legacy", body), 400)
}

// A protocol in use on 443 is never moved away.
func TestAdoptLeavesDeployed443(t *testing.T) {
	e, ex, _ := adoptEnv(t)
	ex.detect = strings.Replace(ex.detect, "port=443", "port=8443", 1)
	srv := e.mkServer(map[string]any{"name": "在用", "host": "127.0.0.2", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": 443}}})
	ctx := context.Background()
	now := time.Now()
	at := &now
	if err := e.st.SetRelayDeploy(ctx, srv.ID, store.RelayDeployState{Status: model.RelayReady, DeployedAt: &at}); err != nil {
		t.Fatal(err)
	}
	r := e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"})
	if rl, _ := e.st.GetRelay(ctx, srv.ID); r.status == 200 || len(rl.Inbounds) != 1 || rl.Inbounds[0].Port != 443 {
		t.Fatalf("%d %+v", r.status, rl.Inbounds)
	}
}

type authDialer struct {
	v10Dialer
	auth []model.RelayAuthType
}

func (d *authDialer) Dial(ctx context.Context, t relay.Target, c relay.Credentials, fp string) (relay.Executor, string, error) {
	d.auth = append(d.auth, t.AuthType)
	return d.v10Dialer.Dial(ctx, t, c, fp)
}

// A private key typed for a server with password login is used as one, for
// this request only.
func TestAdoptOtherLogin(t *testing.T) {
	e, ex, srv := adoptEnv(t)
	d := &authDialer{v10Dialer: v10Dialer{ex: ex}}
	e.srv.dialer = d
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{
		"credentials": map[string]string{"privateKey": testPrivateKey(t)}, "apply": true, "acmeEmail": "me@example.com"}), 200)
	if rl, _ := e.st.GetRelay(context.Background(), srv.ID); len(d.auth) == 0 || d.auth[0] != model.RelayAuthKey || rl.AuthType != model.RelayAuthPassword {
		t.Fatalf("%v, stored %s", d.auth, rl.AuthType)
	}
}
