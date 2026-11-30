package api

// The subscription port (-sub-listen, plan §5.6): only /sub/ routes, no
// session cookie, no CSRF, no UI. Safe to expose: a token is 32 random
// bytes, looked up by hash; failures are rate limited per IP.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

const (
	defaultSubPort   = 8881
	subRateWindow    = time.Minute
	subRateMax       = 60 // requests per IP per window
	subFailMax       = 10 // unknown-token requests per IP per window
	rulesetTTL       = 24 * time.Hour
	maxRulesetSource = 32 << 20
)

var (
	reSubToken  = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	reRuleFile  = regexp.MustCompile(`^((geosite|user)-[a-z0-9][a-z0-9!@_.-]{0,63})\.(clash|shadowrocket|quanx)$`)
	extByTarget = map[string]string{subscribe.TargetClash: "yaml", subscribe.TargetShadowrocket: "conf", subscribe.TargetQuanX: "conf",
		subscribe.TargetSingBox: "json", subscribe.TargetLinks: "txt"}
)

// subLimMaxIPs: above this many tracked IPs the limiter sweeps expired
// entries early (at most once a second); subLimHardCap: a new IP is refused
// while this many IPs still have live entries (fail closed, never evict a
// live, possibly throttled, entry).
const (
	subLimMaxIPs  = 10000
	subLimHardCap = 50000
)

type subLimiter struct {
	mu        sync.Mutex
	hits      map[string][]time.Time
	fail      map[string][]time.Time
	lastSweep time.Time
}

func pruneWindow(ts []time.Time, now time.Time) []time.Time {
	out := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < subRateWindow {
			out = append(out, t)
		}
	}
	return out
}

func (l *subLimiter) init() {
	if l.hits == nil {
		l.hits = map[string][]time.Time{}
	}
	if l.fail == nil {
		l.fail = map[string][]time.Time{}
	}
}

// sweep drops every entry whose timestamps are all outside the window.
func (l *subLimiter) sweep(now time.Time) {
	l.lastSweep = now
	for _, m := range []map[string][]time.Time{l.hits, l.fail} {
		for k, ts := range m {
			if ts = pruneWindow(ts, now); len(ts) == 0 {
				delete(m, k)
			} else {
				m[k] = ts
			}
		}
	}
}

func (l *subLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	since := now.Sub(l.lastSweep)
	if since >= subRateWindow || since < 0 ||
		((len(l.hits) > subLimMaxIPs || len(l.fail) > subLimMaxIPs) && since >= time.Second) {
		l.sweep(now)
	}
	if _, known := l.hits[ip]; !known && len(l.hits) >= subLimHardCap {
		return false
	}
	h := pruneWindow(l.hits[ip], now)
	if len(h) <= subRateMax { // over the limit already: no need to grow
		h = append(h, now)
	}
	l.hits[ip] = h
	f := pruneWindow(l.fail[ip], now)
	if len(f) == 0 {
		delete(l.fail, ip)
	} else {
		l.fail[ip] = f
	}
	return len(h) <= subRateMax && len(f) < subFailMax
}

func (l *subLimiter) failed(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.init()
	if f := l.fail[ip]; len(f) < subFailMax { // enough to block; keep it bounded
		l.fail[ip] = append(f, now)
	}
}

// SubHandler is the handler of the subscription port.
func (s *Server) SubHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sub/{token}", s.handleSub)
	mux.HandleFunc("GET /sub/{token}/{target}", s.handleSub)
	mux.HandleFunc("GET /sub/{token}/rules/{file}", s.handleSubRules)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

// subLookup resolves the token of r (404 written on failure) and returns
// the subscriber, the token and the client IP.
func (s *Server) subLookup(w http.ResponseWriter, r *http.Request) (model.Subscriber, string, string, bool) {
	ip := s.subClientIP(r)
	now := s.now()
	if !s.subLim.allow(ip, now) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return model.Subscriber{}, "", "", false
	}
	tok := r.PathValue("token")
	if !reSubToken.MatchString(tok) {
		s.subLim.failed(ip, now)
		http.NotFound(w, r)
		return model.Subscriber{}, "", "", false
	}
	x, err := s.st.GetSubscriberByTokenHash(r.Context(), tokenHash(tok))
	if err != nil || !x.Enabled || (x.ExpiresAt != nil && !now.Before(*x.ExpiresAt)) {
		s.subLim.failed(ip, now)
		if err == nil {
			_ = s.st.RecordFetch(context.WithoutCancel(r.Context()), model.FetchLog{SubscriberID: x.ID, At: now.UTC(), IP: ip, UA: trimUA(r.UserAgent()), Target: "-", Status: 404})
		}
		http.NotFound(w, r)
		return model.Subscriber{}, "", "", false
	}
	return x, tok, ip, true
}

