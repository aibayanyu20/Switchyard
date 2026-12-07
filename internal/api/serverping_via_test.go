package api

// v0.31.2 经中转测延迟: an exit with a 主中转 is measured home → relay →
// exit over the relay's 实时状态 SSH connection, never directly from home.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// fakeFwd is a relay.Forwarder answering from a script, per call.
type fakeFwd struct {
	mu    sync.Mutex
	addrs []string
	leg   time.Duration
	legE  error
	res   []probeResult // DialTCP results (d = how long it takes)
	block chan struct{} // DialTCP waits for it (nil = no wait)
	cur   atomic.Int32
	peak  atomic.Int32
	trips atomic.Int32 // RoundTrip calls
}

type nopConn struct{ net.Conn }

func (nopConn) Close() error { return nil }

func (f *fakeFwd) RoundTrip(context.Context) (time.Duration, error) {
	f.trips.Add(1)
	return f.leg, f.legE
}

func (f *fakeFwd) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	n := f.cur.Add(1)
	defer f.cur.Add(-1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	f.mu.Lock()
	f.addrs = append(f.addrs, addr)
	var r probeResult
	if len(f.res) > 0 {
		r = f.res[0]
		f.res = f.res[1:]
	}
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.d > 0 {
		select {
		case <-time.After(r.d):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return nopConn{}, nil
}

func (f *fakeFwd) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.addrs...)
}

