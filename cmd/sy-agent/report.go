package main

// Report mode (v0.33): the agent pushes the server's status to the panel
// (POST <url> with a bearer token) and dials the TCP targets the panel asks
// for (latency of an exit measured from its relay). See docs/API.md.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	reportProto     = 1
	reportTimeout   = 10 * time.Second
	maxReportBody   = 8 << 10
	maxRespBody     = 64 << 10
	defaultNext     = 30 * time.Second
	minNext         = 1 * time.Second
	maxNext         = 300 * time.Second
	authBackoff     = 5 * time.Minute
	maxProbeTargets = 32
	probeParallel   = 4
	probeTries      = 3
	probeTimeout    = 2 * time.Second
	probeGap        = 300 * time.Millisecond
	// probe results not delivered within this are dropped (the panel
	// waits less than this for them)
	probeKeep = 60 * time.Second
)

// failBackoff is the wait after the n-th consecutive failure (non-200 or
// network error), the last value repeating.
var failBackoff = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 60 * time.Second}

// reportConfig is /etc/switchyard-relay/report.json.
type reportConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func readReportConfig(p string) (reportConfig, error) {
	var c reportConfig
	b, err := os.ReadFile(p)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return c, fmt.Errorf("%s: bad url", p)
	}
	if len(c.Token) != 64 || strings.Trim(c.Token, "0123456789abcdef") != "" {
		return c, fmt.Errorf("%s: bad token", p)
	}
	return c, nil
}

