package api

// v0.31 家到服务器的延迟: while the 服务器 page holds the status lease
// (serverstatus.go), the panel measures the TCP connect time from home to
// every enabled server, one round every 30 s, and keeps the last 30 rounds
// in memory (no DB). The panel's own traffic is excluded from the gateway
// TUN, so a plain net.Dialer goes direct from home, never through a proxy.
//
// What is dialled, first match wins (pingTarget):
//  0. via:     (v0.31.2) an exit with a 主中转 (ViaRelayID) is measured the
//     way its traffic goes, home → relay → exit, never directly from home
//     (it is often not reachable from there at all): over the SSH
//     connection 实时状态 keeps to the relay, the relay opens a TCP
//     connection to the exit's first TCP inbound (direct-tcpip), the same
//     address and public port the relay forwards to. No new SSH login;
//     without a live session to the relay a round is skipped (sent 0).
//     Extra relays (ViaExtraIDs) are not measured. A server that is also a
//     deployed relay keeps rule 1 (its relay port is what chains through it
//     dial), and a server without exit protocols is no exit: rules 1-4;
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
	pingKindVia     = "via" // v0.31.2: through the 主中转
	pingKindNone    = "none"
)

// 经中转 (kind via) limits.
const (
	pingViaPerRelay = 2                      // channels open at once through one relay
	pingViaWait     = 8 * time.Second        // a round waits this long for a session that is connecting
	pingViaPoll     = 250 * time.Millisecond // how often it looks meanwhile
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

	// kind via (v0.31.2)
	pingErrViaProhibited = "中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测"
	pingErrViaRelay      = "中转机没有应答（家里到中转这一段不通）"
	pingErrViaNoConn     = "到中转机的 SSH 连接还没建立，这一轮没测"
	pingErrViaClosed     = "到中转机的 SSH 连接刚断开（离开了「我的服务器」或正在重连），这一轮没测"
	pingErrViaBusy       = "中转机上还有好几个之前的测试连接没结束（出口一直不回应），这一轮没测"
	pingReasonViaGone    = "主中转已经不存在了，经中转测不了"
	pingReasonViaUDP     = "这台只有 UDP 协议，经中转也没法用 TCP 测"
)

// pingReasonViaOff and the three below are the kind none texts of an exit
// whose 主中转 cannot be measured through (name = the relay's).
func pingReasonViaOff(name string) string {
	return fmt.Sprintf("主中转「%s」已停用，经它测不了", name)
}

func pingReasonViaUndeployed(name string) string {
	return fmt.Sprintf("主中转「%s」还没部署中转，部署好后经它测", name)
}

func pingReasonViaNoLogin(name string) string {
	return fmt.Sprintf("主中转「%s」没有保存 SSH 登录（或还没确认主机指纹），没法经它测", name)
}

func pingReasonViaExitUndeployed(name string) string {
	return fmt.Sprintf("还没部署，部署后经主中转「%s」测", name)
}

// pingErrViaSession: a skipped round's text when the relay's session has
// an error (msg; it may end with its own 「（…）」 hint).
func pingErrViaSession(msg string) string {
	return "这一轮没测，连不上中转机：" + msg
}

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
	// fwd is the live SSH connection to relay id (statusMon.forwarder):
	// nil when there is none; waiting = one is starting; msg = its error.
	fwd              func(id int64) (f relay.Forwarder, waiting bool, msg string)
	viaWait, viaPoll time.Duration
	viaPerRelay      int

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
	sent, lost int // sent 0 = the round was skipped (kind via: no connection to the relay, forwarding not allowed)
	err        string
	relayMs    int // kind via: median home → relay round trip, -1 = unknown
}

func newPingMon() *pingMon {
	return &pingMon{
		every: pingEvery, gap: pingGap, timeout: pingTimeout, tick: pingTick,
		keep: pingKeep, attempts: pingAttempts, parallel: pingParallel,
		now: time.Now, probe: pingDial, resolve: pingResolve,
		fwd:     func(int64) (relay.Forwarder, bool, string) { return nil, false, "" },
		viaWait: pingViaWait, viaPoll: pingViaPoll, viaPerRelay: pingViaPerRelay,
		ent: map[int64]*pingEntry{},
	}
}

// pingEligible: a server that gets a ping entry.
func pingEligible(r model.Relay) bool {
	return r.Enabled && r.DialAddress() != ""
}

// pingTgt is what is measured for one server.
type pingTgt struct {
	kind, host string
	port       int
	reason     string // kind none: why
	// viaID / viaName: the 主中转 (kind via; kind none when it is why)
	viaID   int64
	viaName string
}

