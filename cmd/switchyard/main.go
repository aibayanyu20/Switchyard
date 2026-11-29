// Command switchyard is the Switchyard control plane: HTTP API + web UI on
// -listen, one sing-box child process serving every device.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"switchyard/internal/api"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

// version is the build version, injected with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin-password" {
		os.Exit(adminPasswordCmd(os.Args[2:], os.Stdin, os.Stderr))
	}
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", "0.0.0.0:8880", "address for the web UI / API")
	dataDir := flag.String("data", "./data", "data directory (switchyard.db, sing-box/)")
	singBox := flag.String("sing-box", "", "path to the sing-box binary (default: look up \"sing-box\" in PATH)")
	clashAPI := flag.String("clash-api", "127.0.0.1:9090", "loopback address for the sing-box Clash API")
	verbose := flag.Bool("v", false, "debug logging")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		fmt.Fprintf(out, "Usage:\n  %[1]s [flags]                         run the server\n  %[1]s admin-password -data DIR         set the admin password (read from stdin)\n\nFlags:\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()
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

	secretBytes := make([]byte, 24)
	if _, err := rand.Read(secretBytes); err != nil {
		return err
	}
	secret := hex.EncodeToString(secretBytes)

	rt := runtime.New(runtime.Options{
		Binary:    *singBox,
		WorkDir:   filepath.Join(*dataDir, "sing-box"),
		ClashAPI:  *clashAPI,
		Secret:    secret,
		LogWriter: os.Stderr,
	})
	defer func() {
		if err := rt.Stop(); err != nil {
			log.Warn("stop sing-box", "err", err)
		}
	}()
	if ok, ver := rt.Available(); ok {
		log.Info("sing-box found", "version", ver)
	} else {
		log.Warn("sing-box binary not found; configs will be generated but not applied")
	}

	srv := api.New(api.Options{Store: st, Runtime: rt, ClashAPI: *clashAPI, ClashSecret: secret, Logger: log, SingBox: *singBox, Version: version})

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
		// (latency tests will not work: its Clash secret is stale).
		log.Warn("boot apply failed; starting previous config", "status", res.Status, "error", res.Error)
		if err := rt.Start(ctx); err != nil && !errors.Is(err, runtime.ErrUnavailable) {
			log.Error("start previous config", "err", err)
		}
	}

	// Device online state (GET /api/devices/activity); stops with ctx.
	go srv.RunActivityPoller(ctx)

	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", *listen, "version", version)
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	return nil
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
	if len(pw) < 8 || len(pw) > 72 {
		log.Warn("SWITCHYARD_ADMIN_PASSWORD ignored: must be 8-72 bytes")
		return nil
	}
	h, err := api.HashAdminPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetAdminPasswordHash(ctx, h); err != nil {
		return err
	}
	log.Info("admin password set from SWITCHYARD_ADMIN_PASSWORD")
	return nil
}

// absDir makes dir absolute. sing-box resolves "-c" after changing into its
// "-D" directory, so the runtime WorkDir must never be relative.
func absDir(dir string) (string, error) {
	return filepath.Abs(filepath.Clean(dir))
}
