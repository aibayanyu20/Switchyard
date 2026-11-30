package api

// Easy-mode additions (docs/API.md "Easy-mode additions (v0.2)"): server
// addresses, per-device connection check and subscription URL fetching.

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

const (
	checkTimeout      = 10 * time.Second
	maxCheckBody      = 64 << 10
	maxCheckRedirects = 3
	subFetchTimeout   = 20 * time.Second
	maxSubRedirects   = 5
	maxSubBody        = 5 << 20
	maxSubURLLen      = 4096
	maxSubscriptionUA = 200
)

// ---------------------------------------------------------------------------
// GET /api/system/addresses
// ---------------------------------------------------------------------------

type hostAddress struct {
	IP        string `json:"ip"`
	Interface string `json:"interface"`
	Family    string `json:"family"` // ipv4 | ipv6
	Private   bool   `json:"private"`
}

// usableAddr reports whether a is worth offering as a publicHost.
func usableAddr(a netip.Addr) bool {
	return a.IsValid() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsMulticast() &&
		!a.IsUnspecified() && !a.IsInterfaceLocalMulticast()
}

// sortAddresses orders IPv4 before IPv6 and private before public; ties keep
// interface order.
func sortAddresses(out []hostAddress) {
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Family == "ipv4") != (out[j].Family == "ipv4") {
			return out[i].Family == "ipv4"
		}
		return out[i].Private && !out[j].Private
	})
}

func listHostAddresses() ([]hostAddress, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := []hostAddress{}
	seen := map[netip.Addr]bool{}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			default:
				continue
			}
			na, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			na = na.Unmap()
			if !usableAddr(na) || seen[na] {
				continue
			}
			seen[na] = true
			fam := "ipv6"
			if na.Is4() {
				fam = "ipv4"
			}
			out = append(out, hostAddress{IP: na.String(), Interface: ifc.Name, Family: fam, Private: na.IsPrivate()})
		}
	}
	sortAddresses(out)
	return out, nil
}

func (s *Server) handleAddresses(w http.ResponseWriter, r *http.Request) {
	addrs, err := listHostAddresses()
	if err != nil {
		s.log.Warn("list addresses", "err", err)
		addrs = []hostAddress{}
	}
	host, _ := os.Hostname()
	writeJSON(w, http.StatusOK, map[string]any{"addresses": addrs, "hostname": host})
}

// ---------------------------------------------------------------------------
// POST /api/devices/{id}/check
// ---------------------------------------------------------------------------

type checkResult struct {
	OK        bool              `json:"ok"`
	ExitIP    string            `json:"exitIp"`
	Location  string            `json:"location"`
	Colo      string            `json:"colo"`
	LatencyMs int               `json:"latencyMs"`
	Target    string            `json:"target"`
	Outbound  model.OutboundRef `json:"outbound"`
	Reason    string            `json:"reason"`
	Error     string            `json:"error"`
	CheckedAt time.Time         `json:"checkedAt"`
	// v0.4: which rule layer decided Outbound (same meaning as explain).
	Layer      model.RuleLayer  `json:"layer"`
	LayerIndex int              `json:"layerIndex"`
	Note       string           `json:"note"`
	Source     model.RuleSource `json:"source"`
	// v0.5: "proxy" = real probe; "gateway" = recent-traffic check of an
	// access:"gateway" device (no probe). The last three are gateway only.
	Mode        model.AccessPath `json:"mode"`
	LastSeen    *time.Time       `json:"lastSeen,omitempty"`
	SourceIP    string           `json:"sourceIp,omitempty"`
	Connections int              `json:"connections,omitempty"`
}

const (
	msgProxyAuth    = "代理认证失败（用户名或密码不对）"
	msgProxyRefused = "代理端口没有监听，sing-box 可能未运行"
	msgBlocked      = "出口为『拦截』，该地址被规则拦截"
	msgTimeout      = "超时（10 秒）：节点可能不可用"
	msgNoIP         = "检测地址返回的内容里没有找到 IP"
)

