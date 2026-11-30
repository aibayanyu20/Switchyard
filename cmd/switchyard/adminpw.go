package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"switchyard/internal/api"
)

// Exit codes of "switchyard admin-password".
const (
	exitOK      = 0
	exitFailure = 1 // could not open / write the database
	exitUsage   = 2 // bad flags or unusable password / username
)

// adminPasswordCmd implements "switchyard admin-password [-data DIR]
// [-init] [-username NAME]": it sets the admin password (and with -username
// the username), and returns the process exit code. From a terminal it
// prompts twice with echo off; otherwise the first line of stdin is the
// password. Safe while the server is running (SQLite WAL + busy timeout);
// the running server notices the new password hash and logs out every
// existing web session on its next request.
func adminPasswordCmd(args []string, stdin io.Reader, stderr io.Writer) int {
	fs := flag.NewFlagSet("admin-password", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "", "data directory holding switchyard.db (default: $SWITCHYARD_DATA_DIR, /var/lib/switchyard, /data, ./data)")
	initDB := fs.Bool("init", false, "create switchyard.db if it does not exist yet")
	username := fs.String("username", "", "also set the admin username (3-32 of A-Z a-z 0-9 - _)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: switchyard admin-password [-data DIR] [-init] [-username NAME]")
		fmt.Fprintln(stderr, "  在终端里运行会提示输入两次新密码（不回显）；也可以从 stdin 第一行读取：")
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
	name := ""
	if *username != "" {
		var p string
		if name, p = api.ValidateUsername(*username); p != "" {
			fmt.Fprintln(stderr, "admin-password: "+p)
			return exitUsage
		}
	}

	pw, code := readNewPassword(stdin, stderr)
	if code != exitOK {
		return code
	}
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

	st, _ := openAdminStore("admin-password", *dataDir, *initDB, stderr)
	if st == nil {
		return exitFailure
	}
	defer st.Close()
	ctx := context.Background()
	hash, err := api.HashAdminPassword(pw)
	if err != nil {
		fmt.Fprintf(stderr, "admin-password: hash: %v\n", err)
		return exitFailure
	}
	if name == "" {
		if name, err = st.AdminUsername(ctx); err != nil {
			fmt.Fprintf(stderr, "admin-password: read username: %v\n", err)
			return exitFailure
		}
	}
	// SetAdminAccount also removes a pending first-run setup link.
	if err := st.SetAdminAccount(ctx, name, hash); err != nil {
		fmt.Fprintf(stderr, "admin-password: save: %v\n", err)
		return exitFailure
	}
	fmt.Fprintf(stderr, "已重置。用户名：%s，用新密码登录即可。\n", name)
	fmt.Fprintln(stderr, "所有已登录的浏览器都已退出登录。")
	return exitOK
}

// readNewPassword reads the new password: from a terminal it prompts twice
// (echo off via stty when possible), otherwise it takes the first line.
func readNewPassword(stdin io.Reader, stderr io.Writer) (string, int) {
	return readSecret(stdin, stderr, "admin-password", "新密码", "再输入一次：")
}

// readSecret reads a password: from a terminal it prompts (echo off via
// stty when possible), asking a second time with confirm unless confirm is
// ""; otherwise it takes the first line of stdin.
func readSecret(stdin io.Reader, stderr io.Writer, cmd, prompt, confirm string) (string, int) {
	rd := bufio.NewReader(stdin)
	f, isFile := stdin.(*os.File)
	if !isFile || !isTerminal(f) {
		line, err := rd.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintf(stderr, "%s: read stdin: %v\n", cmd, err)
			return "", exitFailure
		}
		return strings.TrimRight(line, "\r\n"), exitOK
	}
	echoOff := stty(f, "-echo") == nil
	if echoOff {
		// Ctrl-C / SIGTERM would skip the deferred restore and leave the
		// terminal without echo: restore it from a signal handler too.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		done := make(chan struct{})
		go func() {
			select {
			case <-sig:
				_ = stty(f, "echo")
				fmt.Fprintln(stderr)
				os.Exit(130)
			case <-done:
			}
		}()
		defer func() {
			signal.Stop(sig)
			close(done)
			_ = stty(f, "echo")
		}()
		fmt.Fprint(stderr, prompt+"：")
	} else {
		fmt.Fprint(stderr, prompt+"（注意：输入会显示在屏幕上）：")
	}
	first, err := rd.ReadString('\n')
	if echoOff {
		fmt.Fprintln(stderr)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintf(stderr, "%s: read: %v\n", cmd, err)
		return "", exitFailure
	}
	first = strings.TrimRight(first, "\r\n")
	if confirm == "" {
		return first, exitOK
	}
	fmt.Fprint(stderr, confirm)
	second, err := rd.ReadString('\n')
	if echoOff {
		fmt.Fprintln(stderr)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintf(stderr, "%s: read: %v\n", cmd, err)
		return "", exitFailure
	}
	if first != strings.TrimRight(second, "\r\n") {
		fmt.Fprintln(stderr, "两次输入的密码不一样")
		return "", exitUsage
	}
	return first, exitOK
}

// stty runs "stty ARG" on the terminal tty (no extra dependencies).
func stty(tty *os.File, arg string) error {
	cmd := exec.Command("stty", arg)
	cmd.Stdin = tty
	return cmd.Run()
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
