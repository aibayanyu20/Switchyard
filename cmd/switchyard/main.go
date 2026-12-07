// Command switchyard is the Switchyard control plane: HTTP API + web UI on
// -listen, one sing-box child process serving every device.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"switchyard/internal/api"
	"switchyard/internal/backup"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

// version is the build version, injected with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "admin-password":
			os.Exit(adminPasswordCmd(os.Args[2:], os.Stdin, os.Stderr))
		case "setup-link":
			os.Exit(setupLinkCmd(os.Args[2:], os.Stdout, os.Stderr))
		case "reap-sing-box":
			os.Exit(reapSingBoxCmd(os.Args[2:], os.Stdout, os.Stderr))
		case "backup":
			os.Exit(backupCmd(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
		case "restore":
			os.Exit(restoreCmd(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
	if err := run(); err != nil {
		if errors.Is(err, errRestart) {
			// A restore was staged: the supervisor (systemd
			// Restart=on-failure, Docker restart policy) starts us again
			// and the next boot applies it.
			slog.Warn("exiting so the service restarts and applies the restore", "code", api.RestartExitCode)
			os.Exit(api.RestartExitCode)
		}
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// errRestart: run ended because a restore asked for a restart.
var errRestart = errors.New("restart requested")

func run() error {
	listen := flag.String("listen", "0.0.0.0:8880", "address for the web UI / API")
	subListen := flag.String("sub-listen", "0.0.0.0:8881", "address of the subscription port (only /sub/; \"\" = off)")
	dataDir := flag.String("data", "./data", "data directory (switchyard.db, sing-box/)")
	singBox := flag.String("sing-box", "", "path to the sing-box binary (default: look up \"sing-box\" in PATH)")
	clashAPI := flag.String("clash-api", "127.0.0.1:9090", "loopback address for the sing-box Clash API")
	verbose := flag.Bool("v", false, "debug logging")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		fmt.Fprintf(out, `Usage:
  %[1]s [flags]                                      run the server
  %[1]s setup-link [-data DIR] [-new] [-token-only]  print the first-run setup link
  %[1]s admin-password [-data DIR] [-username NAME]  reset the admin password (prompts, or first line of stdin)
  %[1]s reap-sing-box -data DIR                      stop a sing-box left running after switchyard ended (unit ExecStopPost)
  %[1]s backup [-data DIR] [-out FILE]               write an encrypted backup (.sybak) of this instance
  %[1]s restore [-data DIR] [-keep-local=true] [-keep-account=true] FILE
                                                    stage a backup; it is applied on the next start

The subcommands find the data dir from -data, $SWITCHYARD_DATA_DIR,
/var/lib/switchyard, /data or ./data (first one holding switchyard.db).

Environment:
  SWITCHYARD_BACKUP_PASSWORD backup/restore password (otherwise asked on the terminal)

Environment (first start only, when no admin account exists yet):
  SWITCHYARD_ADMIN_USERNAME  admin username (default admin)
  SWITCHYARD_ADMIN_PASSWORD  admin password (8-72 bytes); unset = set it in the browser

Flags:
`, filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()
	// An unknown subcommand must not start a server (the unit runs
	// "switchyard reap-sing-box" after a stop).
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (see -h)", flag.Arg(0))
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	// sing-box resolves -c relative to its -D working directory, so a
	// relative data dir would make every check/start look in the wrong place.
	absData, err := absDir(*dataDir)
	if err != nil {
		return fmt.Errorf("resolve data dir: %w", err)
	}
	*dataDir = absData
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	// 备份与迁移: a restore staged by the panel or "switchyard restore" is
	// swapped in now, before the database is opened.
	if err := applyStagedRestore(*dataDir, log); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(*dataDir, "switchyard.db"))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := seedAdmin(ctx, st, log); err != nil {
		return err
	}
	// setup-link builds its URLs from the last -listen.
	if err := st.SetWebListen(ctx, *listen); err != nil {
		log.Warn("record listen address", "err", err)
	}
	if hash, err := st.AdminPasswordHash(ctx); err != nil {
		return err
	} else if hash == "" {
		// Unclaimed instance: (re)use a setup token and print the link
		// before the server starts listening.
		url, err := printBootSetupBox(ctx, st, *listen, os.Stderr)
		if err != nil {
			return fmt.Errorf("setup token: %w", err)
		}
		log.Warn("未完成初始化：用浏览器打开设置链接", "url", url)
	}

	// Kept in the database (not random per boot): the same database then
	// compiles to the same config, so a restart can adopt the running
	// sing-box without interrupting traffic.
	secret, err := st.ClashSecret(ctx)
	if err != nil {
		return fmt.Errorf("clash secret: %w", err)
	}

	rt := runtime.New(runtime.Options{
		Binary:    *singBox,
		WorkDir:   filepath.Join(*dataDir, "sing-box"),
		ClashAPI:  *clashAPI,
		Secret:    secret,
		LogWriter: os.Stderr,
	})
	defer shutdownSingBox(rt, log)
	if ok, ver := rt.Available(); ok {
		log.Info("sing-box found", "version", ver)
	} else {
		log.Warn("sing-box binary not found; configs will be generated but not applied")
	}
	// A marker from an earlier run that no stop consumed must not make a
	// later plain stop leave sing-box running.
	rt.ClearHandover()
	if ok, why := rt.Adopt(); ok {
		log.Info("adopted the running sing-box (handover): it keeps serving without a restart", "pid", rt.Status().PID)
	} else if why != "" {
		log.Info("not adopting the running sing-box; it will be restarted", "reason", why)
	}

	restartc := make(chan struct{}, 1)
	srv := api.New(api.Options{Store: st, Runtime: rt, ClashAPI: *clashAPI, ClashSecret: secret, Logger: log, SingBox: *singBox, Version: version,
		DataDir: *dataDir, SubPort: portOf(*subListen),
		RequestRestart: func() {
			select {
			case restartc <- struct{}{}:
			default:
			}
		}})

	// Apply the current DB state once so the running config carries this
	// process's Clash secret.
	res := srv.Apply(ctx, "启动")
	if g := res.Gateway; g != nil {
		if g.Active {
			log.Info("gateway (旁路由) mode active")
		} else if g.Requested {
			log.Warn("gateway (旁路由) mode enabled but not active; proxy mode keeps working", "reason", g.Error)
		}
	}
	switch res.Status {
	case "applied", "skipped":
	default:
		// Keep devices online with the last good config.json if possible
		// (a no-op when the adopted sing-box already runs it).
		log.Warn("boot apply failed; starting previous config", "status", res.Status, "error", res.Error)
		if err := rt.Start(ctx); err != nil && !errors.Is(err, runtime.ErrUnavailable) {
			log.Error("start previous config", "err", err)
		}
		// v0.16 备用节点: keep failover working for that config's selectors.
		srv.FailoverFromRunningConfig()
	}

	// 旁路由 / 断网保护: a LAN address that arrives or changes after the boot
	// apply.
	go srv.RunGatewayWatch(ctx)
	// Device online state (GET /api/devices/activity); stops with ctx.
	go srv.RunActivityPoller(ctx)
	// 待处理请求 (v0.25): reads sing-box's log while the user has it on.
	go srv.RunRequestLog(ctx)
	// v0.32 连接 page 长期保存: day files of 已结束 / 请求日志 under
	// <data>/logs/connections (never part of a backup).
	go srv.RunConnHistory(ctx)
	// The rows of 已结束 / 请求日志 still queued reach the log files on every
	// way out (also when the HTTP server fails).
	defer func() {
		hctx, hcancel := context.WithTimeout(context.Background(), 3*time.Second)
		srv.CloseConnHistory(hctx)
		hcancel()
	}()
	// Relay (中转机) health checks; also resets relays left "deploying".
	go srv.RunRelayHealth(ctx)
	// v0.16 备用节点: keeps each failover selector on its highest-priority
	// healthy member (switches through the Clash API, never restarts).
	go srv.RunFailover(ctx)
	// v0.10: usage pulls from servers, external subscription refreshes.
	go srv.RunUsagePuller(ctx)
	// Subscriber changes a server did not get yet (busy / failed deploys).
	go srv.RunServerPush(ctx)
	// Closed 订阅中转 / 转发端口: dialled again until they are opened.
	go srv.RunPortRecheck(ctx)
	// 服务器实时状态: the servers report it to the subscription port (v0.33
	// 状态上报); SSH sessions only as the fallback while the page is open
	// (live topic servers).
	go srv.RunServerStatus(ctx)
	// 家到服务器的延迟: a round every 30 min (or 1 h) in the background, 24 h
	// kept in the database (live topic serverPing).
	go srv.RunServerPing(ctx)
	go srv.RunExternalRefresh(ctx)
	// v0.22: the community lists of the built-in rule library, once a day.
	go srv.RunRuleListRefresh(ctx)
	// The remote rule sets rules use, each at its own update interval.
	go srv.RunRuleSetFiles(ctx)
	// 检查版本 every 6 hours; optional auto-upgrade between 03:00 and 05:00.
	go srv.RunUpgradeCheck(ctx)
	// v0.16 实时推送 (/api/live sockets; closes them when ctx ends) and this
	// host's own NIC traffic (本机流量).
	go srv.RunLive(ctx)
	go srv.RunHostTraffic(ctx)

	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	// Hijacked WebSocket connections are not closed by Shutdown.
	hs.RegisterOnShutdown(srv.CloseLive)
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", *listen, "version", version)
		errc <- hs.ListenAndServe()
	}()

	var subSrv *http.Server
	if *subListen != "" {
		subSrv = &http.Server{
			Addr:              *subListen,
			Handler:           srv.SubHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      2 * time.Minute,
			IdleTimeout:       60 * time.Second,
		}
		go func() {
			log.Info("subscription port listening", "addr", *subListen)
			if err := subSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("subscription port", "err", err)
			}
		}()
	}

	var result error
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	case <-restartc:
		log.Info("shutting down to apply a restore")
		stop() // background loops end before sing-box is stopped
		result = errRestart
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	if subSrv != nil {
		_ = subSrv.Shutdown(sctx)
	}
	// v0.16: persist the traffic counted since the last flush.
	fctx, fcancel := context.WithTimeout(context.Background(), 3*time.Second)
	srv.FlushTraffic(fctx)
	fcancel()
	// v0.32: the connection log files are closed by the deferred
	// CloseConnHistory (after the traffic flush).
	return result
}

// shutdownSingBox stops sing-box when switchyard exits — unless install.sh
// asked for a handover (fresh <data>/sing-box/handover, written just before
// it stops / restarts the service for an install or upgrade): then sing-box
// keeps running and the next switchyard adopts it, so LAN clients see no
// interruption.
func shutdownSingBox(rt *runtime.Manager, log *slog.Logger) {
	if rt.HandoverRequested(time.Now()) {
		rt.ClearHandover()
		rt.Detach()
		log.Info("handover: leaving sing-box running for the next switchyard")
		return
	}
	if err := rt.Stop(); err != nil {
		log.Warn("stop sing-box", "err", err)
	}
}

// portOf returns the port of host:port (0 when absent or invalid).
func portOf(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func seedAdmin(ctx context.Context, st *store.Store, log *slog.Logger) error {
	pw := os.Getenv("SWITCHYARD_ADMIN_PASSWORD")
	if pw == "" {
		return nil
	}
	hash, err := st.AdminPasswordHash(ctx)
	if err != nil {
		return err
	}
	if hash != "" {
		return nil
	}
	if p := api.AdminPasswordProblem(pw); p != "" {
		log.Warn("SWITCHYARD_ADMIN_PASSWORD ignored: must be 8-72 bytes")
		return nil
	}
	name := store.DefaultAdminUsername
	if raw := os.Getenv("SWITCHYARD_ADMIN_USERNAME"); raw != "" {
		var p string
		if name, p = api.ValidateUsername(raw); p != "" {
			log.Warn("SWITCHYARD_ADMIN_USERNAME invalid, admin account not seeded (set it up in the browser)", "problem", p)
			return nil
		}
	}
	h, err := api.HashAdminPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetAdminAccount(ctx, name, h); err != nil {
		return err
	}
	log.Info("admin account set from SWITCHYARD_ADMIN_PASSWORD", "username", name)
	return nil
}

// absDir makes dir absolute. sing-box resolves "-c" after changing into its
// "-D" directory, so the runtime WorkDir must never be relative.
func absDir(dir string) (string, error) {
	return filepath.Abs(filepath.Clean(dir))
}

// applyStagedRestore swaps in a restore staged by the panel or "switchyard
// restore" (before the database is opened). When a failed restore could
// not be undone it returns an error: opening the store then would create
// an empty database (a factory-fresh, unclaimed instance) or a new relay
// key on top of the half-restored data dir, so switchyard must not start.
// Everything is left as it is; the next start tries the rollback again.
func applyStagedRestore(dataDir string, log *slog.Logger) error {
	backup.CleanTemp(dataDir, time.Now())
	restored, err := backup.ApplyPending(dataDir, log, time.Now())
	if err != nil {
		var rb *backup.RollbackError
		before, staging := filepath.Join(dataDir, backup.BeforePrefix+"*"), filepath.Join(dataDir, backup.StagingDir)
		if errors.As(err, &rb) {
			before, staging = rb.BeforeDir, rb.Staging
		}
		log.Error("恢复失败，而且没能自动还原之前的数据。Switchyard 不会启动，数据保持原样以便手动恢复",
			"error", restored.Error, "detail", err, "previousData", before, "restoreFiles", staging)
		return fmt.Errorf("restore could not be undone; not starting so that no new database is created. "+
			"Restart to try again, or by hand: move the files in %s back into %s, then delete %s (%w)", before, dataDir, staging, err)
	}
	if restored != nil {
		if restored.OK {
			log.Info("restore applied", "from", restored.From, "appVersion", restored.AppVersion, "previousData", filepath.Join(dataDir, restored.BackupDir))
		} else {
			log.Error("restore failed", "error", restored.Error, "rolledBack", restored.RolledBack)
		}
	}
	return nil
}
