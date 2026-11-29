package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

type nodeRulesJSON struct {
	Node  model.Node  `json:"node"`
	Apply ApplyResult `json:"apply"`
}

type globalRulesJSON struct {
	Rules []model.Rule `json:"rules"`
	Apply ApplyResult  `json:"apply"`
}

type effectiveJSON struct {
	Rules              []model.EffectiveRule `json:"rules"`
	DefaultOutbound    model.OutboundRef     `json:"defaultOutbound"`
	InheritNodeRules   bool                  `json:"inheritNodeRules"`
	InheritGlobalRules bool                  `json:"inheritGlobalRules"`
}

type explainJSON struct {
	RuleIndex          int               `json:"ruleIndex"`
	Outbound           model.OutboundRef `json:"outbound"`
	Reason             string            `json:"reason"`
	Layer              model.RuleLayer   `json:"layer"`
	LayerIndex         int               `json:"layerIndex"`
	EffectiveIndex     int               `json:"effectiveIndex"`
	Note               string            `json:"note"`
	Source             model.RuleSource  `json:"source"`
	Uncertain          []int             `json:"uncertain"`
	UncertainEffective []int             `json:"uncertainEffective"`
}

func domainRule(out string, domains ...string) map[string]any {
	return map[string]any{"match": map[string]any{"domain": domains}, "outbound": out}
}

