package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func releaseServer(t *testing.T, tag string, assets ...string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		type asset struct {
			Name string `json:"name"`
		}
		var as []asset
		for _, a := range assets {
			as = append(as, asset{a})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag, "body": "- 修复了一些问题\n- 新功能", "html_url": "https://example.com/releases/" + tag,
			"published_at": "2026-11-01T10:00:00Z", "assets": as,
		})
	}))
	t.Cleanup(ts.Close)
	return ts
}

func fullAssets(tag string) []string {
	return []string{"switchyard_" + tag + "_linux_amd64.tar.gz", "switchyard_" + tag + "_linux_arm64.tar.gz", "checksums.txt"}
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, current, latest string
		assets                []string
		newer, comparable     bool
		assetOK               bool
	}{
		{"newer", "v0.12.0", "v0.13.0", fullAssets("v0.13.0"), true, true, true},
		{"equal", "v0.13.0", "v0.13.0", fullAssets("v0.13.0"), false, true, true},
		{"older", "v0.14.0", "v0.13.0", fullAssets("v0.13.0"), false, true, true},
		{"prerelease current", "v0.13.0-rc.1", "v0.13.0", fullAssets("v0.13.0"), true, true, true},
		{"dev", "dev", "v0.13.0", fullAssets("v0.13.0"), false, false, true},
		{"describe", "v0.12.0-3-gabc1234", "v0.13.0", fullAssets("v0.13.0"), false, false, true},
		{"dirty", "v0.12.0-dirty", "v0.13.0", fullAssets("v0.13.0"), false, false, true},
		{"missing asset", "v0.12.0", "v0.13.0", []string{"switchyard_v0.13.0_linux_arm64.tar.gz", "checksums.txt"}, true, true, false},
		{"missing checksums", "v0.12.0", "v0.13.0", []string{"switchyard_v0.13.0_linux_amd64.tar.gz"}, true, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := releaseServer(t, c.latest, c.assets...)
			info, err := Check(ctx, ts.Client(), ts.URL, c.current, "amd64")
			if err != nil {
				t.Fatal(err)
			}
			if info.Latest != c.latest || info.Current != c.current {
				t.Fatalf("versions: %+v", info)
			}
			if info.Newer != c.newer || info.Comparable != c.comparable || info.AssetOK != c.assetOK {
				t.Fatalf("got newer=%v comparable=%v assetOK=%v, want %v %v %v", info.Newer, info.Comparable, info.AssetOK, c.newer, c.comparable, c.assetOK)
			}
			if !strings.Contains(info.Notes, "新功能") || info.URL == "" || info.PublishedAt == nil || info.CheckedAt.IsZero() {
				t.Fatalf("details: %+v", info)
			}
		})
	}
}

func TestCheckErrors(t *testing.T) {
	ctx := context.Background()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer bad.Close()
	if _, err := Check(ctx, bad.Client(), bad.URL, "v0.1.0", "amd64"); err == nil {
		t.Fatal("404 must fail")
	}
	ts := releaseServer(t, "latest; rm -rf /")
	if _, err := Check(ctx, ts.Client(), ts.URL, "v0.1.0", "amd64"); err == nil {
		t.Fatal("invalid tag must fail")
	}
}

func TestCompare(t *testing.T) {
	order := []string{"v0.9.0", "v0.10.0-alpha", "v0.10.0-alpha.1", "v0.10.0-alpha.beta", "v0.10.0-beta.2", "v0.10.0-beta.11", "v0.10.0-rc.1", "v0.10.0", "v0.10.1", "v1.0.0"}
	for i := 0; i+1 < len(order); i++ {
		a, ok1 := ParseVersion(order[i])
		b, ok2 := ParseVersion(order[i+1])
		if !ok1 || !ok2 {
			t.Fatalf("parse %s / %s", order[i], order[i+1])
		}
		if Compare(a, b) != -1 || Compare(b, a) != 1 || Compare(a, a) != 0 {
			t.Fatalf("%s < %s", order[i], order[i+1])
		}
	}
	if _, ok := ParseVersion("dev"); ok {
		t.Fatal("dev parsed")
	}
	for _, tag := range []string{"v1.2.3", "v0.12.0-rc.1"} {
		if !ValidTag(tag) {
			t.Fatal(tag)
		}
	}
	for _, tag := range []string{"1.2.3", "v1.2", "v1.2.3-", "v1.2.3;id", "latest", "v1.2.3-a b"} {
		if ValidTag(tag) {
			t.Fatal(tag)
		}
	}
}