func TestPingMeasureVia(t *testing.T) {
	ms := time.Millisecond
	at := time.Unix(1_800_000_000, 0)
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	prohibited := fmt.Errorf("%w (open failed)", relay.ErrForwardProhibited)
	cases := []struct {
		name              string
		leg               time.Duration
		legE              error
		res               []probeResult
		ms, relayMs       int
		sent, lost, calls int
		err               string
	}{
		// ms is the channel open (home → relay → exit), relayMs the keepalive alone
		{"3 answers", 100 * ms, nil, []probeResult{{20 * ms, nil}, {20 * ms, nil}, {20 * ms, nil}}, 20, 100, 3, 0, 3, ""},
		{"refused at the exit = answered", 100 * ms, nil, []probeResult{{1, refused}, {1, refused}, {1, refused}}, 1, 100, 3, 0, 3, pingErrRefused},
		// the first timeout ends the round: the relay keeps a timed-out open pending for minutes
		{"timeout at the exit = lost, no more tries", 100 * ms, nil, []probeResult{{20 * ms, nil}, {time.Hour, nil}, {20 * ms, nil}}, 20, 100, 2, 1, 2, pingErrTimeout},
		{"forwarding not allowed: skipped, no more tries", 100 * ms, nil, []probeResult{{0, prohibited}}, -1, 100, 0, 0, 1, pingErrViaProhibited},
		{"relay does not answer: lost, no channel", 0, errors.New("keepalive timed out"), nil, -1, -1, 1, 1, 0, pingErrViaRelay},
		// the session lending the connection ended: not counted
		{"connection closed at the keepalive: skipped", 0, relay.ErrForwardClosed, nil, -1, -1, 0, 0, 0, pingErrViaClosed},
		{"connection closed after one answer: that one counts", 100 * ms, nil, []probeResult{{20 * ms, nil}, {0, relay.ErrForwardClosed}}, 20, 100, 1, 0, 2, ""},
		{"connection closed at once: skipped", 100 * ms, nil, []probeResult{{0, relay.ErrForwardClosed}}, -1, 100, 0, 0, 1, pingErrViaClosed},
		{"too many pending opens: skipped", 100 * ms, nil, []probeResult{{0, relay.ErrForwardBusy}}, -1, 100, 0, 0, 1, pingErrViaBusy},
	}
	for _, c := range cases {
		f := &fakeFwd{leg: c.leg, legE: c.legE, res: c.res}
		m := testPingMon(&fakeProbe{})
		m.timeout = 300 * ms
		m.fwd = func(id int64) (relay.Forwarder, bool, string) {
			if id != 4 {
				t.Errorf("relay %d", id)
			}
			return f, false, ""
		}
		rd := m.measureVia(context.Background(), 4, "nat-us-28tz.aproxy.top", 26727, at)
		// the times are real (the fake sleeps): compare loosely
		okMS := (c.ms < 0 && rd.ms == -1) || (c.ms >= 0 && rd.ms >= c.ms && rd.ms < c.ms+80)
		if !okMS || rd.relayMs != c.relayMs || rd.sent != c.sent || rd.lost != c.lost || rd.err != c.err || len(f.calls()) != c.calls {
			t.Errorf("%s: got %+v after %v", c.name, rd, f.calls())
		}
		// keepalives one after the other, the first failure ends them
		want := int32(3)
		if c.legE != nil {
			want = 1
		}
		if f.trips.Load() != want {
			t.Errorf("%s: %d keepalives", c.name, f.trips.Load())
		}
		for _, a := range f.calls() {
			if a != "nat-us-28tz.aproxy.top:26727" {
				t.Errorf("%s: dialled %s", c.name, a)
			}
		}
	}

	// no connection to the relay: skipped with the session's error, nothing dialled
	m := testPingMon(&fakeProbe{})
	m.fwd = func(int64) (relay.Forwarder, bool, string) {
		return nil, false, "登录失败：用户名或密码/私钥不正确"
	}
	rd := m.measureVia(context.Background(), 4, "h", 1, at)
	if rd.sent != 0 || rd.lost != 0 || rd.ms != -1 || rd.err != "这一轮没测，连不上中转机：登录失败：用户名或密码/私钥不正确" {
		t.Fatalf("no session %+v", rd)
	}
	// v0.33: no session at all (nobody has the page open) and no 状态上报
	m.fwd = func(int64) (relay.Forwarder, bool, string) { return nil, false, "" }
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 0 || rd.err != pingErrViaNoAgent {
		t.Fatalf("no session %+v", rd)
	}
	// … the relay has a report token but sent nothing lately
	m.reportCfg[4] = true
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 0 || rd.err != pingErrViaAgentSilent {
		t.Fatalf("silent agent %+v", rd)
	}
	delete(m.reportCfg, 4)
	// a session still connecting when viaWait ends
	m.viaWait = 20 * ms
	m.viaPoll = 5 * ms
	m.fwd = func(int64) (relay.Forwarder, bool, string) { return nil, true, "" }
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 0 || rd.err != pingErrViaNoConn {
		t.Fatalf("still connecting %+v", rd)
	}
	m.viaWait = pingViaWait
	// a session that is connecting is waited for (up to viaWait)
	f := &fakeFwd{leg: ms}
	var asked atomic.Int32
	m.viaPoll = 5 * ms
	m.fwd = func(int64) (relay.Forwarder, bool, string) {
		if asked.Add(1) < 4 {
			return nil, true, ""
		}
		return f, false, ""
	}
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 3 || rd.lost != 0 || asked.Load() != 4 {
		t.Fatalf("waited %+v asked %d", rd, asked.Load())
	}
	m.viaWait = 20 * ms
	asked.Store(-1000)
	start := time.Now()
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("wait not bounded %+v", rd)
	}
}

// pingRelayEnv: an exit 美国动态家宽 (NAT, TCP 26727) whose 主中转 is a
// deployed relay with a saved login, plus a plain exit.
func pingRelayEnv(t *testing.T, e *testEnv) (exit, rl, plain model.Relay) {
	t.Helper()
	rl = mkPingServer(t, e, "搬瓦工美国加州", "198.51.100.4", func(r *model.Relay) {
		r.Inbounds, r.RoleRelay, r.ListenPort = nil, true, 34127
		r.Credentials = []byte("x")
	})
	exit = mkPingServer(t, e, "美国动态家宽", "nat-us-28tz.aproxy.top", func(r *model.Relay) {
		r.ViaRelayID = &rl.ID
		r.NATPorts = []model.NATPort{{Public: 26727, Local: 443}}
	})
	plain = mkPingServer(t, e, "plain", "203.0.113.9", nil)
	return exit, rl, plain
}

