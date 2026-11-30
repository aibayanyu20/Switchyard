package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

type testEnv struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
	c   *http.Client
	st  *store.Store
}

// testSetupToken is the first-run setup token newEnv stores; setup always
// needs it (there is no loopback exemption).
const testSetupToken = "test-setup-token"

// newEnv is newBareEnv with testSetupToken stored.
func newEnv(t *testing.T, binary, clash string) *testEnv {
	t.Helper()
	e := newBareEnv(t, binary, clash)
	if err := e.st.SetSetupToken(context.Background(), testSetupToken, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return e
}

// newBareEnv returns an env without a setup token.
func newBareEnv(t *testing.T, binary, clash string) *testEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	rt := runtime.New(runtime.Options{Binary: binary, WorkDir: filepath.Join(dir, "sb"), ClashAPI: clash, Secret: "s3cret"})
	t.Cleanup(func() { _ = rt.Stop() })
	srv := New(Options{Store: st, Runtime: rt, ClashAPI: clash, ClashSecret: "s3cret", Logger: slog.New(slog.DiscardHandler), SingBox: binary})
	srv.guard = newFakeGuard().guard() // never run the real nft in tests
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &testEnv{t: t, srv: srv, ts: ts, c: &http.Client{Jar: jar}, st: st}
}

// newAuthedEnv returns an env with admin set up and logged in, sing-box
// unavailable.
func newAuthedEnv(t *testing.T) *testEnv {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	return e
}

type resp struct {
	status int
	body   []byte
	hdr    http.Header
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %s: %v", r.body, err)
	}
}

func (e *testEnv) do(method, path string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		data, _ := json.Marshal(b)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: data, hdr: res.Header}
}

func (e *testEnv) mustStatus(r resp, want int) resp {
	e.t.Helper()
	if r.status != want {
		e.t.Fatalf("status %d, want %d; body %s", r.status, want, r.body)
	}
	return r
}

type applyJSON struct {
	Apply ApplyResult `json:"apply"`
}

func TestAuthFlow(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	var st map[string]any
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if st["setup"] != false || st["loggedIn"] != false || st["needsToken"] != true {
		t.Fatalf("fresh state %v", st)
	}

	steps := []struct {
		name   string
		method string
		path   string
		body   any
		want   int
	}{
		{"protected before setup", "GET", "/api/nodes", nil, 401},
		{"login before setup", "POST", "/api/auth/login", map[string]string{"password": "whatever1"}, 401},
		{"setup short password", "POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "short"}, 400},
		{"setup bad json", "POST", "/api/auth/setup", "{nope", 400},
		{"setup", "POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}, 204},
		{"setup again", "POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password456"}, 409},
		{"authed after setup", "GET", "/api/nodes", nil, 200},
		{"logout", "POST", "/api/auth/logout", nil, 204},
		{"protected after logout", "GET", "/api/devices", nil, 401},
		{"wrong password", "POST", "/api/auth/login", map[string]string{"password": "nope-nope"}, 401},
		{"login", "POST", "/api/auth/login", map[string]string{"password": "password123"}, 204},
		{"authed after login", "GET", "/api/status", nil, 200},
		{"change password wrong old", "POST", "/api/auth/password", map[string]string{"old": "x", "new": "newpassword1"}, 400},
		{"change password", "POST", "/api/auth/password", map[string]string{"old": "password123", "new": "newpassword1"}, 204},
		{"still authed", "GET", "/api/settings", nil, 200},
		{"logout2", "POST", "/api/auth/logout", nil, 204},
		{"old password rejected", "POST", "/api/auth/login", map[string]string{"password": "password123"}, 401},
		{"new password", "POST", "/api/auth/login", map[string]string{"password": "newpassword1"}, 204},
		{"unknown api", "GET", "/api/nope", nil, 404},
	}
	for _, s := range steps {
		r := e.do(s.method, s.path, s.body)
		if r.status != s.want {
			t.Fatalf("%s: status %d want %d body %s", s.name, r.status, s.want, r.body)
		}
		if r.status == 401 {
			var eb errorBody
			r.json(t, &eb)
			if eb.Error == "" {
				t.Fatalf("%s: no error message", s.name)
			}
		}
	}
	st = nil
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if st["setup"] != true || st["loggedIn"] != true || st["username"] != "admin" {
		t.Fatalf("state %v", st)
	}
}

// TestSessionsDieOnOutOfBandReset: "switchyard admin-password" only rewrites
// the stored hash; every live session must stop working right away, while
// a web password change keeps the session that made it.
func TestSessionsDieOnOutOfBandReset(t *testing.T) {
	e := newAuthedEnv(t)
	other := &http.Client{}
	other.Jar, _ = cookiejar.New(nil)
	e2 := &testEnv{t: t, srv: e.srv, ts: e.ts, c: other, st: e.st}
	e2.mustStatus(e2.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 204)
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200)
	e2.mustStatus(e2.do("GET", "/api/nodes", nil), 200)

	// Web change: the caller stays logged in, the other browser is out.
	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "password123", "new": "password456"}), 204)
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200)
	e2.mustStatus(e2.do("GET", "/api/nodes", nil), 401)
	e2.mustStatus(e2.do("POST", "/api/auth/login", map[string]string{"password": "password456"}), 204)

	// CLI reset (same store, behind the server's back): both are out.
	h, err := HashAdminPassword("password789")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetAdminAccount(context.Background(), "admin", h); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 401)
	e2.mustStatus(e2.do("GET", "/api/nodes", nil), 401)
	var st map[string]any
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if st["loggedIn"] != false {
		t.Fatalf("state after reset %v", st)
	}
	e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "password789"}), 204)
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200)
}

