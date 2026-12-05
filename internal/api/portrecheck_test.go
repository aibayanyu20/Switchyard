package api

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

// fakePorts is the TCP dialer of RunPortRecheck in tests: the local ports
// in open answer (addresses are "localhost:<public port>").
type fakePorts struct {
	mu    sync.Mutex
	open  map[int]bool
	dials []int
	hook  func()
}

func (f *fakePorts) dial(addr string, timeout time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if timeout != relay.ProbeWait {
		return fmt.Errorf("timeout %v", timeout)
	}
	_, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	f.dials = append(f.dials, n)
	if f.hook != nil {
		f.hook()
	}
	if f.open[n] {
		return nil
	}
	return fmt.Errorf("refused")
}

func (f *fakePorts) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.dials)
}

func (e *pushEnv) portAlert(kind string) string {
	al, _ := e.st.ListAlerts(context.Background(), false)
	for _, a := range al {
		if a.Kind == kind {
			return a.Message
		}
	}
	return ""
}

// recheckEnv is hopEnv with both reminders open (nothing answers there).
func recheckEnv(t *testing.T) (*pushEnv, int64, *fakePorts) {
	e, _, rl, _ := hopEnv(t, nil)
	r := e.relay(rl)
	if r.SubPort == 0 || len(r.SubFwd) != 1 || r.SubFwd[0].Port == 0 {
		t.Fatalf("sub %d, forwards %+v", r.SubPort, r.SubFwd)
	}
	if e.portAlert(alertSubBlocked) == "" || e.portAlert(alertFwdBlocked) == "" {
		t.Fatal("no reminders after the deploy")
	}
	for _, k := range []string{alertSubBlocked, alertFwdBlocked} {
		if m := e.portAlert(k); strings.Contains(m, "点「重新部署」") || !strings.Contains(m, "一分钟内会自动确认") {
			t.Fatalf("%s: %q", k, m)
		}
	}
	f := &fakePorts{open: map[int]bool{}}
	e.s().portDial = f.dial
	return e, rl, f
}

// Opened in the security group: both reminders go away without a deploy.
func TestPortRecheckClears(t *testing.T) {
	e, rl, f := recheckEnv(t)
	ctx := context.Background()
	r := e.relay(rl)
	e.s().recheckPorts(ctx) // still closed: dialled, kept
	if f.count() != 2 || e.portAlert(alertSubBlocked) == "" || e.portAlert(alertFwdBlocked) == "" {
		t.Fatalf("dials %v", f.dials)
	}
	f.open[r.SubPort], f.open[r.SubFwd[0].Port] = true, true
	e.s().recheckPorts(ctx)
	if f.count() != 4 || e.portAlert(alertSubBlocked) != "" || e.portAlert(alertFwdBlocked) != "" {
		t.Fatalf("dials %v, sub %q, fwd %q", f.dials, e.portAlert(alertSubBlocked), e.portAlert(alertFwdBlocked))
	}
	e.s().recheckPorts(ctx) // nothing open: nothing dialled
	if f.count() != 4 {
		t.Fatalf("dials %v", f.dials)
	}
}

// Some forwards opened: the reminder names only the others.
func TestPortRecheckPartial(t *testing.T) {
	e, rl, f := recheckEnv(t)
	ctx := context.Background()
	r := e.relay(rl)
	one := r.SubFwd[0]
	two := one
	two.Key, two.Port = "other", one.Port+7
	if err := e.st.SetRelayFwd(ctx, rl, []model.HopFwd{one, two}, nil); err != nil {
		t.Fatal(err)
	}
	f.open[one.Port] = true
	e.s().recheckPorts(ctx)
	m := e.portAlert(alertFwdBlocked)
	if !strings.Contains(m, fmt.Sprint(two.Port)) || strings.Contains(m, fmt.Sprint(one.Port)) || !strings.Contains(m, "不用重新部署") {
		t.Fatalf("alert %q", m)
	}
}

