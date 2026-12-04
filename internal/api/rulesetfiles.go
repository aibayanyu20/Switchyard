package api

// Copies of the remote rule sets on this machine. sing-box downloads a
// remote rule set before it serves anything, so a slow download used to
// interrupt everyone and then fail; and a set with IP ranges has to be split
// to stay out of DNS (compiler.SplitRuleSet). So the sets are downloaded
// here, through the same exit, and compiled as local files. A running
// sing-box is never replaced for a set that is not here (compileAndApply).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/rulelists"
)

const (
	setFileWait     = 10 * time.Second // applies wait this long for a new download
	setFileTimeout  = 5 * time.Minute  // one download, and then its conversion; they go on after the wait
	setFileParallel = 6
	setFileRetry    = 5 * time.Minute // a failed download is tried again after
	setFileCheck    = 10 * time.Minute
	maxSetFile      = 128 << 20
)

// ruleSetFiles is the state of the copies. startFailed is guarded by
// Server.mu, files is held while a copy is replaced or looked at, mu guards
// the rest.
type ruleSetFiles struct {
	mu       sync.Mutex
	fetching map[string]*setFetch // by file
	failed   map[string]setFailure
	exits    map[string]*setExit // by RemoteRuleSet.Exit
	dirty    bool                // a download changed what the config should be
	kick     chan struct{}
	sem      chan struct{} // downloads
	convert  chan struct{} // conversions, one at a time
	wait     time.Duration // setFileWait (tests shorten it)
	files    sync.RWMutex
	sums     sync.Map // path -> fileSum
	// startFailed are the sets the last apply could not do without.
	startFailed []compiler.RemoteRuleSet
}

// setFetch is one running download. key is its setFailKey. applying: an apply
// waits for it (until at most) and compiles again itself.
type setFetch struct {
	key      string
	cancel   context.CancelFunc
	done     chan struct{}
	until    time.Time
	err      error
	applying bool
}

type setFailure struct {
	at  time.Time
	err error
}

// setExit is a sing-box that only runs while something is downloaded through
// a node or relay. refs is guarded by ruleSetFiles.mu.
type setExit struct {
	refs   int
	once   sync.Once
	client *http.Client
	stop   func()
	err    error
}

func newRuleSetFiles() *ruleSetFiles {
	return &ruleSetFiles{fetching: map[string]*setFetch{}, failed: map[string]setFailure{}, exits: map[string]*setExit{},
		kick: make(chan struct{}, 1), sem: make(chan struct{}, setFileParallel), convert: make(chan struct{}, 1), wait: setFileWait}
}

// setFilePath is the copy of a set (for a user set: its domain half). An
// edited address is another file.
func (s *Server) setFilePath(tag, url, format string) string {
	sum := sha256.Sum256([]byte(format + " " + url))
	return filepath.Join(s.dataDir, "rulesets", tag+"."+hex.EncodeToString(sum[:8])+".srs")
}

func setIPPath(path string) string { return strings.TrimSuffix(path, ".srs") + ".ip.srs" }

// setInfoPath holds a setInfo; its time is when the copy was last checked.
func setInfoPath(path string) string { return strings.TrimSuffix(path, ".srs") + ".json" }

// setInfo describes a complete copy and is written after its files.
type setInfo struct {
	SHA256   []string `json:"sha256"`             // of the file, or of the domain and the IP half
	NoDomain bool     `json:"noDomain,omitempty"` // compiler.RuleSetFile
}

func isUserSet(tag string) bool {
	_, ok := compiler.UserRuleSetName(tag)
	return ok
}

