package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"switchyard/internal/compiler"
	"switchyard/internal/linkparse"
	"switchyard/internal/model"
)

const maxNodeName = model.MaxNodeName

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.st.ListNodes(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nonNilNodes(nodes)})
}

func nonNilNodes(n []model.Node) []model.Node {
	if n == nil {
		return []model.Node{}
	}
	return n
}

func nonNilLineErrs(e []linkparse.LineError) []linkparse.LineError {
	if e == nil {
		return []linkparse.LineError{}
	}
	return e
}

type importBody struct {
	Text   string `json:"text"`
	URL    string `json:"url"`
	Source string `json:"source"`
	// RelayID (v0.7): every imported node goes through this relay.
	RelayID *int64 `json:"relayId"`
	// FetchServerID: download the "url" through this server's SSH login
	// (下载订阅经由; 0 / absent = directly). It does not touch RelayID.
	FetchServerID *int64 `json:"fetchServerId"`
}

// importInput is a decoded parse/import request with the text to parse.
// sub is non-nil when the text was fetched from a subscription URL.
type importInput struct {
	text    string
	source  string
	sub     *subscriptionInfo
	relayID *int64
}

// decodeImport reads {"text"} or {"url"} (exactly one). For a URL it
// downloads the subscription; callers must not hold s.mu.
func (s *Server) decodeImport(w http.ResponseWriter, r *http.Request) (importInput, bool) {
	var b importBody
	var in importInput
	if !decodeJSON(w, r, maxImportBytes, &b) {
		return in, false
	}
	in.source = strings.TrimSpace(b.Source)
	if b.RelayID != nil && *b.RelayID > 0 {
		if _, err := s.st.GetRelay(r.Context(), *b.RelayID); err != nil {
			s.writeStoreErr(w, err)
			return in, false
		}
		in.relayID = b.RelayID
	}
	hasText, hasURL := strings.TrimSpace(b.Text) != "", strings.TrimSpace(b.URL) != ""
	switch {
	case hasText && hasURL:
		writeProblems(w, "text 和 url 只能填一个", nil)
		return in, false
	case !hasText && !hasURL:
		writeProblems(w, "导入内容为空", nil)
		return in, false
	case hasText:
		if len(b.Text) > maxImportText {
			writeError(w, http.StatusRequestEntityTooLarge, "导入内容超过 1 MB")
			return in, false
		}
		in.text = b.Text
		return in, true
	}
	if len(b.URL) > maxSubURLLen {
		writeProblems(w, "订阅地址过长", nil)
		return in, false
	}
	u, err := validSubURL(b.URL)
	if err != nil {
		writeProblems(w, err.Error(), nil)
		return in, false
	}
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return in, false
	}
	ua := st.SubscriptionUA
	if ua == "" {
		ua = model.DefaultSettings().SubscriptionUA
	}
	if b.FetchServerID != nil && *b.FetchServerID > 0 {
		_, msg, err := s.fetchServerProblem(r.Context(), *b.FetchServerID)
		if err != nil {
			s.writeStoreErr(w, err)
			return in, false
		}
		if msg != "" {
			writeProblems(w, msg, nil)
			return in, false
		}
	}
	via, closer, err := s.openFetchVia(r.Context(), b.FetchServerID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return in, false
	}
	defer closer.Close()
	text, info, err := fetchSubscriptionVia(r.Context(), u, ua, via)
	if err != nil {
		var fe *fetchError
		if errors.As(err, &fe) {
			writeError(w, fe.status, fe.msg)
		} else {
			writeError(w, http.StatusBadGateway, "订阅下载失败: "+err.Error())
		}
		return in, false
	}
	if strings.TrimSpace(text) == "" {
		writeProblems(w, "订阅内容为空", nil)
		return in, false
	}
	in.text, in.sub = text, &info
	if in.source == "" {
		in.source = truncRunes(u.Hostname(), maxNodeName)
	}
	return in, true
}

// withSub adds the "subscription" object to a response when present.
func withSub(m map[string]any, sub *subscriptionInfo) map[string]any {
	if sub != nil {
		m["subscription"] = sub
	}
	return m
}

func (s *Server) handleParseNodes(w http.ResponseWriter, r *http.Request) {
	b, ok := s.decodeImport(w, r)
	if !ok {
		return
	}
	nodes, errs := linkparse.Parse(b.text)
	for i := range nodes {
		nodes[i].Source = b.source
	}
	writeJSON(w, http.StatusOK, withSub(map[string]any{"nodes": nonNilNodes(nodes), "errors": nonNilLineErrs(errs)}, b.sub))
}