// proxyDialHost is the address the server itself uses to reach the mixed
// inbound: loopback for wildcard listens, else the listen IP.
func proxyDialHost(listen string) string {
	a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(listen), "[]"))
	if err != nil || a.IsUnspecified() {
		if err == nil && a.Is6() && !a.Is4In6() {
			return "::1"
		}
		return "127.0.0.1"
	}
	return a.Unmap().String()
}

// deviceProxyURL builds http://user:pass@host:port for a device.
func deviceProxyURL(st model.Settings, d model.Device) *url.URL {
	return &url.URL{
		Scheme: "http",
		User:   url.UserPassword(d.Username, d.Password),
		Host:   net.JoinHostPort(proxyDialHost(st.ProxyListen), strconv.Itoa(st.ProxyPort)),
	}
}

// parseTrace extracts ip/loc/colo from a Cloudflare-trace body or a bare IP.
func parseTrace(body string) (ip, loc, colo string) {
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "ip":
			ip = v
		case "loc":
			loc = v
		case "colo":
			colo = v
		}
	}
	if ip != "" {
		if a, err := netip.ParseAddr(ip); err == nil {
			return a.String(), loc, colo
		}
		return "", loc, colo
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(body)); err == nil {
		return a.String(), "", ""
	}
	return "", "", ""
}

// probeOutcome is the raw result of one probe request.
type probeOutcome struct {
	status int // HTTP status of the final response, 0 on transport error
	body   string
	err    error
	dur    time.Duration
}

// probeThrough fetches target through proxy with a fresh transport.
func probeThrough(ctx context.Context, proxy *url.URL, target string, timeout time.Duration) probeOutcome {
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(proxy),
		DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: timeout,
		// Follow a few redirects (e.g. http -> https); every hop still goes
		// through the same proxy transport, so it tests the same path.
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxCheckRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		}}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return probeOutcome{err: err}
	}
	req.Header.Set("User-Agent", "switchyard-check")
	res, err := cl.Do(req)
	if err != nil {
		return probeOutcome{err: err, dur: time.Since(start)}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxCheckBody))
	out := probeOutcome{status: res.StatusCode, body: string(data), dur: time.Since(start)}
	if err != nil && res.StatusCode/100 == 2 {
		out.err = err
	}
	return out
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// isProxyRefused reports whether dialing the proxy inbound was refused. The
// client only ever dials the proxy, so any ECONNREFUSED is the proxy's own:
// upstream failures surface as a status or EOF instead.
func isProxyRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

func cleanErr(err error) string {
	msg := err.Error()
	// url.Error repeats method and URL; keep the cause.
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		msg = ue.Err.Error()
	}
	return truncRunes(msg, 300)
}

// classifyProbe turns a probe outcome into ok / error text. outbound is
// what compiler.Explain says the device uses for the target.
func classifyProbe(p probeOutcome, outbound model.OutboundRef) (res checkResult) {
	res.LatencyMs = int(p.dur.Milliseconds())
	_, viaNode := outbound.NodeID()
	_, viaRelay := outbound.RelayID()
	upstream := func(cause string) string {
		if viaNode {
			return "节点连接失败：" + cause
		}
		if viaRelay {
			return "中转机连接失败：" + cause
		}
		return "直连失败：" + cause
	}
	if p.err != nil {
		msg := p.err.Error()
		switch {
		case strings.Contains(strings.ToLower(msg), "proxy authentication required") || strings.HasPrefix(cleanErr(p.err), "407"):
			res.Error = msgProxyAuth
		case isProxyRefused(p.err):
			res.Error = msgProxyRefused
		case isTimeout(p.err):
			res.Error = msgTimeout
		case outbound.IsReject():
			res.Error = msgBlocked
		default:
			res.Error = upstream(cleanErr(p.err))
		}
		return res
	}
	switch {
	case p.status == http.StatusProxyAuthRequired:
		res.Error = msgProxyAuth
		return res
	case (p.status == http.StatusBadGateway || p.status == http.StatusServiceUnavailable) && outbound.IsReject():
		res.Error = msgBlocked
		return res
	case p.status/100 == 3 && !outbound.IsReject():
		// The proxy worked; the check URL just keeps redirecting.
		res.Error = fmt.Sprintf("检测地址一直在跳转（HTTP %d），代理本身是通的；请在设置里把检测地址改成最终地址", p.status)
		return res
	case p.status/100 != 2:
		if outbound.IsReject() {
			res.Error = msgBlocked
		} else {
			res.Error = upstream(fmt.Sprintf("检测地址返回 HTTP %d", p.status))
		}
		return res
	}
	ip, loc, colo := parseTrace(p.body)
	if ip == "" {
		res.Error = msgNoIP
		return res
	}
	res.OK, res.ExitIP, res.Location, res.Colo = true, ip, loc, colo
	return res
}

