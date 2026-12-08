package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const testPW = "backup-pass-1"

var quiet = slog.New(slog.DiscardHandler)

func encrypt(t *testing.T, pt []byte, pw string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf, pw)
	if err != nil {
		t.Fatal(err)
	}
	// Odd write sizes exercise the segment buffering.
	for rest := pt; len(rest) > 0; {
		n := min(len(rest), 7777)
		if _, err := w.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decrypt(ct []byte, pw string) ([]byte, error) {
	r, err := NewReader(bytes.NewReader(ct), pw)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func TestFormatRoundTrip(t *testing.T) {
	for _, size := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 2 * chunkSize, 3*chunkSize + 5} {
		pt := make([]byte, size)
		_, _ = rand.Read(pt)
		ct := encrypt(t, pt, testPW)
		if int64(len(ct)) != EncryptedSize(int64(size)) {
			t.Fatalf("size %d: got %d bytes, EncryptedSize %d", size, len(ct), EncryptedSize(int64(size)))
		}
		got, err := decrypt(ct, testPW)
		if err != nil || !bytes.Equal(got, pt) {
			t.Fatalf("size %d: round trip failed: %v", size, err)
		}
	}
}

func TestFormatRejects(t *testing.T) {
	pt := make([]byte, 3*chunkSize+100)
	_, _ = rand.Read(pt)
	ct := encrypt(t, pt, testPW)
	hdrEnd := bytes.IndexByte(ct[len(Magic):], '\n') + len(Magic) + 1

	mut := func(f func(b []byte) []byte) []byte { return f(append([]byte(nil), ct...)) }
	cases := map[string]struct {
		data []byte
		pw   string
		want error
	}{
		"wrong password":      {ct, "other-password", ErrBadPassword},
		"flipped first chunk": {mut(func(b []byte) []byte { b[hdrEnd+10] ^= 1; return b }), testPW, ErrBadPassword},
		"flipped last chunk":  {mut(func(b []byte) []byte { b[len(b)-3] ^= 1; return b }), testPW, ErrBadPassword},
		"truncated mid chunk": {ct[:len(ct)-50], testPW, ErrBadPassword},
		"last segment cut":    {ct[:hdrEnd+3*(4+chunkSize+tagSize)], testPW, ErrBadPassword},
		"appended bytes":      {append(append([]byte(nil), ct...), 0, 0, 0, 0), testPW, ErrBadPassword},
		"header edited": {mut(func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"chunk":65536`), []byte(`"chunk":65537`), 1)
		}), testPW, ErrBadPassword},
		"bad magic":  {mut(func(b []byte) []byte { b[0] = 'X'; return b }), testPW, ErrBadFile},
		"no header":  {[]byte(Magic), testPW, ErrBadFile},
		"empty file": {nil, testPW, ErrBadFile},
		"huge scrypt N": {mut(func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"n":32768`), []byte(`"n":1073741824`), 1)
		}), testPW, ErrBadFile},
	}
	for name, c := range cases {
		_, err := decrypt(c.data, c.pw)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err %v, want %v", name, err, c.want)
		}
	}
	// Swapping two full segments is caught too.
	seg := 4 + chunkSize + tagSize
	sw := mut(func(b []byte) []byte {
		a := append([]byte(nil), b[hdrEnd:hdrEnd+seg]...)
		copy(b[hdrEnd:], b[hdrEnd+seg:hdrEnd+2*seg])
		copy(b[hdrEnd+seg:], a)
		return b
	})
	if _, err := decrypt(sw, testPW); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("swapped segments: %v", err)
	}
}

// instance is a data dir with an open store.
type instance struct {
	dir string
	st  *store.Store
}

func newInstance(t *testing.T, host, admin string) *instance {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, DBName))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	set, _ := st.GetSettings(ctx)
	set.PublicHost = host
	set.ProxyListen = "10.0.0.1"
	set.SubscriptionBaseURL = "https://" + host
	set.TrustedProxies = []string{"127.0.0.1"}
	set.Gateway.LANInterface = "eth-" + host
	set.Gateway.Enabled = true
	set.Gateway.LocalDNS = []model.LocalDNSRecord{{Domain: "git." + host, IPs: []string{"10.10.10.107"}, Note: host}}
	set.Upgrade.AutoUpgrade = host == "b.example"
	set.LogLevel = "info-" + host
	if err := st.SaveSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if admin != "" {
		if err := st.SetAdminAccount(ctx, admin, "hash-"+admin); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetWebListen(ctx, "0.0.0.0:88"+host[:1]); err != nil {
		t.Fatal(err)
	}
	inst := &instance{dir: dir, st: st}
	t.Cleanup(func() { inst.st.Close() })
	return inst
}