func TestServerPingViaRoundAndAPI(t *testing.T) {
	e, clk := newPingEnv(t)
	f := &fakeProbe{}
	e.srv.ping.probe = f.probe
	exit, rl, plain := pingRelayEnv(t, e)
	fw := &fakeFwd{leg: 90 * time.Millisecond, res: []probeResult{{30 * time.Millisecond, nil}, {30 * time.Millisecond, nil}, {30 * time.Millisecond, nil}}}
	var asked []int64
	var mu sync.Mutex
	e.srv.ping.fwd = func(id int64) (relay.Forwarder, bool, string) {
		mu.Lock()
		asked = append(asked, id)
		mu.Unlock()
		return fw, false, ""
	}
	e.srv.pingRound(context.Background())
	// home dials only the relay and the plain exit; the via exit goes through the relay
	for _, c := range f.calls {
		if c != "198.51.100.4:34127|relay" && c != "203.0.113.9:443|inbound" {
			t.Fatalf("dialled from home: %s", c)
		}
	}
	if f.count() != 6 || len(fw.calls()) != 3 || fw.calls()[0] != "nat-us-28tz.aproxy.top:26727" {
		t.Fatalf("home %v relay %v", f.calls, fw.calls())
	}
	mu.Lock()
	if len(asked) != 1 || asked[0] != rl.ID {
		t.Fatalf("asked %v", asked)
	}
	mu.Unlock()

	var out struct {
		Ping map[string]map[string]json.RawMessage `json:"ping"`
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &out)
	pe := out.Ping[itoa(exit.ID)]
	if string(pe["kind"]) != `"via"` || string(pe["port"]) != "26727" || string(pe["viaRelayId"]) != itoa(rl.ID) ||
		string(pe["viaRelayName"]) != `"搬瓦工美国加州"` {
		t.Fatalf("via entry %v", pe)
	}
	var rounds []pingRoundView
	_ = json.Unmarshal(pe["rounds"], &rounds)
	if len(rounds) != 1 || rounds[0].RelayMS == nil || *rounds[0].RelayMS != 90 || rounds[0].MS == nil || *rounds[0].MS < 30 ||
		rounds[0].Sent != 3 || rounds[0].Lost != 0 || !rounds[0].At.Equal(clk.now()) {
		t.Fatalf("via rounds %s", pe["rounds"])
	}
	// direct kinds: no via fields, no relayMs
	pp := out.Ping[itoa(plain.ID)]
	if pp["viaRelayId"] != nil || pp["viaRelayName"] != nil || string(pp["kind"]) != `"inbound"` {
		t.Fatalf("plain %v", pp)
	}
	var pr []map[string]json.RawMessage
	_ = json.Unmarshal(pp["rounds"], &pr)
	if len(pr) != 1 || pr[0]["relayMs"] != nil {
		t.Fatalf("plain rounds %s", pp["rounds"])
	}

	// forwarding not allowed on the relay: a skipped round (no loss)
	fw.mu.Lock()
	fw.res = []probeResult{{0, fmt.Errorf("%w", relay.ErrForwardProhibited)}}
	fw.mu.Unlock()
	clk.add(30 * time.Second)
	e.srv.pingRound(context.Background())
	var v struct {
		Ping map[string]serverPingView `json:"ping"`
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &v)
	ve := v.Ping[itoa(exit.ID)]
	if len(ve.Rounds) != 2 || ve.Rounds[1].Sent != 0 || ve.Rounds[1].Lost != 0 || ve.Error != pingErrViaProhibited || ve.MS != nil ||
		ve.Loss == nil || *ve.Loss != 0 {
		t.Fatalf("prohibited view %+v", ve)
	}

	// the relay loses its login: kind none with the reason, never dialled from home
	r, _ := e.st.GetRelay(context.Background(), rl.ID)
	r.Credentials = nil
	if _, err := e.st.UpdateRelay(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	n := f.count()
	clk.add(30 * time.Second)
	e.srv.pingRound(context.Background())
	for _, c := range f.calls[n:] {
		if c != "198.51.100.4:34127|relay" && c != "203.0.113.9:443|inbound" {
			t.Fatalf("dialled from home: %s", c)
		}
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &v)
	if ve = v.Ping[itoa(exit.ID)]; ve.Kind != pingKindNone || ve.Error != pingReasonViaNoLogin("搬瓦工美国加州") ||
		ve.ViaRelayID == nil || *ve.ViaRelayID != rl.ID || len(ve.Rounds) != 0 {
		t.Fatalf("no login view %+v", ve)
	}
}

// At most viaPerRelay channels through one relay at once, whatever the
// overall cap.
func TestServerPingViaPerRelayCap(t *testing.T) {
	e, _ := newPingEnv(t)
	e.srv.ping.probe = (&fakeProbe{}).probe
	rl := mkPingServer(t, e, "relay", "198.51.100.4", func(r *model.Relay) {
		r.Inbounds, r.RoleRelay, r.ListenPort = nil, true, 34127
		r.Credentials = []byte("x")
	})
	for i := range 6 {
		mkPingServer(t, e, fmt.Sprintf("exit%d", i), fmt.Sprintf("203.0.113.%d", i+1), func(r *model.Relay) { r.ViaRelayID = &rl.ID })
	}
	block := make(chan struct{})
	fw := &fakeFwd{leg: time.Millisecond, block: block}
	e.srv.ping.fwd = func(int64) (relay.Forwarder, bool, string) { return fw, false, "" }
	done := make(chan struct{})
	go func() { e.srv.pingRound(context.Background()); close(done) }()
	statusWait(t, "2 channels", func() bool { return fw.cur.Load() == pingViaPerRelay })
	time.Sleep(40 * time.Millisecond)
	if p := fw.peak.Load(); p != pingViaPerRelay {
		t.Fatalf("peak %d", p)
	}
	close(block)
	<-done
	if n := len(fw.calls()); n != 18 {
		t.Fatalf("calls %d", n)
	}
}

// fwdExec is a 实时状态 session whose connection is also a Forwarder.
type fwdExec struct {
	*statusExec
	*fakeFwd
}

func (x fwdExec) Close() error { return x.statusExec.Close() }

type fwdDialer struct{ x fwdExec }

func (d fwdDialer) Dial(context.Context, relay.Target, relay.Credentials, string) (relay.Executor, string, error) {
	return d.x, apiTestFP, nil
}

// End to end: the relay's 实时状态 session (the SSH fallback, while the page
// is watched) lends its connection while it is up, the ping round uses it,
// and it is taken back when the session ends.
func TestServerPingViaUsesStatusSession(t *testing.T) {
	e, clk := newPingEnv(t)
	e.srv.ping.probe = (&fakeProbe{}).probe
	x := fwdExec{statusExec: &statusExec{lines: make(chan string, 4)}, fakeFwd: &fakeFwd{leg: 50 * time.Millisecond}}
	e.srv.dialer = fwdDialer{x: x}
	st := e.srv.stat
	st.tick = 10 * time.Millisecond
	st.subscribed = func() bool { return true }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunServerStatus(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	runPing(t, e)

	// a sealed login so the worker can open it
	sealed, err := e.srv.sealer.Seal(relay.Credentials{Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	rl := mkPingServer(t, e, "relay", "198.51.100.4", func(r *model.Relay) {
		r.Inbounds, r.RoleRelay, r.ListenPort = nil, true, 34127
		r.Credentials, r.HostKeyFingerprint = sealed, apiTestFP
	})
	exit := mkPingServer(t, e, "exit", "203.0.113.7", func(r *model.Relay) { r.ViaRelayID = &rl.ID })

	// the session starts by itself; the first round runs pingStartDelay
	// after start and goes through it
	statusWait(t, "session up", func() bool { f, _, _ := st.forwarder(rl.ID); return f != nil })
	clk.add(pingStartDelay)
	statusWait(t, "via round", func() bool {
		e.srv.ping.mu.Lock()
		defer e.srv.ping.mu.Unlock()
		en := e.srv.ping.ent[exit.ID]
		return en != nil && len(en.rounds) > 0
	})
	e.srv.ping.mu.Lock()
	rd := e.srv.ping.ent[exit.ID].rounds[0]
	e.srv.ping.mu.Unlock()
	if rd.sent != 3 || rd.lost != 0 || rd.relayMs != 50 || len(x.fakeFwd.calls()) != 3 || x.fakeFwd.calls()[0] != "203.0.113.7:443" {
		t.Fatalf("round %+v calls %v", rd, x.fakeFwd.calls())
	}
	// the monitor stops: the session closes and the connection is taken back
	cancel()
	<-done
	if f, _, _ := st.forwarder(rl.ID); f != nil {
		t.Fatal("kept after the session ended")
	}
}

// ---- the real thing: direct-tcpip over an in-process SSH server ----

// fwdSSHServer is an SSH server (password "pw") whose direct-tcpip opens
// are answered by forward.
func fwdSSHServer(t *testing.T, forward func(addr string) (net.Conn, *ssh.OpenChannelError)) (relay.Target, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(key)
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) != "pw" {
			return nil, errors.New("no")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs) // keepalive@openssh.com: answered (false)
				for nc := range chans {
					if nc.ChannelType() != "direct-tcpip" {
						_ = nc.Reject(ssh.UnknownChannelType, "no")
						continue
					}
					var d struct {
						Host  string
						Port  uint32
						OHost string
						OPort uint32
					}
					_ = ssh.Unmarshal(nc.ExtraData(), &d)
					go func() {
						out, oe := forward(net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))))
						if oe != nil {
							_ = nc.Reject(oe.Reason, oe.Message)
							return
						}
						ch, rs, err := nc.Accept()
						if err != nil {
							out.Close()
							return
						}
						go ssh.DiscardRequests(rs)
						go func() { _, _ = io.Copy(out, ch); out.Close() }()
						_, _ = io.Copy(ch, out)
						ch.Close()
					}()
				}
			}()
		}
	}()
	host, p, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(p)
	return relay.Target{Host: host, Port: port, User: "root", AuthType: model.RelayAuthPassword}, ssh.FingerprintSHA256(signer.PublicKey())
}

