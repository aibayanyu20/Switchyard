package api

// v0.31 家到服务器的延迟: while the 服务器 page holds the status lease
// (serverstatus.go), the panel measures the TCP connect time from home to
// every enabled server, one round every 30 s, and keeps the last 30 rounds
// in memory (no DB). The panel's own traffic is excluded from the gateway
// TUN, so a plain net.Dialer goes direct from home, never through a proxy.
//
// What is dialled, first match wins (pingTarget):
//  1. relay:   the relay port of a deployed relay;
//  2. inbound: the first TCP exit port of a deployed server;
//  3. ssh:     the SSH port, only when SSH does not go through another
//     server, one attempt per round, sending an SSH identification line so
//     sshd does not log the scanner signature (fail2ban / sshguard /
//     CrowdSec would ban the gateway after ~2 900 bare connects a day);
//  4. none:    nothing that can be dialled from home.
//
// Connection refused counts as answered: the network path works.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

const (
	pingEvery          = 30 * time.Second       // one round per server
	pingKeep           = 30                     // rounds kept and returned (15 min)
	pingAttempts       = 3                      // per round (ssh: 1)
	pingGap            = 300 * time.Millisecond // between attempts of one round
	pingTimeout        = 2 * time.Second        // per attempt (counts as lost)
	pingParallel       = 8                      // servers dialled at once
	pingTick           = 2 * time.Second        // how often the loop checks the lease
	pingResolveTimeout = 3 * time.Second        // name resolution, once per round per server

	// pingSSHIdent is written by ssh-kind probes: a client that sends a
	// valid identification string is logged by sshd as a plain preauth
	// close, not as 「Did not receive identification string」.
	pingSSHIdent = "SSH-2.0-SwitchyardPing\r\n"
)

// Kinds of ping targets (CONTRACT C1).
const (
	pingKindRelay   = "relay"
	pingKindInbound = "inbound"
	pingKindSSH     = "ssh"
	pingKindNone    = "none"
)

// Round error texts (Chinese, shown under the strip).
const (
	pingErrTimeout     = "连接超时"
	pingErrReset       = "连接被重置"
	pingErrUnreachable = "网络不可达"
	pingErrResolve     = "域名解析失败"
	pingErrRefused     = "端口没有程序在监听（网络是通的）"
	pingErrOther       = "连接失败"
	pingReasonNone     = "这台服务器没有能从家里直接测的 TCP 端口（只有 UDP 协议，SSH 也要经另一台服务器登录）"
	// pingReasonUndeployed: kind none for a server not deployed yet whose
	// SSH goes through another server (no ports to dial yet).
	pingReasonUndeployed = "还没部署，SSH 也要经另一台服务器登录，暂时测不了"
	// pingReasonPrivate: kind none for a server reached through another
	// server whose address is private: from home it means another machine.
	pingReasonPrivate = "这台服务器的地址是内网地址，只有经另一台服务器才能到，从家里测不了"
)

// pingMon is the monitor state. ent and last are owned by mu.
type pingMon struct {
	every, gap, timeout, tick time.Duration
	keep, attempts, parallel  int
	now                       func() time.Time
	// probe dials addr (ip:port) once within timeout and returns the
	// connect time; kind "ssh" also writes pingSSHIdent. A refused
	// connection returns the time to the refusal and the error. Tests
	// replace it.
	probe func(ctx context.Context, addr, kind string, timeout time.Duration) (time.Duration, error)
	// resolve returns one IP of host (not called for IP literals).
	resolve func(ctx context.Context, host string) (string, error)

	mu   sync.Mutex
	ent  map[int64]*pingEntry
	last time.Time // start of the last round
}

type pingEntry struct {
	key    string // kind|host|port: a new target drops the old rounds
	rounds []pingRound
}

type pingRound struct {
	at         time.Time
	ms         int // median of answered attempts, -1 = none answered
	sent, lost int
	err        string
}

func newPingMon() *pingMon {
	return &pingMon{
		every: pingEvery, gap: pingGap, timeout: pingTimeout, tick: pingTick,
		keep: pingKeep, attempts: pingAttempts, parallel: pingParallel,
		now: time.Now, probe: pingDial, resolve: pingResolve,
		ent: map[int64]*pingEntry{},
	}
}

// pingEligible: a server that gets a ping entry.
func pingEligible(r model.Relay) bool {
	return r.Enabled && r.DialAddress() != ""
}

