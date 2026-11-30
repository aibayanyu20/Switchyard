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
	"time"

	"switchyard/internal/backup"
)

// backupPasswordEnv supplies the backup / restore password without a prompt.
const backupPasswordEnv = "SWITCHYARD_BACKUP_PASSWORD"

// backupPassword returns the password from $SWITCHYARD_BACKUP_PASSWORD or
// asks on the terminal (twice when confirm), or reads stdin's first line.
func backupPassword(cmd string, stdin io.Reader, stderr io.Writer, confirm bool) (string, int) {
	if pw := os.Getenv(backupPasswordEnv); pw != "" {
		return pw, exitOK
	}
	again := ""
	if confirm {
		again = "再输入一次："
	}
	pw, code := readSecret(stdin, stderr, cmd, "备份密码", again)
	if code != exitOK {
		return "", code
	}
	if pw == "" {
		fmt.Fprintf(stderr, "%s: no password (set $%s, or type it on the terminal)\n", cmd, backupPasswordEnv)
		return "", exitUsage
	}
	return pw, exitOK
}

// backupCmd implements "switchyard backup [-data DIR] [-out FILE]": it
// writes an encrypted backup of the instance (database snapshot via
// VACUUM INTO, so the service may keep running, plus relay-secret.key).
func backupCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "", "data directory holding switchyard.db (default: $SWITCHYARD_DATA_DIR, /var/lib/switchyard, /data, ./data)")
	out := fs.String("out", "", "backup file to write (default: ./switchyard-backup-<host>-<time>.sybak); must not exist")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: switchyard backup [-data DIR] [-out FILE]")
		fmt.Fprintln(stderr, "  备份全部配置（数据库和凭据密钥）到一个加密文件；服务运行中也可以备份。")
		fmt.Fprintf(stderr, "  密码取自 $%s，否则在终端里输入两次（至少 8 个字符）。\n", backupPasswordEnv)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "backup: unexpected argument %q (use -out FILE)\n", fs.Arg(0))
		return exitUsage
	}
	pw, code := backupPassword("backup", stdin, stderr, true)
	if code != exitOK {
		return code
	}
	if len(pw) < backup.MinPasswordLen {
		fmt.Fprintln(stderr, "backup: password must be at least 8 characters / 备份密码至少 8 个字符")
		return exitUsage
	}
	now := time.Now()
	path := *out
	if path == "" {
		path = backup.FileName(backup.Hostname(), now)
	}
	// Created before dropping root privileges (openAdminStore), so -out may
	// point anywhere root can write.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "backup: %v\n", err)
		return exitFailure
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			_ = os.Remove(path)
		}
	}()
	st, dbPath := openAdminStore("backup", *dataDir, false, stderr)
	if st == nil {
		return exitFailure
	}
	defer st.Close()
	ctx := context.Background()
	snap, err := backup.TakeSnapshot(ctx, st, filepath.Dir(dbPath), version, now)
	if err != nil {
		fmt.Fprintf(stderr, "backup: %v\n", err)
		return exitFailure
	}
	defer snap.Close()
	bw := bufio.NewWriterSize(f, 256<<10)
	if err := snap.WriteTo(bw, pw); err != nil {
		fmt.Fprintf(stderr, "backup: write %s: %v\n", path, err)
		return exitFailure
	}
	err = bw.Flush()
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintf(stderr, "backup: write %s: %v\n", path, err)
		return exitFailure
	}
	ok = true
	c := snap.Manifest.Counts
	fmt.Fprintf(stdout, "已备份到 %s（%d 字节）\n", path, snap.Size())
	fmt.Fprintf(stdout, "内容：服务器 %d，节点 %d，设备 %d，订阅用户 %d，外部订阅 %d，全局规则 %d\n",
		c.Servers, c.Nodes, c.Devices, c.Subscribers, c.ExternalSubs, c.GlobalRules)
	fmt.Fprintln(stdout, "请妥善保管这个文件和密码：文件里有服务器登录凭据，忘了密码就无法恢复。")
	return exitOK
}