func TestPingViaDirectTCPIP(t *testing.T) {
	exitLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exitLn.Close()
	go func() {
		for {
			c, err := exitLn.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	var mu sync.Mutex
	var mode string
	var asked []string
	tg, fp := fwdSSHServer(t, func(addr string) (net.Conn, *ssh.OpenChannelError) {
		mu.Lock()
		md := mode
		asked = append(asked, addr)
		mu.Unlock()
		switch md {
		case "prohibited":
			return nil, &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "administratively prohibited: open failed"}
		case "refused":
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection refused"}
		case "timeout":
			time.Sleep(3 * time.Second)
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection timed out"}
		}
		c, err := net.Dial("tcp", exitLn.Addr().String())
		if err != nil {
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: err.Error()}
		}
		return c, nil
	})
	pd := relay.NewSSHDialer().(relay.PlainDialer)
	ex, _, err := pd.DialPlain(context.Background(), tg, relay.Credentials{Password: "pw"}, fp)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	fw, ok := ex.(relay.Forwarder)
	if !ok {
		t.Fatal("the SSH executor is not a Forwarder")
	}
	m := testPingMon(&fakeProbe{})
	m.timeout = 500 * time.Millisecond
	m.fwd = func(int64) (relay.Forwarder, bool, string) { return fw, false, "" }
	at := time.Unix(1_800_000_000, 0)
	set := func(s string) { mu.Lock(); mode = s; asked = nil; mu.Unlock() }

	set("ok")
	rd := m.measureVia(context.Background(), 4, "exit.example", 26727, at)
	if rd.sent != 3 || rd.lost != 0 || rd.ms < 1 || rd.relayMs < 1 || rd.err != "" {
		t.Fatalf("success %+v", rd)
	}
	mu.Lock()
	if len(asked) != 3 || asked[0] != "exit.example:26727" {
		t.Fatalf("relay asked %v", asked)
	}
	mu.Unlock()

	set("refused")
	if rd = m.measureVia(context.Background(), 4, "exit.example", 26727, at); rd.sent != 3 || rd.lost != 0 || rd.ms < 1 || rd.err != pingErrRefused {
		t.Fatalf("refused %+v", rd)
	}

	set("prohibited")
	if rd = m.measureVia(context.Background(), 4, "exit.example", 26727, at); rd.sent != 0 || rd.lost != 0 || rd.ms != -1 || rd.err != pingErrViaProhibited || rd.relayMs < 1 {
		t.Fatalf("prohibited %+v", rd)
	}

	set("timeout")
	start := time.Now()
	if rd = m.measureVia(context.Background(), 4, "exit.example", 26727, at); rd.sent != 1 || rd.lost != 1 || rd.ms != -1 || rd.err != pingErrTimeout {
		t.Fatalf("timeout %+v", rd)
	}
	mu.Lock()
	if len(asked) != 1 {
		t.Fatalf("opens after a timeout %v", asked)
	}
	mu.Unlock()
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("timeouts took %v", el)
	}
	// the connection still works after timed-out opens
	set("ok")
	if rd = m.measureVia(context.Background(), 4, "exit.example", 26727, at); rd.lost != 0 || rd.err != "" {
		t.Fatalf("after timeouts %+v", rd)
	}
	// the session ends (the panel closes the connection): skipped, not lost
	ex.Close()
	if rd = m.measureVia(context.Background(), 4, "exit.example", 26727, at); rd.sent != 0 || rd.lost != 0 || rd.err != pingErrViaClosed {
		t.Fatalf("closed %+v", rd)
	}
}

