package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"switchyard/internal/api"
	"switchyard/internal/store"
)

// Exit codes of "switchyard admin-password".
const (
	exitOK      = 0
	exitFailure = 1 // could not open / write the database
	exitUsage   = 2 // bad flags or unusable password
)

// adminPasswordCmd implements "switchyard admin-password -data DIR": it
// reads the new admin password from the first line of stdin, stores its
// bcrypt hash and returns the process exit code. Safe while the server is
// running (SQLite WAL + busy timeout); existing sessions stay valid until
// they expire or the server restarts.
func adminPasswordCmd(args []string, stdin io.Reader, stderr io.Writer) int {
	fs := flag.NewFlagSet("admin-password", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "", "data directory holding switchyard.db (required)")
	initDB := fs.Bool("init", false, "create switchyard.db if it does not exist yet")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: switchyard admin-password -data DIR [-init]  (new password on the first line of stdin)")
		fmt.Fprintln(stderr, "  e.g. echo 'new-password' | switchyard admin-password -data /var/lib/switchyard")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "admin-password: unexpected argument %q (the password is read from stdin, not the command line)\n", fs.Arg(0))
		return exitUsage
	}
	if *dataDir == "" {
		fmt.Fprintln(stderr, "admin-password: -data DIR is required (the server's data directory, e.g. /var/lib/switchyard)")
		return exitUsage
	}

	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintf(stderr, "admin-password: read stdin: %v\n", err)
		return exitFailure
	}
	pw := strings.TrimRight(line, "\r\n")
	switch {
	case pw == "":
		fmt.Fprintln(stderr, "admin-password: no password on stdin (pipe it in, e.g. echo 'new-password' | switchyard admin-password -data DIR)")
		return exitUsage
	case len(pw) < 8:
		fmt.Fprintln(stderr, "admin-password: password must be at least 8 characters / 密码至少 8 个字符")
		return exitUsage
	case len(pw) > 72:
		fmt.Fprintln(stderr, "admin-password: password must be at most 72 bytes / 密码最多 72 字节")
		return exitUsage
	}

	dir, err := absDir(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "admin-password: resolve data dir: %v\n", err)
		return exitFailure
	}
	dbPath := filepath.Join(dir, "switchyard.db")
	if msg := checkDataDir(dir, dbPath, *initDB); msg != "" {
		fmt.Fprintln(stderr, "admin-password: "+msg)
		return exitFailure
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "admin-password: open %s: %v\n", dbPath, err)
		return exitFailure
	}
	defer st.Close()
	hash, err := api.HashAdminPassword(pw)
	if err != nil {
		fmt.Fprintf(stderr, "admin-password: hash: %v\n", err)
		return exitFailure
	}
	if err := st.SetAdminPasswordHash(context.Background(), hash); err != nil {
		fmt.Fprintf(stderr, "admin-password: save: %v\n", err)
		return exitFailure
	}
	fmt.Fprintf(stderr, "admin password updated in %s\n", dbPath)
	return exitOK
}

// checkDataDir guards against silently creating a fresh database in the
// wrong place (a typo in -data would otherwise "succeed" while the real
// server keeps its old password). The data directory must already exist;
// a missing switchyard.db is only created with -init, or when the directory
// is empty (a fresh install where install.sh just created it).
func checkDataDir(dir, dbPath string, initDB bool) string {
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Sprintf("data dir %s does not exist / 数据目录不存在（检查 -data 是否与服务的 -data 一致）", dir)
	case err != nil:
		return fmt.Sprintf("data dir %s: %v", dir, err)
	case !fi.IsDir():
		return fmt.Sprintf("data dir %s is not a directory / 不是目录", dir)
	}
	if _, err := os.Stat(dbPath); err == nil {
		return ""
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Sprintf("%s: %v", dbPath, err)
	}
	if initDB {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Sprintf("read data dir %s: %v", dir, err)
	}
	if len(entries) == 0 {
		return ""
	}
	return fmt.Sprintf("%s not found / 未找到数据库（-data 指错了目录？确需新建请加 -init）", dbPath)
}
