package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

// sing-box 1.14.6 rule strings of v0.9 rules (logical wrapper, inverted,
// reject(drop)) are still attributed.
func TestActivityV9RuleStrings(t *testing.T) {
	cases := []struct {
		rule, user, out string
	}{
		{"auth_user=u1 && domain_suffix=a.com => route(node-1)", "u1", "node-1"},
		{"auth_user=u1 && !(domain_suffix=a.com) => route(node-2)", "u1", "node-2"},
		{"auth_user=u1 && domain_suffix=a.com || port=80 => route(direct)", "u1", "direct"},
		{"auth_user=u1 domain=x.example => reject(drop)", "u1", "block"},
		{"auth_user=u1 domain=x.example => reject", "u1", "block"},
		{"inbound=[in-tun] source_ip_cidr=10.0.0.1/32 && !(port=1) => reject(drop)", "", "block"},
	}
	for _, c := range cases {
		u, _ := userFromRule(c.rule)
		if u != c.user {
			t.Errorf("%q: user %q", c.rule, u)
		}
		if got := (clashConnection{Rule: c.rule}).outboundTag(); got != c.out {
			t.Errorf("%q: outbound %q, want %q", c.rule, got, c.out)
		}
	}
}

func TestRulesV9API(t *testing.T) {
	e := newAuthedEnv(t)
	hk := e.mkNode("hk")
	put := func(path string, rules ...any) resp {
		return e.do("PUT", path, map[string]any{"rules": rules})
	}
	// Strict match decoding: unknown and client-only keys.
	for _, path := range []string{"/api/rules/global", "/api/nodes/" + itoa(hk) + "/rules"} {
		var eb errorBody
		e.mustStatus(put(path, map[string]any{"match": map[string]any{"processName": []string{"x"}}, "outbound": "direct"}), 400).json(t, &eb)
		if eb.Error != msgClientOnlyCondition {
			t.Fatalf("%s processName: %+v", path, eb)
		}
		for _, k := range []string{"package_name", "wifiSsid", "user", "networkType", "clash_mode", "sourceMacAddress", "sourceHostname"} {
			e.mustStatus(put(path, map[string]any{"match": map[string]any{k: []string{"x"}}, "outbound": "direct"}), 400).json(t, &eb)
			if eb.Error != msgClientOnlyCondition {
				t.Fatalf("%s %s: %+v", path, k, eb)
			}
		}
		e.mustStatus(put(path, map[string]any{"match": map[string]any{"fooBar": []string{"x"}}, "outbound": "direct"}), 400).json(t, &eb)
		if !strings.Contains(eb.Error, `不认识的匹配条件 "fooBar"`) {
			t.Fatalf("unknown key: %+v", eb)
		}
		// Nested unknown key.
		e.mustStatus(put(path, map[string]any{"match": map[string]any{"logical": map[string]any{"mode": "and",
			"rules": []any{map[string]any{"domain": []string{"a"}}, map[string]any{"process_name": []string{"x"}}}}}, "outbound": "direct"}), 400).json(t, &eb)
		if eb.Error != msgClientOnlyCondition {
			t.Fatalf("nested: %+v", eb)
		}
		e.mustStatus(put(path, map[string]any{"match": map[string]any{"logical": map[string]any{"mode": "and", "rulez": []any{}}}, "outbound": "direct"}), 400)
	}
	// Valid v0.9 rules in all layers; drop accepted.
	good := map[string]any{"match": map[string]any{"invert": true, "logical": map[string]any{"mode": "or", "rules": []any{
		map[string]any{"domainSuffix": []string{"a.com"}},
		map[string]any{"logical": map[string]any{"mode": "and", "rules": []any{
			map[string]any{"port": []int{443}}, map[string]any{"protocol": []string{"quic"}}, map[string]any{"ipIsPrivate": true}}}},
	}}}, "outbound": "drop", "note": "n"}
	var g globalRulesJSON
	e.mustStatus(put("/api/rules/global", good), 200).json(t, &g)
	if len(g.Rules) != 1 || g.Rules[0].Outbound != "drop" || !g.Rules[0].Match.Invert || g.Rules[0].Match.Logical == nil ||
		len(g.Rules[0].Match.Logical.Rules[1].Logical.Rules) != 3 {
		t.Fatalf("global saved %s", mustJSON(g))
	}
	e.mustStatus(put("/api/nodes/"+itoa(hk)+"/rules", good), 200)
	dev := e.mkDevice(map[string]any{"name": "pc", "username": "pc-01", "defaultOutbound": "drop", "rules": []any{good}})
	if dev.DefaultOutbound != "drop" || len(dev.Rules) != 1 || dev.Rules[0].Match.Logical == nil {
		t.Fatalf("device %s", mustJSON(dev))
	}
	// Stored rules survive a reload from the store (all three layers).
	if d, _ := e.st.GetDevice(context.Background(), dev.ID); d.Rules[0].Match.Logical.Rules[1].Logical.Rules[2].IPIsPrivate != true {
		t.Fatalf("store round trip %s", mustJSON(d.Rules))
	}
	// icmp on a proxy-only device is refused; in the global layer it is fine.
	var eb errorBody
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID)+"/rules", map[string]any{"rules": []any{
		map[string]any{"match": map[string]any{"network": "icmp"}, "outbound": "block"}}}), 400).json(t, &eb)
	if !strings.Contains(strings.Join(eb.Problems, "\n"), "ICMP（ping）只在旁路由模式下能分流") {
		t.Fatalf("icmp: %+v", eb)
	}
	e.mustStatus(put("/api/rules/global", map[string]any{"match": map[string]any{"network": "icmp"}, "outbound": "block"}), 200)

	// Rule sets in settings.
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	st := sr.Settings
	st["ruleSets"] = []any{
		map[string]any{"name": "mine", "label": "我的", "kind": "inline", "rules": []any{map[string]any{"domainSuffix": []string{"mine.example"}}}},
		map[string]any{"name": "remote", "kind": "remote", "url": "https://example.com/r.srs", "detour": "node:" + itoa(hk)},
	}
	e.mustStatus(e.do("PUT", "/api/settings", st), 200)
	// Strict inline rules.
	bad := map[string]any{}
	for k, v := range st {
		bad[k] = v
	}
	bad["ruleSets"] = []any{map[string]any{"name": "x", "kind": "inline", "rules": []any{map[string]any{"process_name": []string{"a"}}}}}
	e.mustStatus(e.do("PUT", "/api/settings", bad), 400).json(t, &eb)
	if eb.Error != msgClientOnlyCondition {
		t.Fatalf("inline strict: %+v", eb)
	}
	// A settings PUT without ruleSets keeps them (pre-v0.9 clients).
	noSets := map[string]any{}
	for k, v := range st {
		if k != "ruleSets" {
			noSets[k] = v
		}
	}
	var saved struct {
		Settings model.Settings `json:"settings"`
	}
	e.mustStatus(e.do("PUT", "/api/settings", noSets), 200).json(t, &saved)
	if len(saved.Settings.RuleSets) != 2 || saved.Settings.RuleSets[1].Detour != model.NodeRef(hk) {
		t.Fatalf("rule sets lost: %s", mustJSON(saved.Settings.RuleSets))
	}
	// Reference them from a device rule (second rule) and a global rule.
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID)+"/rules", map[string]any{"rules": []any{
		map[string]any{"match": map[string]any{"domain": []string{"x"}}, "outbound": "direct"},
		map[string]any{"match": map[string]any{"ruleSet": []string{"mine"}}, "outbound": "node:" + itoa(hk)}}}), 200)
	e.mustStatus(put("/api/rules/global", map[string]any{"match": map[string]any{"logical": map[string]any{"mode": "or", "rules": []any{
		map[string]any{"ruleSet": []string{"mine", "remote"}}}}}, "outbound": "direct"}), 200)
	// Unknown set → 400.
	e.mustStatus(put("/api/rules/global", map[string]any{"match": map[string]any{"ruleSet": []string{"nope"}}, "outbound": "direct"}), 400).json(t, &eb)
	if !strings.Contains(strings.Join(eb.Problems, "\n"), `规则集 "nope" 不存在`) {
		t.Fatalf("missing set: %+v", eb)
	}
	// Removing a referenced set → 409 naming every rule.
	st["ruleSets"] = []any{map[string]any{"name": "remote", "kind": "remote", "url": "https://example.com/r.srs"}}
	var conflict struct {
		Code string   `json:"code"`
		Err  string   `json:"error"`
		Refs []string `json:"refs"`
	}
	e.mustStatus(e.do("PUT", "/api/settings", st), 409).json(t, &conflict)
	if conflict.Code != "rule_set_in_use" || !strings.Contains(conflict.Err, "规则集 我的 正在被 设备 pc 的规则 #2") ||
		strings.Join(conflict.Refs, "|") != "设备 pc 的规则 #2|全局规则 #1" {
		t.Fatalf("conflict %+v", conflict)
	}
	// The node used as a download detour cannot be deleted.
	e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(hk), nil), 409)

	// Explain evaluates inline sets.
	var ex struct {
		Outbound  model.OutboundRef `json:"outbound"`
		Reason    string            `json:"reason"`
		Uncertain []int             `json:"uncertain"`
	}
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(dev.ID)+"/explain", map[string]any{"target": "a.mine.example"}), 200).json(t, &ex)
	if ex.Outbound != model.NodeRef(hk) || !strings.Contains(ex.Reason, "规则集「我的」") {
		t.Fatalf("explain %+v", ex)
	}
}

