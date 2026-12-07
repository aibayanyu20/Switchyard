package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"

	"golang.org/x/crypto/ssh"
)

// ---------------------------------------------------------------------------
// fake SSH
// ---------------------------------------------------------------------------

const apiTestFP = "SHA256:u7DfrG+TZb+ybViq/rfJyOtefojSdfUB+XOujwEk9SQ"

type apiFakeExec struct {
	mu    sync.Mutex
	cmds  []string
	stdin []string
	block chan struct{}
}

func (f *apiFakeExec) Privilege() string { return relay.PrivRoot }
func (f *apiFakeExec) Close() error      { return nil }

func (f *apiFakeExec) Run(ctx context.Context, cmd string, stdin io.Reader, _ bool) (string, string, int, error) {
	var in []byte
	if stdin != nil {
		in, _ = io.ReadAll(stdin)
	}
	f.mu.Lock()
	f.cmds = append(f.cmds, cmd)
	f.stdin = append(f.stdin, string(in))
	f.mu.Unlock()
	if f.block != nil && strings.Contains(cmd, "echo kernel=") {
		select {
		case <-f.block:
		case <-ctx.Done():
			return "", "", -1, ctx.Err()
		}
	}
	switch {
	case strings.Contains(cmd, "echo kernel="):
		return fmt.Sprintf("kernel=Linux\narch=x86_64\nos_id=debian\nos_ver=12\nos_pretty=Debian GNU/Linux 12 (bookworm)\nsystemd=1\nfreekb=9000000\n"+
			"tool_sha256sum=1\ntool_tar=1\ntool_gzip=1\ntool_useradd=1\ntool_ss=1\ntool_curl=1\ntool_systemctl=1\nport_ours=0\nport_busy=0\nnow=%d\n",
			time.Now().Unix()), "", 0, nil
	case strings.Contains(cmd, "echo busy="):
		return "busy=0\n", "", 0, nil
	}
	return "ok\n", "", 0, nil
}

type apiFakeDialer struct {
	ex   *apiFakeExec
	fp   string
	err  error
	seen []relay.Credentials
	tgts []relay.Target
	mu   sync.Mutex
}

func (d *apiFakeDialer) Dial(_ context.Context, t relay.Target, c relay.Credentials, wantFP string) (relay.Executor, string, error) {
	d.mu.Lock()
	d.seen = append(d.seen, c)
	d.tgts = append(d.tgts, t)
	d.mu.Unlock()
	if d.err != nil {
		return nil, d.fp, d.err
	}
	if wantFP != "" && wantFP != d.fp {
		return nil, d.fp, &relay.Error{Code: relay.CodeHostKeyMismatch, Msg: "主机指纹不匹配", Got: d.fp, Want: wantFP}
	}
	return d.ex, d.fp, nil
}

func newRelayEnv(t *testing.T) (*testEnv, *apiFakeDialer) {
	e := newAuthedEnv(t)
	d := &apiFakeDialer{ex: &apiFakeExec{}, fp: apiTestFP}
	e.srv.dialer = d
	return e, d
}

// listener returns a local TCP port that accepts (relay "verify (a)").
func listener(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

type relayJSON struct {
	Relay relayView `json:"relay"`
}

func (e *testEnv) mkRelay(port int) relayView {
	e.t.Helper()
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "东京", "host": "127.0.0.1",
		"hostKeyFingerprint": apiTestFP, "listenPort": port}), 200).json(e.t, &rj)
	return rj.Relay
}

type jobJSON struct {
	Job relay.Job `json:"job"`
}