func trimUA(ua string) string {
	if len(ua) > 200 {
		ua = ua[:200]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, ua)
}

func (s *Server) handleSub(w http.ResponseWriter, r *http.Request) {
	x, tok, ip, ok := s.subLookup(w, r)
	if !ok {
		return
	}
	target := r.PathValue("target")
	if target == "" {
		target = subscribe.DetectTarget(r.UserAgent())
		if target == "" {
			target = subscribe.TargetLinks
		}
	}
	if _, ok := extByTarget[target]; !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	base := s.subBase(st, nil)
	if st.SubscriptionBaseURL == "" {
		// follow the address the client used (LAN IP, DDNS name …)
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	p, err := s.buildProfile(ctx, x, base, tok)
	if err != nil {
		s.log.Warn("subscription: build", "subscriber", x.ID, "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	body, ct, _, err := subscribe.Render(p, target)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	go func() {
		_ = s.st.RecordFetch(context.Background(), model.FetchLog{SubscriberID: x.ID, At: s.now().UTC(), IP: ip, UA: trimUA(r.UserAgent()), Target: target, Status: 200})
	}()
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("profile-update-interval", "12")
	h.Set("subscription-userinfo", s.subscriptionUserinfo(ctx, x))
	fn := x.Name + "." + extByTarget[target]
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(fn))
	h.Set("profile-title", "base64:"+b64(x.Name))
	_, _ = w.Write(body)
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func (s *Server) handleSubRules(w http.ResponseWriter, r *http.Request) {
	x, tok, _, ok := s.subLookup(w, r)
	if !ok {
		return
	}
	m := reRuleFile.FindStringSubmatch(r.PathValue("file"))
	if m == nil {
		http.NotFound(w, r)
		return
	}
	name, format := m[1], m[3]
	// only the rule sets this subscriber's own rules reference
	p, err := s.buildProfile(r.Context(), x, "", tok)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	if !profileRuleSetNames(p.Rules)[name] {
		http.NotFound(w, r)
		return
	}
	src, err := s.rulesetSource(r.Context(), name)
	if err != nil {
		s.log.Info("subscription: rule set", "name", name, "err", err)
		http.Error(w, "rule set unavailable", http.StatusBadGateway)
		return
	}
	body, _, err := subscribe.RuleSetList(src, format)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(body)
}

// ---------------------------------------------------------------------------
// rule-set cache: geosite / user rule sets as sing-box sources
// ---------------------------------------------------------------------------

func (s *Server) rulesetDir() string {
	if s.dataDir == "" {
		return filepath.Join(os.TempDir(), "switchyard-subscribe-rulesets")
	}
	return filepath.Join(s.dataDir, "subscribe", "rulesets")
}

// profileRuleSetNames is the set of rule-set files ("geosite-<n>",
// "user-<n>") the rules reference, the names the renderers put in the
// rule-set URLs. External provider sets are not served here.
func profileRuleSetNames(rules []subscribe.Rule) map[string]bool {
	out := map[string]bool{}
	var walk func(m model.RuleMatch)
	walk = func(m model.RuleMatch) {
		for _, g := range m.Geosite {
			out["geosite-"+g] = true
		}
		for _, n := range m.RuleSet {
			if !strings.HasPrefix(n, subscribe.ExtSetPrefix) {
				out["user-"+n] = true
			}
		}
		if m.Logical != nil {
			for _, c := range m.Logical.Rules {
				walk(c)
			}
		}
	}
	for _, r := range rules {
		walk(r.Match)
	}
	return out
}

// rulesetLocks serialises refreshes per cache file (key: cache path) so a
// slow download of one name never blocks the others; rulesetFailed
// remembers a failed refresh for rulesetRetry.
var (
	rulesetLocks  sync.Map // string → *sync.Mutex
	rulesetFailed sync.Map // string → time.Time
)

const rulesetRetry = time.Minute

func readFreshRuleset(cache string) ([]byte, bool) {
	fi, err := os.Stat(cache)
	if err != nil || time.Since(fi.ModTime()) >= rulesetTTL {
		return nil, false
	}
	b, err := os.ReadFile(cache)
	return b, err == nil
}

// rulesetSource returns the rule-set source of name ("geosite-<n>",
// "geoip-<n>" (v0.11, 模拟请求) or "user-<n>"), downloading / decompiling at most once per rulesetTTL; a
// stale copy is served when a refresh fails.
func (s *Server) rulesetSource(ctx context.Context, name string) (subscribe.RuleSetSource, error) {
	dir := s.rulesetDir()
	cache := filepath.Join(dir, name+".json")
	// fresh copy: no lock (writes are tmp + rename)
	if b, ok := readFreshRuleset(cache); ok {
		return subscribe.ParseRuleSetSource(b)
	}
	mv, _ := rulesetLocks.LoadOrStore(cache, &sync.Mutex{})
	mu := mv.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	// refreshed while we waited
	if b, ok := readFreshRuleset(cache); ok {
		return subscribe.ParseRuleSetSource(b)
	}
	stale := func(err error) (subscribe.RuleSetSource, error) {
		if old, rerr := os.ReadFile(cache); rerr == nil {
			return subscribe.ParseRuleSetSource(old)
		}
		return subscribe.RuleSetSource{}, err
	}
	if t, ok := rulesetFailed.Load(cache); ok && time.Since(t.(time.Time)) < rulesetRetry {
		return stale(errors.New("规则集刚刚下载失败，稍后再试"))
	}
	_ = os.MkdirAll(dir, 0o700)
	b, err := s.fetchRulesetSource(ctx, name, dir)
	if err != nil {
		if ctx.Err() == nil { // a client hanging up is not a failure of the set
			rulesetFailed.Store(cache, time.Now())
		}
		return stale(err)
	}
	rulesetFailed.Delete(cache)
	tmp := cache + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, cache)
	}
	return subscribe.ParseRuleSetSource(b)
}

