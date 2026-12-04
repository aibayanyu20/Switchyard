package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// v10Exec answers like apiFakeExec plus sy-agent export / detect_legacy.
type v10Exec struct {
	apiFakeExec
	mu2    sync.Mutex
	export string
	detect string
}

func (f *v10Exec) Run(ctx context.Context, cmd string, stdin io.Reader, root bool) (string, string, int, error) {
	f.mu2.Lock()
	exp, det := f.export, f.detect
	f.mu2.Unlock()
	switch {
	case strings.Contains(cmd, "sy-agent export"):
		f.apiFakeExec.Run(ctx, cmd, stdin, root)
		return exp, "", 0, nil
	case cmd == "bash -s":
		f.apiFakeExec.Run(ctx, cmd, stdin, root)
		return det, "", 0, nil
	}
	return f.apiFakeExec.Run(ctx, cmd, stdin, root)
}

type v10Dialer struct{ ex *v10Exec }

func (d *v10Dialer) Dial(_ context.Context, _ relay.Target, _ relay.Credentials, wantFP string) (relay.Executor, string, error) {
	if wantFP != "" && wantFP != apiTestFP {
		return nil, apiTestFP, &relay.Error{Code: relay.CodeHostKeyMismatch, Msg: "mismatch"}
	}
	return d.ex, apiTestFP, nil
}

// lastConfig returns the newest uploaded server config.
func (f *v10Exec) lastConfig() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.stdin) - 1; i >= 0; i-- {
		if strings.Contains(f.stdin[i], `"inbounds"`) {
			return f.stdin[i]
		}
	}
	return ""
}

