package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	maxDeviceName  = 64
	maxDeviceNote  = 1000
	maxUsernameLen = 32
	genPasswordLen = 16
	maxRules       = 1000
)

func nonNilRules(d *model.Device) {
	if d.Rules == nil {
		d.Rules = []model.Rule{}
	}
	if d.BackupOutbounds == nil {
		d.BackupOutbounds = []model.OutboundRef{}
	}
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.st.ListDevices(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if devs == nil {
		devs = []model.Device{}
	}
	for i := range devs {
		nonNilRules(&devs[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devs})
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.st.GetDevice(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&d)
	writeJSON(w, http.StatusOK, map[string]any{"device": d})
}

// ruleBody is a Rule whose "enabled" defaults to true when omitted.
type ruleBody struct {
	Enabled  *bool             `json:"enabled"`
	Match    apiMatch          `json:"match"` // strict (v0.9): unknown keys are a 400
	Outbound model.OutboundRef `json:"outbound"`
	// Backups (v0.16): ordered 备用节点; nil and [] both mean none. Rule
	// lists are full replacements, so a client that drops the key drops
	// the backups.
	Backups []model.OutboundRef `json:"backups"`
	Note    string              `json:"note"`
	// v0.11, global rules only: id keeps an existing rule's id across saves
	// (exclusions refer to it); stage "pre" = 前置.
	ID       int64  `json:"id"`
	Stage    string `json:"stage"`
	Replaces int64  `json:"replaces"` // global rules only
}

func (b ruleBody) rule() model.Rule {
	r := model.Rule{Enabled: true, Match: model.RuleMatch(b.Match), Outbound: b.Outbound, Note: b.Note,
		Backups: trimRefs(b.Backups)}
	if len(r.Backups) == 0 {
		r.Backups = nil
	}
	if b.Enabled != nil {
		r.Enabled = *b.Enabled
	}
	return r
}

// trimRefs trims every entry of a 备用节点 list (nil stays nil). Structure
// problems are reported by validation (compiler checkBackups, run with the
// device / rules forced enabled).
func trimRefs(in []model.OutboundRef) []model.OutboundRef {
	if in == nil {
		return nil
	}
	out := make([]model.OutboundRef, len(in))
	for i, r := range in {
		out[i] = model.OutboundRef(strings.TrimSpace(string(r)))
	}
	return out
}

// maxExcludedRules bounds a device / profile exclusion list.
const maxExcludedRules = 1000

// toRules converts device / node / profile rule bodies (ids and stage are
// not theirs to set).
func toRules(in []ruleBody) []model.Rule {
	out := make([]model.Rule, 0, len(in))
	for _, b := range in {
		out = append(out, b.rule())
	}
	return out
}

// toGlobalRules converts global rule bodies: 前置 rules first (stable
// sort), ids kept, and problems for an unknown stage.
func toGlobalRules(in []ruleBody) ([]model.Rule, []string) {
	var pre, post []model.Rule
	var problems []string
	for i, b := range in {
		r := b.rule()
		r.ID, r.Replaces = b.ID, b.Replaces
		switch b.Stage {
		case model.StagePre:
			r.Stage = model.StagePre
			pre = append(pre, r)
		case "", "post":
			post = append(post, r)
		default:
			problems = append(problems, fmt.Sprintf("全局规则第 %d 条: stage 只能是 pre 或留空", i+1))
		}
	}
	return append(pre, post...), problems
}

// normIDs dedupes an exclusion list (positive ids only, at most max).
func normIDs(in []int64, max int) ([]int64, bool) {
	out := []int64{}
	seen := map[int64]bool{}
	for _, id := range in {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, len(out) <= max
}

type deviceBody struct {
	Name            string             `json:"name"`
	Note            string             `json:"note"`
	Access          model.AccessMethod `json:"access"`
	Username        string             `json:"username"`
	Password        string             `json:"password"`
	DefaultOutbound model.OutboundRef  `json:"defaultOutbound"`
	// BackupOutbounds (v0.16): absent / null = [] on create; on update the
	// stored list is kept and silently sanitized against the (possibly new)
	// default (cleared when it is not node/relay, the primary and repeats
	// dropped). Present (even []) replaces the list and is strictly
	// validated (400).
	BackupOutbounds *[]model.OutboundRef `json:"backupOutbounds"`
	Enabled         *bool                `json:"enabled"`
	Rules           []ruleBody           `json:"rules"`
	// v0.4: nil = true on create, keep current on update.
	InheritNodeRules   *bool `json:"inheritNodeRules"`
	InheritGlobalRules *bool `json:"inheritGlobalRules"`
	// v0.11: global rule ids this device skips; nil = [] on create, keep
	// current on update.
	ExcludedGlobalRules *[]int64 `json:"excludedGlobalRules"`
	// v0.20: the device's 规则方案; 0 = none, absent / null = none on
	// create, keep current on update.
	RuleProfileID *int64 `json:"ruleProfileId"`
	// DropPrivateProfile (v0.32): the user confirmed that switching away
	// from the device's private 规则方案 deletes it. Without it such a
	// switch is a 409 private_profile_drop; ignored otherwise.
	DropPrivateProfile bool `json:"dropPrivateProfile"`
	// v0.5 旁路由 identifiers: absent/null = [] on create, keep current on
	// update; present (even []) replaces.
	SourceIPs  *[]string `json:"sourceIps"`
	SourceMACs *[]string `json:"sourceMacs"`
}

// basicDeviceProblems checks the fields the compiler does not.
func basicDeviceProblems(d *model.Device) []string {
	var p []string
	if n := utf8.RuneCountInString(d.Name); n < 1 || n > maxDeviceName {
		p = append(p, fmt.Sprintf("设备名称长度须为 1-%d 个字符", maxDeviceName))
	}
	if utf8.RuneCountInString(d.Note) > maxDeviceNote {
		p = append(p, fmt.Sprintf("备注最多 %d 个字符", maxDeviceNote))
	}
	switch d.Access {
	case model.AccessSOCKS5, model.AccessHTTP, model.AccessGateway:
	default:
		p = append(p, fmt.Sprintf("接入方式 %q 无效（socks5、http 或 gateway）", string(d.Access)))
	}
	p = append(p, normalizeSources(d)...)
	if len(d.Rules) > maxRules {
		p = append(p, fmt.Sprintf("规则最多 %d 条", maxRules))
	}
	return p
}

// validateDevice compiles a candidate snapshot containing only this device
// (forced enabled, with every rule forced enabled) so that disabled devices
// and rules are validated too.
func (s *Server) validateDevice(ctx context.Context, d model.Device) ([]string, error) {
	if p := basicDeviceProblems(&d); p != nil {
		return p, nil
	}
	in, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	cand := d
	cand.Enabled = true
	cand.Rules = make([]model.Rule, len(d.Rules))
	for i, r := range d.Rules {
		r.Enabled = true
		cand.Rules[i] = r
	}
	in.Devices = []model.Device{cand}
	return s.fullCheck(ctx, in), nil
}

// generatePassword returns n random characters from [A-Za-z0-9].
func generatePassword(n int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 0, n)
	buf := make([]byte, 64)
	for len(out) < n {
		_, _ = rand.Read(buf)
		for _, b := range buf {
			// 248 = 4*62: reject to avoid modulo bias
			if b < 248 && len(out) < n {
				out = append(out, alphabet[int(b)%len(alphabet)])
			}
		}
	}
	return string(out)
}

// slugUsername derives a username base from a display name: lowercase
// ASCII, other chars -> "-", runs of "-" collapsed, trimmed. Returns "" if
// nothing usable remains.
func slugUsername(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-_")
	if len(s) > maxUsernameLen-4 { // leave room for a "-NNN" suffix
		s = strings.TrimRight(s[:maxUsernameLen-4], "-_")
	}
	if len(s) < 2 {
		return ""
	}
	return s
}

// deriveUsername picks an unused username for a device name.
func deriveUsername(name string, taken map[string]bool) string {
	base := slugUsername(name)
	if base == "" {
		for i := 1; ; i++ {
			u := "dev-" + strconv.Itoa(i)
			if !taken[u] {
				return u
			}
		}
	}
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		u := base + "-" + strconv.Itoa(i)
		if !taken[u] {
			return u
		}
	}
}

func (s *Server) takenUsernames(ctx context.Context, exceptID int64) (map[string]bool, error) {
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]bool, len(devs))
	for _, d := range devs {
		if d.ID != exceptID {
			m[d.Username] = true
		}
	}
	return m, nil
}

