package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

const testReportURL = "https://sub.example.com/sub/agent/report"

// fakeAgentBinary stands in for the embedded sy-agent (make agent may not
// have run).
func fakeAgentBinary(t *testing.T) {
	t.Helper()
	old := agentBinary
	bin := []byte("fake sy-agent")
	sum := sha256.Sum256(bin)
	agentBinary = func(string) ([]byte, string, bool) { return bin, hex.EncodeToString(sum[:]), true }
	t.Cleanup(func() { agentBinary = old })
}

func stepIDs(steps []Step) string {
	var ids []string
	for _, s := range steps {
		ids = append(ids, s.ID+"="+s.Title)
	}
	return strings.Join(ids, ",")
}

func TestDeployStepsOpts(t *testing.T) {
	relayOnly := model.Relay{RoleRelay: true}
	exit := model.Relay{Inbounds: []model.InboundSpec{{Protocol: "vless"}}}
	if got := stepIDs(DeployStepsOpts(relayOnly, ServerOptions{Report: true}, false)); !strings.Contains(got, "firewall=放行防火墙,agent=状态上报,nodes") {
		t.Fatal(got)
	}
	if got := stepIDs(DeployStepsOpts(exit, ServerOptions{Report: true, StatsSecret: "ab"}, false)); !strings.Contains(got, "agent=状态上报和用量采集,nodes") {
		t.Fatal(got)
	}
	// a relay-only server never collects usage
	if got := stepIDs(DeployStepsOpts(relayOnly, ServerOptions{Report: true, StatsSecret: "ab"}, false)); !strings.Contains(got, "agent=状态上报,") {
		t.Fatal(got)
	}
	// without Report: the pre-v0.33 lists
	if len(DeployStepsOpts(relayOnly, ServerOptions{StatsSecret: "ab"}, false)) != len(DeploySteps()) {
		t.Fatal("relay-only without report")
	}
	if got := stepIDs(DeployStepsOpts(exit, ServerOptions{StatsSecret: "ab"}, true)); !strings.Contains(got, "agent=用量采集") || !strings.Contains(got, "legacy") {
		t.Fatal(got)
	}
	if got := stepIDs(DeployStepsOpts(exit, ServerOptions{}, false)); strings.Contains(got, "agent") {
		t.Fatal(got)
	}
}

func TestAgentUnitVariants(t *testing.T) {
	both := agentUnitFor(true, true)
	rep := agentUnitFor(false, true)
	usage := agentUnitFor(true, false)
	if !strings.Contains(both, "ExecStart=/opt/switchyard-relay/agent/sy-agent run -api 127.0.0.1:19095 -secret-file /etc/switchyard-relay/agent.secret -dir /var/lib/switchyard-relay/usage -report /etc/switchyard-relay/report.json\n") {
		t.Fatal(both)
	}
	if !strings.Contains(rep, "ExecStart=/opt/switchyard-relay/agent/sy-agent run -report /etc/switchyard-relay/report.json\n") ||
		strings.Contains(rep, "-api") || strings.Contains(rep, "ReadWritePaths") {
		t.Fatal(rep)
	}
	if usage != agentUnit || strings.Contains(usage, "-report") || !strings.Contains(usage, "ReadWritePaths=/var/lib/switchyard-relay/usage\n") ||
		!strings.Contains(usage, "ExecStart=/opt/switchyard-relay/agent/sy-agent run -api 127.0.0.1:19095 -secret-file") {
		t.Fatal(usage)
	}
	for _, u := range []string{both, rep, usage} {
		for _, k := range []string{"User=sy-relay", "ProtectSystem=strict", "NoNewPrivileges=yes", "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX"} {
			if !strings.Contains(u, k) {
				t.Fatalf("%s missing in\n%s", k, u)
			}
		}
	}
	sha := strings.Repeat("a", 64)
	if s := agentInstallScriptFor(sha, false, true); strings.Contains(s, "rm -f /etc/switchyard-relay/report.json") || !strings.Contains(s, "run -report") {
		t.Fatal(s)
	}
	if s := agentInstallScriptFor(sha, true, false); !strings.Contains(s, "rm -f /etc/switchyard-relay/report.json") {
		t.Fatal(s)
	}
	if !strings.Contains(reportConfigScript, "chown root:sy-relay") || !strings.Contains(reportConfigScript, "chmod 0640") ||
		!strings.Contains(reportConfigScript, "/etc/switchyard-relay/report.json") || !strings.Contains(agentRemoveScript, "report.json") {
		t.Fatal("report.json ownership / removal")
	}
}

