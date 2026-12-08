package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

// Restoring happens in two steps. Stage decrypts and checks a backup into
// <data>/restore-staging/ while the server keeps running; the next start of
// switchyard (ApplyPending, before the store is opened) swaps the files in.
// The previous database and key are moved to <data>/before-restore-<time>/
// and moved back if the restored database cannot be opened.

const (
	// StagingDir holds a staged restore.
	StagingDir = "restore-staging"
	// BeforePrefix names the directories keeping the replaced data.
	BeforePrefix = "before-restore-"
	// KeepBefore is how many before-restore directories are kept.
	KeepBefore = 3

	pendingFile = "pending"
	localFile   = "local.json"
	placedFile  = "placed"   // all old files are in the before dir
	applyingDir = "applying" // name of the before dir of an apply in progress
	tempPrefix  = ".backup-tmp-"
	tempMaxAge  = time.Hour
)

// dbFiles are the files that make up the database in the data dir.
var dbFiles = []string{DBName, DBName + "-wal", DBName + "-shm", relay.SecretKeyFile}

// StageOptions says what of this machine survives the restore.
type StageOptions struct {
	// KeepLocal keeps this machine's network settings (proxy listen
	// address, public host, subscription address, trusted proxies,
	// 旁路由 settings, auto-upgrade, web listen address).
	KeepLocal bool
	// KeepAccount keeps this machine's admin username and password (when
	// it has an admin account).
	KeepAccount bool
}

// localSettings are the Settings fields KeepLocal keeps.
type localSettings struct {
	ProxyListen         string                `json:"proxyListen"`
	PublicHost          string                `json:"publicHost"`
	SubscriptionBaseURL string                `json:"subscriptionBaseUrl"`
	TrustedProxies      []string              `json:"trustedProxies"`
	Gateway             model.GatewaySettings `json:"gateway"`
	Upgrade             model.UpgradeSettings `json:"upgrade"`
}

// localValues is restore-staging/local.json.
type localValues struct {
	KeepLocal         bool           `json:"keepLocal"`
	KeepAccount       bool           `json:"keepAccount"`
	Settings          *localSettings `json:"settings,omitempty"`
	WebListen         string         `json:"webListen,omitempty"`
	ClashSecret       string         `json:"clashSecret,omitempty"`
	AdminUsername     string         `json:"adminUsername,omitempty"`
	AdminPasswordHash string         `json:"adminPasswordHash,omitempty"`
	Manifest          Manifest       `json:"manifest"`
	StagedAt          string         `json:"stagedAt"`
}

// LastRestore is the result of the last restore (kv "last_restore",
// GET /api/system/backup/last).
type LastRestore struct {
	RestoredAt string `json:"restoredAt"`
	From       string `json:"from"`
	AppVersion string `json:"appVersion"`
	OK         bool   `json:"ok"`
	Error      string `json:"error"`
	RolledBack bool   `json:"rolledBack"`
	// BackupDir is the directory (in the data dir) keeping the data that
	// was replaced ("" when nothing was replaced).
	BackupDir string `json:"backupDir,omitempty"`
}

// ReadLastRestore returns the recorded result (zero value when none).
func ReadLastRestore(ctx context.Context, st *store.Store) (LastRestore, error) {
	var lr LastRestore
	raw, err := st.LastRestore(ctx)
	if err != nil || raw == "" {
		return lr, err
	}
	if err := json.Unmarshal([]byte(raw), &lr); err != nil {
		return LastRestore{}, nil
	}
	return lr, nil
}

// Pending reports whether a staged restore waits for the next start.
func Pending(dataDir string) bool {
	_, err := os.Stat(filepath.Join(dataDir, StagingDir, pendingFile))
	return err == nil
}

