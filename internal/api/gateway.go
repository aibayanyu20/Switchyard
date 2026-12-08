package api

// 旁路由 (gateway) mode endpoints, settings validation, apply gating and
// device identifiers (docs/API.md "旁路由 / gateway mode (v0.5)").

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

const (
	maxSourceIPs  = 32
	maxSourceMACs = 16
	maxLANCIDRs   = 32
)

var lanIfaceRe = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,15}$`)

// GatewayApplyInfo is ApplyResult.gateway.
type GatewayApplyInfo struct {
	Requested bool   `json:"requested"`
	Active    bool   `json:"active"`
	Error     string `json:"error"`
}

// gatewayRuntime is the in-memory gateway state (s.gw).
type gatewayRuntime struct {
	mu       sync.Mutex
	active   bool     // the applied config has the tun inbound
	err      string   // why enabled && !active
	lanCIDRs []string // resolved LAN CIDRs of the last apply
	// dnsBad is the server IP whose DNS fallback listener could not start
	// (port 53 taken / no permission); not retried until the tun runs again
	// or the gateway settings are saved.
	dnsBad string

	// waiting: the last apply left the tun out because the preflight failed;
	// RunGatewayWatch tries again once it passes. A tun that failed to start
	// is not waiting: the same config would only fail again.
	waiting bool
	// How the applied config came about: the lanInterface setting, whether
	// lanCIDRs were settled (hostEnv.lanSettled), and the parts of err
	// (gatewayErrText).
	lanIface    string
	lanSettled  bool
	why         string
	dnsFallback string
}

func (g *gatewayRuntime) setWaiting(v bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.waiting = v
}

func (g *gatewayRuntime) isWaiting() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.waiting && !g.active
}

func (g *gatewayRuntime) setSource(lanIface string, lanSettled bool, why, dnsFallback string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lanIface, g.lanSettled, g.why, g.dnsFallback = lanIface, lanSettled, why, dnsFallback
}

func (g *gatewayRuntime) dnsFallbackBad(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dnsBad != "" && g.dnsBad == ip
}

func (g *gatewayRuntime) markDNSFallbackBad(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dnsBad = ip
}

func (g *gatewayRuntime) clearDNSFallbackBad() { g.markDNSFallbackBad("") }

func (g *gatewayRuntime) get() (active bool, errMsg string, lan []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active, g.err, slices.Clone(g.lanCIDRs)
}

func (g *gatewayRuntime) set(active bool, errMsg string, lan []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active, g.err, g.lanCIDRs = active, errMsg, slices.Clone(lan)
}

// lanPrefixes parses resolved CIDR strings.
func lanPrefixes(cidrs []string) []netip.Prefix {
	var out []netip.Prefix
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out
}

// gatewayState is GET /api/status "gateway".
func (s *Server) gatewayState(g model.GatewaySettings) model.GatewayState {
	active, errMsg, _ := s.gw.get()
	lan := s.host.detectLAN(g)
	st := model.GatewayState{Enabled: g.Enabled, Active: active, LANInterface: lan.iface,
		LANCIDRs: lan.cidrs, ServerIP: lan.serverIP, KillSwitch: s.killSwitchState(g)}
	if g.Enabled && !active {
		st.Error = errMsg
		if st.Error == "" {
			st.Error = "旁路由尚未生效（等待下一次应用配置）"
		}
	}
	return st
}

func (s *Server) runPreflight(ctx context.Context, g model.GatewaySettings) model.GatewayPreflight {
	ok, ver := s.rt.Available()
	return s.host.preflight(ctx, g, ver, ok, s.now())
}

// --- apply gating --------------------------------------------------------

// gatewayErrText is the status text of a gateway that is not active because
// of why; dnsFallback is the address the DNS fallback listens on ("" = none).
func (s *Server) gatewayErrText(g model.GatewaySettings, why, dnsFallback string) string {
	switch {
	case dnsFallback == "":
		return why
	case s.killSwitchProtecting(g):
		return why + "。断网保护已开启：网关指向本机的设备暂时不能上网（不会绕过代理直接连出去）"
	}
	return why + "。本机 " + dnsFallback + ":53 仍在提供 DNS，网关和 DNS 指向本机的设备可以上网，但流量不再按规则分流（直接转发）"
}

// preflightSummary lists the failed check titles.
func preflightSummary(pf model.GatewayPreflight) string {
	var t []string
	for _, c := range pf.Checks {
		if c.Status == model.PreflightFail {
			t = append(t, c.Title)
		}
	}
	return "旁路由未启用：主机检查未通过（" + strings.Join(t, "、") + "）"
}

// --- handlers ------------------------------------------------------------

func (s *Server) handleGetGatewaySettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": st.Gateway})
}

func (s *Server) handleGatewayPreflight(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.runPreflight(r.Context(), st.Gateway))
}

// validateGatewaySettings canonicalises g in place and returns problems.
func (s *Server) validateGatewaySettings(g *model.GatewaySettings, devs []model.Device, nodes map[int64]model.Node, relays []model.Relay) []string {
	var p []string
	add := func(format string, a ...any) { p = append(p, "旁路由: "+fmt.Sprintf(format, a...)) }
	g.LANInterface = strings.TrimSpace(g.LANInterface)
	if g.LANInterface != "" && !lanIfaceRe.MatchString(g.LANInterface) {
		add("网卡名 %q 无效", g.LANInterface)
	}
	if len(g.LANCIDRs) > maxLANCIDRs {
		add("局域网网段最多 %d 个", maxLANCIDRs)
	}
	var cidrs []string
	for _, c := range g.LANCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		pf, err := netip.ParsePrefix(c)
		if err != nil {
			if a, aerr := netip.ParseAddr(c); aerr == nil {
				pf = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
			} else {
				add("局域网网段 %q 无效（例如 192.168.1.0/24）", c)
				continue
			}
		}
		if pf.Addr().Is4In6() {
			pf = netip.PrefixFrom(pf.Addr().Unmap(), max(pf.Bits()-96, 0))
		}
		pf = pf.Masked()
		if (pf.Addr().Is4() && pf.Bits() < 8) || (pf.Addr().Is6() && pf.Bits() < 32) {
			add("局域网网段 %q 范围太大", c)
			continue
		}
		if !slices.Contains(cidrs, pf.String()) {
			cidrs = append(cidrs, pf.String())
		}
	}
	if cidrs == nil {
		cidrs = []string{}
	}
	g.LANCIDRs = cidrs
	// v0.34 本地解析: before the early return on a bad tun address below,
	// so record problems are never hidden.
	recs, recProblems := model.NormalizeLocalDNS(g.LocalDNS)
	for _, msg := range recProblems {
		add("%s", msg)
	}
	g.LocalDNS = recs
	g.UnknownPolicy = model.GatewayUnknownPolicy(strings.TrimSpace(string(g.UnknownPolicy)))
	g.UnknownOutbound = model.OutboundRef(strings.TrimSpace(string(g.UnknownOutbound)))
	g.RemoteDNS = strings.TrimSpace(g.RemoteDNS)
	g.TunAddress = strings.TrimSpace(g.TunAddress)
	model.FillGatewayDefaults(g)
	switch g.UnknownPolicy {
	case model.UnknownAllow, model.UnknownBlock:
	default:
		add("未知设备策略 %q 无效（allow 或 block）", g.UnknownPolicy)
	}
	if err := g.UnknownOutbound.Validate(); err != nil {
		add("未知设备默认出口 %q 无效（应为 direct、block、node:<id> 或 relay:<id>）", g.UnknownOutbound)
	} else if id, ok := g.UnknownOutbound.NodeID(); ok {
		if _, exists := nodes[id]; !exists {
			add("未知设备默认出口引用的节点 #%d 不存在", id)
		}
	} else if id, ok := g.UnknownOutbound.RelayID(); ok {
		if !slices.ContainsFunc(relays, func(r model.Relay) bool { return r.ID == id }) {
			add("未知设备默认出口引用的中转机 #%d 不存在", id)
		}
	}
	if err := compiler.ValidateRemoteDNS(g.RemoteDNS); err != nil {
		add("远程 DNS %q 无效：%v", g.RemoteDNS, err)
	}
	tun, err := netip.ParsePrefix(g.TunAddress)
	if err != nil || !tun.Addr().Is4() || tun.Bits() < 24 || tun.Bits() > 30 {
		add("tun 地址 %q 无效（IPv4 网段，24-30 位，例如 198.18.0.1/30）", g.TunAddress)
		return p
	}
	lan := g.LANCIDRs
	if len(lan) == 0 {
		lan = s.host.detectLAN(*g).cidrs
	}
	for _, c := range lan {
		if lp, err := netip.ParsePrefix(c); err == nil && lp.Overlaps(tun.Masked()) {
			add("tun 地址 %s 与局域网网段 %s 重叠，请换一个（例如 198.18.0.1/30）", g.TunAddress, c)
		}
	}
	for _, d := range devs {
		for _, ip := range d.SourceIPs {
			if dp, err := model.SourcePrefix(ip); err == nil && dp.Overlaps(tun.Masked()) {
				add("tun 地址 %s 与设备「%s」的 %s 重叠", g.TunAddress, d.Name, ip)
			}
		}
	}
	return p
}

func (s *Server) handlePutGatewaySettings(w http.ResponseWriter, r *http.Request) {
	// Whole-object replace, except localDns (v0.34): absent or null keeps
	// the stored records ([] clears them), so a stale tab or a script that
	// knows nothing about records cannot wipe them. The shallower LocalDNS
	// field wins over the embedded one in encoding/json.
	var body struct {
		model.GatewaySettings
		LocalDNS *[]model.LocalDNSRecord `json:"localDns"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	g := body.GatewaySettings
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if body.LocalDNS != nil {
		g.LocalDNS = *body.LocalDNS
	} else {
		g.LocalDNS = in.Settings.Gateway.LocalDNS
	}
	nodes := make(map[int64]model.Node, len(in.Nodes))
	for _, n := range in.Nodes {
		nodes[n.ID] = n
	}
	if problems := s.validateGatewaySettings(&g, in.Devices, nodes, in.Relays); len(problems) > 0 {
		writeProblems(w, "旁路由设置校验失败", problems)
		return
	}
	prev := in.Settings.Gateway
	st := in.Settings
	st.Gateway = g
	if err := s.st.SaveSettings(ctx, st); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	reason := "修改旁路由设置"
	switch {
	case g.Enabled && !prev.Enabled:
		reason = "开启旁路由"
	case !g.Enabled && prev.Enabled:
		reason = "关闭旁路由"
	case localDNSOnlyChange(prev, g):
		reason = "修改本地解析"
	}
	s.gw.clearDNSFallbackBad()
	apply := s.applyLocked(ctx, reason)
	pf := s.runPreflight(ctx, saved.Gateway)
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved.Gateway, "preflight": pf, "apply": apply})
}

