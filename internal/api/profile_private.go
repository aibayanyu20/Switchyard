package api

// 设备专用的规则方案 (v0.32, docs/API.md "Device-private rule profiles"):
// a device copies the shared 规则方案 it uses and changes the copy without
// touching any other device or subscriber.
//
//	POST /api/devices/{id}/rule-profile/copy    copy it, switch the device to the copy
//	POST /api/devices/{id}/rule-profile/recopy  overwrite the copy with the source again
//	POST /api/devices/{id}/rule-profile/revert  back to the source, delete the copy
//	GET  /api/rule-profiles/{id}/picks          「这台设备用哪个」 of a copy's 手动选择 groups
//
// Each change is one store transaction and one config apply.

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/store"
)

// writeCopyErr writes a store.ProfileCopyError as 409 {error, code}, other
// errors as writeStoreErr does.
func (s *Server) writeCopyErr(w http.ResponseWriter, err error) {
	var ce *store.ProfileCopyError
	if errors.As(err, &ce) {
		writeCode(w, http.StatusConflict, ce.Code, ce.Msg, nil)
		return
	}
	s.writeStoreErr(w, err)
}

// privateSource returns the private copy device id uses and the shared
// profile it came from. A missing source is a 409 source_deleted with
// gone as the message format (%s = the source's name).
func (s *Server) privateSource(w http.ResponseWriter, r *http.Request, id int64, gone string) (cp, src model.RuleProfile, ok bool) {
	ctx := ctxNoCancel(r)
	cp, err := s.st.DevicePrivateProfile(ctx, id)
	if err != nil {
		s.writeCopyErr(w, err)
		return cp, src, false
	}
	if cp.CopiedFromID != nil {
		src, err = s.st.GetRuleProfile(ctx, *cp.CopiedFromID)
		if err == nil {
			return cp, src, true
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.writeStoreErr(w, err)
			return cp, src, false
		}
	}
	writeCode(w, http.StatusConflict, "source_deleted", fmt.Sprintf(gone, cp.CopiedFromName), nil)
	return cp, src, false
}

// POST /api/devices/{id}/rule-profile/copy → {device, profile, apply}.
// Routing does not change (a copy compiles to the same config), so there is
// nothing to validate.
func (s *Server) handleCopyDeviceProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	p, err := s.st.CopyRuleProfileForDevice(ctx, id)
	if err != nil {
		s.writeCopyErr(w, err)
		return
	}
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&d)
	apply := s.applyLocked(ctx, fmt.Sprintf("设备 %s 改用专用规则方案「%s」（从「%s」复制）", d.Name, p.Name, p.CopiedFromName))
	writeJSON(w, http.StatusOK, map[string]any{"device": d, "profile": p, "apply": apply})
}

// POST /api/devices/{id}/rule-profile/recopy → {device, profile, apply}.
func (s *Server) handleRecopyDeviceProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	cp, src, ok := s.privateSource(w, r, id, "原来的规则方案「%s」已经删除，不能重新复制")
	if !ok {
		return
	}
	// the copy with the source's content, checked like a used profile
	cand := cp
	cand.InheritGlobal, cand.ExcludeGlobal, cand.FinalTarget = src.InheritGlobal, src.ExcludeGlobal, src.FinalTarget
	cand.GeoIPNoResolve, cand.Groups = src.GeoIPNoResolve, src.Groups
	cand.Rules = slices.Clone(src.Rules)
	for i := range cand.Rules {
		cand.Rules[i].Enabled = true
	}
	problems, err := s.validateLayerCandidate(ctx, nil, model.Device{DefaultOutbound: model.OutboundDirect, Profile: &cand},
		func(*compiler.Input, []model.Rule) {})
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "规则方案无效", problems)
		return
	}
	p, err := s.st.RecopyDeviceProfile(ctx, id)
	if err != nil {
		s.writeCopyErr(w, err)
		return
	}
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&d)
	apply := s.applyLocked(ctx, fmt.Sprintf("设备 %s 的专用规则方案重新从「%s」复制", d.Name, src.Name))
	writeJSON(w, http.StatusOK, map[string]any{"device": d, "profile": p, "apply": apply})
}

// POST /api/devices/{id}/rule-profile/revert → {device, apply,
// deletedProfileId}.
func (s *Server) handleRevertDeviceProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	_, src, ok := s.privateSource(w, r, id, "原来的规则方案「%s」已经删除，请在上面换一个方案")
	if !ok {
		return
	}
	// checked as a device update to that profile would be
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	d.RuleProfileID = &src.ID
	if msg, err := s.loadProfile(ctx, &d); err != nil {
		s.writeStoreErr(w, err)
		return
	} else if msg != "" {
		writeProblems(w, "设备校验失败", []string{msg})
		return
	}
	problems, err := s.validateDevice(ctx, d)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "设备校验失败", problems)
		return
	}
	deleted, _, err := s.st.RevertDeviceProfile(ctx, id)
	if err != nil {
		s.writeCopyErr(w, err)
		return
	}
	saved, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&saved)
	apply := s.applyLocked(ctx, fmt.Sprintf("设备 %s 改回规则方案「%s」", saved.Name, src.Name))
	writeJSON(w, http.StatusOK, map[string]any{"device": saved, "apply": apply, "deletedProfileId": deleted})
}

// GET /api/rule-profiles/{id}/picks → {deviceId, deviceName, groups:
// model.SelectPick[]}: the 手动选择 groups of a private copy as its owner
// device uses the SAVED copy (the first usable member).
func (s *Server) handleProfilePicks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	p, err := s.st.GetRuleProfile(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if !p.Private() {
		writeError(w, http.StatusBadRequest, "只有设备专用的规则方案才能给设备选节点")
		return
	}
	d, err := s.st.GetDevice(ctx, *p.OwnerDeviceID)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	d.Profile = &p
	nodes, _, err := s.layerInputs(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deviceId": d.ID, "deviceName": d.Name, "groups": model.SelectPicks(d, nodes)})
}