func (e *testEnv) waitJob(id string) relay.Job {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var jj jobJSON
		e.mustStatus(e.do("GET", "/api/relays/jobs/"+id, nil), 200).json(e.t, &jj)
		if jj.Job.Status != relay.JobRunning {
			return jj.Job
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job %s still running: %+v", id, jj.Job)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// tests
// ---------------------------------------------------------------------------

func TestRelayProbe(t *testing.T) {
	e, d := newRelayEnv(t)
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "http://x", "credentials": map[string]string{"password": "pw"}}), 400)
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "1.2.3.4:22", "credentials": map[string]string{"password": "pw"}}), 400)
	r := e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "203.0.113.7"}), 400)
	if !strings.Contains(string(r.body), `"code":"credentials_required"`) {
		t.Fatalf("%s", r.body)
	}
	var ok struct {
		OK          bool              `json:"ok"`
		Fingerprint string            `json:"fingerprint"`
		Trusted     bool              `json:"trusted"`
		System      relay.ProbeResult `json:"system"`
		Blockers    []relay.Issue     `json:"blockers"`
		Warnings    []relay.Issue     `json:"warnings"`
	}
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "203.0.113.7", "credentials": map[string]string{"password": "pw-secret"}}), 200).json(t, &ok)
	if !ok.OK || ok.Fingerprint != apiTestFP || ok.Trusted || ok.System.OS != "debian" || !ok.System.Systemd ||
		ok.System.Port < 20000 || ok.Blockers == nil || len(ok.Blockers) != 0 {
		t.Fatalf("probe %+v", ok)
	}
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "203.0.113.7", "hostKeyFingerprint": apiTestFP,
		"credentials": map[string]string{"password": "pw"}}), 200).json(t, &ok)
	if !ok.Trusted {
		t.Fatal("trusted")
	}
	other := "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	var mm map[string]any
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "203.0.113.7", "hostKeyFingerprint": other,
		"credentials": map[string]string{"password": "pw"}}), 200).json(t, &mm)
	if mm["ok"] != false || mm["code"] != "host_key_mismatch" || mm["fingerprint"] != apiTestFP || mm["expectedFingerprint"] != other {
		t.Fatalf("mismatch %v", mm)
	}
	d.err = &relay.Error{Code: relay.CodeSSHAuth, Msg: "登录失败：用户名或密码/私钥不正确"}
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"host": "203.0.113.7", "credentials": map[string]string{"password": "pw"}}), 200).json(t, &mm)
	if mm["code"] != "ssh_auth" || mm["ok"] != false {
		t.Fatalf("%v", mm)
	}
}

