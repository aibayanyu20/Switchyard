package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	goruntime "runtime"
	"time"

	"switchyard/internal/upgrade"
)

// 检查版本 / 一键升级: GET /api/system/version, POST /api/system/version/check,
// GET|POST /api/system/upgrade, PUT /api/system/upgrade/settings, and the
// background check that drives the optional auto-upgrade.

const (
	versionMaxAge       = 6 * time.Hour    // GET /api/system/version re-checks after this
	versionWindowMaxAge = time.Hour        // … and during the auto-upgrade window
	versionRetryAfter   = 10 * time.Minute // a failed background check is retried after this
	versionCheckTimeout = 20 * time.Second
	upgradeTickInterval = 15 * time.Minute
)

// versionCache is the last release check (shared by the API and the loop).
type versionCache struct {
	info    *upgrade.Info
	err     string
	errAt   time.Time
	checkMu sync1 // one release check at a time
}

// sync1 is a 1-slot semaphore that honours ctx (a hung check must not
// block every GET forever).
type sync1 chan struct{}

func (c sync1) lock(ctx context.Context) bool {
	select {
	case c <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c sync1) unlock() { <-c }

// versionResponse is GET /api/system/version.
type versionResponse struct {
	upgrade.Info
	// Mode: panel (一键升级 works), docker, systemd-legacy or manual.
	Mode upgrade.Mode `json:"mode"`
	// Command to run on the server when Mode is not panel.
	Command     string `json:"command"`
	AutoUpgrade bool   `json:"autoUpgrade"`
	// Error of the last check ("" when it worked); Info may be older.
	Error string `json:"error"`
}

func (s *Server) upgradeMode() upgrade.Mode {
	return upgrade.DetectMode(s.upPaths, s.dataDir)
}

// checkVersion returns the cached release info, checking again when it is
// older than maxAge (force: always). It returns the error of this check
// ("" when the cached value was used or the check worked).
func (s *Server) checkVersion(ctx context.Context, force bool, maxAge time.Duration) (*upgrade.Info, string) {
	if !s.upCache.checkMu.lock(ctx) {
		return s.cachedVersion()
	}
	defer s.upCache.checkMu.unlock()
	s.upMu.Lock()
	info, errAt := s.upCache.info, s.upCache.errAt
	s.upMu.Unlock()
	now := s.now()
	if !force {
		if info != nil && now.Sub(info.CheckedAt) < maxAge {
			return info, ""
		}
		if !errAt.IsZero() && now.Sub(errAt) < versionRetryAfter {
			return s.cachedVersion()
		}
	}
	cctx, cancel := context.WithTimeout(ctx, versionCheckTimeout)
	defer cancel()
	got, err := upgrade.Check(cctx, s.upHTTP, s.upAPI, s.ver, goruntime.GOARCH)
	s.upMu.Lock()
	defer s.upMu.Unlock()
	if err != nil {
		s.upCache.err, s.upCache.errAt = err.Error(), now
		s.log.Info("version check failed", "err", err)
		return s.upCache.info, s.upCache.err
	}
	got.CheckedAt = now
	s.upCache.info, s.upCache.err, s.upCache.errAt = &got, "", time.Time{}
	return &got, ""
}

func (s *Server) cachedVersion() (*upgrade.Info, string) {
	s.upMu.Lock()
	defer s.upMu.Unlock()
	return s.upCache.info, s.upCache.err
}

func (s *Server) versionResponse(ctx context.Context, info *upgrade.Info, errMsg string) versionResponse {
	resp := versionResponse{Info: upgrade.Info{Current: s.ver}, Error: errMsg}
	if info != nil {
		resp.Info = *info
	}
	resp.Mode = s.upgradeMode()
	resp.Command = upgrade.Command(resp.Mode)
	if st, err := s.st.GetSettings(ctx); err == nil {
		resp.AutoUpgrade = st.Upgrade.AutoUpgrade
	}
	return resp
}

func (s *Server) handleSystemVersion(w http.ResponseWriter, r *http.Request) {
	info, errMsg := s.checkVersion(r.Context(), false, versionMaxAge)
	writeJSON(w, http.StatusOK, s.versionResponse(r.Context(), info, errMsg))
}

func (s *Server) handleCheckVersion(w http.ResponseWriter, r *http.Request) {
	info, errMsg := s.checkVersion(r.Context(), true, 0)
	if errMsg != "" {
		writeCode(w, http.StatusBadGateway, "version_check_failed", "检查版本失败："+errMsg, nil)
		return
	}
	writeJSON(w, http.StatusOK, s.versionResponse(r.Context(), info, ""))
}

// upgradeStatusResponse is GET /api/system/upgrade.
type upgradeStatusResponse struct {
	upgrade.Status
	Mode    upgrade.Mode `json:"mode"`
	Current string       `json:"current"`
}

func (s *Server) handleUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	resp := upgradeStatusResponse{Mode: s.upgradeMode(), Current: s.ver}
	if s.dataDir != "" {
		st, err := upgrade.ReadStatus(s.dataDir)
		if err != nil {
			s.log.Warn("read upgrade status", "err", err)
		}
		resp.Status = st
	}
	writeJSON(w, http.StatusOK, resp)
}

