// Command sy-agent is the usage collector deployed next to sing-box on a
// self-hosted server (docs/plan-servers-subscriptions.md §6.2).
//
//	sy-agent run    -api 127.0.0.1:19095 -secret-file F -dir D
//	sy-agent export -dir D -since <unix hour>
//
// "run" polls the loopback Clash API every few seconds, attributes each
// connection to its user through the matched route rule
// ("auth_user=s12 => route(direct)"), accumulates byte deltas into hourly
// buckets and writes them to D/<unix hour>.json. It listens on nothing.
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
	pollEvery  = 5 * time.Second
	flushEvery = 30 * time.Second
	keepFor    = 35 * 24 * time.Hour
	maxBody    = 32 << 20
	maxIPs     = 256 // distinct source IPs tracked per user per hour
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

type seen struct {
	user     string
	up, down int64
	gen      int
}

// Collector accumulates usage; safe for concurrent use.
type Collector struct {
	mu      sync.Mutex
	dir     string
	now     func() time.Time
	cur     *Bucket
	seen    map[string]*seen
	gen     int
	lastRX  int64
	lastTX  int64
	haveNet bool
	readNet func() (int64, int64, bool)
}

func newCollector(dir string, now func() time.Time) *Collector {
	return &Collector{dir: dir, now: now, seen: map[string]*seen{}, readNet: netTotals}
}

func hourOf(t time.Time) int64 { return t.Unix() / 3600 * 3600 }

func (c *Collector) bucketLocked() *Bucket {
	h := hourOf(c.now())
	if c.cur != nil && c.cur.Hour == h {
		return c.cur
	}
	if c.cur != nil {
		_ = c.writeLocked(c.cur)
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

// Observe folds one connection snapshot into the current hour.
func (c *Collector) Observe(conns []conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.bucketLocked()
	c.gen++
	for _, x := range conns {
		m := reAuthUser.FindStringSubmatch(x.Rule)
		if m == nil {
			continue
		}
		user := m[1]
		u := b.Users[user]
		if u == nil {
			u = &UserUsage{}
			b.Users[user] = u
		}
		s, ok := c.seen[x.ID]
		if !ok {
			s = &seen{user: user}
			c.seen[x.ID] = s
			u.Conns++
		}
		if d := x.Upload - s.up; d > 0 {
			u.Up += d
		}
		if d := x.Download - s.down; d > 0 {
			u.Down += d
		}
		s.up, s.down, s.gen = x.Upload, x.Download, c.gen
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
	for id, s := range c.seen {
		if s.gen != c.gen {
			delete(c.seen, id)
		}
	}
	if rx, tx, ok := c.readNet(); ok {
		if c.haveNet && rx >= c.lastRX && tx >= c.lastTX {
			b.RX += rx - c.lastRX
			b.TX += tx - c.lastTX
		}
		c.lastRX, c.lastTX, c.haveNet = rx, tx, true
	}
}

// Flush writes the current bucket and prunes old files.
func (c *Collector) Flush() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return nil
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

func poll(ctx context.Context, cl *http.Client, api, secret string) ([]conn, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+api+"/connections", nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("clash api: %s", resp.Status)
	}
	var body struct {
		Connections []conn `json:"connections"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return nil, err
	}
	return body.Connections, nil
}

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	api := fs.String("api", "127.0.0.1:19095", "sing-box Clash API address (loopback)")
	secretFile := fs.String("secret-file", "/etc/switchyard-relay/agent.secret", "Clash API secret file")
	dir := fs.String("dir", "/var/lib/switchyard-relay/usage", "data directory")
	_ = fs.Parse(args)
	sb, err := os.ReadFile(*secretFile)
	if err != nil {
		return err
	}
	secret := strings.TrimSpace(string(sb))
	if err := os.MkdirAll(*dir, 0o750); err != nil {
		return err
	}
	c := newCollector(*dir, time.Now)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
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
			conns, err := poll(ctx, cl, *api, secret)
			if err != nil {
				fails++
				if fails == 1 || fails%60 == 0 {
					fmt.Fprintln(os.Stderr, "poll:", err)
				}
				continue
			}
			fails = 0
			c.Observe(conns)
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
		fmt.Println("sy-agent 1")
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sy-agent:", err)
		os.Exit(1)
	}
}
