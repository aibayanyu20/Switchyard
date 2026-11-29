package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"switchyard/internal/api"
	"switchyard/internal/store"
)

// Exit code of "switchyard setup-link" when an admin account already exists.
const exitAlreadySetup = 3

const defaultWebPort = "8880"

// resolveDataDir picks the data directory of the admin subcommands; the
// first hit wins: -data, $SWITCHYARD_DATA_DIR, /var/lib/switchyard (if it
// holds switchyard.db), /data (likewise; Docker), ./data.
func resolveDataDir(flagVal string) string {
	return resolveDataDirFrom(flagVal, os.Getenv("SWITCHYARD_DATA_DIR"), []string{"/var/lib/switchyard", "/data"})
}

func resolveDataDirFrom(flagVal, env string, candidates []string) string {
	if flagVal != "" {
		return flagVal
	}
	if env != "" {
		return env
	}
	for _, d := range candidates {
		if fi, err := os.Stat(filepath.Join(d, "switchyard.db")); err == nil && fi.Mode().IsRegular() {
			return d
		}
	}
	return "./data"
}

// openAdminStore resolves the data dir, guards against a wrong one
// (checkDataDir), drops root privileges to the database owner and opens the
// store. On failure it prints the problem (prefixed with cmd) and returns nil.
func openAdminStore(cmd, dataFlag string, initDB bool, stderr io.Writer) (*store.Store, string) {
	dir, err := absDir(resolveDataDir(dataFlag))
	if err != nil {
		fmt.Fprintf(stderr, "%s: resolve data dir: %v\n", cmd, err)
		return nil, ""
	}
	dbPath := filepath.Join(dir, "switchyard.db")
	if msg := checkDataDir(dir, dbPath, initDB); msg != "" {
		fmt.Fprintln(stderr, cmd+": "+msg)
		return nil, ""
	}
	// Run as the service user when started as root, so a new -wal/-shm
	// file is not left owned by root (the service could not open it).
	if err := dropToOwner(dbPath, dir); err != nil {
		fmt.Fprintf(stderr, "%s: switch to the database owner: %v\n", cmd, err)
		return nil, ""
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "%s: open %s: %v\n", cmd, dbPath, err)
		return nil, ""
	}
	return st, dbPath
}

// setupLinkCmd implements "switchyard setup-link": it prints the first-run
// setup link (creating or rotating the token as needed) and returns the
// process exit code.
func setupLinkCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup-link", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data", "", "data directory holding switchyard.db (default: $SWITCHYARD_DATA_DIR, /var/lib/switchyard, /data, ./data)")
	initDB := fs.Bool("init", false, "create switchyard.db if it does not exist yet")
	rotate := fs.Bool("new", false, "always create a new link (the old one stops working)")
	tokenOnly := fs.Bool("token-only", false, "print only the token")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: switchyard setup-link [-data DIR] [-init] [-new] [-token-only]")
		fmt.Fprintln(stderr, "  打印首次设置链接（24 小时内有效，只能用一次）")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "setup-link: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	st, _ := openAdminStore("setup-link", *dataDir, *initDB, stderr)
	if st == nil {
		return exitFailure
	}
	defer st.Close()
	ctx := context.Background()
	tok, _, _, err := ensureSetupToken(ctx, st, *rotate)
	if errors.Is(err, store.ErrConflict) {
		fmt.Fprintln(stderr, "已经设置过管理员账号。忘记密码请运行：sudo switchyard admin-password")
		return exitAlreadySetup
	}
	if err != nil {
		fmt.Fprintf(stderr, "setup-link: %v\n", err)
		return exitFailure
	}
	if *tokenOnly {
		fmt.Fprintln(stdout, tok)
		return exitOK
	}
	listen, err := st.WebListen(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "setup-link: %v\n", err)
		return exitFailure
	}
	if listen == "" {
		listen = ":" + defaultWebPort
	}
	writeSetupBox(stdout, setupURLs(listen, tok), boxOptions{Bold: isTerminal(stdout), Docker: inDocker()})
	return exitOK
}

