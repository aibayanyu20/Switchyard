package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"golang.org/x/crypto/bcrypt"

	"switchyard/internal/backup"
	"switchyard/internal/upgrade"
)

// 备份与迁移: POST /api/system/backup/export|inspect|restore,
// GET /api/system/backup/last, DELETE /api/system/backup/pending, and,
// while no admin exists, POST /api/auth/setup/inspect|restore and
// GET /api/auth/setup/last-restore.

const (
	maxBackupUpload = 512 << 20
	maxBackupField  = 4 << 10
	// restartDelay lets the 202 reach the browser before the process exits.
	restartDelay = 500 * time.Millisecond
	// RestartExitCode is the exit code after a staged restore; systemd
	// (Restart=on-failure) and Docker restart policies start us again.
	RestartExitCode = 75

	codeBadAdminPassword = "bad_admin_password"
	codeWeakPassword     = "weak_password"
	codeBadPassword      = "bad_password"
	codeBadFile          = "bad_file"
	codeTooNew           = "too_new"
	codeTooLarge         = "too_large"
	codeIncompatible     = "incompatible"
	codeBusy             = "busy"
	codeTokenFirst       = "token_first"
	codeApplying         = "applying"
	codeNoRestore        = "no_restore"

	msgBadBackupFile = "这不是 Switchyard 备份文件，或者文件不完整"
)