func TestLayeredRulesAPI(t *testing.T) {
	e := newAuthedEnv(t)
	hk := e.mkNode("香港-01")
	jp := e.mkNode("jp")
	hkRef, jpRef := "node:"+itoa(hk), "node:"+itoa(jp)

	// Fresh state: [] everywhere.
	var g globalRulesJSON
	e.mustStatus(e.do("GET", "/api/rules/global", nil), 200).json(t, &g)
	if g.Rules == nil || len(g.Rules) != 0 {
		t.Fatalf("fresh global %s", mustJSON(g))
	}
	var nl struct {
		Nodes []model.Node `json:"nodes"`
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &nl)
	for _, n := range nl.Nodes {
		if n.Rules == nil {
			t.Fatalf("node without rules array: %+v", n)
		}
	}
	if r := e.do("GET", "/api/nodes", nil); !strings.Contains(string(r.body), `"rules":[]`) {
		t.Fatalf("GET /api/nodes missing rules: %s", r.body)
	}

	// Node rules: save, self-ref OK, enabled defaults true.
	nf := map[string]any{"match": map[string]any{"domainSuffix": []string{"netflix.com"}}, "outbound": "direct", "note": "奈飞直连"}
	var nr nodeRulesJSON
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk)+"/rules", map[string]any{"rules": []any{
		domainRule("block", "ads.example"),
		nf,
		map[string]any{"match": map[string]any{"domain": []string{"self.example"}}, "outbound": hkRef, "enabled": false},
	}}), 200).json(t, &nr)
	if len(nr.Node.Rules) != 3 || !nr.Node.Rules[0].Enabled || nr.Node.Rules[2].Enabled || nr.Node.Rules[1].Note != "奈飞直连" ||
		nr.Node.ID != hk || nr.Apply.Status != "skipped" {
		t.Fatalf("save node rules %s", mustJSON(nr))
	}
	if v, _ := e.st.ListConfigVersions(context.Background(), 1); len(v) == 0 || v[0].Reason != "修改节点 香港-01 的规则（3 条）" {
		t.Fatalf("apply reason %+v", v)
	}
	e.mustStatus(e.do("PUT", "/api/nodes/999/rules", map[string]any{"rules": []any{}}), 404)

	// Validation 400s (disabled rules validated too).
	bad := []struct {
		rules []any
		want  string
	}{
		{[]any{map[string]any{"match": map[string]any{}, "outbound": "direct"}}, "节点 香港-01 规则 #1: 没有任何匹配条件"},
		{[]any{domainRule("direct", "ok.example"), map[string]any{"match": map[string]any{"ipCidr": []string{"nope"}}, "outbound": "direct", "enabled": false}}, "节点 香港-01 规则 #2: IP 段"},
		{[]any{domainRule("node:999", "x.example")}, "节点 香港-01 规则 #1: 出口引用的节点 #999 不存在"},
		{[]any{domainRule("proxy", "x.example")}, "出口 \"proxy\" 无效"},
		{[]any{map[string]any{"match": map[string]any{"domainRegex": []string{"("}}, "outbound": "direct"}}, "正则"},
		{[]any{map[string]any{"match": map[string]any{"port": []int{70000}}, "outbound": "direct"}}, "端口 70000 无效"},
		{[]any{map[string]any{"match": map[string]any{"domain": []string{"a"}, "network": "sctp"}, "outbound": "direct"}}, "网络类型"}, // v0.9: icmp is valid in node/global rules
	}
	for _, c := range bad {
		var eb errorBody
		e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk)+"/rules", map[string]any{"rules": c.rules}), 400).json(t, &eb)
		if !strings.Contains(strings.Join(eb.Problems, "\n"), c.want) {
			t.Errorf("node rules %v: problems %v, want %q", c.rules, eb.Problems, c.want)
		}
		e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": c.rules}), 400).json(t, &eb)
		if !strings.Contains(strings.Join(eb.Problems, "\n"), "全局规则 #") {
			t.Errorf("global rules %v: problems %v", c.rules, eb.Problems)
		}
	}
	many := make([]any, maxRules+1)
	for i := range many {
		many[i] = domainRule("direct", "x"+strconv.Itoa(i)+".example")
	}
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": many}), 400)
	if n, _ := e.st.GetNode(context.Background(), hk); len(n.Rules) != 3 {
		t.Fatalf("failed save changed rules: %+v", n.Rules)
	}

	// Global rules.
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		domainRule(jpRef, "jp.example"),
		domainRule("block", "netflix.com"),
	}}), 200).json(t, &g)
	if len(g.Rules) != 2 || g.Rules[0].Outbound != model.OutboundRef(jpRef) || g.Apply.Status != "skipped" {
		t.Fatalf("save global %s", mustJSON(g))
	}
	if v, _ := e.st.ListConfigVersions(context.Background(), 1); v[0].Reason != "修改全局规则（2 条）" {
		t.Fatalf("global apply reason %q", v[0].Reason)
	}
	e.mustStatus(e.do("GET", "/api/rules/global", nil), 200).json(t, &g)
	if len(g.Rules) != 2 {
		t.Fatalf("GET global %s", mustJSON(g))
	}

	// PUT /api/nodes/{id} keeps rules and ignores a rules field.
	var un nodeRulesJSON
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk), map[string]any{
		"name": "香港-01", "outbound": map[string]any{"type": "socks", "server": "192.0.2.1", "server_port": 1081}, "rules": []any{},
	}), 200).json(t, &un)
	if len(un.Node.Rules) != 3 {
		t.Fatalf("PUT node dropped rules: %s", mustJSON(un))
	}

	// Devices: inherit flags default true; PUT keeps absent flags.
	d := e.mkDevice(map[string]any{"name": "tv", "defaultOutbound": hkRef,
		"rules": []any{domainRule("direct", "own.example")}})
	if !d.InheritNodeRules || !d.InheritGlobalRules {
		t.Fatalf("new device flags %+v", d)
	}
	d2 := e.mkDevice(map[string]any{"name": "tv2", "defaultOutbound": "direct", "inheritGlobalRules": false})
	if !d2.InheritNodeRules || d2.InheritGlobalRules {
		t.Fatalf("explicit flag %+v", d2)
	}
	var du struct {
		Device model.Device `json:"device"`
	}
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d2.ID), map[string]any{"name": "tv2", "defaultOutbound": "direct", "inheritNodeRules": false}), 200).json(t, &du)
	if du.Device.InheritNodeRules || du.Device.InheritGlobalRules {
		t.Fatalf("PUT flags %+v", du.Device)
	}
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(d2.ID), map[string]any{"name": "tv2", "defaultOutbound": "direct"}), 200).json(t, &du)
	if du.Device.InheritNodeRules || du.Device.InheritGlobalRules {
		t.Fatalf("PUT without flags changed them %+v", du.Device)
	}
	// Batch does not touch flags.
	e.mustStatus(e.do("POST", "/api/devices/batch", map[string]any{"ids": []int64{d2.ID}, "action": "disable"}), 200)
	if got, _ := e.st.GetDevice(context.Background(), d2.ID); got.InheritNodeRules || got.InheritGlobalRules || got.Enabled {
		t.Fatalf("batch disable %+v", got)
	}

	// Effective rules: device → node → global, disabled included.
	var ef effectiveJSON
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(d.ID)+"/effective-rules", nil), 200).json(t, &ef)
	var layers []string
	for _, r := range ef.Rules {
		layers = append(layers, fmt.Sprintf("%s%d", r.Layer, r.Index))
	}
	if strings.Join(layers, ",") != "device0,node0,node1,node2,global0,global1" || ef.DefaultOutbound != model.OutboundRef(hkRef) ||
		!ef.InheritNodeRules || !ef.InheritGlobalRules || ef.Rules[1].Source.NodeID != hk || ef.Rules[1].Source.NodeName != "香港-01" ||
		ef.Rules[4].Source != (model.RuleSource{}) || ef.Rules[3].Rule.Enabled {
		t.Fatalf("effective %s", mustJSON(ef))
	}
	e.mustStatus(e.do("GET", "/api/devices/"+itoa(d2.ID)+"/effective-rules", nil), 200).json(t, &ef)
	if len(ef.Rules) != 0 {
		t.Fatalf("disabled device w/o inherit: %s", mustJSON(ef))
	}
	e.mustStatus(e.do("GET", "/api/devices/999/effective-rules", nil), 404)

	// Explain with layers.
	explain := func(id int64, target string) explainJSON {
		var ex explainJSON
		e.mustStatus(e.do("POST", "/api/devices/"+itoa(id)+"/explain", map[string]string{"target": target}), 200).json(t, &ex)
		return ex
	}
	if ex := explain(d.ID, "own.example"); ex.Layer != "device" || ex.RuleIndex != 0 || ex.LayerIndex != 0 || ex.EffectiveIndex != 0 {
		t.Errorf("device layer %+v", ex)
	}
	if ex := explain(d.ID, "www.netflix.com"); ex.Layer != "node" || ex.RuleIndex != -1 || ex.LayerIndex != 1 || ex.EffectiveIndex != 2 ||
		ex.Outbound != "direct" || ex.Note != "奈飞直连" || ex.Source.NodeID != hk || !strings.HasPrefix(ex.Reason, "命中节点「香港-01」规则 #2：") {
		t.Errorf("node layer %+v", ex)
	}
	if ex := explain(d.ID, "jp.example"); ex.Layer != "global" || ex.LayerIndex != 0 || ex.EffectiveIndex != 4 ||
		ex.Outbound != model.OutboundRef(jpRef) || !strings.HasPrefix(ex.Reason, "命中全局规则 #1：") {
		t.Errorf("global layer %+v", ex)
	}
	if ex := explain(d.ID, "nothing.example"); ex.Layer != "default" || ex.LayerIndex != -1 || ex.EffectiveIndex != -1 ||
		ex.Outbound != model.OutboundRef(hkRef) || ex.UncertainEffective == nil {
		t.Errorf("default layer %+v", ex)
	}
	if ex := explain(d.ID, "127.0.0.1"); ex.Layer != "builtin" || ex.Outbound != "block" {
		t.Errorf("builtin layer %+v", ex)
	}

	// Node delete refused while referenced by node / global rules.
	other := e.mkNode("other")
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk)+"/rules", map[string]any{"rules": []any{
		domainRule("node:"+itoa(other), "o.example"), domainRule(hkRef, "self.example"),
	}}), 200)
	var eb errorBody
	e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(other), nil), 409).json(t, &eb)
	if eb.Error != "被「节点 香港-01 的规则」 使用，无法删除" {
		t.Fatalf("single delete msg %q", eb.Error)
	}
	e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(jp), nil), 409).json(t, &eb)
	if eb.Error != "被「全局规则」 使用，无法删除" {
		t.Fatalf("single delete global msg %q", eb.Error)
	}
	var bj batchJSON
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{other, jp}, "action": "delete"}), 200).json(t, &bj)
	if fm := bj.failMap(); fm[other] != "被「节点 香港-01 的规则」 使用，无法删除" || fm[jp] != "被「全局规则」 使用，无法删除" || len(bj.Done) != 0 {
		t.Fatalf("batch delete %s", mustJSON(bj))
	}
	// Make hk deletable (only device "tv" and its own rules reference it),
	// then delete hk and other in one batch: hk's rules vanish with it, so
	// other becomes deletable within the same batch.
	e.mustStatus(e.do("DELETE", "/api/devices/"+itoa(d.ID), nil), 200)
	e.mustStatus(e.do("POST", "/api/nodes/batch", map[string]any{"ids": []int64{hk, other}, "action": "delete"}), 200).json(t, &bj)
	if len(bj.Done) != 2 || len(bj.Failed) != 0 {
		t.Fatalf("batch delete hk+other %s", mustJSON(bj))
	}
}

