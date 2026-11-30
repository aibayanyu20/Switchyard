package api

import (
	"fmt"
	"net/http"

	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
	"switchyard/internal/subscribe"
)

// 规则体检 (v0.11): GET /api/devices/{id}/rule-check, /api/rules/global/check
// and /api/rule-profiles/{id}/check → {findings: rulecheck.Finding[]}, over
// the list in evaluation order (enabled, not excluded rules only).

func layerLabel(er model.EffectiveRule) string {
	n := er.Index + 1
	switch er.Layer {
	case model.LayerGlobalPre:
		return fmt.Sprintf("前置全局规则 #%d", n)
	case model.LayerGlobal:
		return fmt.Sprintf("全局规则 #%d", n)
	case model.LayerNode:
		return fmt.Sprintf("节点「%s」规则 #%d", er.Source.NodeName, n)
	case model.LayerExternal:
		return fmt.Sprintf("外部订阅「%s」规则 #%d", er.Source.ExtSubName, n)
	}
	return fmt.Sprintf("设备规则 #%d", n)
}

func effectiveEntries(eff []model.EffectiveRule) []rulecheck.Entry {
	var out []rulecheck.Entry
	for i, er := range eff {
		if !er.Rule.Enabled {
			continue
		}
		out = append(out, rulecheck.Entry{
			Ref:   rulecheck.Ref{Effective: i, Layer: string(er.Layer), Index: er.Index, Label: layerLabel(er), Out: string(er.Rule.Outbound)},
			Match: er.Rule.Match,
		})
	}
	return out
}

func (s *Server) writeFindings(w http.ResponseWriter, r *http.Request, entries []rulecheck.Entry, opts ...rulecheck.Options) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	f := rulecheck.Check(entries, st.RuleSets, opts...)
	if f == nil {
		f = []rulecheck.Finding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": f})
}

func (s *Server) handleDeviceRuleCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.st.GetDevice(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nodes, global, err := s.layerInputs(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// a proxy device sniffs from its first protocol / client rule on (the
	// gateway inbound sniffs everything up front: nothing changes there)
	s.writeFindings(w, r, effectiveEntries(model.EffectiveRules(d, nodes, global)), rulecheck.Options{SniffAware: d.ProxyAccess()})
}

// handleGlobalRuleCheck checks the global list alone (前置 then 后置), as an
// unregistered gateway client sees it.
func (s *Server) handleGlobalRuleCheck(w http.ResponseWriter, r *http.Request) {
	global, err := s.st.GetGlobalRules(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.writeFindings(w, r, effectiveEntries(model.EffectiveRules(model.Device{InheritGlobalRules: true}, nil, global)))
}

func (s *Server) handleProfileRuleCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	prof, err := s.st.GetRuleProfile(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	mi := subscribe.MergeInput{KeepIndex: true}
	for i, ru := range prof.Rules {
		if ru.Enabled {
			mi.Profile = append(mi.Profile, subscribe.Rule{Index: i, Match: ru.Match, Target: ru.Target})
		}
	}
	if prof.InheritGlobal {
		g, err := s.st.GetGlobalRules(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		nodes, err := s.st.ListNodes(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		byID := map[int64]model.Node{}
		for _, n := range nodes {
			byID[n.ID] = n
		}
		mi.Pre, mi.Post = profileGlobalLayers(g, prof.ExcludeGlobal, byID)
	}
	rules, _ := subscribe.Merge(mi)
	var entries []rulecheck.Entry
	for i, ru := range rules {
		label := fmt.Sprintf("方案规则 #%d", ru.Index+1)
		switch ru.Layer {
		case subscribe.LayerGlobalPre:
			label = fmt.Sprintf("前置全局规则 #%d", ru.Index+1)
		case subscribe.LayerGlobal:
			label = fmt.Sprintf("全局规则 #%d", ru.Index+1)
		}
		entries = append(entries, rulecheck.Entry{
			Ref:   rulecheck.Ref{Effective: i, Layer: ru.Layer, Index: ru.Index, Label: label, Out: ru.Target},
			Match: ru.Match,
		})
	}
	s.writeFindings(w, r, entries)
}
