// Package upgrade implements 检查版本 / 一键升级: it asks the Gitea release
// API for the latest release, compares it with the running build, detects
// whether this installation can upgrade itself from the panel, and talks to
// the root helper that install.sh sets up (switchyard-upgrade.path/.service).
//
// The service itself runs as an unprivileged user under ProtectSystem=strict
// and cannot replace its own binary: it only writes <data>/upgrade/request.
// systemd notices the file (switchyard-upgrade.path) and runs
// "install.sh --upgrade-from-panel" as root, which reports back through
// <data>/upgrade/status.json and <data>/upgrade/upgrade.log.
package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultAPIURL is the Gitea "latest release" endpoint of the project.
const DefaultAPIURL = "https://git.lingyu.org.cn/api/v1/repos/yanyu/proxy-router/releases/latest"

// Commands shown when the panel cannot upgrade itself.
const (
	// DockerCommand pulls the new image (run next to docker-compose.yml).
	DockerCommand = "docker compose pull && docker compose up -d"
	// InstallCommand is the README one-liner; it also installs the panel
	// upgrade helper, so later upgrades work from the panel.
	InstallCommand = "curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --upgrade"
)

const (
	maxReleaseBody = 1 << 20  // release JSON
	maxNotes       = 16 << 10 // release notes kept for the UI
	maxLogTail     = 4 << 10  // tail of upgrade.log returned by Status
)

// Info is the result of a version check.
type Info struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	// Newer: Latest is a newer version than Current (false when not Comparable).
	Newer bool `json:"newer"`
	// Comparable: Current is a release version ("dev", "-dirty" and git
	// describe builds such as v0.12.0-3-gabc1234 are not).
	Comparable  bool       `json:"comparable"`
	Notes       string     `json:"notes"`
	URL         string     `json:"url"`
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
	CheckedAt   time.Time  `json:"checkedAt"`
	// AssetOK: the release has switchyard_<tag>_linux_<arch>.tar.gz and
	// checksums.txt (what install.sh downloads).
	AssetOK bool `json:"assetOk"`
}

type release struct {
	TagName     string     `json:"tag_name"`
	Body        string     `json:"body"`
	HTMLURL     string     `json:"html_url"`
	PublishedAt *time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
	} `json:"assets"`
}

