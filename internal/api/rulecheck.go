package api

import (
	"fmt"
	"net/http"
	"slices"

	"switchyard/internal/configcheck"
	"switchyard/internal/model"
	"switchyard/internal/rulecheck"
	"switchyard/internal/subscribe"
)

// 规则体检 (v0.11): GET /api/devices/{id}/rule-check, /api/rules/global/check
// and /api/rule-profiles/{id}/check → {findings: ruleFinding[], checks:
// configcheck.Finding[]}, over the list in evaluation order (enabled, not
// excluded rules only).
//
// v0.19 (additive): every finding also carries severity / category /
// title / detail / fix; the device check knows its paths (proxy /
// gateway) and default, so the new kinds (catchall, invert_broad,
// ip_only_proxy, ip_before_domain) appear too; the profile check includes
// the external-subscription layers; "checks" is the full 配置体检 of that
// subject (exits, 备用节点, DNS too).

func layerLabel(er model.EffectiveRule) string {
	return configcheck.LayerLabel(string(er.Layer), er.Index, er.Source.NodeName, er.Source.ExtSubName)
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

// ruleFinding is a rulecheck finding plus its v0.19 grading and wording.
type ruleFinding struct {
	rulecheck.Finding
	configcheck.Text
}

// writeFindings checks entries and writes {findings, checks}. profileID
// names the profile whose targets the wording uses (0 = none).
func (s *Server) writeFindings(w http.ResponseWriter, r *http.Request, entries []rulecheck.Entry, opts rulecheck.Options,
	profileID int64, checks func(configcheck.Input) []configcheck.Finding) {
	in, err := s.checkInput(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	raw := rulecheck.Check(entries, in.Settings.RuleSets, opts)
	out := configcheck.OutLabeler(in, profileID)
	f := make([]ruleFinding, 0, len(raw))
	for _, x := range raw {
		f = append(f, ruleFinding{Finding: x, Text: configcheck.Describe(x, entries, out)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": f, "checks": checks(in)})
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
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// a proxy device sniffs from its first protocol / client rule on (the
	// gateway inbound sniffs everything up front: nothing changes there)
	opts := rulecheck.Options{SniffAware: d.ProxyAccess(), Proxy: d.ProxyAccess(),
		Gateway: d.GatewayIdentified() && st.Gateway.Enabled, Default: string(d.DefaultOutbound)}
	s.writeFindings(w, r, effectiveEntries(model.EffectiveRules(d, nodes, global)), opts, 0,
		func(in configcheck.Input) []configcheck.Finding { return configcheck.ForDevice(in, id) })
}

// privateProfileRuleCheck (v0.32) checks a device's private 规则方案 the
// way it routes: through its owner device (the device's own options, its
// default instead of a final). Only what involves the profile's rules is
// kept: findings whose rule or a covering rule is a profile rule, and
// checks that point at one.
func (s *Server) privateProfileRuleCheck(w http.ResponseWriter, r *http.Request, ownerID int64) {
	ctx := r.Context()
	d, err := s.st.GetDevice(ctx, ownerID)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nodes, global, err := s.layerInputs(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	in, err := s.checkInput(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	opts := rulecheck.Options{SniffAware: d.ProxyAccess(), Proxy: d.ProxyAccess(),
		Gateway: d.GatewayIdentified() && in.Settings.Gateway.Enabled, Default: string(d.DefaultOutbound)}
	entries := effectiveEntries(model.EffectiveRules(d, nodes, global))
	raw := rulecheck.Check(entries, in.Settings.RuleSets, opts)
	out := configcheck.OutLabeler(in, 0)
	profileLayer := string(model.LayerProfile)
	f := []ruleFinding{}
	for _, x := range raw {
		if x.Rule.Layer != profileLayer && !slices.ContainsFunc(x.By, func(b rulecheck.Ref) bool { return b.Layer == profileLayer }) {
			continue
		}
		f = append(f, ruleFinding{Finding: x, Text: configcheck.Describe(x, entries, out)})
	}
	checks := []configcheck.Finding{}
	for _, c := range configcheck.ForDevice(in, ownerID) {
		if slices.ContainsFunc(c.Rules, func(rr configcheck.RuleRef) bool { return rr.Layer == profileLayer }) {
			checks = append(checks, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": f, "checks": checks})
}

// handleGlobalRuleCheck checks the global list alone (前置 then 后置), as an
// unregistered gateway client sees it.
func (s *Server) handleGlobalRuleCheck(w http.ResponseWriter, r *http.Request) {
	global, err := s.st.GetGlobalRules(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.writeFindings(w, r, effectiveEntries(model.EffectiveRules(model.Device{InheritGlobalRules: true}, nil, global)),
		rulecheck.Options{}, 0, configcheck.ForGlobal)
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
	if prof.Private() {
		s.privateProfileRuleCheck(w, r, *prof.OwnerDeviceID)
		return
	}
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
	// v0.19 (E1): the external layers too, as a subscriber with 外部订阅
	// gets them (only when some subscriber of this profile has it on)
	withExt, err := s.extProfiles(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var ext []subscribe.ExtSource
	if withExt[id] {
		subs, err := s.st.ListExternalSubs(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if ext, err = s.extSources(ctx, subs); err != nil {
			s.writeStoreErr(w, err)
			return
		}
	}
	extName := map[string]string{}
	for _, e := range ext {
		extName[subscribe.ExternalLayer(e.ID)] = e.Name
	}
	mp := mergedProfile(prof, g, byID, ext)
	var entries []rulecheck.Entry
	for i, ru := range mp.Rules {
		layer, label := ru.Layer, fmt.Sprintf("方案规则 #%d", ru.Index+1)
		switch ru.Layer {
		case subscribe.LayerGlobalPre:
			label = fmt.Sprintf("前置全局规则 #%d", ru.Index+1)
		case subscribe.LayerGlobal:
			label = fmt.Sprintf("全局规则 #%d", ru.Index+1)
		case subscribe.LayerProfile:
		default:
			layer = string(model.LayerExternal)
			label = configcheck.LayerLabel(layer, ru.Index, "", extName[ru.Layer])
		}
		entries = append(entries, rulecheck.Entry{
			Ref:   rulecheck.Ref{Effective: i, Layer: layer, Index: ru.Index, Label: label, Out: ru.Target},
			Match: ru.Match,
		})
	}
	s.writeFindings(w, r, entries, rulecheck.Options{Default: mp.Final}, id,
		func(in configcheck.Input) []configcheck.Finding { return configcheck.ForProfile(in, id) })
}
