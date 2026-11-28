package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
)

// ApplyResult is the "apply" object of mutating responses.
type ApplyResult struct {
	OK        bool   `json:"ok"`
	VersionID int64  `json:"versionId"`
	Status    string `json:"status"` // applied | check_failed | start_failed | skipped | invalid
	Error     string `json:"error"`
}

// snapshot loads everything the compiler needs from the DB.
func (s *Server) snapshot(ctx context.Context) (compiler.Input, error) {
	in := compiler.Input{ClashAPIListen: s.clash, ClashAPISecret: s.secret}
	var err error
	if in.Settings, err = s.st.GetSettings(ctx); err != nil {
		return in, err
	}
	if in.Nodes, err = s.st.ListNodes(ctx); err != nil {
		return in, err
	}
	if in.Devices, err = s.st.ListDevices(ctx); err != nil {
		return in, err
	}
	if in.GlobalRules, err = s.st.GetGlobalRules(ctx); err != nil {
		return in, err
	}
	return in, nil
}

// Apply compiles the current DB state and applies it (taking the mutation
// lock). Used at boot and by POST /api/apply.
func (s *Server) Apply(ctx context.Context, reason string) ApplyResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyLocked(ctx, reason)
}

// applyLocked must be called with s.mu held.
func (s *Server) applyLocked(ctx context.Context, reason string) ApplyResult {
	in, err := s.snapshot(ctx)
	if err != nil {
		s.log.Error("apply: load state", "err", err)
		return ApplyResult{Status: "invalid", Error: "读取数据库失败：" + err.Error()}
	}
	cfg, err := compiler.Compile(in)
	if err != nil {
		var ve *compiler.ValidationError
		msg := err.Error()
		if errors.As(err, &ve) {
			msg = strings.Join(ve.Problems, "\n")
		}
		s.log.Warn("apply: config invalid", "reason", reason, "problems", msg)
		return ApplyResult{Status: "invalid", Error: msg}
	}

	res := ApplyResult{}
	aerr := s.rt.Apply(ctx, cfg)
	var ce *runtime.CheckError
	var se *runtime.StartError
	switch {
	case aerr == nil:
		res.Status, res.OK = "applied", true
	case errors.Is(aerr, runtime.ErrUnavailable):
		res.Status, res.Error = "skipped", "未找到 sing-box 可执行文件，配置已生成但未应用"
	case errors.As(aerr, &ce):
		res.Status, res.Error = "check_failed", ce.Output
	case errors.As(aerr, &se):
		res.Status, res.Error = "start_failed", se.Output
	default:
		res.Status, res.Error = "start_failed", aerr.Error()
	}

	v, err := s.st.AddConfigVersion(ctx, model.ConfigVersion{
		Reason: reason,
		Status: res.Status,
		Error:  res.Error,
		Config: string(cfg),
	})
	if err != nil {
		s.log.Error("apply: save version", "err", err)
	} else {
		res.VersionID = v.ID
	}
	lvl := s.log.Info
	if !res.OK && res.Status != "skipped" {
		lvl = s.log.Warn
	}
	lvl("apply", "reason", reason, "status", res.Status, "version", res.VersionID, "error", res.Error)
	return res
}

// --- status / settings / config ---