// key identifies the target: a new one drops the old rounds.
func (t pingTgt) key() string {
	if t.kind == pingKindVia {
		return fmt.Sprintf("%s|%d|%s|%d", t.kind, t.viaID, t.host, t.port)
	}
	return pingKey(t.kind, t.host, t.port)
}

// pingIndex maps every server by id (pingTarget looks the 主中转 up in it).
func pingIndex(rls []model.Relay) map[int64]model.Relay {
	m := make(map[int64]model.Relay, len(rls))
	for _, r := range rls {
		m[r.ID] = r
	}
	return m
}

// pingFirstTCP is the public port of r's first TCP inbound (0 = none).
func pingFirstTCP(r model.Relay) int {
	for _, sp := range r.Inbounds {
		if sp.Port > 0 && relay.L4Of(sp).TCP {
			return r.PublicPort(sp.Port)
		}
	}
	return 0
}

// pingTarget is what is measured for r (rules in the file comment); all
// holds every server by id (pingIndex).
func pingTarget(r model.Relay, all map[int64]model.Relay) pingTgt {
	addr := trimBrackets(r.DialAddress())
	relayPort := r.DeployedAt != nil && r.HasRelayRole() && r.ListenPort > 0
	if r.ViaRelayID != nil && r.IsExit() && !relayPort {
		return pingViaTarget(r, addr, all)
	}
	if r.SSHViaID != nil && pingPrivateAddr(addr) {
		// Reached through another server and the address is private: from
		// the home LAN it is some other machine (or nothing), so a refusal
		// would read as healthy and a timeout as 100% loss. Never dial it.
		return pingTgt{kind: pingKindNone, reason: pingReasonPrivate}
	}
	if r.DeployedAt != nil {
		if relayPort {
			return pingTgt{kind: pingKindRelay, host: addr, port: r.PublicPort(r.ListenPort)}
		}
		if p := pingFirstTCP(r); p > 0 {
			return pingTgt{kind: pingKindInbound, host: addr, port: p}
		}
	}
	if r.SSHViaID == nil && r.Host != "" {
		p := r.SSHPort
		if p <= 0 {
			p = 22
		}
		return pingTgt{kind: pingKindSSH, host: trimBrackets(r.Host), port: p}
	}
	if r.DeployedAt == nil {
		return pingTgt{kind: pingKindNone, reason: pingReasonUndeployed}
	}
	return pingTgt{kind: pingKindNone, reason: pingReasonNone}
}

// pingViaTarget: r is an exit with a 主中转. The relay dials the exit's first TCP
// inbound at its public address and port, the same place the relay's
// forwarding points at (relay.ExitForwards, subhop). Never directly from
// home: when the relay cannot be used, nothing is measured.
func pingViaTarget(r model.Relay, addr string, all map[int64]model.Relay) pingTgt {
	id := *r.ViaRelayID
	via, ok := all[id]
	if !ok {
		return pingTgt{kind: pingKindNone, reason: pingReasonViaGone, viaID: id}
	}
	none := func(reason string) pingTgt {
		return pingTgt{kind: pingKindNone, reason: reason, viaID: id, viaName: via.Name}
	}
	switch {
	case !via.Enabled:
		return none(pingReasonViaOff(via.Name))
	case via.DeployedAt == nil || !via.HasRelayRole():
		return none(pingReasonViaUndeployed(via.Name))
	case !statusEligible(via):
		// no 实时状态 session to it: no connection to measure through
		return none(pingReasonViaNoLogin(via.Name))
	case r.DeployedAt == nil:
		return none(pingReasonViaExitUndeployed(via.Name))
	}
	p := pingFirstTCP(r)
	if p == 0 {
		return none(pingReasonViaUDP)
	}
	return pingTgt{kind: pingKindVia, host: addr, port: p, viaID: id, viaName: via.Name}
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
	via             int64 // kind via: the relay
}

