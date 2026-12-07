package api

// v0.31 家到服务器的延迟: the panel measures the TCP connect time from home
// to every enabled server in the background, one round every 30 min (or 1 h,
// kv server_ping), whether the 服务器 page is open or not, and keeps every
// round of the last 24 h, in memory and in SQLite (server_ping_rounds, so a
// restart keeps the strip). 立即测 (POST /api/servers/ping) adds a manual
// round. Results are pushed on the live topic "serverPing". The panel's own
// traffic is excluded from the gateway TUN, so a plain net.Dialer goes
// direct from home, never through a proxy.
//
// What is dialled, first match wins (pingTarget):
//  0. via:     (v0.31.2) an exit with a 主中转 (ViaRelayID) is measured the
//     way its traffic goes, home → relay → exit, never directly from home
//     (it is often not reachable from there at all), to the exit's first
//     TCP inbound, the same address and public port the relay forwards to.
//     v0.33: a relay with 状态上报 (a report within agentFresh) gets the
//     targets in the answer to its next report (agentreport.go), its
//     sy-agent dials them and reports the results at once; the panel
//     itself measures home → relay (TCP connect to the relay port, like
//     kind relay) and the round is the sum. No results within the relay's
//     interval + agentProbeExtra (at most agentProbeWait): skipped (sent
//     0). A relay without 状态上报: over the SSH connection 实时状态 has to
//     the relay while one happens to be open (the page is open), the relay
//     opens the TCP connection (direct-tcpip); no new SSH login, without
//     a live session the round is skipped.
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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	pingEveryDef       = store.ServerPingEveryDef * time.Minute // between scheduled rounds (setting)
	pingWindow         = 24 * time.Hour                         // rounds kept and returned
	pingPruneAge       = 25 * time.Hour                         // stored rows older than this are deleted
	pingStartDelay     = 20 * time.Second                       // first round after start (实时状态 sessions log in meanwhile)
	pingFresh          = 10 * time.Second                       // 立即测: measured this recently = not dialled again
	pingManualWait     = 30 * time.Second                       // 立即测 waits at most this long for its round
	pingAttempts       = 3                                      // per round (ssh: 1)
	pingGap            = 300 * time.Millisecond                 // between attempts of one round
	pingTimeout        = 2 * time.Second                        // per attempt (counts as lost)
	pingParallel       = 8                                      // servers dialled at once
	pingTick           = 2 * time.Second                        // how often the loop checks the schedule
	pingResolveTimeout = 3 * time.Second                        // name resolution, once per round per server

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
	pingViaLegShare = 5 * time.Second        // a relay leg this recent is reused by an overlapping round

	// v0.33, through a relay's sy-agent: results are waited for the relay's
	// report interval plus agentProbeExtra, at most agentProbeWait, plus
	// the time the agent may spend dialling them (agentProbeTime)
	agentProbeExtra = 15 * time.Second
	agentProbeWait  = 45 * time.Second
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
	pingErrViaClosed     = "到中转机的 SSH 连接刚断开（正在重连），这一轮没测"
	pingErrViaBusy       = "中转机上还有好几个之前的测试连接没结束（出口一直不回应），这一轮没测"
	// v0.33: through the relay's 状态上报程序
	pingErrViaAgentNoResult = "中转机这一轮没回报结果"
	pingErrViaNoAgent       = "中转机还没装状态上报程序，重新部署中转机后就能测"
	// pingErrViaReportOff: no 状态上报 on the relay, and a redeploy would
	// not turn it on (agentReportURL not ok)
	pingErrViaReportOff   = "中转机没开状态上报：先在设置里填好订阅的公网地址（https），再重新部署中转机就能测"
	pingErrViaAgentSilent = "中转机上的状态上报程序最近没有上报（连不上订阅地址？），这一轮没测"
	pingReasonViaGone     = "主中转已经不存在了，经中转测不了"
	pingReasonViaUDP      = "这台只有 UDP 协议，经中转也没法用 TCP 测"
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
	return fmt.Sprintf("主中转「%s」没有保存 SSH 登录（或还没确认主机指纹），也没开状态上报，没法经它测；"+
		"在设置里填好订阅的公网地址（https）后重新部署「%s」一次就能测", name, name)
}

func pingReasonViaExitUndeployed(name string) string {
	return fmt.Sprintf("还没部署，部署后经主中转「%s」测", name)
}

// pingErrViaSession: a skipped round's text when the relay's session has
// an error (msg; it may end with its own 「（…）」 hint).
func pingErrViaSession(msg string) string {
	return "这一轮没测，连不上中转机：" + msg
}