func (s *Server) fetchRulesetSource(ctx context.Context, name, dir string) ([]byte, error) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	var u, format string
	switch {
	case strings.HasPrefix(name, "geosite-"):
		u, format = strings.ReplaceAll(st.GeositeURL, "{name}", strings.TrimPrefix(name, "geosite-")), "binary"
	case strings.HasPrefix(name, "geoip-"):
		u, format = strings.ReplaceAll(st.GeoIPURL, "{name}", strings.TrimPrefix(name, "geoip-")), "binary"
	case strings.HasPrefix(name, "user-"):
		rs, ok := st.RuleSetByName(strings.TrimPrefix(name, "user-"))
		if !ok {
			return nil, errors.New("规则集不存在")
		}
		if rs.Kind == model.RuleSetInline {
			src := subscribe.RuleSetSource{Version: 3}
			for _, m := range rs.Rules {
				b, _ := json.Marshal(compiler.MatchJSON(m))
				var hr subscribe.HeadlessRule
				_ = json.Unmarshal(b, &hr)
				src.Rules = append(src.Rules, hr)
			}
			return json.Marshal(src)
		}
		u, format = rs.URL, rs.Format
		if format == "" {
			format = "binary"
			if strings.HasSuffix(strings.ToLower(u), ".json") {
				format = "source"
			}
		}
	default:
		return nil, errors.New("未知的规则集")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	cl := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载规则集失败：%s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRulesetSource))
	if err != nil {
		return nil, err
	}
	if format == "source" {
		return data, nil
	}
	if s.sbBin == "" {
		return nil, errors.New("本机没有 sing-box，无法转换 .srs 规则集")
	}
	sum := sha256.Sum256([]byte(name))
	in := filepath.Join(dir, "tmp-"+hex.EncodeToString(sum[:6])+".srs")
	out := in + ".json"
	defer os.Remove(in)
	defer os.Remove(out)
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if o, err := exec.CommandContext(cctx, s.sbBin, "rule-set", "decompile", "-o", out, in).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("转换规则集失败：%s", strings.TrimSpace(string(o)))
	}
	return os.ReadFile(out)
}