func (i *instance) reopen(t *testing.T) {
	t.Helper()
	i.st.Close()
	st, err := store.Open(filepath.Join(i.dir, DBName))
	if err != nil {
		t.Fatal(err)
	}
	i.st = st
}

// addData adds nodes and a relay with sealed SSH credentials.
func addData(t *testing.T, i *instance) {
	t.Helper()
	ctx := context.Background()
	sealer, err := relay.NewSealer(i.dir)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := sealer.Seal(relay.Credentials{Password: "ssh-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := i.st.CreateRelay(ctx, model.Relay{Name: "东京", Host: "203.0.113.7", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", ListenPort: 34127,
		Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true, Credentials: blob, PortRange: "30000-30100",
		KeepDirect:  false,                     // v0.29 保留直连节点 turned off (the default is on)
		ViaExtraIDs: []int64{9}}); err != nil { // v0.31 额外中转 (only stored here)
		t.Fatal(err)
	}
	nodes := []model.Node{
		{Name: "n1", Outbound: json.RawMessage(`{"type":"socks","server":"1.2.3.4","server_port":1080}`), Enabled: true},
		{Name: "n2", Outbound: json.RawMessage(`{"type":"socks","server":"1.2.3.5","server_port":1080}`), Enabled: true},
	}
	if _, err := i.st.CreateNodes(ctx, nodes); err != nil {
		t.Fatal(err)
	}
	// v0.17 自定义分组 travel with the rule profile
	if _, err := i.st.SaveRuleProfile(ctx, model.RuleProfile{Name: "方案", FinalTarget: "group:2", Groups: testGroups, GeoIPNoResolve: true}); err != nil {
		t.Fatal(err)
	}
	// v0.29 「我的网络有 IPv6」 of a subscriber
	if _, err := i.st.SaveSubscriber(ctx, model.Subscriber{Name: "v6", TokenSealed: []byte{1}, TokenHash: "h-v6", Enabled: true,
		AllServers: true, IPv6Proxy: true}); err != nil {
		t.Fatal(err)
	}
}

var testGroups = []model.ProfileGroup{
	{ID: 2, Name: "AI", Kind: model.GroupKindFallback, Members: []string{"proxy", "server:1"}, Include: []string{"US"}, Exclude: []string{}},
}

