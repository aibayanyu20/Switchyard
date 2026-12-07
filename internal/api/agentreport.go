package api

// v0.33 状态上报: POST /sub/agent/report on the subscription port (and only
// there: the servers reach the panel at home through the published
// subscription address, Settings.SubscriptionBaseURL). A deployed server's
// sy-agent sends its status there with a bearer token; only the token's
// sha256 hex is stored (relays.report_hash). The answer says when to report
// next (3 s while anyone watches, else 30 s) and may carry TCP probes for
// 经中转测延迟 (serverping.go): the agent dials them and sends the results
// with its next report, right away.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	agentReportPath = "/sub/agent/report"
	agentReportMax  = 8 << 10 // request body limit
	agentStrMax     = 32      // os / arch / agent version
	agentProbeMax   = 32      // probes per answer, results per report
	agentNumMax     = 1 << 62 // byte counters and the like
)

var reAgentToken = regexp.MustCompile(`^[0-9a-f]{64}$`)

// agentTokenHash is what relays.report_hash stores for token tok: the
// sha256 of the token, hex.
func agentTokenHash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// newAgentToken is a fresh report token (32 random bytes, 64 hex) and its
// hash (agentTokenHash).
func newAgentToken() (tok, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok = hex.EncodeToString(b)
	return tok, agentTokenHash(tok)
}

// agentReportURL is where a server's sy-agent reports to:
// Settings.SubscriptionBaseURL + /sub/agent/report. ok only for https, or
// plain http to a private / LAN IP literal: the token is never sent in clear
// over the internet. why (ok false) says, in Chinese, what to do.
func (s *Server) agentReportURL(st model.Settings) (u string, ok bool, why string) {
	const fallback = "，现在打开页面时用 SSH 获取"
	base := strings.TrimSpace(st.SubscriptionBaseURL)
	if base == "" {
		return "", false, "先在设置里填订阅的公网地址（https）才能用状态上报" + fallback
	}
	p, err := url.Parse(base)
	if err != nil || p.Host == "" || p.Hostname() == "" || p.User != nil || p.RawQuery != "" || p.Fragment != "" ||
		(p.Scheme != "https" && p.Scheme != "http") {
		return "", false, "设置里的订阅公网地址不是有效的 http(s) 地址，改好后才能用状态上报" + fallback
	}
	u = strings.TrimRight(base, "/") + agentReportPath
	if p.Scheme == "https" {
		return u, true, ""
	}
	if a, err := netip.ParseAddr(p.Hostname()); err == nil && pingPrivateAddr(a.String()) {
		return u, true, ""
	}
	return "", false, "设置里的订阅公网地址是 http，上报的令牌会明文经过公网；改成 https 才能用状态上报" + fallback
}

// waitAgentReport waits at most d for a report of server id received at or
// after since; true once there is one.
func (s *Server) waitAgentReport(ctx context.Context, id int64, since time.Time, d time.Duration) bool {
	return s.stat.waitAgent(ctx, id, since, d)
}