// ---------------------------------------------------------------------------
// Real sing-box: layered rules decide real proxied requests.
// ---------------------------------------------------------------------------

// rangePort returns a free TCP port in 48880-48899 on host.
func rangePort(t *testing.T, host string, used map[int]bool) int {
	t.Helper()
	for p := 48880; p <= 48899; p++ {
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
	t.Skip("no free port in 48880-48899")
	return 0
}

// fakeHTTPProxy is a minimal CONNECT proxy: it records the CONNECT target
// and answers one HTTP request on the tunnel itself with "via <name> <host>".
type fakeHTTPProxy struct {
	name string
	l    net.Listener
	mu   sync.Mutex
	hits []string
}

func startFakeProxy(t *testing.T, name, addr string) *fakeHTTPProxy {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeHTTPProxy{name: name, l: l}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	t.Cleanup(func() { l.Close() })
	return p
}

func (p *fakeHTTPProxy) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	host := req.Host
	if req.Method == http.MethodConnect {
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		if req, err = http.ReadRequest(br); err != nil {
			return
		}
	}
	h, _, _ := net.SplitHostPort(host)
	if h == "" {
		h = host
	}
	p.mu.Lock()
	p.hits = append(p.hits, h)
	p.mu.Unlock()
	body := "via " + p.name + " " + h
	_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

func (p *fakeHTTPProxy) hitList() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.hits...)
}