func (f *v10Exec) configs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.stdin {
		if strings.Contains(s, `"inbounds"`) {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestV10SubscribersUsageExternal(t *testing.T) {
	e := newAuthedEnv(t)
	ex := &v10Exec{}
	e.srv.dialer = &v10Dialer{ex: ex}
	ctx := context.Background()
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}, {"catalogId": "hysteria2", "port": tcpPort}, {"catalogId": "ss2022"}}})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "saveCredentials": true}), 202).json(t, &jj)
	job := e.waitJob(jj.Job.ID)
	if job.Status != relay.JobSucceeded {
		b, _ := json.Marshal(job)
		t.Fatalf("deploy %s", b)
	}
	if st := stepByID(job, relay.StepAgent); st != relay.StepDone && st != relay.StepWarn {
		t.Fatalf("agent step %v", st)
	}
	cfg := ex.lastConfig()
	if !strings.Contains(cfg, `"clash_api"`) || !strings.Contains(cfg, `"auth_user"`) {
		t.Fatalf("stats not configured:\n%s", cfg)
	}
	var sv relayView
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", srv.ID), nil), 200).json(t, &sv)
	if sv.PendingDeploy {
		t.Fatal("pending right after deploy")
	}

	// --- subscriber: default profile, auto redeploy with its user
	before := ex.configs()
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "alice"}), 201).json(t, &sub)
	if sub.Token == "" || sub.RuleProfileID == nil || sub.Servers != 1 || sub.URLs["clash"] == "" {
		t.Fatalf("%+v", sub)
	}
	waitFor(t, "auto redeploy", func() bool { return ex.configs() > before && e.srv.jobs.Active(srv.ID) == "" })
	cfg = ex.lastConfig()
	if !strings.Contains(cfg, `"name": "s`+fmt.Sprint(sub.ID)+`"`) {
		t.Fatalf("subscriber user missing:\n%s", cfg)
	}

	// --- subscription port
	subTS := httptest.NewServer(e.srv.SubHandler())
	defer subTS.Close()
	get := func(path, ua string) (*http.Response, string) {
		req, _ := http.NewRequest("GET", subTS.URL+path, nil)
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r, string(b)
	}
	r, body := get("/sub/"+sub.Token+"/clash", "")
	if r.StatusCode != 200 || r.Header.Get("subscription-userinfo") == "" {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
		Rules   []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Proxies) != 2 { // ss2022 cannot carry subscribers
		t.Fatalf("proxies %d:\n%s", len(doc.Proxies), body)
	}
	stored, _ := e.st.GetRelay(ctx, srv.ID)
	sec, _ := e.srv.sealer.OpenSecrets(srv.ID, stored.InboundSecrets)
	for _, v := range relay.SecretValues(sec) {
		if strings.Contains(body, v) && len(v) > 30 && !strings.Contains(v, "-----") {
			// owner credentials must not leak into a subscriber's subscription
			if v == sec.Inbounds["vless-reality"].UUID || v == sec.Inbounds["hysteria2"].Password {
				t.Fatal("owner credentials in the subscription")
			}
		}
	}
	// the default profile uses the built-in categories, served by the panel
	if !strings.Contains(body, "RULE-SET,user-builtin-cn,DIRECT,no-resolve") || !strings.Contains(body, "RULE-SET,user-builtin-ai,节点选择,no-resolve") ||
		strings.Contains(body, "RULE-SET,user-builtin-ads") || strings.Contains(body, "GEOSITE,") {
		t.Fatalf("default profile rules missing:\n%s", body)
	}
	for file, want := range map[string]string{
		"user-builtin-ai.clash":            "IP-CIDR,160.79.104.0/21\n",
		"user-builtin-ai.shadowrocket":     "IP-CIDR,160.79.104.0/21,no-resolve\n",
		"user-builtin-ai.quanx":            "HOST-SUFFIX,claude.ai,proxy\n",
		"user-builtin-ai.quanx-host":       "HOST-SUFFIX,claude.ai,proxy\n",
		"user-builtin-ai.quanx-ip":         "IP-CIDR,160.79.104.0/21,proxy\n",
		"user-builtin-ai.json":             `"claude.ai"`,
		"user-builtin-ai-ip.json":          `"160.79.104.0/21"`,
		"geoip-cn.json":                    `"ip_cidr"`,
		"user-builtin-social.shadowrocket": "DOMAIN-SUFFIX,x.com\n",
	} {
		if r, b := get("/sub/"+sub.Token+"/rules/"+file, ""); r.StatusCode != 200 || !strings.Contains(b, want) {
			t.Errorf("%s: %d, missing %q", file, r.StatusCode, want)
		}
	}
	for _, file := range []string{"user-builtin-ads.clash", "geosite-cn.json", "user-nope.clash", "rule-0123456789abcdef.quanx"} {
		if r, _ := get("/sub/"+sub.Token+"/rules/"+file, ""); r.StatusCode != 404 {
			t.Errorf("%s: %d", file, r.StatusCode)
		}
	}
	// sing-box gets every list from the panel, none from GitHub
	if _, b := get("/sub/"+sub.Token+"/singbox", ""); strings.Contains(b, "github") || !strings.Contains(b, "/rules/geoip-cn.json") {
		t.Errorf("sing-box lists:\n%s", b)
	}
	r, body = get("/sub/"+sub.Token, "Shadowrocket/2070")
	if dec, err := base64.StdEncoding.DecodeString(body); err != nil || !strings.Contains(string(dec), "vless://") {
		t.Fatalf("links: %v %q", err, body)
	}
	if r, _ := get("/sub/"+strings.Repeat("A", 43), ""); r.StatusCode != 404 {
		t.Fatalf("unknown token %d", r.StatusCode)
	}
	waitFor(t, "fetch log", func() bool {
		l, _ := e.st.ListFetchLog(ctx, sub.ID, 10)
		return len(l) >= 2
	})

	// --- usage pull, quota pause, alert, redeploy without the user
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	ex.mu2.Lock()
	ex.export = fmt.Sprintf(`{"hour":%d,"users":{"s%d":{"up":600,"down":500,"conns":3,"ips":1},"u":{"up":1,"down":2}},"rx":5000,"tx":4000}`+"\n", h, sub.ID)
	ex.mu2.Unlock()
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", sub.ID), map[string]any{"quotaBytes": 1000}), 200)
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
	before = ex.configs()
	var pr struct {
		Results []pullResult `json:"results"`
	}
	e.mustStatus(e.do("POST", "/api/usage/refresh", nil), 200).json(t, &pr)
	if len(pr.Results) != 1 || !pr.Results[0].OK {
		t.Fatalf("%+v", pr)
	}
	x, _ := e.st.GetSubscriber(ctx, sub.ID)
	if x.PausedReason != model.PauseQuota {
		t.Fatalf("not paused: %+v", x)
	}
	al, _ := e.st.ListAlerts(ctx, false)
	if len(al) == 0 || al[0].Kind != "quota_used" {
		t.Fatalf("alerts %+v", al)
	}
	waitFor(t, "redeploy without user", func() bool { return ex.configs() > before && e.srv.jobs.Active(srv.ID) == "" })
	if strings.Contains(ex.lastConfig(), `"name": "s`+fmt.Sprint(sub.ID)+`"`) {
		t.Fatal("paused user still on the server")
	}
	var sum struct {
		KPI    map[string]int64 `json:"kpi"`
		Series []seriesOut      `json:"series"`
	}
	e.mustStatus(e.do("GET", "/api/usage/summary?range=24h", nil), 200).json(t, &sum)
	if sum.KPI["rangeTotal"] != 1103 || len(sum.Series) != 2 || sum.Series[0].Name != "alice" {
		t.Fatalf("%+v", sum)
	}
	e.mustStatus(e.do("GET", "/api/usage/servers", nil), 200)
	e.mustStatus(e.do("GET", "/api/usage/subscribers", nil), 200)
	if r := e.do("GET", "/api/usage/export.csv?range=7d", nil); r.status != 200 || !strings.Contains(string(r.body), "alice") {
		t.Fatalf("csv %d %s", r.status, r.body)
	}
	// renew lifts the pause
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/subscribers/%d/renew", sub.ID), map[string]any{"resetUsage": true}), 200)
	x, _ = e.st.GetSubscriber(ctx, sub.ID)
	if x.PausedReason != "" {
		t.Fatal("renew did not resume")
	}
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })

	// --- external subscription
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=1000; expire=4102444800")
		io.WriteString(w, `proxies:
  - {name: "HK 01", type: ss, server: hk.example.net, port: 8388, cipher: aes-256-gcm, password: "p1"}
proxy-groups:
  - {name: "Proxy", type: select, proxies: ["HK 01"]}
rules:
  - DOMAIN-SUFFIX,openai.com,Proxy
  - DOMAIN-SUFFIX,cn-only.example,DIRECT
  - PROCESS-NAME,x,DIRECT
  - MATCH,Proxy
`)
	}))
	defer provider.Close()
	var created struct {
		Subscription model.ExternalSub      `json:"subscription"`
		Result       model.ExtRefreshResult `json:"result"`
		Error        string                 `json:"error"`
	}
	e.mustStatus(e.do("POST", "/api/external-subs", map[string]any{"name": "机场A", "url": provider.URL + "/sub?token=secret"}), 201).json(t, &created)
	if created.Error != "" || created.Result.Added != 1 || created.Result.Rules != 2 || created.Subscription.Userinfo == nil {
		t.Fatalf("%+v", created)
	}
	if strings.Contains(string(e.do("GET", "/api/external-subs", nil).body), "token=secret") {
		t.Fatal("subscription URL leaked")
	}
	nodes, _ := e.st.ListNodes(ctx)
	var extNode model.Node
	for _, n := range nodes {
		if n.ExtSubID != nil {
			extNode = n
		}
	}
	if len(extNode.ExtRules) != 2 {
		t.Fatalf("ext rules on node: %+v", extNode.ExtRules)
	}
	// editing the outbound of an external node is refused, deleting too
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/nodes/%d", extNode.ID), nil), 409)
	// a local device on that node: our global rule first, external after
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []map[string]any{
		{"enabled": true, "match": map[string]any{"domainSuffix": []string{"openai.com"}}, "outbound": "direct"}}}), 200)
	var dev struct {
		Device model.Device `json:"device"`
	}
	r2 := e.do("POST", "/api/devices", map[string]any{"name": "phone", "username": "phone", "defaultOutbound": fmt.Sprintf("node:%d", extNode.ID)})
	if r2.status != 201 && r2.status != 200 {
		t.Fatalf("device %d %s", r2.status, r2.body)
	}
	r2.json(t, &dev)
	var eff struct {
		Rules []model.EffectiveRule `json:"rules"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/devices/%d/effective-rules", dev.Device.ID), nil), 200).json(t, &eff)
	if len(eff.Rules) != 3 || eff.Rules[0].Layer != model.LayerGlobal || eff.Rules[1].Layer != model.LayerExternal ||
		eff.Rules[2].Rule.Outbound != model.OutboundDirect {
		t.Fatalf("%+v", eff.Rules)
	}
	// subscriber with external nodes: ours before theirs, their MATCH last
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", sub.ID), map[string]any{"includeExternal": true}), 200)
	_, body = get("/sub/"+sub.Token+"/clash", "")
	iOurs := strings.Index(body, "RULE-SET,user-builtin-cn,DIRECT")
	iTheirs := strings.Index(body, "DOMAIN-SUFFIX,openai.com,机场A")
	if iOurs < 0 || iTheirs < 0 || iOurs > iTheirs || !strings.Contains(body, "MATCH,节点选择") {
		t.Fatalf("order:\n%s", body)
	}
	// group mapping: their Proxy → direct
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/external-subs/%d/groups", created.Subscription.ID), map[string]any{"targets": map[string]string{"Proxy": "direct"}}), 200)
	_, body = get("/sub/"+sub.Token+"/clash", "")
	if !strings.Contains(body, "DOMAIN-SUFFIX,openai.com,DIRECT") {
		t.Fatalf("group mapping not applied:\n%s", body)
	}
	var prev map[string]any
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=quanx", sub.ID), nil), 200).json(t, &prev)
	if prev["body"] == "" {
		t.Fatal("preview")
	}
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })

	// 含外部订阅节点 counts what the person really gets
	subCount := func() subscriberView {
		var v subscriberView
		e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d", sub.ID), nil), 200).json(t, &v)
		return v
	}
	if v := subCount(); v.ExternalNodes != 1 {
		t.Fatalf("externalNodeCount = %d, want 1", v.ExternalNodes)
	}
	var list []subscriberView
	e.mustStatus(e.do("GET", "/api/subscribers", nil), 200).json(t, &list)
	if len(list) != 1 || list[0].ExternalNodes != 1 {
		t.Fatalf("list externalNodeCount: %+v", list)
	}
	// deleting the external subscription: no external nodes left (the one the
	// device uses stays as an ordinary node), the opt-in itself is kept
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/external-subs/%d", created.Subscription.ID), nil), 200)
	if v := subCount(); v.ExternalNodes != 0 || !v.IncludeExternal {
		t.Fatalf("after delete: count %d include %v", v.ExternalNodes, v.IncludeExternal)
	}
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
}

func TestV10AdoptLegacy(t *testing.T) {
	e := newAuthedEnv(t)
	pws := base64.StdEncoding.EncodeToString([]byte("old-pass-1\nold-pass-2"))
	ex := &v10Exec{detect: "legacy=A1\ndomain=t.example.com\nport=443\npasswords_b64=" + pws + "\ncert_path=\nkey_path=\ncert_not_after=\nservice=trojan\nwebroot=/usr/share/nginx/html\ndownload_dir=\nowner=\ndetails=trojan-gfw\n"}
	e.srv.dialer = &v10Dialer{ex: ex}
	srv := e.mkServer(map[string]any{"name": "老机器", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	var out map[string]any
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{"credentials": map[string]string{"password": "pw"}}), 200).json(t, &out)
	if out["adoptable"] != true {
		t.Fatalf("%+v", out)
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{"credentials": map[string]string{"password": "pw"}, "apply": true}), 400)
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/adopt", srv.ID), map[string]any{"credentials": map[string]string{"password": "pw"}, "apply": true, "acmeEmail": "me@example.com"}), 200).json(t, &out)
	if c, _ := out["created"].([]any); len(c) != 2 {
		t.Fatalf("%+v", out)
	}
	rl, _ := e.st.GetRelay(context.Background(), srv.ID)
	found := false
	for _, sp := range rl.Inbounds {
		if sp.Protocol == "trojan" && sp.Port == 443 && sp.Domain == "t.example.com" && sp.Fallback == relay.FallbackNginx {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", rl.Inbounds)
	}
	subs, _ := e.st.ListSubscribers(context.Background())
	opts, err := e.srv.serverOptions(context.Background(), rl)
	if err != nil || len(subs) != 2 || len(opts.Users) != 2 {
		t.Fatalf("%v %d %+v", err, len(subs), opts.Users)
	}
	var key string
	for _, sp := range rl.Inbounds {
		if sp.Protocol == "trojan" {
			key = sp.Key
		}
	}
	if opts.Users[0].Creds[key].Password != "old-pass-1" {
		t.Fatalf("legacy password not kept: %+v", opts.Users[0].Creds)
	}
	steps := relay.DeployStepsFor(rl, true, true)
	if steps[1].ID != relay.StepLegacy {
		t.Fatalf("%+v", steps)
	}
}

func TestV10RuleSetEndpoint(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "work", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"corp.example"}}, {IPCIDR: []string{"10.8.0.0/16"}}}}}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "bob"}), 201).json(t, &sub)
	// only sets bob's own rules reference are served
	e.srv.dataDir = t.TempDir()
	prof, err := e.st.GetRuleProfile(ctx, *sub.RuleProfileID)
	if err != nil {
		t.Fatal(err)
	}
	prof.Rules = append(prof.Rules, model.ProfileRule{Enabled: true, Match: model.RuleMatch{RuleSet: []string{"work"}}, Target: "direct"})
	if _, err := e.st.SaveRuleProfile(ctx, prof); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	for f, want := range map[string]string{"clash": "DOMAIN-SUFFIX,corp.example\n", "quanx": "IP-CIDR,10.8.0.0/16,proxy\n"} {
		r, err := http.Get(ts.URL + "/sub/" + sub.Token + "/rules/user-work." + f)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Fatalf("%s: %d %q", f, r.StatusCode, b)
		}
	}
	if r, _ := http.Get(ts.URL + "/sub/" + sub.Token + "/rules/../x.clash"); r.StatusCode == 200 {
		t.Fatal("path traversal")
	}
	// rate limit on unknown tokens
	got429 := false
	for i := 0; i < 20; i++ {
		r, _ := http.Get(ts.URL + "/sub/" + strings.Repeat("B", 43))
		if r.StatusCode == 429 {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("no rate limit")
	}
}
