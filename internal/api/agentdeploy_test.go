package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// reportExec is apiFakeExec plus the 状态上报 step (v0.33): it keeps the
// report.json it was given, can fail writing it, and can play the agent
// by posting a report with that token when the unit is (re)started.
type reportExec struct {
	apiFakeExec
	mu2        sync.Mutex
	cfg        map[string]string // last report.json
	failConfig bool
	failStart  bool             // the install script fails (before the restart)
	onStart    func(tok string) // the agent's first report (nil = none)
	journal    string
}

func (f *reportExec) Run(ctx context.Context, cmd string, stdin io.Reader, root bool) (string, string, int, error) {
	switch {
	case strings.Contains(cmd, "bad report config"): // reportConfigScript
		b, _ := io.ReadAll(stdin)
		f.apiFakeExec.Run(ctx, cmd, strings.NewReader(string(b)), root)
		f.mu2.Lock()
		defer f.mu2.Unlock()
		if f.failConfig {
			return "", "mkdir: read-only file system", 1, nil
		}
		var c map[string]string
		_ = json.Unmarshal(b, &c)
		f.cfg = c
		return "ok\n", "", 0, nil
	case strings.Contains(cmd, "systemctl restart switchyard-agent"): // agentInstallScriptFor
		out, errOut, code, err := f.apiFakeExec.Run(ctx, cmd, stdin, root)
		f.mu2.Lock()
		start, c, fail := f.onStart, f.cfg, f.failStart
		f.mu2.Unlock()
		if fail {
			return "", "scp: connection timed out", 1, nil
		}
		if start != nil && c != nil && strings.Contains(cmd, " -report ") {
			start(c["token"])
		}
		return out, errOut, code, err
	case strings.Contains(cmd, "journalctl -u switchyard-agent -n 6"): // agentJournalScript
		f.apiFakeExec.Run(ctx, cmd, stdin, root)
		f.mu2.Lock()
		defer f.mu2.Unlock()
		return f.journal, "", 0, nil
	}
	return f.apiFakeExec.Run(ctx, cmd, stdin, root)
}

func (f *reportExec) set(fn func(*reportExec)) {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	fn(f)
}

func (f *reportExec) config() map[string]string {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	return f.cfg
}

func (f *reportExec) ran(part string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, part) {
			n++
		}
	}
	return n
}

type reportDialer struct{ ex *reportExec }

func (d *reportDialer) Dial(_ context.Context, _ relay.Target, _ relay.Credentials, wantFP string) (relay.Executor, string, error) {
	if wantFP != "" && wantFP != apiTestFP {
		return nil, apiTestFP, &relay.Error{Code: relay.CodeHostKeyMismatch, Msg: "mismatch"}
	}
	return d.ex, apiTestFP, nil
}

func setSubBase(t *testing.T, e *testEnv, base string) {
	t.Helper()
	ctx := context.Background()
	st, err := e.st.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.SubscriptionBaseURL = base
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
}

func jobStep(j relay.Job, id string) relay.Step {
	for _, s := range j.Steps {
		if s.ID == id {
			return s
		}
	}
	return relay.Step{}
}

