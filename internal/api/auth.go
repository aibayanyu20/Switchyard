package api

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/crypto/bcrypt"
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

func (s *Server) newSession() (string, time.Time) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	tok := hex.EncodeToString(b)
	exp := s.now().Add(sessionTTL)
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	// opportunistic sweep
	now := s.now()
	for t, e := range s.sessions {
		if now.After(e) {
			delete(s.sessions, t)
		}
	}
	s.sessions[tok] = exp
	return tok, exp
}

func (s *Server) validSession(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	exp, ok := s.sessions[c.Value]
	if !ok {
		return "", false
	}
	if s.now().After(exp) {
		delete(s.sessions, c.Value)
		return "", false
	}
	return c.Value, true
}

func (s *Server) dropSession(tok string) {
	s.sessMu.Lock()
	delete(s.sessions, tok)
	s.sessMu.Unlock()
}

// dropOtherSessions invalidates every session except keep.
func (s *Server) dropOtherSessions(keep string) {
	s.sessMu.Lock()
	for t := range s.sessions {
		if t != keep {
			delete(s.sessions, t)
		}
	}
	s.sessMu.Unlock()
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request) {
	tok, exp := s.newSession()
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

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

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
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	writeError(w, http.StatusTooManyRequests, "尝试次数过多，请 "+strconv.Itoa(wait)+" 秒后再试")
}

// --- handlers ---

func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	_, logged := s.validSession(r)
	writeJSON(w, http.StatusOK, map[string]bool{"setup": hash != "", "loggedIn": logged && hash != ""})
}

type passwordBody struct {
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var body passwordBody
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if p := adminPasswordProblem(body.Password); p != "" {
		writeProblems(w, p, nil)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	hash, err := s.st.AdminPasswordHash(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if hash != "" {
		writeError(w, http.StatusConflict, "管理员密码已设置")
		return
	}
	h, err := HashAdminPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.st.SetAdminPasswordHash(ctx, h); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.setSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	var body passwordBody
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
		writeError(w, http.StatusUnauthorized, "尚未设置管理员密码")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.Password)) != nil {
		outcome = attemptFailed
		s.log.Warn("login failed", "ip", ip)
		writeError(w, http.StatusUnauthorized, "密码错误")
		return
	}
	outcome = attemptOK
	s.setSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if tok, ok := s.validSession(r); ok {
		s.dropSession(tok)
	}
	clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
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
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.Old)) != nil {
		outcome = attemptFailed
		writeProblems(w, "原密码错误", nil)
		return
	}
	outcome = attemptOK
	h, err := HashAdminPassword(body.New)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.st.SetAdminPasswordHash(ctx, h); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	tok, _ := s.validSession(r)
	s.dropOtherSessions(tok)
	w.WriteHeader(http.StatusNoContent)
}
