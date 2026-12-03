package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// 模拟请求 (v0.11): POST /api/simulate evaluates up to maxSimTargets
// targets for one device like the rule tester, but expands geosite / geoip
// / remote user rule sets (downloaded and decompiled through the same cache
// as the subscription rule sets) and, for a 旁路由 connection, resolves a
// domain target so IP conditions can match. Each result carries the trace
// of evaluated rules for the flow diagram.

const (
	maxSimTargets  = 8 // one fixed categorical hue per target in the flow diagram
	simTimeout     = 25 * time.Second
	simDNSTimeout  = 3 * time.Second
	simParallelism = 4
	// simFetchTimeout bounds a detached rule-set download + decompile.
	simFetchTimeout = 3 * time.Minute
)

var reSimSetName = regexp.MustCompile(`^[a-z0-9!@_][a-z0-9!@._-]{0,63}$`)

type simulateBody struct {
	DeviceID int64    `json:"deviceId"`
	Targets  []string `json:"targets"`
	Via      string   `json:"via"` // "" | proxy | gateway
}

// simResult is one target's verdict.
type simResult struct {
	Target   string `json:"target"`
	DNSError string `json:"dnsError,omitempty"`
	compiler.ExplainResult
}

// simSet is a converted rule set, keyed by its cache file's mtime.
type simSet struct {
	path  string
	mod   time.Time
	rules []compiler.SetRule
}

func (s *Server) handleSimulate(w http.ResponseWriter, r *http.Request) {
	var b simulateBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	var targets []string
	for _, t := range b.Targets {
		if t = strings.TrimSpace(t); t != "" {
			targets = append(targets, t)
		}
	}
	var problems []string
	switch {
	case len(targets) == 0:
		problems = append(problems, "请输入要模拟的网址、域名或 IP")
	case len(targets) > maxSimTargets:
		problems = append(problems, "一次最多模拟 8 个目标")
	}
	for _, t := range targets {
		if len(t) > 2048 {
			problems = append(problems, "网址太长")
			break
		}
	}
	if b.Via != "" && b.Via != "proxy" && b.Via != "gateway" {
		problems = append(problems, "via 只能是 proxy 或 gateway")
	}
	if b.DeviceID <= 0 {
		problems = append(problems, "请选择设备")
	}
	if len(problems) > 0 {
		writeProblems(w, "参数不对", problems)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), simTimeout)
	defer cancel()
	d, err := s.st.GetDevice(ctx, b.DeviceID)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	switch b.Via {
	case "proxy":
		if !d.ProxyAccess() {
			writeProblems(w, "这台设备只走旁路由，不能按代理端口模拟", nil)
			return
		}
	case "gateway":
		if !d.GatewayIdentified() {
			writeProblems(w, "这台设备没有填 IP / MAC，旁路由认不出它，不能按旁路由模拟", nil)
			return
		}
	}
	nodes, global, err := s.layerInputs(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	via := b.Via
	if via == "" {
		via = "proxy"
		if !d.ProxyAccess() {
			via = "gateway"
		}
	}
	resolver := func(kind compiler.SetKind, name string) ([]compiler.SetRule, error) {
		return s.simSetRules(ctx, st, kind, name)
	}

	results := make([]simResult, len(targets))
	sem := make(chan struct{}, simParallelism)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			opts := compiler.SimulateOptions{RuleSets: st.RuleSets, Via: via, Sets: resolver, Trace: true}
			res := simResult{Target: t}
			if host, isIP := compiler.TargetHost(t); via == "gateway" && !isIP && host != "" {
				ip, err := simResolve(ctx, host)
				if err != nil {
					res.DNSError = err.Error()
				} else {
					opts.ResolvedIP = ip
				}
			}
			res.ExplainResult = compiler.Simulate(d, nodes, global, opts, t)
			results[i] = res
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{
		"via":     via,
		"device":  map[string]any{"id": d.ID, "name": d.Name, "access": d.Access, "gateway": d.GatewayIdentified()},
		"results": results,
	})
}

// simResolve resolves host with the server's resolver: the first IPv4
// address (what most clients dial), else the first address.
func simResolve(ctx context.Context, host string) (netip.Addr, error) {
	cctx, cancel := context.WithTimeout(ctx, simDNSTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(cctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			return netip.Addr{}, errors.New("域名不存在（DNS 查不到）")
		}
		return netip.Addr{}, errors.New("DNS 解析失败，IP 类规则按无法判断处理")
	}
	for _, a := range addrs {
		if a.Unmap().Is4() {
			return a.Unmap(), nil
		}
	}
	return addrs[0].Unmap(), nil
}