func reportHashOf(t *testing.T, e *testEnv, id int64) string {
	t.Helper()
	rl, err := e.st.GetRelay(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return rl.ReportHash
}

func needAgentBinary(t *testing.T) {
	t.Helper()
	if _, _, ok := relay.AgentBinary("amd64"); !ok {
		t.Skip("no embedded sy-agent (make agent)")
	}
}

// deployRelayJob deploys relay-only server id and returns the finished job.
func deployRelayJob(t *testing.T, e *testEnv, id int64, port int) relay.Job {
	t.Helper()
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", id), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "listenPort": port}), 202).json(t, &jj)
	j := e.waitJob(jj.Job.ID)
	e.srv.jobs.Wait()
	return j
}

func TestAgentDeployReports(t *testing.T) {
	needAgentBinary(t)
	e := newAuthedEnv(t)
	ex := &reportExec{}
	e.srv.dialer = &reportDialer{ex: ex}
	e.srv.reportWait = 300 * time.Millisecond
	setSubBase(t, e, "https://sub.example.test/")
	port := listener(t)
	rel := e.mkRelay(port)

	// 1. the agent reports right after it starts: step done, hash saved
	ex.set(func(f *reportExec) {
		f.onStart = func(tok string) {
			if code, _, body := agentPost(t, e, "198.51.100.9", "Bearer "+tok, agentBody); code != 200 {
				t.Errorf("first report: %d %s", code, body)
			}
		}
	})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/deploy", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "listenPort": port}), 202).json(t, &jj)
	if st := jobStep(jj.Job, relay.StepAgent); st.Title != "状态上报" {
		t.Fatalf("relay-only deploy has no 状态上报 step: %+v", jj.Job.Steps)
	}
	job := e.waitJob(jj.Job.ID)
	e.srv.jobs.Wait()
	cfg := ex.config()
	tok := cfg["token"]
	if job.Status != relay.JobSucceeded || cfg["url"] != "https://sub.example.test/sub/agent/report" || len(tok) != 64 {
		t.Fatalf("job %+v cfg %v", job.Status, cfg)
	}
	if st := jobStep(job, relay.StepAgent); st.Status != relay.StepDone || !strings.Contains(st.Message, "主动") {
		t.Fatalf("agent step %+v", st)
	}
	h1 := reportHashOf(t, e, rel.ID)
	if h1 != agentTokenHash(tok) {
		t.Fatalf("hash %q, want hash of the deployed token", h1)
	}
	b, _ := json.Marshal(job)
	if strings.Contains(string(b), tok) {
		t.Fatal("token in the job")
	}
	if ex.ran(tok) != 0 {
		t.Fatal("token on a command line")
	}
	var sv struct {
		Servers map[string]serverStatusView `json:"servers"`
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &sv)
	if v := sv.Servers[fmt.Sprint(rel.ID)]; v.Report != "ok" || v.Source != "agent" {
		t.Fatalf("status after deploy %+v", v)
	}

	// 2. redeploy, the agent stays silent: warn with the journal tail; the
	// new token's hash is kept (the old token is gone from the server)
	ex.set(func(f *reportExec) {
		f.onStart = nil
		f.journal = "report: POST https://sub.example.test/sub/agent/report: dial tcp: i/o timeout\n-- No entries --\n"
	})
	job = deployRelayJob(t, e, rel.ID, port)
	st := jobStep(job, relay.StepAgent)
	if job.Status != relay.JobSucceeded || st.Status != relay.StepWarn ||
		!strings.Contains(st.Message, "服务器上的上报程序连不上 https://sub.example.test/sub/agent/report") ||
		!strings.Contains(st.Message, "i/o timeout") || strings.Contains(st.Message, "No entries") ||
		!strings.Contains(st.Message, "打开页面时会改用 SSH 获取状态") {
		t.Fatalf("silent agent: %+v", st)
	}
	tok2 := ex.config()["token"]
	if h2 := reportHashOf(t, e, rel.ID); tok2 == tok || h2 != agentTokenHash(tok2) {
		t.Fatalf("redeploy: token reused or hash %q not of the new token", h2)
	}
	// the old token is refused now
	if code, _, _ := agentPost(t, e, "198.51.100.9", "Bearer "+tok, agentBody); code != 401 {
		t.Fatalf("old token: %d", code)
	}

	// 3. writing report.json fails: the step warns, the old hash stays
	ex.set(func(f *reportExec) { f.failConfig = true })
	job = deployRelayJob(t, e, rel.ID, port)
	if st := jobStep(job, relay.StepAgent); st.Status != relay.StepWarn || !strings.Contains(st.Message, "写入上报配置失败") {
		t.Fatalf("config failure: %+v", st)
	}
	if h := reportHashOf(t, e, rel.ID); h != agentTokenHash(tok2) {
		t.Fatalf("failed step changed the hash: %q", h)
	}

	// 3b. report.json is written but the agent is not restarted: the old
	// hash stays (the agent still running there has the old token) and the
	// new token, accepted only while the step ran, is refused again
	ex.set(func(f *reportExec) { f.failConfig, f.failStart = false, true })
	job = deployRelayJob(t, e, rel.ID, port)
	if st := jobStep(job, relay.StepAgent); st.Status != relay.StepWarn || !strings.Contains(st.Message, "上报程序启动失败") {
		t.Fatalf("start failure: %+v", st)
	}
	if h := reportHashOf(t, e, rel.ID); h != agentTokenHash(tok2) {
		t.Fatalf("failed start changed the hash: %q", h)
	}
	if tok3 := ex.config()["token"]; tok3 == tok2 {
		t.Fatal("token reused")
	} else if code, _, _ := agentPost(t, e, "198.51.100.9", "Bearer "+tok3, agentBody); code != 401 {
		t.Fatalf("token of the failed step: %d", code)
	}
	if code, _, _ := agentPost(t, e, "198.51.100.9", "Bearer "+tok2, agentBody); code != 200 {
		t.Fatalf("running agent's token: %d", code)
	}
	ex.set(func(f *reportExec) { f.failStart = false })

	// 4. uninstall clears it
	var uj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/relays/%d/uninstall", rel.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}}), 202).json(t, &uj)
	if j := e.waitJob(uj.Job.ID); j.Status != relay.JobSucceeded {
		t.Fatalf("uninstall %+v", j)
	}
	e.srv.jobs.Wait()
	if h := reportHashOf(t, e, rel.ID); h != "" {
		t.Fatalf("hash after uninstall %q", h)
	}
}

func TestAgentDeployWithoutReportURL(t *testing.T) {
	for _, c := range []struct{ name, base, want string }{
		{"none", "", "先在设置里填订阅的公网地址（https）才能用状态上报，现在打开页面时用 SSH 获取"},
		{"http public", "http://sub.example.test", "改成 https"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAuthedEnv(t)
			ex := &reportExec{}
			e.srv.dialer = &reportDialer{ex: ex}
			setSubBase(t, e, c.base)
			port := listener(t)
			rel := e.mkRelay(port)
			_ = withReportHash(t, e, rel.ID) // reported before (an older deploy)
			job := deployRelayJob(t, e, rel.ID, port)
			st := jobStep(job, relay.StepAgent)
			if job.Status != relay.JobSucceeded || st.Status != relay.StepWarn || !strings.Contains(st.Message, c.want) ||
				!strings.HasSuffix(st.Message, "，现在打开页面时用 SSH 获取") {
				t.Fatalf("job %v step %+v", job.Status, st)
			}
			if ex.config() != nil || ex.ran("bad report config") != 0 {
				t.Fatal("report.json written without a usable URL")
			}
			if ex.ran("systemctl disable --now switchyard-agent") == 0 {
				t.Fatal("agent not removed")
			}
			if h := reportHashOf(t, e, rel.ID); h != "" {
				t.Fatalf("hash kept: %q", h)
			}
		})
	}
}