func TestSessionCookieAttributes(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	r := e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	sc := r.hdr.Get("Set-Cookie")
	for _, want := range []string{"sy_session=", "HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("Set-Cookie %q lacks %q", sc, want)
		}
	}
	if strings.Contains(sc, "Secure") {
		t.Errorf("Secure set on plain HTTP: %q", sc)
	}
}

func TestLoginThrottle(t *testing.T) {
	e := newAuthedEnv(t)
	e.mustStatus(e.do("POST", "/api/auth/logout", nil), 204)
	for i := 0; i < throttleMax; i++ {
		e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "wrong-pass"}), 401)
	}
	r := e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 429)
	if r.hdr.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
}

func TestDeviceCRUD(t *testing.T) {
	e := newAuthedEnv(t)

	// create with generated username/password
	var dr struct {
		Device struct {
			ID              int64  `json:"id"`
			Name            string `json:"name"`
			Username        string `json:"username"`
			Password        string `json:"password"`
			DefaultOutbound string `json:"defaultOutbound"`
			Enabled         bool   `json:"enabled"`
			Access          string `json:"access"`
			Rules           []struct {
				ID       int64  `json:"id"`
				Enabled  bool   `json:"enabled"`
				Outbound string `json:"outbound"`
			} `json:"rules"`
		} `json:"device"`
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{
		"name": "VM 01 (Ubuntu)",
		"rules": []map[string]any{
			{"match": map[string]any{"domainSuffix": []string{"openai.com"}}, "outbound": "block"},
		},
	}), 200).json(t, &dr)
	d := dr.Device
	if d.Username != "vm-01-ubuntu" || len(d.Password) != 16 || d.DefaultOutbound != "direct" || !d.Enabled || d.Access != "socks5" {
		t.Fatalf("device %+v", d)
	}
	if len(d.Rules) != 1 || !d.Rules[0].Enabled {
		t.Fatalf("rules %+v", d.Rules)
	}
	if dr.Apply.Status != "skipped" || dr.Apply.OK || dr.Apply.VersionID == 0 {
		t.Fatalf("apply %+v", dr.Apply)
	}

	// same name derives a deduplicated username but the name itself conflicts
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "VM 01 (Ubuntu)"}), 409)
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "vm-01 ubuntu"}), 200).json(t, &dr)
	if dr.Device.Username != "vm-01-ubuntu-2" {
		t.Fatalf("dedup username %q", dr.Device.Username)
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "办公机"}), 200).json(t, &dr)
	if dr.Device.Username != "dev-1" {
		t.Fatalf("fallback username %q", dr.Device.Username)
	}
	// explicit duplicate username -> 409
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "other", "username": "dev-1"}), 409)

	// validation failures -> 400 with problems, nothing stored
	bad := []struct {
		name string
		body map[string]any
	}{
		{"empty name", map[string]any{"name": ""}},
		{"bad username", map[string]any{"name": "x1", "username": "Bad User"}},
		{"bad password", map[string]any{"name": "x2", "password": "a:b@c"}},
		{"short password", map[string]any{"name": "x3", "password": "abc"}},
		{"unknown node", map[string]any{"name": "x4", "defaultOutbound": "node:999"}},
		{"group ref", map[string]any{"name": "x5", "defaultOutbound": "group:1"}},
		{"bad access", map[string]any{"name": "x6", "access": "wireguard"}},
		{"disabled device bad rule", map[string]any{"name": "x7", "enabled": false,
			"rules": []map[string]any{{"match": map[string]any{"ipCidr": []string{"10.0.0.0/33"}}, "outbound": "direct"}}}},
		{"disabled rule bad regex", map[string]any{"name": "x8",
			"rules": []map[string]any{{"enabled": false, "match": map[string]any{"domainRegex": []string{"("}}, "outbound": "direct"}}}},
		{"empty rule", map[string]any{"name": "x9", "rules": []map[string]any{{"match": map[string]any{}, "outbound": "direct"}}}},
		{"bad port range", map[string]any{"name": "x10", "rules": []map[string]any{{"match": map[string]any{"portRange": []string{"5:1"}}, "outbound": "direct"}}}},
	}
	for _, tc := range bad {
		r := e.mustStatus(e.do("POST", "/api/devices", tc.body), 400)
		var eb errorBody
		r.json(t, &eb)
		if len(eb.Problems) == 0 {
			t.Errorf("%s: no problems in %s", tc.name, r.body)
		}
	}
	var list struct {
		Devices []json.RawMessage `json:"devices"`
	}
	e.mustStatus(e.do("GET", "/api/devices", nil), 200).json(t, &list)
	if len(list.Devices) != 3 {
		t.Fatalf("devices stored: %d", len(list.Devices))
	}

	id := d.ID
	path := "/api/devices/" + itoa(id)
	// update: empty password keeps the old one
	e.mustStatus(e.do("PUT", path, map[string]any{"name": "VM 01", "username": "vm01", "enabled": false}), 200).json(t, &dr)
	if dr.Device.Username != "vm01" || dr.Device.Password != d.Password || dr.Device.Enabled || len(dr.Device.Rules) != 1 {
		t.Fatalf("update %+v", dr.Device)
	}
	e.mustStatus(e.do("PUT", path, map[string]any{"name": "VM 01", "password": "x"}), 400)

	// rules replace
	e.mustStatus(e.do("PUT", path+"/rules", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"domain": []string{"a.com"}}, "outbound": "direct"},
		{"enabled": false, "match": map[string]any{"ipCidr": []string{"1.1.1.1"}}, "outbound": "block"},
	}}), 200).json(t, &dr)
	if len(dr.Device.Rules) != 2 || !dr.Device.Rules[0].Enabled || dr.Device.Rules[1].Enabled {
		t.Fatalf("rules %+v", dr.Device.Rules)
	}
	e.mustStatus(e.do("PUT", path+"/rules", map[string]any{"rules": []map[string]any{
		{"match": map[string]any{"port": []int{0}}, "outbound": "direct"},
	}}), 400)
	e.mustStatus(e.do("GET", path, nil), 200).json(t, &dr)
	if len(dr.Device.Rules) != 2 {
		t.Fatalf("invalid rules were stored: %+v", dr.Device.Rules)
	}

	// password regen
	old := dr.Device.Password
	e.mustStatus(e.do("POST", path+"/password", nil), 200).json(t, &dr)
	if dr.Device.Password == old || len(dr.Device.Password) != 16 {
		t.Fatalf("regen %q", dr.Device.Password)
	}

	// delete
	var aj applyJSON
	e.mustStatus(e.do("DELETE", path, nil), 200).json(t, &aj)
	if aj.Apply.Status != "skipped" {
		t.Fatalf("apply %+v", aj.Apply)
	}
	e.mustStatus(e.do("GET", path, nil), 404)
	e.mustStatus(e.do("DELETE", path, nil), 404)
	e.mustStatus(e.do("GET", "/api/devices/abc", nil), 400)
}