// restoreCmd implements "switchyard restore [-data DIR] [-keep-local=true]
// [-keep-account=true] FILE": it checks the backup and stages it; the next
// start of the service applies it (the previous data is kept in
// <data>/before-restore-<time>/).
func restoreCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "", "data directory holding switchyard.db (default: $SWITCHYARD_DATA_DIR, /var/lib/switchyard, /data, ./data)")
	keepLocal := fs.Bool("keep-local", true, "keep this machine's network settings (listen address, public host, subscription address, trusted proxies, 旁路由, auto-upgrade)")
	keepAccount := fs.Bool("keep-account", true, "keep this machine's admin username and password (when it has one)")
	initDB := fs.Bool("init", false, "create switchyard.db first if this machine has none yet")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: switchyard restore [-data DIR] [-init] [-keep-local=true] [-keep-account=true] FILE")
		fmt.Fprintln(stderr, "  检查备份并准备恢复；重启 Switchyard 后生效（原来的数据会保存在 <数据目录>/before-restore-<时间>/）。")
		fmt.Fprintf(stderr, "  密码取自 $%s，否则在终端里输入。\n", backupPasswordEnv)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	// Allow flags after FILE too.
	file := ""
	if fs.NArg() > 0 {
		file = fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return exitUsage
		}
	}
	if file == "" || fs.NArg() > 0 {
		fs.Usage()
		return exitUsage
	}
	// Opened before dropping root privileges (openAdminStore).
	f, err := os.Open(file)
	if err != nil {
		fmt.Fprintf(stderr, "restore: %v\n", err)
		return exitFailure
	}
	defer f.Close()
	pw, code := backupPassword("restore", stdin, stderr, false)
	if code != exitOK {
		return code
	}
	st, dbPath := openAdminStore("restore", *dataDir, *initDB, stderr)
	if st == nil {
		return exitFailure
	}
	defer st.Close()
	dir := filepath.Dir(dbPath)
	m, problem, err := backup.Stage(context.Background(), st, dir, bufio.NewReaderSize(f, 256<<10), pw,
		backup.StageOptions{KeepLocal: *keepLocal, KeepAccount: *keepAccount}, time.Now())
	var tooNew *backup.TooNewError
	switch {
	case errors.Is(err, backup.ErrBadPassword):
		fmt.Fprintln(stderr, "restore: "+backup.ErrBadPassword.Error())
		return exitFailure
	case errors.Is(err, backup.ErrBadFile):
		fmt.Fprintln(stderr, "restore: 这不是 Switchyard 备份文件，或者文件不完整")
		return exitFailure
	case errors.As(err, &tooNew):
		fmt.Fprintln(stderr, "restore: "+tooNew.Error())
		return exitFailure
	case err != nil:
		fmt.Fprintf(stderr, "restore: %v\n", err)
		return exitFailure
	case problem != "":
		fmt.Fprintln(stderr, "restore: "+string(problem))
		return exitFailure
	}
	c := m.Counts
	fmt.Fprintf(stdout, "备份来自 %s（%s，%s）\n", m.Hostname, m.AppVersion, m.CreatedAt)
	fmt.Fprintf(stdout, "内容：服务器 %d，节点 %d，设备 %d，订阅用户 %d，外部订阅 %d，全局规则 %d\n",
		c.Servers, c.Nodes, c.Devices, c.Subscribers, c.ExternalSubs, c.GlobalRules)
	fmt.Fprintln(stdout, "已准备好恢复。重启 Switchyard 后生效，例如：")
	fmt.Fprintln(stdout, "  sudo systemctl restart switchyard      # 一键安装（systemd）")
	fmt.Fprintln(stdout, "  docker restart <容器名>                 # Docker")
	fmt.Fprintln(stdout, "原来的数据会保存在 "+filepath.Join(dir, backup.BeforePrefix+"<时间>")+"/。")
	fmt.Fprintf(stdout, "想取消：在重启之前删除 %s\n", filepath.Join(dir, backup.StagingDir))
	return exitOK
}
