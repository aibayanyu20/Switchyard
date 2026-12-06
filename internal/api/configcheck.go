package api

// v0.19 配置拓扑 + 风险体检: GET /api/config-graph, GET /api/config-check
// and POST /api/config-check/apply (docs/API.md "配置体检 (v0.19)"). The
// checks themselves live in internal/configcheck (pure); this file loads
// their input.

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/configcheck"
	"switchyard/internal/extsub"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// extSources are the enabled external subscriptions that import rules, as
// a subscriber with 外部订阅 gets them (rules mapped to our targets).
func (s *Server) extSources(ctx context.Context, subs []model.ExternalSub) ([]subscribe.ExtSource, error) {
	var out []subscribe.ExtSource
	for _, e := range subs {
		if !e.Enabled || !e.ImportRules {
			continue
		}
		rules, err := s.st.ExtRules(ctx, e.ID)
		if err != nil {
			return nil, err
		}
		groups, err := s.st.ExtGroups(ctx, e.ID)
		if err != nil {
			return nil, err
		}
		self := subscribe.ExtTarget(e.ID)
		src := subscribe.ExtSource{ID: e.ID, Name: e.Name, Final: extsub.TargetOf(e.FinalGroup, groups, self)}
		for _, m := range extsub.Resolve(rules, groups, self) {
			src.Rules = append(src.Rules, subscribe.Rule{Match: m.Match, Target: m.Target, Note: m.Raw})
		}
		out = append(out, src)
	}
	return out, nil
}

// extProfiles is the set of rule profiles some subscriber gets with
// 外部订阅 (IncludeExternal): only those subscriptions carry the external
// rule layers, so only those profiles are checked with them.
func (s *Server) extProfiles(ctx context.Context) (map[int64]bool, error) {
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, x := range subs {
		if x.IncludeExternal && x.RuleProfileID != nil {
			out[*x.RuleProfileID] = true
		}
	}
	return out, nil
}

// mergedProfile is a rule profile's rule list as subscriptions get it
// (前置 / profile / 后置 / external layers, KeepIndex) and its final.
func mergedProfile(prof model.RuleProfile, global []model.Rule, byID map[int64]model.Node, ext []subscribe.ExtSource) configcheck.Profile {
	mi := subscribe.MergeInput{KeepIndex: true, Ext: ext, Final: prof.FinalTarget}
	for i, ru := range prof.Rules {
		if ru.Enabled {
			mi.Profile = append(mi.Profile, subscribe.Rule{Index: i, Match: ru.Match, Target: ru.Target, Note: ru.Note})
		}
	}
	if prof.InheritGlobal {
		mi.Pre, mi.Post = profileGlobalLayers(global, prof.ExcludeGlobal, byID)
	}
	rules, final := subscribe.Merge(mi)
	return configcheck.Profile{Profile: prof, Rules: rules, Final: final}
}

// checkInput loads everything configcheck reads. It is fast: no network,
// one compile of the current state when the gateway is on.
func (s *Server) checkInput(ctx context.Context) (configcheck.Input, error) {
	var in configcheck.Input
	cin, err := s.snapshot(ctx)
	if err != nil {
		return in, err
	}
	in.Settings, in.Nodes, in.Devices, in.GlobalRules, in.Relays = cin.Settings, cin.Nodes, cin.Devices, cin.GlobalRules, cin.Relays
	in.IPOnlySets = compiler.IPOnlyRuleSets(cin)
	if in.ExtSubs, err = s.st.ListExternalSubs(ctx); err != nil {
		return in, err
	}
	profs, err := s.st.ListRuleProfiles(ctx)
	if err != nil {
		return in, err
	}
	if len(profs) > 0 {
		ext, err := s.extSources(ctx, in.ExtSubs)
		if err != nil {
			return in, err
		}
		withExt, err := s.extProfiles(ctx)
		if err != nil {
			return in, err
		}
		byID := map[int64]model.Node{}
		for _, n := range in.Nodes {
			byID[n.ID] = n
		}
		for _, p := range profs {
			if p.Private() {
				// v0.32: never in a subscription; its rules are checked
				// through the owner's device subject
				continue
			}
			var pe []subscribe.ExtSource
			if withExt[p.ID] {
				pe = ext
			}
			in.Profiles = append(in.Profiles, mergedProfile(p, in.GlobalRules, byID, pe))
		}
	}
	for _, g := range s.fo.snapshot() {
		gs := configcheck.GroupState{Members: g.Members, Fastest: g.Fastest, AllDown: g.AllDown, Active: g.Active,
			Health: map[model.OutboundRef]string{}}
		for _, h := range g.Health {
			gs.Health[h.Ref] = h.State
		}
		in.Failover = append(in.Failover, gs)
	}
	g := in.Settings.Gateway
	if g.Enabled {
		active, _, lan := s.gw.get()
		info := s.host.detectLAN(g)
		if !active || len(lan) == 0 {
			lan = info.cidrs
		}
		in.Gateway = configcheck.GatewayState{Active: active, IPv6Warn: info.global6, LANCIDRs: maskCIDRs(lan)}
		// the DNS mirror check reads the config the gateway would run
		cin.Gateway = compiler.GatewayInput{Active: true, LANCIDRs: lan}
		if cfg, err := compiler.Compile(cin); err == nil {
			in.GatewayConfig = cfg
		}
	}
	return in, nil
}