const testVless = "vless://11111111-2222-3333-4444-555555555555@la1.example.net:443?encryption=none&security=tls&sni=la1.example.net&type=ws&path=%2Fws#LA-1"
const testTrojan = "trojan://secretpw@tk.example.net:443?sni=tk.example.net#Tokyo"

func TestNodesImportUpdateDelete(t *testing.T) {
	e := newAuthedEnv(t)
	text := testVless + "\n" + testTrojan + "\nnot-a-link\n"

	var pr struct {
		Nodes []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			Protocol string `json:"protocol"`
			Source   string `json:"source"`
		} `json:"nodes"`
		Errors []struct {
			Line int `json:"line"`
		} `json:"errors"`
		Apply *ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/nodes/parse", map[string]string{"text": text}), 200).json(t, &pr)
	if len(pr.Nodes) != 2 || len(pr.Errors) != 1 || pr.Errors[0].Line != 3 || pr.Apply != nil {
		t.Fatalf("parse %s", mustJSON(pr))
	}
	var nl struct {
		Nodes []json.RawMessage `json:"nodes"`
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &nl)
	if len(nl.Nodes) != 0 {
		t.Fatal("parse saved nodes")
	}

	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"text": text, "source": "自建节点"}), 200).json(t, &pr)
	if len(pr.Nodes) != 2 || pr.Nodes[0].ID == 0 || pr.Nodes[0].Source != "自建节点" || pr.Apply == nil || pr.Apply.Status != "skipped" {
		t.Fatalf("import %s", mustJSON(pr))
	}
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"text": "garbage only"}), 400)
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"text": "  "}), 400)
	big := strings.Repeat("a", maxImportText+1)
	e.mustStatus(e.do("POST", "/api/nodes/import", map[string]string{"text": big}), 413)

	nodeID := pr.Nodes[0].ID

	// manual node create / validation
	var nr struct {
		Node struct {
			ID       int64           `json:"id"`
			Name     string          `json:"name"`
			Protocol string          `json:"protocol"`
			Port     int             `json:"port"`
			Enabled  bool            `json:"enabled"`
			Outbound json.RawMessage `json:"outbound"`
		} `json:"node"`
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{
		"name": "", "outbound": map[string]any{"type": "socks", "tag": "x", "server": "10.0.0.1", "server_port": 1081},
	}), 200).json(t, &nr)
	if nr.Node.Name != "socks-10.0.0.1:1081" || !nr.Node.Enabled || strings.Contains(string(nr.Node.Outbound), `"tag"`) {
		t.Fatalf("create node %s", mustJSON(nr))
	}
	badNodes := []any{
		map[string]any{"name": "a", "outbound": "string"},
		map[string]any{"name": "a", "outbound": map[string]any{"server": "x"}},
		map[string]any{"name": "a", "outbound": map[string]any{"type": "selector"}},
		map[string]any{"name": "a"},
	}
	for i, b := range badNodes {
		r := e.mustStatus(e.do("POST", "/api/nodes", b), 400)
		var eb errorBody
		r.json(t, &eb)
		if len(eb.Problems) == 0 {
			t.Errorf("bad node %d: no problems", i)
		}
	}

	// update
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(nr.Node.ID), map[string]any{
		"name": "renamed", "enabled": false, "outbound": map[string]any{"type": "socks", "server": "10.0.0.2", "server_port": 2000},
	}), 200).json(t, &nr)
	if nr.Node.Name != "renamed" || nr.Node.Port != 2000 || nr.Node.Enabled {
		t.Fatalf("update node %s", mustJSON(nr))
	}
	e.mustStatus(e.do("PUT", "/api/nodes/9999", map[string]any{"name": "x", "outbound": map[string]any{"type": "socks"}}), 404)

	// delete conflict: referenced by a device
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "user-a", "defaultOutbound": "node:" + itoa(nodeID)}), 200)
	r := e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(nodeID), nil), 409)
	var eb errorBody
	r.json(t, &eb)
	if !strings.Contains(eb.Error, "user-a") {
		t.Fatalf("conflict message %q", eb.Error)
	}
	e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(nr.Node.ID), nil), 200)
	e.mustStatus(e.do("DELETE", "/api/nodes/"+itoa(nr.Node.ID), nil), 404)

	// latency needs a running sing-box
	e.mustStatus(e.do("POST", "/api/nodes/latency", map[string]any{"ids": []int64{nodeID}}), 503)

	// config current compiles and contains the node tag
	var cc struct {
		Config string `json:"config"`
	}
	e.mustStatus(e.do("GET", "/api/config/current", nil), 200).json(t, &cc)
	if !strings.Contains(cc.Config, `"node-`+itoa(nodeID)+`"`) {
		t.Fatalf("config lacks node tag: %s", cc.Config)
	}
}