func TestRelayCreateDeployFlow(t *testing.T) {
	e, d := newRelayEnv(t)
	// create needs a fingerprint
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"host": "203.0.113.7"}), 400)
	var rj relayJSON
	r := e.mustStatus(e.do("POST", "/api/relays", map[string]any{"host": "203.0.113.7", "hostKeyFingerprint": apiTestFP,
		"credentials": map[string]string{"password": "not-saved"}}), 200)
	r.json(t, &rj)
	if rj.Relay.ListenPort < 20000 || rj.Relay.ListenPort > 60000 || !rj.Relay.HasKey || rj.Relay.HasCredentials ||
		rj.Relay.Name != "203.0.113.7" || rj.Relay.Status != model.RelayNew {
		t.Fatalf("created %+v", rj.Relay)
	}
	stored, _ := e.st.GetRelay(context.Background(), rj.Relay.ID)
	if strings.Contains(string(r.body), stored.Key) || strings.Contains(string(r.body), "credentials") ||
		strings.Contains(string(r.body), `"key"`) || strings.Contains(string(r.body), "not-saved") {
		t.Fatalf("secret in response %s", r.body)
	}
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"name": "203.0.113.7", "host": "h.example", "hostKeyFingerprint": apiTestFP}), 409)
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"host": "h.example", "hostKeyFingerprint": apiTestFP, "listenPort": 80}), 400)

	// deploy without credentials
	rr := e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rj.Relay.ID), map[string]any{}), 400)
	if !strings.Contains(string(rr.body), "credentials_required") {
		t.Fatalf("%s", rr.body)
	}

	// deploy for real (fake SSH) against a local port that accepts
	port := listener(t)
	rel := e.mkRelay(port)
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "listenPort": port}), 202).json(t, &jj)
	if jj.Job.Kind != relay.KindDeploy || !strings.HasPrefix(jj.Job.ID, "j") || len(jj.Job.Steps) != 11 { // incl. 状态上报 (v0.33)
		t.Fatalf("job %+v", jj.Job)
	}
	job := e.waitJob(jj.Job.ID)
	if job.Status != relay.JobSucceeded {
		t.Fatalf("deploy job %+v", job)
	}
	b, _ := json.Marshal(job)
	stored, _ = e.st.GetRelay(context.Background(), rel.ID)
	if strings.Contains(string(b), "ssh-pw-123") || strings.Contains(string(b), stored.Key) || strings.Contains(string(b), `"apply":`) {
		t.Fatalf("job leaks / wrong key: %s", b)
	}
	if !strings.Contains(string(b), `"applyResult":{`) || !strings.Contains(string(b), `"tcpOk":true`) {
		t.Fatalf("job result %s", b)
	}
	var got relayJSON
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 200).json(t, &got)
	if got.Relay.Status != model.RelayReady || got.Relay.SingBoxVersion != relay.SingBoxVersion || got.Relay.DeployedAt == nil ||
		got.Relay.ListenPort != port || got.Relay.Arch != "amd64" || got.Relay.ActiveJobID != nil || got.Relay.UpgradeAvailable {
		t.Fatalf("relay after deploy %+v", got.Relay)
	}
	// key only over stdin
	for i, c := range d.ex.cmds {
		if strings.Contains(c, stored.Key) {
			t.Fatalf("key in command %d", i)
		}
	}
	if len(d.seen) == 0 || d.seen[len(d.seen)-1].Password != "ssh-pw-123" {
		t.Fatal("credentials not passed to the dialer")
	}

	// busy → 409
	d.ex.block = make(chan struct{})
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "x"}, "binarySource": "remote"}), 202).json(t, &jj)
	rr = e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "x"}}), 409)
	if !strings.Contains(string(rr.body), `"code":"relay_busy"`) || !strings.Contains(string(rr.body), jj.Job.ID) {
		t.Fatalf("%s", rr.body)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", rel.ID), map[string]any{"name": "x"}), 409)
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 200).json(t, &got)
	if got.Relay.ActiveJobID == nil || *got.Relay.ActiveJobID != jj.Job.ID || got.Relay.Status != model.RelayDeploying {
		t.Fatalf("active job %+v", got.Relay)
	}
	var cj jobJSON
	e.mustStatus(e.do("POST", "/api/relays/jobs/"+jj.Job.ID+"/cancel", nil), 200).json(t, &cj)
	job = e.waitJob(jj.Job.ID)
	if job.Status != relay.JobCanceled {
		t.Fatalf("canceled %+v", job)
	}
	e.srv.jobs.Wait()
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 200).json(t, &got)
	if got.Relay.Status != model.RelayFailed {
		t.Fatalf("after cancel %+v", got.Relay)
	}
	e.mustStatus(e.do("GET", "/api/relays/jobs/jdeadbeefdeadbeef", nil), 404)

	// update: listenPort rejected, saveCredentials toggles
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", rel.ID), map[string]any{"listenPort": 30000}), 400)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", rel.ID), map[string]any{"saveCredentials": true,
		"credentials": map[string]string{"password": "saved-pw"}}), 200).json(t, &got)
	if !got.Relay.HasCredentials {
		t.Fatal("credentials not saved")
	}
	// saved credentials are used by deploy
	d.ex.block = nil
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{"binarySource": "remote"}), 202).json(t, &jj)
	if j := e.waitJob(jj.Job.ID); j.Status != relay.JobSucceeded || d.seen[len(d.seen)-1].Password != "saved-pw" {
		t.Fatalf("deploy with saved creds: %+v", j)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", rel.ID), map[string]any{"saveCredentials": false}), 200).json(t, &got)
	if got.Relay.HasCredentials {
		t.Fatal("credentials not deleted")
	}

	// config/current redacts the relay key; versions too
	var cc struct {
		Config string `json:"config"`
	}
	e.mustStatus(e.do("GET", "/api/config/current", nil), 200).json(t, &cc)
	if strings.Contains(cc.Config, stored.Key) || !strings.Contains(cc.Config, `"relay-`) || !strings.Contains(cc.Config, `"***"`) {
		t.Fatalf("config/current not redacted")
	}
	vs, _ := e.st.ListConfigVersions(context.Background(), 1)
	vr := e.mustStatus(e.do("GET", fmt.Sprintf("/api/config/versions/%d", vs[0].ID), nil), 200)
	if strings.Contains(string(vr.body), stored.Key) {
		t.Fatal("version not redacted")
	}

	// status counts
	var stj struct {
		Counts map[string]int `json:"counts"`
	}
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &stj)
	if stj.Counts["relays"] != 2 || stj.Counts["relaysReady"] != 1 {
		t.Fatalf("counts %v", stj.Counts)
	}
}