// errCheck is a check that could not run; status is the HTTP status the
// single-device endpoint answers with.
type errCheck struct {
	status int
	msg    string
}

func (e *errCheck) Error() string { return e.msg }

// errCheckCanceled reports a check abandoned because its request context
// ended; nothing is persisted for it.
var errCheckCanceled = &errCheck{http.StatusServiceUnavailable, msgCheckCanceled}

const msgCheckCanceled = "检测已取消（请求已断开）"

// precheck returns why device d cannot be checked right now, or nil.
func (s *Server) precheck(d model.Device) *errCheck {
	if !d.Enabled {
		return &errCheck{http.StatusConflict, "设备已停用"}
	}
	if !s.rt.Status().Running {
		return &errCheck{http.StatusServiceUnavailable, "sing-box 未运行"}
	}
	return nil
}

// runCheck probes the exit through d's own credentials and persists the
// result as d.LastCheck. The caller has already run precheck.
func (s *Server) runCheck(ctx context.Context, d model.Device, st model.Settings) (checkResult, *errCheck) {
	target := st.ExitCheckURL
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return checkResult{}, &errCheck{http.StatusBadRequest, "设置中的出口检测地址无效"}
	}
	// Loaded uncancelled: a gone client is detected after the probe below.
	nodes, global, err := s.layerInputs(context.WithoutCancel(ctx))
	if err != nil {
		s.log.Error("check: load rules", "err", err)
		return checkResult{}, &errCheck{http.StatusInternalServerError, "内部错误：" + err.Error()}
	}
	ex := compiler.ExplainWithRuleSets(d, nodes, global, st.RuleSets, target)
	proxy := deviceProxyURL(st, d)
	p := probeThrough(ctx, proxy, target, checkTimeout)
	if ctx.Err() != nil {
		// The caller went away (tab closed, proxy read timeout): the probe
		// did not complete, so don't overwrite the last real result.
		return checkResult{}, errCheckCanceled
	}
	res := classifyProbe(p, ex.Outbound)
	res.Mode = model.PathProxy
	res.Target, res.Outbound, res.Reason = u.Hostname(), ex.Outbound, ex.Reason
	res.Layer, res.LayerIndex, res.Note, res.Source = ex.Layer, ex.LayerIndex, ex.Note, ex.Source
	res.CheckedAt = s.now().UTC()
	s.saveCheck(context.WithoutCancel(ctx), d.ID, res)
	return res, nil
}

// saveCheck stores res as the device's LastCheck. Failure is logged only:
// the check itself still succeeded (e.g. the device was deleted meanwhile).
func (s *Server) saveCheck(ctx context.Context, id int64, res checkResult) {
	err := s.st.SetDeviceCheck(ctx, id, &model.DeviceCheck{
		OK: res.OK, ExitIP: res.ExitIP, Location: res.Location, Colo: res.Colo,
		LatencyMs: res.LatencyMs, Outbound: res.Outbound, Error: res.Error, CheckedAt: res.CheckedAt,
		Layer: res.Layer, Mode: res.Mode,
	})
	if err != nil {
		s.log.Warn("save device check", "device", id, "err", err)
	}
}