// Stage decrypts the backup in r, checks it and stages it in
// <data>/restore-staging (replacing an earlier staged restore), together
// with the values of this machine to keep (read from st). It returns the
// manifest, or a Problem (Chinese) when the backup cannot be used, or an
// error (ErrBadPassword, ErrBadFile, *TooNewError, I/O).
func Stage(ctx context.Context, st *store.Store, dataDir string, r io.Reader, password string, opts StageOptions, now time.Time) (Manifest, Problem, error) {
	if dataDir == "" {
		return Manifest{}, "", errors.New("backup: no data directory")
	}
	tmp, err := os.MkdirTemp(dataDir, tempPrefix+"staging-*")
	if err != nil {
		return Manifest{}, "", err
	}
	defer os.RemoveAll(tmp) // a no-op once renamed into place
	m, err := Extract(r, password, tmp)
	if err != nil {
		return m, "", err
	}
	if p, err := Validate(ctx, tmp, m); p != "" || err != nil {
		return m, p, err
	}
	lv := localValues{KeepLocal: opts.KeepLocal, KeepAccount: opts.KeepAccount, Manifest: m, StagedAt: now.UTC().Format(time.RFC3339)}
	if lv.ClashSecret, err = st.ClashSecret(ctx); err != nil {
		return m, "", err
	}
	if opts.KeepLocal {
		cur, err := st.GetSettings(ctx)
		if err != nil {
			return m, "", err
		}
		lv.Settings = &localSettings{ProxyListen: cur.ProxyListen, PublicHost: cur.PublicHost, SubscriptionBaseURL: cur.SubscriptionBaseURL,
			TrustedProxies: cur.TrustedProxies, Gateway: cur.Gateway, Upgrade: cur.Upgrade}
		if lv.WebListen, err = st.WebListen(ctx); err != nil {
			return m, "", err
		}
	}
	if opts.KeepAccount {
		hash, err := st.AdminPasswordHash(ctx)
		if err != nil {
			return m, "", err
		}
		if hash != "" {
			lv.AdminPasswordHash = hash
			if lv.AdminUsername, err = st.AdminUsername(ctx); err != nil {
				return m, "", err
			}
		}
	}
	if err := writeJSONFile(filepath.Join(tmp, localFile), lv); err != nil {
		return m, "", err
	}
	pi := PendingRestore{StagedAt: lv.StagedAt, From: m.Hostname, AppVersion: m.AppVersion, CreatedAt: m.CreatedAt}
	if err := writeJSONFile(filepath.Join(tmp, pendingFile), pi); err != nil {
		return m, "", err
	}
	staging := filepath.Join(dataDir, StagingDir)
	if err := os.RemoveAll(staging); err != nil {
		return m, "", err
	}
	if err := os.Rename(tmp, staging); err != nil {
		return m, "", err
	}
	syncDir(dataDir)
	return m, "", nil
}

// PendingRestore describes a staged restore (the pending marker).
type PendingRestore struct {
	StagedAt   string `json:"stagedAt"`
	From       string `json:"from"`       // host name the backup was made on
	AppVersion string `json:"appVersion"` // of the backup
	CreatedAt  string `json:"createdAt"`  // when the backup was made
}

// ReadPending returns the staged restore waiting for the next start, or
// nil.
func ReadPending(dataDir string) *PendingRestore {
	b, err := os.ReadFile(filepath.Join(dataDir, StagingDir, pendingFile))
	if err != nil {
		return nil
	}
	var p PendingRestore
	_ = json.Unmarshal(b, &p) // an unreadable marker is still pending
	return &p
}

// ErrApplying: the staged restore is being applied (or an apply was
// interrupted and still has to be undone), so it cannot be cancelled.
var ErrApplying = errors.New("backup: the restore is being applied")

// Cancel removes a staged restore that has not been applied yet.
func Cancel(dataDir string) error {
	staging := filepath.Join(dataDir, StagingDir)
	if exists(filepath.Join(staging, applyingDir)) {
		return ErrApplying
	}
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	syncDir(dataDir)
	return nil
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// CleanTemp removes temporary files of interrupted backups, uploads and
// stagings (older than an hour, so a CLI run in progress is left alone).
func CleanTemp(dataDir string, now time.Time) {
	ents, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > tempMaxAge {
			_ = os.RemoveAll(filepath.Join(dataDir, e.Name()))
		}
	}
}