func exportTo(t *testing.T, i *instance) []byte {
	t.Helper()
	snap, err := TakeSnapshot(context.Background(), i.st, i.dir, "v1.2.3", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var buf bytes.Buffer
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	if int64(buf.Len()) != snap.Size() {
		t.Fatalf("Size %d, wrote %d", snap.Size(), buf.Len())
	}
	return buf.Bytes()
}

func TestExportInspect(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	data := exportTo(t, a)
	// The snapshot temp file is gone.
	if ents, _ := filepath.Glob(filepath.Join(a.dir, tempPrefix+"*")); len(ents) != 0 {
		t.Fatalf("temp files left: %v", ents)
	}
	m, p, err := Inspect(context.Background(), bytes.NewReader(data), testPW, t.TempDir())
	if err != nil || p != "" {
		t.Fatalf("inspect: %v %q", err, p)
	}
	if m.Format != 1 || m.AppVersion != "v1.2.3" || m.Schema != store.SchemaVersion() || m.Hostname == "" ||
		m.Counts.Nodes != 2 || m.Counts.Servers != 1 {
		t.Fatalf("manifest %+v", m)
	}
	if _, _, err := Inspect(context.Background(), bytes.NewReader(data), "wrong-password", t.TempDir()); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, _, err := Inspect(context.Background(), bytes.NewReader(data[:len(data)-1000]), testPW, t.TempDir()); !errors.Is(err, ErrBadPassword) {
		t.Fatalf("truncated: %v", err)
	}
}

func TestTooNew(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	ctx := context.Background()
	// Manifest says newer.
	snap, err := TakeSnapshot(ctx, a.st, a.dir, "v99.0.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	snap.Manifest.Schema = store.SchemaVersion() + 1
	var buf bytes.Buffer
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	var tn *TooNewError
	_, _, err = Inspect(ctx, bytes.NewReader(buf.Bytes()), testPW, t.TempDir())
	if !errors.As(err, &tn) || !strings.Contains(err.Error(), "v99.0.0") {
		t.Fatalf("manifest too new: %v", err)
	}
	// The database itself is newer (manifest lies).
	snap.Manifest.Schema = store.SchemaVersion()
	db, err := sql.Open("sqlite", snap.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 9999"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	buf.Reset()
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Inspect(ctx, bytes.NewReader(buf.Bytes()), testPW, t.TempDir()); !errors.As(err, &tn) {
		t.Fatalf("db too new: %v", err)
	}
}

func TestCorruptDatabaseIsAProblem(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	snap, err := TakeSnapshot(context.Background(), a.st, a.dir, "v1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	junk := bytes.Repeat([]byte("not a database "), 100)
	if err := os.WriteFile(snap.dbPath, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	snap.dbSize = int64(len(junk))
	var buf bytes.Buffer
	if err := snap.WriteTo(&buf, testPW); err != nil {
		t.Fatal(err)
	}
	_, p, err := Inspect(context.Background(), bytes.NewReader(buf.Bytes()), testPW, t.TempDir())
	if err != nil || p == "" {
		t.Fatalf("want a problem, got %v %q", err, p)
	}
}

func readKey(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, relay.SecretKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func beforeDirs(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, BeforePrefix+"*"))
	return m
}

func TestStageAndApply(t *testing.T) {
	for _, keep := range []bool{true, false} {
		t.Run(map[bool]string{true: "keep", false: "replace"}[keep], func(t *testing.T) {
			ctx := context.Background()
			a := newInstance(t, "a.example", "alice")
			addData(t, a)
			keyA := readKey(t, a.dir)
			data := exportTo(t, a)

			b := newInstance(t, "b.example", "bob")
			if _, err := relay.NewSealer(b.dir); err != nil { // b has its own key
				t.Fatal(err)
			}
			secretB, _ := b.st.ClashSecret(ctx)
			if err := b.st.SetSetupToken(ctx, "tok", time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			m, p, err := Stage(ctx, b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{KeepLocal: keep, KeepAccount: keep}, time.Now())
			if err != nil || p != "" || m.Counts.Nodes != 2 {
				t.Fatalf("stage: %v %q %+v", err, p, m)
			}
			if !Pending(b.dir) {
				t.Fatal("not pending")
			}
			if fi, err := os.Stat(filepath.Join(b.dir, StagingDir)); err != nil || fi.Mode().Perm() != 0o700 {
				t.Fatalf("staging dir: %v %v", fi, err)
			}
			b.st.Close()

			res, err := ApplyPending(b.dir, quiet, time.Now())
			if err != nil || res == nil || !res.OK || res.RolledBack || res.BackupDir == "" {
				t.Fatalf("apply: %+v", res)
			}
			if Pending(b.dir) || exists(filepath.Join(b.dir, StagingDir)) {
				t.Fatal("staging left behind")
			}
			if !exists(filepath.Join(b.dir, res.BackupDir, DBName)) || !exists(filepath.Join(b.dir, res.BackupDir, relay.SecretKeyFile)) {
				t.Fatal("previous data not kept")
			}
			b.reopen(t)
			nodes, _ := b.st.ListNodes(ctx)
			if len(nodes) != 2 {
				t.Fatalf("nodes %d", len(nodes))
			}
			set, _ := b.st.GetSettings(ctx)
			user, _ := b.st.AdminUsername(ctx)
			hash, _ := b.st.AdminPasswordHash(ctx)
			listen, _ := b.st.WebListen(ctx)
			if keep {
				if set.PublicHost != "b.example" || set.SubscriptionBaseURL != "https://b.example" || set.Gateway.LANInterface != "eth-b.example" ||
					!set.Upgrade.AutoUpgrade || user != "bob" || hash != "hash-bob" || listen != "0.0.0.0:88b" {
					t.Fatalf("local values not kept: %+v %s %s %s", set, user, hash, listen)
				}
			} else {
				if set.PublicHost != "a.example" || set.Gateway.LANInterface != "eth-a.example" || set.Upgrade.AutoUpgrade ||
					user != "alice" || hash != "hash-alice" || listen != "0.0.0.0:88a" {
					t.Fatalf("backup values not used: %+v %s %s %s", set, user, hash, listen)
				}
			}
			if set.LogLevel != "info-a.example" {
				t.Fatalf("other settings come from the backup: %q", set.LogLevel)
			}
			// v0.34 本地解析 records come from the backup even with keepLocal.
			if ld := set.Gateway.LocalDNS; len(ld) != 1 || ld[0].Domain != "git.a.example" || ld[0].Note != "a.example" {
				t.Fatalf("keep=%v: local DNS records %+v, want the backup's", keep, ld)
			}
			if s, _ := b.st.ClashSecret(ctx); s != secretB {
				t.Fatal("clash secret of this machine not kept")
			}
			if tok, _, _ := b.st.SetupToken(ctx); tok != "" {
				t.Fatal("setup token survived although an admin exists")
			}
			if !bytes.Equal(readKey(t, b.dir), keyA) {
				t.Fatal("key not restored")
			}
			sealer, err := relay.NewSealer(b.dir)
			if err != nil {
				t.Fatal(err)
			}
			relays, _ := b.st.ListRelays(ctx)
			if len(relays) != 1 {
				t.Fatalf("relays %d", len(relays))
			}
			profs, _ := b.st.ListRuleProfiles(ctx)
			if len(profs) != 1 || profs[0].FinalTarget != "group:2" || !reflect.DeepEqual(profs[0].Groups, testGroups) || !profs[0].GeoIPNoResolve {
				t.Fatalf("rule profile groups / geoipNoResolve not restored: %+v", profs)
			}
			full, _ := b.st.GetRelay(ctx, relays[0].ID)
			if full.PortRange != "30000-30100" { // v0.29 放行的端口区间
				t.Fatalf("port range %q", full.PortRange)
			}
			if full.KeepDirect { // v0.29 保留直连节点, turned off
				t.Fatal("keepDirect not restored")
			}
			if subs, _ := b.st.ListSubscribers(ctx); len(subs) != 1 || !subs[0].IPv6Proxy {
				t.Fatalf("subscriber 我的网络有 IPv6: %+v", subs)
			}
			if c, err := sealer.Open(full.Credentials); err != nil || c.Password != "ssh-secret" {
				t.Fatalf("sealed credentials: %v %+v", err, c)
			}
			lr, err := ReadLastRestore(ctx, b.st)
			if err != nil || !lr.OK || lr.AppVersion != "v1.2.3" || lr.From == "" || lr.RestoredAt == "" {
				t.Fatalf("last restore %+v %v", lr, err)
			}
			// Nothing staged: a second boot is a no-op.
			if res, err := ApplyPending(b.dir, quiet, time.Now()); res != nil || err != nil {
				t.Fatal("applied twice")
			}
		})
	}
}

func TestApplyRollsBack(t *testing.T) {
	for _, how := range []string{"garbage", "too-new"} {
		t.Run(how, func(t *testing.T) {
			ctx := context.Background()
			a := newInstance(t, "a.example", "alice")
			addData(t, a)
			data := exportTo(t, a)
			b := newInstance(t, "b.example", "bob")
			keyB := make([]byte, 32)
			_, _ = rand.Read(keyB)
			if err := os.WriteFile(filepath.Join(b.dir, relay.SecretKeyFile), keyB, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Stage(ctx, b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{}, time.Now()); err != nil {
				t.Fatal(err)
			}
			b.st.Close()
			staged := filepath.Join(b.dir, StagingDir, DBName)
			switch how {
			case "garbage":
				if err := os.WriteFile(staged, bytes.Repeat([]byte("x"), 4096), 0o600); err != nil {
					t.Fatal(err)
				}
			case "too-new":
				db, err := sql.Open("sqlite", staged)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec("PRAGMA user_version = 9999"); err != nil {
					t.Fatal(err)
				}
				db.Close()
			}
			res, err := ApplyPending(b.dir, quiet, time.Now())
			if err != nil || res == nil || res.OK || !res.RolledBack || res.Error == "" {
				t.Fatalf("result %+v", res)
			}
			if exists(filepath.Join(b.dir, StagingDir)) || len(beforeDirs(t, b.dir)) != 0 {
				t.Fatal("staging / empty before dir left behind")
			}
			b.reopen(t)
			if u, _ := b.st.AdminUsername(ctx); u != "bob" {
				t.Fatalf("previous data not back: %s", u)
			}
			if n, _ := b.st.ListNodes(ctx); len(n) != 0 {
				t.Fatal("restored nodes visible")
			}
			if !bytes.Equal(readKey(t, b.dir), keyB) {
				t.Fatal("previous key not back")
			}
			lr, _ := ReadLastRestore(ctx, b.st)
			if lr.OK || !lr.RolledBack || lr.Error == "" {
				t.Fatalf("last restore %+v", lr)
			}
		})
	}
}

func TestApplyInterrupted(t *testing.T) {
	ctx := context.Background()
	a := newInstance(t, "a.example", "alice")
	data := exportTo(t, a)
	b := newInstance(t, "b.example", "bob")
	if _, _, err := Stage(ctx, b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.st.Close()
	// Simulate a crash right after the files were swapped.
	staging := filepath.Join(b.dir, StagingDir)
	before, err := makeBeforeDir(b.dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSynced(filepath.Join(staging, applyingDir), filepath.Base(before)); err != nil {
		t.Fatal(err)
	}
	if err := swapIn(b.dir, staging, before); err != nil {
		t.Fatal(err)
	}
	res, err := ApplyPending(b.dir, quiet, time.Now())
	if err != nil || res == nil || res.OK || !res.RolledBack {
		t.Fatalf("result %+v", res)
	}
	b.reopen(t)
	if u, _ := b.st.AdminUsername(ctx); u != "bob" {
		t.Fatalf("previous data not back: %s", u)
	}
}

func TestPruneBefore(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"20250101-000000", "20250102-000000", "20250103-000000", "20250103-000000-1", "20250104-000000"} {
		if err := os.Mkdir(filepath.Join(dir, BeforePrefix+n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pruneBefore(dir, 3, quiet)
	got := beforeDirs(t, dir)
	if len(got) != 3 || !strings.HasSuffix(got[0], "20250103-000000") {
		t.Fatalf("kept %v", got)
	}
}

func TestCleanTemp(t *testing.T) {
	dir := t.TempDir()
	f, err := CreateTemp(dir, "upload-*")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	CleanTemp(dir, time.Now())
	if !exists(f.Name()) {
		t.Fatal("fresh temp file removed")
	}
	CleanTemp(dir, time.Now().Add(2*time.Hour))
	if exists(f.Name()) {
		t.Fatal("old temp file kept")
	}
}

func TestFileName(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 5, 0, 0, time.UTC)
	if got := FileName("my host/../x", now); got != "switchyard-backup-my-host-..-x-20261130-0905.sybak" {
		t.Fatalf("got %q", got)
	}
	if got := FileName("..", now); got != "switchyard-backup-switchyard-20261130-0905.sybak" {
		t.Fatalf("got %q", got)
	}
}

// v0.16 备用节点: a device's and a rule's backups survive export / restore,
// and an archive made before them (schema 12) restores and migrates with
// empty lists.
func TestBackupsSurviveRestore(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "schema12"}[old], func(t *testing.T) {
			ctx := context.Background()
			a := newInstance(t, "a.example", "alice")
			addData(t, a)
			nodes, _ := a.st.ListNodes(ctx)
			n1, n2 := model.NodeRef(nodes[0].ID), model.NodeRef(nodes[1].ID)
			if _, err := a.st.CreateDevice(ctx, model.Device{Name: "tv", Username: "tv", Password: "pw", Access: model.AccessSOCKS5,
				DefaultOutbound: n1, BackupOutbounds: []model.OutboundRef{n2}, Enabled: true,
				Rules: []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: n2,
					Backups: []model.OutboundRef{n1}}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := a.st.SetGlobalRules(ctx, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"g"}},
				Outbound: n1, Backups: []model.OutboundRef{n2}}}); err != nil {
				t.Fatal(err)
			}
			snap, err := TakeSnapshot(ctx, a.st, a.dir, "v1.2.3", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			defer snap.Close()
			if old {
				db, err := sql.Open("sqlite", snap.dbPath)
				if err != nil {
					t.Fatal(err)
				}
				// (the 流量统计, v0.17 自定义分组 and v0.19 防 DNS 泄露 migrations are undone too: schema 12 predates all of them)
				for _, q := range []string{`DROP TABLE alert_quiet`, `ALTER TABLE relays DROP COLUMN report_hash`, `DROP TABLE server_ping_rounds`, `DROP INDEX rule_profiles_owner`, `ALTER TABLE rule_profiles DROP COLUMN owner_device_id`,
					`ALTER TABLE rule_profiles DROP COLUMN copied_from_id`, `ALTER TABLE rule_profiles DROP COLUMN copied_from_name`,
					`ALTER TABLE rule_profiles DROP COLUMN copied_at`,
					`ALTER TABLE devices DROP COLUMN backup_outbounds`, `ALTER TABLE rules DROP COLUMN backups`,
					`ALTER TABLE node_rules DROP COLUMN backups`, `ALTER TABLE global_rules DROP COLUMN backups`,
					`DROP TABLE gateway_traffic_hourly`, `DROP TABLE node_traffic_hourly`, `DROP TABLE node_traffic_daily`,
					`DROP TABLE host_traffic_hourly`, `ALTER TABLE server_extras DROP COLUMN traffic_mode`, `ALTER TABLE server_extras DROP COLUMN warn_pcts`,
					`ALTER TABLE rule_profiles DROP COLUMN "groups"`, `ALTER TABLE rule_profiles DROP COLUMN geoip_no_resolve`,
					`ALTER TABLE devices DROP COLUMN rule_profile_id`, `ALTER TABLE relays DROP COLUMN nat_ports`, `ALTER TABLE relays DROP COLUMN ssh_via_id`, `ALTER TABLE relays DROP COLUMN sub_port`, `ALTER TABLE relays DROP COLUMN sub_key`, `ALTER TABLE relays DROP COLUMN sub_hash`, `ALTER TABLE relays DROP COLUMN sub_dests`, `ALTER TABLE relays DROP COLUMN sub_fwd`, `ALTER TABLE relays DROP COLUMN port_range`, `ALTER TABLE relays DROP COLUMN keep_direct`, `ALTER TABLE subscribers DROP COLUMN ipv6_proxy`, `DROP TABLE request_log`, `DROP TABLE request_ignored`,
					`DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
					`DROP INDEX nodes_server_inbound`, `ALTER TABLE nodes DROP COLUMN via_twin`, `ALTER TABLE relays DROP COLUMN via_extra`, `ALTER TABLE nodes DROP COLUMN direct_twin`,
					`CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL`,
					fmt.Sprintf(`PRAGMA user_version = %d`, store.SchemaVersion()-20)} {
					if _, err := db.Exec(q); err != nil {
						t.Fatalf("%s: %v", q, err)
					}
				}
				db.Close()
				snap.Manifest.Schema = store.SchemaVersion() - 14
			}
			var buf bytes.Buffer
			if err := snap.WriteTo(&buf, testPW); err != nil {
				t.Fatal(err)
			}

			b := newInstance(t, "b.example", "bob")
			if _, p, err := Stage(ctx, b.st, b.dir, bytes.NewReader(buf.Bytes()), testPW, StageOptions{}, time.Now()); err != nil || p != "" {
				t.Fatalf("stage: %v %q", err, p)
			}
			b.st.Close()
			if res, err := ApplyPending(b.dir, quiet, time.Now()); err != nil || res == nil || !res.OK {
				t.Fatalf("apply: %+v %v", res, err)
			}
			b.reopen(t)
			devs, err := b.st.ListDevices(ctx)
			if err != nil || len(devs) != 1 {
				t.Fatalf("devices %v %v", devs, err)
			}
			g, _ := b.st.GetGlobalRules(ctx)
			d := devs[0]
			if old {
				if d.BackupOutbounds == nil || len(d.BackupOutbounds) != 0 || d.Rules[0].Backups != nil || g[0].Backups != nil {
					t.Fatalf("migrated backups: %+v %+v", d, g)
				}
				// v0.17: a profile from before 自定义分组 migrates with none
				// v0.19: and with 防 DNS 泄露 off
				if profs, _ := b.st.ListRuleProfiles(ctx); len(profs) != 1 || profs[0].Groups == nil || len(profs[0].Groups) != 0 || profs[0].GeoIPNoResolve {
					t.Fatalf("migrated profile groups: %+v", profs)
				}
				// v0.29: a subscriber from before 「我的网络有 IPv6」 migrates with it off
				if subs, _ := b.st.ListSubscribers(ctx); len(subs) != 1 || subs[0].IPv6Proxy {
					t.Fatalf("migrated subscriber: %+v", subs)
				}
				// v0.29: a server from before 保留直连节点 migrates with it on
				if rs, _ := b.st.ListRelays(ctx); len(rs) != 1 || !rs[0].KeepDirect {
					t.Fatalf("migrated keepDirect: %+v", rs)
				}
				// v0.31: and with no 额外中转
				if rs, _ := b.st.ListRelays(ctx); len(rs) != 1 || rs[0].ViaExtraIDs == nil || len(rs[0].ViaExtraIDs) != 0 {
					t.Fatalf("migrated viaExtraIds: %+v", rs)
				}
				return
			}
			if subs, _ := b.st.ListSubscribers(ctx); len(subs) != 1 || !subs[0].IPv6Proxy {
				t.Fatalf("restored subscriber 我的网络有 IPv6: %+v", subs)
			}
			if rs, _ := b.st.ListRelays(ctx); len(rs) != 1 || rs[0].KeepDirect || !slices.Equal(rs[0].ViaExtraIDs, []int64{9}) {
				t.Fatalf("restored keepDirect / viaExtraIds: %+v", rs)
			}
			if profs, _ := b.st.ListRuleProfiles(ctx); len(profs) != 1 || !reflect.DeepEqual(profs[0].Groups, testGroups) || !profs[0].GeoIPNoResolve {
				t.Fatalf("restored profile groups / geoipNoResolve: %+v", profs)
			}
			if !slices.Equal(d.BackupOutbounds, []model.OutboundRef{n2}) || !slices.Equal(d.Rules[0].Backups, []model.OutboundRef{n1}) ||
				!slices.Equal(g[0].Backups, []model.OutboundRef{n2}) {
				t.Fatalf("restored backups: %+v %+v", d, g)
			}
		})
	}
}

// Host NIC traffic belongs to the machine: a restore keeps this machine's
// rows, settings and NIC counter state, never the backup's.
func TestRestoreKeepsHostTraffic(t *testing.T) {
	ctx := context.Background()
	hr := time.Now().UTC().Truncate(time.Hour).Unix()
	a := newInstance(t, "a.example", "alice")
	if err := a.st.AddTraffic(ctx, store.TrafficBatch{Host: map[int64]store.HostBucket{hr: {Iface: "ens4", RX: 600 << 30, TX: 600 << 30}}},
		&store.TrafficState{GwUp: 5, GwDown: 6, GwOK: true, HostIface: "ens4", HostBootID: "boot-a", HostRx: 1, HostTx: 2, HostOK: true}); err != nil {
		t.Fatal(err)
	}
	if err := a.st.SetHostTrafficSettings(ctx, store.HostTrafficSettings{Iface: "ens4", QuotaGB: 1000, TrafficMode: store.TrafficModeOut, WarnPercents: []int{80, 95}, ResetDay: 1}); err != nil {
		t.Fatal(err)
	}
	data := exportTo(t, a)

	b := newInstance(t, "b.example", "bob")
	if err := b.st.AddTraffic(ctx, store.TrafficBatch{Host: map[int64]store.HostBucket{hr - 3600: {Iface: "eth0", RX: 7, TX: 8}}},
		&store.TrafficState{GwUp: 9, GwOK: true, HostIface: "eth0", HostBootID: "boot-b", HostRx: 70, HostTx: 80, HostOK: true}); err != nil {
		t.Fatal(err)
	}
	if err := b.st.SetHostTrafficSettings(ctx, store.HostTrafficSettings{QuotaGB: 200, TrafficMode: store.TrafficModeBoth, WarnPercents: []int{90}, ResetDay: 5}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Stage(ctx, b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.st.Close()
	if res, err := ApplyPending(b.dir, quiet, time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	b.reopen(t)
	rx, tx, err := b.st.HostTrafficSince(ctx, time.Unix(hr-7200, 0))
	if err != nil || rx != 7 || tx != 8 {
		t.Fatalf("host rows: %d %d %v (the backup's rows leaked in?)", rx, tx, err)
	}
	set, _ := b.st.HostTrafficSettings(ctx)
	if set.Iface != "" || set.QuotaGB != 200 || set.TrafficMode != store.TrafficModeBoth || set.ResetDay != 5 {
		t.Fatalf("host settings not kept: %+v", set)
	}
	st, ok, _ := b.st.TrafficState(ctx)
	if !ok || !st.HostOK || st.HostIface != "eth0" || st.HostBootID != "boot-b" || st.HostRx != 70 || st.GwOK {
		t.Fatalf("traffic state: %+v %v", st, ok)
	}
	// Other data still comes from the backup.
	if set, _ := b.st.GetSettings(ctx); set.LogLevel != "info-a.example" {
		t.Fatalf("settings %q", set.LogLevel)
	}
}
