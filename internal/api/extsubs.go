package api

// v0.10 外部订阅 (plan §7): persistent third-party subscriptions refreshed
// on a timer; their nodes are owned by the subscription and their rules
// always rank after ours.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"switchyard/internal/compiler"
	"switchyard/internal/extsub"
	"switchyard/internal/model"
	"switchyard/internal/store"
	"switchyard/internal/subscribe"
)

const (
	aadExtURL           = "switchyard-external-subscription"
	minExtInterval      = 60
	maxExtInterval      = 7 * 24 * 60
	extCheckEvery       = time.Minute
	maxProviderDownload = 8 << 20
	// provider stage of one refresh: total bytes and wall time
	maxProviderTotal   = maxProviderDownload * 4
	providerStageLimit = 2 * time.Minute
)

// maskURL hides the secret parts of a subscription URL.
func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "…"
	}
	p := u.Path
	if len(p) > 12 {
		p = p[:8] + "…"
	}
	q := ""
	if u.RawQuery != "" {
		q = "?…"
	}
	return u.Scheme + "://" + u.Host + p + q
}

func (s *Server) extURL(e model.ExternalSub) (string, error) {
	b, err := s.sealer.OpenBytes(aadExtURL, e.URLSealed)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type extBody struct {
	Name        *string `json:"name"`
	URL         *string `json:"url"`
	UA          *string `json:"ua"`
	IntervalMin *int    `json:"intervalMin"`
	Enabled     *bool   `json:"enabled"`
	ImportRules *bool   `json:"importRules"`
	ApplyLocal  *bool   `json:"applyLocal"`
	// absent = keep, null / 0 = direct, N = that server (parseRelayIDField)
	FetchServerID json.RawMessage `json:"fetchServerId"`
	NodesRelayID  json.RawMessage `json:"nodesRelayId"`
}

func (b extBody) apply(e *model.ExternalSub, s *Server) []string {
	var p []string
	if id, set, bad := parseRelayIDField(b.FetchServerID); bad != "" {
		p = append(p, "fetchServerId 必须是服务器 id 或 null")
	} else if set {
		e.FetchServerID = id
	}
	if id, set, bad := parseRelayIDField(b.NodesRelayID); bad != "" {
		p = append(p, "nodesRelayId 必须是中转机 id 或 null")
	} else if set {
		e.NodesRelayID = id
	}
	if b.Name != nil {
		n := strings.TrimSpace(*b.Name)
		if n == "" || utf8.RuneCountInString(n) > 64 || strings.ContainsAny(n, ",=\r\n\t") {
			p = append(p, "名称不能为空，最多 64 个字符，不能包含逗号和等号")
		}
		e.Name = n
	}
	if b.URL != nil {
		u, err := validSubURL(*b.URL)
		if err != nil {
			p = append(p, err.Error())
		} else {
			sealed, err := s.sealer.SealBytes(aadExtURL, []byte(u.String()))
			if err != nil {
				p = append(p, err.Error())
			}
			e.URLSealed, e.URLHint = sealed, maskURL(u.String())
		}
	}
	if b.UA != nil {
		if *b.UA != "" && !validUA(*b.UA) {
			p = append(p, "User-Agent 无效")
		}
		e.UA = *b.UA
	}
	if b.IntervalMin != nil {
		if *b.IntervalMin < minExtInterval || *b.IntervalMin > maxExtInterval {
			p = append(p, fmt.Sprintf("更新间隔必须在 %d-%d 分钟之间", minExtInterval, maxExtInterval))
		}
		e.IntervalMin = *b.IntervalMin
	}
	if b.Enabled != nil {
		e.Enabled = *b.Enabled
	}
	if b.ImportRules != nil {
		e.ImportRules = *b.ImportRules
	}
	if b.ApplyLocal != nil {
		e.ApplyLocal = *b.ApplyLocal
	}
	return p
}

// extViaProblems validates the 下载订阅经由 / 节点经由中转机 choices the
// request sets (unchanged ones are not re-checked: a server that lost its
// credentials later must not block renaming the subscription).
func (s *Server) extViaProblems(ctx context.Context, b extBody, e model.ExternalSub) ([]string, error) {
	var p []string
	if b.FetchServerID != nil && e.FetchServerID != nil {
		_, msg, err := s.fetchServerProblem(ctx, *e.FetchServerID)
		if err != nil {
			return nil, err
		}
		if msg != "" {
			p = append(p, msg)
		}
	}
	if b.NodesRelayID != nil && e.NodesRelayID != nil {
		msg, err := s.nodesRelayProblem(ctx, *e.NodesRelayID)
		if err != nil {
			return nil, err
		}
		if msg != "" {
			p = append(p, msg)
		}
	}
	return p, nil
}

// nodesRelayProblem checks a 节点经由中转机 choice: the server exists and
// has the relay role ("" = fine).
func (s *Server) nodesRelayProblem(ctx context.Context, id int64) (string, error) {
	rl, err := s.st.GetRelay(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Sprintf("节点经由的中转机 %d 不存在", id), nil
	}
	if err != nil {
		return "", err
	}
	if !rl.HasRelayRole() {
		return fmt.Sprintf("服务器 %s 没有开启「中转」功能，节点不能经由它", rl.Name), nil
	}
	return "", nil
}

func (s *Server) handleListExternalSubs(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.ListExternalSubs(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) handleGetExternalSub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	e, err := s.st.GetExternalSub(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	groups, _ := s.st.ExtGroups(r.Context(), id)
	providers, _ := s.st.ExtProviders(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{"subscription": e, "groups": groups, "providers": providers})
}

func (s *Server) handleCreateExternalSub(w http.ResponseWriter, r *http.Request) {
	var b extBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	e := model.ExternalSub{IntervalMin: 720, Enabled: true, ImportRules: true, ApplyLocal: true}
	p := b.apply(&e, s)
	if b.URL == nil {
		p = append(p, "请填写订阅地址")
	}
	if b.Name == nil || e.Name == "" {
		p = append(p, "请填写名称")
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock() // checked and saved together (a server delete cannot slip in)
	vp, err := s.extViaProblems(ctx, b, e)
	if err != nil {
		s.mu.Unlock()
		s.writeStoreErr(w, err)
		return
	}
	if p = append(p, vp...); len(p) > 0 {
		s.mu.Unlock()
		writeProblems(w, "外部订阅无效", p)
		return
	}
	saved, err := s.st.SaveExternalSub(ctx, e)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// first refresh right away (the response carries its outcome)
	res, rerr := s.refreshExternal(ctx, saved.ID)
	saved, _ = s.st.GetExternalSub(ctx, saved.ID)
	out := map[string]any{"subscription": saved, "result": res}
	if rerr != nil {
		out["error"] = rerr.Error()
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleUpdateExternalSub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b extBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	e, err := s.st.GetExternalSub(ctx, id)
	if err != nil {
		s.mu.Unlock()
		s.writeStoreErr(w, err)
		return
	}
	e.URLSealed = nil
	p := b.apply(&e, s)
	vp, err := s.extViaProblems(ctx, b, e)
	if err != nil {
		s.mu.Unlock()
		s.writeStoreErr(w, err)
		return
	}
	if p = append(p, vp...); len(p) > 0 {
		s.mu.Unlock()
		writeProblems(w, "外部订阅无效", p)
		return
	}
	saved, err := s.st.SaveExternalSub(ctx, e)
	var apply ApplyResult
	if err == nil {
		apply = s.applyLocked(ctx, "修改外部订阅 "+saved.Name)
	}
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if b.URL != nil {
		_, _ = s.refreshExternal(ctx, id)
		saved, _ = s.st.GetExternalSub(ctx, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": saved, "apply": apply})
}

func (s *Server) handleDeleteExternalSub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	kept, err := s.st.DeleteExternalSub(ctx, id)
	var apply ApplyResult
	if err == nil {
		apply = s.applyLocked(ctx, "删除外部订阅")
	}
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if kept == nil {
		kept = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"keptNodes": kept, "apply": apply})
}

func (s *Server) handleOrderExternalSubs(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	err := s.st.SetExternalOrder(ctx, b.IDs)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.handleListExternalSubs(w, r)
}

func (s *Server) handleRefreshExternalSub(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := ctxNoCancel(r)
	res, err := s.refreshExternal(ctx, id)
	e, gerr := s.st.GetExternalSub(ctx, id)
	if gerr != nil {
		s.writeStoreErr(w, gerr)
		return
	}
	out := map[string]any{"subscription": e, "result": res}
	if err != nil {
		out["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleExternalSubRules(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	rules, err := s.st.ExtRules(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	groups, _ := s.st.ExtGroups(r.Context(), id)
	t := map[string]string{}
	for _, g := range groups {
		t[g.Name] = g.Target
	}
	type ruleView struct {
		model.ExtRule
		Target string `json:"target"`
	}
	out := make([]ruleView, 0, len(rules))
	self := subscribe.ExtTarget(id)
	for _, x := range rules {
		v := ruleView{ExtRule: x, Target: extsub.TargetOf(x.Group, groups, self)}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out, "groups": groups})
}

func (s *Server) handleExternalSubGroups(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Targets map[string]string `json:"targets"` // their group → target ("" = automatic)
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	for n, t := range b.Targets {
		// a custom group (v0.17) belongs to one rule profile: never a target here
		if _, isGroup := subscribe.GroupID(t); t != "" && (!subscribe.ValidTarget(t) || isGroup) {
			writeProblems(w, fmt.Sprintf("策略组 %s 的出口 %q 无效", n, t), nil)
			return
		}
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	err := s.st.SetExtGroupTargets(ctx, id, b.Targets)
	var apply ApplyResult
	if err == nil {
		apply = s.applyLocked(ctx, "修改外部订阅的策略组对照")
	}
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	groups, _ := s.st.ExtGroups(ctx, id)
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups, "apply": apply})
}

const msgProviderHost = "规则集下载地址不能是本机或链路本地地址"

// fetchProvider downloads one rule provider of an external subscription.
// Every connection (redirects and DNS names included) is checked against
// compiler.PublicRuleSetHost on the dialed IP; a blocked dial is cancelled
// and never returns a connection, so no request is sent (at most a SYN).
func fetchProvider(ctx context.Context, u *url.URL, ua string) (string, error) {
	return fetchProviderVia(ctx, u, ua, fetchVia{})
}

// fetchProviderVia is fetchProvider connecting with via. Through a server
// the trace hook does not run (no local dial), so publicOnlyDial checks
// the locally resolved addresses instead and dials the checked IP.
func fetchProviderVia(ctx context.Context, u *url.URL, ua string, via fetchVia) (string, error) {
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var blocked atomic.Bool
	if via.dial != nil {
		via.dial = publicOnlyDial(via.dial, &blocked)
	} else {
		fctx = httptrace.WithClientTrace(fctx, &httptrace.ClientTrace{
			ConnectStart: func(_, addr string) {
				h, _, err := net.SplitHostPort(addr)
				if err != nil {
					h = addr
				}
				if !compiler.PublicRuleSetHost(h) {
					blocked.Store(true)
					cancel() // the dial fails once its context is done
				}
			},
		})
	}
	b, _, err := fetchSubscriptionVia(fctx, u, ua, via)
	if blocked.Load() {
		return "", errors.New(msgProviderHost)
	}
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			return "", errors.New(fe.msg)
		}
		return "", err
	}
	return b, nil
}

// refreshExternal downloads, parses and stores subscription id, then
// applies the local config.
func (s *Server) refreshExternal(ctx context.Context, id int64) (model.ExtRefreshResult, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	var res model.ExtRefreshResult
	e, err := s.st.GetExternalSub(ctx, id)
	if err != nil {
		return res, err
	}
	fail := func(err error) (model.ExtRefreshResult, error) {
		msg := err.Error()
		var fe *fetchError
		if errors.As(err, &fe) {
			msg = fe.msg
		}
		_ = s.st.RecordExtFailure(ctx, id, msg)
		_ = s.st.RaiseAlert(ctx, "ext_failed", extRef(id), model.AlertWarn, fmt.Sprintf("外部订阅「%s」更新失败：%s", e.Name, msg))
		return res, errors.New(msg)
	}
	raw, err := s.extURL(e)
	if err != nil {
		return fail(err)
	}
	u, err := validSubURL(raw)
	if err != nil {
		return fail(err)
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return res, err
	}
	ua := e.UA
	if ua == "" {
		ua = st.SubscriptionUA
	}
	// 下载订阅经由: one tunnel serves the subscription and its providers;
	// a broken tunnel fails the refresh (never a silent direct download)
	via, closer, err := s.openFetchVia(ctx, e.FetchServerID)
	if err != nil {
		return fail(err)
	}
	defer closer.Close()
	body, info, err := fetchSubscriptionVia(ctx, u, ua, via)
	if err != nil {
		return fail(err)
	}
	// Rule-provider URLs come from the third-party content: bound the
	// stage (time, bytes) and keep them off loopback / link-local hosts
	// like the user's own rule sets (compiler.PublicRuleSetHost).
	pctx, pcancel := context.WithTimeout(ctx, providerStageLimit)
	defer pcancel()
	provTotal := 0
	fetch := func(pu string) (string, error) {
		pu2, err := validSubURL(pu)
		if err != nil {
			return "", err
		}
		if !compiler.PublicRuleSetHost(pu2.Hostname()) {
			return "", errors.New(msgProviderHost)
		}
		if pctx.Err() != nil {
			return "", errors.New("规则集下载总时间超过 2 分钟，未下载")
		}
		if provTotal >= maxProviderTotal {
			return "", fmt.Errorf("规则集总大小超过 %d MB，未下载", maxProviderTotal>>20)
		}
		b, err := fetchProviderVia(pctx, pu2, ua, via)
		if err != nil {
			return "", err
		}
		if provTotal += len(b); provTotal > maxProviderTotal {
			return "", fmt.Errorf("规则集总大小超过 %d MB，未下载", maxProviderTotal>>20)
		}
		return b, nil
	}
	if !e.ImportRules {
		fetch = nil
	}
	parsed, err := extsub.Parse(body, id, fetch)
	if err != nil {
		return fail(err)
	}
	// every converted rule must be acceptable to the local compiler, or one
	// bad line could break the whole local config
	for i := range parsed.Rules {
		x := &parsed.Rules[i]
		if x.Match == nil {
			continue
		}
		if p := compiler.ValidateMatch(*x.Match, nil); len(p) > 0 {
			x.Match = nil
			x.Warning = "转换后无法使用：" + p[0]
		}
	}
	ref := model.ExtRefresh{Nodes: parsed.Nodes, Groups: parsed.Groups, Providers: parsed.Providers, FinalGroup: parsed.FinalGroup}
	if e.ImportRules {
		ref.Rules = parsed.Rules
	}
	if info.Total > 0 || info.Upload > 0 || info.Download > 0 || info.Expire > 0 {
		ref.Userinfo = &model.SubUserinfo{Upload: info.Upload, Download: info.Download, Total: info.Total, Expire: info.Expire}
	}
	s.mu.Lock()
	res, err = s.st.ApplyExtRefresh(ctx, id, ref)
	if err == nil {
		res.Warnings += len(parsed.NodeErrors)
		s.applyLocked(ctx, "更新外部订阅 "+e.Name)
	}
	s.mu.Unlock()
	if err != nil {
		return fail(err)
	}
	_ = s.st.ClearAlert(ctx, "ext_failed", extRef(id))
	s.checkExtUsage(ctx, e, ref.Userinfo)
	return res, nil
}

func extRef(id int64) string { return "ext:" + strconv.FormatInt(id, 10) }

// checkExtUsage raises / clears the provider-quota alerts.
func (s *Server) checkExtUsage(ctx context.Context, e model.ExternalSub, ui *model.SubUserinfo) {
	ref := extRef(e.ID)
	if ui == nil {
		_ = s.st.ClearAlert(ctx, "ext_low", ref)
		return
	}
	var why []string
	if ui.Total > 0 && float64(ui.Total-ui.Upload-ui.Download) < 0.1*float64(ui.Total) {
		why = append(why, fmt.Sprintf("流量只剩 %s", humanBytes(max(ui.Total-ui.Upload-ui.Download, 0))))
	}
	if ui.Expire > 0 {
		left := time.Until(time.Unix(ui.Expire, 0))
		if left < 7*24*time.Hour {
			if left <= 0 {
				why = append(why, "已到期")
			} else {
				why = append(why, fmt.Sprintf("%d 天后到期", int(left.Hours()/24)+1))
			}
		}
	}
	if len(why) == 0 {
		_ = s.st.ClearAlert(ctx, "ext_low", ref)
		return
	}
	_ = s.st.RaiseAlert(ctx, "ext_low", ref, model.AlertWarn, fmt.Sprintf("外部订阅「%s」%s", e.Name, strings.Join(why, "，")))
}

// RunExternalRefresh refreshes due external subscriptions until ctx ends.
func (s *Server) RunExternalRefresh(ctx context.Context) {
	t := time.NewTicker(extCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		subs, err := s.st.ListExternalSubs(ctx)
		if err != nil {
			continue
		}
		for _, e := range subs {
			if !e.Enabled {
				continue
			}
			last := e.LastFetchAt
			due := last == nil || s.now().Sub(*last) >= time.Duration(e.IntervalMin)*time.Minute
			// retry failures sooner (but not more often than every 10 minutes)
			if !due && e.LastError != "" && last != nil && s.now().Sub(*last) >= 10*time.Minute && (e.LastOKAt == nil || e.LastOKAt.Before(*last)) {
				due = s.now().Sub(*last) >= 30*time.Minute
			}
			if !due {
				continue
			}
			if _, err := s.refreshExternal(ctx, e.ID); err != nil {
				s.log.Info("external subscription refresh failed", "id", e.ID, "err", err)
			}
		}
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
