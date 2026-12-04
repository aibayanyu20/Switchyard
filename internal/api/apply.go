package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
)

// ApplyResult is the "apply" object of mutating responses.
type ApplyResult struct {
	OK        bool   `json:"ok"`
	VersionID int64  `json:"versionId"`
	Status    string `json:"status"` // applied | check_failed | start_failed | skipped | invalid
	Error     string `json:"error"`
	// Gateway (v0.5) is present when gateway mode is enabled or the
	// previous config was active. ok/status describe the config actually
	// applied (a working proxy-only fallback is ok:true); the UI warns when
	// requested && !active.
	Gateway *GatewayApplyInfo `json:"gateway,omitempty"`
	// Held: a rule set is not downloaded yet, so the running sing-box was
	// left alone (status start_failed); applied by itself afterwards.
	Held bool `json:"held,omitempty"`
}

// snapshot loads everything the compiler needs from the DB.
func (s *Server) snapshot(ctx context.Context) (compiler.Input, error) {
	in := compiler.Input{ClashAPIListen: s.clash, ClashAPISecret: s.secret, RuleListDir: s.ruleListDir(), RuleSetFile: s.ruleSetFile}
	var err error
	if in.Settings, err = s.st.GetSettings(ctx); err != nil {
		return in, err
	}
	if in.Nodes, err = s.st.ListNodes(ctx); err != nil {
		return in, err
	}
	if in.Devices, err = s.st.ListDevices(ctx); err != nil {
		return in, err
	}
	if in.GlobalRules, err = s.st.GetGlobalRules(ctx); err != nil {
		return in, err
	}
	if in.Relays, err = s.st.ListRelays(ctx); err != nil {
		return in, err
	}
	in.NaiveUnavailable = !s.naiveOK() // v0.9: naive nodes need libcronet
	// Candidate checks compile with the gateway state of the running config
	// (applyLocked re-evaluates it with a fresh preflight).
	if active, _, lan := s.gw.get(); active && in.Settings.Gateway.Enabled {
		in.Gateway = compiler.GatewayInput{Active: true, LANCIDRs: lan}
	}
	return in, nil
}

// Apply compiles the current DB state and applies it (taking the mutation
// lock). Used at boot.
func (s *Server) Apply(ctx context.Context, reason string) ApplyResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyLocked(ctx, reason)
}

// applyLocked must be called with s.mu held. A config sing-box already runs
// counts as applied without a restart.
func (s *Server) applyLocked(ctx context.Context, reason string) ApplyResult {
	return s.applyVia(ctx, reason, s.rt.Apply)
}