func (s *Server) handleImportNodes(w http.ResponseWriter, r *http.Request) {
	b, ok := s.decodeImport(w, r)
	if !ok {
		return
	}
	nodes, errs := linkparse.Parse(b.text)
	if !s.naiveOK() {
		kept := nodes[:0]
		for _, n := range nodes {
			if n.Protocol == "naive" {
				errs = append(errs, linkparse.LineError{Input: n.Name, Error: msgNaiveUnavailable})
				continue
			}
			kept = append(kept, n)
		}
		nodes = kept
	}
	if len(nodes) == 0 {
		problems := make([]string, 0, len(errs))
		for _, e := range errs {
			problems = append(problems, fmt.Sprintf("第 %d 行: %s", e.Line, e.Error))
		}
		if len(problems) == 0 {
			problems = nil
		}
		writeProblems(w, "没有解析到任何节点", problems)
		return
	}
	for i := range nodes {
		nodes[i].Source = b.source
		nodes[i].Enabled = true
		nodes[i].Name = truncRunes(strings.TrimSpace(nodes[i].Name), maxNodeName)
		nodes[i].RelayID = b.relayID
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	nodes, rejected, problems, err := s.vetImport(ctx, nodes)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "导入的节点未通过校验", problems)
		return
	}
	errs = append(errs, rejected...)
	if len(nodes) == 0 {
		ps := make([]string, 0, len(rejected))
		for _, e := range rejected {
			ps = append(ps, e.Input+": "+e.Error)
		}
		writeProblems(w, "没有可导入的节点", ps)
		return
	}
	saved, err := s.st.CreateNodes(ctx, nodes)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	src := b.source
	if src == "" {
		src = "手动"
	}
	apply := s.applyLocked(ctx, fmt.Sprintf("导入 %d 个节点（%s）", len(saved), src))
	writeJSON(w, http.StatusOK, withSub(map[string]any{"nodes": nonNilNodes(saved), "errors": nonNilLineErrs(errs), "apply": apply}, b.sub))
}

type nodeBody struct {
	Name     string          `json:"name"`
	Source   string          `json:"source"`
	Outbound json.RawMessage `json:"outbound"`
	Enabled  *bool           `json:"enabled"`
	// RelayID (v0.7): absent = keep the stored value (create: none);
	// null or 0 = clear; N = go through relay N.
	RelayID json.RawMessage `json:"relayId"`
}

// normalizeOutbound checks the outbound is a JSON object with a string
// "type" and strips any "tag".
func normalizeOutbound(raw json.RawMessage) (json.RawMessage, []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, []string{"outbound 必须是 JSON 对象"}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, []string{"outbound 不是合法 JSON 对象：" + err.Error()}
	}
	var typ string
	if err := json.Unmarshal(obj["type"], &typ); err != nil || strings.TrimSpace(typ) == "" {
		return nil, []string{`outbound 缺少字符串字段 "type"`}
	}
	if _, has := obj["tag"]; has {
		delete(obj, "tag")
		out, err := json.Marshal(obj)
		if err != nil {
			return nil, []string{err.Error()}
		}
		return out, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return nil, []string{err.Error()}
	}
	return buf.Bytes(), nil
}