// pingMon is the monitor state. Everything below mu is owned by it.
type pingMon struct {
	window, startDelay, fresh, manualWait time.Duration
	gap, timeout, tick                    time.Duration
	attempts, parallel                    int
	now                                   func() time.Time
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
	viaLegShare      time.Duration // a relay leg this recent is reused by another round
	// agent tells whether relay id reports (statusMon.agentReady): ready =
	// a report within agentFresh, next = the interval it was answered with.
	agent                    func(id int64) (ready bool, next time.Duration)
	agentExtra, agentMaxWait time.Duration

	kick chan struct{} // wakes RunServerPing (the interval changed)

	// pubMu makes "build the serverPing payload, compare, publish" one
	// step; pubHash is the last one published.
	pubMu   sync.Mutex
	pubHash uint64

	mu  sync.Mutex
	ent map[int64]*pingEntry
	// inflight: servers being measured now, closed when their result is in
	inflight  map[int64]chan struct{}
	every     time.Duration   // between scheduled rounds (the setting)
	lastSched time.Time       // start of the last scheduled round (zero = none yet)
	next      time.Time       // the next scheduled round (zero = RunServerPing has not started)
	base      context.Context // manual rounds run under it (RunServerPing's ctx)
	// legs: the last relay leg per relay (viaRelay); viaSlots: the dials
	// through each relay at once, across rounds (relaySlots)
	legs     map[int64]*legCall
	viaSlots map[int64]chan struct{}
	// reportCfg: relays with a report token, reportOff: why a deploy
	// cannot turn 状态上报 on ("" = it can; pingStart refreshes both);
	// probes: the targets queued for each relay's sy-agent and the rounds
	// waiting for their results; probeSeq numbers them.
	reportCfg map[int64]bool
	reportOff string
	probes    map[int64]*agentProbeQ
	probeSeq  int64
}

// agentProbeQ is what is queued for one relay's sy-agent.
type agentProbeQ struct {
	pending []agentProbe                    // not handed out yet
	wait    map[int64]chan agentProbeResult // by probe id, handed out or not
}

type pingEntry struct {
	key    string // kind|host|port: a new target drops the old rounds
	rounds []pingRound
	doneAt time.Time // when the newest round of this run of the panel finished
}

type pingRound struct {
	at         time.Time
	ms         int // median of answered attempts, -1 = none answered
	sent, lost int // sent 0 = the round was skipped (kind via: no connection to the relay, forwarding not allowed)
	err        string
	relayMs    int  // kind via: median home → relay round trip, -1 = unknown
	manual     bool // 立即测
}

