package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

// Parallel wrong guesses must not get past the throttle before any failure
// has been recorded.
func TestLoginThrottleConcurrent(t *testing.T) {
	e := newAuthedEnv(t)
	e.mustStatus(e.do("POST", "/api/auth/logout", nil), 204)
	const n = 40
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("POST", e.ts.URL+"/api/auth/login", strings.NewReader(`{"password":"wrong-guess"}`))
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			codes[i] = res.StatusCode
		}()
	}
	wg.Wait()
	count := map[int]int{}
	for _, c := range codes {
		count[c]++
	}
	if count[401] > throttleMax || count[401]+count[429] != n {
		t.Fatalf("codes %v: want at most %d bcrypt checks (401), rest 429", count, throttleMax)
	}
	// still throttled for the right password
	e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 429)
}

func TestReserveAttempt(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	cases := []struct {
		name     string
		failures int
		age      time.Duration
		inflight int
		want     bool
	}{
		{"fresh", 0, 0, 0, true},
		{"below limit", throttleMax - 1, 0, 0, true},
		{"at limit", throttleMax, 0, 0, false},
		{"inflight counts", throttleMax - 2, 0, 2, false},
		{"only inflight", 0, 0, throttleMax, false},
		{"expired failures", throttleMax, throttleWindow, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := New(Options{})
			s.now = func() time.Time { return now }
			for range c.failures {
				s.failures["ip"] = append(s.failures["ip"], now.Add(-c.age))
			}
			if c.inflight > 0 {
				s.inflight["ip"] = c.inflight
			}
			ok, wait := s.reserveAttempt("ip")
			if ok != c.want {
				t.Fatalf("ok=%v want %v", ok, c.want)
			}
			if !ok && wait < 1 {
				t.Fatalf("wait %d", wait)
			}
			if ok {
				if s.inflight["ip"] != c.inflight+1 {
					t.Fatalf("inflight %d", s.inflight["ip"])
				}
				s.finishAttempt("ip", attemptFailed)
				if s.inflight["ip"] != c.inflight {
					t.Fatalf("inflight after finish %d", s.inflight["ip"])
				}
			}
		})
	}
	s := New(Options{})
	s.reserveAttempt("ip")
	s.finishAttempt("ip", attemptOK)
	if len(s.failures) != 0 || len(s.inflight) != 0 {
		t.Fatalf("success left state %v %v", s.failures, s.inflight)
	}
}

func TestBlameTag(t *testing.T) {
	cfg := []byte(`{"outbounds":[{"type":"direct","tag":"direct"},{"type":"bogus","tag":"node-7"}]}`)
	cases := []struct{ out, want string }{
		{"decode config at config.json: outbounds[1]: unknown outbound type: bogus", "node-7"},
		{"outbounds[1].foo: json: unknown field \"foo\"", "node-7"},
		{"outbounds[9]: x", ""},
		{"dependency[missing] not found for outbound[node-3]", "node-3"},
		{"something else", ""},
	}
	for _, c := range cases {
		if got := blameTag(c.out, cfg); got != c.want {
			t.Errorf("blameTag(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

func TestForbiddenOutboundFields(t *testing.T) {
	e := newAuthedEnv(t)
	cases := []struct {
		name string
		ob   map[string]any
		want int
	}{
		{"detour", map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1, "detour": "node-1"}, 400},
		{"domain_resolver", map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1, "domain_resolver": "x"}, 400},
		{"plain", map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1}, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": c.name, "outbound": c.ob}), c.want)
		})
	}
}

