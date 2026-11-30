package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/backup"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
	"switchyard/internal/upgrade"
)

const backupPW = "backup-pass-1"

// newDataEnv is newEnv with a real data dir (switchyard.db, relay key).
func newDataEnv(t *testing.T) (*testEnv, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	rt := runtime.New(runtime.Options{Binary: "/nonexistent/sing-box", WorkDir: filepath.Join(dir, "sing-box"), ClashAPI: "127.0.0.1:1", Secret: "s3cret"})
	srv := New(Options{Store: st, Runtime: rt, ClashAPI: "127.0.0.1:1", ClashSecret: "s3cret", Logger: slog.New(slog.DiscardHandler),
		SingBox: "/nonexistent/sing-box", DataDir: dir, Version: "v0.0.1-test"})
	srv.guard = newFakeGuard().guard()
	none := filepath.Join(dir, "none")
	srv.upPaths = upgrade.Paths{HelperUnit: none, ServiceUnit: none, DockerEnv: none}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	e := &testEnv{t: t, srv: srv, ts: ts, c: &http.Client{Jar: jar}, st: st}
	if err := st.SetSetupToken(context.Background(), testSetupToken, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return e, dir
}

// resetThrottle forgets the failed attempts (tests making many on purpose).
func (s *Server) resetThrottle() {
	s.thrMu.Lock()
	defer s.thrMu.Unlock()
	clear(s.failures)
}

func (e *testEnv) setup() {
	e.t.Helper()
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
}

// upload posts a multipart form; fields are sent in order, the file last
// unless a field is named "file".
func (e *testEnv) upload(path string, file []byte, fields [][2]string, origin bool) resp {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	writeFile := func() {
		if file != nil {
			fw, _ := mw.CreateFormFile("file", "x.sybak")
			_, _ = fw.Write(file)
			file = nil
		}
	}
	for _, f := range fields {
		if f[0] == "file" {
			writeFile()
			continue
		}
		_ = mw.WriteField(f[0], f[1])
	}
	writeFile()
	mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if origin {
		req.Header.Set("Origin", e.ts.URL)
	}
	res, err := e.c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: data, hdr: res.Header}
}

func exportBackup(t *testing.T, e *testEnv) []byte {
	t.Helper()
	r := e.mustStatus(e.do("POST", "/api/system/backup/export", map[string]string{"adminPassword": "password123", "password": backupPW}), 200)
	if r.hdr.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("content type %q", r.hdr.Get("Content-Type"))
	}
	_, params, err := mime.ParseMediaType(r.hdr.Get("Content-Disposition"))
	if err != nil || !strings.HasPrefix(params["filename"], "switchyard-backup-") || !strings.HasSuffix(params["filename"], ".sybak") {
		t.Fatalf("disposition %q", r.hdr.Get("Content-Disposition"))
	}
	if n, _ := strconv.Atoi(r.hdr.Get("Content-Length")); n != len(r.body) {
		t.Fatalf("Content-Length %s, body %d", r.hdr.Get("Content-Length"), len(r.body))
	}
	return r.body
}

