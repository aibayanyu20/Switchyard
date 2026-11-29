package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/relay"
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

// #13: an adoption deploy whose final reachability check fails is rolled
// back to the old service, so the server must not stay marked deployed.
func TestAdoptUnreachableNotMarkedDeployed(t *testing.T) {
	e, ex, srv := adoptEnv(t)
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"}), 200)
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "pw"}, "binarySource": "remote", "adoptLegacy": true}), 202).json(t, &jj)
	job := e.waitJob(jj.Job.ID)
	if job.Status == relay.JobSucceeded {
		t.Skip("verify reached the fake host; unreachable path not exercised")
	}
	b, _ := json.Marshal(job)
	if !strings.Contains(string(b), relay.CodeUnreachablePort) {
		t.Fatalf("expected unreachable failure: %s", b)
	}
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
	rl, _ := e.st.GetRelay(context.Background(), srv.ID)
	if rl.DeployedAt != nil || rl.DeployedHash != "" || rl.Status != model.RelayFailed || !strings.Contains(rl.StatusMessage, "接管失败") {
		t.Fatalf("still marked deployed: at=%v hash=%q status=%s msg=%q", rl.DeployedAt, rl.DeployedHash, rl.Status, rl.StatusMessage)
	}
	restored := false
	ex.mu.Lock()
	for _, c := range ex.cmds {
		restored = restored || strings.Contains(c, "systemctl start trojan")
	}
	ex.mu.Unlock()
	if !restored {
		t.Fatal("old service not restored")
	}
}