func TestReportURLUsable(t *testing.T) {
	for u, want := range map[string]bool{
		testReportURL: true,
		"https://sub.example.com:8443/sub/agent/report": true,
		"http://192.168.1.10:8881/sub/agent/report":     true,
		"http://10.0.0.2/sub/agent/report":              true,
		"http://[fd00::1]:8881/sub/agent/report":        true,
		"http://100.64.1.2:8881/sub/agent/report":       true,  // CGNAT (Tailscale), like the panel's agentReportURL
		"http://sub.example.com/sub/agent/report":       false, // the token in clear over the internet
		"http://203.0.113.5/sub/agent/report":           false,
		"":                                              false,
		"ftp://x/y":                                     false,
		"https://user:pw@x/y":                           false,
		"https:///nohost":                               false,
	} {
		if ok, why := ReportURLUsable(u); ok != want || (!ok && why == "") {
			t.Errorf("%q: %v %q", u, ok, why)
		}
	}
	tok := NewReportToken()
	if !validReportToken(tok) || tok == NewReportToken() || len(ReportTokenHash(tok)) != 64 || ReportTokenHash(tok) == tok {
		t.Fatal("token")
	}
	if s := (ServerOptions{ReportToken: tok}).Secrets(); len(s) != 1 || s[0] != tok {
		t.Fatal("token not redacted")
	}
}

// reportExec scripts a healthy server plus the agent scripts.
func reportExec(agentFails bool, journal string) *fakeExec {
	base := scripted(nil)
	return &fakeExec{priv: PrivRoot, handle: func(cmd, stdin string) (string, string, int) {
		switch {
		case strings.Contains(cmd, "switchyard-agent.service <<"):
			if agentFails {
				return "", "flag provided but not defined: -report", 7
			}
			return "ok\n", "", 0
		case strings.Contains(cmd, "journalctl -u switchyard-agent -n 6"):
			return journal, "", 0
		}
		return base(cmd, stdin)
	}}
}

type reportCalls struct {
	order    []string
	since    time.Time
	waited   time.Duration
	arrive   bool
	confErr  error
	startErr error
	hooks    ReportHooks
	removed  bool
	failed   bool
	confRuns int
}

func newReportCalls(arrive bool) *reportCalls {
	c := &reportCalls{arrive: arrive}
	c.hooks = ReportHooks{
		Configured: func(ctx context.Context) error {
			c.confRuns++
			c.order = append(c.order, "configured")
			return c.confErr
		},
		Started: func(context.Context) error {
			c.order = append(c.order, "started")
			return c.startErr
		},
		Failed:  func(context.Context) { c.failed = true; c.order = append(c.order, "failed") },
		Removed: func(context.Context) { c.removed = true; c.order = append(c.order, "removed") },
		Arrived: func(ctx context.Context, since time.Time, d time.Duration) bool {
			c.order = append(c.order, "arrived")
			c.since, c.waited = since, d
			return c.arrive
		},
	}
	return c
}

func deployRelayOnly(t *testing.T, ex *fakeExec, opts ServerOptions, hooks ReportHooks) (Job, DeployResult) {
	t.Helper()
	r := newRelay()
	var res DeployResult
	j := runJob(t, NewJobStore(), KindDeploy, DeployStepsOpts(r, opts, false), func(ctx context.Context, run *Run) error {
		var err error
		res, err = Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "rootpw-secret"}, ListenPort: r.ListenPort,
			BinarySource: SourceAuto, Owner: "abc:3", Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP},
			DialTCP: okTCP, Options: opts, Report: hooks})
		return err
	})
	return j, res
}

func callWith(ex *fakeExec, sub string) (call, int) {
	for i, c := range ex.calls {
		if strings.Contains(c.cmd, sub) {
			return c, i
		}
	}
	return call{}, -1
}