func (s *Server) handleGatewayClients(w http.ResponseWriter, r *http.Request) {
	active, _, _ := s.gw.get()
	if !active {
		writeJSON(w, http.StatusOK, map[string]any{"active": false, "clients": []model.DiscoveredClient{}})
		return
	}
	clients := s.act.discoveredList(s.now())
	// Drop clients that already belong to a device (e.g. just added with
	// one click) without waiting for the next poll to see their traffic.
	if len(clients) > 0 {
		if devs, err := s.st.ListDevices(r.Context()); err == nil {
			clients = slices.DeleteFunc(clients, func(c model.DiscoveredClient) bool {
				ip, err := netip.ParseAddr(c.IP)
				for _, d := range devs {
					if (err == nil && d.MatchesSourceIP(ip)) || (c.MAC != "" && d.MatchesSourceMAC(c.MAC)) {
						return true
					}
				}
				return false
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": true, "clients": clients})
}

func (s *Server) handleDismissGatewayClient(w http.ResponseWriter, r *http.Request) {
	a, err := netip.ParseAddr(strings.TrimSpace(r.PathValue("ip")))
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的 IP")
		return
	}
	if !s.act.dismiss(a.Unmap()) {
		writeError(w, http.StatusNotFound, "未找到："+a.Unmap().String())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// --- device identifiers --------------------------------------------------

// normalizeSources canonicalises d.SourceIPs / SourceMACs in place (dedupe
// within the device) and returns problems.
func normalizeSources(d *model.Device) []string {
	var p []string
	if len(d.SourceIPs) > maxSourceIPs {
		p = append(p, fmt.Sprintf("IP 最多 %d 个", maxSourceIPs))
	}
	if len(d.SourceMACs) > maxSourceMACs {
		p = append(p, fmt.Sprintf("MAC 地址最多 %d 个", maxSourceMACs))
	}
	ips := []string{}
	for _, s := range d.SourceIPs {
		if strings.TrimSpace(s) == "" {
			continue
		}
		c, err := model.NormalizeSourceIP(s)
		if err != nil {
			p = append(p, err.Error())
			continue
		}
		if !slices.Contains(ips, c) {
			ips = append(ips, c)
		}
	}
	macs := []string{}
	for _, s := range d.SourceMACs {
		if strings.TrimSpace(s) == "" {
			continue
		}
		c, err := model.NormalizeMAC(s)
		if err != nil {
			p = append(p, err.Error())
			continue
		}
		if !slices.Contains(macs, c) {
			macs = append(macs, c)
		}
	}
	d.SourceIPs, d.SourceMACs = ips, macs
	if d.Access == model.AccessGateway && len(ips)+len(macs) == 0 && p == nil {
		p = append(p, "旁路由设备至少需要填写一个 IP 或 MAC 地址")
	}
	return p
}

// sourceConflict returns the 409 message if d's identifiers collide with
// another device's (same MAC; any IP/CIDR overlap), else "".
func sourceConflict(d model.Device, all []model.Device) string {
	for _, o := range all {
		if o.ID == d.ID {
			continue
		}
		for _, m := range d.SourceMACs {
			if slices.Contains(o.SourceMACs, m) {
				return fmt.Sprintf("MAC %s 已被设备「%s」使用", m, o.Name)
			}
		}
		for _, a := range d.SourceIPs {
			ap, err := model.SourcePrefix(a)
			if err != nil {
				continue
			}
			for _, b := range o.SourceIPs {
				if bp, err := model.SourcePrefix(b); err == nil && ap.Overlaps(bp) {
					return fmt.Sprintf("IP %s 与设备「%s」的 %s 重叠", a, o.Name, b)
				}
			}
		}
	}
	return ""
}

// --- device check (gateway devices) ---------------------------------------

const msgGatewayOff = "旁路由模式未开启"

// gatewayCheck is the "check" of an access:"gateway" device: no probe
// (the server cannot originate traffic as the client) — recent captured
// traffic plus explain.
func (s *Server) gatewayCheck(ctx context.Context, d model.Device, st model.Settings) (checkResult, *errCheck) {
	nodes, global, err := s.layerInputs(context.WithoutCancel(ctx))
	if err != nil {
		s.log.Error("check: load rules", "err", err)
		return checkResult{}, &errCheck{http.StatusInternalServerError, "内部错误：" + err.Error()}
	}
	target := st.ExitCheckURL
	ex := s.explainLocal(ctx, d, nodes, global, st, target)
	res := checkResult{Mode: model.PathGateway, Target: ex.Host, Outbound: ex.Outbound, Reason: ex.Reason,
		Layer: ex.Layer, LayerIndex: ex.LayerIndex, Note: ex.Note, Source: ex.Source}
	now := s.now()
	info := s.act.gatewayInfo(d.Username)
	res.SourceIP, res.Connections = info.sourceIP, info.conns
	if !info.lastSeen.IsZero() {
		t := info.lastSeen.UTC()
		res.LastSeen = &t
	}
	active, gwErr, _ := s.gw.get()
	state := s.gatewayState(st.Gateway)
	switch {
	case !st.Gateway.Enabled:
		res.Error = msgGatewayOff
	case !active:
		// gwErr usually already starts with "旁路由未启用：", don't say it twice.
		res.Error = "旁路由未生效：" + strings.TrimPrefix(gwErr, "旁路由未启用：")
	case info.conns == 0 && (info.lastSeen.IsZero() || now.Sub(info.lastSeen) > activityOnlineGrace):
		ip := state.ServerIP
		if ip == "" {
			ip = "本机局域网 IP"
		}
		res.Error = "最近 5 分钟没有收到这台设备的流量：请确认它的网关和 DNS 都设为 " + ip
	default:
		res.OK = true
	}
	res.CheckedAt = now.UTC()
	s.saveCheck(context.WithoutCancel(ctx), d.ID, res)
	return res, nil
}

// checkDevice dispatches to the real probe (proxy access) or the gateway
// check. The caller has already run precheck.
func (s *Server) checkDevice(ctx context.Context, d model.Device, st model.Settings) (checkResult, *errCheck) {
	if d.Access == model.AccessGateway {
		return s.gatewayCheck(ctx, d, st)
	}
	return s.runCheck(ctx, d, st)
}

// localDNSOnlyChange reports that only the 本地解析 records differ between
// the stored (prev) and the new gateway settings (v0.34; apply log reason).
func localDNSOnlyChange(prev, next model.GatewaySettings) bool {
	model.FillGatewayDefaults(&prev)
	model.FillGatewayDefaults(&next)
	if reflect.DeepEqual(prev.LocalDNS, next.LocalDNS) {
		return false
	}
	prev.LocalDNS, next.LocalDNS = nil, nil
	return reflect.DeepEqual(prev, next)
}
