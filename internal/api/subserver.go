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
	"switchyard/internal/rulelists"
	"switchyard/internal/subscribe"
)

const (
	defaultSubPort = 8881
	subRateWindow  = time.Minute
	// requests per IP per window. One client fetches up to ~20 rule lists at
	// once and sing-box refuses to start when one fails; a household (or a
	// carrier NAT) shares the address. Guessing tokens is stopped by subFailMax.
	subRateMax       = 240
	subFailMax       = 10 // unknown-token requests per IP per window
	rulesetTTL       = 24 * time.Hour
	maxRulesetSource = 32 << 20
)

var (
	reSubToken  = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	reRuleFile  = regexp.MustCompile(`^((geosite|geoip|user|rule)-[a-z0-9][a-z0-9!@_.-]{0,63})\.(clash|clash-domain|shadowrocket|quanx|quanx-host|quanx-ip|json|srs)$`)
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
	if strings.HasPrefix(name, subscribe.QuanXListPrefix) {
		body, ok := subscribe.QuanXList(p, name)
		if !ok || format != subscribe.TargetQuanX {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	if !profileRuleSetNames(p.Rules)[name] {
		http.NotFound(w, r)
		return
	}
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	if format == "json" || format == "srs" {
		// sing-box files: the built-in categories and bundled lists
		if s.lists == nil || !s.lists.Has(name) {
			http.NotFound(w, r)
			return
		}
		if format == "srs" {
			b, err := s.binaryRuleList(r.Context(), name)
			if err != nil {
				s.log.Info("subscription: rule set", "name", name, "err", err)
				http.Error(w, "rule set unavailable", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(b)
			return
		}
		b, err := os.ReadFile(s.lists.Path(name))
		if err != nil {
			http.Error(w, "rule set unavailable", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(b)
		return
	}
	src, err := s.rulesetSource(r.Context(), st, name)
	if err != nil {
		s.log.Info("subscription: rule set", "name", name, "err", err)
		http.Error(w, "rule set unavailable", http.StatusBadGateway)
		return
	}
	ref := p.UserRuleSets[strings.TrimPrefix(name, "user-")]
	body, _, err := subscribe.RuleSetList(src, format, ref.NoResolve || p.GeoIPNoResolve)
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
// "geoip-<n>", "user-<n>") the rules reference, the names the renderers put in the
// rule-set URLs. External provider sets are not served here.
func profileRuleSetNames(rules []subscribe.Rule) map[string]bool {
	out := map[string]bool{}
	var walk func(m model.RuleMatch)
	walk = func(m model.RuleMatch) {
		for _, g := range m.Geosite {
			out["geosite-"+g] = true
		}
		for _, g := range m.GeoIP {
			out["geoip-"+g] = true
		}
		for _, n := range m.RuleSet {
			if !strings.HasPrefix(n, subscribe.ExtSetPrefix) {
				out["user-"+n] = true
				if c, ok := model.CatalogByName(n); ok && len(c.IPCIDR) > 0 {
					out["user-"+n+model.CatalogIPSuffix] = true
				}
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

// rulesetCache is the cache file of a downloaded rule set. It depends on the
// URL, so changing a set's address takes effect at once.
func (s *Server) rulesetCache(st model.Settings, name string) string {
	u, format := rulesetURL(st, name)
	sum := sha256.Sum256([]byte(format + " " + u))
	return filepath.Join(s.rulesetDir(), name+"."+hex.EncodeToString(sum[:4])+".json")
}

// rulesetURL is where a geosite / geoip / remote user set is downloaded from.
func rulesetURL(st model.Settings, name string) (u, format string) {
	if l, ok := model.ListSources[name]; ok {
		return l.URL, l.Format
	}
	if n, ok := strings.CutPrefix(name, "geosite-"); ok {
		return strings.ReplaceAll(st.GeositeURL, "{name}", n), "binary"
	}
	if n, ok := strings.CutPrefix(name, "geoip-"); ok {
		return strings.ReplaceAll(st.GeoIPURL, "{name}", n), "binary"
	}
	if n, ok := strings.CutPrefix(name, "user-"); ok {
		if rs, ok := st.RuleSetByName(n); ok && rs.Kind == model.RuleSetRemote {
			if rs.Format != "" {
				return rs.URL, rs.Format
			}
			if strings.HasSuffix(strings.ToLower(rs.URL), ".json") {
				return rs.URL, "source"
			}
			return rs.URL, "binary"
		}
	}
	return "", ""
}

// rulesetSource returns the rule-set source of name ("geosite-<n>",
// "geoip-<n>" (v0.11, 模拟请求) or "user-<n>"). Built-in categories, bundled
// lists and inline sets come from this machine; anything else is downloaded
// / decompiled at most once per rulesetTTL (a stale copy is served when a
// refresh fails).
func (s *Server) rulesetSource(ctx context.Context, st model.Settings, name string) (subscribe.RuleSetSource, error) {
	if s.lists != nil && s.lists.Has(name) {
		return s.localRulesetSource(name)
	}
	if n, ok := strings.CutPrefix(name, "user-"); ok {
		rs, ok := st.RuleSetByName(n)
		if !ok {
			return subscribe.RuleSetSource{}, errors.New("规则集不存在")
		}
		if rs.Kind == model.RuleSetInline {
			src := subscribe.RuleSetSource{Version: 3}
			for _, m := range rs.Rules {
				b, _ := json.Marshal(compiler.MatchJSON(m))
				var hr subscribe.HeadlessRule
				_ = json.Unmarshal(b, &hr)
				src.Rules = append(src.Rules, hr)
			}
			return src, nil
		}
	}
	dir := s.rulesetDir()
	cache := s.rulesetCache(st, name)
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
	b, err := s.fetchRulesetSource(ctx, st, name, dir)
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

var binaryListMu sync.Mutex

// binaryRuleList is a list file in sing-box's binary format. The big China
// list costs a phone 70 MB to read as JSON and 6 MB as .srs. It is converted
// once for every version of the list.
func (s *Server) binaryRuleList(ctx context.Context, name string) ([]byte, error) {
	src := s.lists.Path(name)
	binaryListMu.Lock()
	defer binaryListMu.Unlock()
	fi, err := os.Stat(src)
	if err != nil {
		return nil, err
	}
	out := strings.TrimSuffix(src, ".json") + ".srs"
	if o, err := os.Stat(out); err == nil && o.ModTime().Equal(fi.ModTime()) {
		return os.ReadFile(out)
	}
	if s.sbBin == "" {
		return nil, errors.New("本机没有 sing-box，无法转换规则集")
	}
	tmp := out + ".tmp"
	defer os.Remove(tmp)
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if o, err := exec.CommandContext(cctx, s.sbBin, "rule-set", "compile", "--output", tmp, src).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("转换规则集失败：%s", strings.TrimSpace(string(o)))
	}
	// the time of the list it was made from: a list replaced meanwhile is converted again
	if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

func (s *Server) fetchRulesetSource(ctx context.Context, st model.Settings, name, dir string) ([]byte, error) {
	u, format := rulesetURL(st, name)
	if u == "" {
		return nil, errors.New("未知的规则集")
	}
	cl := downloadClient(nil)
	cl.Timeout = 60 * time.Second
	data, err := downloadMirrored(ctx, cl, u, mirrorURL(st, u), maxRulesetSource)
	if err != nil {
		return nil, err
	}
	switch format {
	case "source":
		return data, nil
	case "dnsmasq":
		return rulelists.FromDnsmasq(data)
	}
	return s.decompileRuleset(ctx, data, dir)
}

// decompileRuleset converts a .srs rule set to a sing-box source. dir is for
// temporary files.
func (s *Server) decompileRuleset(ctx context.Context, data []byte, dir string) ([]byte, error) {
	if s.sbBin == "" {
		return nil, errors.New("本机没有 sing-box，无法转换 .srs 规则集")
	}
	f, err := os.CreateTemp(dir, "tmp-*.srs")
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	in := f.Name()
	out := in + ".json"
	defer os.Remove(in)
	defer os.Remove(out)
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if o, err := exec.CommandContext(cctx, s.sbBin, "rule-set", "decompile", "-o", out, in).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("转换规则集失败：%s", strings.TrimSpace(string(o)))
	}
	return os.ReadFile(out)
}

// mirrorURL is u through 下载加速 (Settings.GithubMirror), for GitHub
// addresses only.
func mirrorURL(st model.Settings, u string) string {
	if st.GithubMirror != "" && (strings.HasPrefix(u, "https://github.com/") || strings.HasPrefix(u, "https://raw.githubusercontent.com/")) {
		return st.GithubMirror + u
	}
	return u
}

// mirrorAfter: 下载加速 is tried as well when the address itself is this slow.
const mirrorAfter = 4 * time.Second

// downloadMirrored downloads u, and through m (下载加速, the same as u =
// none) when that fails or is slow. The first complete answer wins.
func downloadMirrored(ctx context.Context, cl *http.Client, u, m string, limit int64) ([]byte, error) {
	if m == u {
		return downloadRuleset(ctx, cl, u, limit)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 2)
	get := func(u string) {
		b, err := downloadRuleset(ctx, cl, u, limit)
		ch <- result{b, err}
	}
	go get(u)
	running, mirrored := 1, false
	mirror := func() {
		if !mirrored {
			mirrored = true
			running++
			go get(m)
		}
	}
	t := time.NewTimer(mirrorAfter)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			mirror()
		case r := <-ch:
			running--
			if r.err == nil {
				return r.b, nil
			}
			if ctx.Err() == nil {
				mirror()
			}
			if running == 0 {
				return nil, r.err
			}
		}
	}
}

// downloadClient goes through proxy (nil = direct; never the environment's).
func downloadClient(proxy *url.URL) *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
}

// downloadStall ends a download that gets no data for this long (tests
// shorten it).
var downloadStall = 30 * time.Second

// stallReader puts the stall timer back whenever data arrives.
type stallReader struct {
	io.Reader
	t *time.Timer
	d time.Duration
}

func (r stallReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.t.Reset(r.d)
	}
	return n, err
}

func downloadRuleset(ctx context.Context, cl *http.Client, u string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	d := downloadStall
	stall := time.AfterFunc(d, func() { cancel(fmt.Errorf("连续 %.0f 秒没有收到数据", d.Seconds())) })
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		if c := context.Cause(ctx); c != nil {
			err = c
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载规则集失败：%s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(stallReader{resp.Body, stall, d}, limit+1))
	if c := context.Cause(ctx); err != nil && c != nil {
		err = c
	}
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("规则集超过 %d MB", limit>>20)
	}
	return b, err
}