func newPingMon() *pingMon {
	return &pingMon{
		every: pingEveryDef, window: pingWindow, startDelay: pingStartDelay, fresh: pingFresh, manualWait: pingManualWait,
		gap: pingGap, timeout: pingTimeout, tick: pingTick,
		attempts: pingAttempts, parallel: pingParallel,
		now: time.Now, probe: pingDial, resolve: pingResolve,
		fwd:     func(int64) (relay.Forwarder, bool, string) { return nil, false, "" },
		viaWait: pingViaWait, viaPoll: pingViaPoll, viaPerRelay: pingViaPerRelay, viaLegShare: pingViaLegShare,
		agent:      func(int64) (bool, time.Duration) { return false, 0 },
		agentExtra: agentProbeExtra, agentMaxWait: agentProbeWait,
		kick: make(chan struct{}, 1),
		ent:  map[int64]*pingEntry{}, inflight: map[int64]chan struct{}{}, base: context.Background(),
		legs: map[int64]*legCall{}, viaSlots: map[int64]chan struct{}{},
		reportCfg: map[int64]bool{}, probes: map[int64]*agentProbeQ{},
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
	// kind via: the relay port of the 主中转 (home → relay through its
	// sy-agent; port 0 = none) and whether it has a report token
	viaHost   string
	viaPort   int
	viaReport bool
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
	case !statusEligible(via) && via.ReportHash == "":
		// no 状态上报 and no SSH login: nothing to measure through
		return none(pingReasonViaNoLogin(via.Name))
	case r.DeployedAt == nil:
		return none(pingReasonViaExitUndeployed(via.Name))
	}
	p := pingFirstTCP(r)
	if p == 0 {
		return none(pingReasonViaUDP)
	}
	t := pingTgt{kind: pingKindVia, host: addr, port: p, viaID: id, viaName: via.Name, viaReport: via.ReportHash != ""}
	if h := trimBrackets(via.DialAddress()); h != "" && via.ListenPort > 0 {
		t.viaHost, t.viaPort = h, via.PublicPort(via.ListenPort)
	}
	return t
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

// RunServerPing measures home → server latency in the background until ctx
// ends: it loads the setting and the stored rounds, then runs one scheduled
// round every `every` (the first pingStartDelay after start, unless the
// stored schedule is not over yet). Scheduled rounds never overlap; manual
// ones (立即测) run beside them and never dial a server twice at once. While
// anyone watches the topic serverPing it is pushed when it changed (a
// server edited, added or removed shows within a tick).
func (s *Server) RunServerPing(ctx context.Context) {
	m := s.ping
	s.pingLoad(ctx)
	t := time.NewTicker(m.tick)
	defer t.Stop()
	for {
		if at, ok := m.due(); ok {
			s.pingRun(ctx, nil, false, at)
		}
		s.publishPingIfChanged(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.kick:
		}
	}
}

// pingLoad reads the interval and the rounds of the last window from the
// store and sets the schedule.
func (s *Server) pingLoad(ctx context.Context) {
	m := s.ping
	every := pingEveryDef
	if c, err := s.st.GetServerPing(ctx); err != nil {
		s.log.Warn("server ping: read settings", "err", err)
	} else {
		every = time.Duration(c.EveryMin) * time.Minute
	}
	now := m.now()
	rows, err := s.st.ServerPingRoundsSince(ctx, now.Add(-m.window))
	if err != nil {
		s.log.Warn("server ping: load rounds", "err", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.every, m.base = every, ctx
	for _, r := range rows {
		e := m.ent[r.RelayID]
		if e == nil || e.key != r.Key {
			e = &pingEntry{key: r.Key}
			m.ent[r.RelayID] = e
		}
		e.rounds = append(e.rounds, pingRound{at: r.At, ms: r.MS, sent: r.Sent, lost: r.Lost, err: r.Err, relayMs: r.RelayMS, manual: r.Manual})
		if !r.Manual && r.At.After(m.lastSched) {
			m.lastSched = r.At
		}
	}
	// the schedule goes on from the last stored round; a long pause (or
	// none stored) starts it shortly
	m.next = now.Add(m.startDelay)
	if !m.lastSched.IsZero() && now.Sub(m.lastSched) < every {
		m.next = m.lastSched.Add(every)
	}
}

// due: a scheduled round is due; it is booked (at = its start).
func (m *pingMon) due() (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if m.next.IsZero() || now.Before(m.next) {
		return time.Time{}, false
	}
	// the grid goes on from the booked time, not from when the tick saw
	// it: rounds start up to a tick late, and that must not add up from
	// round to round (the page puts each round in its slot of the grid)
	m.lastSched = now
	for m.next = m.next.Add(m.every); !m.next.After(now); {
		m.next = m.next.Add(m.every)
	}
	return now, true
}

// setEvery changes the interval: the next round is the last scheduled one
// plus the new interval, or now when that is past.
func (m *pingMon) setEvery(d time.Duration) {
	m.mu.Lock()
	m.every = d
	if !m.lastSched.IsZero() {
		m.next = m.lastSched.Add(d)
		if now := m.now(); m.next.Before(now) {
			m.next = now
		}
	}
	m.mu.Unlock()
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// baseCtx is the context manual rounds run under.
func (m *pingMon) baseCtx() context.Context {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.base
}

type pingJob struct {
	id              int64
	kind, host, key string
	port            int
	via             int64 // kind via: the relay
	// kind via: the relay's relay port (pingTgt.viaHost / viaPort) and
	// whether it has a report token
	viaHost   string
	viaPort   int
	viaReport bool
}

// pingPlan is one round: the servers it claimed (m.inflight) and their jobs.
type pingPlan struct {
	at      time.Time
	manual  bool
	direct  []pingJob
	viaJobs map[int64][]pingJob
	done    map[int64]chan struct{}
}

// pingRun runs one round now for the servers in only (nil = every eligible
// one) and returns when it is done (ctx cancelled: at once, nothing more
// recorded). manual: 立即测.
func (s *Server) pingRun(ctx context.Context, only map[int64]bool, manual bool, at time.Time) {
	if p, _ := s.pingStart(ctx, only, manual, at); p != nil {
		s.pingExec(ctx, p)
	}
}

// pingStart lists the servers and claims the ones to dial: eligible, with
// something to dial, not in flight already and, for a manual round, not
// measured less than fresh ago. It returns the round (nil = nothing to
// dial) and the done channels of every requested server being measured,
// claimed here or by a round in flight. The rounds of servers that no
// longer exist are dropped.
func (s *Server) pingStart(ctx context.Context, only map[int64]bool, manual bool, at time.Time) (*pingPlan, []chan struct{}) {
	m := s.ping
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return nil, nil
	}
	off := s.reportOffWhy(ctx)
	all := pingIndex(rls)
	p := &pingPlan{at: at, manual: manual, viaJobs: map[int64][]pingJob{}, done: map[int64]chan struct{}{}}
	var waits []chan struct{}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.ent {
		if _, ok := all[id]; !ok {
			delete(m.ent, id)
		}
	}
	for id, c := range m.legs {
		if _, ok := all[id]; !ok {
			select {
			case <-c.done:
				delete(m.legs, id)
			default:
			}
		}
	}
	now := m.now()
	m.reportCfg, m.reportOff = map[int64]bool{}, off
	for _, r := range rls {
		if r.ReportHash != "" {
			m.reportCfg[r.ID] = true
		}
	}
	for _, r := range rls {
		if !pingEligible(r) || (only != nil && !only[r.ID]) {
			continue
		}
		t := pingTarget(r, all)
		if t.kind == pingKindNone {
			continue
		}
		if ch := m.inflight[r.ID]; ch != nil {
			waits = append(waits, ch)
			continue
		}
		j := pingJob{id: r.ID, kind: t.kind, host: t.host, port: t.port, key: t.key(), via: t.viaID,
			viaHost: t.viaHost, viaPort: t.viaPort, viaReport: t.viaReport}
		if e := m.ent[r.ID]; manual && e != nil && e.key == j.key && !e.doneAt.IsZero() && now.Sub(e.doneAt) < m.fresh {
			continue
		}
		ch := make(chan struct{})
		m.inflight[r.ID], p.done[r.ID] = ch, ch
		waits = append(waits, ch)
		if t.kind == pingKindVia {
			p.viaJobs[t.viaID] = append(p.viaJobs[t.viaID], j)
		} else {
			p.direct = append(p.direct, j)
		}
	}
	if len(p.done) == 0 {
		return nil, waits
	}
	return p, waits
}

// release ends id's claim by the round that holds ch.
func (m *pingMon) release(id int64, ch chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inflight[id] == ch {
		delete(m.inflight, id)
		close(ch)
	}
}

// pingExec dials the servers of p (attempts of one server in a row, at most
// parallel servers at once), records the results in memory, then stores
// them in one transaction (a failed write keeps them in memory) and prunes
// the store. Exits through a relay (kind via) are queued per relay: the
// relay's connection and its leg are looked up once, then at most
// viaPerRelay exits are dialled through it at once, each also holding one
// of the parallel slots only while it dials (waiting for the relay never
// blocks the other servers). A cancelled ctx records nothing for the
// servers not done.
func (s *Server) pingExec(ctx context.Context, p *pingPlan) {
	m := s.ping
	var rowsMu sync.Mutex
	var rows []store.ServerPingRound
	rec := func(j pingJob, rd pingRound) {
		if ctx.Err() == nil {
			rd.manual = p.manual
			m.add(j.id, j.key, rd)
			rowsMu.Lock()
			rows = append(rows, store.ServerPingRound{RelayID: j.id, At: rd.at, Key: j.key, MS: rd.ms, Sent: rd.sent, Lost: rd.lost,
				Err: rd.err, RelayMS: rd.relayMs, Manual: rd.manual})
			rowsMu.Unlock()
		}
		m.release(j.id, p.done[j.id])
	}
	s.publishPingIfChanged(ctx) // the measuring flags
	func() {
		sem := make(chan struct{}, max(1, m.parallel))
		var wg sync.WaitGroup
		defer wg.Wait()
		for via, js := range p.viaJobs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m.roundVia(ctx, via, js, p.at, sem, rec)
			}()
		}
		for _, j := range p.direct {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				rec(j, m.measure(ctx, j.kind, j.host, j.port, p.at))
			}()
		}
	}()
	for id, ch := range p.done {
		m.release(id, ch) // the ones a cancel left
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	if err := s.st.AddServerPingRounds(wctx, rows, m.now().Add(-pingPruneAge)); err != nil {
		s.log.Warn("server ping: store rounds", "err", err)
	}
	cancel()
	if ctx.Err() == nil {
		s.publishPingIfChanged(ctx)
	}
}

// roundVia is one round for the exits js behind relay via: through its
// sy-agent when it reports (roundViaAgent), else over its SSH session: the
// relay leg once (viaRelay), then viaPerRelay workers dial the exits
// through it, each taking a slot of sem only for its own dials.
func (m *pingMon) roundVia(ctx context.Context, via int64, js []pingJob, at time.Time, sem chan struct{}, rec func(pingJob, pingRound)) {
	if j := js[0]; j.viaReport && j.viaPort > 0 {
		if ready, next := m.agent(via); ready {
			m.roundViaAgent(ctx, via, js, at, next, sem, rec)
			return
		}
	}
	leg := m.viaRelay(ctx, via)
	if ctx.Err() != nil {
		return
	}
	queue := make(chan pingJob, len(js))
	for _, j := range js {
		queue <- j
	}
	close(queue)
	slots := m.relaySlots(via) // shared with overlapping rounds
	var wg sync.WaitGroup
	for range min(len(js), max(1, m.viaPerRelay)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				dials := leg.f != nil && !leg.down
				if dials {
					select {
					case slots <- struct{}{}:
					case <-ctx.Done():
						return
					}
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						<-slots
						return
					}
				}
				rd := m.dialVia(ctx, via, leg, j.host, j.port, at)
				if dials {
					<-sem
					<-slots
				}
				rec(j, rd)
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

// legCall is one measurement of a relay leg, shared by every round that
// needs it meanwhile (a scheduled round and 立即测, two 立即测 clicks).
type legCall struct {
	done chan struct{} // closed when leg is set
	leg  viaLeg
	end  time.Time
}

// viaRelay is the relay leg of via for a round: measured once per relay
// even when rounds overlap — a round that needs it while another one is
// measuring it waits for that result, and one measured less than
// viaLegShare ago on the same connection is reused — so two rounds never
// queue behind each other's keepalive (x/crypto sends one global request
// at a time, which would add the other's wait to the round trip).
func (m *pingMon) viaRelay(ctx context.Context, via int64) viaLeg {
	for {
		m.mu.Lock()
		c := m.legs[via]
		if c != nil {
			m.mu.Unlock()
			select {
			case <-c.done:
				if m.legReusable(via, c) {
					return c.leg
				}
			default:
				// being measured by another round: share it
				select {
				case <-c.done:
					return c.leg
				case <-ctx.Done():
					return viaLeg{skip: pingErrViaNoConn, relayMs: -1}
				}
			}
			m.mu.Lock()
			if m.legs[via] != c {
				m.mu.Unlock()
				continue // another round started a new one
			}
		}
		c = &legCall{done: make(chan struct{})}
		m.legs[via] = c
		m.mu.Unlock()
		c.leg = m.measureLeg(ctx, via)
		c.end = time.Now()
		close(c.done)
		return c.leg
	}
}

// legReusable: the finished c is recent and its connection still the
// relay's live one.
func (m *pingMon) legReusable(via int64, c *legCall) bool {
	if c.leg.f == nil || time.Since(c.end) >= m.viaLegShare {
		return false
	}
	f, _, _ := m.fwd(via)
	return f == c.leg.f
}

// relaySlots limits the exits dialled through relay via at once to
// viaPerRelay, across overlapping rounds.
func (m *pingMon) relaySlots(via int64) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := m.viaSlots[via]
	if ch == nil {
		ch = make(chan struct{}, max(1, m.viaPerRelay))
		m.viaSlots[via] = ch
	}
	return ch
}

// measureLeg looks up the relay's live SSH connection (waiting a moment
// for one being set up) and times up to attempts keepalives on it, one
// after the other. The first keepalive that fails ends it: a request
// without a reply holds the connection's request lock until the
// connection closes.
func (m *pingMon) measureLeg(ctx context.Context, via int64) viaLeg {
	f, msg := m.relayConn(ctx, via)
	if f == nil {
		skip := pingErrViaNoConn
		switch {
		case msg != "":
			skip = pingErrViaSession(msg)
		case ctx.Err() != nil:
		default:
			if _, waiting, _ := m.fwd(via); !waiting {
				// no session (nobody has the page open): only 状态上报 measures
				skip = m.noAgentText(via)
			}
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
// monitor stopped, a login edit, a stall reconnect), not from the network path:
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
// for one that is being set up (the panel just started). nil: none, msg =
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

// noAgentText is the skipped-round text of an exit behind relay via when
// neither its sy-agent nor an SSH session can measure.
func (m *pingMon) noAgentText(via int64) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.reportCfg[via]:
		return pingErrViaAgentSilent
	case m.reportOff != "":
		return pingErrViaReportOff
	}
	return pingErrViaNoAgent
}

// queueProbe queues host:port for relay via's sy-agent; the result arrives
// on ch (dropProbe when it is no longer wanted).
func (m *pingMon) queueProbe(via int64, host string, port int) (id int64, ch chan agentProbeResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.probes[via]
	if q == nil {
		q = &agentProbeQ{wait: map[int64]chan agentProbeResult{}}
		m.probes[via] = q
	}
	m.probeSeq++
	id = m.probeSeq
	ch = make(chan agentProbeResult, 1)
	q.pending = append(q.pending, agentProbe{ID: id, Host: host, Port: port})
	q.wait[id] = ch
	return id, ch
}

// dropProbe forgets probe id of relay via (answered, or given up on).
func (m *pingMon) dropProbe(via, id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.probes[via]
	if q == nil {
		return
	}
	delete(q.wait, id)
	q.pending = slices.DeleteFunc(q.pending, func(p agentProbe) bool { return p.ID == id })
	if len(q.wait) == 0 && len(q.pending) == 0 {
		delete(m.probes, via)
	}
}

// dropProbes forgets the probes not handed out yet to relay via's
// sy-agent and the results still due from it (its report token changed):
// the rounds waiting for them record no result.
func (m *pingMon) dropProbes(via int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.probes, via)
}

// takeProbes hands out at most n queued probes of relay via (the answer to
// its report); their rounds keep waiting for the results.
func (m *pingMon) takeProbes(via int64, n int) []agentProbe {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.probes[via]
	if q == nil || len(q.pending) == 0 {
		return nil
	}
	k := min(n, len(q.pending))
	out := slices.Clone(q.pending[:k])
	q.pending = slices.Delete(q.pending, 0, k)
	return out
}

// agentResults hands the results relay via's sy-agent reported to the
// rounds waiting for them; results nobody waits for (late, unknown, of
// another relay) are dropped.
func (m *pingMon) agentResults(via int64, res []agentProbeResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.probes[via]
	if q == nil {
		return
	}
	for _, r := range res {
		if ch, ok := q.wait[r.ID]; ok {
			delete(q.wait, r.ID)
			select {
			case ch <- r:
			default:
			}
		}
	}
	if len(q.wait) == 0 && len(q.pending) == 0 {
		delete(m.probes, via)
	}
}

// roundViaAgent is one round for the exits js behind relay via through its
// sy-agent: their targets are queued for its next report, and meanwhile the
// panel measures home → relay (the relay port, holding a slot of sem). The
// results are waited for the relay's interval next plus agentExtra, at most
// agentMaxWait, plus what dialling them all may take (agentProbeTime);
// then each exit's round is the sum (agentRound).
func (m *pingMon) roundViaAgent(ctx context.Context, via int64, js []pingJob, at time.Time, next time.Duration,
	sem chan struct{}, rec func(pingJob, pingRound)) {
	ids := make([]int64, len(js))
	chs := make([]chan agentProbeResult, len(js))
	for i, j := range js {
		ids[i], chs[i] = m.queueProbe(via, j.host, j.port)
	}
	defer func() {
		for _, id := range ids {
			m.dropProbe(via, id)
		}
	}()
	legc := make(chan pingRound, 1)
	go func() {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			legc <- pingRound{ms: -1}
			return
		}
		defer func() { <-sem }()
		legc <- m.measure(ctx, pingKindRelay, js[0].viaHost, js[0].viaPort, at)
	}()
	// the agent dials them all before it reports again
	t := time.NewTimer(min(next+m.agentExtra, m.agentMaxWait) + agentProbeTime(len(js)))
	defer t.Stop()
	res := make([]*agentProbeResult, len(js))
	expired := false
	for i, ch := range chs {
		if expired {
			select {
			case r := <-ch:
				res[i] = &r
			default:
			}
			continue
		}
		select {
		case r := <-ch:
			res[i] = &r
		case <-t.C:
			expired = true
			select {
			case r := <-ch:
				res[i] = &r
			default:
			}
		case <-ctx.Done():
			return
		}
	}
	var leg pingRound
	select {
	case leg = <-legc:
	case <-ctx.Done():
		return
	}
	if ctx.Err() != nil {
		return
	}
	for i, j := range js {
		rec(j, agentRound(at, leg, res[i]))
	}
}