func (b deviceBody) apply(d *model.Device) {
	d.Name = strings.TrimSpace(b.Name)
	d.Note = strings.TrimSpace(b.Note)
	d.Access = b.Access
	if d.Access == "" {
		d.Access = model.AccessSOCKS5
	}
	d.DefaultOutbound = model.OutboundRef(strings.TrimSpace(string(b.DefaultOutbound)))
	if d.DefaultOutbound == "" {
		d.DefaultOutbound = model.OutboundDirect
	}
	if b.BackupOutbounds != nil {
		d.BackupOutbounds = trimRefs(*b.BackupOutbounds)
	} else if len(d.BackupOutbounds) > 0 {
		// e.g. SetDefaultExitModal / 全部直连 PUT defaultOutbound alone.
		d.BackupOutbounds = model.SanitizeBackups(d.DefaultOutbound, d.BackupOutbounds)
	}
	if d.BackupOutbounds == nil {
		d.BackupOutbounds = []model.OutboundRef{}
	}
	if b.Enabled != nil {
		d.Enabled = *b.Enabled
	}
	if b.InheritNodeRules != nil {
		d.InheritNodeRules = *b.InheritNodeRules
	}
	if b.InheritGlobalRules != nil {
		d.InheritGlobalRules = *b.InheritGlobalRules
	}
	if b.ExcludedGlobalRules != nil {
		ids, _ := normIDs(*b.ExcludedGlobalRules, maxExcludedRules)
		if len(ids) > maxExcludedRules {
			ids = ids[:maxExcludedRules]
		}
		d.ExcludedGlobalRules = ids
	}
	if d.ExcludedGlobalRules == nil {
		d.ExcludedGlobalRules = []int64{}
	}
	if b.RuleProfileID != nil {
		d.RuleProfileID = nil
		if id := *b.RuleProfileID; id > 0 {
			d.RuleProfileID = &id
		}
	}
	if b.SourceIPs != nil {
		d.SourceIPs = *b.SourceIPs
	}
	if b.SourceMACs != nil {
		d.SourceMACs = *b.SourceMACs
	}
	if d.SourceIPs == nil {
		d.SourceIPs = []string{}
	}
	if d.SourceMACs == nil {
		d.SourceMACs = []string{}
	}
}