func (s *Server) handleCheckDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if ce := s.precheck(d); ce != nil {
		writeError(w, ce.status, ce.msg)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	res, ce := s.checkDevice(ctx, d, st)
	if ce != nil {
		writeError(w, ce.status, ce.msg)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------------------------------------------------------------------------
// Subscription URL fetch (POST /api/nodes/parse|import with "url")
// ---------------------------------------------------------------------------

type subscriptionInfo struct {
	URL      string `json:"url"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Expire   int64  `json:"expire"`
	Bytes    int    `json:"bytes"`
}

// parseUserinfo parses "upload=1; download=2; total=3; expire=4".
func parseUserinfo(h string, info *subscriptionInfo) {
	for part := range strings.SplitSeq(h, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		// Reject NaN/Inf/out-of-range: int64() of those is implementation-defined.
		if err != nil || math.IsNaN(n) || n < 0 || n >= math.MaxInt64 {
			continue
		}
		iv := int64(n)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "upload":
			info.Upload = iv
		case "download":
			info.Download = iv
		case "total":
			info.Total = iv
		case "expire":
			info.Expire = iv
		}
	}
}

// fetchError is returned by fetchSubscription with the HTTP status to use.
type fetchError struct {
	status int
	msg    string
}

func (e *fetchError) Error() string { return e.msg }

func validSubURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("订阅地址必须是 http:// 或 https:// 开头的网址")
	}
	return u, nil
}

// fetchSubscription downloads a subscription. It must not be called with
// s.mu held.
func fetchSubscription(ctx context.Context, u *url.URL, ua string) (string, subscriptionInfo, error) {
	return fetchSubscriptionVia(ctx, u, ua, fetchVia{})
}

// fetchSubscriptionVia is fetchSubscription connecting with via (direct
// when via.dial is nil). Failures through a server name it.
func fetchSubscriptionVia(ctx context.Context, u *url.URL, ua string, via fetchVia) (string, subscriptionInfo, error) {
	info := subscriptionInfo{URL: u.String()}
	dial := via.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: subFetchTimeout}).DialContext
	}
	failed := "订阅下载失败: "
	if via.server != "" {
		failed = "订阅下载失败（经服务器 " + via.server + "）: "
	}
	cl := &http.Client{
		Timeout: subFetchTimeout,
		Transport: &http.Transport{
			Proxy:               nil, // fetch directly, ignore environment proxies
			DialContext:         dial,
			TLSHandshakeTimeout: subFetchTimeout,
			DisableKeepAlives:   true,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxSubRedirects {
				return fmt.Errorf("重定向次数超过 %d 次", maxSubRedirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("重定向到了不支持的地址 %q", req.URL.Scheme+"://…")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", info, &fetchError{http.StatusBadRequest, "订阅地址无效：" + err.Error()}
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "*/*")
	res, err := cl.Do(req)
	if err != nil {
		cause := cleanErr(err)
		if isTimeout(err) {
			cause = "超时（20 秒）"
		}
		return "", info, &fetchError{http.StatusBadGateway, failed + cause}
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", info, &fetchError{http.StatusBadGateway, failed + "服务器返回 HTTP " + strconv.Itoa(res.StatusCode)}
	}
	if res.ContentLength > maxSubBody {
		return "", info, &fetchError{http.StatusRequestEntityTooLarge, "订阅内容超过 5 MB"}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxSubBody+1))
	if err != nil {
		return "", info, &fetchError{http.StatusBadGateway, failed + cleanErr(err)}
	}
	if len(data) > maxSubBody {
		return "", info, &fetchError{http.StatusRequestEntityTooLarge, "订阅内容超过 5 MB"}
	}
	parseUserinfo(res.Header.Get("Subscription-Userinfo"), &info)
	info.Bytes = len(data)
	return string(data), info, nil
}