func TestDeployRelayOnlyReports(t *testing.T) {
	fakeAgentBinary(t)
	ex := reportExec(false, "")
	tok := NewReportToken()
	calls := newReportCalls(true)
	j, res := deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: testReportURL, ReportToken: tok}, calls.hooks)
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s %s", j.Status, j.Code, j.Error)
	}
	st := stepByID(j, StepAgent)
	if st.Status != StepDone || res.ReportState != ReportStateOK || !strings.Contains(st.Message, "主动") {
		t.Fatalf("agent step %+v state %q", st, res.ReportState)
	}
	if calls.waited != ReportWait || calls.since.IsZero() || strings.Join(calls.order, ",") != "configured,started,arrived" {
		t.Fatalf("hooks %+v", calls)
	}
	cfg, ci := callWith(ex, "bad report config")
	inst, ii := callWith(ex, "switchyard-agent.service <<")
	if ci < 0 || ii < ci || cfg.stdin == "" {
		t.Fatalf("report.json %d install %d", ci, ii)
	}
	var rc map[string]string
	if err := json.Unmarshal([]byte(cfg.stdin), &rc); err != nil || rc["url"] != testReportURL || rc["token"] != tok {
		t.Fatalf("report.json %q", cfg.stdin)
	}
	if !strings.Contains(cfg.cmd, "chown root:sy-relay") || !strings.Contains(cfg.cmd, "chmod 0640") {
		t.Fatal(cfg.cmd)
	}
	if !strings.Contains(inst.cmd, "run -report /etc/switchyard-relay/report.json\n") || strings.Contains(inst.cmd, "-api") {
		t.Fatal(inst.cmd)
	}
	for _, c := range ex.calls {
		if strings.Contains(c.cmd, tok) {
			t.Fatalf("token on a command line: %s", c.cmd)
		}
		if c.stdin != "" && strings.Contains(c.stdin, tok) && !strings.Contains(c.cmd, "bad report config") {
			t.Fatalf("token sent to %s", c.cmd)
		}
	}
	if strings.Contains(string(j.Result), tok) {
		t.Fatal("token in the job")
	}
}

func TestDeployServerReportWaitingAndStats(t *testing.T) {
	fakeAgentBinary(t)
	tok := NewReportToken()
	ex := reportExec(false, "-- Logs begin --\nsy-agent 2: reporting status to https://sub.example.com\nreport: cannot reach the panel: Post \"https://sub.example.com/sub/agent/report\": dial tcp: i/o timeout; retrying\n")
	ex.handle = func(h func(cmd, stdin string) (string, string, int)) func(cmd, stdin string) (string, string, int) {
		srv := scriptedServer(nil)
		return func(cmd, stdin string) (string, string, int) {
			if strings.Contains(cmd, "switchyard-agent") || strings.Contains(cmd, "report.json") {
				return h(cmd, stdin)
			}
			return srv(cmd, stdin)
		}
	}(ex.handle)
	r := testServer([]model.InboundSpec{{Key: "ss2022", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 21000}})
	r.HostKeyFingerprint = testFP
	sec := model.ServerSecrets{}
	calls := newReportCalls(false)
	opts := ServerOptions{StatsSecret: "0123abcd", Report: true, ReportURL: testReportURL, ReportToken: tok}
	var res DeployResult
	j := runJob(t, NewJobStore(), KindDeploy, DeployStepsOpts(r, opts, false), func(ctx context.Context, run *Run) error {
		var err error
		res, err = Deploy(ctx, run, DeployRequest{Relay: r, Credentials: Credentials{Password: "pw-secret"},
			BinarySource: SourceAuto, Owner: "abc:7", Cache: seededCache(t), Dialer: &fakeDialer{ex: ex, fp: testFP},
			DialTCP: okTCP, Secrets: &sec, Options: opts, Report: calls.hooks})
		return err
	})
	if j.Status != JobSucceeded {
		t.Fatalf("job %s %s %s", j.Status, j.Code, j.Error)
	}
	st := stepByID(j, StepAgent)
	if st.Title != "状态上报和用量采集" || st.Status != StepWarn || res.ReportState != ReportStateWaiting {
		t.Fatalf("agent step %+v state %q", st, res.ReportState)
	}
	if !strings.Contains(st.Message, "服务器上的上报程序连不上 "+testReportURL+"（") || !strings.Contains(st.Message, "i/o timeout") ||
		!strings.Contains(st.Message, "打开页面时会改用 SSH 获取状态") || strings.Contains(st.Message, "Logs begin") || !strings.Contains(st.Message, "用量") {
		t.Fatalf("message %q", st.Message)
	}
	inst, _ := callWith(ex, "switchyard-agent.service <<")
	if !strings.Contains(inst.cmd, "-dir /var/lib/switchyard-relay/usage -report /etc/switchyard-relay/report.json\n") {
		t.Fatal(inst.cmd)
	}
	if _, i := callWith(ex, "agent.secret.new"); i < 0 {
		t.Fatal("usage secret not written")
	}
	if calls.confRuns != 1 || calls.removed {
		t.Fatalf("hooks %+v", calls)
	}
}