func TestRealSingBoxLayeredRules(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	lan := nonLoopbackIPv4(t)
	used := map[int]bool{}
	// Direct target: a plain HTTP server on a LAN IP (loopback is self-rejected).
	dl, err := net.Listen("tcp", net.JoinHostPort(lan, strconv.Itoa(rangePort(t, lan, used))))
	if err != nil {
		t.Skip("cannot listen on ", lan, ": ", err)
	}
	directSrv := &httptest.Server{Listener: dl, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "direct-server")
	})}}
	directSrv.Start()
	defer directSrv.Close()

	hkProxy := startFakeProxy(t, "hk", "127.0.0.1:"+strconv.Itoa(rangePort(t, "127.0.0.1", used)))
	jpProxy := startFakeProxy(t, "jp", "127.0.0.1:"+strconv.Itoa(rangePort(t, "127.0.0.1", used)))
	clash := "127.0.0.1:" + strconv.Itoa(rangePort(t, "127.0.0.1", used))
	proxyPort := rangePort(t, "127.0.0.1", used)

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

	// Node rules of hk: block ads.example. Global: viaglobal.example → jp,
	// the LAN IP → direct, ads.example → jp (shadowed by the node rule).
	var nr nodeRulesJSON
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk)+"/rules", map[string]any{"rules": []any{domainRule("block", "ads.example")}}), 200).json(t, &nr)
	if !nr.Apply.OK {
		t.Fatalf("node rules apply %+v", nr.Apply)
	}
	var g globalRulesJSON
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		domainRule("node:"+itoa(jp), "viaglobal.example"),
		map[string]any{"match": map[string]any{"ipCidr": []string{lan + "/32"}}, "outbound": "direct"},
		domainRule("node:"+itoa(jp), "ads.example"),
	}}), 200).json(t, &g)
	if !g.Apply.OK {
		t.Fatalf("global apply %+v", g.Apply)
	}
	dev := e.mkDevice(map[string]any{"name": "tv", "username": "tv-01", "defaultOutbound": "node:" + itoa(hk)})
	st, _ := e.st.GetSettings(context.Background())

	fetch := func(rawURL string) (string, error) {
		tr := &http.Transport{Proxy: http.ProxyURL(deviceProxyURL(st, dev)), DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
		res, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			return "", fmt.Errorf("status %d: %s", res.StatusCode, b)
		}
		return string(b), nil
	}
	expect := func(phase, rawURL, want string) {
		t.Helper()
		got, err := fetch(rawURL)
		switch {
		case want == "" && err == nil:
			t.Errorf("%s: %s should be blocked, got %q", phase, rawURL, got)
		case want != "" && (err != nil || got != want):
			t.Errorf("%s: %s = %q, %v; want %q", phase, rawURL, got, err, want)
		}
	}

	// Phase 1: node layer blocks, global layer routes, default via hk.
	expect("layers", "http://ads.example/", "")
	expect("layers", "http://viaglobal.example/", "via jp viaglobal.example")
	expect("layers", directSrv.URL+"/", "direct-server")
	expect("layers", "http://other.example/", "via hk other.example")
	if hits := hkProxy.hitList(); strings.Join(hits, ",") != "other.example" {
		t.Errorf("hk proxy hits %v", hits)
	}

	// Device check reports (and persists) the deciding layer.
	sr.Settings["exitCheckUrl"] = directSrv.URL + "/trace"
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200).json(t, &sr)
	var cr checkResult
	e.mustStatus(e.do("POST", "/api/devices/"+itoa(dev.ID)+"/check", nil), 200).json(t, &cr)
	if cr.Layer != model.LayerGlobal || cr.LayerIndex != 1 || cr.Outbound != model.OutboundDirect || cr.Error != msgNoIP {
		t.Errorf("check %+v", cr)
	}
	if d, _ := e.st.GetDevice(context.Background(), dev.ID); d.LastCheck == nil || d.LastCheck.Layer != model.LayerGlobal {
		t.Errorf("persisted check %+v", d.LastCheck)
	}

	// Phase 2: a device rule beats the node rule.
	var rr struct {
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID)+"/rules", map[string]any{"rules": []any{domainRule("node:"+itoa(hk), "ads.example")}}), 200).json(t, &rr)
	if !rr.Apply.OK {
		t.Fatalf("device rules apply %+v", rr.Apply)
	}
	expect("device rule", "http://ads.example/", "via hk ads.example")

	// Phase 3: inheritNodeRules off (and device rule removed) → the global
	// ads.example rule (jp) takes over; inheritGlobalRules off → default hk.
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID)+"/rules", map[string]any{"rules": []any{}}), 200)
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID), map[string]any{"name": "tv", "defaultOutbound": "node:" + itoa(hk),
		"inheritNodeRules": false, "inheritGlobalRules": true}), 200).json(t, &rr)
	if !rr.Apply.OK {
		t.Fatalf("device update apply %+v", rr.Apply)
	}
	expect("node off", "http://ads.example/", "via jp ads.example")
	e.mustStatus(e.do("PUT", "/api/devices/"+itoa(dev.ID), map[string]any{"name": "tv", "defaultOutbound": "node:" + itoa(hk),
		"inheritNodeRules": false, "inheritGlobalRules": false}), 200)
	expect("both off", "http://viaglobal.example/", "via hk viaglobal.example")
	expect("both off", "http://ads.example/", "via hk ads.example")

	// The compiled config still carries exactly one auth_user per rule.
	var cur struct {
		Config string `json:"config"`
	}
	e.mustStatus(e.do("GET", "/api/config/current", nil), 200).json(t, &cur)
	var doc struct {
		Route struct {
			Rules []struct {
				AuthUser []string `json:"auth_user"`
			} `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal([]byte(cur.Config), &doc); err != nil {
		t.Fatal(err)
	}
	for i, r := range doc.Route.Rules {
		if len(r.AuthUser) > 1 {
			t.Fatalf("rule %d has auth_user %v", i, r.AuthUser)
		}
	}
}

// Regression: node/global rule validation must emit the edited rules (via a
// synthetic inheriting device) so geosite/geoip URL checks cover them;
// otherwise a list saves fine and every later real compile goes "invalid".
func TestLayerRulesValidateRuleSetURLs(t *testing.T) {
	e := newAuthedEnv(t)
	hk := e.mkNode("香港-01")
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["geositeUrl"] = "https://example.com/geo.srs"
	sr.Settings["geoipUrl"] = "https://example.com/ip.srs"
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)

	cases := []struct {
		rule any
		want string
	}{
		{map[string]any{"match": map[string]any{"geosite": []string{"cn"}}, "outbound": "direct"}, "geosite 下载地址"},
		{map[string]any{"match": map[string]any{"geoip": []string{"cn"}}, "outbound": "direct", "enabled": false}, "geoip 下载地址"},
	}
	for _, c := range cases {
		body := map[string]any{"rules": []any{c.rule}}
		for _, path := range []string{"/api/rules/global", "/api/nodes/" + itoa(hk) + "/rules"} {
			var eb errorBody
			e.mustStatus(e.do("PUT", path, body), 400).json(t, &eb)
			if !strings.Contains(strings.Join(eb.Problems, "\n"), c.want) {
				t.Errorf("%s %v: problems %v, want %q", path, c.rule, eb.Problems, c.want)
			}
		}
	}
	var g globalRulesJSON
	e.mustStatus(e.do("GET", "/api/rules/global", nil), 200).json(t, &g)
	if len(g.Rules) != 0 {
		t.Fatalf("invalid global rules were saved: %s", mustJSON(g))
	}

	// With valid URLs the same lists save.
	sr.Settings["geositeUrl"] = "https://example.com/geosite-{name}.srs"
	sr.Settings["geoipUrl"] = "https://example.com/geoip-{name}.srs"
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)
	for _, c := range cases {
		body := map[string]any{"rules": []any{c.rule}}
		e.mustStatus(e.do("PUT", "/api/rules/global", body), 200)
		e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(hk)+"/rules", body), 200)
	}
}
