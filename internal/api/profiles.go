package api

// v0.10 规则方案 (rule profiles) and 接管旧服务器 (adoption).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

const maxProfileRules = 500

// v0.17 自定义分组 limits.
const (
	maxProfileGroups   = 50
	maxGroupNameRunes  = 40
	maxGroupKeywords   = 20
	maxGroupKeywordLen = 40
	// maxGroupID (v0.17) bounds submitted ids so numbering new groups
	// after the highest one can never overflow.
	maxGroupID = 1 << 40
)

func (s *Server) handleListRuleProfiles(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.ListRuleProfiles(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// v0.32: ?shared=1 leaves out the 设备专用 copies (for choosers)
	if v := r.URL.Query().Get("shared"); v == "1" || v == "true" {
		l = slices.DeleteFunc(l, func(p model.RuleProfile) bool { return p.Private() })
	}
	writeJSON(w, http.StatusOK, l)
}

// validateTarget checks a subscription target and that its server /
// external subscription / custom group (v0.17: one of groups, the ids of
// the submitted groups) exists.
func (s *Server) validateTarget(ctx context.Context, t string, groups map[int64]bool) string {
	if !subscribe.ValidTarget(t) {
		return fmt.Sprintf("出口 %q 无效", t)
	}
	if id, ok := subscribe.GroupID(t); ok && !groups[id] {
		return "出口指向的分组不存在"
	}
	if id, ok := subscribe.ServerID(t); ok {
		if _, err := s.st.GetRelay(ctx, id); err != nil {
			return fmt.Sprintf("服务器 #%d 不存在", id)
		}
	}
	if id, ok := subscribe.ExtID(t); ok {
		if _, err := s.st.GetExternalSub(ctx, id); err != nil {
			return fmt.Sprintf("外部订阅 #%d 不存在", id)
		}
	}
	return ""
}

func (s *Server) handleSaveRuleProfile(w http.ResponseWriter, r *http.Request) {
	var p model.RuleProfile
	if r.PathValue("id") != "" {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		p.ID = id
	}
	var b model.RuleProfile
	if !decodeJSON(w, r, 8<<20, &b) {
		return
	}
	ctx := r.Context()
	b.ID = p.ID
	// v0.32: owner and source are not the client's to set (a POST always
	// makes a shared profile; the store never writes them on save). An
	// owner in the body must still be the stored one: an editor opened on
	// a copy that was deleted, its id since reused, must not overwrite it.
	bodyOwner := b.OwnerDeviceID
	b.OwnerDeviceID, b.OwnerDeviceName, b.CopiedFromID, b.CopiedFromName, b.CopiedAt = nil, "", nil, "", nil
	// v0.32: the subscription-only settings of a device's private copy (兜底,
	// 接上全局规则 and the skipped global rules, 防 DNS 泄露) are hidden in its
	// editor and never read: they keep their stored values (below) and are
	// not checked, so a 兜底 whose subscription or node has gone since never
	// blocks saving the copy.
	wasPrivate := false
	if b.ID != 0 {
		cur, err := s.st.GetRuleProfile(ctx, b.ID)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		wasPrivate = cur.Private()
	}
	b.Name = strings.TrimSpace(b.Name)
	var probs []string
	if b.Name == "" || utf8.RuneCountInString(b.Name) > 64 {
		probs = append(probs, "名称不能为空，最多 64 个字符")
	}
	groups, gprobs := normGroups(b.Groups)
	b.Groups = groups
	probs = append(probs, gprobs...)
	groupIDs := map[int64]bool{}
	for _, g := range groups {
		groupIDs[g.ID] = true
	}
	if b.FinalTarget != "" && !wasPrivate {
		if m := s.validateTarget(ctx, b.FinalTarget, groupIDs); m != "" {
			probs = append(probs, "兜底："+m)
		}
	}
	if len(b.Rules) > maxProfileRules {
		probs = append(probs, fmt.Sprintf("最多 %d 条规则", maxProfileRules))
	}
	if ids, ok := normIDs(b.ExcludeGlobal, maxExcludedRules); ok || wasPrivate {
		b.ExcludeGlobal = ids
	} else {
		probs = append(probs, fmt.Sprintf("最多排除 %d 条全局规则", maxExcludedRules))
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	for i, ru := range b.Rules {
		where := fmt.Sprintf("规则 #%d", i+1)
		if m := s.validateTarget(ctx, ru.Target, groupIDs); m != "" {
			probs = append(probs, where+"："+m)
		}
		for _, x := range compiler.ValidateMatch(ru.Match, st.RuleSets) {
			probs = append(probs, where+"："+strings.TrimPrefix(x, "规则: "))
		}
		if utf8.RuneCountInString(ru.Note) > 200 {
			probs = append(probs, where+"：备注最多 200 个字符")
		}
	}
	if b.Rules == nil {
		b.Rules = []model.ProfileRule{}
	}
	if len(probs) > 0 {
		writeProblems(w, "规则方案无效", probs)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx = ctxNoCancel(r)
	var users []string
	var prev model.RuleProfile
	if b.ID != 0 {
		if prev, err = s.st.GetRuleProfile(ctx, b.ID); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if users, err = s.st.ProfileDevices(ctx, b.ID); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if prev.Private() != wasPrivate || (bodyOwner != nil && (prev.OwnerDeviceID == nil || *prev.OwnerDeviceID != *bodyOwner)) {
			writeCode(w, http.StatusConflict, "profile_replaced", "这个规则方案已经删除，现在这个编号是另一个方案。请刷新页面", nil)
			return
		}
		if prev.Private() {
			b.FinalTarget, b.InheritGlobal, b.ExcludeGlobal, b.GeoIPNoResolve = prev.FinalTarget, prev.InheritGlobal, prev.ExcludeGlobal, prev.GeoIPNoResolve
		}
	}
	// v0.20: devices use it, so it is part of the running config: check it
	// like any other rule list, then apply.
	if len(users) > 0 {
		cand := b
		cand.Rules = slices.Clone(b.Rules)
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
	}
	saved, err := s.st.SaveRuleProfile(ctx, b)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := savedProfile{RuleProfile: saved}
	switch {
	case prev.Private() && len(users) > 0: // v0.32
		res := s.applyLocked(ctx, fmt.Sprintf("修改设备 %s 专用的规则方案 %s", prev.OwnerDeviceName, saved.Name))
		out.Apply = &res
	case len(users) > 0:
		res := s.applyLocked(ctx, fmt.Sprintf("修改规则方案 %s（%d 台设备在用）", saved.Name, len(users)))
		out.Apply = &res
	}
	status := http.StatusOK
	if p.ID == 0 {
		status = http.StatusCreated
	}
	writeJSON(w, status, out)
}

// savedProfile is the saved profile plus the config apply it triggered
// (v0.20, only when devices use the profile).
type savedProfile struct {
	model.RuleProfile
	Apply *ApplyResult `json:"apply,omitempty"`
}

// normGroups (v0.17) validates and normalises the custom groups of a
// profile: names trimmed, member and keyword lists trimmed and deduped
// (never nil), new groups (id 0) numbered after the highest id. It returns
// the problems in the 规则方案无效 style.
func normGroups(in []model.ProfileGroup) ([]model.ProfileGroup, []string) {
	out := []model.ProfileGroup{}
	if len(in) > maxProfileGroups {
		return out, []string{fmt.Sprintf("最多 %d 个分组", maxProfileGroups)}
	}
	var probs []string
	ids := map[int64]bool{}
	var maxID int64
	for _, g := range in {
		if g.ID > maxID {
			maxID = g.ID
		}
	}
	names := map[string]bool{}
	for i, g := range in {
		g.Name = strings.TrimSpace(g.Name)
		where := fmt.Sprintf("分组 #%d", i+1)
		if g.Name != "" {
			where += "「" + g.Name + "」"
		}
		bad := func(format string, a ...any) { probs = append(probs, where+"："+fmt.Sprintf(format, a...)) }
		switch {
		case g.ID < 0 || g.ID > maxGroupID:
			bad("编号无效")
		case g.ID == 0:
			maxID++
			g.ID = maxID
		case ids[g.ID]:
			bad("编号 %d 重复", g.ID)
		}
		ids[g.ID] = true
		switch {
		case g.Name == "" || utf8.RuneCountInString(g.Name) > maxGroupNameRunes:
			bad("名称不能为空，最多 %d 个字符", maxGroupNameRunes)
		case strings.ContainsAny(g.Name, ",=\r\n"):
			bad("名称不能包含逗号、等号或换行")
		case subscribe.BadGroupNameStart(g.Name):
			// v0.17: Shadowrocket would read the line as a comment / section
			bad("名称不能以 # ; [ 或 // 开头")
		case subscribe.ReservedGroupName(g.Name):
			bad("名称不能用「%s」（客户端内置的名字）", g.Name)
		case names[g.Name]:
			bad("名称和其他分组重复")
		}
		names[g.Name] = true
		if !subscribe.ValidGroupKind(g.Kind) {
			bad("类型 %q 无效（可选 select、url-test、fallback、load-balance）", g.Kind)
		}
		g.Members = dedupeTrimmed(g.Members)
		g.Include, g.Exclude = dedupeTrimmed(g.Include), dedupeTrimmed(g.Exclude)
		for _, l := range [][]string{g.Include, g.Exclude} {
			if len(l) > maxGroupKeywords {
				bad("名字关键词最多 %d 个", maxGroupKeywords)
			}
			for _, k := range l {
				if utf8.RuneCountInString(k) > maxGroupKeywordLen {
					bad("名字关键词最多 %d 个字符", maxGroupKeywordLen)
					break
				}
			}
		}
		if len(g.Members) == 0 && len(g.Include) == 0 {
			bad("分组至少要有一个成员或一个名字关键词")
		}
		out = append(out, g)
	}
	// members: syntax, then group references (among the submitted ones)
	for i, g := range out {
		where := fmt.Sprintf("分组 #%d「%s」", i+1, g.Name)
		for _, m := range g.Members {
			if !subscribe.ValidMember(m) {
				probs = append(probs, fmt.Sprintf("%s：成员 %q 无效", where, m))
				continue
			}
			if msg := groupMemberMissing(m, g.ID, ids); msg != "" {
				probs = append(probs, where+"："+msg)
			}
		}
	}
	if len(probs) == 0 {
		if c := subscribe.GroupCycle(out); c != nil {
			byID := map[int64]string{}
			for _, g := range out {
				byID[g.ID] = g.Name
			}
			var path []string
			for _, id := range c {
				path = append(path, byID[id])
			}
			probs = append(probs, "分组之间不能互相包含（"+strings.Join(path, " → ")+"）")
		}
	}
	return out, probs
}

// groupMemberMissing checks that a group:<id> member m of group self names
// another submitted group (ids). v0.17: server: / ext: / node: members are
// not looked up: deleting a server, external subscription or node never
// blocks saving the profile; such a member just vanishes at render.
func groupMemberMissing(m string, self int64, ids map[int64]bool) string {
	id, ok := subscribe.GroupID(m)
	switch {
	case !ok:
		return ""
	case id == self:
		return "分组不能包含它自己"
	case !ids[id]:
		return fmt.Sprintf("成员不存在（%s）", m)
	}
	return ""
}

// dedupeTrimmed trims every entry, drops empty ones and repeats (first
// wins); never nil.
func dedupeTrimmed(l []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, x := range l {
		x = strings.TrimSpace(x)
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func (s *Server) handleDeleteRuleProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	// v0.20: never while a device uses it
	names, err := s.st.ProfileDevices(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if len(names) > 0 {
		msg := "规则方案正在被设备 " + strings.Join(names, "、") + " 使用，请先在设备的「分流规则」里换掉它"
		if p, err := s.st.GetRuleProfile(ctx, id); err == nil && p.Private() { // v0.32
			msg = fmt.Sprintf("这是设备「%s」专用的规则方案，请在设备的「分流规则」里改回共享方案或换掉它", p.OwnerDeviceName)
		}
		writeCode(w, http.StatusConflict, "rule_profile_in_use", msg, map[string]any{"devices": names})
		return
	}
	if err := s.st.DeleteRuleProfile(ctx, id); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/servers/legacy: detect an old Trojan-script install on a machine
// that has no record yet (添加服务器). Nothing is changed on it.
func (s *Server) handleDetectLegacy(w http.ResponseWriter, r *http.Request) {
	var b struct {
		relayConnFields
		HostKeyFingerprint string `json:"hostKeyFingerprint"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := r.Context()
	rl := model.Relay{SSHPort: 22, SSHUser: "root", AuthType: model.RelayAuthPassword, HostKeyFingerprint: strings.TrimSpace(b.HostKeyFingerprint)}
	p := applyConn(b.relayConnFields, &rl)
	if !reHostFP.MatchString(rl.HostKeyFingerprint) {
		p = append(p, "主机指纹格式无效")
	}
	all, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if p = append(p, applySSHVia(b.SSHVia, &rl, all)...); len(p) > 0 {
		writeProblems(w, "连接参数无效", p)
		return
	}
	creds, ok := s.credsFor(w, rl, b.Creds)
	if !ok {
		return
	}
	l, err := relay.DetectLegacy(ctx, s.dialerFor(ctx, rl), rl, creds)
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"legacy": l, "adoptable": l.Adoptable()})
}

// POST /api/servers/{id}/adopt: detect an old Trojan-script install over
// SSH and prepare its takeover: a 「Trojan · 自己的域名」 inbound with the
// detected domain on 443, and one 「旧客户端」 subscriber per old password
// carrying that password, so old clients keep working. Another protocol that
// was planned on TCP 443 moves to a free port. The takeover itself is a
// deploy with adoptLegacy:true.
func (s *Server) handleAdoptServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Credentials *relay.Credentials `json:"credentials"`
		Apply       bool               `json:"apply"` // false = detect only
		ACMEEmail   string             `json:"acmeEmail"`
		// RemoveDownload moves the old script's public download directory
		// (its packages hold the password) to /var/backups.
		RemoveDownload bool `json:"removeDownload"`
	}
	if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if rl.HostKeyFingerprint == "" {
		writeCode(w, http.StatusConflict, "untrusted", msgUntrusted, nil)
		return
	}
	auth := credsAuthType(rl.AuthType, b.Credentials) // of this request only
	if p := validateCreds(b.Credentials, auth); p != nil {
		writeProblems(w, "凭据无效", p)
		return
	}
	login := rl
	login.AuthType = auth
	creds, ok := s.credsFor(w, login, b.Credentials)
	if !ok {
		return
	}
	l, err := relay.DetectLegacy(ctx, s.dialerFor(ctx, login), login, creds)
	if err != nil {
		writeRelayErr(w, err)
		return
	}
	out := map[string]any{"legacy": l, "adoptable": l.Adoptable()}
	if !b.Apply || !l.Adoptable() {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if l.Domain == "" {
		writeProblems(w, "没有识别到旧安装使用的域名，无法自动接管", nil)
		return
	}
	s.mu.Lock()
	unlock := sync.OnceFunc(s.mu.Unlock)
	defer unlock()
	rl, err = s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if rl.DeployedAt != nil && l.Port != 0 && l.Port != 443 { // 443 may be in use by this panel
		for _, sp := range rl.Inbounds {
			if sp.Port == 443 && relay.L4Of(sp).TCP && !(sp.Protocol == "trojan" && strings.EqualFold(sp.Domain, l.Domain)) {
				writeProblems(w, "接管配置无效", []string{fmt.Sprintf("%s 正在使用 443 端口，接管会让它已有的链接失效。请先在「出口协议」里给它换一个端口并部署，再来接管", relay.InboundLabel(sp))})
				return
			}
		}
	}
	// the trojan inbound on 443
	next := rl
	next.Inbounds = append([]model.InboundSpec(nil), rl.Inbounds...)
	has := -1
	for i, sp := range next.Inbounds {
		if sp.Protocol == "trojan" && sp.Port == 443 {
			has = i
		}
	}
	sp, _ := relay.ApplyPreset("trojan-domain", model.InboundSpec{}, s.naiveOK())
	sp.Port, sp.Domain, sp.ACMEEmail = 443, l.Domain, strings.TrimSpace(b.ACMEEmail)
	relay.NormalizeInbound(&sp)
	// The old service holds TCP 443, so whatever else is planned there does
	// not run yet: give it another port.
	moved := []string{}
	for i := range next.Inbounds {
		x := &next.Inbounds[i]
		if i == has || x.Port != 443 || !relay.L4Of(*x).TCP {
			continue
		}
		if x.TLSMode == "acme" {
			writeProblems(w, "接管配置无效", []string{fmt.Sprintf("%s 也要用 TCP 443 申请证书，而 443 要留给旧客户端。请先在「出口协议」里删掉它", relay.InboundLabel(*x))})
			return
		}
		x.Port, x.PortAuto = 0, true
		moved = append(moved, x.Key)
	}
	if has >= 0 {
		sp.Key = next.Inbounds[has].Key
		next.Inbounds[has] = sp
	} else {
		next.Inbounds = append(next.Inbounds, sp)
		relay.AssignKeys(next.Inbounds, nil)
	}
	if len(moved) > 0 {
		relay.AssignPorts(&next)
	}
	if p := relay.ValidateServer(next, s.naiveOK()); len(p) > 0 {
		writeProblems(w, "接管配置无效", p)
		return
	}
	saved, err := s.saveServerFields(ctx, rl, next)
	if err != nil {
		s.writeServerStoreErr(w, err)
		return
	}
	var key string
	for _, x := range saved.Inbounds {
		if x.Protocol == "trojan" && x.Port == 443 {
			key = x.Key
		}
	}
	// one subscriber per old password, carrying it on this server only;
	// passwords already held on this inbound (a repeated adopt after a
	// failed deploy) are skipped, so retries create no duplicates.
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	have := map[string]bool{}
	ck := relay.CredKey(saved.ID, key)
	for _, x := range subs {
		if pw := s.storedCreds(x)[ck].Password; pw != "" {
			have[pw] = true
		}
	}
	created, existing := []string{}, 0
	for i, pw := range l.Passwords {
		if have[pw] {
			existing++
			continue
		}
		have[pw] = true
		name := fmt.Sprintf("旧客户端（%s）", saved.Name)
		if len(l.Passwords) > 1 {
			name = fmt.Sprintf("旧客户端 %d（%s）", i+1, saved.Name)
		}
		tok, h := newSubToken()
		sealed, err := s.sealer.SealBytes(aadSubToken, []byte(tok))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		x, err := s.st.SaveSubscriber(ctx, model.Subscriber{Name: name, Note: "接管旧服务器时由旧密码生成", TokenSealed: sealed, TokenHash: h,
			Enabled: true, AllServers: false, ServerIDs: []int64{saved.ID}, PeriodStart: s.now().UTC()})
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		creds := map[string]model.InboundSecret{relay.CredKey(saved.ID, key): {Password: pw}}
		bts, _ := json.Marshal(creds)
		sealedCreds, err := s.sealer.SealBytes(aadSubSecrets(x.ID), bts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.st.SetSubscriberSecrets(ctx, x.ID, sealedCreds); err != nil {
			s.writeStoreErr(w, err)
			return
		}
		created = append(created, name)
	}
	out["moved"] = movedPorts(saved, moved)
	if b.RemoveDownload && l.DownloadDir != "" {
		d := s.dialerFor(ctx, login)
		unlock() // a slow server must not hold up the panel
		if err := relay.RemoveLegacyDownload(ctx, d, login, creds, l); err != nil {
			out["downloadError"] = relay.Redact(err.Error(), creds.Secrets()...)
		} else {
			out["downloadRemoved"] = true
		}
	}
	out["created"] = created
	out["existing"] = existing
	out["inboundKey"] = key
	writeJSON(w, http.StatusOK, out)
}

// movedPorts names the protocols of keys with their new port.
func movedPorts(r model.Relay, keys []string) []string {
	out := []string{}
	for _, sp := range r.Inbounds {
		for _, k := range keys {
			if sp.Key == k {
				out = append(out, fmt.Sprintf("%s → %d", relay.InboundLabel(sp), sp.Port))
			}
		}
	}
	return out
}

// writeRelayErr writes an SSH / remote error as 502 with the relay error body.
func writeRelayErr(w http.ResponseWriter, err error) {
	body := relayErrBody(err, "")
	writeJSON(w, http.StatusBadGateway, body)
}
