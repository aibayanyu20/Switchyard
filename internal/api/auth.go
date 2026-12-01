package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"switchyard/internal/store"
)

const (
	minAdminPassword = 8
	maxAdminPassword = 72 // bcrypt limit
	throttleWindow   = time.Minute
	throttleMax      = 5
)

// HashAdminPassword returns a bcrypt hash suitable for store.SetAdminPasswordHash.
func HashAdminPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

func adminPasswordProblem(pw string) string {
	if len(pw) < minAdminPassword {
		return "密码至少 8 个字符"
	}
	if len(pw) > maxAdminPassword {
		return "密码最多 72 字节"
	}
	return ""
}

// --- sessions ---

// session is one logged-in browser. acct fingerprints the admin password
// hash the session was created under: when the hash changes behind the
// server's back (e.g. "switchyard admin-password" run from the CLI),
// validSession rejects it, so a CLI reset locks out every other browser.
type session struct {
	exp  time.Time
	acct string
}

// acctFingerprint returns a short digest of the stored admin password hash.
func acctFingerprint(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:16])
}

func (s *Server) newSession(hash string) (string, time.Time) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	tok := hex.EncodeToString(b)
	exp := s.now().Add(sessionTTL)
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	// opportunistic sweep
	now := s.now()
	for t, e := range s.sessions {
		if now.After(e.exp) {
			delete(s.sessions, t)
		}
	}
	s.sessions[tok] = session{exp: exp, acct: acctFingerprint(hash)}
	return tok, exp
}

// validSession reports whether the request carries a live session created
// under the admin password hash currently stored (one cheap kv read).
func (s *Server) validSession(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	if !s.sessionTokValid(r.Context(), c.Value) {
		return "", false
	}
	return c.Value, true
}

// sessionTokValid reports whether tok is a live session created under the
// admin password hash currently stored. v0.16: live sockets re-check their
// session with it on every heartbeat.
func (s *Server) sessionTokValid(ctx context.Context, tok string) bool {
	s.sessMu.Lock()
	sess, ok := s.sessions[tok]
	if ok && s.now().After(sess.exp) {
		delete(s.sessions, tok)
		ok = false
	}
	s.sessMu.Unlock()
	if !ok {
		return false
	}
	hash, err := s.st.AdminPasswordHash(ctx)
	if err != nil {
		return false // fail closed; the next request retries
	}
	if hash == "" || acctFingerprint(hash) != sess.acct {
		s.sessMu.Lock()
		if cur, ok := s.sessions[tok]; ok && cur.acct == sess.acct {
			delete(s.sessions, tok)
		}
		s.sessMu.Unlock()
		return false
	}
	return true
}

func (s *Server) dropSession(tok string) {
	s.sessMu.Lock()
	delete(s.sessions, tok)
	s.sessMu.Unlock()
	s.live.closeSession(tok, liveCloseSessionEnded)
}

// dropOtherSessions invalidates every session except keep, which is
// re-bound to the new password hash.
func (s *Server) dropOtherSessions(keep, hash string) {
	s.sessMu.Lock()
	for t := range s.sessions {
		if t != keep {
			delete(s.sessions, t)
		}
	}
	if sess, ok := s.sessions[keep]; ok {
		sess.acct = acctFingerprint(hash)
		s.sessions[keep] = sess
	}
	s.sessMu.Unlock()
	s.live.closeOthers(keep, liveCloseSessionEnded)
}