// ---------------------------------------------------------------------------
// Real sing-box: v0.9 rules route real requests and are attributed.
// ---------------------------------------------------------------------------

// v9Port returns a free TCP port in 57020-57029 on host.
func v9Port(t *testing.T, host string, used map[int]bool) int {
	t.Helper()
	for p := 57020; p <= 57029; p++ {
		if used[p] {
			continue
		}
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
		if err != nil {
			continue
		}
		l.Close()
		used[p] = true
		return p
	}
	t.Skip("no free port in 57020-57029")
	return 0
}

func TestRealSingBoxV9Rules(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	lan := nonLoopbackIPv4(t)
	used := map[int]bool{}
	fastPort := v9Port(t, lan, used)
	fl, err := net.Listen("tcp", net.JoinHostPort(lan, strconv.Itoa(fastPort)))
	if err != nil {
		t.Skip("cannot listen on ", lan, ": ", err)
	}
	fast := &httptest.Server{Listener: fl, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "direct-server")
	})}}
	fast.Start()
	defer fast.Close()
	slowPort := v9Port(t, lan, used)
	sl, err := net.Listen("tcp", net.JoinHostPort(lan, strconv.Itoa(slowPort)))
	if err != nil {
		t.Skip(err)
	}
	release := make(chan struct{})
	slow := &httptest.Server{Listener: sl, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("hello"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})}}
	slow.Start()
	defer slow.Close()
	defer close(release)

	hkProxy := startFakeProxy(t, "hk", "127.0.0.1:"+strconv.Itoa(v9Port(t, "127.0.0.1", used)))
	jpProxy := startFakeProxy(t, "jp", "127.0.0.1:"+strconv.Itoa(v9Port(t, "127.0.0.1", used)))
	clash := "127.0.0.1:" + strconv.Itoa(v9Port(t, "127.0.0.1", used))
	proxyPort := v9Port(t, "127.0.0.1", used)

	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	var sr struct {
		Settings map[string]any `json:"settings"`
		Apply    ApplyResult    `json:"apply"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["proxyListen"] = "127.0.0.1"
	sr.Settings["proxyPort"] = proxyPort
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200).json(t, &sr)
	if sr.Apply.Status != "applied" {
		t.Fatalf("settings apply %+v", sr.Apply)
	}
	mkHTTPNode := func(name string, p *fakeHTTPProxy) int64 {
		_, port, _ := net.SplitHostPort(p.l.Addr().String())
		pn, _ := strconv.Atoi(port)
		var nr struct {
			Node model.Node `json:"node"`
		}
		e.mustStatus(e.do("POST", "/api/nodes", map[string]any{
			"name": name, "outbound": map[string]any{"type": "http", "server": "127.0.0.1", "server_port": pn},
		}), 200).json(t, &nr)
		return nr.Node.ID
	}
	hk, jp := mkHTTPNode("hk", hkProxy), mkHTTPNode("jp", jpProxy)
	hkRef, jpRef := "node:"+itoa(hk), "node:"+itoa(jp)
	m := func(kv ...any) map[string]any {
		out := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	r := func(match map[string]any, out string) map[string]any { return m("match", match, "outbound", out) }
	logical := func(mode string, rules ...any) map[string]any {
		return m("logical", m("mode", mode, "rules", rules))
	}
	devA := e.mkDevice(map[string]any{"name": "a", "username": "dev-a", "defaultOutbound": jpRef, "inheritGlobalRules": false,
		"rules": []any{
			/*1*/ r(logical("and", m("ipCidr", []string{lan + "/32"}), m("port", []int{slowPort})), "direct"),
			/*2*/ r(logical("and", m("domainSuffix", []string{"lg.example"}), m("port", []int{80})), hkRef),
			/*3*/ r(m("domain", []string{"dropme.example"}), "drop"),
			/*4*/ r(m("domain", []string{"before.example"}), hkRef),
			/*5*/ r(m("protocol", []string{"http"}, "port", []int{8080}), hkRef),
			/*6*/ r(m("domainSuffix", []string{"notinv.example"}, "invert", true), hkRef),
		}})
	devB := e.mkDevice(map[string]any{"name": "b", "username": "dev-b", "defaultOutbound": "direct", "inheritGlobalRules": false,
		"rules": []any{r(m("port", []int{1}, "invert", true), "direct")}})
	st, _ := e.st.GetSettings(context.Background())

	client := func(d model.Device, timeout time.Duration) (*http.Client, func()) {
		pu := deviceProxyURL(st, d)
		pu.Scheme = "socks5" // remote name resolution: the requested name reaches sing-box
		tr := &http.Transport{Proxy: http.ProxyURL(pu), DisableKeepAlives: true}
		return &http.Client{Transport: tr, Timeout: timeout}, tr.CloseIdleConnections
	}
	fetch := func(d model.Device, rawURL, hostHeader string) (string, error) {
		c, done := client(d, 6*time.Second)
		defer done()
		req, _ := http.NewRequest("GET", rawURL, nil)
		if hostHeader != "" {
			req.Host = hostHeader
		}
		res, err := c.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b), nil
	}
	expect := func(d model.Device, rawURL, host, want string) {
		t.Helper()
		got, err := fetch(d, rawURL, host)
		switch {
		case want == "" && err == nil:
			t.Errorf("%s %s should fail, got %q", d.Username, rawURL, got)
		case want != "" && (err != nil || got != want):
			t.Errorf("%s %s = %q, %v; want %q", d.Username, rawURL, got, err, want)
		}
	}
	expect(devA, "http://a.lg.example/", "", "via hk a.lg.example")         // logical and: both hold
	expect(devA, "http://a.lg.example:81/", "", "via hk a.lg.example")      // port fails → inverted rule 6 (not notinv) → hk
	expect(devA, "http://x.notinv.example/", "", "via jp x.notinv.example") // inverted rule does not match → default jp
	expect(devA, "http://zzz.example/", "", "via hk zzz.example")           // inverted rule matches
	expect(devA, "http://dropme.example/", "", "")                          // drop
	// A domain rule before the sniff point matches the REQUESTED name even
	// when the Host header differs.
	expect(devA, "http://before.example/", "spoof.example", "via hk before.example")
	// protocol (sniffed) condition.
	expect(devA, "http://sniff.notinv.example:8080/", "", "via hk sniff.notinv.example")
	// The inverted rule of device a does not leak to device b.
	expect(devB, fast.URL+"/", "", "direct-server")
	for _, h := range hkProxy.hitList() {
		if strings.Contains(h, "notinv") && !strings.HasPrefix(h, "sniff.") {
			t.Errorf("hk got %s", h)
		}
	}
	_ = jpProxy

	// Hold one connection per device (a: logical rule, b: inverted rule)
	// and check attribution.
	hold := func(d model.Device) func() {
		c, done := client(d, 0)
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", slow.URL+"/", nil)
		res, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s hold: %v", d.Username, err)
		}
		buf := make([]byte, 5)
		_, _ = io.ReadFull(res.Body, buf)
		return func() { res.Body.Close(); cancel(); done() }
	}
	ca, cb := hold(devA), hold(devB)
	defer ca()
	defer cb()
	// Raw rule strings from the real Clash API.
	req, _ := http.NewRequest("GET", "http://"+clash+"/connections", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var conns clashConnections
	_ = json.NewDecoder(res.Body).Decode(&conns)
	res.Body.Close()
	seen := map[string]string{}
	for _, c := range conns.Connections {
		if u, ok := userFromRule(c.Rule); ok {
			seen[u] = c.Rule
		}
	}
	if !strings.Contains(seen["dev-a"], " && ") || !strings.Contains(seen["dev-b"], "!(") {
		t.Fatalf("rule strings %v (all %+v)", seen, conns.Connections)
	}
	e.srv.pollActivity(context.Background())
	var a activityJSON
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
	for _, u := range []string{"dev-a", "dev-b"} {
		if got := a.Devices[u]; !got.Online || got.Connections < 1 {
			t.Errorf("%s activity %+v (all %+v)", u, got, a.Devices)
		}
	}
}