func TestExplain(t *testing.T) {
	e := newAuthedEnv(t)
	var dr struct {
		Device struct {
			ID int64 `json:"id"`
		} `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{
		"name": "explain-me", "defaultOutbound": "direct",
		"rules": []map[string]any{
			{"match": map[string]any{"domainSuffix": []string{"openai.com"}}, "outbound": "block"},
			{"match": map[string]any{"ipCidr": []string{"10.0.0.0/8"}}, "outbound": "direct"},
		},
	}), 200).json(t, &dr)
	path := "/api/devices/" + itoa(dr.Device.ID) + "/explain"
	cases := []struct {
		target   string
		rule     int
		outbound string
	}{
		{"api.openai.com", 0, "block"},
		{"https://chat.openai.com/c/1", 0, "block"},
		{"example.com", -1, "direct"},
	}
	for _, c := range cases {
		var res struct {
			RuleIndex int    `json:"ruleIndex"`
			Outbound  string `json:"outbound"`
			Reason    string `json:"reason"`
		}
		e.mustStatus(e.do("POST", path, map[string]string{"target": c.target}), 200).json(t, &res)
		if res.RuleIndex != c.rule || res.Outbound != c.outbound || res.Reason == "" {
			t.Errorf("%s: %+v", c.target, res)
		}
	}
	e.mustStatus(e.do("POST", path, map[string]string{"target": ""}), 400)
	e.mustStatus(e.do("POST", "/api/devices/999/explain", map[string]string{"target": "a.com"}), 404)
}

func TestSettingsAndConfig(t *testing.T) {
	e := newAuthedEnv(t)
	var sr struct {
		Settings map[string]any `json:"settings"`
		Apply    *ApplyResult   `json:"apply"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	if sr.Settings["proxyPort"].(float64) != 1080 {
		t.Fatalf("settings %v", sr.Settings)
	}
	s := sr.Settings
	s["proxyPort"] = 2080
	s["publicHost"] = "192.168.10.2"
	s["dnsDirect"] = ""
	e.mustStatus(e.do("PUT", "/api/settings", s), 200).json(t, &sr)
	if sr.Settings["proxyPort"].(float64) != 2080 || sr.Settings["dnsDirect"] != "223.5.5.5" || sr.Apply == nil || sr.Apply.Status != "skipped" {
		t.Fatalf("put settings %s", mustJSON(sr))
	}

	bad := []map[string]any{
		{"proxyPort": 70000},
		{"proxyListen": "not-an-ip", "proxyPort": 1080},
		{"proxyPort": 1080, "ruleSetDetour": "node:5"},
		{"proxyPort": 1080, "logLevel": "loud"},
		{"proxyPort": 1080, "latencyTestUrl": "ftp://x"},
	}
	for i, b := range bad {
		r := e.mustStatus(e.do("PUT", "/api/settings", b), 400)
		var eb errorBody
		r.json(t, &eb)
		if len(eb.Problems) == 0 {
			t.Errorf("bad settings %d: no problems", i)
		}
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	if sr.Settings["proxyPort"].(float64) != 2080 {
		t.Fatal("invalid settings stored")
	}

	var aj applyJSON
	e.mustStatus(e.do("POST", "/api/apply", nil), 200).json(t, &aj)
	var vl struct {
		Versions []map[string]any `json:"versions"`
	}
	e.mustStatus(e.do("GET", "/api/config/versions", nil), 200).json(t, &vl)
	if len(vl.Versions) != 2 || vl.Versions[0]["id"].(float64) != float64(aj.Apply.VersionID) {
		t.Fatalf("versions %v", vl.Versions)
	}
	if _, has := vl.Versions[0]["config"]; has {
		t.Fatal("list includes config")
	}
	var vr struct {
		Version struct {
			Config string `json:"config"`
			Status string `json:"status"`
		} `json:"version"`
	}
	e.mustStatus(e.do("GET", "/api/config/versions/"+itoa(aj.Apply.VersionID), nil), 200).json(t, &vr)
	if !strings.Contains(vr.Version.Config, "clash_api") || vr.Version.Status != "skipped" {
		t.Fatalf("version %+v", vr.Version)
	}
	e.mustStatus(e.do("GET", "/api/config/versions/9999", nil), 404)

	var status struct {
		Singbox struct {
			Available bool `json:"available"`
			StartedAt *string
		} `json:"singbox"`
		LastVersion *struct {
			ID int64 `json:"id"`
		} `json:"lastVersion"`
		Proxy struct {
			Port       int    `json:"port"`
			PublicHost string `json:"publicHost"`
		} `json:"proxy"`
	}
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &status)
	if status.Singbox.Available || status.LastVersion == nil || status.Proxy.Port != 2080 || status.Proxy.PublicHost != "192.168.10.2" {
		t.Fatalf("status %s", mustJSON(status))
	}
}

func TestStaticFallback(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	r := e.mustStatus(e.do("GET", "/devices/3", nil), 200)
	if !strings.Contains(r.hdr.Get("Content-Type"), "text/html") {
		t.Fatalf("content-type %q", r.hdr.Get("Content-Type"))
	}
}

func TestUsernameDerivation(t *testing.T) {
	cases := []struct {
		name  string
		taken []string
		want  string
	}{
		{"VM-01", nil, "vm-01"},
		{"  Hello   World!! ", nil, "hello-world"},
		{"a", nil, "dev-1"},
		{"测试机", []string{"dev-1", "dev-2"}, "dev-3"},
		{"box", []string{"box", "box-2"}, "box-3"},
		{"my_box", nil, "my_box"},
		{strings.Repeat("x", 50), nil, strings.Repeat("x", 28)},
		{"-_-ab", nil, "ab"},
	}
	for _, c := range cases {
		taken := map[string]bool{}
		for _, u := range c.taken {
			taken[u] = true
		}
		if got := deriveUsername(c.name, taken); got != c.want {
			t.Errorf("deriveUsername(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	for range 20 {
		p := generatePassword(16)
		if len(p) != 16 || strings.Trim(p, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789") != "" {
			t.Fatalf("password %q", p)
		}
	}
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