func TestBackupExportInspectRestore(t *testing.T) {
	e, dir := newDataEnv(t)
	e.setup()
	ctx := context.Background()
	if _, err := e.st.CreateNodes(ctx, []model.Node{{Name: "n1", Enabled: true,
		Outbound: []byte(`{"type":"socks","server":"1.2.3.4","server_port":1080}`)}}); err != nil {
		t.Fatal(err)
	}

	// export
	if c := errCode(t, e.mustStatus(e.do("POST", "/api/system/backup/export", map[string]string{"adminPassword": "password123", "password": "short"}), 400)); c != codeWeakPassword {
		t.Fatalf("weak: %s", c)
	}
	if c := errCode(t, e.mustStatus(e.do("POST", "/api/system/backup/export", map[string]string{"adminPassword": "nope-nope", "password": backupPW}), 403)); c != codeBadAdminPassword {
		t.Fatalf("bad admin: %s", c)
	}
	data := exportBackup(t, e)

	// inspect
	var ins inspectResponse
	e.mustStatus(e.upload("/api/system/backup/inspect", data, [][2]string{{"password", backupPW}}, true), 200).json(t, &ins)
	if !ins.Compatible || ins.Problem != "" || ins.Manifest.Counts.Nodes != 1 || ins.Manifest.AppVersion != "v0.0.1-test" || ins.Manifest.Format != 1 {
		t.Fatalf("inspect %+v", ins)
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/inspect", data, [][2]string{{"password", "wrong-password"}}, true), 400)); c != codeBadPassword {
		t.Fatalf("wrong pw: %s", c)
	}
	tampered := append([]byte(nil), data...)
	tampered[len(tampered)-5] ^= 1
	if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/inspect", tampered, [][2]string{{"password", backupPW}}, true), 400)); c != codeBadPassword {
		t.Fatalf("tampered: %s", c)
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/inspect", []byte("hello world"), [][2]string{{"password", backupPW}}, true), 400)); c != codeBadFile {
		t.Fatalf("not a backup: %s", c)
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/inspect", nil, [][2]string{{"password", backupPW}}, true), 400)); c != codeBadFile {
		t.Fatalf("no file: %s", c)
	}
	// A multipart POST without Origin / Sec-Fetch-Site is refused.
	e.mustStatus(e.upload("/api/system/backup/inspect", data, [][2]string{{"password", backupPW}}, false), 403)
	// too new
	snap, err := backup.TakeSnapshot(ctx, e.st, dir, "v99.1.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snap.Manifest.Schema = store.SchemaVersion() + 1
	var nb bytes.Buffer
	if err := snap.WriteTo(&nb, backupPW); err != nil {
		t.Fatal(err)
	}
	snap.Close()
	r := e.mustStatus(e.upload("/api/system/backup/inspect", nb.Bytes(), [][2]string{{"password", backupPW}}, true), 409)
	if errCode(t, r) != codeTooNew || !strings.Contains(string(r.body), "v99.1.0") {
		t.Fatalf("too new: %s", r.body)
	}

	// restore needs the current admin password, before the file
	for name, fields := range map[string][][2]string{
		"none":       {{"password", backupPW}},
		"wrong":      {{"adminPassword", "nope-nope"}, {"password", backupPW}},
		"after file": {{"password", backupPW}, {"file", ""}, {"adminPassword", "password123"}},
	} {
		if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/restore", data, fields, true), 403)); c != codeBadAdminPassword {
			t.Fatalf("%s admin password: %s", name, c)
		}
	}
	if backup.Pending(dir) {
		t.Fatal("staged without the admin password")
	}
	e.srv.resetThrottle()

	// restore: manual mode, no restart
	var rr restoreResponse
	e.mustStatus(e.upload("/api/system/backup/restore", data, [][2]string{{"adminPassword", "password123"}, {"password", backupPW}, {"keepLocal", "0"}}, true), 202).json(t, &rr)
	if rr.Restarting || rr.Mode != upgrade.ModeManual || rr.Message == "" {
		t.Fatalf("restore %+v", rr)
	}
	if !backup.Pending(dir) {
		t.Fatal("not staged")
	}
	var last lastRestoreResponse
	e.mustStatus(e.do("GET", "/api/system/backup/last", nil), 200).json(t, &last)
	if !last.Pending || last.RestoredAt != "" || last.PendingRestore == nil || last.PendingRestore.From != backup.Hostname() ||
		last.PendingRestore.CreatedAt == "" || last.PendingRestore.StagedAt == "" || last.PendingRestore.AppVersion != "v0.0.1-test" {
		t.Fatalf("last %+v %+v", last, last.PendingRestore)
	}

	// cancel the staged restore
	var cancelled map[string]bool
	e.mustStatus(e.do("DELETE", "/api/system/backup/pending", nil), 200).json(t, &cancelled)
	if !cancelled["cancelled"] || backup.Pending(dir) {
		t.Fatalf("cancel %v", cancelled)
	}
	last = lastRestoreResponse{}
	e.mustStatus(e.do("GET", "/api/system/backup/last", nil), 200).json(t, &last)
	if last.Pending || last.PendingRestore != nil {
		t.Fatalf("still pending %+v", last)
	}
	e.mustStatus(e.do("DELETE", "/api/system/backup/pending", nil), 200).json(t, &cancelled)
	if cancelled["cancelled"] {
		t.Fatal("cancelled nothing")
	}
	// An apply in progress (or interrupted) cannot be cancelled.
	e.mustStatus(e.upload("/api/system/backup/restore", data, [][2]string{{"adminPassword", "password123"}, {"password", backupPW}}, true), 202)
	applying := filepath.Join(dir, backup.StagingDir, "applying")
	if err := os.WriteFile(applying, []byte(backup.BeforePrefix+"x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := errCode(t, e.mustStatus(e.do("DELETE", "/api/system/backup/pending", nil), 409)); c != codeApplying {
		t.Fatalf("cancel while applying: %s", c)
	}
	if err := os.Remove(applying); err != nil {
		t.Fatal(err)
	}

	// restore with a supervisor: asks for the restart after answering
	restarted := make(chan struct{}, 1)
	e.srv.restart = func() { restarted <- struct{}{} }
	e.srv.supervised = func() bool { return true }
	e.mustStatus(e.upload("/api/system/backup/restore", data, [][2]string{{"adminPassword", "password123"}, {"password", backupPW}}, true), 202).json(t, &rr)
	if !rr.Restarting {
		t.Fatalf("restore %+v", rr)
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("no restart requested")
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/system/backup/restore", data, [][2]string{{"adminPassword", "password123"}, {"password", "wrong-password"}}, true), 400)); c != codeBadPassword {
		t.Fatalf("restore wrong pw: %s", c)
	}

	// Temporary files are gone.
	if m, _ := filepath.Glob(filepath.Join(dir, ".backup-tmp-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}

	// Apply (what the next boot does) and read the result.
	if res, err := backup.ApplyPending(dir, slog.New(slog.DiscardHandler), time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply %+v", res)
	}
}

func TestBackupRoutesNeedLogin(t *testing.T) {
	e, _ := newDataEnv(t)
	e.mustStatus(e.do("POST", "/api/system/backup/export", map[string]string{"adminPassword": "x", "password": backupPW}), 401)
	e.mustStatus(e.do("GET", "/api/system/backup/last", nil), 401)
	e.mustStatus(e.do("DELETE", "/api/system/backup/pending", nil), 401)
	e.mustStatus(e.upload("/api/system/backup/inspect", []byte("x"), [][2]string{{"password", backupPW}}, true), 401)
	e.mustStatus(e.upload("/api/system/backup/restore", []byte("x"), [][2]string{{"password", backupPW}}, true), 401)
}

func TestSetupRestore(t *testing.T) {
	// A backup from another instance.
	src, _ := newDataEnv(t)
	src.setup()
	data := exportBackup(t, src)

	e, dir := newDataEnv(t)
	// The token must come before the file; a file without one is refused
	// before it is stored.
	if c := errCode(t, e.mustStatus(e.upload("/api/auth/setup/inspect", data, [][2]string{{"password", backupPW}}, true), 400)); c != codeTokenFirst {
		t.Fatalf("no token: %s", c)
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/auth/setup/restore", data, [][2]string{{"password", backupPW}, {"file", ""}, {"token", testSetupToken}}, true), 400)); c != codeTokenFirst {
		t.Fatalf("token after the file: %s", c)
	}
	if c := errCode(t, e.mustStatus(e.upload("/api/auth/setup/restore", data, [][2]string{{"token", "wrong"}, {"password", backupPW}}, true), 403)); c != codeTokenInvalid {
		t.Fatalf("bad token: %s", c)
	}
	var ins inspectResponse
	e.mustStatus(e.upload("/api/auth/setup/inspect", data, [][2]string{{"token", testSetupToken}, {"password", backupPW}}, true), 200).json(t, &ins)
	if !ins.Compatible {
		t.Fatalf("inspect %+v", ins)
	}
	e.srv.resetThrottle()
	if c := errCode(t, e.mustStatus(e.upload("/api/auth/setup/restore", data, [][2]string{{"token", testSetupToken}, {"password", "wrong-password"}}, true), 400)); c != codeBadPassword {
		t.Fatalf("wrong pw: %s", c)
	}
	var rr restoreResponse
	e.mustStatus(e.upload("/api/auth/setup/restore", data, [][2]string{{"token", testSetupToken}, {"password", backupPW}}, true), 202).json(t, &rr)
	if !backup.Pending(dir) {
		t.Fatal("not staged")
	}
	// The setup link is used up.
	if tok, _, _ := e.st.SetupToken(context.Background()); tok != "" {
		t.Fatal("setup token still valid")
	}
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 403)

	// Once claimed, the setup routes are closed.
	claimed, _ := newDataEnv(t)
	claimed.setup()
	if c := errCode(t, claimed.mustStatus(claimed.upload("/api/auth/setup/restore", data, [][2]string{{"token", testSetupToken}, {"password", backupPW}}, true), 409)); c != codeAlreadySetup {
		t.Fatalf("claimed: %s", c)
	}
	if c := errCode(t, claimed.mustStatus(claimed.upload("/api/auth/setup/inspect", data, [][2]string{{"token", testSetupToken}, {"password", backupPW}}, true), 409)); c != codeAlreadySetup {
		t.Fatalf("claimed inspect: %s", c)
	}

	if c := errCode(t, claimed.mustStatus(claimed.do("GET", "/api/auth/setup/last-restore", nil), 409)); c != codeAlreadySetup {
		t.Fatalf("claimed last-restore: %s", c)
	}

	// The account comes from the backup.
	e.st.Close()
	if res, err := backup.ApplyPending(dir, slog.New(slog.DiscardHandler), time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply %+v", res)
	}
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if h, _ := st.AdminPasswordHash(context.Background()); h == "" {
		t.Fatal("no admin after a setup restore")
	}
}

func TestSetupLastRestore(t *testing.T) {
	e, _ := newDataEnv(t)
	if c := errCode(t, e.mustStatus(e.do("GET", "/api/auth/setup/last-restore", nil), 404)); c != codeNoRestore {
		t.Fatalf("none: %s", c)
	}
	lr := backup.LastRestore{RestoredAt: "2026-01-01T00:00:00Z", From: "secret-host", Error: "恢复失败，已还原为恢复前的数据：x", RolledBack: true, BackupDir: "before-restore-x"}
	b, _ := json.Marshal(lr)
	if err := e.st.SetLastRestore(context.Background(), string(b)); err != nil {
		t.Fatal(err)
	}
	r := e.mustStatus(e.do("GET", "/api/auth/setup/last-restore", nil), 200)
	var got map[string]any
	r.json(t, &got)
	if len(got) != 2 || got["ok"] != false || got["error"] != lr.Error {
		t.Fatalf("got %s", r.body)
	}
	e.setup()
	e.mustStatus(e.do("GET", "/api/auth/setup/last-restore", nil), 409)
}