// buildNode validates the body and returns a node (ID = id) or problems.
// stored is the existing node on update (nil on create).
func (s *Server) buildNode(ctx context.Context, b nodeBody, id int64, stored *model.Node) (model.Node, []string, error) {
	n := model.Node{ID: id, Source: strings.TrimSpace(b.Source), Enabled: true}
	if b.Enabled != nil {
		n.Enabled = *b.Enabled
	}
	if stored != nil {
		n.RelayID = stored.RelayID
	}
	if rid, set, problem := parseRelayIDField(b.RelayID); problem != "" {
		return n, []string{problem}, nil
	} else if set {
		n.RelayID = rid
	}
	out, problems := normalizeOutbound(b.Outbound)
	if problems != nil {
		return n, problems, nil
	}
	if p := forbiddenFieldProblems(out); p != nil {
		return n, p, nil
	}
	n.Outbound = out
	if err := n.SummarizeOutbound(); err != nil {
		return n, []string{err.Error()}, nil
	}
	if n.Protocol == "naive" && !s.naiveOK() {
		return n, []string{msgNaiveUnavailable}, nil
	}
	n.Name = strings.TrimSpace(b.Name)
	if n.Name == "" {
		n.Name = fmt.Sprintf("%s-%s:%d", n.Protocol, n.Server, n.Port)
	}
	if utf8.RuneCountInString(n.Name) > maxNodeName {
		problems = append(problems, fmt.Sprintf("节点名称最多 %d 个字符", maxNodeName))
	}
	if utf8.RuneCountInString(n.Source) > maxNodeName {
		problems = append(problems, fmt.Sprintf("来源最多 %d 个字符", maxNodeName))
	}
	if problems != nil {
		return n, problems, nil
	}

	// Compile a candidate: settings + all nodes with this one (forced
	// enabled so it is emitted) and no devices.
	in, err := s.snapshot(ctx)
	if err != nil {
		return n, nil, err
	}
	if n.RelayID != nil && !relayExists(in.Relays, *n.RelayID) {
		return n, []string{fmt.Sprintf("中转机 #%d 不存在", *n.RelayID)}, nil
	}
	cand := n
	cand.Enabled = true
	var maxID int64
	nodes := make([]model.Node, 0, len(in.Nodes)+1)
	for _, x := range in.Nodes {
		maxID = max(maxID, x.ID)
		if x.ID != id {
			nodes = append(nodes, x)
		}
	}
	if cand.ID == 0 {
		cand.ID = maxID + 1
	}
	in.Nodes = append(nodes, cand)
	in.Devices = nil
	return n, s.fullCheck(ctx, in), nil
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	var b nodeBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	n, problems, err := s.buildNode(ctx, b, 0, nil)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "节点校验失败", problems)
		return
	}
	saved, err := s.st.CreateNodes(ctx, []model.Node{n})
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "新增节点 "+saved[0].Name)
	writeJSON(w, http.StatusOK, map[string]any{"node": saved[0], "apply": apply})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b nodeBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	old, err := s.st.GetNode(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if old.ServerID != nil || old.ExtSubID != nil {
		s.updateGeneratedNode(w, ctx, old, b)
		return
	}
	n, problems, err := s.buildNode(ctx, b, id, &old)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "节点校验失败", problems)
		return
	}
	saved, err := s.st.UpdateNode(ctx, n)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "修改节点 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"node": saved, "apply": apply})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if n.ServerID != nil {
		writeCode(w, http.StatusConflict, "server_managed", s.serverManagedDeleteMsg(ctx, n), nil)
		return
	}
	if n.ExtSubID != nil {
		writeCode(w, http.StatusConflict, "ext_managed", fmt.Sprintf(msgExtManaged, n.ExtSubName), nil)
		return
	}
	// Same wording as the batch delete; the store re-checks atomically.
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if msg := nodeRefMessage(id, in.Devices, in.Nodes, in.GlobalRules, in.Settings); msg != "" {
		writeError(w, http.StatusConflict, msg)
		return
	}
	if err := s.st.DeleteNode(ctx, id); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "删除节点 "+n.Name)
	writeJSON(w, http.StatusOK, map[string]any{"apply": apply})
}