// setSessionCookie starts a session bound to the admin password hash.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, hash string) {
	tok, exp := s.newSession(hash)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    tok,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.validSession(r); !ok {
			writeError(w, http.StatusUnauthorized, "未登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- throttle ---

// reserveAttempt atomically checks the throttle for ip and, if allowed,
// reserves a slot for one password check. In-flight checks count towards
// the limit, so parallel guesses cannot all slip past the check before any
// failure is recorded. Every successful reservation must be released with
// finishAttempt. When throttled it returns false and the seconds to wait.
func (s *Server) reserveAttempt(ip string) (bool, int) {
	s.thrMu.Lock()
	defer s.thrMu.Unlock()
	now := s.now()
	recent := s.failures[ip][:0]
	for _, t := range s.failures[ip] {
		if now.Sub(t) < throttleWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) == 0 {
		delete(s.failures, ip)
	} else {
		s.failures[ip] = recent
	}
	if len(recent)+s.inflight[ip] >= throttleMax {
		wait := 1
		if len(recent) > 0 {
			wait = max(int((throttleWindow-now.Sub(recent[0]))/time.Second), 1)
		}
		return false, wait
	}
	s.inflight[ip]++
	return true, 0
}

type attemptOutcome int

const (
	attemptAborted attemptOutcome = iota // password never compared
	attemptFailed                        // wrong password
	attemptOK                            // correct password
)

// finishAttempt releases a slot taken by reserveAttempt and records the
// outcome: a failure is remembered, a success clears the ip's failures.
func (s *Server) finishAttempt(ip string, outcome attemptOutcome) {
	s.thrMu.Lock()
	defer s.thrMu.Unlock()
	if s.inflight[ip] <= 1 {
		delete(s.inflight, ip)
	} else {
		s.inflight[ip]--
	}
	switch outcome {
	case attemptFailed:
		s.failures[ip] = append(s.failures[ip], s.now())
	case attemptOK:
		delete(s.failures, ip)
	}
}

func writeThrottled(w http.ResponseWriter, wait int) {
	wait = max(wait, 1)
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	writeErrorCode(w, http.StatusTooManyRequests, codeThrottled, "尝试次数过多，请 "+strconv.Itoa(wait)+" 秒后再试")
}

// Machine-readable error codes (errorBody.Code) of the auth endpoints.
const (
	codeTokenInvalid   = "token_invalid"
	codeTokenExpired   = "token_expired"
	codeAlreadySetup   = "already_setup"
	codeBadCredentials = "bad_credentials"
	codeWrongPassword  = "wrong_password"
	codeThrottled      = "throttled"
	codeInvalid        = "invalid"

	msgAlreadySetup = "已经设置过管理员账号"
)

// writeInvalid writes 400 {code: invalid, error, problems: [msg]}.
func writeInvalid(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, errorBody{Error: msg, Code: codeInvalid, Problems: []string{msg}})
}

// --- first-run setup token / account validation (v0.8) ---

// SetupTokenTTL is how long a first-run setup link stays valid.
const SetupTokenTTL = 24 * time.Hour

// NewSetupToken returns a fresh first-run setup token: 24 random bytes,
// base64url without padding (32 characters).
func NewSetupToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

// UsernameProblemText is the error shown for an unusable admin username.
const UsernameProblemText = "用户名需要 3–32 位，只能用字母、数字、- 或 _"

// ValidateUsername trims name and checks it; it returns the trimmed name and
// "" or the problem text.
func ValidateUsername(name string) (string, string) {
	name = strings.TrimSpace(name)
	if !usernameRE.MatchString(name) {
		return name, UsernameProblemText
	}
	return name, ""
}

// AdminPasswordProblem returns "" or why pw cannot be the admin password.
func AdminPasswordProblem(pw string) string { return adminPasswordProblem(pw) }

// checkSetupToken compares tok with the stored setup token in constant
// time. It returns "" when tok is valid, else codeTokenInvalid or
// codeTokenExpired.
func (s *Server) checkSetupToken(ctx context.Context, tok string) (string, error) {
	want, exp, err := s.st.SetupToken(ctx)
	if err != nil {
		return "", err
	}
	if want == "" || tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(want)) != 1 {
		return codeTokenInvalid, nil
	}
	if !s.now().Before(exp) {
		return codeTokenExpired, nil
	}
	return "", nil
}

// --- handlers ---

type authState struct {
	Setup      bool   `json:"setup"`
	LoggedIn   bool   `json:"loggedIn"`
	NeedsToken bool   `json:"needsToken"`
	Username   string `json:"username,omitempty"`
}