// probeTarget is one TCP target the panel asks to dial.
type probeTarget struct {
	ID   int64  `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

// probeResult is the outcome of one target: ms = median connect time of
// the answered attempts (a refused connect counts as answered).
type probeResult struct {
	ID   int64  `json:"id"`
	Ms   int    `json:"ms"`
	Sent int    `json:"sent"`
	Lost int    `json:"lost"`
	Err  string `json:"err"`
}

// reportBody is the POST body.
type reportBody struct {
	V     int    `json:"v"`
	Agent string `json:"agent"`
	statusBody
	Probes []probeResult `json:"probes,omitempty"`
}

// reportResp is the panel's answer.
type reportResp struct {
	Next  *float64      `json:"next"`
	Probe []probeTarget `json:"probe"`
}

// reporter runs the report loop.
type reporter struct {
	cfg    reportConfig
	client *http.Client
	status *statusReader
	now    func() time.Time
	// wait sleeps d (false when ctx ended first).
	wait func(ctx context.Context, d time.Duration) bool
	dial func(ctx context.Context, addr string) (net.Conn, error)
	log  func(format string, args ...any)

	prev    *rawSample
	pending []probeResult
	pendAt  time.Time
	state   string // last logged state
	fails   int
}

func newReporter(cfg reportConfig, proc string) *reporter {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // never through a proxy of the environment
	tr.MaxIdleConnsPerHost = 2
	tr.IdleConnTimeout = 10 * time.Minute // 30 s idle cadence: keep the connection
	d := &net.Dialer{Timeout: probeTimeout}
	cl := &http.Client{Timeout: reportTimeout, Transport: tr,
		// a redirect is an error (the token goes nowhere else)
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &reporter{
		cfg:    cfg,
		client: cl,
		status: newStatusReader(proc),
		now:    time.Now,
		wait:   sleepCtx,
		dial:   func(ctx context.Context, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp", addr) },
		log: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// setState logs one line when the state changes (not per failure).
func (r *reporter) setState(state, msg string) {
	if state == r.state {
		return
	}
	r.state = state
	r.log("report: %s", msg)
}

// run reports until ctx ends.
func (r *reporter) run(ctx context.Context) {
	host := r.cfg.URL
	if u, err := url.Parse(r.cfg.URL); err == nil {
		host = u.Scheme + "://" + u.Host
	}
	r.log("sy-agent %s: reporting status to %s", version, host)
	// a baseline sample, so the first report already has CPU % and rates
	base := r.status.read(r.now())
	r.prev = &base
	if !r.wait(ctx, time.Second) {
		return
	}
	for ctx.Err() == nil {
		d, targets := r.once(ctx)
		if len(targets) > 0 {
			res := r.probe(ctx, targets)
			r.addPending(res)
			continue // deliver the results right away
		}
		if !r.wait(ctx, d) {
			return
		}
	}
}

func (r *reporter) addPending(res []probeResult) {
	if len(res) == 0 {
		return
	}
	r.pending = append(r.pending, res...)
	if len(r.pending) > maxProbeTargets {
		r.pending = r.pending[len(r.pending)-maxProbeTargets:]
	}
	r.pendAt = r.now()
}

// once sends one report; it returns the wait before the next one and the
// targets to probe now.
func (r *reporter) once(ctx context.Context) (time.Duration, []probeTarget) {
	cur := r.status.read(r.now())
	st := buildStatus(r.prev, cur)
	r.prev = &cur
	if len(r.pending) > 0 && r.now().Sub(r.pendAt) > probeKeep {
		r.pending = nil
	}
	body := reportBody{V: reportProto, Agent: sanitize(version), statusBody: st, Probes: r.pending}
	data, err := json.Marshal(body)
	for err == nil && len(data) > maxReportBody && len(body.Probes) > 0 {
		body.Probes = body.Probes[:len(body.Probes)/2]
		data, err = json.Marshal(body)
	}
	if err != nil {
		return r.failed("other", "encode: "+err.Error())
	}
	rctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, r.cfg.URL, bytes.NewReader(data))
	if err != nil {
		return r.failed("other", err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "sy-agent/"+sanitize(version))
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil
		}
		return r.failed("network", "cannot reach the panel: "+scrub(err.Error(), r.cfg.Token))
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		r.fails = 0
		r.setState("auth", fmt.Sprintf("the panel refused the token (%s); retrying every %s — redeploy the server to fix it",
			resp.Status, authBackoff))
		return authBackoff, nil
	case resp.StatusCode != http.StatusOK:
		return r.failed("http "+strconv.Itoa(resp.StatusCode), "the panel answered "+resp.Status)
	case rerr != nil:
		return r.failed("network", "reading the answer: "+rerr.Error())
	}
	r.pending = nil // delivered
	r.fails = 0
	r.setState("ok", "ok, the panel receives the status")
	var ans reportResp
	if err := json.Unmarshal(raw, &ans); err != nil {
		return defaultNext, nil
	}
	next := defaultNext
	if ans.Next != nil && !math.IsNaN(*ans.Next) {
		next = time.Duration(min(max(*ans.Next, minNext.Seconds()), maxNext.Seconds()) * float64(time.Second))
	}
	return next, validTargets(ans.Probe)
}

func (r *reporter) failed(state, msg string) (time.Duration, []probeTarget) {
	d := failBackoff[min(r.fails, len(failBackoff)-1)]
	r.fails++
	r.setState(state, msg+"; retrying (up to every "+failBackoff[len(failBackoff)-1].String()+")")
	return d, nil
}

// scrub removes the token from an error text (it never belongs in a log).
func scrub(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "<token>")
}

func validTargets(ts []probeTarget) []probeTarget {
	var out []probeTarget
	for _, t := range ts {
		if len(out) >= maxProbeTargets {
			break
		}
		if t.Port < 1 || t.Port > 65535 || t.Host == "" || len(t.Host) > 253 || strings.ContainsAny(t.Host, " /\\@?#") {
			continue
		}
		out = append(out, t)
	}
	return out
}

// probe dials the targets (at most probeParallel at once).
func (r *reporter) probe(ctx context.Context, ts []probeTarget) []probeResult {
	out := make([]probeResult, len(ts))
	sem := make(chan struct{}, probeParallel)
	var wg sync.WaitGroup
	for i, t := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				out[i] = probeResult{ID: t.ID, Err: "other"}
				return
			}
			defer func() { <-sem }()
			out[i] = r.probeOne(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

// probeOne makes up to probeTries TCP connects (never sending anything).
func (r *reporter) probeOne(ctx context.Context, t probeTarget) probeResult {
	res := probeResult{ID: t.ID}
	addr := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	var ms []float64
	ok, refused := false, false
	lastErr := ""
	for i := range probeTries {
		if i > 0 && !r.wait(ctx, probeGap) {
			break
		}
		res.Sent++
		dctx, cancel := context.WithTimeout(ctx, probeTimeout)
		start := time.Now()
		c, err := r.dial(dctx, addr)
		el := time.Since(start)
		cancel()
		if err == nil {
			c.Close()
			ok = true
			ms = append(ms, float64(el)/float64(time.Millisecond))
			continue
		}
		code := dialErrCode(err)
		if code == "refused" {
			refused = true
			ms = append(ms, float64(el)/float64(time.Millisecond))
			continue
		}
		res.Lost++
		lastErr = code
		if code == "resolve" {
			// the name does not resolve: trying again changes nothing
			res.Lost += probeTries - res.Sent
			res.Sent = probeTries
			break
		}
	}
	if len(ms) > 0 {
		res.Ms = int(math.Round(median(ms)))
	}
	switch {
	case ok:
	case refused:
		res.Err = "refused"
	default:
		res.Err = lastErr
		if res.Err == "" {
			res.Err = "other"
		}
	}
	return res
}

func median(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// dialErrCode classifies a connect error:
// timeout|refused|reset|unreachable|resolve|other.
func dialErrCode(err error) string {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns) && !dns.IsTimeout:
		return "resolve"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.EHOSTDOWN):
		return "unreachable"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded):
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	return "other"
}