// applyVia is applyLocked with the runtime call that takes the compiled
// config: rt.Apply, or rt.Reapply to restart sing-box in any case.
func (s *Server) applyVia(ctx context.Context, reason string, run func(context.Context, []byte) error) ApplyResult {
	// v0.16: every device / node / relay mutation ends here; refresh the
	// config cache the live poll reads.
	s.bumpCfg()
	defer s.bumpCfg()
	s.sets.startFailed = nil
	in, err := s.snapshot(ctx)
	if err != nil {
		s.log.Error("apply: load state", "err", err)
		return ApplyResult{Status: "invalid", Error: "读取数据库失败：" + err.Error()}
	}
	g := in.Settings.Gateway
	wasActive, _, _ := s.gw.get()
	in.Gateway = compiler.GatewayInput{}
	gwErr, serverIP := "", ""
	lanSettled := false
	if g.Enabled {
		pf := s.runPreflight(ctx, g)
		serverIP = pf.ServerIP
		// 断网保护 goes in BEFORE sing-box is (re)started, so a failed or
		// slow start never forwards LAN traffic directly.
		s.syncKillSwitch(ctx, g, killSwitchSources(s.guardLAN(ctx, g, pf.LANInterface, pf.LANCIDRs), in.Devices))
		lanSettled = s.host.lanSettled(g, pf.LANInterface, pf.LANCIDRs) || s.holdLAN(g, &pf)
		if pf.OK {
			in.Gateway = compiler.GatewayInput{Active: true, LANCIDRs: pf.LANCIDRs}
		} else {
			gwErr = preflightSummary(pf)
			// Not a Linux host: it cannot be anyone's gateway, so a DNS
			// fallback listener would only fail to bind :53 and cost an
			// extra failed version + sing-box restart on every apply.
			for _, c := range pf.Checks {
				if c.ID == model.CheckOS && c.Status == model.PreflightFail {
					serverIP = ""
				}
			}
		}
		s.gw.setWaiting(!pf.OK)
	}
	// fallback applies a config without the tun. While gateway mode is
	// requested it first tries one with a plain DNS listener on the server
	// IP, so LAN clients that use this host as DNS keep resolving; if that
	// cannot start (port 53 taken, no permission) it applies without it.
	fallback := func(why string) ApplyResult {
		in.Gateway = compiler.GatewayInput{}
		if serverIP != "" && !s.gw.dnsFallbackBad(serverIP) {
			in.Gateway.DNSFallback = serverIP
			r := s.compileAndApply(ctx, in, why, run)
			if r.Held || r.Status != "check_failed" && r.Status != "start_failed" {
				return r
			}
			in.Gateway.DNSFallback = ""
			r2 := s.compileAndApply(ctx, in, why, run)
			if r2.OK {
				// Only the DNS listener was the problem: stop retrying it
				// on every apply.
				s.gw.markDNSFallbackBad(serverIP)
			}
			return r2
		}
		return s.compileAndApply(ctx, in, why, run)
	}
	if !g.Enabled {
		// Removed only when the user turned gateway mode off (or at boot
		// with it off), never on shutdown.
		defer s.syncKillSwitch(ctx, g, nil)
	}
	s.cancelSetFetches(in)
	var res ApplyResult
	keptPrevious := false
	switch {
	case in.Gateway.Active:
		res = s.compileAndApply(ctx, in, reason, run)
		failed := res.Status == "invalid" || res.Status == "check_failed" || res.Status == "start_failed"
		switch {
		case !failed:
		case res.Held && !s.tunRunning():
			keptPrevious = true
			gwErr = "旁路由还没有开启：" + res.Error
		case res.Held && !wasActive:
			// Right after a start of switchyard: the previous config with
			// its tun is running, only this process did not apply it.
			s.gw.setSource(g.LANInterface, lanSettled, "", "")
			s.gw.set(true, "", in.Gateway.LANCIDRs)
			fallthrough
		case wasActive && s.rt.Status().Running:
			// The previous (working) tun config is still running — the
			// runtime rolled back to it, or nothing was applied. Keep it
			// instead of dropping gateway mode for the whole LAN.
			keptPrevious = true
			hint := res.Error
			if res.Status != "invalid" && !res.Held {
				hint = tunStartHint(res.Error)
			}
			gwErr = "新配置未能生效，旁路由继续运行上一版配置：" + hint
		case res.Status == "invalid":
			// A problem only gateway mode has (e.g. routing_mark): keep proxy
			// mode working without tun.
			gwErr = "旁路由未启用：" + res.Error
			res = fallback(reason + "（旁路由已关闭）")
		default:
			// A tun failure is fatal for the whole sing-box: retry without it
			// so proxy mode keeps working (the failed version is recorded).
			gwErr = "旁路由启动失败，已自动关闭旁路由并恢复代理模式：" + tunStartHint(res.Error)
			res = fallback(reason + "（旁路由启动失败，已回退到代理模式）")
		}
	case g.Enabled:
		res = fallback(reason)
	default:
		res = s.compileAndApply(ctx, in, reason, run)
	}
	if res.Status == "applied" {
		active := in.Gateway.Active
		var lan []string
		if active {
			lan = in.Gateway.LANCIDRs
			s.gw.clearDNSFallbackBad()
		}
		s.gw.setSource(g.LANInterface, lanSettled, gwErr, in.Gateway.DNSFallback)
		s.gw.set(active, s.gatewayErrText(g, gwErr, in.Gateway.DNSFallback), lan)
	} else if g.Enabled {
		// Nothing new is running: the previous config (and its gateway
		// state) stays; only remember why gateway is not active.
		s.gw.mu.Lock()
		if !s.gw.active {
			s.gw.err = gwErr
		}
		s.gw.mu.Unlock()
	}
	if g.Enabled || wasActive {
		active, errMsg, _ := s.gw.get()
		res.Gateway = &GatewayApplyInfo{Requested: g.Enabled, Active: active}
		switch {
		case keptPrevious:
			res.Gateway.Error = gwErr
		case g.Enabled && !active:
			res.Gateway.Error = errMsg
			if errMsg == "" {
				res.Gateway.Error = gwErr
			}
		}
	}
	return res
}

