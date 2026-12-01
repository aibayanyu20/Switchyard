package api

// Batch operations (docs/API.md "Batch operations").

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	maxBatchIDs      = 500
	batchCheckWorker = 4
	msgNotExist      = "不存在"
)

type batchBody struct {
	IDs    []int64 `json:"ids"`
	Action string  `json:"action"`
	// RelayID (v0.7) is required for the node action "setRelay".
	RelayID *int64 `json:"relayId"`
}

type batchFailure struct {
	ID    int64  `json:"id"`
	Error string `json:"error"`
}

type batchCheck struct {
	ID    int64       `json:"id"`
	Check checkResult `json:"check"`
}

type batchResponse struct {
	Done   []int64        `json:"done"`
	Failed []batchFailure `json:"failed"`
	Apply  *ApplyResult   `json:"apply,omitempty"`
}

type batchCheckResponse struct {
	batchResponse
	Results []batchCheck `json:"results"`
}

func newBatchResponse() batchResponse {
	return batchResponse{Done: []int64{}, Failed: []batchFailure{}}
}

func (b *batchResponse) fail(id int64, msg string) {
	b.Failed = append(b.Failed, batchFailure{ID: id, Error: msg})
}

var batchActionNames = map[string]string{"enable": "启用", "disable": "停用", "delete": "删除", "check": "检测",
	"setRelay": "设置中转", "clearRelay": "取消中转"}

// decodeBatch validates the body; it writes a 400 and returns false on error.
// ids are de-duplicated, keeping first-seen order.
func decodeBatch(w http.ResponseWriter, r *http.Request, allowed ...string) (batchBody, bool) {
	var b batchBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return b, false
	}
	var p []string
	if len(b.IDs) == 0 {
		p = append(p, "ids 不能为空")
	} else if len(b.IDs) > maxBatchIDs {
		p = append(p, fmt.Sprintf("一次最多 %d 个", maxBatchIDs))
	}
	okAction := false
	for _, a := range allowed {
		okAction = okAction || b.Action == a
	}
	if !okAction {
		p = append(p, fmt.Sprintf("未知操作 %q（可选：%s）", b.Action, strings.Join(allowed, " / ")))
	}
	if p != nil {
		writeProblems(w, "批量操作参数无效", p)
		return b, false
	}
	seen := make(map[int64]bool, len(b.IDs))
	ids := b.IDs[:0:0]
	for _, id := range b.IDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	b.IDs = ids
	return b, true
}

// failMsg turns a per-item store error into the message of a failed entry.
func (s *Server) failMsg(err error) string {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return msgNotExist
	case errors.Is(err, store.ErrConflict):
		return trimSentinel(err, store.ErrConflict)
	default:
		s.log.Error("batch item", "err", err)
		return "内部错误：" + err.Error()
	}
}

// ruleRefParts lists the devices (by username; （备用） when they refer only
// through 备用节点), other nodes' rules (skipNode's own rules do not count)
// and global rules that refer to a ref refers accepts, as outbound or (v0.16)
// as 备用节点.
func ruleRefParts(refers func(model.OutboundRef) bool, skipNode int64, devs []model.Device, nodes []model.Node, global []model.Rule) []string {
	inRule := func(r model.Rule) (primary, backup bool) {
		return refers(r.Outbound), slices.ContainsFunc(r.Backups, refers)
	}
	var names []string
	for _, d := range devs {
		primary := refers(d.DefaultOutbound)
		backup := slices.ContainsFunc(d.BackupOutbounds, refers)
		for _, r := range d.Rules {
			p, b := inRule(r)
			primary, backup = primary || p, backup || b
		}
		switch {
		case primary:
			names = append(names, d.Username)
		case backup:
			names = append(names, d.Username+"（备用）")
		}
	}
	sort.Strings(names)
	var parts []string
	if len(names) > 0 {
		parts = append(parts, "设备 "+strings.Join(names, ", "))
	}
	for _, n := range nodes {
		if skipNode != 0 && n.ID == skipNode {
			continue
		}
		for _, r := range n.Rules {
			if p, b := inRule(r); p || b {
				parts = append(parts, "「节点 "+n.Name+" 的规则」")
				break
			}
		}
	}
	for _, r := range global {
		if p, b := inRule(r); p || b {
			parts = append(parts, "「全局规则」")
			break
		}
	}
	return parts
}