// pingTarget is what is dialled for r (rules in the file comment). reason
// is set for kind none.
func pingTarget(r model.Relay) (kind, host string, port int, reason string) {
	addr := trimBrackets(r.DialAddress())
	if r.SSHViaID != nil && pingPrivateAddr(addr) {
		// Reached through another server and the address is private: from
		// the home LAN it is some other machine (or nothing), so a refusal
		// would read as healthy and a timeout as 100% loss. Never dial it.
		return pingKindNone, "", 0, pingReasonPrivate
	}
	if r.DeployedAt != nil {
		if r.HasRelayRole() && r.ListenPort > 0 {
			return pingKindRelay, addr, r.PublicPort(r.ListenPort), ""
		}
		for _, sp := range r.Inbounds {
			if sp.Port > 0 && relay.L4Of(sp).TCP {
				return pingKindInbound, addr, r.PublicPort(sp.Port), ""
			}
		}
	}
	if r.SSHViaID == nil && r.Host != "" {
		p := r.SSHPort
		if p <= 0 {
			p = 22
		}
		return pingKindSSH, trimBrackets(r.Host), p, ""
	}
	if r.DeployedAt == nil {
		return pingKindNone, "", 0, pingReasonUndeployed
	}
	return pingKindNone, "", 0, pingReasonNone
}

// pingCGNAT is 100.64.0.0/10 (carrier-grade NAT, also Tailscale).
var pingCGNAT = netip.MustParsePrefix("100.64.0.0/10")

// pingPrivateAddr: h is an IP literal in a private, CGNAT, link-local,
// loopback or unspecified range. Host names are not resolved here.
func pingPrivateAddr(h string) bool {
	ip, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsUnspecified() || pingCGNAT.Contains(ip)
}

func trimBrackets(h string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(h), "["), "]")
}

func pingKey(kind, host string, port int) string {
	return fmt.Sprintf("%s|%s|%d", kind, host, port)
}

// roundMedian is the median of ds in ms (even count: mean of the middle
// two), rounded, at least 1; -1 when ds is empty.
func roundMedian(ds []time.Duration) int {
	if len(ds) == 0 {
		return -1
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	var m float64
	if n := len(s); n%2 == 1 {
		m = float64(s[n/2])
	} else {
		m = (float64(s[n/2-1]) + float64(s[n/2])) / 2
	}
	return max(1, int(math.Round(m/float64(time.Millisecond))))
}

// pingRefused: the server answered with a RST (nothing listens).
func pingRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

// pingErrText is the Chinese text of a lost attempt.
func pingErrText(err error) string {
	var ne net.Error
	var de *net.DNSError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return pingErrTimeout
	case errors.Is(err, syscall.ECONNRESET):
		return pingErrReset
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.EADDRNOTAVAIL):
		return pingErrUnreachable
	case errors.As(err, &de):
		return pingErrResolve
	}
	return pingErrOther
}

// pingDial is the real probe: one TCP connect, direct (host traffic never
// enters the TUN). An ssh probe sends the identification line and reads
// the server's one (briefly) so the close is an orderly FIN.
func pingDial(ctx context.Context, addr, kind string, timeout time.Duration) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", addr)
	rtt := time.Since(start)
	if err != nil {
		return rtt, err
	}
	defer c.Close()
	if kind == pingKindSSH {
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(c, pingSSHIdent); err == nil {
			buf := make([]byte, 256)
			for {
				n, err := c.Read(buf)
				if err != nil || slices.Contains(buf[:n], '\n') {
					break
				}
			}
		}
	}
	return rtt, nil
}

// pingResolve returns the first IPv4 address of host, else the first IPv6.
func pingResolve(ctx context.Context, host string) (string, error) {
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return "", err
	}
	for _, a := range ips {
		if a.IP.To4() != nil {
			return a.IP.String(), nil
		}
	}
	if len(ips) > 0 {
		return ips[0].IP.String(), nil
	}
	return "", errors.New("no address")
}