func TestRelayNodesBatchDeleteTopology(t *testing.T) {
	e, _ := newRelayEnv(t)
	rel := e.mkRelay(34127)
	n1, n2 := e.mkNode("a"), e.mkNode("b")
	type nodeJSON struct {
		Node model.Node `json:"node"`
	}
	var nj nodeJSON
	ob := map[string]any{"type": "socks", "server": "192.0.2.1", "server_port": 1080}
	// PUT relayId N, absent keeps, null clears; unknown → 400
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n1), map[string]any{"name": "a", "outbound": ob, "relayId": rel.ID}), 200).json(t, &nj)
	if nj.Node.RelayID == nil || *nj.Node.RelayID != rel.ID {
		t.Fatalf("set %+v", nj.Node)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n1), map[string]any{"name": "a2", "outbound": ob}), 200).json(t, &nj)
	if nj.Node.RelayID == nil {
		t.Fatal("absent cleared relayId")
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n1), map[string]any{"name": "a2", "outbound": ob, "relayId": nil}), 200).json(t, &nj)
	if nj.Node.RelayID != nil {
		t.Fatal("null kept relayId")
	}
	r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n1), map[string]any{"name": "a2", "outbound": ob, "relayId": 99}), 400)
	if !strings.Contains(string(r.body), "中转机 #99 不存在") {
		t.Fatalf("%s", r.body)
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": "c", "outbound": ob, "relayId": rel.ID}), 200).json(t, &nj)
	n3 := nj.Node.ID
	if nj.Node.RelayID == nil {
		t.Fatal("create relayId")
	}
	// import with relayId
	var ij struct {
		Nodes []model.Node `json:"nodes"`
	}
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]any{"text": "socks5://u:p@192.0.2.9:1080#imp", "relayId": rel.ID}), 200).json(t, &ij)
	if len(ij.Nodes) != 1 || ij.Nodes[0].RelayID == nil {
		t.Fatalf("import %+v", ij.Nodes)
	}
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]any{"text": "socks5://u:p@192.0.2.9:1080#imp", "relayId": 77}), 404)

	// batch
	var br batchResponse
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1, n2, 999}, "action": "setRelay", "relayId": rel.ID}), 200).json(t, &br)
	if len(br.Done) != 2 || len(br.Failed) != 1 || br.Apply == nil {
		t.Fatalf("setRelay %+v", br)
	}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1}, "action": "setRelay"}), 400)
	r = e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1}, "action": "setRelay", "relayId": 55}), 404)
	if !strings.Contains(string(r.body), "未找到：中转机 55") {
		t.Fatalf("%s", r.body)
	}
	vs, _ := e.st.ListConfigVersions(context.Background(), 1)
	if !strings.Contains(vs[0].Reason, "批量设置 2 个节点经由中转机 东京") {
		t.Fatalf("reason %q", vs[0].Reason)
	}
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n2}, "action": "clearRelay"}), 200).json(t, &br)
	if n, _ := e.st.GetNode(context.Background(), n2); n.RelayID != nil {
		t.Fatal("clearRelay")
	}
	// enable/disable batch keeps relayId
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{n1}, "action": "disable"}), 200)
	if n, _ := e.st.GetNode(context.Background(), n1); n.RelayID == nil {
		t.Fatal("disable lost relayId")
	}

	// topology
	dev := e.mkDevice(map[string]any{"name": "vm", "defaultOutbound": fmt.Sprintf("node:%d", n3)})
	var tj struct {
		Outbounds []map[string]any `json:"outbounds"`
		Relays    []topoRelay      `json:"relays"`
		Summary   topoSummary      `json:"summary"`
	}
	e.mustStatus(e.do("GET", "/api/topology", nil), 200).json(t, &tj)
	if len(tj.Relays) != 1 || tj.Relays[0].ID != rel.ID || len(tj.Relays[0].NodeIDs) != 1 || tj.Relays[0].NodeIDs[0] != n3 ||
		tj.Relays[0].AsOutbound || tj.Summary.Relays != 1 || tj.Relays[0].Ref != model.RelayRef(rel.ID) {
		t.Fatalf("topology relays %+v", tj.Relays)
	}
	for _, o := range tj.Outbounds {
		if o["kind"] == "node" {
			if _, has := o["relayId"]; !has {
				t.Fatalf("node outbound without relayId: %v", o)
			}
		}
	}
	// relay used as an exit
	dev.DefaultOutbound = model.RelayRef(rel.ID)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/devices/%d", dev.ID), map[string]any{"name": "vm", "defaultOutbound": dev.DefaultOutbound}), 200)
	e.mustStatus(e.do("GET", "/api/topology", nil), 200).json(t, &tj)
	if len(tj.Relays) != 1 || !tj.Relays[0].AsOutbound {
		t.Fatalf("relay as exit %+v", tj.Relays)
	}
	found := false
	for _, o := range tj.Outbounds {
		if o["kind"] == "relay" && o["label"] == "东京" && o["relayId"] == float64(rel.ID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("relay outbound entry missing: %v", tj.Outbounds)
	}
	// explain carries relayId
	var ex map[string]any
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/devices/%d/explain", dev.ID), map[string]any{"target": "x.example"}), 200).json(t, &ex)
	if ex["relayId"] != float64(rel.ID) {
		t.Fatalf("explain %v", ex)
	}

	// delete: referenced by a device → relay_referenced even with detach
	r = e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/relays/%d?detach=1", rel.ID), nil), 409)
	if !strings.Contains(string(r.body), `"code":"relay_referenced"`) {
		t.Fatalf("%s", r.body)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/devices/%d", dev.ID), map[string]any{"name": "vm", "defaultOutbound": "direct"}), 200)
	r = e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 409)
	var inUse struct {
		Code  string        `json:"code"`
		Nodes []nodeRefItem `json:"nodes"`
	}
	r.json(t, &inUse)
	if inUse.Code != "relay_in_use" || len(inUse.Nodes) != 3 {
		t.Fatalf("in use %s", r.body)
	}
	var dr struct {
		Detached []int64 `json:"detached"`
	}
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/relays/%d?detach=1", rel.ID), nil), 200).json(t, &dr)
	if len(dr.Detached) != 3 {
		t.Fatalf("detached %v", dr.Detached)
	}
	if n, _ := e.st.GetNode(context.Background(), n1); n.RelayID != nil {
		t.Fatal("still chained")
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 404)
}