// Check fetches the latest release from apiURL (DefaultAPIURL if "") and
// compares it with current. goarch is the GOARCH of the running build.
func Check(ctx context.Context, c *http.Client, apiURL, current, goarch string) (Info, error) {
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	info := Info{Current: current, CheckedAt: time.Now()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if err != nil {
		return info, fmt.Errorf("连不上发布服务器：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return info, fmt.Errorf("发布服务器返回 HTTP %d", res.StatusCode)
	}
	var rel release
	if err := json.NewDecoder(io.LimitReader(res.Body, maxReleaseBody)).Decode(&rel); err != nil {
		return info, fmt.Errorf("发布信息格式错误：%w", err)
	}
	if !ValidTag(rel.TagName) {
		return info, fmt.Errorf("发布信息里的版本号无效：%q", rel.TagName)
	}
	info.Latest = rel.TagName
	info.Notes = truncate(rel.Body, maxNotes)
	info.URL = rel.HTMLURL
	info.PublishedAt = rel.PublishedAt
	want := fmt.Sprintf("switchyard_%s_linux_%s.tar.gz", rel.TagName, goarch)
	var pkg, sums bool
	for _, a := range rel.Assets {
		switch a.Name {
		case want:
			pkg = true
		case "checksums.txt":
			sums = true
		}
	}
	info.AssetOK = pkg && sums
	cur, ok := ParseVersion(current)
	if ok && !cur.describe {
		latest, _ := ParseVersion(rel.TagName)
		info.Comparable = true
		info.Newer = Compare(latest, cur) > 0
	}
	return info, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	// do not cut a UTF-8 sequence in half
	for len(s) > 0 && s[len(s)-1]&0xC0 == 0x80 {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1]
	}
	return s + "\n…"
}

// ---------------------------------------------------------------------------
// versions
// ---------------------------------------------------------------------------

// tagRE is the tag format install.sh --upgrade-from-panel accepts.
var tagRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$`)

// ValidTag reports whether tag is a release tag such as v0.12.0 or v1.0.0-rc.1.
func ValidTag(tag string) bool { return len(tag) <= 64 && tagRE.MatchString(tag) }

var versionRE = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// describeRE matches what git describe appends after the tag ("3-gabc1234",
// optionally followed by "-dirty").
var describeRE = regexp.MustCompile(`(^|-)[0-9]+-g[0-9a-f]{4,40}(-dirty)?$`)

// Version is a parsed semantic version.
type Version struct {
	Major, Minor, Patch int
	Pre                 string // pre-release ("rc.1"), "" for a release
	describe            bool   // a git describe / dirty build (not a release)
}

// ParseVersion parses "v1.2.3", "1.2.3-rc.1", "v0.12.0-3-gabc1234-dirty".
func ParseVersion(s string) (Version, bool) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, false
	}
	var v Version
	v.Major, _ = strconv.Atoi(m[1])
	v.Minor, _ = strconv.Atoi(m[2])
	v.Patch, _ = strconv.Atoi(m[3])
	v.Pre = m[4]
	if v.Pre != "" && (describeRE.MatchString(v.Pre) || v.Pre == "dirty" || strings.HasSuffix(v.Pre, "-dirty")) {
		v.describe = true
	}
	return v, true
}

// Compare returns -1, 0 or 1 (semver precedence; a release sorts after its
// pre-releases).
func Compare(a, b Version) int {
	for _, d := range [3]int{a.Major - b.Major, a.Minor - b.Minor, a.Patch - b.Patch} {
		if d != 0 {
			return sign(d)
		}
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	}
	pa, pb := strings.Split(a.Pre, "."), strings.Split(b.Pre, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		switch {
		case ea == nil && eb == nil:
			if na != nb {
				return sign(na - nb)
			}
		case ea == nil:
			return -1 // numeric identifiers sort first
		case eb == nil:
			return 1
		default:
			if c := strings.Compare(pa[i], pb[i]); c != 0 {
				return c
			}
		}
	}
	return sign(len(pa) - len(pb))
}

func sign(d int) int {
	switch {
	case d < 0:
		return -1
	case d > 0:
		return 1
	}
	return 0
}

// ---------------------------------------------------------------------------
// installation mode
// ---------------------------------------------------------------------------

// Mode is how this installation is upgraded.
type Mode string

const (
	// ModePanel: install.sh set up the root helper; the panel can upgrade.
	ModePanel Mode = "panel"
	// ModeDocker: running in a container; pull a new image.
	ModeDocker Mode = "docker"
	// ModeLegacy: a systemd install from before the helper existed; one
	// manual install.sh --upgrade adds it.
	ModeLegacy Mode = "systemd-legacy"
	// ModeManual: anything else (run by hand, --no-service, …).
	ModeManual Mode = "manual"
)

// Paths are the files DetectMode looks at (tests replace them).
type Paths struct {
	HelperUnit  string // switchyard-upgrade.path
	ServiceUnit string // switchyard.service
	DockerEnv   string // /.dockerenv
}

// DefaultPaths are the real locations.
var DefaultPaths = Paths{
	HelperUnit:  "/etc/systemd/system/switchyard-upgrade.path",
	ServiceUnit: "/etc/systemd/system/switchyard.service",
	DockerEnv:   "/.dockerenv",
}

// DetectMode works out how this installation can be upgraded.
func DetectMode(p Paths, dataDir string) Mode {
	if exists(p.HelperUnit) && dataDir != "" && writableDir(Dir(dataDir)) {
		return ModePanel
	}
	if exists(p.DockerEnv) {
		return ModeDocker
	}
	if exists(p.ServiceUnit) {
		return ModeLegacy
	}
	return ModeManual
}

// Command is what to run on the server when the panel cannot upgrade
// itself ("" for ModePanel).
func Command(m Mode) string {
	switch m {
	case ModePanel:
		return ""
	case ModeDocker:
		return DockerCommand
	}
	return InstallCommand
}

func exists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// writableDir: dir is a directory this process can create files in.
func writableDir(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
	return true
}

// ---------------------------------------------------------------------------
// request / status (files shared with install.sh --upgrade-from-panel)
// ---------------------------------------------------------------------------

// Dir is <data>/upgrade.
func Dir(dataDir string) string { return filepath.Join(dataDir, "upgrade") }

// States written to status.json by install.sh.
const (
	StateRunning    = "running"
	StateDone       = "done"
	StateFailed     = "failed"
	StateRolledBack = "rolled_back"
)

// staleRunning: a "running" status older than this is a helper that died
// (killed by TimeoutStartSec=15min) and no longer blocks a new request.
const staleRunning = 20 * time.Minute

// stalePending: a request the helper has not picked up after this long is
// stuck (path unit not active, or written in a moment it could not see): it
// no longer blocks a new request, and the panel says so.
const stalePending = 2 * time.Minute

// ErrBusy: an upgrade is requested or running already.
var ErrBusy = errors.New("upgrade already in progress")

// Status is status.json plus the tail of upgrade.log.
type Status struct {
	// State is "" (never run), running, done, failed or rolled_back.
	State string `json:"state"`
	From  string `json:"from"`
	To    string `json:"to"`
	Error string `json:"error"`
	At    string `json:"at"`
	// Pending: a request is waiting for the helper to pick it up.
	Pending bool `json:"pending"`
	// Requested is the version in the pending request ("latest" or a tag).
	Requested string `json:"requested,omitempty"`
	// Stuck: the pending request has waited longer than the helper ever
	// needs to pick it up (the upgrade service is not running).
	Stuck       bool      `json:"stuck,omitempty"`
	requestedAt time.Time // request file mtime
	Log         string    `json:"log"`
}

// Busy reports whether a new request must wait.
func (s Status) Busy(now time.Time) bool {
	if s.Pending {
		return s.requestedAt.IsZero() || now.Sub(s.requestedAt) < stalePending
	}
	if s.State != StateRunning {
		return false
	}
	at, err := time.Parse(time.RFC3339, s.At)
	return err == nil && now.Sub(at) < staleRunning
}

// ReadStatus reads <data>/upgrade/status.json, the pending request and the
// last 4 KiB of upgrade.log. Missing files are not an error.
func ReadStatus(dataDir string) (Status, error) {
	var st Status
	dir := Dir(dataDir)
	if b, err := readSmall(filepath.Join(dir, "status.json"), 64<<10); err == nil {
		if err := json.Unmarshal(b, &st); err != nil {
			return st, fmt.Errorf("status.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return st, err
	}
	if b, err := readSmall(filepath.Join(dir, "request"), 256); err == nil {
		st.Pending = true
		st.Requested = strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
		if fi, err := os.Stat(filepath.Join(dir, "request")); err == nil {
			st.requestedAt = fi.ModTime()
			st.Stuck = time.Since(st.requestedAt) >= stalePending
		}
	}
	if f, err := os.Open(filepath.Join(dir, "upgrade.log")); err == nil {
		defer f.Close()
		if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
			off := fi.Size() - maxLogTail
			if off > 0 {
				_, _ = f.Seek(off, io.SeekStart)
			}
			b, _ := io.ReadAll(io.LimitReader(f, maxLogTail))
			if off > 0 {
				// drop the partial first line
				if i := strings.IndexByte(string(b), '\n'); i >= 0 {
					b = b[i+1:]
				}
			}
			st.Log = string(b)
		}
	}
	return st, nil
}

func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// Request asks the root helper to upgrade to version (a tag or "latest"):
// it atomically writes <data>/upgrade/request. ErrBusy when an upgrade is
// already requested or running.
func Request(dataDir, version string, now time.Time) error {
	if version != "latest" && !ValidTag(version) {
		return fmt.Errorf("版本号无效：%q", version)
	}
	// the auto-upgrade tick and a click must not both pass the Busy check
	requestMu.Lock()
	defer requestMu.Unlock()
	st, err := ReadStatus(dataDir)
	if err != nil {
		return err
	}
	if st.Busy(now) {
		return ErrBusy
	}
	dir := Dir(dataDir)
	f, err := os.CreateTemp(dir, ".request-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.WriteString(version + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, filepath.Join(dir, "request"))
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

var requestMu sync.Mutex

// ---------------------------------------------------------------------------
// auto-upgrade
// ---------------------------------------------------------------------------

// Memory is <data>/upgrade/last.json: what auto-upgrade tried before.
type Memory struct {
	// FailedTags are versions whose upgrade failed or was rolled back; auto
	// upgrade never retries them (a manual 立即升级 still can).
	FailedTags []string `json:"failedTags,omitempty"`
	// LastTag / LastAt: the last automatic request.
	LastTag string    `json:"lastTag,omitempty"`
	LastAt  time.Time `json:"lastAt,omitzero"`
}

// Failed reports whether tag failed before.
func (m Memory) Failed(tag string) bool {
	for _, t := range m.FailedTags {
		if t == tag {
			return true
		}
	}
	return false
}

// NoteStatus records the version of a failed / rolled back upgrade.
// It reports whether m changed.
func (m *Memory) NoteStatus(st Status) bool {
	if (st.State != StateFailed && st.State != StateRolledBack) || !ValidTag(st.To) || m.Failed(st.To) {
		return false
	}
	m.FailedTags = append(m.FailedTags, st.To)
	if len(m.FailedTags) > 20 {
		m.FailedTags = m.FailedTags[len(m.FailedTags)-20:]
	}
	return true
}

// LoadMemory reads last.json (zero Memory when missing or unreadable).
func LoadMemory(dataDir string) Memory {
	var m Memory
	if b, err := readSmall(filepath.Join(Dir(dataDir), "last.json"), 64<<10); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// SaveMemory writes last.json atomically.
func SaveMemory(dataDir string, m Memory) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	dir := Dir(dataDir)
	f, err := os.CreateTemp(dir, ".last-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, filepath.Join(dir, "last.json"))
	}
	if werr != nil {
		_ = os.Remove(tmp)
	}
	return werr
}

// AutoWindow is the local-time hour range [start, end) for auto upgrades.
const (
	AutoWindowStart = 3
	AutoWindowEnd   = 5
)

// InAutoWindow reports whether now (local time) is between 03:00 and 05:00.
func InAutoWindow(now time.Time) bool {
	h := now.Hour()
	return h >= AutoWindowStart && h < AutoWindowEnd
}

// ShouldAutoUpgrade is the auto-upgrade decision: enabled, a newer
// release with this machine's package, a panel-capable install, inside the
// night window, and a version that has not failed before. Each version is
// requested automatically at most once (if that attempt did not leave us on
// it, something is wrong and a person should look).
func ShouldAutoUpgrade(enabled bool, info Info, mode Mode, now time.Time, mem Memory) bool {
	return enabled && info.Comparable && info.Newer && info.AssetOK && mode == ModePanel &&
		InAutoWindow(now) && ValidTag(info.Latest) && !mem.Failed(info.Latest) && mem.LastTag != info.Latest
}
