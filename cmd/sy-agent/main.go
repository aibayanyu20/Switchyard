// Command sy-agent is the usage collector and status reporter deployed on
// a self-hosted server (docs/plan-servers-subscriptions.md §6.2, v0.33).
//
//	sy-agent run    [-api 127.0.0.1:19095 -secret-file F -dir D] [-report /etc/switchyard-relay/report.json]
//	sy-agent export -dir D -since <unix hour>
//	sy-agent version
//
// With -report, "run" pushes the server's status to the panel every few
// seconds and dials the TCP targets the panel asks for (report.go). Usage
// collection runs only when -api is given.
//
// "run" polls the loopback Clash API every few seconds, attributes each
// connection to its user through the matched route rule
// ("auth_user=s12 => route(direct)"), accumulates byte deltas into hourly
// buckets and writes them to D/<unix hour>.json. It listens on nothing.
// Per-connection counters are kept in D/state.json so an agent restart
// does not re-add the bytes live connections already moved. Bytes of
// connections that closed between polls are NOT estimated by default
// (estimateClosed): splitting them by guesswork could charge one
// subscriber's quota with another's (or unattributed relay) traffic, so
// usage stays a slight undercount, as the UI says.
// "export" prints the buckets of hours >= since as JSON lines; the control
// plane pulls them over SSH and upserts them, so pulls are idempotent.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	pollEvery  = 2 * time.Second
	flushEvery = 30 * time.Second
	keepFor    = 35 * 24 * time.Hour
	maxBody    = 32 << 20
	maxIPs     = 256 // distinct source IPs tracked per user per hour
	stateFile  = "state.json"
)

// UserUsage is one user's usage in one hour.
type UserUsage struct {
	Up    int64    `json:"up"`
	Down  int64    `json:"down"`
	Conns int64    `json:"conns"`
	IPs   []string `json:"ips,omitempty"` // truncated sha256 of source IPs (count only)
}

// Bucket is one hour.
type Bucket struct {
	Hour  int64                 `json:"hour"` // unix seconds, multiple of 3600
	Users map[string]*UserUsage `json:"users"`
	RX    int64                 `json:"rx"` // interface bytes received in the hour
	TX    int64                 `json:"tx"`
}

// ExportLine is what "export" prints (IPs replaced by their count).
type ExportLine struct {
	Hour  int64                 `json:"hour"`
	Users map[string]ExportUser `json:"users"`
	RX    int64                 `json:"rx"`
	TX    int64                 `json:"tx"`
}

// ExportUser is one user's exported usage.
type ExportUser struct {
	Up    int64 `json:"up"`
	Down  int64 `json:"down"`
	Conns int64 `json:"conns"`
	IPs   int   `json:"ips"`
}

var reAuthUser = regexp.MustCompile(`(?:^|\s)auth_user=([a-z0-9][a-z0-9_-]{0,63})(?:\s|$)`)