func TestRelaySettingsValidation(t *testing.T) {
	e, _ := newRelayEnv(t)
	var sj struct {
		Settings model.Settings `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sj)
	st := sj.Settings
	st.LatencyTestURL = "http://cp.cloudflare.com/"
	r := e.mustStatus(e.do("PUT", "/api/settings", st), 400)
	if !strings.Contains(string(r.body), "https://") {
		t.Fatalf("%s", r.body)
	}
	st.LatencyTestURL = "https://cp.cloudflare.com/"
	for _, bad := range []string{"http://ghfast.top/", "https://ghfast.top", "ghfast.top/"} {
		st.GithubMirror = bad
		e.mustStatus(e.do("PUT", "/api/settings", st), 400)
	}
	st.GithubMirror = " https://ghfast.top/ "
	e.mustStatus(e.do("PUT", "/api/settings", st), 200).json(t, &sj)
	if sj.Settings.GithubMirror != "https://ghfast.top/" {
		t.Fatalf("mirror %q", sj.Settings.GithubMirror)
	}
	var bj struct {
		Version string               `json:"version"`
		Mirror  string               `json:"mirror"`
		Items   []relay.BinaryStatus `json:"items"`
	}
	e.mustStatus(e.do("GET", "/api/relays/binaries", nil), 200).json(t, &bj)
	if bj.Version != relay.SingBoxVersion || bj.Mirror != "https://ghfast.top/" || len(bj.Items) != 2 || bj.Items[0].Cached ||
		bj.Items[0].SHA256 != relay.SingBoxSHA256["amd64"] {
		t.Fatalf("binaries %+v", bj)
	}
	// upload: content type allowed, checksum enforced
	r = e.doRaw("POST", "/api/relays/binaries/amd64", "application/gzip", "not a tarball")
	if r.status != 400 || !strings.Contains(string(r.body), "文件校验失败") {
		t.Fatalf("upload %d %s", r.status, r.body)
	}
	if r = e.doRaw("POST", "/api/relays/binaries/mips", "application/gzip", "x"); r.status != 400 {
		t.Fatalf("bad arch %d", r.status)
	}
	if r = e.doRaw("POST", "/api/nodes", "application/gzip", "x"); r.status != 415 {
		t.Fatalf("gzip accepted elsewhere: %d", r.status)
	}
}

func (e *testEnv) doRaw(method, path, ctype, body string) resp {
	e.t.Helper()
	req, _ := newReq(method, e.ts.URL+path, body)
	req.Header.Set("Content-Type", ctype)
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: data, hdr: res.Header}
}

func TestActivityRelayTags(t *testing.T) {
	cases := []struct {
		chains []string
		want   string
	}{
		{[]string{"node-3", "relay-2"}, "node-3"},
		{[]string{"relay-2", "node-3"}, "node-3"},
		{[]string{"relay-2"}, "relay-2"},
		{[]string{"direct"}, "direct"},
		{[]string{"relay-0"}, ""},
	}
	for _, c := range cases {
		if got := (clashConnection{Chains: c.chains}).outboundTag(); got != c.want {
			t.Fatalf("%v → %q, want %q", c.chains, got, c.want)
		}
	}
}

func TestRelayHealthResetsInterrupted(t *testing.T) {
	e, _ := newRelayEnv(t)
	rel := e.mkRelay(34127)
	e.st.SetRelayDeploy(context.Background(), rel.ID, storeDeploying())
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	e.srv.RunRelayHealth(ctx)
	g, _ := e.st.GetRelay(context.Background(), rel.ID)
	if g.Status != model.RelayFailed {
		t.Fatalf("status %s", g.Status)
	}
}

func newReq(method, url, body string) (*http.Request, error) {
	return http.NewRequest(method, url, strings.NewReader(body))
}

func storeDeploying() store.RelayDeployState {
	return store.RelayDeployState{Status: model.RelayDeploying}
}

// TestRelaySuggestRealSingBox runs the suggest job with the real sing-box
// (throw-away probe process); nothing is reachable, so every node is
// "unreachable", but the job, its progress and the item shape are real.
func TestRelaySuggestRealSingBox(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	e := newEnv(t, bin, "127.0.0.1:"+strconv.Itoa(freePort(t)))
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	rel := e.mkRelay(freePort(t))
	var rr struct {
		Relay relayView `json:"relay"`
	}
	r := e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/suggest", rel.ID), nil), 409)
	if !strings.Contains(string(r.body), "not_deployed") {
		t.Fatalf("%s", r.body)
	}
	now := time.Now().UTC()
	dp := &now
	e.st.SetRelayDeploy(context.Background(), rel.ID, store.RelayDeployState{Status: model.RelayReady, DeployedAt: &dp})
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/relays/%d", rel.ID), nil), 200).json(t, &rr)
	n1 := e.mkNode("socks-a")
	var nj struct {
		Node model.Node `json:"node"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": "http-b",
		"outbound": map[string]any{"type": "http", "server": "127.0.0.1", "server_port": 1}}), 200).json(t, &nj)
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/suggest", rel.ID), map[string]any{"nodeIds": []int64{n1, nj.Node.ID}}), 202).json(t, &jj)
	job := e.waitJobFor(jj.Job.ID, 60*time.Second)
	if job.Status != relay.JobSucceeded {
		t.Fatalf("suggest %+v", job)
	}
	var res suggestResult
	if err := json.Unmarshal(job.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.RelayID != rel.ID || len(res.Items) != 2 || res.TestURL == "" {
		t.Fatalf("result %+v", res)
	}
	for _, it := range res.Items {
		if it.Recommend != "unreachable" || it.Direct.OK || it.ViaRelay.OK || it.Direct.LatencyMs != -1 {
			t.Fatalf("item %+v", it)
		}
		if it.UDP != (it.Protocol != "http") {
			t.Fatalf("udp flag %+v", it)
		}
	}
	for _, st := range job.Steps {
		if st.ID == "test" && (st.Progress == nil || st.Progress.Done != 2 || st.Progress.Total != 2) {
			t.Fatalf("progress %+v", st.Progress)
		}
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/suggest", rel.ID), map[string]any{"nodeIds": []int64{999}}), 404)
}

func (e *testEnv) waitJobFor(id string, d time.Duration) relay.Job {
	e.t.Helper()
	deadline := time.Now().Add(d)
	for {
		var jj jobJSON
		e.mustStatus(e.do("GET", "/api/relays/jobs/"+id, nil), 200).json(e.t, &jj)
		if jj.Job.Status != relay.JobRunning || time.Now().After(deadline) {
			return jj.Job
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRecommend(t *testing.T) {
	ok := func(ms int) suggestProbe { return suggestProbe{OK: true, LatencyMs: ms} }
	bad := suggestProbe{LatencyMs: -1}
	for _, c := range []struct {
		d, v      suggestProbe
		rec, fast string
	}{{bad, ok(5), "relay", ""}, {ok(5), bad, "direct", ""}, {ok(5), ok(9), "either", "direct"}, {ok(9), ok(5), "either", "relay"}, {bad, bad, "unreachable", ""}} {
		if r, f := recommend(c.d, c.v); r != c.rec || f != c.fast {
			t.Fatalf("%+v → %s %s", c, r, f)
		}
	}
}

// Saved SSH credentials are bound to the endpoint (and host key) they were
// saved for: probe with another host / retrust, or a PUT that moves the
// record, must never send them anywhere else.
func TestRelaySavedCredentialsBoundToEndpoint(t *testing.T) {
	e, d := newRelayEnv(t)
	var rj relayJSON
	e.mustStatus(e.do("POST", "/api/relays", map[string]any{"host": "203.0.113.7", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]string{"password": "saved-secret"}}), 200).json(t, &rj)
	id := rj.Relay.ID
	if !rj.Relay.HasCredentials {
		t.Fatal("not saved")
	}
	seen := func() int { d.mu.Lock(); defer d.mu.Unlock(); return len(d.seen) }
	// same endpoint: saved creds used
	var ok map[string]any
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"relayId": id}), 200).json(t, &ok)
	if ok["ok"] != true || d.seen[len(d.seen)-1].Password != "saved-secret" {
		t.Fatalf("probe same endpoint %v", ok)
	}
	n := seen()
	for name, body := range map[string]map[string]any{
		"other host": {"relayId": id, "host": "198.51.100.9"},
		"other port": {"relayId": id, "sshPort": 2222},
		"other user": {"relayId": id, "sshUser": "admin"},
		"retrust":    {"relayId": id, "retrust": true},
	} {
		r := e.mustStatus(e.do("POST", "/api/relays/probe", body), 400)
		if !strings.Contains(string(r.body), `"code":"credentials_required"`) {
			t.Fatalf("%s: %s", name, r.body)
		}
	}
	if seen() != n {
		t.Fatal("dialed with saved credentials for another endpoint")
	}
	// retrust with fresh credentials works
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"relayId": id, "retrust": true,
		"credentials": map[string]string{"password": "typed"}}), 200).json(t, &ok)
	if ok["ok"] != true || d.seen[len(d.seen)-1].Password != "typed" {
		t.Fatalf("retrust %v", ok)
	}
	// PUT keeping the endpoint keeps the creds
	var got relayJSON
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", id), map[string]any{"name": "改名"}), 200).json(t, &got)
	if !got.Relay.HasCredentials || got.Relay.HostKeyFingerprint != apiTestFP {
		t.Fatalf("rename dropped creds %+v", got.Relay)
	}
	// PUT moving the host drops creds and trust
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", id), map[string]any{"host": "198.51.100.9"}), 200).json(t, &got)
	if got.Relay.HasCredentials || got.Relay.HostKeyFingerprint != "" {
		t.Fatalf("host change kept creds/trust %+v", got.Relay)
	}
	r := e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", id), map[string]any{}), 409)
	if !strings.Contains(string(r.body), "untrusted") {
		t.Fatalf("%s", r.body)
	}
	// moving with new creds + fingerprint in the same request keeps those
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", id), map[string]any{"host": "198.51.100.10", "hostKeyFingerprint": apiTestFP,
		"saveCredentials": true, "credentials": map[string]string{"password": "new-pw"}}), 200).json(t, &got)
	if !got.Relay.HasCredentials || got.Relay.HostKeyFingerprint != apiTestFP {
		t.Fatalf("move with new creds %+v", got.Relay)
	}
}