// loadProfile refreshes d.Profile after deviceBody.apply (validation and
// the effective rules read it). A missing profile is a problem message.
func (s *Server) loadProfile(ctx context.Context, d *model.Device) (string, error) {
	d.Profile = nil
	if d.RuleProfileID == nil {
		return "", nil
	}
	p, err := s.st.GetRuleProfile(ctx, *d.RuleProfileID)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Sprintf("规则方案 #%d 不存在", *d.RuleProfileID), nil
	}
	if err != nil {
		return "", err
	}
	// v0.32: another device's private copy (d.ID 0 = a new device)
	if p.OwnerDeviceID != nil && *p.OwnerDeviceID != d.ID {
		return fmt.Sprintf("规则方案「%s」是设备「%s」专用的，不能给别的设备用。可以选一个共享的方案，或者在那台设备上改", p.Name, p.OwnerDeviceName), nil
	}
	d.Profile = &p
	return "", nil
}

// sourceConflictMsg normalises d's identifiers (validateDevice does it too) and
// returns the 409 message on a collision with another device, else "".
func (s *Server) sourceConflictMsg(ctx context.Context, d *model.Device) (string, error) {
	normalizeSources(d)
	if !d.GatewayIdentified() {
		return "", nil
	}
	all, err := s.st.ListDevices(ctx)
	if err != nil {
		return "", err
	}
	return sourceConflict(*d, all), nil
}