// agentRound is an exit's round from the home → relay leg (a kind relay
// measurement) and the relay's result r (nil = none arrived): ms = both,
// relayMs = the leg. The relay not answering from home: lost, like over
// SSH (pingErrViaRelay).
func agentRound(at time.Time, leg pingRound, r *agentProbeResult) pingRound {
	rd := pingRound{at: at, ms: -1, relayMs: -1}
	if leg.ms >= 0 {
		rd.relayMs = leg.ms
	}
	switch {
	case r == nil:
		rd.err = pingErrViaAgentNoResult
		return rd
	case leg.ms < 0:
		rd.sent, rd.lost, rd.err = 1, 1, pingErrViaRelay
		return rd
	case r.Sent == 0:
		rd.err = agentErrText(r.Err)
		if rd.err == "" || rd.err == pingErrRefused {
			rd.err = pingErrViaAgentNoResult
		}
		return rd
	}
	rd.sent, rd.lost = r.Sent, r.Lost
	if r.Sent > r.Lost {
		rd.ms = leg.ms + max(1, int(math.Round(r.MS)))
	}
	rd.err = agentErrText(r.Err)
	return rd
}

// agentErrText is the Chinese text of an agent's probe error code.
func agentErrText(code string) string {
	switch code {
	case "":
		return ""
	case "timeout":
		return pingErrTimeout
	case "refused":
		return pingErrRefused
	case "reset":
		return pingErrReset
	case "unreachable":
		return pingErrUnreachable
	case "resolve":
		return pingErrResolve
	}
	return pingErrOther
}