// tunRunning reports whether config.json, which sing-box runs, has the tun.
func (s *Server) tunRunning() bool {
	cfg, err := s.rt.CurrentConfig()
	return err == nil && strings.Contains(string(cfg), `"interface_name": "`+model.GatewayTunInterface+`"`)
}

// compileAndApply compiles in, applies it with run (see applyVia) and records
// the version.
func (s *Server) compileAndApply(ctx context.Context, in compiler.Input, reason string, run func(context.Context, []byte) error) ApplyResult {
	cfg, groups, err := compiler.CompileWithFailover(in)
	var missing []compiler.RemoteRuleSet
	running := s.rt.Status().Running
	if err == nil {
		if msg := s.startedWithout(in.Settings, compiler.RemoteRuleSets(cfg)); msg != "" {
			return ApplyResult{Status: "start_failed", Error: msg}
		}
		missing = s.missingSets(cfg)
		if len(missing) > 0 && !running {
			// Nobody waits for a download without a network: the last
			// config that worked serves meanwhile.
			running = s.rt.Start(ctx) == nil && s.rt.Status().Running
		}
		if s.fetchSets(ctx, in.Settings, cfg, missing) {
			if cfg, groups, err = compiler.CompileWithFailover(in); err == nil {
				missing = s.missingSets(cfg)
			}
		}
	}
	if err != nil {
		var ve *compiler.ValidationError
		msg := err.Error()
		if errors.As(err, &ve) {
			msg = strings.Join(ve.Problems, "\n")
		}
		s.log.Warn("apply: config invalid", "reason", reason, "problems", msg)
		return ApplyResult{Status: "invalid", Error: msg}
	}

	res := ApplyResult{}
	// sing-box would download a missing set before it serves anyone: it only
	// gets to try that when nothing is running.
	res.Held = running && len(missing) > 0
	var aerr error
	if !res.Held {
		aerr = run(ctx, cfg)
	}
	var ce *runtime.CheckError
	var se *runtime.StartError
	switch {
	case res.Held:
		s.sets.startFailed = missing
		var lines []string
		for _, rs := range missing {
			lines = append(lines, s.setMissingText(in.Settings, rs, true))
		}
		res.Status, res.Error = "start_failed", strings.Join(lines, "\n")
	case aerr == nil:
		res.Status, res.OK = "applied", true
	case errors.Is(aerr, runtime.ErrUnavailable):
		res.Status, res.Error = "skipped", "未找到 sing-box 可执行文件，配置已生成但未应用"
	case errors.As(aerr, &ce):
		res.Status, res.Error = "check_failed", ce.Output
	case errors.As(aerr, &se):
		res.Status, res.Error = "start_failed", s.setStartError(in.Settings, compiler.RemoteRuleSets(cfg), se.Output)
	default:
		res.Status, res.Error = "start_failed", aerr.Error()
	}
	// v0.16: the failover selectors of the config now running. "skipped"
	// records them anyway (probes then fail transport and nothing is
	// switched). After a check / start failure the runtime rolled back to
	// the previous config.json, which is also what main starts when the
	// boot apply fails: read its selectors from disk, since this process
	// may never have compiled that config (the boot case).
	if res.Status == "applied" || res.Status == "skipped" {
		s.fo.setGroups(groups)
		s.fo.kick()
	} else {
		s.FailoverFromRunningConfig()
	}

	v, err := s.st.AddConfigVersion(ctx, model.ConfigVersion{
		Reason: reason,
		Status: res.Status,
		Error:  res.Error,
		Config: string(cfg),
	})
	if err != nil {
		s.log.Error("apply: save version", "err", err)
	} else {
		res.VersionID = v.ID
	}
	lvl := s.log.Info
	if !res.OK && res.Status != "skipped" {
		lvl = s.log.Warn
	}
	lvl("apply", "reason", reason, "status", res.Status, "version", res.VersionID, "error", res.Error)
	return res
}

// --- status / settings / config ---

