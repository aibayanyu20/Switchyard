package api

// v0.10 规则方案 (rule profiles) and 接管旧服务器 (adoption).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

const maxProfileRules = 500

func (s *Server) handleListRuleProfiles(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.ListRuleProfiles(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// validateTarget checks a subscription target and that its server /
// external subscription exists.
func (s *Server) validateTarget(ctx context.Context, t string) string {
	if !subscribe.ValidTarget(t) {
		return fmt.Sprintf("出口 %q 无效", t)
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
	b.Name = strings.TrimSpace(b.Name)
	var probs []string
	if b.Name == "" || utf8.RuneCountInString(b.Name) > 64 {
		probs = append(probs, "名称不能为空，最多 64 个字符")
	}
	if b.FinalTarget != "" {
		if m := s.validateTarget(ctx, b.FinalTarget); m != "" {
			probs = append(probs, "兜底："+m)
		}
	}
	if len(b.Rules) > maxProfileRules {
		probs = append(probs, fmt.Sprintf("最多 %d 条规则", maxProfileRules))
	}
	if ids, ok := normIDs(b.ExcludeGlobal, maxExcludedRules); ok {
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
		if m := s.validateTarget(ctx, ru.Target); m != "" {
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
	saved, err := s.st.SaveRuleProfile(ctxNoCancel(r), b)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	status := http.StatusOK
	if p.ID == 0 {
		status = http.StatusCreated
	}
	writeJSON(w, status, saved)
}

func (s *Server) handleDeleteRuleProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	err := s.st.DeleteRuleProfile(ctxNoCancel(r), id)
	s.mu.Unlock()
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/servers/{id}/adopt: detect an old Trojan-script install over
// SSH and prepare its takeover: a 「Trojan · 自己的域名」 inbound with the
// detected domain on 443, and one 「旧客户端」 subscriber per old password
// carrying that password, so old clients keep working. The takeover itself
// is a deploy with adoptLegacy:true.
func (s *Server) handleAdoptServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Credentials *relay.Credentials `json:"credentials"`
		Apply       bool               `json:"apply"` // false = detect only
		ACMEEmail   string             `json:"acmeEmail"`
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
	creds, ok := s.credsFor(w, rl, b.Credentials)
	if !ok {
		return
	}
	l, err := relay.DetectLegacy(ctx, s.dialer, rl, creds)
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
	defer s.mu.Unlock()
	rl, err = s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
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
	if has >= 0 {
		sp.Key = next.Inbounds[has].Key
		next.Inbounds[has] = sp
	} else {
		next.Inbounds = append(next.Inbounds, sp)
		relay.AssignKeys(next.Inbounds, nil)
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
	saved, err = s.initServerSecrets(ctx, saved)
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
	out["created"] = created
	out["existing"] = existing
	out["inboundKey"] = key
	writeJSON(w, http.StatusOK, out)
}

// writeRelayErr writes an SSH / remote error as 502 with the relay error body.
func writeRelayErr(w http.ResponseWriter, err error) {
	body := relayErrBody(err, "")
	writeJSON(w, http.StatusBadGateway, body)
}