type conn struct {
	ID       string `json:"id"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Rule     string `json:"rule"`
	Metadata struct {
		SourceIP string `json:"sourceIP"`
	} `json:"metadata"`
}

// snapshot is the body of GET /connections. The totals are cumulative since
// sing-box started and include connections that have already closed.
type snapshot struct {
	UploadTotal   int64  `json:"uploadTotal"`
	DownloadTotal int64  `json:"downloadTotal"`
	Connections   []conn `json:"connections"`
}

// seen tracks one connection; user is "" for connections without auth_user
// (they still count as attributed traffic when reconciling totals).
type seen struct {
	user     string
	up, down int64
	// bytes moved in the poll this connection was last seen in (a proxy for
	// its tail when it closes)
	lastUp, lastDown int64
	gen              int
}

// persisted per-connection counters (D/state.json).
type stateConn struct {
	User string `json:"user"`
	Up   int64  `json:"up"`
	Down int64  `json:"down"`
}

type agentState struct {
	Saved int64                 `json:"saved"`
	Conns map[string]*stateConn `json:"conns"`
}

// Collector accumulates usage; safe for concurrent use.
type Collector struct {
	// estimateClosed splits the uploadTotal/downloadTotal growth that no
	// live connection explains among users (see reconcileLocked). Off in
	// production: it can overcharge a quota with unattributed traffic.
	estimateClosed bool

	mu   sync.Mutex
	dir  string
	now  func() time.Time
	cur  *Bucket
	seen map[string]*seen
	gen  int
	// primed is false until the first snapshot has been taken as a baseline
	// (only when there are buckets but no state file: the bytes of
	// connections that were already live may have been counted).
	primed bool
	// totals of the previous snapshot; haveTotals is false until a snapshot
	// with totals has been seen since start (or after a sing-box restart).
	lastUpTotal, lastDownTotal int64
	haveTotals                 bool
	// negative remainders (timing skew between totals and per-connection
	// counters) carried into the next poll so they net out.
	carryUp, carryDown int64
	lastRX             int64
	lastTX             int64
	haveNet            bool
	readNet            func() (int64, int64, bool)
}

func newCollector(dir string, now func() time.Time) *Collector {
	c := &Collector{dir: dir, now: now, seen: map[string]*seen{}, readNet: netTotals}
	if st, err := readState(filepath.Join(dir, stateFile)); err == nil {
		for id, x := range st.Conns {
			if x != nil {
				c.seen[id] = &seen{user: x.User, up: x.Up, down: x.Down}
			}
		}
		c.primed = true
	} else {
		// no state: count from zero on a fresh install, but take the first
		// snapshot as a baseline when buckets already exist (upgrade from an
		// agent without state, or a crash before the first flush)
		c.primed = !hasBuckets(dir)
	}
	return c
}

func hasBuckets(dir string) bool {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if _, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".json"), 10, 64); err == nil && strings.HasSuffix(e.Name(), ".json") {
			return true
		}
	}
	return false
}

func readState(p string) (*agentState, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var st agentState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (c *Collector) writeStateLocked() error {
	st := agentState{Saved: c.now().Unix(), Conns: make(map[string]*stateConn, len(c.seen))}
	for id, s := range c.seen {
		st.Conns[id] = &stateConn{User: s.user, Up: s.up, Down: s.down}
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p := filepath.Join(c.dir, stateFile)
	if err := os.WriteFile(p+".tmp", data, 0o640); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func hourOf(t time.Time) int64 { return t.Unix() / 3600 * 3600 }

func (c *Collector) bucketLocked() *Bucket {
	h := hourOf(c.now())
	if c.cur != nil && c.cur.Hour == h {
		return c.cur
	}
	if c.cur != nil {
		// state first, as in Flush: a crash between the two loses bytes
		// instead of re-adding them after a restart
		if err := c.writeStateLocked(); err == nil {
			_ = c.writeLocked(c.cur)
		}
	}
	b, err := readBucket(filepath.Join(c.dir, strconv.FormatInt(h, 10)+".json"))
	if err != nil {
		b = &Bucket{Hour: h, Users: map[string]*UserUsage{}}
	}
	c.cur = b
	return b
}

func ipHash(ip string) string {
	s := sha256.Sum256([]byte("sy-agent:" + ip))
	return hex.EncodeToString(s[:6])
}

// Observe folds one connection list (without totals) into the current hour.
func (c *Collector) Observe(conns []conn) { c.ObserveSnapshot(snapshot{Connections: conns}) }

// ObserveSnapshot folds one /connections snapshot into the current hour.
func (c *Collector) ObserveSnapshot(snap snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.bucketLocked()
	c.gen++
	baseline := !c.primed
	c.primed = true
	// bytes attributed by per-connection deltas this poll, and the weights
	// used to share out what the totals say was moved by closed connections
	var attrUp, attrDown int64
	wUp, wDown := map[string]int64{}, map[string]int64{}
	for _, x := range snap.Connections {
		user := ""
		if m := reAuthUser.FindStringSubmatch(x.Rule); m != nil {
			user = m[1]
		}
		s, ok := c.seen[x.ID]
		if !ok || s.user != user {
			s = &seen{user: user}
			if baseline {
				s.up, s.down = x.Upload, x.Download
			}
			c.seen[x.ID] = s
			if user != "" && !baseline {
				c.userLocked(b, user).Conns++
			}
		}
		var du, dd int64
		if x.Upload > s.up {
			du = x.Upload - s.up
		}
		if x.Download > s.down {
			dd = x.Download - s.down
		}
		s.up, s.down, s.gen = x.Upload, x.Download, c.gen
		s.lastUp, s.lastDown = du, dd
		attrUp += du
		attrDown += dd
		wUp[user] += du
		wDown[user] += dd
		if user == "" {
			continue
		}
		u := c.userLocked(b, user)
		u.Up += du
		u.Down += dd
		if x.Metadata.SourceIP != "" && len(u.IPs) < maxIPs {
			h := ipHash(x.Metadata.SourceIP)
			found := false
			for _, v := range u.IPs {
				if v == h {
					found = true
					break
				}
			}
			if !found {
				u.IPs = append(u.IPs, h)
			}
		}
	}
	// connections gone since the previous poll: their last bytes are in the
	// totals only; weight their owners by what they moved in their last poll
	for id, s := range c.seen {
		if s.gen != c.gen {
			wUp[s.user] += s.lastUp
			wDown[s.user] += s.lastDown
			delete(c.seen, id)
		}
	}
	if !baseline && c.estimateClosed {
		c.reconcileLocked(b, snap, attrUp, attrDown, wUp, wDown)
	} else if snap.UploadTotal > 0 || snap.DownloadTotal > 0 {
		c.lastUpTotal, c.lastDownTotal, c.haveTotals = snap.UploadTotal, snap.DownloadTotal, true
	}
	if rx, tx, ok := c.readNet(); ok {
		if c.haveNet && rx >= c.lastRX && tx >= c.lastTX {
			b.RX += rx - c.lastRX
			b.TX += tx - c.lastTX
		}
		c.lastRX, c.lastTX, c.haveNet = rx, tx, true
	}
}

func (c *Collector) userLocked(b *Bucket, user string) *UserUsage {
	u := b.Users[user]
	if u == nil {
		u = &UserUsage{}
		b.Users[user] = u
	}
	return u
}

// reconcileLocked adds the bytes the snapshot totals grew by beyond what the
// per-connection deltas explain: connections that closed after their last
// poll, or opened and closed between two polls. Those bytes have no owner in
// the snapshot, so they are shared out by this poll's weights (live traffic
// plus the last-poll bytes of connections that just closed); traffic without
// auth_user takes its share too, which is then dropped. With no weight at all
// the hour's per-user totals are used instead.
func (c *Collector) reconcileLocked(b *Bucket, snap snapshot, attrUp, attrDown int64, wUp, wDown map[string]int64) {
	if snap.UploadTotal == 0 && snap.DownloadTotal == 0 {
		return // no totals in this snapshot
	}
	if !c.haveTotals || snap.UploadTotal < c.lastUpTotal || snap.DownloadTotal < c.lastDownTotal {
		// first totals since start (bytes during agent downtime are unknown)
		// or sing-box restarted: baseline only
		c.lastUpTotal, c.lastDownTotal, c.haveTotals = snap.UploadTotal, snap.DownloadTotal, true
		c.carryUp, c.carryDown = 0, 0
		return
	}
	remUp := snap.UploadTotal - c.lastUpTotal - attrUp + c.carryUp
	remDown := snap.DownloadTotal - c.lastDownTotal - attrDown + c.carryDown
	c.lastUpTotal, c.lastDownTotal = snap.UploadTotal, snap.DownloadTotal
	c.carryUp, c.carryDown = min(remUp, 0), min(remDown, 0)
	if remUp > 0 {
		for user, n := range share(remUp, c.weights(b, wUp)) {
			c.userLocked(b, user).Up += n
		}
	}
	if remDown > 0 {
		for user, n := range share(remDown, c.weights(b, wDown)) {
			c.userLocked(b, user).Down += n
		}
	}
}

func (c *Collector) weights(b *Bucket, w map[string]int64) map[string]int64 {
	for _, n := range w {
		if n > 0 {
			return w
		}
	}
	h := map[string]int64{}
	for user, u := range b.Users {
		h[user] = u.Up + u.Down
	}
	return h
}

// share splits n proportionally to w (exactly, largest weight takes the
// rounding remainder) and returns the non-empty user shares; the "" share
// (traffic without auth_user) is left out.
func share(n int64, w map[string]int64) map[string]int64 {
	var sum int64
	keys := make([]string, 0, len(w))
	for k, v := range w {
		if v > 0 {
			sum += v
			keys = append(keys, k)
		}
	}
	out := map[string]int64{}
	if sum == 0 {
		return out
	}
	sort.Slice(keys, func(i, j int) bool {
		if w[keys[i]] != w[keys[j]] {
			return w[keys[i]] > w[keys[j]]
		}
		return keys[i] < keys[j]
	})
	given := int64(0)
	for _, k := range keys[1:] {
		// n*w/sum without overflow for large byte counts
		v := int64(float64(n) * (float64(w[k]) / float64(sum)))
		out[k] = v
		given += v
	}
	out[keys[0]] = n - given
	delete(out, "")
	for k, v := range out {
		if v <= 0 {
			delete(out, k)
		}
	}
	return out
}

// Flush writes the current bucket and prunes old files.
func (c *Collector) Flush() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return nil
	}
	// state before bucket: a crash in between loses a flush interval of
	// bytes instead of counting it twice
	if err := c.writeStateLocked(); err != nil {
		return err
	}
	if err := c.writeLocked(c.cur); err != nil {
		return err
	}
	prune(c.dir, c.now().Add(-keepFor))
	return nil
}

func (c *Collector) writeLocked(b *Bucket) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	p := filepath.Join(c.dir, strconv.FormatInt(b.Hour, 10)+".json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func readBucket(p string) (*Bucket, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var b Bucket
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	if b.Users == nil {
		b.Users = map[string]*UserUsage{}
	}
	return &b, nil
}

func prune(dir string, before time.Time) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		h, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".json"), 10, 64)
		if err == nil && h < before.Unix() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// netTotals sums rx/tx bytes of every non-loopback, non-virtual interface.
func netTotals() (int64, int64, bool) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	var rx, tx int64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "lo" || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "veth") ||
			strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "tun") || strings.HasPrefix(name, "sy-") {
			continue
		}
		fs := strings.Fields(rest)
		if len(fs) < 9 {
			continue
		}
		r, _ := strconv.ParseInt(fs[0], 10, 64)
		t, _ := strconv.ParseInt(fs[8], 10, 64)
		rx += r
		tx += t
	}
	return rx, tx, true
}

func poll(ctx context.Context, cl *http.Client, api, secret string) (snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+api+"/connections", nil)
	if err != nil {
		return snapshot{}, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return snapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return snapshot{}, fmt.Errorf("clash api: %s", resp.Status)
	}
	var body snapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return snapshot{}, err
	}
	return body, nil
}

// version is the agent version, sent with every report ("sy-agent
// version" prints it). Bump it with the report protocol; a build may set it
// with -ldflags "-X main.version=…".
var version = "2"

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	api := fs.String("api", "127.0.0.1:19095", "sing-box Clash API address (loopback); usage is collected only when given")
	secretFile := fs.String("secret-file", "/etc/switchyard-relay/agent.secret", "Clash API secret file")
	dir := fs.String("dir", "/var/lib/switchyard-relay/usage", "data directory")
	report := fs.String("report", "", "status report config (JSON: url, token); \"\" = no reporting")
	proc := fs.String("proc", "/proc", "proc directory (tests)")
	_ = fs.Parse(args)
	usage := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "api" {
			usage = true
		}
	})
	if !usage && *report == "" {
		return fmt.Errorf("nothing to do: give -api (usage) and/or -report (status)")
	}
	var rep *reporter
	if *report != "" {
		cfg, err := readReportConfig(*report)
		switch {
		case err == nil:
			rep = newReporter(cfg, *proc)
		case usage:
			// usage collection does not depend on it (a takeover rolled
			// back may have restored /etc/switchyard-relay without it)
			fmt.Fprintln(os.Stderr, "report: no status reporting:", err)
		default:
			return err
		}
	}
	var c *Collector
	var secret string
	if usage {
		sb, err := os.ReadFile(*secretFile)
		if err != nil {
			return err
		}
		secret = strings.TrimSpace(string(sb))
		if err := os.MkdirAll(*dir, 0o750); err != nil {
			return err
		}
		c = newCollector(*dir, time.Now)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup
	if rep != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep.run(ctx)
		}()
	}
	var err error
	if c != nil {
		err = collect(ctx, c, *api, secret)
	}
	wg.Wait()
	return err
}

// collect is the usage loop: poll the Clash API, flush the hour buckets.
func collect(ctx context.Context, c *Collector, api, secret string) error {
	cl := &http.Client{Timeout: 4 * time.Second}
	pt := time.NewTicker(pollEvery)
	ft := time.NewTicker(flushEvery)
	defer pt.Stop()
	defer ft.Stop()
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return c.Flush()
		case <-pt.C:
			snap, err := poll(ctx, cl, api, secret)
			if err != nil {
				fails++
				if fails == 1 || fails%60 == 0 {
					fmt.Fprintln(os.Stderr, "poll:", err)
				}
				continue
			}
			fails = 0
			c.ObserveSnapshot(snap)
		case <-ft.C:
			if err := c.Flush(); err != nil {
				fmt.Fprintln(os.Stderr, "flush:", err)
			}
		}
	}
}

func export(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	dir := fs.String("dir", "/var/lib/switchyard-relay/usage", "data directory")
	since := fs.Int64("since", 0, "first hour (unix seconds)")
	_ = fs.Parse(args)
	ents, err := os.ReadDir(*dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var hours []int64
	for _, e := range ents {
		h, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".json"), 10, 64)
		if err == nil && strings.HasSuffix(e.Name(), ".json") && h >= *since {
			hours = append(hours, h)
		}
	}
	sort.Slice(hours, func(i, j int) bool { return hours[i] < hours[j] })
	enc := json.NewEncoder(w)
	for _, h := range hours {
		b, err := readBucket(filepath.Join(*dir, strconv.FormatInt(h, 10)+".json"))
		if err != nil {
			continue
		}
		l := ExportLine{Hour: b.Hour, Users: map[string]ExportUser{}, RX: b.RX, TX: b.TX}
		for n, u := range b.Users {
			l.Users[n] = ExportUser{Up: u.Up, Down: u.Down, Conns: u.Conns, IPs: len(u.IPs)}
		}
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sy-agent run|export|version [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = run(os.Args[2:])
	case "export":
		err = export(os.Args[2:], os.Stdout)
	case "version":
		fmt.Println("sy-agent " + version)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sy-agent:", err)
		os.Exit(1)
	}
}