// add appends rd to id's rounds (a new target starts over) and drops the
// rounds older than window.
func (m *pingMon) add(id int64, key string, rd pingRound) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.ent[id]
	if e == nil || e.key != key {
		e = &pingEntry{key: key}
		m.ent[id] = e
	}
	now := m.now()
	// keep the order by start: a manual round can end after a later one
	i := len(e.rounds)
	for i > 0 && e.rounds[i-1].at.After(rd.at) {
		i--
	}
	e.rounds = slices.Insert(e.rounds, i, rd)
	e.doneAt = now
	since := now.Add(-m.window)
	n := 0
	for n < len(e.rounds) && e.rounds[n].at.Before(since) {
		n++
	}
	e.rounds = slices.Delete(e.rounds, 0, n)
}

// serverPingView is one server in the `ping` map of GET /api/servers/status
// and of the live topic serverPing.
type serverPingView struct {
	Kind string `json:"kind"`
	Port int    `json:"port,omitempty"`
	// ViaRelayID / ViaRelayName (v0.31.2): the 主中转 measured through
	// (kind via), or the one that is why nothing is measured (kind none).
	ViaRelayID   *int64          `json:"viaRelayId,omitempty"`
	ViaRelayName string          `json:"viaRelayName,omitempty"`
	Every        int             `json:"every"`  // seconds between scheduled rounds
	Window       int             `json:"window"` // seconds of history in rounds
	MS           *int            `json:"ms"`     // newest round, null = no answer / no round
	Loss         *float64        `json:"loss"`   // percent over the rounds, null = nothing sent
	Rounds       []pingRoundView `json:"rounds"` // oldest first
	Error        string          `json:"error,omitempty"`
	// NextAt: the next scheduled round (omitted for kind none, and before
	// the schedule is set up).
	NextAt *time.Time `json:"nextAt,omitempty"`
	// Measuring: a round for this server is in flight.
	Measuring bool `json:"measuring,omitempty"`
}