// pingRound dials every eligible server once (attempts of one server in a
// row, at most parallel servers at once) and records the results. Exits
// through a relay (kind via) are queued per relay: the relay's connection
// and its leg are looked up once, then at most viaPerRelay exits are dialled
// through it at once, each also holding one of the parallel slots only
// while it dials (waiting for the relay never blocks the other servers). A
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
	all := pingIndex(rls)
	want := map[int64]bool{}
	var direct []pingJob
	viaJobs := map[int64][]pingJob{}
	for _, r := range rls {
		if !pingEligible(r) {
			continue
		}
		want[r.ID] = true
		t := pingTarget(r, all)
		j := pingJob{id: r.ID, kind: t.kind, host: t.host, port: t.port, key: t.key(), via: t.viaID}
		switch t.kind {
		case pingKindNone:
		case pingKindVia:
			viaJobs[t.viaID] = append(viaJobs[t.viaID], j)
		default:
			direct = append(direct, j)
		}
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
	for via, js := range viaJobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.roundVia(ctx, via, js, at, sem)
		}()
	}
	for _, j := range direct {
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

// roundVia is one round for the exits js behind relay via: the relay leg
// once (viaRelay), then viaPerRelay workers dial the exits through it, each
// taking a slot of sem only for its own dials.
func (m *pingMon) roundVia(ctx context.Context, via int64, js []pingJob, at time.Time, sem chan struct{}) {
	leg := m.viaRelay(ctx, via)
	if ctx.Err() != nil {
		return
	}
	queue := make(chan pingJob, len(js))
	for _, j := range js {
		queue <- j
	}
	close(queue)
	var wg sync.WaitGroup
	for range min(len(js), max(1, m.viaPerRelay)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				dials := leg.f != nil && !leg.down
				if dials {
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						return
					}
				}
				rd := m.dialVia(ctx, via, leg, j.host, j.port, at)
				if dials {
					<-sem
				}
				if ctx.Err() == nil {
					m.add(j.id, j.key, rd)
				}
			}
		}()
	}
	wg.Wait()
}