// ruleSetFile is compiler.Input.RuleSetFile: it only looks at the disk. A
// copy that is damaged or not complete does not count.
func (s *Server) ruleSetFile(tag, url, format string) (compiler.RuleSetFile, bool) {
	if s.dataDir == "" {
		return compiler.RuleSetFile{}, false
	}
	f := compiler.RuleSetFile{Path: s.setFilePath(tag, url, format)}
	files := []string{f.Path}
	if isUserSet(tag) {
		f.IPPath = setIPPath(f.Path)
		files = append(files, f.IPPath)
	}
	s.sets.files.RLock()
	defer s.sets.files.RUnlock()
	var info setInfo
	b, err := os.ReadFile(setInfoPath(f.Path))
	if err != nil || json.Unmarshal(b, &info) != nil || len(info.SHA256) != len(files) {
		return f, false
	}
	for i, p := range files {
		if s.sets.sum(p) != info.SHA256[i] {
			return f, false
		}
	}
	f.NoDomain = info.NoDomain
	return f, true
}

type fileSum struct {
	size  int64
	mtime time.Time
	sum   string
}

// sum is the SHA-256 of the file p, "" when it cannot be read. A file that
// looks the same is not read again.
func (x *ruleSetFiles) sum(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	if v, ok := x.sums.Load(p); ok {
		if c := v.(fileSum); c.size == fi.Size() && c.mtime.Equal(fi.ModTime()) {
			return c.sum
		}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	c := fileSum{fi.Size(), fi.ModTime(), hexSum(b)}
	x.sums.Store(p, c)
	return c.sum
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// canFetchSets: without sing-box nothing is applied and no .srs can be read.
func (s *Server) canFetchSets() bool {
	return s.dataDir != "" && s.sbBin != "" && s.rt.Status().Available
}

// missingSets are the sets cfg leaves to sing-box and config.json does not:
// what config.json has as a remote set already is in sing-box's cache.
func (s *Server) missingSets(cfg []byte) []compiler.RemoteRuleSet {
	remote := compiler.RemoteRuleSets(cfg)
	if len(remote) == 0 || !s.canFetchSets() {
		return nil
	}
	cur, _ := s.rt.CurrentConfig()
	have := compiler.RemoteRuleSets(cur)
	return slices.DeleteFunc(remote, func(rs compiler.RemoteRuleSet) bool {
		return slices.ContainsFunc(have, func(h compiler.RemoteRuleSet) bool { return sameSet(h, rs) })
	})
}

func sameSet(a, b compiler.RemoteRuleSet) bool {
	return a.Tag == b.Tag && a.URL == b.URL && a.Format == b.Format
}

// fetchSets downloads the sets cfg leaves to sing-box and reports whether
// there is a new one, so that compiling again makes a difference. It only
// waits for the missing ones, and only for the first seconds of a download
// that did not fail before: everything else goes on without the caller, who
// holds Server.mu.
func (s *Server) fetchSets(ctx context.Context, st model.Settings, cfg []byte, missing []compiler.RemoteRuleSet) bool {
	if !s.canFetchSets() {
		return false
	}
	var running []*setFetch
	for _, rs := range compiler.RemoteRuleSets(cfg) {
		wait := slices.Contains(missing, rs)
		if f := s.startSetFetch(st, rs, setFileRetry, wait); f != nil && wait {
			running = append(running, f)
		}
	}
	got := false
	for _, f := range running {
		t := time.NewTimer(time.Until(f.until))
		select {
		case <-f.done:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
		s.sets.mu.Lock()
		f.applying = false // from here on RunRuleSetFiles applies it
		select {
		case <-f.done:
			got = got || f.err == nil
		default:
		}
		s.sets.mu.Unlock()
	}
	return got
}

func setFailKey(st model.Settings, rs compiler.RemoteRuleSet) string {
	return strings.Join([]string{rs.Tag, rs.Format, rs.URL, mirrorURL(st, rs.URL), rs.Exit}, "\n")
}

// cancelSetFetches ends the running downloads that the config about to be
// applied does not need, or gets from another address or through another exit
// or mirror: they only hang in the way of the ones it does need.
func (s *Server) cancelSetFetches(in compiler.Input) {
	x := s.sets
	x.mu.Lock()
	n := len(x.fetching)
	x.mu.Unlock()
	if n == 0 {
		return
	}
	in.RuleSetFile = nil // also the sets that only refresh their copy
	cfg, err := compiler.Compile(in)
	if err != nil {
		return
	}
	want := map[string]bool{}
	for _, rs := range compiler.RemoteRuleSets(cfg) {
		want[setFailKey(in.Settings, rs)] = true
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for path, f := range x.fetching {
		if !want[f.key] {
			f.cancel()
			delete(x.fetching, path)
		}
	}
}

// forgetFailures lets the next apply try every download again at once.
func (x *ruleSetFiles) forgetFailures() {
	x.mu.Lock()
	defer x.mu.Unlock()
	clear(x.failed)
}

// startSetFetch downloads a set in the background, or joins the download that
// runs already. nil = it failed less than retry ago.
func (s *Server) startSetFetch(st model.Settings, rs compiler.RemoteRuleSet, retry time.Duration, applying bool) *setFetch {
	x := s.sets
	path, key := s.setFilePath(rs.Tag, rs.URL, rs.Format), setFailKey(st, rs)
	x.mu.Lock()
	defer x.mu.Unlock()
	if f := x.fetching[path]; f != nil {
		f.applying = f.applying || applying
		return f
	}
	f := &setFetch{key: key, done: make(chan struct{}), until: time.Now(), applying: applying}
	if last, ok := x.failed[key]; !ok {
		f.until = f.until.Add(x.wait)
	} else if time.Since(last.at) < retry {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	x.fetching[path] = f
	e := x.exits[rs.Exit]
	if e == nil {
		e = &setExit{}
		x.exits[rs.Exit] = e
	}
	e.refs++
	go func() {
		defer cancel()
		changed, err := s.fetchRuleSet(ctx, st, rs, e)
		if err != nil {
			s.log.Info("rule set: download", "tag", rs.Tag, "url", rs.URL, "err", err)
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		if x.fetching[path] == f {
			delete(x.fetching, path)
		}
		f.err = err
		switch {
		case err == nil:
			delete(x.failed, key)
		case ctx.Err() == nil: // not cancelled
			x.failed[key] = setFailure{time.Now(), err}
		}
		x.dirty = x.dirty || changed && !f.applying
		if x.dirty {
			select {
			case x.kick <- struct{}{}:
			default:
			}
		}
		close(f.done)
	}()
	return f
}

// fetchRuleSet downloads and stores a set (see storeRuleSet). Only the
// download takes one of the slots; the conversions have their own, a single
// one: sing-box needs several hundred MB for a large list.
func (s *Server) fetchRuleSet(ctx context.Context, st model.Settings, rs compiler.RemoteRuleSet, e *setExit) (changed bool, err error) {
	data, err := s.downloadSet(ctx, st, rs, e)
	if err != nil {
		return false, err
	}
	select {
	case s.sets.convert <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-s.sets.convert }()
	ctx, cancel := context.WithTimeout(ctx, setFileTimeout)
	defer cancel()
	return s.storeRuleSet(ctx, rs, data)
}

func (s *Server) downloadSet(ctx context.Context, st model.Settings, rs compiler.RemoteRuleSet, e *setExit) ([]byte, error) {
	defer s.releaseSetExit(rs.Exit, e)
	select {
	case s.sets.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.sets.sem }()
	ctx, cancel := context.WithTimeout(ctx, setFileTimeout)
	defer cancel()
	cl, err := s.setExitClient(rs.Exit, e)
	if err != nil {
		return nil, err
	}
	return downloadMirrored(ctx, cl, rs.URL, mirrorURL(st, rs.URL), maxSetFile)
}

// setExitClient returns the HTTP client of a download exit and starts its
// sing-box for the first download (not with the context of that one: others
// use it too).
func (s *Server) setExitClient(exit string, e *setExit) (*http.Client, error) {
	e.once.Do(func() {
		if exit == "" {
			e.client = downloadClient(nil)
			return
		}
		var listen string
		if listen, e.err = freeLoopbackAddr(); e.err != nil {
			return
		}
		user, pass := rand.Text(), rand.Text()
		var cfg []byte
		if cfg, e.err = compiler.ExitProxyConfig(exit, listen, user, pass); e.err != nil {
			return
		}
		if e.stop, e.err = s.rt.RunHelper(context.Background(), cfg, listen); e.err == nil {
			e.client = downloadClient(&url.URL{Scheme: "http", Host: listen, User: url.UserPassword(user, pass)})
		}
	})
	return e.client, e.err
}

// releaseSetExit stops the sing-box of an exit after the last download.
func (s *Server) releaseSetExit(exit string, e *setExit) {
	s.sets.mu.Lock()
	e.refs--
	last := e.refs == 0
	if last {
		delete(s.sets.exits, exit)
	}
	s.sets.mu.Unlock()
	if last && e.stop != nil {
		e.stop()
	}
}

// storeRuleSet converts and checks a downloaded set and writes its files
// (only changed ones: sing-box reads them again by itself). changed = the
// config has to be compiled again to use it.
func (s *Server) storeRuleSet(ctx context.Context, rs compiler.RemoteRuleSet, data []byte) (changed bool, err error) {
	tmp, err := os.MkdirTemp("", "switchyard-ruleset-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	halves := [][]byte{data}
	var info setInfo
	if isUserSet(rs.Tag) {
		if halves, info.NoDomain, err = s.splitSet(ctx, data, rs.Format, tmp); err != nil {
			return false, err
		}
	}
	// a file sing-box cannot read would break the whole config
	var sets []map[string]string
	for i, b := range halves {
		p := filepath.Join(tmp, strconv.Itoa(i)+".srs")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return false, err
		}
		sets = append(sets, map[string]string{"type": "local", "tag": strconv.Itoa(i), "format": "binary", "path": p})
		info.SHA256 = append(info.SHA256, hexSum(b))
	}
	cfg, _ := json.Marshal(map[string]any{"route": map[string]any{"rule_set": sets}})
	cfgPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		return false, err
	}
	if err := s.setTool(ctx, "check", "-c", cfgPath, "-D", tmp); err != nil {
		return false, err
	}

	path := s.setFilePath(rs.Tag, rs.URL, rs.Format)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	before, had := s.ruleSetFile(rs.Tag, rs.URL, rs.Format)
	if err := s.writeSet(path, halves, info); err != nil {
		return false, err
	}
	after, _ := s.ruleSetFile(rs.Tag, rs.URL, rs.Format)
	return !had || before != after, nil
}

func (s *Server) writeSet(path string, halves [][]byte, info setInfo) error {
	s.sets.files.Lock()
	defer s.sets.files.Unlock()
	for i, b := range halves {
		p := path
		if i == 1 {
			p = setIPPath(path)
		}
		if err := rulelists.WriteSynced(p, b); err != nil {
			return err
		}
	}
	b, _ := json.Marshal(info)
	ip := setInfoPath(path)
	if err := rulelists.WriteSynced(ip, b); err != nil {
		return err
	}
	now := time.Now()
	_ = os.Chtimes(ip, now, now) // checked now, even when unchanged
	return nil
}

// splitSet returns the domain and the IP half of a downloaded user set, both
// in binary format.
func (s *Server) splitSet(ctx context.Context, data []byte, format, tmp string) (halves [][]byte, noDomain bool, err error) {
	if format == "source" { // sing-box reads more than plain JSON
		if data, err = s.compileSet(ctx, data, tmp); err != nil {
			return nil, false, err
		}
	}
	var d, ip []byte
	src, err := s.decompileRuleset(ctx, data, tmp)
	// an AdGuard list cannot be converted back; it only has domains
	adGuard := err != nil && strings.Contains(err.Error(), "AdGuard")
	if err != nil && !adGuard {
		return nil, false, err
	}
	if !adGuard {
		if d, ip, err = compiler.SplitRuleSet(src); err != nil {
			return nil, false, fmt.Errorf("规则集内容无法解析：%w", err)
		}
	}
	empty, err := s.compileSet(ctx, []byte(`{"version":1,"rules":[]}`), tmp)
	if err != nil {
		return nil, false, err
	}
	switch {
	case ip == nil:
		return [][]byte{data, empty}, d == nil && !adGuard, nil
	case d == nil:
		return [][]byte{empty, data}, true, nil
	}
	if d, err = s.compileSet(ctx, d, tmp); err != nil {
		return nil, false, err
	}
	if ip, err = s.compileSet(ctx, ip, tmp); err != nil {
		return nil, false, err
	}
	return [][]byte{d, ip}, false, nil
}

// compileSet converts a sing-box source to .srs.
func (s *Server) compileSet(ctx context.Context, src []byte, tmp string) ([]byte, error) {
	in, out := filepath.Join(tmp, "src.json"), filepath.Join(tmp, "src.srs")
	if err := os.WriteFile(in, src, 0o600); err != nil {
		return nil, err
	}
	if err := s.setTool(ctx, "rule-set", "compile", "--output", out, in); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// setTool runs a sing-box command that fails when a set cannot be used.
func (s *Server) setTool(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, s.sbBin, append([]string{"--disable-color"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("规则集内容不能用：%s（%w）", bytes.TrimSpace(out), err)
	}
	return nil
}

// RunRuleSetFiles keeps the copies current (every set's own update interval)
// and gets the ones that are still missing.
func (s *Server) RunRuleSetFiles(ctx context.Context) {
	t := time.NewTimer(ruleListFirst)
	defer t.Stop()
	refreshed := make(chan struct{}, 1)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.sets.kick:
			s.applyRuleSets(ctx)
		case <-t.C:
			go func() { // a set that arrives is applied while others still load
				s.refreshRuleSets(ctx)
				refreshed <- struct{}{}
			}()
		case <-refreshed:
			t.Reset(setFileCheck)
		}
	}
}

// refreshRuleSets downloads the missing sets and the ones that are due, and
// waits for them.
func (s *Server) refreshRuleSets(ctx context.Context) {
	if !s.canFetchSets() {
		return
	}
	in, err := s.snapshot(ctx)
	if err != nil {
		return
	}
	in.RuleSetFile = nil // every set is a remote one again
	cfg, err := compiler.Compile(in)
	if err != nil {
		return
	}
	want := compiler.RemoteRuleSets(cfg)
	s.mu.Lock()
	for _, rs := range s.sets.startFailed { // e.g. only for a 旁路由 that is not on yet
		if !slices.ContainsFunc(want, func(w compiler.RemoteRuleSet) bool { return sameSet(w, rs) }) {
			want = append(want, rs)
		}
	}
	s.mu.Unlock()
	var running []*setFetch
	for _, rs := range want {
		retry := setFileRetry
		if f, ok := s.ruleSetFile(rs.Tag, rs.URL, rs.Format); ok {
			if fi, err := os.Stat(setInfoPath(f.Path)); err == nil && time.Since(fi.ModTime()) < setInterval(rs.UpdateInterval) {
				continue
			}
			retry = ruleListRetry
		}
		if f := s.startSetFetch(in.Settings, rs, retry, false); f != nil {
			running = append(running, f)
		}
	}
	for _, f := range running {
		select {
		case <-f.done:
		case <-ctx.Done():
			return
		}
	}
}

// setInterval parses a set's update interval ("12h", "1d").
func setInterval(v string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && n > 0 {
		return time.Duration(n) * 24 * time.Hour
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	return ruleListTTL
}

// applyRuleSets applies sets that arrived after an apply had gone on without
// them. Restarting sing-box interrupts everyone, so only where it matters:
// the last apply waits for a set, or 旁路由 DNS uses one (a remote set there
// can leak names, see configcheck). Otherwise the next apply picks them up.
func (s *Server) applyRuleSets(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	for _, rs := range s.sets.startFailed {
		if _, ok := s.ruleSetFile(rs.Tag, rs.URL, rs.Format); !ok {
			return // its own download tries again
		}
	}
	waiting := len(s.sets.startFailed) > 0
	s.sets.mu.Lock()
	ready := s.sets.dirty && (waiting || len(s.sets.fetching) == 0) // all that run at once, one restart
	if ready {
		s.sets.dirty = false
	}
	s.sets.mu.Unlock()
	if !ready {
		return
	}
	if !waiting {
		in, err := s.snapshot(ctx)
		if err != nil || !in.Gateway.Active {
			return
		}
		want, err := compiler.Compile(in)
		if err != nil {
			return
		}
		cur, err := s.rt.CurrentConfig()
		if err != nil || dnsSetUse(cur) == dnsSetUse(want) {
			return
		}
	}
	s.applyLocked(context.WithoutCancel(ctx), "规则集已下载到本机")
}

// dnsSetUse is the DNS rules of a config and the kind of every user set they
// use.
func dnsSetUse(cfg []byte) string {
	var c struct {
		DNS struct {
			Rules json.RawMessage `json:"rules"`
		} `json:"dns"`
		Route struct {
			RuleSet []struct {
				Type string `json:"type"`
				Tag  string `json:"tag"`
			} `json:"rule_set"`
		} `json:"route"`
	}
	_ = json.Unmarshal(cfg, &c)
	out := string(c.DNS.Rules)
	for _, rs := range c.Route.RuleSet {
		if isUserSet(rs.Tag) && strings.Contains(string(c.DNS.Rules), `"`+rs.Tag+`"`) {
			out += "\n" + rs.Type + " " + rs.Tag
		}
	}
	return out
}

// startedWithout returns the error of an apply whose config needs a set the
// same apply already failed to start without: the retries without 旁路由
// would only wait for that download again.
func (s *Server) startedWithout(st model.Settings, remote []compiler.RemoteRuleSet) string {
	for _, rs := range remote {
		if slices.ContainsFunc(s.sets.startFailed, func(f compiler.RemoteRuleSet) bool { return sameSet(f, rs) }) {
			return s.setMissingText(st, rs, false)
		}
	}
	return ""
}

// setStartError puts in front of a sing-box start error which rule sets it
// could not download, and remembers them.
func (s *Server) setStartError(st model.Settings, remote []compiler.RemoteRuleSet, out string) string {
	var lines []string
	for _, rs := range remote {
		// the tag itself, not a part of a longer one or of a URL
		if regexp.MustCompile(`(^|[ ,])` + regexp.QuoteMeta(rs.Tag) + `([ ,:]|$)`).MatchString(out) {
			s.sets.startFailed = append(s.sets.startFailed, rs)
			lines = append(lines, s.setMissingText(st, rs, false))
		}
	}
	return strings.Join(append(lines, out), "\n")
}

// setHeldText is in the error of every held apply.
const setHeldText = "改动已保存，但暂时没有生效；网络没有中断，继续按原来的配置运行"

// markHeld sets Held of a version that was not applied for a missing rule set.
func markHeld(v *model.ConfigVersion) {
	v.Held = v.Status == "start_failed" && strings.Contains(v.Error, setHeldText)
}

// setMissingText says which set is missing, why, and what to do. running: the
// previous config goes on.
func (s *Server) setMissingText(st model.Settings, rs compiler.RemoteRuleSet, running bool) string {
	why := "下载还没有完成"
	s.sets.mu.Lock()
	if f, ok := s.sets.failed[setFailKey(st, rs)]; ok {
		err := f.err
		if ue := (*url.Error)(nil); errors.As(err, &ue) { // the address is in the text already
			err = ue.Err
		}
		why = "下载失败：" + truncRunes(err.Error(), 200)
	}
	s.sets.mu.Unlock()
	now := "新配置暂时不能启动"
	if running {
		now = setHeldText
	}
	return fmt.Sprintf("规则集「%s」还没有下载到本机（%s，%s）。%s。后台会自动重试，下载好后自动生效。"+
		"一直不行，请检查这个地址能不能打开，GitHub 的地址可以开启「下载加速」，或者把「规则集下载出口」换成能连上的节点；也可以先从规则里去掉这个规则集",
		setLabel(rs.Tag, st), rs.URL, why, now)
}