// supervisedDefault reports whether something restarts us after an exit:
// systemd sets INVOCATION_ID for every unit it starts; in Docker the
// container restart policy does it.
func (s *Server) supervisedDefault() bool {
	if os.Getenv("INVOCATION_ID") != "" {
		return true
	}
	if p := s.upPaths.DockerEnv; p != "" {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AdminPassword string `json:"adminPassword"`
		Password      string `json:"password"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &body) {
		return
	}
	if len(body.Password) < backup.MinPasswordLen {
		writeErrorCode(w, http.StatusBadRequest, codeWeakPassword, "备份密码至少 8 个字符")
		return
	}
	if len(body.Password) > 1024 {
		writeErrorCode(w, http.StatusBadRequest, codeWeakPassword, "备份密码太长")
		return
	}
	ip := peerIP(r)
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(body.AdminPassword)) != nil {
		outcome = attemptFailed
		writeErrorCode(w, http.StatusForbidden, codeBadAdminPassword, "管理员密码不对")
		return
	}
	outcome = attemptOK
	if s.dataDir == "" {
		writeError(w, http.StatusInternalServerError, "没有数据目录，无法备份")
		return
	}
	now := s.now()
	snap, err := backup.TakeSnapshot(r.Context(), s.st, s.dataDir, s.ver, now)
	if err != nil {
		s.log.Error("backup: snapshot", "err", err)
		writeError(w, http.StatusInternalServerError, "备份失败："+err.Error())
		return
	}
	defer snap.Close()
	name := backup.FileName(backup.Hostname(), now.Local())
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	// FileName only produces [A-Za-z0-9.-], so quoting needs no escaping.
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.FormatInt(snap.Size(), 10))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if err := snap.WriteTo(w, body.Password); err != nil {
		s.log.Warn("backup: download interrupted", "err", err)
		return
	}
	s.log.Info("backup exported", "file", name, "ip", ip)
}

// backupUpload is a multipart upload: the file, streamed to a temporary
// file in the data dir, and the small text fields.
type backupUpload struct {
	path   string
	fields map[string]string
}

func (u *backupUpload) cleanup() {
	if u != nil && u.path != "" {
		_ = os.Remove(u.path)
	}
}

func (u *backupUpload) flag(name string) bool {
	switch u.fields[name] {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

// readBackupUpload reads a multipart/form-data body with the fields
// "file" (≤ 512 MiB), "password", "token", "adminPassword", "keepLocal"
// and "keepAccount". check (optional) sees every text field as soon as it
// arrives, and is called with ("file", "") when the file part starts,
// before a byte of it is stored: credentials must come before the file.
// Returning false aborts (check wrote the response). On failure it writes
// the response and returns false; on success the caller must cleanup().
func (s *Server) readBackupUpload(w http.ResponseWriter, r *http.Request, check func(name, val string) bool) (*backupUpload, bool) {
	if s.dataDir == "" {
		writeError(w, http.StatusInternalServerError, "没有数据目录，无法恢复")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupUpload+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, codeBadFile, "请选择备份文件（multipart/form-data 的 file 字段）")
		return nil, false
	}
	u := &backupUpload{fields: map[string]string{}}
	ok := false
	defer func() {
		if !ok {
			u.cleanup()
		}
	}()
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeUploadErr(w, err)
			return nil, false
		}
		name := part.FormName()
		switch name {
		case "file":
			if u.path != "" {
				writeErrorCode(w, http.StatusBadRequest, codeBadFile, "一次只能上传一个备份文件")
				return nil, false
			}
			if check != nil && !check(name, "") {
				return nil, false
			}
			f, err := backup.CreateTemp(s.dataDir, "upload-*.sybak")
			if err != nil {
				writeError(w, http.StatusInternalServerError, "无法保存上传的文件："+err.Error())
				return nil, false
			}
			u.path = f.Name()
			n, err := io.Copy(f, io.LimitReader(part, maxBackupUpload+1))
			cerr := f.Close()
			if err == nil {
				err = cerr
			}
			if err != nil {
				writeUploadErr(w, err)
				return nil, false
			}
			if n > maxBackupUpload {
				writeErrorCode(w, http.StatusRequestEntityTooLarge, codeTooLarge, "备份文件不能超过 512 MiB")
				return nil, false
			}
		case "password", "token", "adminPassword", "keepLocal", "keepAccount":
			b, err := io.ReadAll(io.LimitReader(part, maxBackupField+1))
			if err != nil {
				writeUploadErr(w, err)
				return nil, false
			}
			if len(b) > maxBackupField {
				writeInvalid(w, "字段 "+name+" 太长")
				return nil, false
			}
			u.fields[name] = string(b)
			if check != nil && !check(name, string(b)) {
				return nil, false
			}
		}
		part.Close()
	}
	if u.path == "" {
		writeErrorCode(w, http.StatusBadRequest, codeBadFile, "请选择备份文件")
		return nil, false
	}
	ok = true
	return u, true
}

func writeUploadErr(w http.ResponseWriter, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeErrorCode(w, http.StatusRequestEntityTooLarge, codeTooLarge, "备份文件不能超过 512 MiB")
		return
	}
	writeErrorCode(w, http.StatusBadRequest, codeBadFile, "上传没有完成，请重试")
}

// writeBackupErr maps backup.Extract / Validate / Stage errors.
func (s *Server) writeBackupErr(w http.ResponseWriter, err error) {
	var tn *backup.TooNewError
	switch {
	case errors.Is(err, backup.ErrBadPassword):
		writeErrorCode(w, http.StatusBadRequest, codeBadPassword, backup.ErrBadPassword.Error())
	case errors.Is(err, backup.ErrBadFile):
		writeErrorCode(w, http.StatusBadRequest, codeBadFile, msgBadBackupFile)
	case errors.As(err, &tn):
		writeErrorCode(w, http.StatusConflict, codeTooNew, tn.Error())
	default:
		s.log.Error("backup", "err", err)
		writeError(w, http.StatusInternalServerError, "内部错误："+err.Error())
	}
}

type inspectResponse struct {
	Manifest   backup.Manifest `json:"manifest"`
	Compatible bool            `json:"compatible"`
	Problem    string          `json:"problem"`
}

// inspectUpload decrypts and checks u and writes the inspect response.
func (s *Server) inspectUpload(w http.ResponseWriter, r *http.Request, u *backupUpload) {
	f, err := os.Open(u.path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	m, p, err := backup.Inspect(r.Context(), f, u.fields["password"], s.dataDir)
	if err != nil {
		s.writeBackupErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inspectResponse{Manifest: m, Compatible: p == "", Problem: string(p)})
}

func (s *Server) handleBackupInspect(w http.ResponseWriter, r *http.Request) {
	u, ok := s.readBackupUpload(w, r, nil)
	if !ok {
		return
	}
	defer u.cleanup()
	s.inspectUpload(w, r, u)
}

// stageUpload stages u for the next start; on success it returns true and
// has written nothing.
func (s *Server) stageUpload(w http.ResponseWriter, r *http.Request, u *backupUpload, opts backup.StageOptions) bool {
	if !s.backupMu.TryLock() {
		writeErrorCode(w, http.StatusConflict, codeBusy, "另一个恢复正在进行，请稍后再试")
		return false
	}
	defer s.backupMu.Unlock()
	f, err := os.Open(u.path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	defer f.Close()
	m, p, err := backup.Stage(ctxNoCancel(r), s.st, s.dataDir, f, u.fields["password"], opts, s.now())
	if err != nil {
		s.writeBackupErr(w, err)
		return false
	}
	if p != "" {
		writeErrorCode(w, http.StatusBadRequest, codeIncompatible, string(p))
		return false
	}
	s.log.Info("restore staged", "from", m.Hostname, "appVersion", m.AppVersion, "createdAt", m.CreatedAt,
		"keepLocal", opts.KeepLocal, "keepAccount", opts.KeepAccount, "ip", peerIP(r))
	return true
}

type restoreResponse struct {
	Restarting bool         `json:"restarting"`
	Mode       upgrade.Mode `json:"mode"`
	Message    string       `json:"message"`
}

// finishRestore answers 202 and, when a supervisor will start us again,
// exits shortly after (normal shutdown; the next start applies the
// staged restore).
func (s *Server) finishRestore(w http.ResponseWriter) {
	resp := restoreResponse{Mode: s.upgradeMode()}
	resp.Restarting = s.restart != nil && s.supervised()
	if resp.Restarting {
		resp.Message = "备份已就绪，Switchyard 正在重启并完成恢复。大约 10–30 秒后刷新页面，用备份里的（或保留的）管理员账号登录。"
	} else {
		resp.Message = "备份已就绪，但 Switchyard 不能自己重启。请手动重启 Switchyard（先停止再启动），启动时会完成恢复；重启之前不会有任何改动。"
	}
	writeJSON(w, http.StatusAccepted, resp)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if resp.Restarting {
		restart := s.restart
		s.log.Warn("restarting to apply the restore")
		time.AfterFunc(restartDelay, restart)
	}
}

// handleBackupRestore replaces everything, the admin account included, so
// like export it needs the current admin password (field
// "adminPassword", sent before "file"; rate limited per client), not just
// a session.
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	ip := peerIP(r)
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	verified := false
	checkAdmin := func(pw string) bool {
		hash, err := s.st.AdminPasswordHash(r.Context())
		if err != nil {
			s.writeStoreErr(w, err)
			return false
		}
		if pw == "" || hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
			outcome = attemptFailed
			s.log.Warn("backup restore with a wrong admin password", "ip", ip)
			writeErrorCode(w, http.StatusForbidden, codeBadAdminPassword, "管理员密码不对")
			return false
		}
		verified = true
		return true
	}
	u, ok := s.readBackupUpload(w, r, func(name, val string) bool {
		switch name {
		case "adminPassword":
			return checkAdmin(val)
		case "file":
			if !verified {
				outcome = attemptFailed
				writeErrorCode(w, http.StatusForbidden, codeBadAdminPassword, "需要当前管理员密码（adminPassword 字段要在 file 之前发送）")
				return false
			}
		}
		return true
	})
	if !ok {
		return
	}
	defer u.cleanup()
	outcome = attemptOK
	opts := backup.StageOptions{KeepLocal: u.flag("keepLocal"), KeepAccount: u.flag("keepAccount")}
	if !s.stageUpload(w, r, u, opts) {
		return
	}
	s.finishRestore(w)
}

type lastRestoreResponse struct {
	backup.LastRestore
	// Pending: a restore is staged and waits for the next start;
	// PendingRestore says which.
	Pending        bool                   `json:"pending"`
	PendingRestore *backup.PendingRestore `json:"pendingRestore,omitempty"`
}

func (s *Server) handleBackupLast(w http.ResponseWriter, r *http.Request) {
	lr, err := backup.ReadLastRestore(r.Context(), s.st)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	resp := lastRestoreResponse{LastRestore: lr}
	if s.dataDir != "" {
		resp.PendingRestore = backup.ReadPending(s.dataDir)
		resp.Pending = resp.PendingRestore != nil
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCancelPendingRestore drops a staged restore before it is applied
// (DELETE /api/system/backup/pending). It only puts things back the way
// they are, so a session is enough.
func (s *Server) handleCancelPendingRestore(w http.ResponseWriter, r *http.Request) {
	if s.dataDir == "" {
		writeError(w, http.StatusInternalServerError, "没有数据目录")
		return
	}
	if !s.backupMu.TryLock() {
		writeErrorCode(w, http.StatusConflict, codeBusy, "另一个恢复正在进行，请稍后再试")
		return
	}
	defer s.backupMu.Unlock()
	p := backup.ReadPending(s.dataDir)
	if err := backup.Cancel(s.dataDir); err != nil {
		if errors.Is(err, backup.ErrApplying) {
			writeErrorCode(w, http.StatusConflict, codeApplying, "恢复正在应用中，无法取消")
			return
		}
		s.log.Error("backup: cancel the staged restore", "err", err)
		writeError(w, http.StatusInternalServerError, "取消失败："+err.Error())
		return
	}
	if p != nil {
		s.log.Info("staged restore cancelled", "from", p.From, "createdAt", p.CreatedAt, "ip", peerIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": p != nil})
}

// setupLastRestore is GET /api/auth/setup/last-restore: whether the last
// restore worked and why not. Public, so it answers only while no admin
// exists (after a first-run restore that failed and was rolled back) and
// says nothing else about the instance.
type setupLastRestore struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func (s *Server) handleSetupLastRestore(w http.ResponseWriter, r *http.Request) {
	if !s.unclaimed(w, r) {
		return
	}
	lr, err := backup.ReadLastRestore(r.Context(), s.st)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if lr.RestoredAt == "" {
		writeErrorCode(w, http.StatusNotFound, codeNoRestore, "没有恢复记录")
		return
	}
	writeJSON(w, http.StatusOK, setupLastRestore{OK: lr.OK, Error: lr.Error})
}

// setupUpload guards the first-run restore endpoints exactly like
// POST /api/auth/setup: only while no admin exists, with a valid setup
// token (field "token", which must come before "file": a file part
// without an accepted token is refused with 400 token_first before a byte
// of it is stored), rate limited per client.
func (s *Server) setupUpload(w http.ResponseWriter, r *http.Request, then func(u *backupUpload) attemptOutcome) {
	ip := peerIP(r)
	if ok, wait := s.reserveAttempt(ip); !ok {
		writeThrottled(w, wait)
		return
	}
	outcome := attemptAborted
	defer func() { s.finishAttempt(ip, outcome) }()
	ctx := ctxNoCancel(r)
	if !s.unclaimed(w, r) {
		return
	}
	tokenOK := false
	checkToken := func(tok string) bool {
		code, err := s.checkSetupToken(ctx, tok)
		if err != nil {
			s.writeStoreErr(w, err)
			return false
		}
		switch code {
		case codeTokenInvalid:
			outcome = attemptFailed
			s.log.Warn("setup restore with an invalid token", "ip", ip)
			writeErrorCode(w, http.StatusForbidden, codeTokenInvalid, "设置链接无效")
			return false
		case codeTokenExpired:
			writeErrorCode(w, http.StatusForbidden, codeTokenExpired, "设置链接已过期")
			return false
		}
		tokenOK = true
		return true
	}
	u, ok := s.readBackupUpload(w, r, func(name, val string) bool {
		switch name {
		case "token":
			return checkToken(val)
		case "file":
			if !tokenOK {
				outcome = attemptFailed
				writeErrorCode(w, http.StatusBadRequest, codeTokenFirst, "设置链接的 token 要在文件之前发送")
				return false
			}
		}
		return true
	})
	if !ok {
		return
	}
	defer u.cleanup()
	if !tokenOK && !checkToken(u.fields["token"]) {
		return
	}
	outcome = then(u)
}

// unclaimed writes 409 already_setup and returns false once an admin exists.
func (s *Server) unclaimed(w http.ResponseWriter, r *http.Request) bool {
	hash, err := s.st.AdminPasswordHash(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return false
	}
	if hash != "" {
		writeErrorCode(w, http.StatusConflict, codeAlreadySetup, msgAlreadySetup)
		return false
	}
	return true
}

func (s *Server) handleSetupBackupInspect(w http.ResponseWriter, r *http.Request) {
	s.setupUpload(w, r, func(u *backupUpload) attemptOutcome {
		s.inspectUpload(w, r, u)
		return attemptOK
	})
}

func (s *Server) handleSetupBackupRestore(w http.ResponseWriter, r *http.Request) {
	s.setupUpload(w, r, func(u *backupUpload) attemptOutcome {
		// Serialise with POST /api/auth/setup and check again: nobody may
		// have claimed the instance meanwhile.
		s.mu.Lock()
		defer s.mu.Unlock()
		ctx := ctxNoCancel(r)
		if !s.unclaimed(w, r) {
			return attemptOK
		}
		if code, err := s.checkSetupToken(ctx, u.fields["token"]); err != nil || code != "" {
			writeErrorCode(w, http.StatusForbidden, codeTokenInvalid, "设置链接无效")
			return attemptFailed
		}
		// The account always comes from the backup.
		opts := backup.StageOptions{KeepLocal: u.flag("keepLocal"), KeepAccount: false}
		if !s.stageUpload(w, r, u, opts) {
			return attemptOK
		}
		// The setup link is used up: nobody can claim the instance before
		// the restore is applied (a failed restore prints a new link).
		if err := s.st.ClearSetupToken(ctx); err != nil {
			s.log.Warn("setup restore: clear the setup token", "err", err)
		}
		s.finishRestore(w)
		return attemptOK
	})
}