func TestRelayTestBusy(t *testing.T) {
	e, d := newRelayEnv(t)
	port := listener(t)
	rel := e.mkRelay(port)
	d.ex.block = make(chan struct{})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "x"}, "binarySource": "remote"}), 202).json(t, &jj)
	r := e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/test", rel.ID), nil), 409)
	if !strings.Contains(string(r.body), `"code":"relay_busy"`) {
		t.Fatalf("%s", r.body)
	}
	close(d.ex.block)
	if j := e.waitJob(jj.Job.ID); j.Status != relay.JobSucceeded {
		t.Fatalf("job %+v", j)
	}
	e.srv.jobs.Wait()
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/test", rel.ID), nil), 200)
}

// testPrivateKey returns a fresh unencrypted OpenSSH ed25519 private key.
func testPrivateKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(blk))
}

// The credentials prompt may switch the login method of a relay created with
// the other one: the method follows the credentials sent, and saving them
// stores the method too without dropping the trusted host key.
func TestRelayCredentialsPickAuthType(t *testing.T) {
	e, d := newRelayEnv(t)
	port := listener(t)
	rel := e.mkRelay(port) // password auth, trusted
	key := testPrivateKey(t)
	lastAuth := func() model.RelayAuthType { d.mu.Lock(); defer d.mu.Unlock(); return d.tgts[len(d.tgts)-1].AuthType }

	var ok map[string]any
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"relayId": rel.ID, "retrust": true,
		"credentials": map[string]string{"privateKey": key}}), 200).json(t, &ok)
	if ok["ok"] != true || lastAuth() != model.RelayAuthKey {
		t.Fatalf("probe with a key used %q: %v", lastAuth(), ok)
	}
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"privateKey": key}, "binarySource": "remote"}), 202).json(t, &jj)
	if j := e.waitJob(jj.Job.ID); j.Status != relay.JobSucceeded || lastAuth() != model.RelayAuthKey {
		t.Fatalf("deploy with a key: %q %+v", lastAuth(), j)
	}
	e.srv.jobs.Wait()

	// saving key credentials on a password relay stores authType key and keeps the trust
	var got relayJSON
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/relays/%d", rel.ID), map[string]any{
		"saveCredentials": true, "credentials": map[string]string{"privateKey": key}}), 200).json(t, &got)
	if got.Relay.AuthType != model.RelayAuthKey || !got.Relay.HasCredentials || got.Relay.HostKeyFingerprint != apiTestFP {
		t.Fatalf("save key creds %+v", got.Relay)
	}
	// the saved key is used with key auth
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"relayId": rel.ID}), 200).json(t, &ok)
	if ok["ok"] != true || lastAuth() != model.RelayAuthKey {
		t.Fatalf("probe with saved key used %q: %v", lastAuth(), ok)
	}
	// an explicit authType still wins over the guess
	e.mustStatus(e.do("POST", "/api/relays/probe", map[string]any{"relayId": rel.ID, "authType": "key",
		"credentials": map[string]string{"password": "pw"}}), 200)
	if lastAuth() != model.RelayAuthKey {
		t.Fatalf("explicit authType ignored: %q", lastAuth())
	}
}