// An exit server with statistics gets one step for both, and the unit runs
// both (ExecStart with the usage flags and -report).
func TestAgentDeployExitWithStats(t *testing.T) {
	needAgentBinary(t)
	e := newAuthedEnv(t)
	ex := &reportExec{}
	e.srv.dialer = &reportDialer{ex: ex}
	e.srv.reportWait = 200 * time.Millisecond
	setSubBase(t, e, "http://192.168.1.10:8881")
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}}})
	ex.set(func(f *reportExec) {
		f.onStart = func(tok string) { agentPost(t, e, "192.168.1.20", "Bearer "+tok, agentBody) }
	})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote"}), 202).json(t, &jj)
	job := e.waitJob(jj.Job.ID)
	e.srv.jobs.Wait()
	st := jobStep(job, relay.StepAgent)
	if job.Status != relay.JobSucceeded || st.Title != "状态上报和用量采集" || st.Status != relay.StepDone {
		b, _ := json.Marshal(job)
		t.Fatalf("deploy %s", b)
	}
	if ex.ran("-api 127.0.0.1") == 0 || ex.ran(" -report /etc/switchyard-relay/report.json") == 0 {
		t.Fatal("unit without usage flags or -report")
	}
	if cfg := ex.config(); cfg["url"] != "http://192.168.1.10:8881/sub/agent/report" ||
		reportHashOf(t, e, srv.ID) != agentTokenHash(cfg["token"]) {
		t.Fatalf("cfg %v", cfg)
	}
	var rl model.Relay
	rl, _ = e.st.GetRelay(context.Background(), srv.ID)
	if rl.ReportHash == "" {
		t.Fatal("no hash")
	}
}
