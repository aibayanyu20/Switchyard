package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/reqlog"
	"switchyard/internal/store"
)

// logStream is a Clash API that streams the lines sent to it.
func logStream(t *testing.T) (string, chan string) {
	t.Helper()
	lines := make(chan string, 100)
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/logs" || r.URL.Query().Get("level") != "debug" || r.Header.Get("Authorization") != "Bearer s3cret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(200)
		// like sing-box: no header before the first line
		for {
			select {
			case <-stop:
				return
			case <-r.Context().Done():
				return
			case l := <-lines:
				_ = json.NewEncoder(w).Encode(map[string]string{"type": "debug", "payload": l})
				w.(http.Flusher).Flush()
			}
		}
	}))
	t.Cleanup(func() { close(stop); srv.Close() })
	return strings.TrimPrefix(srv.URL, "http://"), lines
}

func (e *testEnv) requests() requestList {
	e.t.Helper()
	var l requestList
	e.mustStatus(e.do("GET", "/api/requests", nil), 200).json(e.t, &l)
	return l
}

func (e *testEnv) waitRequests(what string, ok func(requestList) bool) requestList {
	e.t.Helper()
	var l requestList
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if l = e.requests(); ok(l) {
			return l
		}
	}
	e.t.Fatalf("%s: %+v", what, l)
	return l
}

func sites(l requestList) string {
	var out []string
	for _, x := range l.Sites {
		out = append(out, fmt.Sprintf("%d %s %s x%d", x.DeviceID, x.Kind, x.Site, x.Hits))
	}
	return strings.Join(out, ", ")
}