// ensureSetupToken wraps store.EnsureSetupToken with one retry: the server
// and the CLI may race on a fresh database (SQLITE_BUSY on upgrade).
func ensureSetupToken(ctx context.Context, st *store.Store, rotate bool) (string, time.Time, bool, error) {
	tok, exp, created, err := st.EnsureSetupToken(ctx, api.NewSetupToken, time.Now(), api.SetupTokenTTL, rotate)
	if err != nil && !errors.Is(err, store.ErrConflict) {
		time.Sleep(200 * time.Millisecond)
		tok, exp, created, err = st.EnsureSetupToken(ctx, api.NewSetupToken, time.Now(), api.SetupTokenTTL, rotate)
	}
	return tok, exp, created, err
}

// setupURLs builds http://HOST:PORT/setup?token=TOKEN for listen. For a
// wildcard listen address it lists up to 3 non-loopback IPv4 interface
// addresses, private (RFC 1918) ones first.
func setupURLs(listen, token string) []string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = listen, defaultWebPort
	}
	if port == "" {
		port = defaultWebPort
	}
	var hosts []string
	switch host {
	case "", "0.0.0.0", "::":
		hosts = orderIPs(interfaceIPv4s(), 3)
		if len(hosts) == 0 {
			hosts = []string{"<服务器IP>"}
		}
	default:
		hosts = []string{host}
	}
	urls := make([]string, 0, len(hosts))
	for _, h := range hosts {
		urls = append(urls, "http://"+net.JoinHostPort(h, port)+"/setup?token="+token)
	}
	return urls
}

func interfaceIPv4s() []net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			ips = append(ips, n.IP)
		}
	}
	return ips
}

// orderIPs keeps non-loopback, non-link-local IPv4 addresses, private ones
// first (stable otherwise), at most limit.
func orderIPs(ips []net.IP, limit int) []string {
	var private, public []string
	for _, ip := range ips {
		v4 := ip.To4()
		if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
			continue
		}
		if v4.IsPrivate() {
			private = append(private, v4.String())
		} else {
			public = append(public, v4.String())
		}
	}
	out := append(private, public...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type boxOptions struct {
	Bold   bool // URLs in bold (terminal output)
	Docker bool // inside a container: show the docker compose command instead of sudo
}

// writeSetupBox prints the first-run box (same text as install.sh).
func writeSetupBox(w io.Writer, urls []string, o boxOptions) {
	bar := strings.Repeat("=", 64)
	var b strings.Builder
	b.WriteString(bar + "\n")
	b.WriteString("  Switchyard 已启动，还差最后一步\n")
	if len(urls) > 1 {
		b.WriteString("  用浏览器打开下面任意一个链接，创建你的管理员账号和密码：\n\n")
	} else {
		b.WriteString("  用浏览器打开下面的链接，创建你的管理员账号和密码：\n\n")
	}
	for _, u := range urls {
		if o.Bold {
			b.WriteString("    \033[1m" + u + "\033[0m\n")
		} else {
			b.WriteString("    " + u + "\n")
		}
	}
	if allLoopback(urls) {
		b.WriteString("\n  （24 小时内有效，只能用一次；这个地址只能在服务器本机打开（或用 SSH 端口转发））\n")
	} else {
		b.WriteString("\n  （24 小时内有效，只能用一次；电脑和服务器要在同一个局域网）\n")
	}
	if o.Docker {
		b.WriteString("  链接丢了？Docker：docker compose exec switchyard switchyard setup-link\n")
	} else {
		b.WriteString("  链接丢了？在服务器上运行：sudo switchyard setup-link\n")
	}
	b.WriteString(bar + "\n")
	_, _ = io.WriteString(w, b.String())
}

// allLoopback reports whether every URL points at a loopback host
// (127.0.0.0/8, ::1 or localhost), i.e. only the server itself can open it.
func allLoopback(urls []string) bool {
	if len(urls) == 0 {
		return false
	}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			return false
		}
		h := u.Hostname()
		if strings.EqualFold(h, "localhost") {
			continue
		}
		if ip := net.ParseIP(h); ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}

func inDocker() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// isTerminal reports whether w is a character device (a terminal).
func isTerminal(w any) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// printBootSetupBox is called by the server at boot when no admin account
// exists: it creates (or reuses) the setup token and prints the box.
func printBootSetupBox(ctx context.Context, st *store.Store, listen string, w io.Writer) (string, error) {
	tok, _, _, err := ensureSetupToken(ctx, st, false)
	if err != nil {
		return "", err
	}
	urls := setupURLs(listen, tok)
	writeSetupBox(w, urls, boxOptions{Bold: isTerminal(w), Docker: inDocker()})
	return urls[0], nil
}