func TestDeployReportImpossible(t *testing.T) {
	fakeAgentBinary(t)
	// relay-only without a URL: the agent is removed, the step explains why
	ex := reportExec(false, "")
	calls := newReportCalls(true)
	j, res := deployRelayOnly(t, ex, ServerOptions{Report: true}, calls.hooks)
	st := stepByID(j, StepAgent)
	if j.Status != JobSucceeded || st.Status != StepWarn || st.Message != NoReportURLText || res.ReportState != ReportStateOff || !calls.removed {
		t.Fatalf("step %+v state %q hooks %+v", st, res.ReportState, calls)
	}
	if _, i := callWith(ex, "systemctl disable --now switchyard-agent"); i < 0 {
		t.Fatal("agent not removed")
	}
	if _, i := callWith(ex, "bad report config"); i >= 0 {
		t.Fatal("report.json written")
	}
	// plain http to a public host: refused with the caller's reason
	ex = reportExec(false, "")
	calls = newReportCalls(true)
	j, res = deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: "http://sub.example.com/sub/agent/report",
		ReportToken: NewReportToken(), ReportWhy: "订阅地址不是 https"}, calls.hooks)
	if st := stepByID(j, StepAgent); st.Message != "订阅地址不是 https" || res.ReportState != ReportStateOff || calls.confRuns != 0 {
		t.Fatalf("step %+v", st)
	}
	if _, i := callWith(ex, "bad report config"); i >= 0 {
		t.Fatal("token sent over http")
	}
}

func TestDeployReportFailures(t *testing.T) {
	fakeAgentBinary(t)
	// the agent does not start: Configured ran (report.json is there)
	ex := reportExec(true, "")
	calls := newReportCalls(true)
	j, res := deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: testReportURL, ReportToken: NewReportToken()}, calls.hooks)
	st := stepByID(j, StepAgent)
	if j.Status != JobSucceeded || st.Status != StepWarn || res.ReportState != ReportStateFailed || calls.confRuns != 1 ||
		!strings.Contains(st.Log, "flag provided") || strings.Join(calls.order, ",") != "configured,failed" {
		t.Fatalf("step %+v state %q hooks %+v", st, res.ReportState, calls)
	}
	// report.json cannot be written: the old hash stays (no Configured)
	ex = reportExec(false, "")
	h := ex.handle
	ex.handle = func(cmd, stdin string) (string, string, int) {
		if strings.Contains(cmd, "bad report config") {
			return "", "read-only file system", 1
		}
		return h(cmd, stdin)
	}
	calls = newReportCalls(true)
	j, res = deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: testReportURL, ReportToken: NewReportToken()}, calls.hooks)
	if st := stepByID(j, StepAgent); st.Status != StepWarn || res.ReportState != ReportStateFailed || calls.confRuns != 0 || len(calls.order) != 0 {
		t.Fatalf("step %+v hooks %+v", st, calls)
	}
	// saving the hash fails: warn, no wait
	ex = reportExec(false, "")
	calls = newReportCalls(true)
	calls.confErr = errors.New("database is locked")
	j, res = deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: testReportURL, ReportToken: NewReportToken()}, calls.hooks)
	if st := stepByID(j, StepAgent); st.Status != StepWarn || !strings.Contains(st.Message, "database is locked") || res.ReportState != ReportStateWaiting ||
		strings.Join(calls.order, ",") != "configured" {
		t.Fatalf("step %+v hooks %+v", st, calls)
	}
	// storing the hash once the agent runs fails: warn, no wait
	ex = reportExec(false, "")
	calls = newReportCalls(true)
	calls.startErr = errors.New("disk I/O error")
	j, res = deployRelayOnly(t, ex, ServerOptions{Report: true, ReportURL: testReportURL, ReportToken: NewReportToken()}, calls.hooks)
	if st := stepByID(j, StepAgent); st.Status != StepWarn || !strings.Contains(st.Message, "disk I/O error") || res.ReportState != ReportStateWaiting ||
		strings.Join(calls.order, ",") != "configured,started" {
		t.Fatalf("step %+v hooks %+v", st, calls)
	}
	// without Report the relay-only deploy has no agent step and runs no agent script
	ex = reportExec(false, "")
	j, res = deployRelayOnly(t, ex, ServerOptions{}, ReportHooks{})
	if _, i := callWith(ex, "switchyard-agent"); i >= 0 || res.ReportState != "" || stepByID(j, StepAgent).ID != "" {
		t.Fatal("pre-v0.33 relay-only deploy touched the agent")
	}
}