func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	_, logged := s.validSession(r)
	st := authState{Setup: hash != "", LoggedIn: logged && hash != ""}
	st.NeedsToken = !st.Setup // claiming always needs the setup-link token
	if st.LoggedIn {
		if st.Username, err = s.st.AdminUsername(r.Context()); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetupCheck(w http.ResponseWriter, r *http.Request) {
	ip := peerIP(r)
	var body struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if hash != "" {
		writeErrorCode(w, http.StatusConflict, codeAlreadySetup, msgAlreadySetup)
		return
	}
	code, err := s.checkSetupToken(r.Context(), body.Token)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if code == codeTokenInvalid {
		outcome = attemptFailed
	}
	writeJSON(w, http.StatusOK, map[string]bool{"valid": code == "", "expired": code == codeTokenExpired})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	ip := peerIP(r)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Token    string `json:"token"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	hash, err := s.st.AdminPasswordHash(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if hash != "" {
		writeErrorCode(w, http.StatusConflict, codeAlreadySetup, msgAlreadySetup)
		return
	}
	// Always require the token, even from loopback: a tunnel or a reverse
	// proxy that adds no forwarding headers makes remote visitors look local.
	code, err := s.checkSetupToken(ctx, body.Token)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	switch code {
	case codeTokenInvalid:
		outcome = attemptFailed
		s.log.Warn("setup with an invalid token", "ip", ip)
		writeErrorCode(w, http.StatusForbidden, codeTokenInvalid, "设置链接无效")
		return
	case codeTokenExpired:
		writeErrorCode(w, http.StatusForbidden, codeTokenExpired, "设置链接已过期")
		return
	}
	username := store.DefaultAdminUsername
	if strings.TrimSpace(body.Username) != "" {
		var p string
		if username, p = ValidateUsername(body.Username); p != "" {
			writeInvalid(w, p)
			return
		}
	}
	if p := adminPasswordProblem(body.Password); p != "" {
		writeInvalid(w, p)
		return
	}
	h, err := HashAdminPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.st.SetAdminAccount(ctx, username, h); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	outcome = attemptOK
	s.log.Info("admin account created", "username", username, "ip", ip)
	s.setSessionCookie(w, r, h)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := peerIP(r)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if hash == "" {
		writeError(w, http.StatusUnauthorized, "尚未设置管理员账号")
		return
	}
	userOK := true
	if u := strings.TrimSpace(body.Username); u != "" {
		stored, err := s.st.AdminUsername(r.Context())
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		userOK = strings.EqualFold(u, stored)
	}
	// Always run bcrypt so a wrong username takes as long as a wrong password.
	pwOK := bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.Password)) == nil
	if !userOK || !pwOK {
		outcome = attemptFailed
		s.log.Warn("login failed", "ip", ip)
		writeErrorCode(w, http.StatusUnauthorized, codeBadCredentials, "用户名或密码不对")
		return
	}
	outcome = attemptOK
	s.setSessionCookie(w, r, hash)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if tok, ok := s.validSession(r); ok {
		s.dropSession(tok)
	}
	clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// handleAccount: POST /api/auth/account {old, username?, new?} changes the
// admin username and/or password. A wrong current password is 401
// wrong_password (the UI must not treat it as "logged out").
func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Old      string  `json:"old"`
		Username *string `json:"username"`
		New      string  `json:"new"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	username := ""
	if body.Username != nil && strings.TrimSpace(*body.Username) != "" {
		var p string
		if username, p = ValidateUsername(*body.Username); p != "" {
			writeInvalid(w, p)
			return
		}
	}
	if username == "" && body.New == "" {
		writeInvalid(w, "请填写新用户名或新密码")
		return
	}
	if body.New != "" {
		if p := adminPasswordProblem(body.New); p != "" {
			writeInvalid(w, "新"+p)
			return
		}
	}
	s.changeAccount(w, r, body.Old, username, body.New, true)
}

// handleChangePassword: POST /api/auth/password {old, new} (pre-v0.8 alias
// of /api/auth/account with only "new"; a wrong old password stays 400).
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if p := adminPasswordProblem(body.New); p != "" {
		writeProblems(w, "新"+p, nil)
		return
	}
	s.changeAccount(w, r, body.Old, "", body.New, false)
}

// changeAccount checks old and stores username ("" = unchanged) and newPW
// ("" = unchanged); on success every other session is dropped.
func (s *Server) changeAccount(w http.ResponseWriter, r *http.Request, old, username, newPW string, wrong401 bool) {
	ip := peerIP(r)
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	hash, err := s.st.AdminPasswordHash(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(old)) != nil {
		outcome = attemptFailed
		if wrong401 {
			writeErrorCode(w, http.StatusUnauthorized, codeWrongPassword, "当前密码不对")
		} else {
			writeProblems(w, "原密码错误", nil)
		}
		return
	}
	outcome = attemptOK
	if newPW != "" {
		if hash, err = HashAdminPassword(newPW); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if username == "" {
		if username, err = s.st.AdminUsername(ctx); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	// Read the session before the hash changes (validSession checks it).
	tok, _ := s.validSession(r)
	if err := s.st.SetAdminAccount(ctx, username, hash); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.dropOtherSessions(tok, hash)
	w.WriteHeader(http.StatusNoContent)
}