func TestDetectMode(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	touch := func(p string) {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := Paths{HelperUnit: filepath.Join(root, "helper.path"), ServiceUnit: filepath.Join(root, "sy.service"), DockerEnv: filepath.Join(root, "dockerenv")}
	if m := DetectMode(p, data); m != ModeManual {
		t.Fatalf("nothing: %s", m)
	}
	touch(p.ServiceUnit)
	if m := DetectMode(p, data); m != ModeLegacy {
		t.Fatalf("unit only: %s", m)
	}
	// helper unit without the upgrade dir: still legacy
	touch(p.HelperUnit)
	if m := DetectMode(p, data); m != ModeLegacy {
		t.Fatalf("helper without dir: %s", m)
	}
	if err := os.Mkdir(Dir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	if m := DetectMode(p, data); m != ModePanel {
		t.Fatalf("helper: %s", m)
	}
	if m := DetectMode(p, ""); m != ModeLegacy {
		t.Fatalf("no data dir: %s", m)
	}
	touch(p.DockerEnv)
	if m := DetectMode(Paths{DockerEnv: p.DockerEnv, ServiceUnit: p.ServiceUnit}, data); m != ModeDocker {
		t.Fatalf("docker: %s", m)
	}
	if Command(ModePanel) != "" || Command(ModeDocker) != DockerCommand || Command(ModeLegacy) != InstallCommand || Command(ModeManual) != InstallCommand {
		t.Fatal("commands")
	}
}

func TestRequestStatus(t *testing.T) {
	data := t.TempDir()
	now := time.Now()
	if err := Request(data, "v1.0.0", now); err == nil {
		t.Fatal("missing upgrade dir must fail")
	}
	dir := Dir(data)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(data)
	if err != nil || st.State != "" || st.Pending || st.Busy(now) {
		t.Fatalf("empty: %+v %v", st, err)
	}
	if err := Request(data, "v1.0.0;reboot", now); err == nil {
		t.Fatal("invalid tag accepted")
	}
	if err := Request(data, "latest", now); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "request"))
	if string(b) != "latest\n" {
		t.Fatalf("request = %q", b)
	}
	st, _ = ReadStatus(data)
	if !st.Pending || st.Requested != "latest" || !st.Busy(now) {
		t.Fatalf("pending: %+v", st)
	}
	if err := Request(data, "v1.0.0", now); !errors.Is(err, ErrBusy) {
		t.Fatalf("second request: %v", err)
	}
	// the helper picked it up and is running
	_ = os.Remove(filepath.Join(dir, "request"))
	at := now.Add(-time.Minute).UTC().Format(time.RFC3339)
	writeStatus := func(state, at string) {
		b, _ := json.Marshal(map[string]string{"state": state, "from": "v0.9.0", "to": "v1.0.0", "error": "", "at": at})
		if err := os.WriteFile(filepath.Join(dir, "status.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeStatus(StateRunning, at)
	if err := Request(data, "v1.0.0", now); !errors.Is(err, ErrBusy) {
		t.Fatalf("running: %v", err)
	}
	// a running status older than 20 minutes is a dead helper
	writeStatus(StateRunning, now.Add(-time.Hour).UTC().Format(time.RFC3339))
	if st, _ := ReadStatus(data); st.Busy(now) {
		t.Fatal("stale running still busy")
	}
	writeStatus(StateFailed, at)
	// log tail: at most 4 KiB, starting on a line boundary
	var log strings.Builder
	for i := 0; log.Len() < 10<<10; i++ {
		log.WriteString("==> line of the upgrade log\n")
	}
	log.WriteString("错误 sha256 校验失败\n")
	if err := os.WriteFile(filepath.Join(dir, "upgrade.log"), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = ReadStatus(data)
	if err != nil || st.State != StateFailed || st.To != "v1.0.0" || st.Busy(now) {
		t.Fatalf("failed: %+v %v", st, err)
	}
	if len(st.Log) > maxLogTail || !strings.HasPrefix(st.Log, "==>") || !strings.HasSuffix(st.Log, "sha256 校验失败\n") {
		t.Fatalf("log tail (%d): %q…", len(st.Log), st.Log[:40])
	}
	if err := Request(data, "v1.0.0", now); err != nil {
		t.Fatal(err)
	}
	// a request nobody picked up for minutes is stuck: reported, not busy,
	// and a new request replaces it
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "request"), old, old); err != nil {
		t.Fatal(err)
	}
	st, _ = ReadStatus(data)
	if !st.Pending || !st.Stuck || st.Busy(time.Now()) {
		t.Fatalf("stuck: %+v", st)
	}
	if err := Request(data, "v1.1.0", time.Now()); err != nil {
		t.Fatalf("replace stuck: %v", err)
	}
	if st, _ = ReadStatus(data); st.Stuck || st.Requested != "v1.1.0" {
		t.Fatalf("after replace: %+v", st)
	}
}

func TestMemory(t *testing.T) {
	data := t.TempDir()
	if err := os.Mkdir(Dir(data), 0o700); err != nil {
		t.Fatal(err)
	}
	m := LoadMemory(data)
	if m.Failed("v1.0.0") {
		t.Fatal("empty memory")
	}
	if !m.NoteStatus(Status{State: StateRolledBack, To: "v1.0.0"}) || m.NoteStatus(Status{State: StateRolledBack, To: "v1.0.0"}) {
		t.Fatal("note rolled back once")
	}
	if m.NoteStatus(Status{State: StateDone, To: "v1.1.0"}) || m.NoteStatus(Status{State: StateFailed, To: "latest"}) {
		t.Fatal("done / non-tag recorded")
	}
	m.LastTag = "v1.0.0"
	m.LastAt = time.Now()
	if err := SaveMemory(data, m); err != nil {
		t.Fatal(err)
	}
	got := LoadMemory(data)
	if !got.Failed("v1.0.0") || got.LastTag != "v1.0.0" {
		t.Fatalf("reload: %+v", got)
	}
}

func TestShouldAutoUpgrade(t *testing.T) {
	night := time.Date(2026, 11, 30, 3, 30, 0, 0, time.Local)
	info := Info{Current: "v0.12.0", Latest: "v0.13.0", Newer: true, Comparable: true, AssetOK: true}
	if !ShouldAutoUpgrade(true, info, ModePanel, night, Memory{}) {
		t.Fatal("should upgrade")
	}
	for _, h := range []int{2, 5, 12, 23} {
		if ShouldAutoUpgrade(true, info, ModePanel, night.Add(time.Duration(h-3)*time.Hour), Memory{}) {
			t.Fatalf("hour %d is outside the window", h)
		}
	}
	if !ShouldAutoUpgrade(true, info, ModePanel, time.Date(2026, 11, 30, 4, 59, 0, 0, time.Local), Memory{}) {
		t.Fatal("04:59 is inside")
	}
	if ShouldAutoUpgrade(false, info, ModePanel, night, Memory{}) {
		t.Fatal("disabled")
	}
	for _, m := range []Mode{ModeDocker, ModeLegacy, ModeManual} {
		if ShouldAutoUpgrade(true, info, m, night, Memory{}) {
			t.Fatalf("mode %s", m)
		}
	}
	if ShouldAutoUpgrade(true, info, ModePanel, night, Memory{FailedTags: []string{"v0.13.0"}}) {
		t.Fatal("failed tag retried")
	}
	if ShouldAutoUpgrade(true, info, ModePanel, night, Memory{LastTag: "v0.13.0"}) {
		t.Fatal("same tag requested twice")
	}
	for _, mut := range []func(*Info){
		func(i *Info) { i.Newer = false },
		func(i *Info) { i.Comparable = false },
		func(i *Info) { i.AssetOK = false },
	} {
		i := info
		mut(&i)
		if ShouldAutoUpgrade(true, i, ModePanel, night, Memory{}) {
			t.Fatalf("%+v", i)
		}
	}
}
