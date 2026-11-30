package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseTrustedProxy(t *testing.T) {
	good := map[string]string{
		"127.0.0.1":           "127.0.0.1/32",
		" 10.0.0.5 ":          "10.0.0.5/32",
		"192.168.1.7/24":      "192.168.1.0/24",
		"::1":                 "::1/128",
		"fd00::1/64":          "fd00::/64",
		"::ffff:10.1.2.3":     "10.1.2.3/32",
		"::ffff:10.1.2.0/120": "10.1.2.0/24",
	}
	for in, want := range good {
		p, err := parseTrustedProxy(in)
		if err != nil || p.String() != want {
			t.Errorf("%q: %v %v, want %s", in, p, err, want)
		}
	}
	for _, in := range []string{"", "x", "1.2.3.4/33", "fe80::1%eth0", "localhost", "1.2.3.4:80", "::ffff:1.2.3.4/90"} {
		if _, err := parseTrustedProxy(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	if p := validateTrustedProxies([]string{"0.0.0.0/0"}); len(p) != 1 {
		t.Errorf("0.0.0.0/0: %v", p)
	}
	if p := validateTrustedProxies([]string{"::/0"}); len(p) != 1 {
		t.Errorf("::/0: %v", p)
	}
	if p := validateTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8", "::1"}); p != nil {
		t.Errorf("valid list: %v", p)
	}
	many := make([]string, maxTrustedProxies+1)
	for i := range many {
		many[i] = "10.0.0.1"
	}
	if p := validateTrustedProxies(many); len(p) == 0 {
		t.Error("too many accepted")
	}
	if got := normTrustedProxies([]string{" 127.0.0.1", "", "127.0.0.1", "::1 "}); strings.Join(got, ",") != "127.0.0.1,::1" {
		t.Errorf("norm: %v", got)
	}
}

func TestClientIPResolution(t *testing.T) {
	s := &Server{now: time.Now}
	s.setTrustedProxies([]string{"127.0.0.1", "10.0.0.0/8", "::1"})
	cases := []struct {
		name   string
		remote string
		xff    []string
		xri    string
		want   string
	}{
		{"untrusted peer ignores headers", "203.0.113.9:4000", []string{"1.1.1.1"}, "2.2.2.2", "203.0.113.9"},
		{"trusted peer, no headers", "127.0.0.1:4000", nil, "", "127.0.0.1"},
		{"trusted peer, single xff", "127.0.0.1:4000", []string{"198.51.100.7"}, "", "198.51.100.7"},
		{"rightmost untrusted wins over forged left", "127.0.0.1:4000", []string{"6.6.6.6, 198.51.100.7"}, "", "198.51.100.7"},
		{"skip chained trusted proxies", "127.0.0.1:4000", []string{"198.51.100.7, 10.1.1.1, 10.2.2.2"}, "", "198.51.100.7"},
		{"multiple header lines", "127.0.0.1:4000", []string{"6.6.6.6", "198.51.100.7, 10.1.1.1"}, "", "198.51.100.7"},
		{"all trusted -> leftmost", "127.0.0.1:4000", []string{"10.1.1.1, 10.2.2.2"}, "", "10.1.1.1"},
		{"garbage stops at last genuine", "127.0.0.1:4000", []string{"198.51.100.7, garbage, 10.1.1.1"}, "", "10.1.1.1"},
		{"garbage only -> peer", "127.0.0.1:4000", []string{"unknown"}, "", "127.0.0.1"},
		{"port and brackets", "127.0.0.1:4000", []string{"[2001:db8::5]:443"}, "", "2001:db8::5"},
		{"ipv4 with port", "127.0.0.1:4000", []string{"198.51.100.7:1234"}, "", "198.51.100.7"},
		{"mapped v4 unmapped", "127.0.0.1:4000", []string{"::ffff:198.51.100.7"}, "", "198.51.100.7"},
		{"empty entries skipped", "127.0.0.1:4000", []string{"198.51.100.7, ,"}, "", "198.51.100.7"},
		{"x-real-ip is never read", "[::1]:4000", nil, "198.51.100.8", "::1"},
		{"x-real-ip cannot override xff", "127.0.0.1:4000", []string{"198.51.100.7"}, "198.51.100.8", "198.51.100.7"},
		{"many empty entries count toward the cap", "127.0.0.1:4000", []string{"198.51.100.7" + strings.Repeat(",", maxForwardedHops)}, "", "127.0.0.1"},
		{"zone rejected", "127.0.0.1:4000", []string{"fe80::1%eth0"}, "", "127.0.0.1"},
		{"trusted mapped peer", "[::ffff:10.9.9.9]:4000", []string{"198.51.100.7"}, "", "198.51.100.7"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if c.xri != "" {
			r.Header.Set("X-Real-IP", c.xri)
		}
		if got := s.subClientIP(r); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}

	// hop cap: a long forged chain of trusted addresses stops after maxForwardedHops
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "198.51.100.7"+strings.Repeat(", 10.0.0.1", maxForwardedHops+5))
	if got := s.subClientIP(r); got != "10.0.0.1" {
		t.Errorf("hop cap: %s", got)
	}

	// nobody trusted: headers ignored even from loopback
	s2 := &Server{now: time.Now}
	s2.setTrustedProxies(nil)
	r = httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	if got := s2.subClientIP(r); got != "127.0.0.1" {
		t.Errorf("untrusted loopback: %s", got)
	}
}

// The cache picks up settings changed behind its back after the TTL.
func TestTrustedProxiesCacheTTL(t *testing.T) {
	e := newAuthedEnv(t)
	now := time.Now()
	e.srv.now = func() time.Time { return now }
	ctx := context.Background()
	if got := e.srv.trustedProxies(ctx); len(got) != 0 {
		t.Fatalf("default: %v", got)
	}
	st, _ := e.st.GetSettings(ctx)
	st.TrustedProxies = []string{"127.0.0.1"}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	if got := e.srv.trustedProxies(ctx); len(got) != 0 {
		t.Fatalf("within TTL: %v", got)
	}
	now = now.Add(trustedProxyTTL)
	if got := e.srv.trustedProxies(ctx); len(got) != 1 {
		t.Fatalf("after TTL: %v", got)
	}
}

// The panel never believes forwarded headers, even from a trusted proxy:
// a panel behind a plain TCP tunnel also arrives from 127.0.0.1, and a forged
// X-Forwarded-For must not give each login guess a fresh throttle bucket.
func TestLoginThrottleIgnoresForwardedHeaders(t *testing.T) {
	e := newAuthedEnv(t)
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["trustedProxies"] = []string{"127.0.0.1", "::1"}
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200).json(t, &sr)
	if tp, _ := sr.Settings["trustedProxies"].([]any); len(tp) != 2 {
		t.Fatalf("saved: %v", sr.Settings["trustedProxies"])
	}
	for _, bad := range [][]string{{"0.0.0.0/0"}, {"nope"}} {
		sr.Settings["trustedProxies"] = bad
		e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 400)
	}

	login := func(ip, pw string) int {
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/auth/login", strings.NewReader(`{"password":"`+pw+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		req.Header.Set("X-Real-IP", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for i := 0; i < throttleMax; i++ {
		if c := login("198.51.100."+itoa(int64(i+1)), "wrong-pass"); c != 401 {
			t.Fatalf("attempt %d: %d", i, c)
		}
	}
	if c := login("198.51.100.200", "password123"); c != 429 {
		t.Fatalf("forged XFF bypassed the login throttle: %d", c)
	}
}

// The subscription limiter keys on the real client behind a trusted proxy.
func TestSubLimiterBehindTrustedProxy(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.setTrustedProxies([]string{"127.0.0.1", "::1"})
	ts := httptest.NewServer(e.srv.SubHandler())
	defer ts.Close()
	get := func(ip string) int {
		req, _ := http.NewRequest("GET", ts.URL+"/sub/"+strings.Repeat("A", 43), nil)
		req.Header.Set("X-Forwarded-For", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for i := 0; i < subFailMax; i++ {
		if c := get("198.51.100.1"); c != 404 {
			t.Fatalf("probe %d: %d", i, c)
		}
	}
	if c := get("198.51.100.1"); c != http.StatusTooManyRequests {
		t.Fatalf("scanner not limited: %d", c)
	}
	if c := get("198.51.100.2"); c != 404 {
		t.Fatalf("other client limited: %d", c)
	}
}