// The session that lent the connection ends during a round (the lease
// ended, a restart): the failed attempts are not loss.
func TestPingViaSessionEndsMidRound(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	m := testPingMon(&fakeProbe{})
	m.timeout = 300 * time.Millisecond
	f := &fakeFwd{leg: time.Millisecond, res: []probeResult{{0, nil}, {0, errors.New("ssh: unexpected packet in response to channel open: <nil>")}}}
	// lent for the round's start only (relayConn asks once, connGone again
	// after a failure)
	var asked atomic.Int32
	m.fwd = func(int64) (relay.Forwarder, bool, string) {
		if asked.Add(1) == 1 {
			return f, false, ""
		}
		return nil, false, ""
	}
	rd := m.measureVia(context.Background(), 4, "h", 1, at)
	if rd.sent != 1 || rd.lost != 0 || rd.err != "" || len(f.calls()) != 2 {
		t.Fatalf("partial %+v %v", rd, f.calls())
	}
	// taken back before anything answered: a skipped round
	f2 := &fakeFwd{leg: time.Millisecond, res: []probeResult{{0, errors.New("boom")}}}
	m.fwd = func(int64) (relay.Forwarder, bool, string) {
		if len(f2.calls()) == 0 {
			return f2, false, ""
		}
		return nil, false, ""
	}
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 0 || rd.lost != 0 || rd.err != pingErrViaClosed {
		t.Fatalf("skipped %+v", rd)
	}
	// the same connection still lent: a real failure
	f3 := &fakeFwd{leg: time.Millisecond, res: []probeResult{{0, errors.New("boom")}, {0, errors.New("boom")}, {0, errors.New("boom")}}}
	m.fwd = func(int64) (relay.Forwarder, bool, string) { return f3, false, "" }
	if rd = m.measureVia(context.Background(), 4, "h", 1, at); rd.sent != 3 || rd.lost != 3 || rd.err != pingErrOther {
		t.Fatalf("lost %+v", rd)
	}
}

