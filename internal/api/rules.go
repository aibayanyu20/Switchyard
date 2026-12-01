package api

// Layered rules (docs/API.md "Layered rules (v0.4)"): per-node rule lists,
// the global rule list and a device's merged effective list.

import (
	"context"
	"fmt"
	"net/http"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

type rulesBody struct {
	Rules []ruleBody `json:"rules"`
}

func forceEnabled(rules []model.Rule) []model.Rule {
	out := make([]model.Rule, len(rules))
	for i, r := range rules {
		r.Enabled = true
		out[i] = r
	}
	return out
}

func nonNilRuleList(rules []model.Rule) []model.Rule {
	if rules == nil {
		return []model.Rule{}
	}
	return rules
}

// validateLayerCandidate compiles a candidate snapshot (settings + all nodes +
// global rules) after mutate has substituted the edited list. Disabled rules
// in the edited list are validated too (forced enabled).
//
// The candidate holds exactly one synthetic, enabled device that inherits
// the edited layer (probe), so the edited rules are actually emitted: the
// rule-set collection, the geosite/geoip URL {name} checks and sing-box check
// only look at emitted rules, and with no devices a list could pass here yet
// break every later real compile.
func (s *Server) validateLayerCandidate(ctx context.Context, rules []model.Rule, probe model.Device, mutate func(in *compiler.Input, forced []model.Rule)) ([]string, error) {
	if len(rules) > maxRules {
		return []string{fmt.Sprintf("规则最多 %d 条", maxRules)}, nil
	}
	in, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	probe.ID = 0
	probe.Name = "layer-check"
	probe.Username = "layer-check"
	probe.Password = "layer-check-probe"
	probe.Enabled = true
	probe.Rules = nil
	in.Devices = []model.Device{probe}
	mutate(&in, forceEnabled(rules))
	return s.fullCheck(ctx, in), nil
}

// nodeLayerProbe is a device that inherits only node id's rules.
func nodeLayerProbe(id int64) model.Device {
	return model.Device{DefaultOutbound: model.NodeRef(id), InheritNodeRules: true}
}

// globalLayerProbe is a device that inherits only the global rules.
func globalLayerProbe() model.Device {
	return model.Device{DefaultOutbound: model.OutboundDirect, InheritGlobalRules: true}
}

func (s *Server) handleSetNodeRules(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b rulesBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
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
	rules := toRules(b.Rules)
	problems, err := s.validateLayerCandidate(ctx, rules, nodeLayerProbe(id), func(in *compiler.Input, forced []model.Rule) {
		for i := range in.Nodes {
			if in.Nodes[i].ID == id {
				in.Nodes[i].Rules = forced
			}
		}
	})
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "规则校验失败", problems)
		return
	}
	if _, err := s.st.SetNodeRules(ctx, id, rules); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved, err := s.st.GetNode(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved.Rules = nonNilRuleList(saved.Rules)
	apply := s.applyLocked(ctx, fmt.Sprintf("修改节点 %s 的规则（%d 条）", n.Name, len(saved.Rules)))
	writeJSON(w, http.StatusOK, map[string]any{"node": saved, "apply": apply})
}

func (s *Server) handleGetGlobalRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.st.GetGlobalRules(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": nonNilRuleList(rules)})
}

func (s *Server) handleSetGlobalRules(w http.ResponseWriter, r *http.Request) {
	var b rulesBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	rules, bad := toGlobalRules(b.Rules)
	if len(bad) > 0 {
		writeProblems(w, "规则校验失败", bad)
		return
	}
	problems, err := s.validateLayerCandidate(ctx, rules, globalLayerProbe(), func(in *compiler.Input, forced []model.Rule) {
		in.GlobalRules = forced
	})
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "规则校验失败", problems)
		return
	}
	saved, err := s.st.SetGlobalRules(ctx, rules)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved = nonNilRuleList(saved)
	reason := fmt.Sprintf("修改全局规则（%d 条）", len(saved))
	if pre, post := model.SplitGlobal(saved); len(pre) > 0 {
		reason = fmt.Sprintf("修改全局规则（前置 %d 条，后置 %d 条）", len(pre), len(post))
	}
	apply := s.applyLocked(ctx, reason)
	writeJSON(w, http.StatusOK, map[string]any{"rules": saved, "apply": apply})
}

// layerInputs loads what model.EffectiveRules / compiler.Explain need besides
// the device: all nodes (with rules) and the global rules.
func (s *Server) layerInputs(ctx context.Context) ([]model.Node, []model.Rule, error) {
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	global, err := s.st.GetGlobalRules(ctx)
	if err != nil {
		return nil, nil, err
	}
	return nodes, global, nil
}

func (s *Server) handleEffectiveRules(w http.ResponseWriter, r *http.Request) {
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
	nodes, global, err := s.layerInputs(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	body := map[string]any{
		"rules":              model.EffectiveRules(d, nodes, global),
		"defaultOutbound":    d.DefaultOutbound,
		"inheritNodeRules":   d.InheritNodeRules,
		"inheritGlobalRules": d.InheritGlobalRules,
	}
	// v0.16: the default outbound's 备用节点; omitted when there are none.
	if len(d.BackupOutbounds) > 0 {
		body["backupOutbounds"] = d.BackupOutbounds
	}
	writeJSON(w, http.StatusOK, body)
}