type latencyResult struct {
	ID        int64  `json:"id"`
	LatencyMs int    `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
	// RelayID (v0.7): the relay the test went through (detour), if any.
	RelayID int64 `json:"relayId,omitempty"`
}

func (s *Server) handleLatency(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []int64 `json:"ids"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, maxBodyBytes, &b) {
			return
		}
	}
	if !s.rt.Status().Running {
		writeError(w, http.StatusServiceUnavailable, "sing-box 未运行")
		return
	}
	ctx := r.Context()
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	relayOf := map[int64]int64{}
	for _, n := range nodes {
		if n.RelayID != nil {
			relayOf[n.ID] = *n.RelayID
		}
	}
	var ids []int64
	if len(b.IDs) == 0 {
		for _, n := range nodes {
			if n.Enabled {
				ids = append(ids, n.ID)
			}
		}
	} else {
		known := map[int64]bool{}
		for _, n := range nodes {
			known[n.ID] = true
		}
		seen := map[int64]bool{}
		for _, id := range b.IDs {
			if !known[id] {
				writeError(w, http.StatusNotFound, fmt.Sprintf("未找到：节点 %d", id))
				return
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}

	results := make([]latencyResult, len(ids))
	sem := make(chan struct{}, latencyWorkers)
	var wg sync.WaitGroup
	bg := context.WithoutCancel(ctx)
	for i, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ms, err := s.rt.Delay(ctx, compiler.OutboundTag(model.NodeRef(id)), st.LatencyTestURL, latencyTimeout)
			res := latencyResult{ID: id, LatencyMs: ms, RelayID: relayOf[id]}
			if err != nil {
				res.LatencyMs = -1
				res.Error = err.Error()
			}
			if ctx.Err() == nil || err == nil {
				if serr := s.st.SetNodeLatency(bg, id, res.LatencyMs); serr != nil {
					s.log.Warn("store latency", "node", id, "err", serr)
				}
			}
			results[i] = res
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func truncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

const msgNaiveUnavailable = "本机的 sing-box 缺少 libcronet，无法使用 Naive 节点"

// updateGeneratedNode handles PUT of a node generated by a server (v0.9):
// only name and enabled may change; the outbound / relay are managed by
// the server.
func (s *Server) updateGeneratedNode(w http.ResponseWriter, ctx context.Context, old model.Node, b nodeBody) {
	managed := func() {
		if old.ExtSubID != nil {
			writeCode(w, http.StatusConflict, "ext_managed", fmt.Sprintf("此节点来自外部订阅「%s」，只能修改名称、启用状态和节点规则", old.ExtSubName), nil)
			return
		}
		writeCode(w, http.StatusConflict, "server_managed",
			fmt.Sprintf("此节点由服务器「%s」自动生成，请到「我的服务器」修改协议", old.ServerName), nil)
	}
	if len(bytes.TrimSpace(b.Outbound)) > 0 && string(bytes.TrimSpace(b.Outbound)) != "null" {
		out, problems := normalizeOutbound(b.Outbound)
		if problems != nil || !sameJSON(out, old.Outbound) {
			managed()
			return
		}
	}
	if rid, set, _ := parseRelayIDField(b.RelayID); set && !sameRelay(rid, old.RelayID) {
		managed()
		return
	}
	n := old
	if name := strings.TrimSpace(b.Name); name != "" && old.DirectTwin && name != old.Name {
		// v0.30: a direct twin is named after its node
		writeProblems(w, "节点校验失败", []string{fmt.Sprintf("直连节点的名字跟着「%s」走：请修改那个节点的名字", strings.TrimSuffix(old.Name, model.DirectTwinSuffix))})
		return
	}
	if name := strings.TrimSpace(b.Name); name != "" && old.ViaTwin && name != old.Name {
		// 额外中转: a relay variant is named after its node and the relay
		src := old.Name
		if i := strings.LastIndex(src, model.ViaTwinInfix); i >= 0 {
			src = src[:i]
		}
		writeProblems(w, "节点校验失败", []string{fmt.Sprintf("这个节点的名字跟着「%s」走：请修改那个节点的名字", src)})
		return
	}
	if name := strings.TrimSpace(b.Name); name != "" {
		if utf8.RuneCountInString(name) > maxNodeName {
			writeProblems(w, "节点校验失败", []string{fmt.Sprintf("节点名称最多 %d 个字符", maxNodeName)})
			return
		}
		n.Name = name
	}
	if b.Enabled != nil {
		n.Enabled = *b.Enabled
	}
	saved, err := s.st.UpdateNode(ctx, n)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "修改节点 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"node": saved, "apply": apply})
}

func sameRelay(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// sameJSON compares two JSON documents semantically.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

const msgExtManaged = "此节点来自外部订阅「%s」，下次更新会重新出现：可以停用它，或者删除整个外部订阅"

// serverManagedDeleteMsg says why a node generated by a server cannot be
// deleted here, and where it goes away.
func (s *Server) serverManagedDeleteMsg(ctx context.Context, n model.Node) string {
	if n.ViaTwin && n.RelayID != nil {
		via := "#" + strconv.FormatInt(*n.RelayID, 10)
		if r, err := s.st.GetRelay(ctx, *n.RelayID); err == nil {
			via = r.Name
		}
		return fmt.Sprintf("这是服务器「%s」经「%s」的节点，请到服务器详情的「经过哪台中转」里去掉「%s」", n.ServerName, via, via)
	}
	if n.DirectTwin {
		return fmt.Sprintf("这是服务器「%s」的直连节点，请到服务器详情里关掉「同时保留直连节点」", n.ServerName)
	}
	return fmt.Sprintf("此节点由服务器「%s」自动生成，请到「我的服务器」里移除对应协议", n.ServerName)
}