// Exits behind a relay never hold the shared slots while they wait for the
// relay's session, and the relay leg is measured once per relay per round.
func TestServerPingViaNoStarvation(t *testing.T) {
	e, _ := newPingEnv(t)
	f := &fakeProbe{}
	e.srv.ping.probe = f.probe
	e.srv.ping.parallel = 1
	e.srv.ping.viaWait = 3 * time.Second
	e.srv.ping.viaPoll = 5 * time.Millisecond
	rl := mkPingServer(t, e, "relay", "198.51.100.4", func(r *model.Relay) {
		r.Inbounds, r.RoleRelay, r.ListenPort = nil, true, 34127
		r.Credentials = []byte("x")
	})
	var exits []model.Relay
	for i := range 4 {
		exits = append(exits, mkPingServer(t, e, fmt.Sprintf("exit%d", i), fmt.Sprintf("203.0.113.%d", i+1), func(r *model.Relay) { r.ViaRelayID = &rl.ID }))
	}
	plain := mkPingServer(t, e, "plain", "203.0.113.99", nil)
	fw := &fakeFwd{leg: time.Millisecond}
	var ready atomic.Bool
	e.srv.ping.fwd = func(int64) (relay.Forwarder, bool, string) {
		if ready.Load() {
			return fw, false, ""
		}
		return nil, true, "" // the session is still connecting
	}
	done := make(chan struct{})
	start := time.Now()
	go func() { e.srv.pingRound(context.Background()); close(done) }()
	// the direct servers are measured while the relay's session connects
	statusWait(t, "plain measured", func() bool {
		e.srv.ping.mu.Lock()
		defer e.srv.ping.mu.Unlock()
		return e.srv.ping.ent[plain.ID] != nil && e.srv.ping.ent[rl.ID] != nil
	})
	if el := time.Since(start); el > time.Second {
		t.Fatalf("direct servers waited %v for the relay", el)
	}
	ready.Store(true)
	<-done
	// one keepalive series for the relay, shared by its 4 exits
	if n := fw.trips.Load(); n != pingAttempts {
		t.Fatalf("keepalives %d", n)
	}
	if n := len(fw.calls()); n != 4*pingAttempts {
		t.Fatalf("opens %d", n)
	}
	e.srv.ping.mu.Lock()
	defer e.srv.ping.mu.Unlock()
	for _, x := range exits {
		en := e.srv.ping.ent[x.ID]
		if en == nil || len(en.rounds) != 1 || en.rounds[0].sent != pingAttempts || en.rounds[0].relayMs != 1 {
			t.Fatalf("exit %d: %+v", x.ID, en)
		}
	}
}

