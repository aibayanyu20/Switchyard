package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"testing"
	"time"

	"switchyard/internal/store"
)

// doH is e.do with extra request headers.
func (e *testEnv) doH(method, path string, body any, hdr map[string]string) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		rd = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: data, hdr: res.Header}
}

var lan = map[string]string{"X-Forwarded-For": "192.168.1.20"}

func errCode(t *testing.T, r resp) string {
	t.Helper()
	var eb errorBody
	r.json(t, &eb)
	return eb.Code
}

func (e *testEnv) fresh() *testEnv {
	// A second client (own cookie jar) against the same server.
	jar, _ := cookiejar.New(nil)
	return &testEnv{t: e.t, srv: e.srv, ts: e.ts, c: &http.Client{Jar: jar}, st: e.st}
}

func TestSetupTokenFlow(t *testing.T) {
	e := newBareEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	ctx := context.Background()
	tok, _, created, err := e.st.EnsureSetupToken(ctx, NewSetupToken, time.Now(), SetupTokenTTL, false)
	if err != nil || !created || len(tok) != 32 {
		t.Fatalf("token %q %v %v", tok, created, err)
	}

	var st authState
	e.mustStatus(e.doH("GET", "/api/auth/state", nil, lan), 200).json(t, &st)
	if st.Setup || st.LoggedIn || !st.NeedsToken || st.Username != "" {
		t.Fatalf("LAN state %+v", st)
	}
	st = authState{}
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if !st.NeedsToken {
		t.Fatalf("loopback state %+v", st)
	}
	// Loopback is not trusted: a tunnel or header-less proxy looks local.
	if r := e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"password": "password123"}), 403); errCode(t, r) != codeTokenInvalid {
		t.Fatalf("loopback without token: %s", r.body)
	}

	// setup/check
	var chk map[string]bool
	e.mustStatus(e.doH("POST", "/api/auth/setup/check", map[string]string{"token": tok}, lan), 200).json(t, &chk)
	if !chk["valid"] || chk["expired"] {
		t.Fatalf("check valid %v", chk)
	}
	e.mustStatus(e.doH("POST", "/api/auth/setup/check", map[string]string{"token": "nope"}, lan), 200).json(t, &chk)
	if chk["valid"] || chk["expired"] {
		t.Fatalf("check wrong %v", chk)
	}

	body := map[string]string{"username": " Alice ", "password": "password123"}
	if r := e.mustStatus(e.doH("POST", "/api/auth/setup", body, lan), 403); errCode(t, r) != codeTokenInvalid {
		t.Fatalf("no token: %s", r.body)
	}
	body["token"] = "wrong-token"
	e.mustStatus(e.doH("POST", "/api/auth/setup", body, lan), 403)
	body["token"] = tok
	body["username"] = "a"
	if r := e.mustStatus(e.doH("POST", "/api/auth/setup", body, lan), 400); errCode(t, r) != codeInvalid {
		t.Fatalf("bad username: %s", r.body)
	}
	body["username"] = " Alice "
	body["password"] = "short"
	e.mustStatus(e.doH("POST", "/api/auth/setup", body, lan), 400)
	body["password"] = "password123"
	r := e.mustStatus(e.doH("POST", "/api/auth/setup", body, lan), 204)
	if r.hdr.Get("Set-Cookie") == "" {
		t.Fatal("no session cookie after setup")
	}
	st = authState{}
	e.mustStatus(e.doH("GET", "/api/auth/state", nil, lan), 200).json(t, &st)
	if !st.Setup || !st.LoggedIn || st.NeedsToken || st.Username != "Alice" {
		t.Fatalf("after setup %+v", st)
	}
	if got, _, _ := e.st.SetupToken(ctx); got != "" {
		t.Fatal("token not consumed")
	}
	// Second setup (old link in another tab): 409 already_setup.
	other := e.fresh()
	if r := other.mustStatus(other.doH("POST", "/api/auth/setup", body, lan), 409); errCode(t, r) != codeAlreadySetup {
		t.Fatalf("second setup: %s", r.body)
	}
	other.mustStatus(other.doH("POST", "/api/auth/setup/check", map[string]string{"token": tok}, lan), 409)

	// Login: username is case-insensitive; wrong username is the generic 401.
	other.mustStatus(other.do("POST", "/api/auth/login", map[string]string{"username": "alice", "password": "password123"}), 204)
	other.mustStatus(other.do("GET", "/api/nodes", nil), 200)
	third := e.fresh()
	r = third.mustStatus(third.do("POST", "/api/auth/login", map[string]string{"username": "bob", "password": "password123"}), 401)
	if errCode(t, r) != codeBadCredentials {
		t.Fatalf("wrong username: %s", r.body)
	}
	r = third.mustStatus(third.do("POST", "/api/auth/login", map[string]string{"username": "Alice", "password": "wrong-pass"}), 401)
	if errCode(t, r) != codeBadCredentials {
		t.Fatalf("wrong password: %s", r.body)
	}
	// No username field: password only (scripts).
	third.mustStatus(third.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 204)
}