// crashHook, when set (tests only), is called at each step of an apply
// and of a rollback; panicking in it simulates a crash at that point.
var crashHook func(step string)

func step(name string) {
	if crashHook != nil {
		crashHook(name)
	}
}

// RollbackError: a restore failed (or was interrupted) and the previous
// data could not be put back. The data dir is left as it is (the staged
// restore keeps its markers, so the next start tries the rollback again);
// switchyard must not start on top of it.
type RollbackError struct {
	Err       error
	BeforeDir string // where the previous data is (absolute)
	Staging   string // the restore's files and markers (absolute)
}

func (e *RollbackError) Error() string {
	return fmt.Sprintf("restore: the previous data could not be put back (%v); it is in %s, the restore files and markers in %s", e.Err, e.BeforeDir, e.Staging)
}

func (e *RollbackError) Unwrap() error { return e.Err }

// ApplyPending applies a staged restore. It must run before the store is
// opened. It returns nil when nothing was staged, otherwise the recorded
// result (also stored in kv "last_restore" of whichever database is in
// place afterwards). The previous data is never deleted: it stays in
// <data>/before-restore-<time>/ (the newest KeepBefore are kept), or is put
// back when the restored database cannot be opened.
//
// It returns a *RollbackError when a failed restore could not be undone:
// the caller must then not open (and so create) a database.
//
// Every step is safe to interrupt (power loss, kill): the next call
// finishes or undoes it. The markers in the staging dir say how far it
// got: pending (staged, not finished), applying (the before dir in use)
// and placed (every old file is in the before dir; it lists them).
func ApplyPending(dataDir string, log *slog.Logger, now time.Time) (*LastRestore, error) {
	if log == nil {
		log = slog.Default()
	}
	staging := filepath.Join(dataDir, StagingDir)
	if !exists(filepath.Join(staging, pendingFile)) {
		if exists(staging) {
			// Left over from an apply that finished or was rolled back
			// (pending is removed first) or an incomplete staging.
			_ = os.RemoveAll(staging)
		}
		return nil, nil
	}
	ctx := context.Background()
	res := &LastRestore{RestoredAt: now.UTC().Format(time.RFC3339)}
	var lv localValues
	if b, err := os.ReadFile(filepath.Join(staging, localFile)); err != nil || json.Unmarshal(b, &lv) != nil {
		if exists(filepath.Join(staging, applyingDir)) {
			// Cannot happen (local.json is written before pending), but
			// never drop the record of where the previous data is.
			res.Error = "恢复的记录不完整，没有做任何改动"
			return res, &RollbackError{Err: errors.New("restore-staging/local.json is missing"), BeforeDir: applyingBefore(dataDir, staging), Staging: staging}
		}
		res.Error = "恢复失败：准备好的文件不完整，没有做任何改动"
		recordResult(ctx, dataDir, res, log)
		_ = os.RemoveAll(staging)
		return res, nil
	}
	res.From, res.AppVersion = lv.Manifest.Hostname, lv.Manifest.AppVersion

	// An earlier apply was interrupted (power loss, kill) or its rollback
	// failed: put the old data back and report it.
	if exists(filepath.Join(staging, applyingDir)) {
		before := applyingBefore(dataDir, staging)
		log.Warn("restore: a previous restore was interrupted; putting the previous data back", "dir", before)
		if err := rollback(dataDir, staging, before); err != nil {
			log.Error("restore: put the previous data back", "err", err, "dir", before)
			res.Error = fmt.Sprintf("上次恢复被中断，自动还原也没有完成：之前的数据在 %s", before)
			return res, &RollbackError{Err: err, BeforeDir: before, Staging: staging}
		}
		res.Error, res.RolledBack = "上次恢复被中断，已自动还原为恢复前的数据", true
		finishRollback(ctx, dataDir, staging, before, res, log)
		return res, nil
	}
	if !exists(filepath.Join(staging, DBName)) || !exists(filepath.Join(staging, KeyName)) {
		res.Error = "恢复失败：准备好的文件不完整，没有做任何改动"
		recordResult(ctx, dataDir, res, log)
		_ = os.RemoveAll(staging)
		return res, nil
	}

	before, err := makeBeforeDir(dataDir, now)
	if err != nil {
		res.Error = "恢复失败：无法创建保存旧数据的目录：" + err.Error()
		recordResult(ctx, dataDir, res, log)
		_ = os.RemoveAll(staging)
		return res, nil
	}
	res.BackupDir = filepath.Base(before)
	if err := writeAtomic(filepath.Join(staging, applyingDir), filepath.Base(before)); err != nil {
		res.Error = "恢复失败：" + err.Error()
		recordResult(ctx, dataDir, res, log)
		_ = os.RemoveAll(staging)
		_ = os.Remove(before)
		return res, nil
	}
	step("applying")
	err = swapIn(dataDir, staging, before)
	if err == nil {
		err = openAndApply(ctx, filepath.Join(dataDir, DBName), filepath.Join(before, DBName), lv, res, log)
	}
	step("opened")
	if err != nil {
		log.Error("restore failed; putting the previous data back", "err", err)
		res.OK, res.Error = false, "恢复失败，已还原为恢复前的数据："+err.Error()
		if rerr := rollback(dataDir, staging, before); rerr != nil {
			log.Error("restore: put the previous data back", "err", rerr, "dir", before)
			res.Error = fmt.Sprintf("恢复失败（%v），自动还原也没有完成：之前的数据在 %s", err, before)
			return res, &RollbackError{Err: rerr, BeforeDir: before, Staging: staging}
		}
		res.RolledBack, res.BackupDir = true, ""
		finishRollback(ctx, dataDir, staging, before, res, log)
		return res, nil
	}
	// Done: drop the pending marker first, so a crash from here on never
	// rolls back a finished restore.
	_ = os.Remove(filepath.Join(staging, pendingFile))
	syncDir(staging)
	step("done")
	_ = os.RemoveAll(staging)
	pruneBefore(dataDir, KeepBefore, log)
	log.Info("restore applied", "from", res.From, "appVersion", res.AppVersion, "previousData", before)
	return res, nil
}