func TestStatusForwarder(t *testing.T) {
	m := newStatusMon()
	if f, waiting, _ := m.forwarder(1); f != nil || waiting {
		t.Fatal("monitor not running: nothing to wait for")
	}
	m.running.Store(true)
	if _, waiting, _ := m.forwarder(1); waiting {
		t.Fatal("nobody watches: no session starts")
	}
	m.subscribed = func() bool { return true }
	if _, waiting, _ := m.forwarder(1); waiting {
		t.Fatal("not known to be eligible for SSH (no reconcile yet): no session starts")
	}
	m.elig[1] = true
	if _, waiting, _ := m.forwarder(1); !waiting {
		t.Fatal("monitor running and watched: the session is about to start")
	}
	m.elig[1] = false
	m.hashed[1] = true
	if _, waiting, _ := m.forwarder(1); waiting {
		t.Fatal("reports only, no SSH login: no session starts")
	}
	m.elig[1] = true
	fw := &fakeFwd{}
	m.ent[1] = &statusEntry{gen: 2, running: true, waiting: true}
	if f, waiting, _ := m.forwarder(1); f != nil || !waiting {
		t.Fatal("connecting")
	}
	m.setFwd(1, 1, fw) // an old worker
	if f, _, _ := m.forwarder(1); f != nil {
		t.Fatal("an old worker's connection")
	}
	m.setFwd(1, 2, fw)
	if f, _, _ := m.forwarder(1); f != fw {
		t.Fatal("lent connection")
	}
	m.setFwd(1, 2, nil)
	m.fail(1, 2, "连接超时", false)
	if f, waiting, msg := m.forwarder(1); f != nil || waiting || msg != "连接超时" {
		t.Fatal("after an error")
	}
	m.setFwd(1, 2, fw)
	m.stopped(1)
	if f, waiting, msg := m.forwarder(1); f != nil || waiting || msg != "" {
		t.Fatal("kept after the worker stopped (a stopped session's error is old news)")
	}
	// a refused login holds: its error stays the reason
	m.fail(1, 2, "登录失败", true)
	if _, _, msg := m.forwarder(1); msg != "登录失败" {
		t.Fatal("refused login")
	}
}