// No free port, not deployed, another host, a deploy running: not dialled.
func TestPortRecheckSkips(t *testing.T) {
	ctx := context.Background()
	t.Run("no port", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		r := e.relay(rl)
		if err := e.st.SetRelayFwd(ctx, rl, []model.HopFwd{r.SubFwd[0], {Exit: r.SubFwd[0].Exit, Key: "x"}}, nil); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetRelaySub(ctx, rl, 0, r.SubKey); err != nil {
			t.Fatal(err)
		}
		e.s().recheckPorts(ctx)
		if f.count() != 0 {
			t.Fatalf("dials %v", f.dials)
		}
		wantRedeploy(t, e)
	})
	t.Run("deploy failed", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		if err := e.st.SetRelayDeploy(ctx, rl, store.RelayDeployState{Status: model.RelayFailed, Message: "x"}); err != nil {
			t.Fatal(err)
		}
		e.s().recheckPorts(ctx)
		if f.count() != 0 {
			t.Fatalf("dials %v", f.dials)
		}
		wantRedeploy(t, e)
	})
	t.Run("cancelled", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		if err := e.st.SetRelayDeploy(ctx, rl, store.RelayDeployState{Status: model.RelayFailed, Message: "部署已取消"}); err != nil {
			t.Fatal(err)
		}
		e.s().recheckPorts(ctx)
		e.s().recheckPorts(ctx) // written once, stays so
		if f.count() != 0 {
			t.Fatalf("dials %v", f.dials)
		}
		wantRedeploy(t, e)
	})
	t.Run("moved", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		e.put(rl, map[string]any{"host": "127.0.0.2"})
		e.s().recheckPorts(ctx)
		if f.count() != 0 || e.portAlert(alertSubBlocked) == "" {
			t.Fatalf("dials %v", f.dials)
		}
		wantRedeploy(t, e)
	})
	t.Run("job running", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		release := make(chan struct{})
		if _, err := e.s().jobs.Start(rl, relay.KindDeploy, nil, nil, func(context.Context, *relay.Run) error {
			<-release
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := e.portAlert(alertFwdBlocked)
		e.s().recheckPorts(ctx)
		after := e.portAlert(alertFwdBlocked)
		close(release)
		e.idle()
		if f.count() != 0 || after != before {
			t.Fatalf("dials %v, alert %q", f.dials, after)
		}
	})
	t.Run("deploy during the dial", func(t *testing.T) {
		e, rl, f := recheckEnv(t)
		r := e.relay(rl)
		f.open[r.SubPort], f.open[r.SubFwd[0].Port] = true, true
		later := time.Now().Add(time.Minute)
		dp := &later
		var once sync.Once
		f.hook = func() {
			once.Do(func() {
				_ = e.st.SetRelayDeploy(ctx, rl, store.RelayDeployState{Status: model.RelayReady, DeployedAt: &dp})
			})
		}
		e.s().recheckPorts(ctx)
		if f.count() != 2 || e.portAlert(alertSubBlocked) == "" || e.portAlert(alertFwdBlocked) == "" {
			t.Fatalf("dials %v: the result of the old deploy was used", f.dials)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		e, _, f := recheckEnv(t)
		if err := e.st.RaiseAlert(ctx, alertFwdBlocked, pushRef(9999), model.AlertWarn, "gone"); err != nil {
			t.Fatal(err)
		}
		f.hook = func() {
			for _, d := range f.dials {
				if d == 9999 {
					t.Error("dialled a deleted relay")
				}
			}
		}
		e.s().recheckPorts(ctx)
		al, _ := e.st.ListAlerts(ctx, false)
		for _, a := range al {
			if a.Ref == pushRef(9999) {
				t.Fatalf("reminder of a deleted server kept: %+v", a)
			}
		}
	})
}

// wantRedeploy: both reminders are open and no longer promise to clear by
// themselves (the panel does not dial them).
func wantRedeploy(t *testing.T, e *pushEnv) {
	t.Helper()
	for _, k := range []string{alertSubBlocked, alertFwdBlocked} {
		m := e.portAlert(k)
		if m == "" || strings.Contains(m, "自动确认") || strings.Contains(m, "不用重新部署") || !strings.Contains(m, "点「重新部署」") {
			t.Fatalf("%s: %q", k, m)
		}
	}
}

// After an hour a reminder is dialled every 10 minutes; a deploy starts over.
func TestPortRecheckBackoff(t *testing.T) {
	e, rl, f := recheckEnv(t)
	ctx := context.Background()
	s := e.s()
	clock := time.Now().Add(2 * time.Hour)
	s.now = func() time.Time { return clock }
	s.recheckPorts(ctx)
	if f.count() != 2 || !strings.Contains(e.portAlert(alertFwdBlocked), "十分钟内会自动确认") {
		t.Fatalf("dials %v, alert %q", f.dials, e.portAlert(alertFwdBlocked))
	}
	clock = clock.Add(5 * time.Minute)
	s.recheckPorts(ctx)
	if f.count() != 2 {
		t.Fatalf("dialled again after 5 min: %v", f.dials)
	}
	clock = clock.Add(5 * time.Minute)
	s.recheckPorts(ctx)
	if f.count() != 4 {
		t.Fatalf("not dialled after 10 min: %v", f.dials)
	}
	// a 重新部署 judged the ports: every minute again
	s.recheck.deployed(rl, clock)
	s.recheckPorts(ctx)
	clock = clock.Add(time.Minute)
	s.recheckPorts(ctx)
	if f.count() != 8 || !strings.Contains(e.portAlert(alertFwdBlocked), "一分钟内会自动确认") {
		t.Fatalf("dials %v, alert %q", f.dials, e.portAlert(alertFwdBlocked))
	}
}

// The text says 十分钟内 from the first tick of the slow phase, not from the
// first 10-minute dial.
func TestPortRecheckSlowText(t *testing.T) {
	e, _, f := recheckEnv(t)
	ctx := context.Background()
	s := e.s()
	start := time.Now()
	clock := start
	s.now = func() time.Time { return clock }
	for i := 0; i < 60; i++ {
		s.recheckPorts(ctx)
		if m := e.portAlert(alertFwdBlocked); !strings.Contains(m, "一分钟内会自动确认") {
			t.Fatalf("minute %d: %q", i, m)
		}
		clock = clock.Add(time.Minute)
	}
	n := f.count()
	clock = start.Add(portRecheckSlowAt + time.Second)
	s.recheckPorts(ctx)
	for _, k := range []string{alertSubBlocked, alertFwdBlocked} {
		if m := e.portAlert(k); !strings.Contains(m, "十分钟内会自动确认") {
			t.Fatalf("%s after an hour: %q (dials %d → %d)", k, m, n, f.count())
		}
	}
	clock = clock.Add(time.Minute)
	before := f.count()
	s.recheckPorts(ctx)
	if f.count() != before {
		t.Fatalf("slow phase dialled after a minute: %v", f.dials)
	}
}

// After a restart the last deploy (not the creation of the reminder) starts
// the hour: a reminder re-raised a minute ago is still checked every minute.
func TestPortRecheckRestart(t *testing.T) {
	e, rl, f := recheckEnv(t)
	ctx := context.Background()
	s := e.s()
	clock := time.Now().Add(3 * time.Hour) // the reminder was created 3 h ago
	s.now = func() time.Time { return clock }
	dep := clock.Add(-time.Minute)
	dp := &dep
	if err := e.st.SetRelayDeploy(ctx, rl, store.RelayDeployState{Status: model.RelayReady, DeployedAt: &dp}); err != nil {
		t.Fatal(err)
	}
	s.recheck = newPortRecheck() // what the panel knew is gone
	s.recheckPorts(ctx)
	clock = clock.Add(time.Minute)
	s.recheckPorts(ctx)
	if f.count() != 4 || !strings.Contains(e.portAlert(alertFwdBlocked), "一分钟内会自动确认") {
		t.Fatalf("dials %v, alert %q", f.dials, e.portAlert(alertFwdBlocked))
	}
}