// waitAgent is waitAgentReport.
func (m *statusMon) waitAgent(ctx context.Context, id int64, since time.Time, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		m.mu.Lock()
		a, sig := m.agents[id], m.agentSig
		m.mu.Unlock()
		if a != nil && !a.at.Before(since) {
			return true
		}
		select {
		case <-sig:
		case <-t.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// recordAgent stores a report of server id received now and returns the
// interval to answer with; first: it had not reported within agentFresh
// (it takes over from the SSH session, if one runs).
func (m *statusMon) recordAgent(id int64, x relay.StatusSample, rxRate, txRate float64, ver string) (next time.Duration, first bool) {
	next = m.nextInterval()
	now := m.now()
	m.mu.Lock()
	first = !m.agentRecentLocked(id, now)
	m.agents[id] = &agentState{s: x, at: now, rxRate: rxRate, txRate: txRate, ver: ver, next: next}
	close(m.agentSig)
	m.agentSig = make(chan struct{})
	m.changed()
	m.mu.Unlock()
	if first {
		m.wake() // stop the SSH fallback at once
	}
	return next, first
}

// How sy-agent dials probes (cmd/sy-agent/report.go): up to agentProbeTries
// connects per target, each up to agentProbeTimeout, agentProbeGap apart,
// agentProbeParallel targets at once, all before its next report.
const (
	agentProbeTries    = 3
	agentProbeTimeout  = 2 * time.Second
	agentProbeGap      = 300 * time.Millisecond
	agentProbeParallel = 4
)

// agentProbeTime is the longest an agent spends dialling n probes (none of
// them answering) before it reports again.
func agentProbeTime(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	batches := (n + agentProbeParallel - 1) / agentProbeParallel
	return time.Duration(batches) * (agentProbeTries*agentProbeTimeout + (agentProbeTries-1)*agentProbeGap)
}

// probing notes that the answer to server id's last report carries n
// probes: its next report comes up to agentProbeTime(n) later (it stays
// 在线 meanwhile).
func (m *statusMon) probing(id int64, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.agents[id]; a != nil {
		a.extra = agentProbeTime(n)
	}
}

// agentReady: server id reported within agentFresh; next = the interval it
// was answered with (when its next report is due).
func (m *statusMon) agentReady(id int64) (ready bool, next time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.agentRecentLocked(id, m.now()) {
		return false, 0
	}
	return true, m.agents[id].next
}

// agentReportIn is the body of POST /sub/agent/report (protocol v1).
// Numbers are float64 so that any JSON number decodes; they are clamped.
type agentReportIn struct {
	V         int                `json:"v"`
	Agent     string             `json:"agent"`
	CPU       float64            `json:"cpu"`
	MemTotal  float64            `json:"memTotal"`
	MemAvail  float64            `json:"memAvail"`
	DiskTotal float64            `json:"diskTotal"`
	DiskUsed  float64            `json:"diskUsed"`
	RX        float64            `json:"rx"`
	TX        float64            `json:"tx"`
	RxRate    *float64           `json:"rxRate"` // absent on the first report
	TxRate    *float64           `json:"txRate"`
	Uptime    float64            `json:"uptime"`
	Load1     float64            `json:"load1"`
	Load5     float64            `json:"load5"`
	Load15    float64            `json:"load15"`
	OS        string             `json:"os"`
	Arch      string             `json:"arch"`
	Probes    []agentProbeResult `json:"probes"`
}

// agentReportOut is the 200 answer.
type agentReportOut struct {
	Next  int          `json:"next"`            // seconds until the next report
	Probe []agentProbe `json:"probe,omitempty"` // dial these now, report at once
}

// agentProbe is one TCP target the agent dials (经中转测延迟).
type agentProbe struct {
	ID   int64  `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

// agentProbeResult is the agent's result of one probe: ms = median connect
// time of the answered attempts (a refusal counts as answered), err one of
// timeout|refused|reset|unreachable|resolve|other ("" = none).
type agentProbeResult struct {
	ID   int64   `json:"id"`
	MS   float64 `json:"ms"`
	Sent int     `json:"sent"`
	Lost int     `json:"lost"`
	Err  string  `json:"err"`
}

// agentStr keeps [A-Za-z0-9._-] of v, at most agentStrMax of them.
func agentStr(v string) string {
	var b strings.Builder
	for _, c := range v {
		if b.Len() >= agentStrMax {
			break
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// agentNum clamps a counter to 0..agentNumMax.
func agentNum(v float64) int64 {
	if v != v || v <= 0 {
		return 0
	}
	if v >= agentNumMax {
		return agentNumMax
	}
	return int64(v)
}

// agentFloat clamps v to 0..hi.
func agentFloat(v, hi float64) float64 {
	if v != v || v <= 0 {
		return 0
	}
	return min(v, hi)
}

// agentArch maps uname -m to the names StatusScript reports.
var agentArch = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}

// sample is in as a status sample, sanitised, with the agent's rates.
func (in agentReportIn) sample() (x relay.StatusSample, rxRate, txRate float64) {
	x = relay.StatusSample{
		CPU:       math.Round(agentFloat(in.CPU, 100)*10) / 10,
		MemTotal:  agentNum(in.MemTotal),
		MemAvail:  agentNum(in.MemAvail),
		DiskTotal: agentNum(in.DiskTotal),
		DiskUsed:  agentNum(in.DiskUsed),
		RX:        agentNum(in.RX),
		TX:        agentNum(in.TX),
		Uptime:    agentNum(in.Uptime),
		Load1:     agentFloat(in.Load1, 1e6),
		Load5:     agentFloat(in.Load5, 1e6),
		Load15:    agentFloat(in.Load15, 1e6),
		OS:        agentStr(in.OS),
		Arch:      agentStr(in.Arch),
	}
	x.MemAvail = min(x.MemAvail, x.MemTotal)
	x.DiskUsed = min(x.DiskUsed, x.DiskTotal)
	if a, ok := agentArch[x.Arch]; ok {
		x.Arch = a
	}
	if in.RxRate != nil {
		rxRate = agentFloat(*in.RxRate, agentNumMax)
	}
	if in.TxRate != nil {
		txRate = agentFloat(*in.TxRate, agentNumMax)
	}
	return x, rxRate, txRate
}

// agentErrCodes are the probe error codes an agent sends.
var agentErrCodes = map[string]bool{"timeout": true, "refused": true, "reset": true, "unreachable": true, "resolve": true, "other": true}

// probeResults is the sanitised probe results of in (at most agentProbeMax).
func (in agentReportIn) probeResults() []agentProbeResult {
	var out []agentProbeResult
	for _, p := range in.Probes {
		if len(out) >= agentProbeMax {
			break
		}
		if p.ID <= 0 {
			continue
		}
		p.Sent = min(max(p.Sent, 0), 10)
		p.Lost = min(max(p.Lost, 0), p.Sent)
		p.MS = agentFloat(p.MS, 60_000)
		if p.Err != "" && !agentErrCodes[p.Err] {
			p.Err = "other"
		}
		out = append(out, p)
	}
	return out
}

// bearerToken is the token of an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	scheme, tok, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok = strings.TrimSpace(tok)
	return tok, tok != ""
}

// handleAgentReport is POST /sub/agent/report. 401 for a missing or
// unknown token (counted like a bad /sub/ token, the same answer whatever
// was wrong), 413 for a body over 8 KiB, 400 for a body that is not a v1
// report, 429 while the client IP is limited. A disabled server is
// answered 200 with a long interval and nothing is recorded (its agent
// comes back soon after the server is enabled again; 401 would make it
// wait minutes). A server's own reports do not count towards subRateMax,
// and a valid token is admitted however many other IPs the limiter tracks
// and however many bad tokens came from its IP: neither a flood of
// subscription requests nor someone's bad tokens (behind a reverse proxy
// every server may share one IP) may lock the servers out. Nothing logged carries the token.
func (s *Server) handleAgentReport(w http.ResponseWriter, r *http.Request) {
	ip := s.subClientIP(r)
	now := s.now()
	throttled := func() {
		if s.subLim.logThrottled(ip, now) {
			s.log.Warn("agent report: too many requests, refusing for up to a minute", "ip", ip)
		}
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	}
	unauthorized := func() {
		// an unknown token is held to every limit (tracked IPs too)
		if !s.subLim.check(ip, now) {
			throttled()
			return
		}
		s.subLim.failed(ip, now)
		if s.subLim.logThrottled(ip, now) {
			s.log.Warn("agent report: missing or unknown token", "ip", ip, "ua", trimUA(r.UserAgent()))
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
	tok, ok := bearerToken(r)
	if !ok || !reAgentToken.MatchString(tok) {
		unauthorized()
		return
	}
	hash := agentTokenHash(tok)
	// An IP sending bad tokens is refused, except for a token the panel
	// knows (from memory, no lookup): behind a reverse proxy that is not
	// trusted every server shares the proxy's IP, and anyone's bad tokens
	// must not lock the servers' reports out. Guessing a 256-bit token is
	// hopeless anyway; the limit only spares the database.
	if s.subLim.failing(ip, now) && !s.stat.knownToken(hash) {
		throttled()
		return
	}
	rl, err := s.st.RelayByReportHash(r.Context(), hash)
	if errors.Is(err, store.ErrNotFound) {
		// a deploy that just restarted the agent with a new token (not
		// stored until the step ends)
		if id, ok := s.stat.pendingID(hash); ok {
			rl, err = s.st.GetRelay(r.Context(), id)
		}
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		unauthorized()
		return
	case err != nil:
		s.log.Warn("agent report: lookup", "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	case !rl.Enabled:
		writeJSON(w, http.StatusOK, agentReportOut{Next: int(agentNextDisabled / time.Second)})
		return
	}
	if r.ContentLength > agentReportMax {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, agentReportMax))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var in agentReportIn
	if err := json.Unmarshal(body, &in); err != nil || in.V < 1 {
		http.Error(w, "not a status report", http.StatusBadRequest)
		return
	}
	x, rx, tx := in.sample()
	ver := agentStr(in.Agent)
	next, first := s.stat.recordAgent(rl.ID, x, rx, tx, ver)
	if first {
		s.log.Info("agent report: server reporting", "server", rl.ID, "agent", ver, "ip", ip)
	}
	if res := in.probeResults(); len(res) > 0 {
		s.ping.agentResults(rl.ID, res)
	}
	probes := s.ping.takeProbes(rl.ID, agentProbeMax)
	if len(probes) > 0 {
		s.stat.probing(rl.ID, len(probes))
	}
	writeJSON(w, http.StatusOK, agentReportOut{Next: max(1, int(next/time.Second)), Probe: probes})
}