type singboxStatus struct {
	Available bool       `json:"available"`
	Version   string     `json:"version"`
	Running   bool       `json:"running"`
	PID       int        `json:"pid"`
	StartedAt *time.Time `json:"startedAt"`
	LastError string     `json:"lastError"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rs := s.rt.Status()
	sb := singboxStatus{Available: rs.Available, Version: rs.Version, Running: rs.Running,
		PID: rs.PID, LastError: rs.LastError}
	if !rs.StartedAt.IsZero() {
		t := rs.StartedAt
		sb.StartedAt = &t
	}
	vs, err := s.st.ListConfigVersions(ctx, 1)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	var last *model.ConfigVersion
	if len(vs) > 0 {
		last = &vs[0]
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	counts := map[string]int{"devices": len(devs), "nodes": len(nodes), "devicesEnabled": 0, "nodesEnabled": 0}
	for _, d := range devs {
		if d.Enabled {
			counts["devicesEnabled"]++
		}
	}
	for _, n := range nodes {
		if n.Enabled {
			counts["nodesEnabled"]++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     s.ver,
		"singbox":     sb,
		"lastVersion": last,
		"counts":      counts,
		"proxy":       map[string]any{"listen": st.ProxyListen, "port": st.ProxyPort, "publicHost": st.PublicHost},
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": st})
}

func validateSettingsExtra(st model.Settings) []string {
	var p []string
	if !strings.HasPrefix(st.LatencyTestURL, "http://") && !strings.HasPrefix(st.LatencyTestURL, "https://") {
		p = append(p, "设置: 测速地址必须是 http(s) URL")
	}
	if u, err := url.Parse(st.ExitCheckURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		p = append(p, "设置: 出口检测地址必须是 http(s) URL")
	}
	if !validUA(st.SubscriptionUA) {
		p = append(p, fmt.Sprintf("设置: 订阅 User-Agent 不能为空，最多 %d 个可打印 ASCII 字符", maxSubscriptionUA))
	}
	if len(st.PublicHost) > 253 || strings.ContainsAny(st.PublicHost, " /@") {
		p = append(p, "设置: 公网地址无效")
	}
	return p
}

// validUA reports whether ua is a non-empty, printable-ASCII header value.
func validUA(ua string) bool {
	if ua == "" || len(ua) > maxSubscriptionUA {
		return false
	}
	for i := 0; i < len(ua); i++ {
		if ua[i] < 0x20 || ua[i] > 0x7e {
			return false
		}
	}
	return true
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var st model.Settings
	if !decodeJSON(w, r, maxBodyBytes, &st) {
		return
	}
	def := model.DefaultSettings()
	st.ProxyListen = strings.TrimSpace(st.ProxyListen)
	st.PublicHost = strings.TrimSpace(st.PublicHost)
	fill := func(v *string, d string) {
		*v = strings.TrimSpace(*v)
		if *v == "" {
			*v = d
		}
	}
	fill(&st.ProxyListen, def.ProxyListen)
	fill(&st.DNSDirect, def.DNSDirect)
	fill(&st.GeositeURL, def.GeositeURL)
	fill(&st.GeoIPURL, def.GeoIPURL)
	fill(&st.LatencyTestURL, def.LatencyTestURL)
	fill(&st.LogLevel, def.LogLevel)
	fill(&st.ExitCheckURL, def.ExitCheckURL)
	fill(&st.SubscriptionUA, def.SubscriptionUA)
	if st.RuleSetDetour == "" {
		st.RuleSetDetour = def.RuleSetDetour
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	in, err := s.snapshot(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	in.Settings = st
	problems := validateSettingsExtra(st)
	if problems == nil {
		problems = s.fullCheck(ctx, in)
	}
	if len(problems) > 0 {
		writeProblems(w, "设置校验失败", problems)
		return
	}
	if err := s.st.SaveSettings(ctx, st); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	saved, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	apply := s.applyLocked(ctx, "修改全局设置")
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved, "apply": apply})
}

func (s *Server) handleConfigCurrent(w http.ResponseWriter, r *http.Request) {
	in, err := s.snapshot(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	cfg, err := compiler.Compile(in)
	if err != nil {
		var ve *compiler.ValidationError
		if errors.As(err, &ve) {
			writeProblems(w, "当前配置无效", ve.Problems)
			return
		}
		writeProblems(w, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"config": string(cfg)})
}

func (s *Server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	vs, err := s.st.ListConfigVersions(r.Context(), 50)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if vs == nil {
		vs = []model.ConfigVersion{}
	}
	for i := range vs {
		vs[i].Config = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
}

func (s *Server) handleGetVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := s.st.GetConfigVersion(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": v})
}

func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"apply": s.Apply(ctxNoCancel(r), "手动重新应用")})
}
