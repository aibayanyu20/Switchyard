package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/upgrade"
)

// upgradeEnv is an authed env whose release API is a local test server
// (latest = tag) and whose install mode files live in a temp dir.
type upgradeEnv struct {
	*testEnv
	data  string
	paths upgrade.Paths
	hits  *atomic.Int32
}

func newUpgradeEnv(t *testing.T, current, tag string) *upgradeEnv {
	t.Helper()
	e := newAuthedEnv(t)
	hits := &atomic.Int32{}
	rel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag, "body": "更新说明", "html_url": "https://example.com/" + tag,
			"assets": []map[string]string{{"name": "switchyard_" + tag + "_linux_" + goruntime.GOARCH + ".tar.gz"}, {"name": "checksums.txt"}},
		})
	}))
	t.Cleanup(rel.Close)
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	p := upgrade.Paths{HelperUnit: filepath.Join(root, "switchyard-upgrade.path"), ServiceUnit: filepath.Join(root, "switchyard.service"), DockerEnv: filepath.Join(root, "dockerenv")}
	e.srv.ver = current
	e.srv.dataDir = data
	e.srv.upPaths = p
	e.srv.upAPI = rel.URL
	e.srv.upHTTP = rel.Client()
	return &upgradeEnv{testEnv: e, data: data, paths: p, hits: hits}
}

// panel makes the install panel-capable (helper unit + upgrade dir).
func (u *upgradeEnv) panel() {
	u.t.Helper()
	if err := os.WriteFile(u.paths.HelperUnit, nil, 0o644); err != nil {
		u.t.Fatal(err)
	}
	if err := os.MkdirAll(upgrade.Dir(u.data), 0o700); err != nil {
		u.t.Fatal(err)
	}
}

func TestSystemVersion(t *testing.T) {
	u := newUpgradeEnv(t, "v0.12.0", "v0.13.0")
	var v versionResponse
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200).json(t, &v)
	if v.Current != "v0.12.0" || v.Latest != "v0.13.0" || !v.Newer || !v.Comparable || !v.AssetOK || v.Mode != upgrade.ModeManual || v.Command != upgrade.InstallCommand {
		t.Fatalf("version: %+v", v)
	}
	// cached: a second GET does not ask the release server again
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200)
	if n := u.hits.Load(); n != 1 {
		t.Fatalf("release API hits = %d, want 1", n)
	}
	u.mustStatus(u.do("POST", "/api/system/version/check", nil), 200).json(t, &v)
	if n := u.hits.Load(); n != 2 {
		t.Fatalf("forced check hits = %d, want 2", n)
	}
	u.panel()
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200).json(t, &v)
	if v.Mode != upgrade.ModePanel || v.Command != "" {
		t.Fatalf("panel: %+v", v)
	}
	// the release server is down: POST fails, GET keeps the cached result
	u.srv.upAPI = "http://127.0.0.1:1/latest"
	r := u.mustStatus(u.do("POST", "/api/system/version/check", nil), 502)
	if !strings.Contains(string(r.body), "version_check_failed") {
		t.Fatalf("check failure: %s", r.body)
	}
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200).json(t, &v)
	if v.Latest != "v0.13.0" {
		t.Fatalf("cached after failure: %+v", v)
	}
	// unauthenticated
	anon := &http.Client{}
	res, err := anon.Get(u.ts.URL + "/api/system/version")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("anonymous: %d", res.StatusCode)
	}
}