func TestRequestLog(t *testing.T) {
	addr, lines := logStream(t)
	e := newEnv(t, "/nonexistent/sing-box", addr)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	a := e.mkDevice(map[string]any{"name": "a", "defaultOutbound": "direct", "username": "dev-a"})
	b := e.mkDevice(map[string]any{"name": "b", "defaultOutbound": "direct", "username": "dev-b"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.srv.RunRequestLog(ctx) }()
	defer func() { cancel(); <-done }()

	n := 0
	visit := func(user, host, rule, action string, more ...string) {
		n++
		lines <- fmt.Sprintf("[%d 0ms] inbound/mixed[in-proxy]: inbound connection from 10.0.0.5:49741", n)
		lines <- fmt.Sprintf("[%d 0ms] inbound/mixed[in-proxy]: [%s] inbound connection to %s:443", n, user, host)
		lines <- fmt.Sprintf("[%d 1ms] router: match[3] auth_user=%s%s => %s", n, user, rule, action)
		for _, m := range more {
			lines <- fmt.Sprintf("[%d 2ms] %s", n, m)
		}
	}
	if l := e.requests(); l.Settings.Enabled || l.Reading || len(l.Sites) != 0 {
		t.Fatalf("must be off: %+v", l)
	}
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": true, "deviceIds": []int64{}}), 400)
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": true, "deviceIds": []int64{a.ID, 999}}), 200)
	e.waitRequests("reading", func(l requestList) bool { return l.Reading })

	visit("dev-b", "secret.example.net", "", "route(direct)")
	visit("dev-a", "www.example.co.uk", "", "route(direct)")
	visit("dev-a", "cdn.example.co.uk", "", "route(direct)")
	visit("dev-a", "x.doubleclick.net", " rule_set=user-builtin-ads", "reject")
	visit("dev-a", "once.example.org", " domain_suffix=example.org", "route(direct)", "connection: open connection to once.example.org:443 using outbound/direct[direct]: dial tcp: i/o timeout")
	visit("dev-a", "twice.example.com", " domain_suffix=example.com", "route(direct)", "connection: open connection to twice.example.com:443 using outbound/direct[direct]: dial tcp: connection refused")
	visit("dev-a", "twice.example.com", " domain_suffix=example.com", "route(direct)", "connection: open connection to twice.example.com:443 using outbound/direct[direct]: dial tcp: connection refused")
	visit("dev-a", "last.example", "", "route(direct)")
	l := e.waitRequests("sites", func(l requestList) bool { return strings.Contains(sites(l), "last.example") && len(l.Sites) >= 4 })
	if len(l.Sites) != 4 {
		t.Fatalf("sites: %s", sites(l))
	}
	by := map[string]requestSite{}
	for _, x := range l.Sites {
		if x.DeviceID != a.ID {
			t.Fatalf("a device that is not covered: %+v", x)
		}
		by[x.Site] = x
	}
	if x := by["example.co.uk"]; x.Kind != "unmatched" || x.Hits != 2 || x.HostCount != 2 || x.Outbound != "direct" || x.DeviceName != "a" {
		t.Errorf("merged: %+v", x)
	}
	if x := by["doubleclick.net"]; x.Kind != "blocked" || x.Outbound != "block" || x.Rule != "广告与恶意网站" && x.Rule == "" {
		t.Errorf("blocked: %+v", x)
	}
	if x := by["example.com"]; x.Kind != "failed" || x.Error != "对方拒绝连接" || x.Rule != "example.com" {
		t.Errorf("failed: %+v", x)
	}

	// ignoring
	e.mustStatus(e.do("POST", "/api/requests/ignore", map[string]any{"sites": []string{"example.co.uk"}}), 200)
	visit("dev-a", "www.example.co.uk", "", "route(direct)")
	visit("dev-a", "next.example", "", "route(direct)")
	l = e.waitRequests("next", func(l requestList) bool { return strings.Contains(sites(l), "next.example") })
	if strings.Contains(sites(l), "example.co.uk") || len(l.Ignored) != 1 {
		t.Fatalf("ignored: %s %v", sites(l), l.Ignored)
	}
	e.mustStatus(e.do("DELETE", "/api/requests/ignore/example.co.uk", nil), 200)
	visit("dev-a", "www.example.co.uk", "", "route(direct)")
	e.waitRequests("listed again", func(l requestList) bool { return strings.Contains(sites(l), "example.co.uk") })

	// other devices, then off: nothing is kept
	e.mustStatus(e.do("DELETE", "/api/requests?kind=blocked", nil), 200)
	if l = e.requests(); strings.Contains(sites(l), "blocked") || len(l.Sites) == 0 {
		t.Fatalf("clear one kind: %s", sites(l))
	}
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": true, "deviceIds": []int64{b.ID}}), 200)
	if l = e.requests(); len(l.Sites) != 0 {
		t.Fatalf("rows of a device switched off: %s", sites(l))
	}
	e.mustStatus(e.do("PUT", "/api/requests/settings", map[string]any{"enabled": false, "deviceIds": []int64{b.ID}}), 200)
	e.waitRequests("stopped", func(l requestList) bool { return !l.Reading })
}

// addRequest puts a row into the log.
func (e *testEnv) addRequest(dev int64, kind, host string) {
	e.t.Helper()
	now := time.Now()
	if err := e.st.AddRequests(context.Background(), []store.RequestRow{{RequestKey: store.RequestKey{DeviceID: dev, Kind: kind, Host: host}, Site: siteOf(host), Hits: 3, FirstSeen: now, LastSeen: now}}); err != nil {
		e.t.Fatal(err)
	}
}

func ruleLines(rules []model.Rule) string {
	var out []string
	for _, r := range rules {
		m := strings.Join(append(append(append(append([]string{}, r.Match.RuleSet...), r.Match.Domain...), r.Match.DomainSuffix...), r.Match.IPCIDR...), "+")
		out = append(out, r.Stage+m+">"+string(r.Outbound))
	}
	return strings.Join(out, " ")
}

func TestRequestRules(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	node := e.mkNode("n1")
	ref := fmt.Sprintf("node:%d", node)
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": "direct", "inheritGlobalRules": true, "rules": []map[string]any{
		{"match": map[string]any{"ruleSet": []string{"builtin-ads"}}, "outbound": "block"},
		{"match": map[string]any{"ruleSet": []string{"builtin-ai"}}, "outbound": ref, "note": "AI"},
	}})
	if err := e.st.SetRequestLog(ctx, store.RequestLogSettings{Enabled: true, DeviceIDs: []int64{d.ID}, Unknown: true}); err != nil {
		t.Fatal(err)
	}
	rules := func() string {
		x, err := e.st.GetDevice(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ruleLines(x.Rules)
	}
	type answer struct {
		Changes []requestChange `json:"changes"`
		Apply   *ApplyResult    `json:"apply"`
	}
	post := func(dry bool, items ...requestItem) answer {
		t.Helper()
		var a answer
		e.mustStatus(e.do("POST", "/api/requests/rules", map[string]any{"items": items, "dryRun": dry}), 200).json(t, &a)
		for _, c := range a.Changes {
			for _, i := range c.Items {
				if i.Warning != "" {
					t.Errorf("%s: %s", i.Host, i.Warning)
				}
			}
		}
		return a
	}
	dev := func(kind, host, target string) requestItem {
		return requestItem{DeviceID: d.ID, Kind: kind, Host: host, Scope: "device", Target: target}
	}

	// the site of a request is inspected
	var ins struct {
		Now    struct{ Layer string }
		Scopes []requestScope
	}
	e.mustStatus(e.do("POST", "/api/requests/inspect", map[string]any{"deviceId": d.ID, "host": "203.0.113.9"}), 200).json(t, &ins)
	if ins.Now.Layer != "default" || len(ins.Scopes) != 2 || ins.Scopes[0].Scope != "device" || len(ins.Scopes[0].Categories) != 2 {
		t.Fatalf("inspect: %+v", ins)
	}

	// a dry run changes nothing
	e.addRequest(d.ID, "unmatched", "www.a-site.com")
	e.addRequest(d.ID, "unmatched", "other.net")
	before := rules()
	if a := post(true, dev("unmatched", "a-site.com", ref)); a.Apply != nil || len(a.Changes) != 1 || a.Changes[0].Items[0].Note != noteRequests {
		t.Fatalf("dry run: %+v", a)
	}
	if rules() != before || len(e.requests().Sites) != 2 {
		t.Fatal("the dry run saved something")
	}

	// unmatched: at the end, together; into a category: before its rule
	ai := dev("unmatched", "my-ai.dev", "")
	ai.Category = "builtin-ai"
	if a := post(false, dev("unmatched", "a-site.com", ref), dev("unmatched", "b-site.com", ref), dev("unmatched", "203.0.113.9", "direct"), ai); a.Apply == nil {
		t.Fatal("not applied")
	}
	want := "builtin-ads>block my-ai.dev>" + ref + " builtin-ai>" + ref + " a-site.com+b-site.com>" + ref + " 203.0.113.9/32>direct"
	if rules() != want {
		t.Fatalf("rules:\n%s\nwant\n%s", rules(), want)
	}
	if l := e.requests(); sites(l) != fmt.Sprintf("%d unmatched other.net x3", d.ID) {
		t.Fatalf("decided requests must go: %s", sites(l))
	}

	// blocked: at the top; a subdomain with another exit stays first
	exact := dev("blocked", "x.doubleclick.net", "direct")
	exact.Exact = true
	post(false, exact)
	post(false, dev("blocked", "doubleclick.net", ref))
	post(false, dev("blocked", "ad.doubleclick.net", "direct"))
	if got := rules(); !strings.HasPrefix(got, "x.doubleclick.net+ad.doubleclick.net>direct doubleclick.net>"+ref+" builtin-ads>block ") {
		t.Fatalf("top rules: %s", got)
	}
	// another decision about the same site replaces the first
	post(false, dev("blocked", "doubleclick.net", "direct"))
	if got := rules(); !strings.HasPrefix(got, "x.doubleclick.net+ad.doubleclick.net+doubleclick.net>direct builtin-ads>block ") {
		t.Fatalf("decided again: %s", got)
	}

	// global, for a LAN client that is no device
	e.addRequest(0, "blocked", "lan.example.com")
	e.addRequest(d.ID, "blocked", "lan.example.com")
	post(false, requestItem{Kind: "blocked", Host: "lan.example.com", Scope: "global", Target: "direct"},
		requestItem{Kind: "unmatched", Host: "lan2.example.com", Scope: "global", Target: ref})
	g, _ := e.st.GetGlobalRules(ctx)
	if ruleLines(g) != "prelan.example.com>direct lan2.example.com>"+ref {
		t.Fatalf("global: %s", ruleLines(g))
	}
	if l := e.requests(); strings.Contains(sites(l), "example.com") {
		t.Fatalf("a global rule is for every device: %s", sites(l))
	}

	// refused, and then nothing of it is saved
	before = rules()
	for name, it := range map[string]requestItem{
		"no exit":     dev("unmatched", "c.com", ""),
		"bad exit":    dev("unmatched", "c.com", "node:999"),
		"bad host":    dev("unmatched", "c com", "direct"),
		"bad kind":    dev("x", "c.com", "direct"),
		"no profile":  {DeviceID: d.ID, Kind: "unmatched", Host: "c.com", Scope: "profile", Target: "direct"},
		"no device":   {DeviceID: 99, Kind: "unmatched", Host: "c.com", Scope: "device", Target: "direct"},
		"no category": {DeviceID: d.ID, Kind: "unmatched", Host: "c.com", Scope: "device", Category: "builtin-game"},
	} {
		if r := e.do("POST", "/api/requests/rules", map[string]any{"items": []requestItem{dev("unmatched", "fine.com", "direct"), it}}); r.status != 400 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if rules() != before {
		t.Fatal("a refused request was saved")
	}

	// blocked on purpose: not listed again
	post(false, dev("unmatched", "unwanted.com", "block"))
	e.addRequest(d.ID, "blocked", "www.unwanted.com")
	e.addRequest(0, "blocked", "www.unwanted.com")
	if l := e.requests(); sites(l) != fmt.Sprintf("%d unmatched other.net x3, 0 blocked unwanted.com x3", d.ID) && sites(l) != fmt.Sprintf("0 blocked unwanted.com x3, %d unmatched other.net x3", d.ID) {
		t.Fatalf("blocked on purpose: %s", sites(l))
	}

	// a 前置 global rule still decides: say so
	var a answer
	e.mustStatus(e.do("POST", "/api/requests/rules", map[string]any{"dryRun": true, "items": []requestItem{dev("blocked", "lan.example.com", ref)}}), 200).json(t, &a)
	if w := a.Changes[0].Items[0].Warning; !strings.Contains(w, "前置全局规则") {
		t.Fatalf("warning: %q", w)
	}
}

func TestRequestRulesProfile(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	p, err := e.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "方案", Groups: []model.ProfileGroup{{ID: 2, Name: "g", Kind: "select", Members: []string{"direct"}}},
		Rules: []model.ProfileRule{{Enabled: true, Match: model.RuleMatch{RuleSet: []string{"builtin-ai"}}, Target: "group:2", Note: "AI"}}})
	if err != nil {
		t.Fatal(err)
	}
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": "direct", "ruleProfileId": p.ID})
	d2 := e.mkDevice(map[string]any{"name": "pc2", "defaultOutbound": "direct", "ruleProfileId": p.ID})
	if _, err := e.st.SaveSubscriber(ctx, model.Subscriber{Name: "s", TokenHash: "h", TokenSealed: []byte("x"), Enabled: true, RuleProfileID: &p.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRequestLog(ctx, store.RequestLogSettings{Enabled: true, DeviceIDs: []int64{d.ID, d2.ID}}); err != nil {
		t.Fatal(err)
	}
	e.addRequest(d.ID, "unmatched", "my-ai.dev")
	e.addRequest(d2.ID, "unmatched", "www.my-ai.dev")
	var a struct {
		Changes []requestChange `json:"changes"`
		Apply   *ApplyResult    `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/requests/rules", map[string]any{"items": []requestItem{
		{DeviceID: d.ID, Kind: "unmatched", Host: "my-ai.dev", Scope: "profile", Category: "builtin-ai"},
		{DeviceID: d.ID, Kind: "unmatched", Host: "foo.dev", Scope: "profile", Target: "group:2"},
	}}), 200).json(t, &a)
	c := a.Changes[0]
	if len(a.Changes) != 1 || len(c.Devices) != 2 || c.Subscribers != 1 || c.Items[0].Outbound != "group:2" || c.Items[0].Warning+c.Items[1].Warning != "" || a.Apply == nil {
		t.Fatalf("%+v", a)
	}
	got, _ := e.st.GetRuleProfile(ctx, p.ID)
	if len(got.Rules) != 3 || got.Rules[0].Match.DomainSuffix[0] != "my-ai.dev" || got.Rules[0].Target != "group:2" || got.Rules[1].Note != "AI" ||
		got.Rules[2].Note != noteRequests || got.Rules[2].Target != "group:2" || len(got.Groups) != 1 {
		t.Fatalf("%+v", got.Rules)
	}
	if l := e.requests(); len(l.Sites) != 0 {
		t.Fatalf("both devices use the profile: %s", sites(l))
	}
	if r := e.do("POST", "/api/requests/rules", map[string]any{"items": []requestItem{{DeviceID: d.ID, Kind: "unmatched", Host: "foo.dev", Scope: "profile", Target: "group:9"}}}); r.status != 400 {
		t.Fatalf("unknown group: %d", r.status)
	}
}

// Among the rules made on the page the most specific decision counts, in
// whatever order and place they were made, and the user's own rules keep
// their order.
func TestRequestRulesSpecific(t *testing.T) {
	hosts := []string{"a.com", "www.a.com", "x.www.a.com", "y.www.a.com", "api.a.com", "b.com", "www.b.com"}
	exits := []string{"direct", "node:1", "node:2", "block"}
	for seed := range int64(20000) {
		rnd := rand.New(rand.NewSource(seed))
		l := &siteList{scope: []string{scopeDevice, scopeGlobal}[seed%2], skips: map[int64]string{}}
		for i, m := range []model.RuleMatch{{RuleSet: []string{"builtin-ai"}}, {DomainSuffix: []string{"mine.org"}}, {RuleSet: []string{"builtin-cn"}}} {
			l.rules = append(l.rules, model.Rule{ID: int64(i + 1), Enabled: true, Match: m, Outbound: model.OutboundRef(exits[i])})
		}
		want := map[requestItem]string{} // host and exact → exit
		var steps []string
		for range 1 + rnd.Intn(7) {
			it := requestItem{Host: hosts[rnd.Intn(len(hosts))], Exact: rnd.Intn(2) == 0}
			k, exit := it, exits[rnd.Intn(len(exits))]
			it.Target = exit
			if rnd.Intn(3) == 0 {
				it.Target, it.Category = "", "builtin-ai"
				exit = string(l.rules[categoryRule(l.rules, "builtin-ai")].Outbound)
			}
			l.put(it, rnd.Intn(2) == 0)
			want[k] = exit
			steps = append(steps, fmt.Sprintf("%s exact=%v %s%s: %s", it.Host, it.Exact, it.Target, it.Category, ruleLines(l.rules)))
		}
		order := l.rules
		if l.scope == scopeGlobal {
			pre, post := model.SplitGlobal(l.rules)
			order = append(pre, post...)
		}
		for _, h := range hosts {
			best, spec := "", -1
			for k, exit := range want {
				n := len(k.Host) * 2
				if k.Exact {
					n++
				}
				if k.covers(h) && n > spec {
					best, spec = exit, n
				}
			}
			got := ""
			for _, r := range order {
				if slices.Contains(r.Match.Domain, h) || (requestItem{Host: h}).within(r.Match) {
					got = string(r.Outbound)
					break
				}
			}
			if got != best {
				t.Fatalf("seed %d: %s goes to %q, want %q\n%s", seed, h, got, best, strings.Join(steps, "\n"))
			}
		}
		var mine []int64
		for _, r := range l.rules {
			if r.ID > 0 {
				mine = append(mine, r.ID)
			}
			if r.Match.IsEmpty() {
				t.Fatalf("seed %d: empty rule", seed)
			}
		}
		if !slices.Equal(mine, []int64{1, 2, 3}) {
			t.Fatalf("seed %d: the user's rules: %v", seed, mine)
		}
	}
}

func TestRequestRulesReview(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	ref := fmt.Sprintf("node:%d", e.mkNode("n1"))
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": "direct", "inheritGlobalRules": true, "rules": []map[string]any{
		{"match": map[string]any{"ruleSet": []string{"builtin-ai"}}, "outbound": ref, "note": "AI"},
	}})
	d2 := e.mkDevice(map[string]any{"name": "pc2", "defaultOutbound": "direct", "inheritGlobalRules": true})
	post := func(status int, items ...requestItem) string {
		t.Helper()
		r := e.do("POST", "/api/requests/rules", map[string]any{"items": items})
		e.mustStatus(r, status)
		if strings.Contains(string(r.body), `"warning"`) {
			t.Errorf("warning: %s", r.body)
		}
		return string(r.body)
	}
	dev := func(host, target string) requestItem {
		return requestItem{DeviceID: d.ID, Kind: "unmatched", Host: host, Scope: "device", Target: target}
	}
	get := func() model.Device {
		t.Helper()
		x, err := e.st.GetDevice(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}

	// a rule of the user's own after an earlier decision stays in charge
	post(200, dev("first.com", ref))
	x := get()
	x.Rules = append(x.Rules, model.Rule{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"bank.example.com"}}, Outbound: "direct", Note: "mine"})
	if err := e.st.SaveRuleLists(ctx, store.RuleLists{Devices: map[int64][]model.Rule{d.ID: x.Rules}}); err != nil {
		t.Fatal(err)
	}
	post(200, dev("example.com", ref))
	if got := ruleLines(get().Rules); got != "builtin-ai>"+ref+" first.com>"+ref+" bank.example.com>direct example.com>"+ref {
		t.Fatalf("after the user's rule: %s", got)
	}

	// the whole site along with a category: the exact decision stays first
	www := dev("www.split.com", "direct")
	www.Exact = true
	post(200, www)
	e.addRequest(d.ID, "unmatched", "www.split.com")
	e.addRequest(d.ID, "unmatched", "api.split.com")
	split := dev("split.com", "")
	split.Category = "builtin-ai"
	post(200, split)
	if got := ruleLines(get().Rules); !strings.HasPrefix(got, "www.split.com>direct split.com>"+ref+" builtin-ai>") || strings.Count(got, "www.split.com") != 1 {
		t.Fatalf("split: %s", got)
	}

	// one list, one site, two exits: refused
	g := func(id int64, target string) requestItem {
		return requestItem{DeviceID: id, Kind: "unmatched", Host: "both.com", Scope: "global", Target: target}
	}
	if b := post(400, g(d.ID, "direct"), g(d2.ID, "block")); !strings.Contains(b, "两个不同的出口") {
		t.Fatalf("conflict: %s", b)
	}
	post(200, g(d.ID, "direct"), g(d2.ID, "direct"))

	// deciding a global site again: who opted out of the rule stays out
	gl, _ := e.st.GetGlobalRules(ctx)
	y, _ := e.st.GetDevice(ctx, d2.ID)
	y.ExcludedGlobalRules = []int64{gl[len(gl)-1].ID}
	if _, err := e.st.UpdateDevice(ctx, y); err != nil {
		t.Fatal(err)
	}
	post(200, g(d.ID, "block"))
	gl, _ = e.st.GetGlobalRules(ctx)
	y, _ = e.st.GetDevice(ctx, d2.ID)
	if len(gl) != 1 || gl[0].Outbound != "block" || !slices.Equal(y.ExcludedGlobalRules, []int64{gl[0].ID}) {
		t.Fatalf("opt-out lost: %+v %v", gl, y.ExcludedGlobalRules)
	}
	// and a new decision does not land in that rule
	post(200, requestItem{DeviceID: d.ID, Kind: "unmatched", Host: "new.com", Scope: "global", Target: "block"})
	if gl, _ = e.st.GetGlobalRules(ctx); ruleLines(gl) != "both.com>block new.com>block" {
		t.Fatalf("joined a rule others skip: %s", ruleLines(gl))
	}
}

func TestGroupRequests(t *testing.T) {
	now := time.Now()
	row := func(kind, host string, hits int64) store.RequestRow {
		lost := hits
		if kind == "dns" {
			kind, lost = "failed", 0
		}
		return store.RequestRow{NoRule: lost, RequestKey: store.RequestKey{DeviceID: 1, Kind: kind, Host: host}, Site: siteOf(host), Hits: hits, FirstSeen: now, LastSeen: now}
	}
	for name, c := range map[string]struct {
		rows []store.RequestRow
		want string
	}{
		"always fails":          {[]store.RequestRow{row("unmatched", "a.com", 3), row("failed", "a.com", 3)}, "1 failed a.com x3"},
		"fails now and then":    {[]store.RequestRow{row("unmatched", "a.com", 50), row("failed", "a.com", 2)}, "1 unmatched a.com x50, 1 failed a.com x2"},
		"another host is fine":  {[]store.RequestRow{row("unmatched", "a.com", 2), row("unmatched", "x.a.com", 1), row("failed", "a.com", 2)}, "1 unmatched a.com x3, 1 failed a.com x2"},
		"only DNS queries fail": {[]store.RequestRow{row("unmatched", "a.com", 3), row("dns", "a.com", 3)}, "1 unmatched a.com x3, 1 failed a.com x3"},
		"failed once":           {[]store.RequestRow{row("unmatched", "a.com", 1), row("failed", "a.com", 1)}, "1 unmatched a.com x1"},
	} {
		if got := sites(requestList{Sites: groupRequests(c.rows, map[int64]string{1: "pc"}, now.Add(-time.Hour), model.Settings{})}); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestRequestCollector(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	h, files, _ := fakeLinuxHost()
	e.srv.host = h
	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	d := e.mkDevice(map[string]any{"name": "phone", "access": "gateway", "defaultOutbound": "direct", "sourceMacs": []string{"02:00:00:00:00:77"}})
	if err := e.st.SetRequestLog(ctx, store.RequestLogSettings{Enabled: true, Unknown: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.loadRequestLog(ctx); err != nil {
		t.Fatal(err)
	}
	dns := func(src, host string) {
		e.srv.recordRequest(ctx, reqlog.Event{Kind: reqlog.Failed, Source: netip.MustParseAddr(src), Host: host, Error: "dns: timeout"})
	}
	// A, AAAA and HTTPS of one lookup are one failure
	for range 3 {
		dns("192.168.1.50", "one.example.com")
	}
	if l := e.requests(); len(l.Sites) != 0 {
		t.Fatalf("one lookup: %s", sites(l))
	}
	clear(e.srv.reqs.dnsFails) // later
	dns("192.168.1.50", "one.example.com")
	if l := e.requests(); sites(l) != "0 failed example.com x2" {
		t.Fatalf("two lookups: %s", sites(l))
	}
	// the phone is not recorded, also while its address is not known yet
	again := func() { e.srv.reqs.neighAt = time.Now().Add(-5 * time.Second); clear(e.srv.reqs.dnsFails) }
	for range 3 {
		again()
		dns("192.168.1.77", "private.example.net")
	}
	files["/proc/net/arp"] += "192.168.1.77     0x1         0x2         02:00:00:00:00:77     *        eth0\n"
	for range 3 {
		again()
		dns("192.168.1.77", "private.example.net")
	}
	if l := e.requests(); strings.Contains(sites(l), "private") {
		t.Fatalf("a device that is off: %s", sites(l))
	}
	// once it is on, a new address is found without waiting for the refresh
	if err := e.st.SetRequestLog(ctx, store.RequestLogSettings{Enabled: true, DeviceIDs: []int64{d.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.loadRequestLog(ctx); err != nil {
		t.Fatal(err)
	}
	files["/proc/net/arp"] += "192.168.1.78     0x1         0x2         02:00:00:00:00:77     *        eth0\n"
	again()
	dns("192.168.1.78", "private.example.net")
	again()
	dns("192.168.1.78", "private.example.net")
	if l := e.requests(); sites(l) != fmt.Sprintf("%d failed example.net x2", d.ID) {
		t.Fatalf("new address: %s", sites(l))
	}

	// the peers of a download do not crowd out the names
	old := time.Now().Add(-time.Hour)
	var rows []store.RequestRow
	for i := range 700 {
		rows = append(rows, store.RequestRow{RequestKey: store.RequestKey{DeviceID: d.ID, Kind: "unmatched", Host: fmt.Sprintf("site%d.com", i)}, Site: fmt.Sprintf("site%d.com", i), Hits: 1, FirstSeen: old, LastSeen: old})
	}
	if err := e.st.AddRequests(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		ip := netip.AddrFrom4([4]byte{45, 1, byte(i >> 8), byte(i)})
		e.srv.recordRequest(ctx, reqlog.Event{Kind: reqlog.Unmatched, RuleMAC: "02:00:00:00:00:77", IP: ip, Outbound: "direct"})
	}
	if len(e.srv.reqs.pending) != maxPendingIPs {
		t.Fatalf("pending: %d", len(e.srv.reqs.pending))
	}
	e.srv.recordRequest(ctx, reqlog.Event{Kind: reqlog.Unmatched, RuleMAC: "02:00:00:00:00:77", Host: "www.fresh.com", Outbound: "direct"})
	l := e.requests()
	named, ips := 0, 0
	for _, x := range l.Sites {
		if x.IsIP {
			ips++
		} else {
			named++
		}
	}
	if !l.Truncated || named != maxRequestSites || ips != maxRequestIPs || !strings.Contains(sites(l), "fresh.com") {
		t.Fatalf("limits: %d names, %d addresses", named, ips)
	}
}

// Where a decision goes when the page already has rules, and when one site is
// in the request more than once.
func TestRequestRulesPlace(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	ref := fmt.Sprintf("node:%d", e.mkNode("n1"))
	mine := func(suffix, out string) map[string]any {
		return map[string]any{"match": map[string]any{"domainSuffix": []string{suffix}}, "outbound": out, "note": "mine"}
	}
	post := func(items ...requestItem) string {
		t.Helper()
		r := e.do("POST", "/api/requests/rules", map[string]any{"items": items})
		e.mustStatus(r, 200)
		return string(r.body)
	}
	rules := func(id int64) string {
		t.Helper()
		x, err := e.st.GetDevice(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return ruleLines(x.Rules)
	}

	// decided before at the end, now it fails: it stays behind the user's rule
	d := e.mkDevice(map[string]any{"name": "pc", "defaultOutbound": "direct", "inheritGlobalRules": true, "rules": []map[string]any{mine("bank.example.com", "direct")}})
	item := func(dev int64, kind, host, target string) requestItem {
		return requestItem{DeviceID: dev, Kind: kind, Host: host, Scope: "device", Target: target}
	}
	post(item(d.ID, "unmatched", "example.com", "direct"))
	e.addRequest(d.ID, "failed", "www.example.com")
	post(item(d.ID, "failed", "example.com", ref))
	if got := rules(d.ID); got != "bank.example.com>direct example.com>"+ref {
		t.Fatalf("failed again: %s", got)
	}
	// a rule of the user's decides: at the top
	e.addRequest(d.ID, "failed", "bank.example.com")
	post(item(d.ID, "failed", "bank.example.com", ref))
	if got := rules(d.ID); got != "bank.example.com>"+ref+" bank.example.com>direct example.com>"+ref {
		t.Fatalf("over the user's rule: %s", got)
	}

	// one site, blocked and without a rule: the order does not matter
	for i, kinds := range [][]string{{"blocked", "unmatched"}, {"unmatched", "blocked"}} {
		x := e.mkDevice(map[string]any{"name": fmt.Sprintf("m%d", i), "defaultOutbound": "direct", "rules": []map[string]any{mine("ads.mix.com", "block")}})
		e.addRequest(x.ID, "blocked", "ads.mix.com")
		e.addRequest(x.ID, "unmatched", "www.mix.com")
		b := post(item(x.ID, kinds[0], "mix.com", ref), item(x.ID, kinds[1], "mix.com", ref))
		if got := rules(x.ID); got != "mix.com>"+ref+" ads.mix.com>block" || strings.Contains(b, `"warning"`) {
			t.Errorf("%v: %s\n%s", kinds, got, b)
		}
	}

	// every host of the line has a decision of its own: say so
	y := e.mkDevice(map[string]any{"name": "tv", "defaultOutbound": "direct"})
	www := item(y.ID, "blocked", "www.own.com", "direct")
	www.Exact = true
	post(www)
	e.addRequest(y.ID, "failed", "www.own.com")
	if b := post(item(y.ID, "failed", "own.com", ref)); !strings.Contains(b, "已经单独选过出口") {
		t.Fatalf("own decision: %s", b)
	}

	// cleared: a site that works again is listed without its old failures
	row := func(kind string, hits, noRule int64) {
		t.Helper()
		if err := e.st.AddRequests(ctx, []store.RequestRow{{RequestKey: store.RequestKey{DeviceID: y.ID, Kind: kind, Host: "back.com"}, Site: "back.com", Hits: hits, NoRule: noRule, FirstSeen: time.Now(), LastSeen: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	row("unmatched", 10, 0)
	row("failed", 10, 10)
	e.mustStatus(e.do("DELETE", "/api/requests?kind=unmatched", nil), 200)
	row("unmatched", 1, 0)
	if l := sites(e.requests()); !strings.Contains(l, "unmatched back.com x1") {
		t.Fatalf("after clearing: %s", l)
	}

	// the device itself opted out of the global rule: say so
	g := requestItem{DeviceID: d.ID, Kind: "unmatched", Host: "glob.com", Scope: "global", Target: "direct"}
	post(g)
	gl, _ := e.st.GetGlobalRules(ctx)
	x, _ := e.st.GetDevice(ctx, d.ID)
	x.ExcludedGlobalRules = []int64{gl[0].ID}
	if _, err := e.st.UpdateDevice(ctx, x); err != nil {
		t.Fatal(err)
	}
	g.Target = "block"
	if b := post(g); !strings.Contains(b, "设置了不使用这条全局规则") {
		t.Fatalf("opted out: %s", b)
	}
}
