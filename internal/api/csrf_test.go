package api

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCSRFGuard(t *testing.T) {
	e := newAuthedEnv(t)
	host := strings.TrimPrefix(e.ts.URL, "http://")
	node := `{"name":"n","outbound":{"type":"socks","server":"127.0.0.1","server_port":1}}`
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		hdr    map[string]string
		want   int
	}{
		{"text/plain form post", "POST", "/api/nodes", node, map[string]string{"Content-Type": "text/plain"}, 415},
		{"urlencoded", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"multipart", "POST", "/api/nodes", node, map[string]string{"Content-Type": "multipart/form-data; boundary=x"}, 415},
		{"body without content-type", "POST", "/api/nodes", node, nil, 415},
		{"login text/plain", "POST", "/api/auth/login", `{"password":"x"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"setup text/plain", "POST", "/api/auth/setup", `{"token":"test-setup-token","password":"password123"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"setup check text/plain", "POST", "/api/auth/setup/check", `{"token":"x"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"account text/plain", "POST", "/api/auth/account", `{"old":"x","new":"newpassword1"}`, map[string]string{"Content-Type": "text/plain"}, 415},
		{"setup cross-site", "POST", "/api/auth/setup", `{"token":"test-setup-token","password":"password123"}`, map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}, 403},
		{"cross origin", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json", "Origin": "http://evil.example"}, 403},
		{"same host other port", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json", "Origin": "http://127.0.0.1:1"}, 403},
		{"null origin", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json", "Origin": "null"}, 403},
		{"sec-fetch same-site", "PUT", "/api/nodes/1", node, map[string]string{"Content-Type": "application/json", "Sec-Fetch-Site": "same-site"}, 403},
		{"sec-fetch cross-site delete", "DELETE", "/api/nodes/1", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"bodyless post cross origin", "POST", "/api/apply", "", map[string]string{"Origin": "http://evil.example"}, 403},
		{"same origin json", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json; charset=utf-8", "Origin": "http://" + host, "Sec-Fetch-Site": "same-origin"}, 200},
		{"forwarded host", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json", "Origin": "https://router.example.com", "X-Forwarded-Host": "router.example.com"}, 200},
		{"no origin json (curl)", "POST", "/api/nodes", node, map[string]string{"Content-Type": "application/json"}, 200},
		{"bodyless post ok", "POST", "/api/apply", "", map[string]string{"Origin": "http://" + host}, 200},
		{"get unaffected", "GET", "/api/nodes", "", map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"}, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var rd io.Reader
			if c.body != "" {
				rd = strings.NewReader(c.body)
			}
			req, _ := http.NewRequest(c.method, e.ts.URL+c.path, rd)
			for k, v := range c.hdr {
				req.Header.Set(k, v)
			}
			res, err := e.c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", res.StatusCode, c.want, b)
			}
		})
	}
	// The session cookie really was attached (rejections are not just 401s).
	u, _ := url.Parse(e.ts.URL)
	if len(e.c.Jar.Cookies(u)) == 0 {
		t.Fatal("no session cookie in jar")
	}
}
