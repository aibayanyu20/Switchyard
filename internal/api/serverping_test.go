package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"switchyard/internal/model"
)

func pingPtr[T any](v T) *T { return &v }

func TestPingTarget(t *testing.T) {
	dep := pingPtr(time.Unix(1_800_000_000, 0))
	vless := model.InboundSpec{Key: "vless", Protocol: "vless", Port: 443}
	hy2 := model.InboundSpec{Key: "hy2", Protocol: "hysteria2", Port: 8443}
	tuic := model.InboundSpec{Key: "tuic", Protocol: "tuic", Port: 9443}
	via := int64(4)
	cases := []struct {
		name               string
		r                  model.Relay
		kind, host, reason string
		port               int
	}{
		{"relay deployed, NAT mapping", model.Relay{Host: "203.0.113.1", SSHPort: 22, RoleRelay: true, ListenPort: 34127, DeployedAt: dep,
			NATPorts: []model.NATPort{{Public: 32001, Local: 34127}}}, pingKindRelay, "203.0.113.1", "", 32001},
		{"relay + exit: relay first", model.Relay{Host: "203.0.113.1", RoleRelay: true, ListenPort: 34127, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindRelay, "203.0.113.1", "", 34127},
		{"exit deployed with vless", model.Relay{Host: "203.0.113.2", SSHPort: 22, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindInbound, "203.0.113.2", "", 443},
		{"first TCP inbound in order", model.Relay{Host: "203.0.113.2", DeployedAt: dep,
			Inbounds: []model.InboundSpec{hy2, {Key: "t", Protocol: "trojan", Port: 2083}, vless}}, pingKindInbound, "203.0.113.2", "", 2083},
		{"exit NAT port", model.Relay{Host: "203.0.113.2", DeployedAt: dep, Inbounds: []model.InboundSpec{vless},
			NATPorts: []model.NATPort{{Public: 20443, Local: 443}}}, pingKindInbound, "203.0.113.2", "", 20443},
		{"serverAddress preferred", model.Relay{Host: "203.0.113.3", ServerAddress: "198.51.100.3", DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindInbound, "198.51.100.3", "", 443},
		{"UDP only: ssh", model.Relay{Host: "203.0.113.4", SSHPort: 2222, DeployedAt: dep,
			Inbounds: []model.InboundSpec{hy2, tuic}}, pingKindSSH, "203.0.113.4", "", 2222},
		{"ssh uses Host, not serverAddress", model.Relay{Host: "203.0.113.4", ServerAddress: "198.51.100.4", SSHPort: 22,
			Inbounds: []model.InboundSpec{vless}}, pingKindSSH, "203.0.113.4", "", 22},
		{"never deployed: ssh", model.Relay{Host: "srv.example.com", Inbounds: []model.InboundSpec{vless}}, pingKindSSH, "srv.example.com", "", 22},
		{"UDP only, ssh via another server: none", model.Relay{Host: "203.0.113.5", SSHPort: 22, SSHViaID: &via, DeployedAt: dep,
			Inbounds: []model.InboundSpec{hy2}}, pingKindNone, "", pingReasonNone, 0},
		{"IPv6 literal", model.Relay{Host: "[2001:db8::1]", DeployedAt: dep, Inbounds: []model.InboundSpec{vless}}, pingKindInbound, "2001:db8::1", "", 443},
		{"never deployed, ssh via another server: none (not UDP text)", model.Relay{Host: "203.0.113.6", SSHViaID: &via,
			Inbounds: []model.InboundSpec{vless}}, pingKindNone, "", pingReasonUndeployed, 0},
		{"private host behind sshVia: never dialled", model.Relay{Host: "10.0.0.5", SSHViaID: &via, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindNone, "", pingReasonPrivate, 0},
		{"CGNAT host behind sshVia", model.Relay{Host: "100.100.1.2", SSHViaID: &via, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindNone, "", pingReasonPrivate, 0},
		{"IPv6 ULA host behind sshVia, relay", model.Relay{Host: "[fd00::5]", SSHViaID: &via, RoleRelay: true, ListenPort: 34127, DeployedAt: dep},
			pingKindNone, "", pingReasonPrivate, 0},
		{"private host behind sshVia, public serverAddress: dialled", model.Relay{Host: "10.0.0.5", ServerAddress: "198.51.100.7", SSHViaID: &via, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindInbound, "198.51.100.7", "", 443},
		{"public host behind sshVia: dialled", model.Relay{Host: "203.0.113.8", SSHViaID: &via, DeployedAt: dep,
			Inbounds: []model.InboundSpec{vless}}, pingKindInbound, "203.0.113.8", "", 443},
		{"private host, SSH direct (home LAN machine): ssh", model.Relay{Host: "192.168.1.20", SSHPort: 22},
			pingKindSSH, "192.168.1.20", "", 22},
	}
	for _, c := range cases {
		g := pingTarget(c.r, nil)
		if g.kind != c.kind || g.host != c.host || g.port != c.port || g.reason != c.reason || g.viaID != 0 {
			t.Errorf("%s: got %+v", c.name, g)
		}
	}
}

// v0.31.2: an exit with a 主中转 is measured through it, never from home.
func TestPingTargetVia(t *testing.T) {
	dep := pingPtr(time.Unix(1_800_000_000, 0))
	vless := model.InboundSpec{Key: "vless", Protocol: "vless", Port: 443}
	hy2 := model.InboundSpec{Key: "hy2", Protocol: "hysteria2", Port: 8443}
	relayOK := model.Relay{ID: 4, Name: "搬瓦工美国加州", Host: "198.51.100.4", Enabled: true, RoleRelay: true, ListenPort: 34127,
		DeployedAt: dep, Credentials: []byte("sealed"), HostKeyFingerprint: "SHA256:x"}
	exit := func(edit func(*model.Relay)) model.Relay {
		r := model.Relay{ID: 7, Host: "nat-us-28tz.aproxy.top", SSHPort: 22, DeployedAt: dep, ViaRelayID: pingPtr(int64(4)),
			Inbounds: []model.InboundSpec{hy2, vless}, NATPorts: []model.NATPort{{Public: 26727, Local: 443}}}
		if edit != nil {
			edit(&r)
		}
		return r
	}
	with := func(edit func(*model.Relay)) map[int64]model.Relay {
		v := relayOK
		v.Credentials = slices.Clone(relayOK.Credentials)
		if edit != nil {
			edit(&v)
		}
		return map[int64]model.Relay{4: v}
	}
	cases := []struct {
		name          string
		r             model.Relay
		all           map[int64]model.Relay
		kind, host    string
		port          int
		reason, name2 string
	}{
		{"via: first TCP inbound, NAT public port, relay resolves the name", exit(nil), with(nil),
			pingKindVia, "nat-us-28tz.aproxy.top", 26727, "", "搬瓦工美国加州"},
		{"via: serverAddress, IPv6 brackets trimmed", exit(func(r *model.Relay) { r.ServerAddress = "[2001:db8::7]"; r.NATPorts = nil }), with(nil),
			pingKindVia, "2001:db8::7", 443, "", "搬瓦工美国加州"},
		{"via: private address is fine (the relay dials it)", exit(func(r *model.Relay) { r.Host = "10.0.0.7"; r.SSHViaID = pingPtr(int64(4)) }), with(nil),
			pingKindVia, "10.0.0.7", 26727, "", "搬瓦工美国加州"},
		{"via: extra relays ignored", exit(func(r *model.Relay) { r.ViaExtraIDs = []int64{5, 6} }),
			map[int64]model.Relay{4: relayOK, 5: {ID: 5, Name: "extra"}, 6: {ID: 6, Name: "extra2"}},
			pingKindVia, "nat-us-28tz.aproxy.top", 26727, "", "搬瓦工美国加州"},
		{"relay without SSH credentials", exit(nil), with(func(v *model.Relay) { v.Credentials = nil }),
			pingKindNone, "", 0, pingReasonViaNoLogin("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"relay host key not trusted", exit(nil), with(func(v *model.Relay) { v.HostKeyFingerprint = "" }),
			pingKindNone, "", 0, pingReasonViaNoLogin("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"relay not deployed", exit(nil), with(func(v *model.Relay) { v.DeployedAt = nil }),
			pingKindNone, "", 0, pingReasonViaUndeployed("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"relay without the relay role", exit(nil), with(func(v *model.Relay) { v.RoleRelay = false; v.Inbounds = []model.InboundSpec{vless} }),
			pingKindNone, "", 0, pingReasonViaUndeployed("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"relay disabled", exit(nil), with(func(v *model.Relay) { v.Enabled = false }),
			pingKindNone, "", 0, pingReasonViaOff("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"relay gone", exit(nil), map[int64]model.Relay{},
			pingKindNone, "", 0, pingReasonViaGone, ""},
		{"exit not deployed: no SSH probe from home", exit(func(r *model.Relay) { r.DeployedAt = nil }), with(nil),
			pingKindNone, "", 0, pingReasonViaExitUndeployed("搬瓦工美国加州"), "搬瓦工美国加州"},
		{"exit UDP only: no SSH probe from home", exit(func(r *model.Relay) { r.Inbounds = []model.InboundSpec{hy2} }), with(nil),
			pingKindNone, "", 0, pingReasonViaUDP, "搬瓦工美国加州"},
	}
	for _, c := range cases {
		g := pingTarget(c.r, c.all)
		if g.kind != c.kind || g.host != c.host || g.port != c.port || g.reason != c.reason || g.viaID != 4 || g.viaName != c.name2 {
			t.Errorf("%s: got %+v", c.name, g)
		}
	}
	// v0.31.2 review: a server that is also a deployed relay keeps its relay
	// port (what chains through it dial); one without exit protocols is no
	// exit, the 主中转 does not change what is measured
	both := exit(func(r *model.Relay) { r.RoleRelay, r.ListenPort, r.Host = true, 34200, "203.0.113.8" })
	if g := pingTarget(both, with(nil)); g.kind != pingKindRelay || g.host != "203.0.113.8" || g.port != 34200 || g.viaID != 0 {
		t.Errorf("exit + relay behind a 主中转: %+v", g)
	}
	// not deployed yet: via again (its relay port is not up)
	both.DeployedAt = nil
	if g := pingTarget(both, with(nil)); g.kind != pingKindNone || g.reason != pingReasonViaExitUndeployed("搬瓦工美国加州") {
		t.Errorf("undeployed exit + relay: %+v", g)
	}
	relayOnly := exit(func(r *model.Relay) { r.Inbounds, r.NATPorts, r.Host = nil, nil, "203.0.113.8" })
	if g := pingTarget(relayOnly, with(nil)); g.kind != pingKindSSH || g.host != "203.0.113.8" || g.port != 22 || g.reason != "" || g.viaID != 0 {
		t.Errorf("relay-only record with a 主中转, not deployed as relay: %+v", g)
	}
	relayOnly.RoleRelay, relayOnly.ListenPort = true, 34200
	if g := pingTarget(relayOnly, with(nil)); g.kind != pingKindRelay || g.port != 34200 {
		t.Errorf("deployed relay-only record with a 主中转: %+v", g)
	}

	// the key carries the relay: another 主中转 starts over
	a := pingTarget(exit(nil), with(nil))
	b := pingTarget(exit(func(r *model.Relay) { r.ViaRelayID = pingPtr(int64(5)) }), map[int64]model.Relay{5: func() model.Relay { v := relayOK; v.ID = 5; return v }()})
	if a.key() == b.key() || a.key() != "via|4|nat-us-28tz.aproxy.top|26727" {
		t.Fatalf("keys %q %q", a.key(), b.key())
	}
}

func TestPingPrivateAddr(t *testing.T) {
	for h, want := range map[string]bool{
		"10.0.0.5": true, "172.16.3.4": true, "192.168.1.1": true, "100.64.0.1": true, "100.127.255.254": true,
		"127.0.0.1": true, "169.254.1.1": true, "fd00::5": true, "fe80::1": true, "::1": true, "::ffff:10.0.0.5": true, "0.0.0.0": true,
		"100.128.0.1": false, "203.0.113.1": false, "2001:db8::1": false, "srv.example.com": false, "": false,
	} {
		if got := pingPrivateAddr(h); got != want {
			t.Errorf("%q: %v, want %v", h, got, want)
		}
	}
}

func TestPingRoundMedian(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct {
		in   []time.Duration
		want int
	}{
		{nil, -1},
		{[]time.Duration{90 * ms, 40 * ms, 58 * ms}, 58},
		{[]time.Duration{40 * ms, 60 * ms}, 50},
		{[]time.Duration{41 * ms, 42 * ms}, 42}, // 41.5 rounds up
		{[]time.Duration{200 * time.Microsecond}, 1},
	} {
		if got := roundMedian(c.in); got != c.want {
			t.Errorf("%v: %d, want %d", c.in, got, c.want)
		}
	}
}

// fakeProbe answers per call from a script of results.
type fakeProbe struct {
	mu    sync.Mutex
	calls []string // addr|kind
	res   []probeResult
}

type probeResult struct {
	d   time.Duration
	err error
}

func (f *fakeProbe) probe(_ context.Context, addr, kind string, _ time.Duration) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, addr+"|"+kind)
	if len(f.res) == 0 {
		return 10 * time.Millisecond, nil
	}
	r := f.res[0]
	f.res = f.res[1:]
	return r.d, r.err
}

func (f *fakeProbe) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func testPingMon(f *fakeProbe) *pingMon {
	m := newPingMon()
	m.gap = 0
	m.probe = f.probe
	m.resolve = func(_ context.Context, host string) (string, error) {
		if host == "bad.example" {
			return "", errors.New("no such host")
		}
		return "192.0.2.10", nil
	}
	return m
}

func TestPingMeasure(t *testing.T) {
	ms := time.Millisecond
	at := time.Unix(1_800_000_000, 0)
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	reset := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNRESET)}
	unreach := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}
	cases := []struct {
		name, kind, host string
		res              []probeResult
		ms, sent, lost   int
		err              string
		calls            int
	}{
		{"3 answers", pingKindInbound, "203.0.113.1", []probeResult{{40 * ms, nil}, {58 * ms, nil}, {90 * ms, nil}}, 58, 3, 0, "", 3},
		{"2 answers", pingKindRelay, "203.0.113.1", []probeResult{{40 * ms, nil}, {0, timeoutErr{}}, {60 * ms, nil}}, 50, 3, 1, pingErrTimeout, 3},
		{"none answered", pingKindInbound, "203.0.113.1", []probeResult{{0, context.DeadlineExceeded}, {0, reset}, {0, timeoutErr{}}}, -1, 3, 3, pingErrTimeout, 3},
		{"reset", pingKindInbound, "203.0.113.1", []probeResult{{0, reset}, {5 * ms, nil}, {5 * ms, nil}}, 5, 3, 1, pingErrReset, 3},
		{"unreachable", pingKindInbound, "203.0.113.1", []probeResult{{0, unreach}, {0, unreach}, {0, unreach}}, -1, 3, 3, pingErrUnreachable, 3},
		{"refused = answered", pingKindInbound, "203.0.113.1", []probeResult{{30 * ms, refused}, {32 * ms, refused}, {31 * ms, refused}}, 31, 3, 0, pingErrRefused, 3},
		{"loss wins over refused", pingKindInbound, "203.0.113.1", []probeResult{{30 * ms, refused}, {0, timeoutErr{}}, {31 * ms, refused}}, 31, 3, 1, pingErrTimeout, 3},
		{"resolve failure", pingKindInbound, "bad.example", nil, -1, 3, 3, pingErrResolve, 0},
		{"ssh: one attempt", pingKindSSH, "203.0.113.1", []probeResult{{70 * ms, nil}}, 70, 1, 0, "", 1},
		{"other error", pingKindInbound, "203.0.113.1", []probeResult{{0, errors.New("boom")}, {1 * ms, nil}, {1 * ms, nil}}, 1, 3, 1, pingErrOther, 3},
	}
	for _, c := range cases {
		f := &fakeProbe{res: c.res}
		m := testPingMon(f)
		rd := m.measure(context.Background(), c.kind, c.host, 443, at)
		if rd.ms != c.ms || rd.sent != c.sent || rd.lost != c.lost || rd.err != c.err || f.count() != c.calls || !rd.at.Equal(at) {
			t.Errorf("%s: got %+v after %d calls", c.name, rd, f.count())
		}
	}
	// names are resolved, IP literals dialled as is (IPv6 bracketed)
	f := &fakeProbe{}
	m := testPingMon(f)
	m.measure(context.Background(), pingKindSSH, "srv.example.com", 22, at)
	m.measure(context.Background(), pingKindSSH, "2001:db8::1", 22, at)
	if f.calls[0] != "192.0.2.10:22|ssh" || f.calls[1] != "[2001:db8::1]:22|ssh" {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestPingRingAndView(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	m := testPingMon(&fakeProbe{})
	m.now = clk.now
	r := model.Relay{ID: 3, Host: "203.0.113.1", RoleRelay: true, ListenPort: 34127, DeployedAt: pingPtr(clk.now()), Enabled: true}
	k := pingTarget(r, nil).key()

	// no round yet
	v := m.view(r, nil)
	if v.Kind != pingKindRelay || v.Port != 34127 || v.Every != 30 || v.MS != nil || v.Loss != nil || v.Rounds == nil || len(v.Rounds) != 0 {
		t.Fatalf("empty view %+v", v)
	}
	for i := range 35 {
		rd := pingRound{at: clk.now(), ms: 100 + i, sent: 3}
		if i == 34 {
			rd.ms, rd.lost, rd.err = -1, 3, pingErrTimeout
		}
		if i == 33 {
			rd.lost = 1
		}
		m.add(3, k, rd)
		clk.add(30 * time.Second)
	}
	clk.add(-30 * time.Second) // now = start of the last round
	m.mu.Lock()
	n, first := len(m.ent[3].rounds), m.ent[3].rounds[0].ms
	m.mu.Unlock()
	if n != 30 || first != 105 {
		t.Fatalf("ring %d first %d", n, first)
	}
	v = m.view(r, nil)
	// 30 × 3 sent, 1 + 3 lost: 4.4 %
	if len(v.Rounds) != 30 || v.MS != nil || v.Loss == nil || *v.Loss != 4.4 || v.Error != pingErrTimeout {
		t.Fatalf("view %+v loss %v", v, v.Loss)
	}
	if r0 := v.Rounds[0]; r0.MS == nil || *r0.MS != 105 || r0.At.Location() != time.UTC {
		t.Fatalf("oldest %+v", r0)
	}
	// rounds older than keep × every are not returned
	clk.add(10 * time.Minute)
	if v = m.view(r, nil); len(v.Rounds) != 11 || v.Loss == nil || *v.Loss != 12.1 {
		t.Fatalf("aged view %d %v", len(v.Rounds), v.Loss)
	}
	clk.add(time.Hour)
	if v = m.view(r, nil); len(v.Rounds) != 0 || v.Loss != nil || v.MS != nil || v.Error != "" {
		t.Fatalf("stale view %+v", v)
	}
	// a new target drops the old rounds, at once in the view and on the next add
	clk.add(-time.Hour - 10*time.Minute)
	r.ListenPort = 34128
	if v = m.view(r, nil); len(v.Rounds) != 0 || v.Port != 34128 {
		t.Fatalf("new target view %+v", v)
	}
	m.add(3, pingTarget(r, nil).key(), pingRound{at: clk.now(), ms: 7, sent: 3})
	if v = m.view(r, nil); len(v.Rounds) != 1 || *v.MS != 7 || *v.Loss != 0 {
		t.Fatalf("after reset %+v", v)
	}
	// kind none: reason, no port
	r.DeployedAt, r.SSHViaID = nil, pingPtr(int64(9))
	if v = m.view(r, nil); v.Kind != pingKindNone || v.Port != 0 || v.Error != pingReasonUndeployed || len(v.Rounds) != 0 {
		t.Fatalf("none view %+v", v)
	}
}

// newPingEnv: a test env whose status lease and ping monitor share clk.
func newPingEnv(t *testing.T) (*testEnv, *fakeClock) {
	e := newAuthedEnv(t)
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	e.srv.stat.now = clk.now
	m := e.srv.ping
	m.now = clk.now
	m.gap = 0
	m.tick = 5 * time.Millisecond
	m.resolve = func(context.Context, string) (string, error) { return "192.0.2.10", nil }
	return e, clk
}

func mkPingServer(t *testing.T, e *testEnv, name, host string, edit func(*model.Relay)) model.Relay {
	t.Helper()
	r := model.Relay{Name: name, Host: host, SSHPort: 22, SSHUser: "root", AuthType: model.RelayAuthPassword,
		HostKeyFingerprint: "SHA256:x", Enabled: true, DeployedAt: pingPtr(time.Unix(1_799_000_000, 0)),
		Inbounds: []model.InboundSpec{{Key: "vless", Protocol: "vless", Port: 443}}}
	if edit != nil {
		edit(&r)
	}
	saved, err := e.st.CreateRelay(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func runPing(t *testing.T, e *testEnv) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.srv.RunServerPing(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestServerPingLease(t *testing.T) {
	e, clk := newPingEnv(t)
	f := &fakeProbe{}
	e.srv.ping.probe = f.probe
	mkPingServer(t, e, "a", "203.0.113.1", nil)
	runPing(t, e)

	// no lease: nothing is dialled
	time.Sleep(60 * time.Millisecond)
	if n := f.count(); n != 0 {
		t.Fatalf("dialled without a lease: %d", n)
	}
	// ?live=1 starts a round within a tick
	e.status(true)
	statusWait(t, "first round", func() bool { return f.count() == 3 })
	time.Sleep(60 * time.Millisecond)
	if n := f.count(); n != 3 {
		t.Fatalf("second round before every: %d", n)
	}
	clk.add(29 * time.Second)
	time.Sleep(30 * time.Millisecond)
	if n := f.count(); n != 3 {
		t.Fatalf("second round early: %d", n)
	}
	clk.add(time.Second)
	statusWait(t, "second round", func() bool { return f.count() == 6 })
	if f.calls[0] != "203.0.113.1:443|inbound" {
		t.Fatalf("dialled %v", f.calls)
	}
	// lease + grace over: no more rounds, the data stays
	clk.add(statusLeaseTime + statusGraceTime)
	time.Sleep(60 * time.Millisecond)
	if n := f.count(); n != 6 {
		t.Fatalf("dialled after the lease: %d", n)
	}
	var out struct {
		Ping map[string]serverPingView `json:"ping"`
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &out)
	if len(out.Ping) != 1 {
		t.Fatalf("ping %+v", out.Ping)
	}
	for _, v := range out.Ping {
		if len(v.Rounds) != 2 || v.MS == nil || *v.MS != 10 {
			t.Fatalf("view %+v", v)
		}
	}
	// a new lease: a round at once (the last one is long ago)
	e.status(true)
	statusWait(t, "round after a new lease", func() bool { return f.count() == 9 })
}

func TestServerPingConcurrencyAndCancel(t *testing.T) {
	e, _ := newPingEnv(t)
	for i := range 20 {
		mkPingServer(t, e, fmt.Sprintf("s%d", i), fmt.Sprintf("203.0.113.%d", i+1), nil)
	}
	var cur, peak, calls atomic.Int32
	release := make(chan struct{})
	e.srv.ping.probe = func(ctx context.Context, _, _ string, _ time.Duration) (time.Duration, error) {
		calls.Add(1)
		n := cur.Add(1)
		defer cur.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		select {
		case <-release:
			return time.Millisecond, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	// a full round: never more than parallel at once
	done := make(chan struct{})
	go func() { e.srv.pingRound(context.Background()); close(done) }()
	statusWait(t, "8 in flight", func() bool { return cur.Load() == pingParallel })
	time.Sleep(30 * time.Millisecond)
	if p := peak.Load(); p != pingParallel {
		t.Fatalf("peak %d", p)
	}
	close(release)
	<-done
	if n := calls.Load(); n != 60 {
		t.Fatalf("calls %d", n)
	}
	e.srv.ping.mu.Lock()
	if n := len(e.srv.ping.ent); n != 20 {
		e.srv.ping.mu.Unlock()
		t.Fatalf("entries %d", n)
	}
	e.srv.ping.mu.Unlock()

	// cancel mid-round: returns promptly, nothing recorded
	e.srv.ping.mu.Lock()
	e.srv.ping.ent = map[int64]*pingEntry{}
	e.srv.ping.mu.Unlock()
	release2 := make(chan struct{})
	e.srv.ping.probe = func(ctx context.Context, _, _ string, _ time.Duration) (time.Duration, error) {
		select {
		case <-release2:
			return time.Millisecond, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	defer close(release2)
	ctx, cancel := context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() { e.srv.pingRound(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pingRound did not return after cancel")
	}
	e.srv.ping.mu.Lock()
	defer e.srv.ping.mu.Unlock()
	if n := len(e.srv.ping.ent); n != 0 {
		t.Fatalf("recorded after cancel: %d", n)
	}
}

func TestServerPingSkipsAndAPI(t *testing.T) {
	e, clk := newPingEnv(t)
	f := &fakeProbe{res: []probeResult{{40 * time.Millisecond, nil}, {0, timeoutErr{}}, {60 * time.Millisecond, nil}}}
	sshProbe := &fakeProbe{}
	e.srv.ping.probe = func(ctx context.Context, addr, kind string, t time.Duration) (time.Duration, error) {
		if kind == pingKindSSH {
			return sshProbe.probe(ctx, addr, kind, t)
		}
		return f.probe(ctx, addr, kind, t)
	}
	a := mkPingServer(t, e, "a", "203.0.113.1", nil)
	off := mkPingServer(t, e, "off", "203.0.113.2", func(r *model.Relay) { r.Enabled = false })
	noAddr := mkPingServer(t, e, "noaddr", "", nil)
	ssh := mkPingServer(t, e, "ssh", "203.0.113.4", func(r *model.Relay) { r.DeployedAt = nil; r.SSHPort = 2222 })
	none := mkPingServer(t, e, "none", "203.0.113.5", func(r *model.Relay) {
		r.SSHViaID = &a.ID
		r.Inbounds = []model.InboundSpec{{Key: "hy2", Protocol: "hysteria2", Port: 443}}
	})

	raw := func() map[string]map[string]json.RawMessage {
		t.Helper()
		var out struct {
			Ping map[string]map[string]json.RawMessage `json:"ping"`
		}
		e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &out)
		if out.Ping == nil {
			t.Fatal("no ping map")
		}
		return out.Ping
	}
	// before the first round: every eligible server, ms/loss null, rounds []
	p := raw()
	if len(p) != 3 || p[itoa(off.ID)] != nil || p[itoa(noAddr.ID)] != nil {
		t.Fatalf("ping keys %v", p)
	}
	pa := p[itoa(a.ID)]
	if string(pa["kind"]) != `"inbound"` || string(pa["port"]) != "443" || string(pa["every"]) != "30" ||
		string(pa["ms"]) != "null" || string(pa["loss"]) != "null" || string(pa["rounds"]) != "[]" || pa["error"] != nil {
		t.Fatalf("server a before a round: %v", pa)
	}
	if ps := p[itoa(ssh.ID)]; string(ps["kind"]) != `"ssh"` || string(ps["port"]) != "2222" {
		t.Fatalf("ssh server %v", ps)
	}
	pn := p[itoa(none.ID)]
	if string(pn["kind"]) != `"none"` || pn["port"] != nil || string(pn["rounds"]) != "[]" {
		t.Fatalf("none server %v", pn)
	}
	var reason string
	_ = json.Unmarshal(pn["error"], &reason)
	if reason != pingReasonNone {
		t.Fatalf("reason %q", reason)
	}

	e.srv.pingRound(context.Background())
	// a: 3 attempts, ssh: 1, none / disabled / address-less: not dialled
	if f.count() != 3 || sshProbe.count() != 1 || sshProbe.calls[0] != "203.0.113.4:2222|ssh" {
		t.Fatalf("calls %v %v", f.calls, sshProbe.calls)
	}
	for _, c := range f.calls {
		if c != "203.0.113.1:443|inbound" {
			t.Fatalf("dialled %s", c)
		}
	}
	var out struct {
		Ping map[string]serverPingView `json:"ping"`
	}
	e.mustStatus(e.do("GET", "/api/servers/status", nil), 200).json(t, &out)
	va := out.Ping[itoa(a.ID)]
	if va.MS == nil || *va.MS != 50 || va.Loss == nil || *va.Loss != 33.3 || va.Error != pingErrTimeout || len(va.Rounds) != 1 {
		t.Fatalf("a after a round %+v", va)
	}
	if rd := va.Rounds[0]; rd.Sent != 3 || rd.Lost != 1 || !rd.At.Equal(clk.now()) || rd.Error != pingErrTimeout {
		t.Fatalf("round %+v", rd)
	}
	if vs := out.Ping[itoa(ssh.ID)]; len(vs.Rounds) != 1 || vs.Rounds[0].Sent != 1 || *vs.Loss != 0 {
		t.Fatalf("ssh after a round %+v", vs)
	}

	// a deleted server: gone from the API and from memory after the next round
	if err := e.st.DeleteRelay(context.Background(), ssh.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw()[itoa(ssh.ID)]; ok {
		t.Fatal("deleted server still listed")
	}
	clk.add(30 * time.Second)
	e.srv.pingRound(context.Background())
	e.srv.ping.mu.Lock()
	_, kept := e.srv.ping.ent[ssh.ID]
	e.srv.ping.mu.Unlock()
	if kept {
		t.Fatal("deleted server's rounds kept")
	}
}

func TestPingDialSSHIdent(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- ""
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		l, _ := bufio.NewReader(c).ReadString('\n')
		got <- l
	}()
	d, err := pingDial(context.Background(), ln.Addr().String(), pingKindSSH, 2*time.Second)
	if err != nil || d <= 0 {
		t.Fatalf("dial %v %v", d, err)
	}
	if l := <-got; l != pingSSHIdent {
		t.Fatalf("server read %q", l)
	}

	// nothing listens: refused, which counts as answered
	addr := ln.Addr().String()
	ln.Close()
	if _, err := pingDial(context.Background(), addr, pingKindInbound, 2*time.Second); !pingRefused(err) {
		t.Fatalf("closed port: %v", err)
	}
}