// applyingBefore returns the before dir named by the applying marker.
func applyingBefore(dataDir, staging string) string {
	b, _ := os.ReadFile(filepath.Join(staging, applyingDir))
	name := filepath.Base(strings.TrimSpace(string(b)))
	if !strings.HasPrefix(name, BeforePrefix) {
		name = BeforePrefix + "unknown"
	}
	return filepath.Join(dataDir, name)
}

// finishRollback runs after a successful rollback. It retires the markers
// first (without pending the next start skips the restore), and only then
// opens the old database to record the result and cleans up: a crash in
// there can no longer make a later start roll back again.
func finishRollback(ctx context.Context, dataDir, staging, before string, res *LastRestore, log *slog.Logger) {
	_ = os.Remove(filepath.Join(staging, pendingFile))
	syncDir(staging)
	_ = os.Remove(filepath.Join(staging, applyingDir))
	_ = os.Remove(filepath.Join(staging, placedFile))
	syncDir(staging)
	syncDir(dataDir)
	step("retired")
	recordResult(ctx, dataDir, res, log)
	step("recorded")
	_ = os.RemoveAll(staging)
	_ = os.Remove(before) // empty now
}

func writeSynced(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// writeAtomic writes path through a synced temporary file and a rename, so
// path either does not exist or holds all of content.
func writeAtomic(path, content string) error {
	tmp := path + ".tmp"
	if err := writeSynced(tmp, content); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

func makeBeforeDir(dataDir string, now time.Time) (string, error) {
	base := filepath.Join(dataDir, BeforePrefix+now.Format("20060102-150405"))
	for i := 0; i < 100; i++ {
		p := base
		if i > 0 {
			p = fmt.Sprintf("%s-%d", base, i)
		}
		err := os.Mkdir(p, 0o700)
		if err == nil {
			syncDir(dataDir)
			return p, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("too many before-restore directories")
}

// placedEnd ends the list in the placed marker, so a damaged marker is
// never mistaken for a complete list.
const placedEnd = "end"

// swapIn moves the current database files into before and the staged ones
// into the data dir (renames within one filesystem). Once every old file
// is in before, and before anything restored enters the data dir, it
// writes the placed marker listing the files it moved.
func swapIn(dataDir, staging, before string) error {
	var moved []string
	for _, n := range dbFiles {
		src := filepath.Join(dataDir, n)
		if !exists(src) {
			continue
		}
		if err := os.Rename(src, filepath.Join(before, n)); err != nil {
			return fmt.Errorf("move %s aside: %w", n, err)
		}
		moved = append(moved, n)
		step("aside:" + n)
	}
	syncDir(before)
	syncDir(dataDir)
	if err := writeAtomic(filepath.Join(staging, placedFile), strings.Join(append(moved, placedEnd), "\n")+"\n"); err != nil {
		return err
	}
	step("placed")
	for _, n := range []string{DBName, KeyName} {
		if err := os.Rename(filepath.Join(staging, n), filepath.Join(dataDir, n)); err != nil {
			return fmt.Errorf("move restored %s into place: %w", n, err)
		}
		step("in:" + n)
	}
	syncDir(dataDir)
	return nil
}

// readPlaced reads the placed marker: whether it exists and which files
// were moved aside.
func readPlaced(staging string) (bool, map[string]bool, error) {
	b, err := os.ReadFile(filepath.Join(staging, placedFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	damaged := errors.New("restore-staging/placed is damaged")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if lines[len(lines)-1] != placedEnd {
		return false, nil, damaged
	}
	moved := map[string]bool{}
	for _, n := range lines[:len(lines)-1] {
		if !slices.Contains(dbFiles, n) {
			return false, nil, damaged
		}
		moved[n] = true
	}
	return true, moved, nil
}

// rollback puts the files in before back into the data dir. It is
// idempotent: running it again after a crash anywhere (also inside it)
// never touches a file of the previous data. Old files come back by
// rename, which replaces the restored file of the same name. The only
// data-dir files ever removed are those the placed marker does not list:
// the data dir had no such file when the restore started, so it came with
// the restore or was created by opening the restored database.
func rollback(dataDir, staging, before string) error {
	placed, moved, err := readPlaced(staging)
	if err != nil {
		return err
	}
	if placed {
		for _, n := range dbFiles {
			if moved[n] {
				continue
			}
			if err := os.Remove(filepath.Join(dataDir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			step("removed:" + n)
		}
	}
	for _, n := range dbFiles {
		src := filepath.Join(before, n)
		if !exists(src) {
			continue
		}
		if err := os.Rename(src, filepath.Join(dataDir, n)); err != nil {
			return err
		}
		step("back:" + n)
	}
	syncDir(dataDir)
	syncDir(before)
	return nil
}

// openAndApply opens the restored database (running migrations) and writes
// the values of this machine that were kept, plus the result record.
func openAndApply(ctx context.Context, dbPath, beforeDB string, lv localValues, res *LastRestore, log *slog.Logger) error {
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if lv.Settings != nil {
		cur, err := st.GetSettings(ctx)
		if err != nil {
			return err
		}
		l := lv.Settings
		cur.ProxyListen, cur.PublicHost, cur.SubscriptionBaseURL = l.ProxyListen, l.PublicHost, l.SubscriptionBaseURL
		cur.TrustedProxies = l.TrustedProxies
		gw := l.Gateway
		// 未知设备的出口 may name a node of this machine: keep the
		// backup's choice unless it is a plain built-in one.
		switch gw.UnknownOutbound {
		case model.OutboundDirect, model.OutboundBlock, model.OutboundDrop:
		default:
			gw.UnknownOutbound = cur.Gateway.UnknownOutbound
		}
		// 本地解析 records are content, not machine-local (v0.34): they
		// always come from the backup, like devices' source IPs.
		gw.LocalDNS = cur.Gateway.LocalDNS
		cur.Gateway = gw
		cur.Upgrade = l.Upgrade
		if err := st.SaveSettings(ctx, cur); err != nil {
			return fmt.Errorf("keep settings: %w", err)
		}
		if lv.WebListen != "" {
			if err := st.SetWebListen(ctx, lv.WebListen); err != nil {
				return err
			}
		}
	}
	if lv.ClashSecret != "" {
		if err := st.SetClashSecret(ctx, lv.ClashSecret); err != nil {
			return err
		}
	}
	// v0.16: the traffic counter state belongs to the machine (and sing-box)
	// the backup was made on; never bridge from it.
	if err := st.ClearTrafficState(ctx); err != nil {
		return err
	}
	// 本机流量 (host_traffic_hourly, its settings and the NIC counter state)
	// is this machine's own NIC: keep it from the database being replaced,
	// never the backup's (another VPS, or an older copy of this one that
	// lacks the traffic since). With no previous database (a restore into
	// an empty data dir) the backup's rows are all there is.
	if hd, ok, err := store.ReadHostTrafficFile(ctx, beforeDB); err != nil {
		log.Warn("restore: read this machine's host traffic; it starts empty", "err", err)
		if err := st.ReplaceHostTraffic(ctx, store.HostTrafficData{}); err != nil {
			return err
		}
	} else if ok {
		if err := st.ReplaceHostTraffic(ctx, hd); err != nil {
			return fmt.Errorf("keep host traffic: %w", err)
		}
	}
	if lv.AdminPasswordHash != "" {
		name := lv.AdminUsername
		if name == "" {
			name = store.DefaultAdminUsername
		}
		if err := st.SetAdminAccount(ctx, name, lv.AdminPasswordHash); err != nil {
			return fmt.Errorf("keep account: %w", err)
		}
	}
	if hash, err := st.AdminPasswordHash(ctx); err != nil {
		return err
	} else if hash != "" {
		if err := st.ClearSetupToken(ctx); err != nil {
			return err
		}
	}
	res.OK = true
	b, _ := json.Marshal(res)
	return st.SetLastRestore(ctx, string(b))
}

// recordResult stores res in the database now in place (best effort).
func recordResult(ctx context.Context, dataDir string, res *LastRestore, log *slog.Logger) {
	path := filepath.Join(dataDir, DBName)
	if !exists(path) {
		return
	}
	st, err := store.Open(path)
	if err != nil {
		log.Error("restore: record the result", "err", err)
		return
	}
	defer st.Close()
	b, _ := json.Marshal(res)
	if err := st.SetLastRestore(ctx, string(b)); err != nil {
		log.Error("restore: record the result", "err", err)
	}
}

// pruneBefore keeps the newest keep before-restore directories.
func pruneBefore(dataDir string, keep int, log *slog.Logger) {
	ents, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	var dirs []string
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), BeforePrefix) {
			dirs = append(dirs, e.Name())
		}
	}
	// Names carry the time (20060102-150405[-n]): name order is age order.
	slices.Sort(dirs)
	for len(dirs) > keep {
		p := filepath.Join(dataDir, dirs[0])
		if err := os.RemoveAll(p); err != nil {
			log.Warn("restore: remove an old before-restore directory", "dir", p, "err", err)
		}
		dirs = dirs[1:]
	}
}

// CreateTemp creates a private temporary file in dataDir that CleanTemp
// removes if it is ever left behind (pattern as in os.CreateTemp).
func CreateTemp(dataDir, pattern string) (*os.File, error) {
	return os.CreateTemp(dataDir, tempPrefix+pattern)
}