func (s *Server) handleCreateDevice(w http.ResponseWriter, r *http.Request) {
	var b deviceBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	d := model.Device{Enabled: true, InheritNodeRules: true, InheritGlobalRules: true}
	b.apply(&d)
	d.Rules = toRules(b.Rules)
	d.Password = b.Password
	if d.Password == "" {
		d.Password = generatePassword(genPasswordLen)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	d.Username = strings.TrimSpace(b.Username)
	if d.Username == "" {
		taken, err := s.takenUsernames(ctx, 0)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		d.Username = deriveUsername(d.Name, taken)
	}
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
	if msg, err := s.sourceConflictMsg(ctx, &d); err != nil || msg != "" {
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeError(w, http.StatusConflict, msg)
		}
		return
	}
	saved, err := s.st.CreateDevice(ctx, d)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&saved)
	apply := s.applyLocked(ctx, "新增设备 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"device": saved, "apply": apply})
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b deviceBody
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	old := d.Profile
	b.apply(&d)
	// v0.32: switching away from the device's private copy deletes it
	// (store), so the user must have confirmed it; this also stops a stale
	// page that always sends ruleProfileId from deleting it silently.
	if old != nil && old.Private() && (d.RuleProfileID == nil || *d.RuleProfileID != old.ID) && !b.DropPrivateProfile {
		writeCode(w, http.StatusConflict, "private_profile_drop",
			fmt.Sprintf("这台设备现在用的是它专用的规则方案「%s」。换成别的方案会删除这份专用方案，请刷新页面确认后再换", old.Name),
			map[string]any{"profileId": old.ID, "profileName": old.Name})
		return
	}
	if u := strings.TrimSpace(b.Username); u != "" {
		d.Username = u
	}
	if b.Password != "" {
		d.Password = b.Password
	}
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
	if msg, err := s.sourceConflictMsg(ctx, &d); err != nil || msg != "" {
		if err != nil {
			s.writeStoreErr(w, err)
		} else {
			writeError(w, http.StatusConflict, msg)
		}
		return
	}
	saved, err := s.st.UpdateDevice(ctx, d)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&saved)
	apply := s.applyLocked(ctx, "修改设备 "+saved.Name)
	writeJSON(w, http.StatusOK, map[string]any{"device": saved, "apply": apply})
}

func (s *Server) handleReplaceRules(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Rules []ruleBody `json:"rules"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	d.Rules = toRules(b.Rules)
	problems, err := s.validateDevice(ctx, d)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if problems != nil {
		writeProblems(w, "规则校验失败", problems)
		return
	}
	if _, err := s.st.ReplaceRules(ctx, id, d.Rules); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&saved)
	apply := s.applyLocked(ctx, fmt.Sprintf("修改设备 %s 的规则（%d 条）", saved.Name, len(saved.Rules)))
	writeJSON(w, http.StatusOK, map[string]any{"device": saved, "apply": apply})
}

func (s *Server) handleRegenPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	d.Password = generatePassword(genPasswordLen)
	saved, err := s.st.UpdateDevice(ctx, d)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	nonNilRules(&saved)
	apply := s.applyLocked(ctx, "重置设备 "+saved.Name+" 的密码")
	writeJSON(w, http.StatusOK, map[string]any{"device": saved, "apply": apply})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	d, err := s.st.GetDevice(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.st.DeleteDevice(ctx, id); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "删除设备 "+d.Name)
	writeJSON(w, http.StatusOK, map[string]any{"apply": apply})
}

func (s *Server) handleExplain(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Target string `json:"target"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	b.Target = strings.TrimSpace(b.Target)
	if b.Target == "" || len(b.Target) > 2048 {
		writeProblems(w, "请输入要测试的域名、IP 或 URL", nil)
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
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.explainLocal(ctx, d, nodes, global, st, b.Target))
}
