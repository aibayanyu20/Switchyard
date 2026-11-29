package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"switchyard/internal/store"
)

func storedHash(t *testing.T, dir string) string {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, err := st.AdminPasswordHash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func storedUsername(t *testing.T, dir string) string {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "switchyard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.AdminUsername(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAdminPasswordCmd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, args ...string) (int, string) {
		var errb bytes.Buffer
		code := adminPasswordCmd(args, strings.NewReader(stdin), &errb)
		return code, errb.String()
	}

	cases := []struct {
		name, stdin string
		args        []string
		code        int
		msg         string
	}{
		{"empty stdin", "", []string{"-data", dir}, exitUsage, "no password"},
		{"blank line", "\nlongpassword\n", []string{"-data", dir}, exitUsage, "no password"},
		{"too short", "short\n", []string{"-data", dir}, exitUsage, "at least 8"},
		{"too long", strings.Repeat("x", 73) + "\n", []string{"-data", dir}, exitUsage, "at most 72"},
		{"bad flag", "password123\n", []string{"-nope"}, exitUsage, "flag provided but not defined"},
		{"bad username", "password123\n", []string{"-data", dir, "-username", "a b"}, exitUsage, "用户名需要"},
		{"positional arg", "password123\n", []string{"-data", dir, "password123"}, exitUsage, "unexpected argument"},
	}
	for _, c := range cases {
		code, msg := run(c.stdin, c.args...)
		if code != c.code || !strings.Contains(msg, c.msg) {
			t.Errorf("%s: code %d msg %q; want %d containing %q", c.name, code, msg, c.code, c.msg)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "switchyard.db")); err == nil {
		t.Fatal("rejected input created the database")
	}

	// Only the first line counts; CRLF is stripped; spaces are kept.
	code, msg := run("my secret pw\r\nsecond line\n", "-data", dir)
	if code != exitOK || !strings.Contains(msg, "用户名：admin") {
		t.Fatalf("set: code %d msg %q", code, msg)
	}
	h := storedHash(t, dir)
	if bcrypt.CompareHashAndPassword([]byte(h), []byte("my secret pw")) != nil {
		t.Fatalf("stored hash does not match the first line")
	}

	// No trailing newline; overwrite an existing password.
	if code, msg := run("another-password", "-data", dir); code != exitOK {
		t.Fatalf("overwrite: %d %q", code, msg)
	}
	h2 := storedHash(t, dir)
	if h2 == h || bcrypt.CompareHashAndPassword([]byte(h2), []byte("another-password")) != nil {
		t.Fatal("overwrite did not store the new password")
	}

	// Unopenable database path -> exitFailure.
	bad := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(bad, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, msg := run("password123\n", "-data", bad); code != exitFailure || msg == "" {
		t.Fatalf("bad data dir: %d %q", code, msg)
	}

	// A wrong -data must fail instead of creating a new, unused database.
	typo := filepath.Join(t.TempDir(), "typo-dir")
	if code, msg := run("password123\n", "-data", typo); code != exitFailure || !strings.Contains(msg, "does not exist") {
		t.Fatalf("missing dir: %d %q", code, msg)
	}
	if _, err := os.Stat(typo); err == nil {
		t.Fatal("missing data dir was created")
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, msg := run("password123\n", "-data", other); code != exitFailure || !strings.Contains(msg, "-init") {
		t.Fatalf("non-empty dir without db: %d %q", code, msg)
	}
	if _, err := os.Stat(filepath.Join(other, "switchyard.db")); err == nil {
		t.Fatal("database created without -init")
	}
	if code, msg := run("password123\n", "-data", other, "-init"); code != exitOK {
		t.Fatalf("-init: %d %q", code, msg)
	}
	if h := storedHash(t, other); bcrypt.CompareHashAndPassword([]byte(h), []byte("password123")) != nil {
		t.Fatal("-init did not store the password")
	}

	// -username sets the username too; the password stays the given one.
	if code, msg := run("password456\n", "-data", dir, "-username", " Home_1 "); code != exitOK || !strings.Contains(msg, "用户名：Home_1") {
		t.Fatalf("-username: %d %q", code, msg)
	}
	if u := storedUsername(t, dir); u != "Home_1" {
		t.Fatalf("username %q", u)
	}
	// Without -username the stored username is kept.
	if code, msg := run("password789\n", "-data", dir); code != exitOK || !strings.Contains(msg, "用户名：Home_1") {
		t.Fatalf("keep username: %d %q", code, msg)
	}

	// No -data: $SWITCHYARD_DATA_DIR is used.
	t.Setenv("SWITCHYARD_DATA_DIR", other)
	if code, msg := run("password999\n"); code != exitOK {
		t.Fatalf("env data dir: %d %q", code, msg)
	}
	if h := storedHash(t, other); bcrypt.CompareHashAndPassword([]byte(h), []byte("password999")) != nil {
		t.Fatal("env data dir not used")
	}

	if code, _ := run("", "-h"); code != exitOK {
		t.Fatalf("-h exit %d", code)
	}
}

// TestBinarySubcommandAndVersion builds the binary with an injected version
// and checks the subcommand dispatch and -version.
func TestBinarySubcommandAndVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "switchyard")
	build := exec.Command("go", "build", "-ldflags", "-X main.version=v9.9.9-test", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "v9.9.9-test" {
		t.Fatalf("-version: %q %v", out, err)
	}

	dir := t.TempDir()
	cmd := exec.Command(bin, "admin-password", "-data", dir)
	cmd.Stdin = strings.NewReader("short\n")
	if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState.ExitCode() != exitUsage {
		t.Fatalf("short password: exit %d %q", cmd.ProcessState.ExitCode(), out)
	}
	cmd = exec.Command(bin, "admin-password", "-data", dir)
	cmd.Stdin = strings.NewReader("password123\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("admin-password: %v %q", err, out)
	}
	if h := storedHash(t, dir); bcrypt.CompareHashAndPassword([]byte(h), []byte("password123")) != nil {
		t.Fatal("binary did not store the password")
	}
}