// simFetch is one in-flight rule-set download + conversion, shared by every
// request waiting for the same file.
type simFetch struct {
	done  chan struct{}
	rules []compiler.SetRule
	err   error
}

// simSetRules returns a rule set converted for the evaluator, reusing the
// subscription rule-set cache (download + `sing-box rule-set decompile`).
// The download runs detached from the request (up to simFetchTimeout) so a
// slow first download still fills the cache when this request gives up.
func (s *Server) simSetRules(ctx context.Context, st model.Settings, kind compiler.SetKind, name string) ([]compiler.SetRule, error) {
	if !reSimSetName.MatchString(name) {
		return nil, errors.New("规则集名称无效")
	}
	file := string(kind) + "-" + name
	local := s.lists != nil && s.lists.Has(file)
	cache := s.rulesetCache(st, file)
	if local {
		cache = s.lists.Path(file)
	}
	if fi, err := os.Stat(cache); err == nil && (local || time.Since(fi.ModTime()) < rulesetTTL) {
		if v, ok := s.simSets.Load(file); ok && v.(*simSet).path == cache && v.(*simSet).mod.Equal(fi.ModTime()) {
			return v.(*simSet).rules, nil
		}
	}
	s.simFetchMu.Lock()
	f, running := s.simFetching[file]
	if !running {
		if s.simFetching == nil {
			s.simFetching = map[string]*simFetch{}
		}
		f = &simFetch{done: make(chan struct{})}
		s.simFetching[file] = f
		go func() {
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), simFetchTimeout)
			defer cancel()
			src, err := s.rulesetSource(dctx, st, file)
			if err == nil {
				set := &simSet{path: cache, rules: convertSetRules(src.Rules)}
				if fi, serr := os.Stat(cache); serr == nil {
					set.mod = fi.ModTime()
				}
				s.simSets.Store(file, set)
				f.rules = set.rules
			}
			f.err = err
			s.simFetchMu.Lock()
			delete(s.simFetching, file)
			s.simFetchMu.Unlock()
			close(f.done)
		}()
	}
	s.simFetchMu.Unlock()
	select {
	case <-f.done:
		return f.rules, f.err
	case <-ctx.Done():
		return nil, errors.New("规则集还在下载，稍后再模拟一次")
	}
}

// explainLocal is the rule tester: like 模拟请求 it opens the sets this
// machine already has (built-in categories, bundled lists), but it never
// downloads anything.
func (s *Server) explainLocal(ctx context.Context, d model.Device, nodes []model.Node, global []model.Rule, st model.Settings, target string) compiler.ExplainResult {
	return compiler.ExplainWithSets(d, nodes, global, st.RuleSets, func(kind compiler.SetKind, name string) ([]compiler.SetRule, error) {
		if s.lists == nil || !s.lists.Has(string(kind)+"-"+name) {
			return nil, errors.New("规则集内容在网上")
		}
		return s.simSetRules(ctx, st, kind, name)
	}, target)
}

// convertSetRules turns headless rules into evaluator rules. A rule with
// fields the evaluator does not model, or with none at all, is opaque.
func convertSetRules(in []subscribe.HeadlessRule) []compiler.SetRule {
	out := make([]compiler.SetRule, 0, len(in))
	for _, h := range in {
		m, ok := headlessMatch(h)
		out = append(out, compiler.SetRule{Match: m, Opaque: !ok})
	}
	return out
}

func headlessMatch(h subscribe.HeadlessRule) (model.RuleMatch, bool) {
	if len(h.Other) > 0 {
		return model.RuleMatch{}, false
	}
	var m model.RuleMatch
	if h.Type == "logical" {
		mode := h.Mode
		if mode != model.LogicalAnd && mode != model.LogicalOr {
			return m, false
		}
		lg := &model.LogicalMatch{Mode: mode}
		for _, c := range h.Rules {
			cm, ok := headlessMatch(c)
			if !ok {
				return m, false
			}
			lg.Rules = append(lg.Rules, cm)
		}
		if len(lg.Rules) == 0 {
			return m, false
		}
		m.Logical, m.Invert = lg, h.Invert
		return m, true
	}
	if h.Type != "" && h.Type != "default" {
		return m, false
	}
	m.Domain = lowerAll(h.Domain)
	m.DomainSuffix = lowerAll(h.DomainSuffix)
	m.DomainKeyword = lowerAll(h.DomainKeyword)
	m.DomainRegex = h.DomainRegex
	m.IPCIDR = h.IPCIDR
	m.Port = []int(h.Port)
	m.Invert = h.Invert
	if m.IsEmpty() {
		return m, false
	}
	return m, true
}

func lowerAll(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = strings.ToLower(v)
	}
	return out
}