type singboxStatus struct {
	Available bool       `json:"available"`
	Version   string     `json:"version"`
	Running   bool       `json:"running"`
	PID       int        `json:"pid"`
	StartedAt *time.Time `json:"startedAt"`
	LastError string     `json:"lastError"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rs := s.rt.Status()
	sb := singboxStatus{Available: rs.Available, Version: rs.Version, Running: rs.Running,
		PID: rs.PID, LastError: rs.LastError}
	if !rs.StartedAt.IsZero() {
		t := rs.StartedAt
		sb.StartedAt = &t
	}
	vs, err := s.st.ListConfigVersions(ctx, 1)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var last *model.ConfigVersion
	if len(vs) > 0 {
		last = &vs[0]
		markHeld(last)
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	relays, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	counts := map[string]int{"devices": len(devs), "nodes": len(nodes), "devicesEnabled": 0, "nodesEnabled": 0,
		"relays": len(relays), "relaysReady": 0}
	for _, r := range relays {
		if r.Status == model.RelayReady {
			counts["relaysReady"]++
		}
	}
	for _, d := range devs {
		if d.Enabled {
			counts["devicesEnabled"]++
		}
	}
	for _, n := range nodes {
		if n.Enabled {
			counts["nodesEnabled"]++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     s.ver,
		"singbox":     sb,
		"lastVersion": last,
		"counts":      counts,
		"proxy":       map[string]any{"listen": st.ProxyListen, "port": st.ProxyPort, "publicHost": st.PublicHost},
		"gateway":     s.gatewayState(st.Gateway),
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": st})
}

func validateSettingsExtra(st model.Settings) []string {
	var p []string
	// sing-box 1.14 silently ignores http:// delay-test URLs (it tests
	// https://www.gstatic.com/generate_204 instead), so only https is valid.
	if u, err := url.Parse(st.LatencyTestURL); err != nil || u.Scheme != "https" || u.Host == "" {
		p = append(p, "设置: 测速地址必须是 https:// 开头（sing-box 会忽略 http:// 测速地址）")
	}
	if st.GithubMirror != "" {
		if u, err := url.Parse(st.GithubMirror); err != nil || u.Scheme != "https" || u.Host == "" ||
			!strings.HasSuffix(st.GithubMirror, "/") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(st.GithubMirror, " \t\n'\"") {
			p = append(p, "设置: GitHub 加速前缀必须是以 / 结尾的 https 地址，例如 https://ghfast.top/")
		}
	}
	if u, err := url.Parse(st.ExitCheckURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		p = append(p, "设置: 出口检测地址必须是 http(s) URL")
	}
	if !validUA(st.SubscriptionUA) {
		p = append(p, fmt.Sprintf("设置: 订阅 User-Agent 不能为空，最多 %d 个可打印 ASCII 字符", maxSubscriptionUA))
	}
	if st.SubscriptionBaseURL != "" {
		if u, err := url.Parse(st.SubscriptionBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.RawQuery != "" || u.Fragment != "" || u.User != nil || len(st.SubscriptionBaseURL) > 512 {
			p = append(p, "设置: 订阅地址必须是 http(s):// 开头的网址，例如 https://sub.example.com")
		}
	}
	p = append(p, validateTrustedProxies(st.TrustedProxies)...)
	if len(st.PublicHost) > 253 || strings.ContainsAny(st.PublicHost, " /@") {
		p = append(p, "设置: 公网地址无效")
	}
	return p
}

// validUA reports whether ua is a non-empty, printable-ASCII header value.
func validUA(ua string) bool {
	if ua == "" || len(ua) > maxSubscriptionUA {
		return false
	}
	for i := 0; i < len(ua); i++ {
		if ua[i] < 0x20 || ua[i] > 0x7e {
			return false
		}
	}
	return true
}

// settingsBody is PUT /api/settings: model.Settings whose ruleSets (v0.9)
// are decoded strictly and are presence-aware (absent / null = keep the
// stored list, so pre-v0.9 clients never wipe them).
type settingsBody struct {
	model.Settings
	RuleSets *[]apiRuleSet `json:"ruleSets"`
}

// apiRuleSet is a model.UserRuleSet whose inline rules are strict matches.
type apiRuleSet struct {
	model.UserRuleSet
	Rules []apiMatch `json:"rules"`
}

func (b apiRuleSet) ruleSet() model.UserRuleSet {
	rs := b.UserRuleSet
	rs.Rules = nil
	for _, m := range b.Rules {
		rs.Rules = append(rs.Rules, model.RuleMatch(m))
	}
	return rs
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var body settingsBody
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	st := body.Settings
	def := model.DefaultSettings()
	st.ProxyListen = strings.TrimSpace(st.ProxyListen)
	st.PublicHost = strings.TrimSpace(st.PublicHost)
	fill := func(v *string, d string) {
		*v = strings.TrimSpace(*v)
		if *v == "" {
			*v = d
		}
	}
	fill(&st.ProxyListen, def.ProxyListen)
	fill(&st.DNSDirect, def.DNSDirect)
	fill(&st.GeositeURL, def.GeositeURL)
	fill(&st.GeoIPURL, def.GeoIPURL)
	fill(&st.LatencyTestURL, def.LatencyTestURL)
	fill(&st.LogLevel, def.LogLevel)
	fill(&st.ExitCheckURL, def.ExitCheckURL)
	fill(&st.SubscriptionUA, def.SubscriptionUA)
	st.GithubMirror = strings.TrimSpace(st.GithubMirror)
	st.TrustedProxies = normTrustedProxies(st.TrustedProxies)
	if st.RuleSetDetour == "" {
		st.RuleSetDetour = def.RuleSetDetour
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// PUT /api/settings never changes the gateway settings (v0.5): only
	// PUT /api/gateway/settings does.
	st.Gateway = in.Settings.Gateway
	// … nor the auto-upgrade switch (PUT /api/system/upgrade/settings).
	st.Upgrade = in.Settings.Upgrade
	if body.RuleSets == nil {
		st.RuleSets = in.Settings.RuleSets
	} else {
		st.RuleSets = nil
		for _, b := range *body.RuleSets {
			st.RuleSets = append(st.RuleSets, b.ruleSet())
		}
		// v0.9: a rule set still referenced by any rule cannot be removed.
		for _, old := range in.Settings.RuleSets {
			if _, kept := st.RuleSetByName(old.Name); kept {
				continue
			}
			refs, err := s.st.RuleSetRefs(ctx, old.Name)
			if err != nil {
				s.writeStoreErr(w, err)
				return
			}
			if len(refs) > 0 {
				label := old.Label
				if label == "" {
					label = old.Name
				}
				writeCode(w, http.StatusConflict, "rule_set_in_use",
					fmt.Sprintf("规则集 %s 正在被 %s 使用", label, strings.Join(refs, "、")),
					map[string]any{"ruleSet": old.Name, "refs": refs})
				return
			}
		}
	}
	in.Settings = st
	problems := validateSettingsExtra(st)
	if problems == nil {
		problems = s.fullCheck(ctx, in)
	}
	if len(problems) > 0 {
		writeProblems(w, "设置校验失败", problems)
		return
	}
	if err := s.st.SaveSettings(ctx, st); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.setTrustedProxies(saved.TrustedProxies)
	apply := s.applyLocked(ctx, "修改全局设置")
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved, "apply": apply})
}

func (s *Server) handleConfigCurrent(w http.ResponseWriter, r *http.Request) {
	in, err := s.snapshot(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	cfg, err := compiler.Compile(in)
	if err != nil {
		var ve *compiler.ValidationError
		if errors.As(err, &ve) {
			writeProblems(w, "当前配置无效", ve.Problems)
			return
		}
		writeProblems(w, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"config": redactRelayPasswords(string(cfg))})
}

func (s *Server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	vs, err := s.st.ListConfigVersions(r.Context(), 50)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if vs == nil {
		vs = []model.ConfigVersion{}
	}
	for i := range vs {
		vs[i].Config = ""
		markHeld(&vs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
}

func (s *Server) handleGetVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.st.GetConfigVersion(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	v.Config = redactRelayPasswords(v.Config)
	markHeld(&v)
	writeJSON(w, http.StatusOK, map[string]any{"version": v})
}

// handleApply restarts sing-box even when the config did not change: that is
// what the user asks for here.
func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets.forgetFailures()
	writeJSON(w, http.StatusOK, map[string]any{"apply": s.applyVia(ctxNoCancel(r), "手动重新应用", s.rt.Reapply)})
}