// nodeRefMessage explains why node id cannot be deleted, from the snapshot
// of devices, nodes (their rules), global rules and settings. "" when nothing
// references it. The node's own rules do not count (they are deleted with it).
func nodeRefMessage(id int64, devs []model.Device, nodes []model.Node, global []model.Rule, st model.Settings) string {
	refers := func(r model.OutboundRef) bool {
		got, ok := r.NodeID()
		return ok && got == id
	}
	parts := ruleRefParts(refers, id, devs, nodes, global)
	if slices.ContainsFunc(st.RuleSetDownloadRefs(), refers) {
		parts = append(parts, "设置「规则集下载出口」")
	}
	if refers(st.Gateway.UnknownOutbound) {
		parts = append(parts, "旁路由设置「未知设备默认出口」")
	}
	if parts == nil {
		return ""
	}
	return "被" + strings.Join(parts, "、") + " 使用，无法删除"
}

// ---------------------------------------------------------------------------
// POST /api/nodes/batch
// ---------------------------------------------------------------------------

func (s *Server) handleNodesBatch(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeBatch(w, r, "enable", "disable", "delete", "setRelay", "clearRelay")
	if !ok {
		return
	}
	if b.Action == "setRelay" || b.Action == "clearRelay" {
		s.nodesBatchRelay(w, r, b)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	out := newBatchResponse()

	var (
		devs   []model.Device
		global []model.Rule
		st     model.Settings
	)
	if b.Action == "delete" {
		// Devices, global rules and settings do not change during a node
		// batch; nodes do (earlier deletes), so they are re-read per item.
		var err error
		if devs, err = s.st.ListDevices(ctx); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if global, err = s.st.GetGlobalRules(ctx); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if st, err = s.st.GetSettings(ctx); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}

	changed := 0
	for _, id := range b.IDs {
		n, err := s.st.GetNode(ctx, id)
		if err != nil {
			out.fail(id, s.failMsg(err))
			continue
		}
		switch b.Action {
		case "enable", "disable":
			want := b.Action == "enable"
			if n.Enabled == want {
				out.Done = append(out.Done, id)
				continue
			}
			n.Enabled = want
			if _, err := s.st.UpdateNode(ctx, n); err != nil {
				out.fail(id, s.failMsg(err))
				continue
			}
		case "delete":
			if n.ServerID != nil {
				out.fail(id, fmt.Sprintf("此节点由服务器「%s」自动生成，请到「我的服务器」里移除对应协议", n.ServerName))
				continue
			}
			if n.ExtSubID != nil {
				out.fail(id, fmt.Sprintf(msgExtManaged, n.ExtSubName))
				continue
			}
			nodes, err := s.st.ListNodes(ctx)
			if err != nil {
				out.fail(id, s.failMsg(err))
				continue
			}
			if msg := nodeRefMessage(id, devs, nodes, global, st); msg != "" {
				out.fail(id, msg)
				continue
			}
			if err := s.st.DeleteNode(ctx, id); err != nil {
				out.fail(id, s.failMsg(err))
				continue
			}
		}
		out.Done = append(out.Done, id)
		changed++
	}
	if changed > 0 {
		res := s.applyLocked(ctx, fmt.Sprintf("批量%s %d 个节点", batchActionNames[b.Action], changed))
		out.Apply = &res
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------------------
// POST /api/devices/batch
// ---------------------------------------------------------------------------

func (s *Server) handleDevicesBatch(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeBatch(w, r, "enable", "disable", "delete", "check")
	if !ok {
		return
	}
	if b.Action == "check" {
		s.devicesBatchCheck(w, r, b.IDs)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	out := newBatchResponse()
	changed := 0
	for _, id := range b.IDs {
		d, err := s.st.GetDevice(ctx, id)
		if err != nil {
			out.fail(id, s.failMsg(err))
			continue
		}
		switch b.Action {
		case "enable", "disable":
			want := b.Action == "enable"
			if d.Enabled == want {
				out.Done = append(out.Done, id)
				continue
			}
			d.Enabled = want
			if _, err := s.st.UpdateDevice(ctx, d); err != nil {
				out.fail(id, s.failMsg(err))
				continue
			}
		case "delete":
			if err := s.st.DeleteDevice(ctx, id); err != nil {
				out.fail(id, s.failMsg(err))
				continue
			}
		}
		out.Done = append(out.Done, id)
		changed++
	}
	if changed > 0 {
		res := s.applyLocked(ctx, fmt.Sprintf("批量%s %d 台设备", batchActionNames[b.Action], changed))
		out.Apply = &res
	}
	writeJSON(w, http.StatusOK, out)
}

// devicesBatchCheck runs connection checks (no mutation lock, no apply),
// at most batchCheckWorker at a time, persisting each result.
func (s *Server) devicesBatchCheck(w http.ResponseWriter, r *http.Request, ids []int64) {
	ctx := r.Context()
	// Settings are read uncancelled so a gone client is reported per id below
	// as cancelled, not logged as a store error.
	st, err := s.st.GetSettings(ctxNoCancel(r))
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	type item struct {
		res  checkResult
		fail string
		ok   bool
	}
	items := make([]item, len(ids))
	sem := make(chan struct{}, batchCheckWorker)
	var wg sync.WaitGroup
launch:
	for i, id := range ids {
		if ctx.Err() != nil {
			// Client gone: stop launching; the rest are reported as
			// cancelled rather than as store / internal errors.
			for j := i; j < len(ids); j++ {
				items[j].fail = msgCheckCanceled
			}
			break
		}
		d, err := s.st.GetDevice(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				items[i].fail = msgCheckCanceled
				continue
			}
			items[i].fail = s.failMsg(err)
			continue
		}
		if ce := s.precheck(d); ce != nil {
			items[i].fail = ce.msg
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			for j := i; j < len(ids); j++ {
				items[j].fail = msgCheckCanceled
			}
			break launch
		}
		wg.Add(1)
		go func(i int, d model.Device) {
			defer wg.Done()
			defer func() { <-sem }()
			res, ce := s.checkDevice(ctx, d, st)
			if ce != nil {
				items[i].fail = ce.msg
				return
			}
			items[i].res, items[i].ok = res, true
		}(i, d)
	}
	wg.Wait()

	out := batchCheckResponse{batchResponse: newBatchResponse(), Results: []batchCheck{}}
	for i, id := range ids {
		if items[i].ok {
			out.Done = append(out.Done, id)
			out.Results = append(out.Results, batchCheck{ID: id, Check: items[i].res})
		} else {
			out.fail(id, items[i].fail)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// nodesBatchRelay implements the node batch actions setRelay / clearRelay
// (v0.7): one SetNodesRelay transaction, then one apply.
func (s *Server) nodesBatchRelay(w http.ResponseWriter, r *http.Request, b batchBody) {
	var rid *int64
	if b.Action == "setRelay" {
		if b.RelayID == nil || *b.RelayID <= 0 {
			writeProblems(w, "批量操作参数无效", []string{"setRelay 需要 relayId"})
			return
		}
		rid = b.RelayID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	relayLabel := ""
	if rid != nil {
		rl, err := s.st.GetRelay(ctx, *rid)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if !rl.HasRelayRole() {
			writeCode(w, http.StatusConflict, "not_relay", fmt.Sprintf("服务器 %s 没有开启中转功能", rl.Name), nil)
			return
		}
		relayLabel = rl.Name
	}
	for _, id := range b.IDs {
		if n, err := s.st.GetNode(ctx, id); err == nil && n.ServerID != nil {
			writeCode(w, http.StatusConflict, "server_managed",
				fmt.Sprintf("节点「%s」由服务器「%s」自动生成，请在服务器设置里修改「经过哪台中转」", n.Name, n.ServerName), nil)
			return
		}
	}
	done, err := s.st.SetNodesRelay(ctx, b.IDs, rid)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := newBatchResponse()
	ok := make(map[int64]bool, len(done))
	for _, id := range done {
		ok[id] = true
	}
	for _, id := range b.IDs {
		if ok[id] {
			out.Done = append(out.Done, id)
		} else {
			out.fail(id, msgNotExist)
		}
	}
	if len(done) > 0 {
		reason := fmt.Sprintf("批量取消 %d 个节点的中转", len(done))
		if rid != nil {
			reason = fmt.Sprintf("批量设置 %d 个节点经由中转机 %s", len(done), relayLabel)
		}
		res := s.applyLocked(ctx, reason)
		out.Apply = &res
	}
	writeJSON(w, http.StatusOK, out)
}