func TestStartUpgrade(t *testing.T) {
	u := newUpgradeEnv(t, "v0.12.0", "v0.13.0")
	// manual install: 409 with the install.sh command
	var body map[string]any
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{}), 409).json(t, &body)
	if body["code"] != "upgrade_unsupported" || body["command"] != upgrade.InstallCommand || body["mode"] != string(upgrade.ModeManual) {
		t.Fatalf("manual: %v", body)
	}
	if err := os.WriteFile(u.paths.ServiceUnit, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{}), 409).json(t, &body)
	if body["mode"] != string(upgrade.ModeLegacy) || !strings.Contains(body["error"].(string), "先在服务器上运行一次") {
		t.Fatalf("legacy: %v", body)
	}
	if err := os.WriteFile(u.paths.DockerEnv, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{}), 409).json(t, &body)
	if body["mode"] != string(upgrade.ModeDocker) || body["command"] != upgrade.DockerCommand {
		t.Fatalf("docker: %v", body)
	}

	u.panel()
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{"version": "v1; reboot"}), 400)
	// no check yet: requests "latest"
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{}), 202).json(t, &body)
	if body["version"] != "latest" {
		t.Fatalf("start: %v", body)
	}
	b, _ := os.ReadFile(filepath.Join(upgrade.Dir(u.data), "request"))
	if string(b) != "latest\n" {
		t.Fatalf("request file %q", b)
	}
	u.mustStatus(u.do("POST", "/api/system/upgrade", map[string]string{}), 409).json(t, &body)
	if body["code"] != "upgrade_busy" {
		t.Fatalf("busy: %v", body)
	}
	var st upgradeStatusResponse
	u.mustStatus(u.do("GET", "/api/system/upgrade", nil), 200).json(t, &st)
	if !st.Pending || st.Requested != "latest" || st.Mode != upgrade.ModePanel || st.Current != "v0.12.0" {
		t.Fatalf("status: %+v", st)
	}

	// the helper ran and failed; after a check the default version is the latest tag
	_ = os.Remove(filepath.Join(upgrade.Dir(u.data), "request"))
	status := `{"state":"failed","from":"v0.12.0","to":"v0.13.0","error":"sha256 校验失败","at":"2026-11-30T03:10:00Z"}`
	if err := os.WriteFile(filepath.Join(upgrade.Dir(u.data), "status.json"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(upgrade.Dir(u.data), "upgrade.log"), []byte("==> 下载\n错误 sha256 校验失败\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u.mustStatus(u.do("GET", "/api/system/upgrade", nil), 200).json(t, &st)
	if st.State != upgrade.StateFailed || st.Error != "sha256 校验失败" || !strings.Contains(st.Log, "校验失败") || st.Pending {
		t.Fatalf("failed status: %+v", st)
	}
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200)
	u.mustStatus(u.do("POST", "/api/system/upgrade", nil), 202).json(t, &body)
	if body["version"] != "v0.13.0" {
		t.Fatalf("default version: %v", body)
	}
}

func TestUpgradeSettings(t *testing.T) {
	u := newUpgradeEnv(t, "v0.12.0", "v0.13.0")
	u.mustStatus(u.do("PUT", "/api/system/upgrade/settings", map[string]any{}), 400)
	u.mustStatus(u.do("PUT", "/api/system/upgrade/settings", map[string]any{"autoUpgrade": true}), 200)
	var got struct {
		Settings struct {
			Upgrade struct {
				AutoUpgrade bool `json:"autoUpgrade"`
			} `json:"upgrade"`
		} `json:"settings"`
	}
	u.mustStatus(u.do("GET", "/api/settings", nil), 200).json(t, &got)
	if !got.Settings.Upgrade.AutoUpgrade {
		t.Fatal("autoUpgrade not saved")
	}
	// PUT /api/settings keeps it (even when the client sends false)
	var full map[string]any
	r := u.mustStatus(u.do("GET", "/api/settings", nil), 200)
	r.json(t, &full)
	settings := full["settings"].(map[string]any)
	settings["upgrade"] = map[string]any{"autoUpgrade": false}
	u.mustStatus(u.do("PUT", "/api/settings", settings), 200)
	u.mustStatus(u.do("GET", "/api/settings", nil), 200).json(t, &got)
	if !got.Settings.Upgrade.AutoUpgrade {
		t.Fatal("PUT /api/settings changed autoUpgrade")
	}
	var v versionResponse
	u.mustStatus(u.do("GET", "/api/system/version", nil), 200).json(t, &v)
	if !v.AutoUpgrade {
		t.Fatal("version response autoUpgrade")
	}
}

func TestUpgradeTick(t *testing.T) {
	u := newUpgradeEnv(t, "v0.12.0", "v0.13.0")
	u.panel()
	ctx := context.Background()
	night := time.Date(2026, 11, 30, 3, 20, 0, 0, time.Local)
	u.srv.now = func() time.Time { return night }
	reqFile := filepath.Join(upgrade.Dir(u.data), "request")

	// off: checks, but never requests
	u.srv.upgradeTick(ctx, night)
	if _, err := os.Stat(reqFile); err == nil {
		t.Fatal("auto upgrade off but requested")
	}
	u.mustStatus(u.do("PUT", "/api/system/upgrade/settings", map[string]any{"autoUpgrade": true}), 200)
	// on, but in the afternoon
	u.srv.upgradeTick(ctx, night.Add(12*time.Hour))
	if _, err := os.Stat(reqFile); err == nil {
		t.Fatal("requested outside the window")
	}
	u.srv.upgradeTick(ctx, night)
	b, err := os.ReadFile(reqFile)
	if err != nil || string(b) != "v0.13.0\n" {
		t.Fatalf("request = %q %v", b, err)
	}
	if m := upgrade.LoadMemory(u.data); m.LastTag != "v0.13.0" {
		t.Fatalf("memory: %+v", m)
	}
	// it rolled back: never retried automatically, and remembered as failed
	_ = os.Remove(reqFile)
	status := `{"state":"rolled_back","from":"v0.12.0","to":"v0.13.0","error":"新版本没有启动","at":"2026-11-30T03:25:00Z"}`
	if err := os.WriteFile(filepath.Join(upgrade.Dir(u.data), "status.json"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	u.srv.upgradeTick(ctx, night.Add(24*time.Hour))
	if _, err := os.Stat(reqFile); err == nil {
		t.Fatal("rolled back version requested again")
	}
	if m := upgrade.LoadMemory(u.data); !m.Failed("v0.13.0") {
		t.Fatalf("failed tag not remembered: %+v", m)
	}
}