// slowLegFwd answers keepalives after a moment, one at a time (like
// x/crypto's global request lock).
type slowLegFwd struct {
	*fakeFwd
	mu sync.Mutex
}

func (f *slowLegFwd) RoundTrip(ctx context.Context) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	return f.fakeFwd.RoundTrip(ctx)
}

// Overlapping rounds (a scheduled one and 立即测, two 立即测 clicks) share
// one relay leg: the keepalives are not sent twice on the same connection,
// where the second round would time the first one's wait too.
func TestPingViaRelayLegShared(t *testing.T) {
	f := &slowLegFwd{fakeFwd: &fakeFwd{leg: 50 * time.Millisecond}}
	var cur atomic.Value
	cur.Store(relay.Forwarder(f))
	m := testPingMon(&fakeProbe{})
	m.fwd = func(int64) (relay.Forwarder, bool, string) { return cur.Load().(relay.Forwarder), false, "" }
	var wg sync.WaitGroup
	legs := make([]viaLeg, 3)
	for i := range legs {
		wg.Add(1)
		go func() { defer wg.Done(); legs[i] = m.viaRelay(context.Background(), 4) }()
	}
	wg.Wait()
	if n := f.trips.Load(); n != 3 {
		t.Fatalf("keepalives %d, want one leg of 3", n)
	}
	for _, l := range legs {
		if l.relayMs != 50 || l.f != relay.Forwarder(f) {
			t.Fatalf("leg %+v", l)
		}
	}
	// a recent leg on the same connection is reused
	if l := m.viaRelay(context.Background(), 4); l.relayMs != 50 || f.trips.Load() != 3 {
		t.Fatalf("recent leg not reused: %+v, %d keepalives", l, f.trips.Load())
	}
	// another relay is measured on its own
	m.viaRelay(context.Background(), 5)
	if n := f.trips.Load(); n != 6 {
		t.Fatalf("other relay: %d keepalives", n)
	}
	// a new connection: measured again
	g := &slowLegFwd{fakeFwd: &fakeFwd{leg: 70 * time.Millisecond}}
	cur.Store(relay.Forwarder(g))
	if l := m.viaRelay(context.Background(), 4); l.relayMs != 70 || g.trips.Load() != 3 {
		t.Fatalf("new connection: %+v, %d keepalives", l, g.trips.Load())
	}
	// an old leg: measured again
	m.viaLegShare = 0
	m.viaRelay(context.Background(), 4)
	if n := g.trips.Load(); n != 6 {
		t.Fatalf("old leg reused: %d keepalives", n)
	}
}