// maskCIDRs canonicalises CIDRs the way the compiler emits them.
func maskCIDRs(list []string) []string {
	out := []string{}
	for _, c := range list {
		if p, err := netip.ParsePrefix(c); err == nil {
			out = append(out, p.Masked().String())
		}
	}
	return out
}

// configCheckPayload is GET /api/config-check.
type configCheckPayload struct {
	Findings  []configcheck.Finding `json:"findings"`
	Summary   configcheck.Summary   `json:"summary"`
	CheckedAt time.Time             `json:"checkedAt"`
	// Apply (POST /api/config-check/apply only): the config apply the
	// setting triggered, when it needs one.
	Apply *ApplyResult `json:"apply,omitempty"`
}

func (s *Server) configCheck(ctx context.Context) (configCheckPayload, error) {
	in, err := s.checkInput(ctx)
	if err != nil {
		return configCheckPayload{}, err
	}
	fs := configcheck.Run(in)
	return configCheckPayload{Findings: fs, Summary: configcheck.Summarize(fs), CheckedAt: s.now().UTC()}, nil
}

func (s *Server) handleConfigCheck(w http.ResponseWriter, r *http.Request) {
	p, err := s.configCheck(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// GET /api/config-graph?device=<id> | ?unknown=1 | ?profile=<id>
func (s *Server) handleConfigGraph(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, id := "", int64(0)
	parse := func(v string) bool {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return false
		}
		id = n
		return true
	}
	switch {
	case q.Get("device") != "":
		kind = configcheck.GraphDevice
		if !parse(q.Get("device")) {
			writeError(w, http.StatusBadRequest, "device 参数无效")
			return
		}
	case q.Get("profile") != "":
		kind = configcheck.GraphProfile
		if !parse(q.Get("profile")) {
			writeError(w, http.StatusBadRequest, "profile 参数无效")
			return
		}
		// v0.32: a device's private copy has no subscription view
		if p, err := s.st.GetRuleProfile(r.Context(), id); err == nil && p.Private() {
			writeError(w, http.StatusNotFound, fmt.Sprintf("这是设备「%s」专用的规则方案，请在这台设备的规则走向里查看", p.OwnerDeviceName))
			return
		}
	case q.Get("unknown") != "":
		kind = configcheck.GraphUnknown
	default:
		writeError(w, http.StatusBadRequest, "请指定 device、unknown 或 profile")
		return
	}
	in, err := s.checkInput(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	g, ok := configcheck.Graph(in, kind, id)
	if !ok {
		msg := "找不到这个设备"
		switch kind {
		case configcheck.GraphProfile:
			msg = "找不到这个规则方案"
		case configcheck.GraphUnknown:
			msg = "旁路由没有开启，或其他设备（没登记的）被拦截：没有可看的规则"
		}
		writeError(w, http.StatusNotFound, msg)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// POST /api/config-check/apply {action, id}: turn on a setting a finding
// recommends, through the same validation / save / apply path as the
// normal settings page, and return the new check.
func (s *Server) handleConfigCheckApply(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Action string `json:"action"`
		ID     int64  `json:"id"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	var apply *ApplyResult
	switch b.Action {
	case configcheck.ActionProfileGeoIPNoResolve:
		if b.ID <= 0 {
			writeError(w, http.StatusBadRequest, "缺少规则方案 id")
			return
		}
		s.mu.Lock()
		p, err := s.st.GetRuleProfile(ctx, b.ID)
		if err == nil && p.Private() { // v0.32: subscriptions only
			s.mu.Unlock()
			writeError(w, http.StatusBadRequest, "设备专用的规则方案不用这个设置")
			return
		}
		if err == nil && !p.GeoIPNoResolve {
			p.GeoIPNoResolve = true
			_, err = s.st.SaveRuleProfile(ctx, p)
		}
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
	case configcheck.ActionGatewayDNSIPv4Only:
		s.mu.Lock()
		res, problems, err := s.enableDNSIPv4Only(ctx)
		s.mu.Unlock()
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if len(problems) > 0 {
			writeProblems(w, "旁路由设置校验失败", problems)
			return
		}
		apply = res
	default:
		writeError(w, http.StatusBadRequest, "不支持的操作")
		return
	}
	p, err := s.configCheck(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	p.Apply = apply
	writeJSON(w, http.StatusOK, p)
}

// enableDNSIPv4Only turns on GatewaySettings.DNSIPv4Only like PUT
// /api/gateway/settings does (validate, save, apply). s.mu must be held.
// It returns nil, nil, nil when the setting is already on.
func (s *Server) enableDNSIPv4Only(ctx context.Context) (*ApplyResult, []string, error) {
	in, err := s.snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	g := in.Settings.Gateway
	if g.DNSIPv4Only {
		return nil, nil, nil
	}
	g.DNSIPv4Only = true
	nodes := make(map[int64]model.Node, len(in.Nodes))
	for _, n := range in.Nodes {
		nodes[n.ID] = n
	}
	if problems := s.validateGatewaySettings(&g, in.Devices, nodes, in.Relays); len(problems) > 0 {
		return nil, problems, nil
	}
	st := in.Settings
	st.Gateway = g
	if err := s.st.SaveSettings(ctx, st); err != nil {
		return nil, nil, err
	}
	s.gw.clearDNSFallbackBad()
	res := s.applyLocked(ctx, "开启旁路由只返回 IPv4 地址")
	return &res, nil, nil
}
