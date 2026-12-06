package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/backup"
	"switchyard/internal/model"
	"switchyard/internal/store"
)

func makeInstance(t *testing.T, admin string, nodes int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.SetAdminAccount(ctx, admin, "hash-"+admin); err != nil {
		t.Fatal(err)
	}
	for i := range nodes {
		if _, err := st.CreateNodes(ctx, []model.Node{{Name: "n" + string(rune('a'+i)), Enabled: true,
			Outbound: json.RawMessage(`{"type":"socks","server":"1.2.3.4","server_port":1080}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBackupRestoreCmd(t *testing.T) {
	src := makeInstance(t, "alice", 3)
	dst := makeInstance(t, "bob", 0)
	out := filepath.Join(t.TempDir(), "x.sybak")
	run := func(f func([]string, *bytes.Buffer, *bytes.Buffer) int, args ...string) (int, string) {
		var o, e bytes.Buffer
		code := f(args, &o, &e)
		return code, o.String() + e.String()
	}
	bk := func(args []string, o, e *bytes.Buffer) int { return backupCmd(args, strings.NewReader(""), o, e) }
	rs := func(args []string, o, e *bytes.Buffer) int { return restoreCmd(args, strings.NewReader(""), o, e) }

	// v0.32 连接 page log files: never in a backup, untouched by a restore
	putLog := func(dir, name, body string) {
		logs := filepath.Join(dir, "logs", "connections")
		if err := os.MkdirAll(logs, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logs, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	putLog(src, "requests-2026-12-05.jsonl.gz", "from-src")
	putLog(dst, "requests-2026-12-06.jsonl", "on-dst\n")

	t.Setenv(backupPasswordEnv, "short")
	if code, msg := run(bk, "-data", src, "-out", out); code != exitUsage {
		t.Fatalf("short password: %d %s", code, msg)
	}
	t.Setenv(backupPasswordEnv, "backup-pass-1")
	if code, msg := run(bk, "-data", src, "-out", out); code != exitOK || !strings.Contains(msg, "节点 3") {
		t.Fatalf("backup: %d %s", code, msg)
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup file: %v %v", fi, err)
	}
	if code, _ := run(bk, "-data", src, "-out", out); code != exitFailure {
		t.Fatal("overwrote an existing file")
	}
	if code, _ := run(rs, "-data", dst); code != exitUsage {
		t.Fatal("restore without a file")
	}

	t.Setenv(backupPasswordEnv, "wrong-password")
	if code, msg := run(rs, "-data", dst, out); code != exitFailure || !strings.Contains(msg, "密码不对") {
		t.Fatalf("wrong password: %d %s", code, msg)
	}
	if backup.Pending(dst) {
		t.Fatal("staged with a wrong password")
	}
	t.Setenv(backupPasswordEnv, "backup-pass-1")
	// flags after FILE work too
	if code, msg := run(rs, "-data", dst, out, "-keep-account=false"); code != exitOK || !strings.Contains(msg, "重启") {
		t.Fatalf("restore: %d %s", code, msg)
	}
	if !backup.Pending(dst) {
		t.Fatal("not staged")
	}
	if res, err := backup.ApplyPending(dst, slog.New(slog.DiscardHandler), time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply %+v", res)
	}
	if u := storedUsername(t, dst); u != "alice" {
		t.Fatalf("username %s", u)
	}
	if ents, _ := os.ReadDir(filepath.Join(dst, "logs", "connections")); len(ents) != 1 || ents[0].Name() != "requests-2026-12-06.jsonl" {
		t.Fatalf("log files after the restore: %v", ents)
	}
	st, err := store.Open(filepath.Join(dst, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n, _ := st.ListNodes(context.Background()); len(n) != 3 {
		t.Fatalf("nodes %d", len(n))
	}
}

// A restore whose rollback fails must stop the boot before store.Open can
// create a fresh (unclaimed) database over the half-restored data dir.
func TestApplyStagedRestoreRefusesToStart(t *testing.T) {
	src := makeInstance(t, "alice", 1)
	dst := makeInstance(t, "bob", 0)
	out := filepath.Join(t.TempDir(), "x.sybak")
	t.Setenv(backupPasswordEnv, "backup-pass-1")
	var o bytes.Buffer
	if code := backupCmd([]string{"-data", src, "-out", out}, strings.NewReader(""), &o, &o); code != exitOK {
		t.Fatal(o.String())
	}
	if code := restoreCmd([]string{"-data", dst, out}, strings.NewReader(""), &o, &o); code != exitOK {
		t.Fatal(o.String())
	}
	// An apply that moved the old database aside and then got stuck, with
	// a placed marker the rollback cannot trust.
	before := filepath.Join(dst, backup.BeforePrefix+"20260101-000000")
	if err := os.Mkdir(before, 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dst, "switchyard.db")
	if err := os.Rename(db, filepath.Join(before, "switchyard.db")); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(dst, backup.StagingDir)
	if err := os.WriteFile(filepath.Join(staging, "applying"), []byte(filepath.Base(before)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "placed"), []byte("switchyard.d"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	err := applyStagedRestore(dst, log)
	if err == nil || !strings.Contains(err.Error(), before) || !strings.Contains(logBuf.String(), "不会启动") {
		t.Fatalf("err %v, log %s", err, logBuf.String())
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("a database was created")
	}
	if !backup.Pending(dst) {
		t.Fatal("the restore markers were dropped")
	}
	// Once the marker is readable again, the next start puts bob back.
	if err := os.WriteFile(filepath.Join(staging, "placed"), []byte("switchyard.db\nend\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyStagedRestore(dst, log); err != nil {
		t.Fatal(err)
	}
	if u := storedUsername(t, dst); u != "bob" {
		t.Fatalf("username %s", u)
	}
}