// Nodes sing-box rejects must not be saved: they would break every later
// apply, including unrelated device changes.
func TestRealSingBoxRejectsBadNodes(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	clash := "127.0.0.1:" + strconv.Itoa(freePort(t))
	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["proxyListen"] = "127.0.0.1"
	sr.Settings["proxyPort"] = freePort(t)
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)

	bad := []struct {
		name string
		ob   map[string]any
		want string // substring of the first problem
	}{
		{"unknown type", map[string]any{"type": "bogus", "server": "1.2.3.4", "server_port": 1}, "不支持的 outbound 类型"},
		{"unknown field", map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1, "bogusfield": 1}, "不允许字段"},
		{"tor executable", map[string]any{"type": "tor", "executable_path": "/bin/sh", "extra_args": []string{"-c", "id"}}, "不支持的 outbound 类型"},
		// passes the allowlist, rejected by the real sing-box check
		{"bad cipher", map[string]any{"type": "shadowsocks", "server": "1.2.3.4", "server_port": 1, "method": "bogus-cipher", "password": "x"}, "sing-box"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			var er errorBody
			e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": c.name, "outbound": c.ob}), 400).json(t, &er)
			if len(er.Problems) == 0 || !strings.Contains(er.Problems[0], c.want) {
				t.Fatalf("problems %v", er.Problems)
			}
		})
	}

	// a good node, then an update that breaks it
	var nr struct {
		Node struct {
			ID int64 `json:"id"`
		} `json:"node"`
		Apply ApplyResult `json:"apply"`
	}
	good := map[string]any{"type": "socks", "server": "127.0.0.1", "server_port": 1}
	e.mustStatus(e.do("POST", "/api/nodes", map[string]any{"name": "good", "outbound": good}), 200).json(t, &nr)
	if nr.Apply.Status != "applied" {
		t.Fatalf("good node apply %+v", nr.Apply)
	}
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(nr.Node.ID), map[string]any{"name": "good", "outbound": bad[0].ob}), 400)

	// import: the bad entry is dropped and reported, the good one saved
	var ir struct {
		Nodes  []map[string]any `json:"nodes"`
		Errors []struct {
			Input string `json:"input"`
			Error string `json:"error"`
		} `json:"errors"`
		Apply ApplyResult `json:"apply"`
	}
	text := `[{"type":"socks","tag":"ok-imp","server":"127.0.0.1","server_port":2},` +
		`{"type":"socks","tag":"bad-imp","server":"127.0.0.1","server_port":3,"bogusfield":1}]`
	r := e.do("POST", "/api/nodes/import", map[string]string{"text": text, "source": "t"})
	if r.status == 200 {
		r.json(t, &ir)
		for _, n := range ir.Nodes {
			if n["name"] == "bad-imp" {
				t.Fatalf("bad node imported: %s", r.body)
			}
		}
		if ir.Apply.Status != "applied" {
			t.Fatalf("import apply %+v", ir.Apply)
		}
	} else if r.status != 400 {
		t.Fatalf("import status %d: %s", r.status, r.body)
	}
	t.Logf("import: %d %s", r.status, r.body)

	// vetImport directly: the sing-box check drops exactly the bad node
	mk := func(name, ob string) model.Node {
		n := model.Node{Name: name, Enabled: true, Outbound: json.RawMessage(ob)}
		if err := n.SummarizeOutbound(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	kept, rejected, problems, err := e.srv.vetImport(context.Background(), []model.Node{
		mk("a", `{"type":"socks","server":"127.0.0.1","server_port":4}`),
		mk("b", `{"type":"socks","server":"127.0.0.1","server_port":5,"bogusfield":1}`),
		mk("c", `{"type":"socks","server":"127.0.0.1","server_port":6,"detour":"x"}`),
		mk("d", `{"type":"socks","server":"127.0.0.1","server_port":7}`),
	})
	if err != nil || problems != nil {
		t.Fatalf("vetImport err=%v problems=%v", err, problems)
	}
	if len(kept) != 2 || kept[0].Name != "a" || kept[1].Name != "d" || len(rejected) != 2 {
		t.Fatalf("kept %+v rejected %+v", kept, rejected)
	}

	// unrelated device changes still go live
	var dr applyJSON
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "vm2", "defaultOutbound": "direct"}), 200).json(t, &dr)
	if dr.Apply.Status != "applied" {
		t.Fatalf("device apply %+v", dr.Apply)
	}
}