func TestSetupTokenExpired(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	if err := e.st.SetSetupToken(context.Background(), "expired-token", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	var chk map[string]bool
	e.mustStatus(e.doH("POST", "/api/auth/setup/check", map[string]string{"token": "expired-token"}, lan), 200).json(t, &chk)
	if chk["valid"] || !chk["expired"] {
		t.Fatalf("check %v", chk)
	}
	r := e.mustStatus(e.doH("POST", "/api/auth/setup", map[string]string{"password": "password123", "token": "expired-token"}, lan), 403)
	if errCode(t, r) != codeTokenExpired {
		t.Fatalf("expired: %s", r.body)
	}
	// A valid token works; missing username = admin.
	if err := e.st.SetSetupToken(context.Background(), "fresh-token", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": "fresh-token", "password": "password123"}), 204)
	if u, _ := e.st.AdminUsername(context.Background()); u != "admin" {
		t.Fatalf("username %q", u)
	}
}

func TestSetupThrottleSharedWithLogin(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	if err := e.st.SetSetupToken(context.Background(), "the-real-token", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < throttleMax; i++ {
		e.mustStatus(e.doH("POST", "/api/auth/setup", map[string]string{"password": "password123", "token": "guess" + strconv.Itoa(i)}, lan), 403)
	}
	r := e.mustStatus(e.doH("POST", "/api/auth/setup", map[string]string{"password": "password123", "token": "the-real-token"}, lan), 429)
	if errCode(t, r) != codeThrottled {
		t.Fatalf("code %s", r.body)
	}
	if ra, err := strconv.Atoi(r.hdr.Get("Retry-After")); err != nil || ra < 1 {
		t.Fatalf("Retry-After %q", r.hdr.Get("Retry-After"))
	}
	// Same per-IP bucket as login.
	e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 429)
}

func TestLoginThrottleRetryAfter(t *testing.T) {
	e := newAuthedEnv(t)
	e.mustStatus(e.do("POST", "/api/auth/logout", nil), 204)
	for i := 0; i < throttleMax; i++ {
		e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"username": "nobody", "password": "password123"}), 401)
	}
	r := e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 429)
	if ra, err := strconv.Atoi(r.hdr.Get("Retry-After")); err != nil || ra < 1 || ra > 60 {
		t.Fatalf("Retry-After %q", r.hdr.Get("Retry-After"))
	}
}

func TestAccountChange(t *testing.T) {
	e := newAuthedEnv(t) // admin / password123
	other := e.fresh()
	other.mustStatus(other.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 204)
	other.mustStatus(other.do("GET", "/api/nodes", nil), 200)

	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "password123"}), 400)
	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "password123", "username": "x!"}), 400)
	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "password123", "new": "short"}), 400)
	r := e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "wrong-pass", "new": "newpassword1"}), 401)
	if errCode(t, r) != codeWrongPassword {
		t.Fatalf("wrong old: %s", r.body)
	}
	// A 401 wrong_password does not end the current session.
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200)

	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "password123", "username": "home-admin", "new": "newpassword1"}), 204)
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200)         // current session kept
	other.mustStatus(other.do("GET", "/api/nodes", nil), 401) // others dropped
	var st authState
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if st.Username != "home-admin" {
		t.Fatalf("username %q", st.Username)
	}
	// Username only: password unchanged.
	e.mustStatus(e.do("POST", "/api/auth/account", map[string]string{"old": "newpassword1", "username": "admin2"}), 204)
	third := e.fresh()
	third.mustStatus(third.do("POST", "/api/auth/login", map[string]string{"username": "home-admin", "password": "newpassword1"}), 401)
	third.mustStatus(third.do("POST", "/api/auth/login", map[string]string{"username": "ADMIN2", "password": "newpassword1"}), 204)
	// The /api/auth/password alias keeps its pre-v0.8 contract (400 on a wrong old).
	e.mustStatus(e.do("POST", "/api/auth/password", map[string]string{"old": "nope-nope", "new": "newpassword2"}), 400)
	e.mustStatus(e.do("POST", "/api/auth/password", map[string]string{"old": "newpassword1", "new": "newpassword2"}), 204)
	if u, _ := e.st.AdminUsername(context.Background()); u != "admin2" {
		t.Fatalf("alias changed the username: %q", u)
	}
}

// A pre-v0.8 database has only admin_password_hash: the username reads as
// "admin" and both login styles work.
func TestLegacyHashOnly(t *testing.T) {
	e := newEnv(t, "/nonexistent/sing-box", "127.0.0.1:1")
	h, _ := HashAdminPassword("password123")
	if err := e.st.SetAdminPasswordHash(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "password123"}), 204)
	var st authState
	e.mustStatus(e.do("GET", "/api/auth/state", nil), 200).json(t, &st)
	if !st.Setup || !st.LoggedIn || st.Username != store.DefaultAdminUsername {
		t.Fatalf("state %+v", st)
	}
	f := e.fresh()
	f.mustStatus(f.do("POST", "/api/auth/login", map[string]string{"password": "password123"}), 204)
}