type pingRoundView struct {
	At    time.Time `json:"at"`
	MS    *int      `json:"ms"`
	Sent  int       `json:"sent"`
	Lost  int       `json:"lost"`
	Error string    `json:"error,omitempty"`
	// RelayMS (kind via): home → relay part of MS, omitted when unknown
	RelayMS *int `json:"relayMs,omitempty"`
	Manual  bool `json:"manual,omitempty"` // 立即测
}

// view is r's ping entry: its current target and its rounds within window
// (rounds of an earlier target are left out).
func (m *pingMon) view(r model.Relay, all map[int64]model.Relay) serverPingView {
	t := pingTarget(r, all)
	m.mu.Lock()
	defer m.mu.Unlock()
	v := serverPingView{Kind: t.kind, Port: t.port, Every: int(m.every / time.Second), Window: int(m.window / time.Second),
		Rounds: []pingRoundView{}, Error: t.reason}
	if t.viaID != 0 {
		id := t.viaID
		v.ViaRelayID, v.ViaRelayName = &id, t.viaName
	}
	if t.kind == pingKindNone {
		v.Port = 0
		return v
	}
	if !m.next.IsZero() {
		next := m.next.UTC()
		v.NextAt = &next
	}
	_, v.Measuring = m.inflight[r.ID]
	since := m.now().Add(-m.window)
	e := m.ent[r.ID]
	if e == nil || e.key != t.key() {
		return v
	}
	sent, lost := 0, 0
	for _, rd := range e.rounds {
		if rd.at.Before(since) {
			continue
		}
		rv := pingRoundView{At: rd.at.UTC(), Sent: rd.sent, Lost: rd.lost, Error: rd.err, Manual: rd.manual}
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

// views is the `ping` map: every eligible server of rls (only != nil: those
// in only).
func (m *pingMon) views(rls []model.Relay, only map[int64]bool) map[string]serverPingView {
	all := pingIndex(rls)
	out := map[string]serverPingView{}
	for _, rl := range rls {
		if pingEligible(rl) && (only == nil || only[rl.ID]) {
			out[fmt.Sprint(rl.ID)] = m.view(rl, all)
		}
	}
	return out
}

// pingPayload is the live topic serverPing: the `ping` map of GET
// /api/servers/status.
type pingPayload struct {
	Ping map[string]serverPingView `json:"ping"`
}

func (s *Server) pingPayload(ctx context.Context) pingPayload {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return pingPayload{Ping: map[string]serverPingView{}}
	}
	return pingPayload{Ping: s.ping.views(rls, nil)}
}

// publishPingIfChanged pushes the topic serverPing when it differs from the
// last push. Reads SQLite (the servers) only when someone is subscribed.
// Callers run concurrently (the loop, rounds, the settings handler): build
// + compare + publish is serialized so the last frame is the newest.
func (s *Server) publishPingIfChanged(ctx context.Context) {
	if !s.live.subscribed(topicServerPing) || ctx.Err() != nil {
		return
	}
	m := s.ping
	m.pubMu.Lock()
	defer m.pubMu.Unlock()
	p := s.pingPayload(ctx)
	b, _ := json.Marshal(p)
	hs := fnv.New64a()
	_, _ = hs.Write(b)
	if sum := hs.Sum64(); sum != m.pubHash {
		m.pubHash = sum
		s.live.publish(topicServerPing, func() any { return p })
	}
}

// handleServerPingNow is POST /api/servers/ping {"ids":[…]} (立即测; no ids
// = every server): one manual round now for the servers not measured in
// the last few seconds and not being measured; it waits for them (at most
// manualWait) and returns their `ping` entries. Unknown ids are ignored.
func (s *Server) handleServerPingNow(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []int64 `json:"ids"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &b); err != nil {
			writeError(w, http.StatusBadRequest, "JSON 格式错误："+err.Error())
			return
		}
	}
	var only map[int64]bool
	if len(b.IDs) > 0 {
		only = map[int64]bool{}
		for _, id := range b.IDs {
			only[id] = true
		}
	}
	m := s.ping
	// the round outlives the request: a closed tab still gets its result
	base := m.baseCtx()
	p, waits := s.pingStart(base, only, true, m.now())
	if p != nil {
		go s.pingExec(base, p)
	}
	t := time.NewTimer(m.manualWait)
	defer t.Stop()
wait:
	for _, ch := range waits {
		select {
		case <-ch:
		case <-t.C:
			break wait
		case <-r.Context().Done():
			return
		}
	}
	rls, err := s.st.ListRelays(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pingPayload{Ping: m.views(rls, only)})
}

// handleServerPingSettings is GET /api/servers/ping/settings.
func (s *Server) handleServerPingSettings(w http.ResponseWriter, r *http.Request) {
	c, err := s.st.GetServerPing(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// handleSetServerPingSettings is PUT /api/servers/ping/settings
// {"everyMin":30|60}: saved, the schedule moves (setEvery) and the topic
// serverPing is pushed.
func (s *Server) handleSetServerPingSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		EveryMin *int `json:"everyMin"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if b.EveryMin == nil {
		writeError(w, http.StatusBadRequest, "缺少 everyMin")
		return
	}
	if !store.ValidServerPingEvery(*b.EveryMin) {
		writeError(w, http.StatusBadRequest, "测延迟的间隔只能是每 30 分钟或每 1 小时（everyMin 30 或 60）")
		return
	}
	c := store.ServerPingSettings{EveryMin: *b.EveryMin}
	if err := s.st.SetServerPing(ctxNoCancel(r), c); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.ping.setEvery(time.Duration(c.EveryMin) * time.Minute)
	s.publishPingIfChanged(ctxNoCancel(r))
	writeJSON(w, http.StatusOK, c)
}