// RunServerPing measures home → server latency while the 服务器 page holds
// the status lease (s.stat.active()), one round every pingEvery. Rounds
// never overlap; data is kept when the lease ends.
func (s *Server) RunServerPing(ctx context.Context) {
	m := s.ping
	t := time.NewTicker(m.tick)
	defer t.Stop()
	for {
		if s.stat.active() && m.due() {
			s.pingRound(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// due: no round yet, or the last one started at least every ago.
func (m *pingMon) due() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last.IsZero() || m.now().Sub(m.last) >= m.every
}

type pingJob struct {
	id              int64
	kind, host, key string
	port            int
}

// pingRound dials every eligible server once (attempts of one server in a
// row, at most parallel servers at once) and records the results. A
// cancelled ctx records nothing for the servers not done.
func (s *Server) pingRound(ctx context.Context) {
	m := s.ping
	at := m.now()
	m.mu.Lock()
	m.last = at
	m.mu.Unlock()
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	want := map[int64]bool{}
	var jobs []pingJob
	for _, r := range rls {
		if !pingEligible(r) {
			continue
		}
		want[r.ID] = true
		kind, host, port, _ := pingTarget(r)
		if kind == pingKindNone {
			continue
		}
		jobs = append(jobs, pingJob{id: r.ID, kind: kind, host: host, port: port, key: pingKey(kind, host, port)})
	}
	m.mu.Lock()
	for id := range m.ent {
		if !want[id] {
			delete(m.ent, id)
		}
	}
	m.mu.Unlock()
	sem := make(chan struct{}, max(1, m.parallel))
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, j := range jobs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rd := m.measure(ctx, j.kind, j.host, j.port, at)
			if ctx.Err() == nil {
				m.add(j.id, j.key, rd)
			}
		}()
	}
}

// measure is one round for one target.
func (m *pingMon) measure(ctx context.Context, kind, host string, port int, at time.Time) pingRound {
	n := m.attempts
	if kind == pingKindSSH {
		n = 1
	}
	rd := pingRound{at: at, ms: -1, sent: n}
	ip := host
	if net.ParseIP(host) == nil {
		rctx, cancel := context.WithTimeout(ctx, pingResolveTimeout)
		var err error
		ip, err = m.resolve(rctx, host)
		cancel()
		if err != nil || ip == "" {
			rd.lost, rd.err = n, pingErrResolve
			return rd
		}
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	var answered []time.Duration
	refused := false
	for i := range n {
		if i > 0 && !sleepCtx(ctx, m.gap) {
			return rd
		}
		d, err := m.probe(ctx, addr, kind, m.timeout)
		switch {
		case err == nil:
			answered = append(answered, d)
		case pingRefused(err):
			answered = append(answered, d)
			refused = true
		default:
			rd.lost++
			rd.err = pingErrText(err)
		}
	}
	rd.ms = roundMedian(answered)
	if rd.err == "" && refused {
		rd.err = pingErrRefused
	}
	return rd
}

// add appends rd to id's rounds (a new target starts over), keeping keep.
func (m *pingMon) add(id int64, key string, rd pingRound) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil || e.key != key {
		e = &pingEntry{key: key}
		m.ent[id] = e
	}
	e.rounds = append(e.rounds, rd)
	if n := len(e.rounds) - m.keep; n > 0 {
		e.rounds = slices.Delete(e.rounds, 0, n)
	}
}

// serverPingView is one server in the `ping` map of GET /api/servers/status.
type serverPingView struct {
	Kind   string          `json:"kind"`
	Port   int             `json:"port,omitempty"`
	Every  int             `json:"every"` // seconds between rounds
	MS     *int            `json:"ms"`    // last round, null = no answer / no round
	Loss   *float64        `json:"loss"`  // percent over rounds, null = no rounds
	Rounds []pingRoundView `json:"rounds"`
	Error  string          `json:"error,omitempty"`
}

type pingRoundView struct {
	At    time.Time `json:"at"`
	MS    *int      `json:"ms"`
	Sent  int       `json:"sent"`
	Lost  int       `json:"lost"`
	Error string    `json:"error,omitempty"`
}

// view is r's ping entry: its current target and the recent rounds of it
// (rounds of an earlier target or older than keep × every are left out).
func (m *pingMon) view(r model.Relay) serverPingView {
	kind, host, port, reason := pingTarget(r)
	v := serverPingView{Kind: kind, Port: port, Every: int(m.every / time.Second), Rounds: []pingRoundView{}, Error: reason}
	if kind == pingKindNone {
		v.Port = 0
		return v
	}
	since := m.now().Add(-time.Duration(m.keep) * m.every)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[r.ID]
	if e == nil || e.key != pingKey(kind, host, port) {
		return v
	}
	sent, lost := 0, 0
	for _, rd := range e.rounds {
		if rd.at.Before(since) {
			continue
		}
		rv := pingRoundView{At: rd.at.UTC(), Sent: rd.sent, Lost: rd.lost, Error: rd.err}
		if rd.ms >= 0 {
			ms := rd.ms
			rv.MS = &ms
		}
		v.Rounds = append(v.Rounds, rv)
		sent += rd.sent
		lost += rd.lost
	}
	if n := len(v.Rounds); n > 0 {
		last := v.Rounds[n-1]
		v.MS, v.Error = last.MS, last.Error
		loss := 0.0
		if sent > 0 {
			loss = math.Round(float64(lost)/float64(sent)*1000) / 10
		}
		v.Loss = &loss
	}
	return v
}