// writeUpgradeUnsupported is the 409 for installs the panel cannot upgrade:
// the command to run on the server instead.
func writeUpgradeUnsupported(w http.ResponseWriter, mode upgrade.Mode) {
	var msg string
	switch mode {
	case upgrade.ModeDocker:
		msg = "这是 Docker 部署，不能在面板里升级：在服务器上 docker-compose.yml 所在的目录运行下面的命令，拉取新镜像"
	case upgrade.ModeLegacy:
		msg = "这台服务器还没有装面板升级组件：先在服务器上运行一次下面的命令，以后就能在面板里一键升级"
	default:
		msg = "这台服务器不是用一键安装脚本（systemd 服务）装的，不能在面板里升级：在服务器上运行下面的命令升级"
	}
	writeCode(w, http.StatusConflict, "upgrade_unsupported", msg,
		map[string]any{"mode": mode, "command": upgrade.Command(mode)})
}

func (s *Server) handleStartUpgrade(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string `json:"version"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "JSON 格式错误："+err.Error())
		return
	}
	mode := s.upgradeMode()
	if mode != upgrade.ModePanel {
		writeUpgradeUnsupported(w, mode)
		return
	}
	info, _ := s.cachedVersion()
	version := body.Version
	if version == "" {
		version = "latest"
		if info != nil && upgrade.ValidTag(info.Latest) {
			version = info.Latest
		}
	}
	if version != "latest" && !upgrade.ValidTag(version) {
		writeError(w, http.StatusBadRequest, "版本号无效，例如 v0.12.0")
		return
	}
	if info != nil && version == info.Latest && !info.AssetOK {
		writeCode(w, http.StatusConflict, "upgrade_no_package",
			"新版本 "+version+" 还没有这台服务器（linux/"+goruntime.GOARCH+"）的安装包，请稍后再试", nil)
		return
	}
	switch err := upgrade.Request(s.dataDir, version, s.now()); {
	case errors.Is(err, upgrade.ErrBusy):
		writeCode(w, http.StatusConflict, "upgrade_busy", "已经在升级了，请等它完成", nil)
		return
	case err != nil:
		s.log.Error("request upgrade", "err", err)
		writeError(w, http.StatusInternalServerError, "无法开始升级："+err.Error())
		return
	}
	s.log.Info("upgrade requested", "from", s.ver, "to", version)
	st, _ := upgrade.ReadStatus(s.dataDir)
	writeJSON(w, http.StatusAccepted, map[string]any{"version": version, "status": st})
}

func (s *Server) handlePutUpgradeSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AutoUpgrade *bool `json:"autoUpgrade"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if body.AutoUpgrade == nil {
		writeError(w, http.StatusBadRequest, "缺少 autoUpgrade")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := ctxNoCancel(r)
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st.Upgrade.AutoUpgrade = *body.AutoUpgrade
	if err := s.st.SaveSettings(ctx, st); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"upgrade": st.Upgrade, "mode": s.upgradeMode()})
}

// RunUpgradeCheck keeps the release check fresh (every 6 hours) and, when
// Settings.Upgrade.AutoUpgrade is on, requests the upgrade between 03:00
// and 05:00 local time. Stops with ctx.
func (s *Server) RunUpgradeCheck(ctx context.Context) {
	t := time.NewTicker(s.upEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.upgradeTick(ctx, s.now())
	}
}

// upgradeTick is one round of RunUpgradeCheck.
func (s *Server) upgradeTick(ctx context.Context, now time.Time) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return
	}
	auto := st.Upgrade.AutoUpgrade
	maxAge := versionMaxAge
	if auto && upgrade.InAutoWindow(now) {
		maxAge = versionWindowMaxAge
	}
	info, _ := s.checkVersion(ctx, false, maxAge)
	if !auto || info == nil || s.dataDir == "" || s.upgradeMode() != upgrade.ModePanel {
		return
	}
	mem := upgrade.LoadMemory(s.dataDir)
	status, _ := upgrade.ReadStatus(s.dataDir)
	changed := mem.NoteStatus(status)
	if upgrade.ShouldAutoUpgrade(auto, *info, upgrade.ModePanel, now, mem) && !status.Busy(now) {
		if err := upgrade.Request(s.dataDir, info.Latest, now); err != nil {
			s.log.Warn("auto upgrade request", "err", err)
		} else {
			s.log.Info("auto upgrade requested", "from", s.ver, "to", info.Latest)
			mem.LastTag, mem.LastAt = info.Latest, now
			changed = true
		}
	}
	if changed {
		if err := upgrade.SaveMemory(s.dataDir, mem); err != nil {
			s.log.Warn("save upgrade memory", "err", err)
		}
	}
}