// measure is one round for one target.
func (m *pingMon) measure(ctx context.Context, kind, host string, port int, at time.Time) pingRound {
	n := m.attempts
	if kind == pingKindSSH {
		n = 1
	}
	rd := pingRound{at: at, ms: -1, sent: n, relayMs: -1}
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

// viaLeg is the home → relay part of one round through a relay, shared by
// every exit behind it.
type viaLeg struct {
	f       relay.Forwarder // nil: not measured this round, skip says why
	skip    string
	down    bool // the relay did not answer a keepalive: its exits lost this round
	relayMs int  // median keepalive round trip, -1 = unknown
}

// viaRelay looks up the relay's live SSH connection (waiting a moment for
// one being set up) and times up to attempts keepalives on it, one after
// the other: measured once per relay, so two exits never queue behind
// each other's keepalive (x/crypto sends one global request at a time).
// The first keepalive that fails ends it: a request without a reply holds
// the connection's request lock until the connection closes.
func (m *pingMon) viaRelay(ctx context.Context, via int64) viaLeg {
	f, msg := m.relayConn(ctx, via)
	if f == nil {
		skip := pingErrViaNoConn
		if msg != "" {
			skip = pingErrViaSession(msg)
		}
		return viaLeg{skip: skip, relayMs: -1}
	}
	var legs []time.Duration
	for range m.attempts {
		kctx, cancel := context.WithTimeout(ctx, m.timeout)
		d, err := f.RoundTrip(kctx)
		cancel()
		if ctx.Err() != nil {
			return viaLeg{skip: pingErrViaNoConn, relayMs: -1}
		}
		if err != nil {
			if m.connGone(via, f, err) {
				return viaLeg{skip: pingErrViaClosed, relayMs: -1}
			}
			break
		}
		legs = append(legs, max(d, time.Microsecond))
	}
	if len(legs) == 0 {
		return viaLeg{f: f, down: true, relayMs: -1}
	}
	return viaLeg{f: f, relayMs: roundMedian(legs)}
}

// connGone: err came from f because the session lending it ended (the
// lease ended, a restart, a stall reconnect), not from the network path:
// such an attempt is not counted.
func (m *pingMon) connGone(via int64, f relay.Forwarder, err error) bool {
	if errors.Is(err, relay.ErrForwardClosed) {
		return true
	}
	g, _, _ := m.fwd(via)
	return g != f
}

// measureVia is one round for one exit through relay via (viaRelay, then
// dialVia).
func (m *pingMon) measureVia(ctx context.Context, via int64, host string, port int, at time.Time) pingRound {
	return m.dialVia(ctx, via, m.viaRelay(ctx, via), host, port, at)
}

// dialVia is one round for an exit through the relay (kind via): over the
// relay's live SSH connection the relay opens a TCP connection to
// host:port, timed from home (home → relay → exit), closed at once.
// Not counted, never dialled from home instead: no connection to the
// relay, forwarding not allowed (the round is skipped, sent 0), too many
// earlier opens still pending, the session ending meanwhile. The first
// timeout ends the round (sent = attempts made): the relay's sshd keeps a
// timed-out open pending for minutes. The relay not answering: lost.
func (m *pingMon) dialVia(ctx context.Context, via int64, leg viaLeg, host string, port int, at time.Time) pingRound {
	rd := pingRound{at: at, ms: -1, relayMs: leg.relayMs}
	switch {
	case leg.f == nil:
		rd.err = leg.skip
		return rd
	case leg.down:
		rd.sent, rd.lost, rd.err = 1, 1, pingErrViaRelay
		return rd
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	var answered []time.Duration
	refused := false
	stop := "" // why the attempts ended early without a count
attempts:
	for i := range m.attempts {
		if i > 0 && !sleepCtx(ctx, m.gap) {
			break
		}
		dctx, cancel := context.WithTimeout(ctx, m.timeout)
		start := time.Now()
		c, err := leg.f.DialTCP(dctx, addr)
		d := time.Since(start)
		cancel()
		if c != nil {
			c.Close()
		}
		if ctx.Err() != nil {
			break
		}
		switch {
		case err == nil:
			rd.sent++
			answered = append(answered, d)
		case errors.Is(err, relay.ErrForwardProhibited):
			// a setting of the relay, not loss: nothing more to try
			return pingRound{at: at, ms: -1, relayMs: leg.relayMs, err: pingErrViaProhibited}
		case errors.Is(err, relay.ErrForwardBusy):
			stop = pingErrViaBusy
			break attempts
		case pingRefused(err):
			rd.sent++
			answered = append(answered, d)
			refused = true
		case m.connGone(via, leg.f, err):
			stop = pingErrViaClosed
			break attempts
		default:
			rd.sent++
			rd.lost++
			rd.err = pingErrText(err)
			if rd.err == pingErrTimeout {
				break attempts
			}
		}
	}
	rd.ms = roundMedian(answered)
	switch {
	case rd.sent == 0:
		rd.err = stop
	case rd.err == "" && refused:
		rd.err = pingErrRefused
	}
	return rd
}

// relayConn is the live SSH connection to relay id, waiting up to viaWait
// for one that is being set up (the page was just opened). nil: none, msg =
// the session's last error.
func (m *pingMon) relayConn(ctx context.Context, id int64) (relay.Forwarder, string) {
	end := time.Now().Add(m.viaWait)
	for {
		f, waiting, msg := m.fwd(id)
		if f != nil || !waiting || !time.Now().Before(end) {
			return f, msg
		}
		if !sleepCtx(ctx, m.viaPoll) {
			return nil, msg
		}
	}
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
	Kind string `json:"kind"`
	Port int    `json:"port,omitempty"`
	// ViaRelayID / ViaRelayName (v0.31.2): the 主中转 measured through
	// (kind via), or the one that is why nothing is measured (kind none).
	ViaRelayID   *int64          `json:"viaRelayId,omitempty"`
	ViaRelayName string          `json:"viaRelayName,omitempty"`
	Every        int             `json:"every"` // seconds between rounds
	MS           *int            `json:"ms"`    // last round, null = no answer / no round
	Loss         *float64        `json:"loss"`  // percent over rounds, null = no rounds
	Rounds       []pingRoundView `json:"rounds"`
	Error        string          `json:"error,omitempty"`
}

type pingRoundView struct {
	At    time.Time `json:"at"`
	MS    *int      `json:"ms"`
	Sent  int       `json:"sent"`
	Lost  int       `json:"lost"`
	Error string    `json:"error,omitempty"`
	// RelayMS (kind via): home → relay part of MS, omitted when unknown
	RelayMS *int `json:"relayMs,omitempty"`
}

// view is r's ping entry: its current target and the recent rounds of it
// (rounds of an earlier target or older than keep × every are left out).
func (m *pingMon) view(r model.Relay, all map[int64]model.Relay) serverPingView {
	t := pingTarget(r, all)
	v := serverPingView{Kind: t.kind, Port: t.port, Every: int(m.every / time.Second), Rounds: []pingRoundView{}, Error: t.reason}
	if t.viaID != 0 {
		id := t.viaID
		v.ViaRelayID, v.ViaRelayName = &id, t.viaName
	}
	if t.kind == pingKindNone {
		v.Port = 0
		return v
	}
	since := m.now().Add(-time.Duration(m.keep) * m.every)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[r.ID]
	if e == nil || e.key != t.key() {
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
		if rd.relayMs >= 0 {
			rms := rd.relayMs
			rv.RelayMS = &rms
		}
		v.Rounds = append(v.Rounds, rv)
		sent += rd.sent
		lost += rd.lost
	}
	if n := len(v.Rounds); n > 0 {
		last := v.Rounds[n-1]
		v.MS, v.Error = last.MS, last.Error
		// only skipped rounds (sent 0): no loss to tell
		if sent > 0 {
			loss := math.Round(float64(lost)/float64(sent)*1000) / 10
			v.Loss = &loss
		}
	}
	return v
}
