package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// pushDialer is a v10Dialer that can be unreachable.
type pushDialer struct {
	v10Dialer
	mu    sync.Mutex
	err   error
	dials int
}

func (d *pushDialer) Dial(ctx context.Context, t relay.Target, c relay.Credentials, fp string) (relay.Executor, string, error) {
	d.mu.Lock()
	d.dials++
	err := d.err
	d.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	return d.v10Dialer.Dial(ctx, t, c, fp)
}

func (d *pushDialer) set(err error) {
	d.mu.Lock()
	d.err = err
	d.mu.Unlock()
}

func (d *pushDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials
}

type pushEnv struct {
	*testEnv
	ex  *v10Exec
	d   *pushDialer
	srv int64
}

// newPushEnv has one deployed exit server with saved credentials.
func newPushEnv(t *testing.T) *pushEnv {
	t.Helper()
	ex := &v10Exec{}
	e := &pushEnv{testEnv: newAuthedEnv(t), ex: ex, d: &pushDialer{v10Dialer: v10Dialer{ex: ex}}}
	e.testEnv.srv.dialer = e.d
	e.testEnv.srv.pushRetry = time.Millisecond
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": listener(t)}}})
	e.srv = srv.ID
	e.deploy(202)
	e.idle()
	return e
}

func (e *pushEnv) s() *Server { return e.testEnv.srv }

func (e *pushEnv) deploy(status int) {
	e.t.Helper()
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", e.srv), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "saveCredentials": true}), status)
}

// idle waits until no job runs and none follows.
func (e *pushEnv) idle() { e.t.Helper(); e.s().jobs.Wait() }

func (e *pushEnv) create(name string) int64 {
	e.t.Helper()
	var v subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": name}), 201).json(e.t, &v)
	return v.ID
}

func (e *pushEnv) on(id int64) bool {
	return strings.Contains(e.ex.lastConfig(), fmt.Sprintf(`"name": "s%d"`, id))
}

func (e *pushEnv) waiting() map[int64]bool {
	e.t.Helper()
	m, _, err := e.st.PushServers(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *pushEnv) alert() *model.Alert {
	al, _ := e.st.ListAlerts(context.Background(), false)
	for _, a := range al {
		if a.Kind == alertPushFailed {
			return &a
		}
	}
	return nil
}

func (e *pushEnv) retry() {
	time.Sleep(20 * time.Millisecond) // past the (shortened) pause
	e.s().retryPush(context.Background())
	e.idle()
}

// restart forgets what is only in memory.
func (e *pushEnv) restart() {
	e.s().mu.Lock()
	e.s().push = nil
	e.s().mu.Unlock()
}

func (e *pushEnv) uninstall() {
	e.t.Helper()
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/uninstall", e.srv), map[string]any{}), 202)
}

// Changes made while a deploy runs reach the server with a second deploy.
func TestPushAfterBusyServer(t *testing.T) {
	e := newPushEnv(t)
	e.ex.block = make(chan struct{})
	alice := e.create("alice") // its deploy blocks
	bob := e.create("bob")
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/subscribers/%d", alice), nil), 204)
	close(e.ex.block)
	e.idle()
	if e.on(alice) || !e.on(bob) {
		t.Fatalf("server has alice=%v bob=%v", e.on(alice), e.on(bob))
	}
	if w := e.waiting(); len(w) != 0 {
		t.Fatalf("still waiting: %v", w)
	}
}

// Undoing a change during its own deploy makes the subscribers equal to the
// last deployed ones; the running deploy still has to be followed up.
func TestPushUndoneDuringDeploy(t *testing.T) {
	e := newPushEnv(t)
	e.ex.block = make(chan struct{})
	alice := e.create("alice")
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/subscribers/%d", alice), nil), 204)
	close(e.ex.block)
	e.idle()
	if e.on(alice) {
		t.Fatal("deleted during the deploy, still on the server")
	}
}

// A manual deploy counts as well, the very first one included.
func TestPushDuringManualDeploy(t *testing.T) {
	e := newPushEnv(t)
	alice := e.create("alice")
	e.idle()
	e.ex.block = make(chan struct{})
	e.deploy(202)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": false}), 200)
	close(e.ex.block)
	e.idle()
	if e.on(alice) {
		t.Fatal("disabled during a manual deploy, still on the server")
	}

	e.ex.block = make(chan struct{})
	e.srv = e.mkServer(map[string]any{"name": "US", "host": "localhost", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": listener(t)}}}).ID
	e.deploy(202)
	bob := e.create("bob")
	close(e.ex.block)
	e.idle()
	if rl, _ := e.st.GetRelay(context.Background(), e.srv); e.s().pendingDeployOf(context.Background(), rl) {
		t.Fatalf("bob (%d) came during the first deploy and is not on the server", bob)
	}
}

// A failed automatic deploy is retried, also after a restart; repeated
// failures raise an alert that clears by itself.
func TestPushRetriesFailedDeploy(t *testing.T) {
	e := newPushEnv(t)
	alice := e.create("alice")
	e.idle()
	if !e.on(alice) {
		t.Fatal("alice not deployed")
	}
	e.d.set(&relay.Error{Code: relay.CodeInternal, Msg: "连不上"})
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": false}), 200)
	e.idle()
	if len(e.waiting()) != 1 || e.alert() != nil {
		t.Fatalf("waiting=%v alert=%+v", e.waiting(), e.alert())
	}
	e.retry()
	e.retry()
	if a := e.alert(); a == nil || !strings.Contains(a.Message, "连不上") || a.Ref != fmt.Sprintf("server:%d", e.srv) {
		t.Fatalf("no alert after 3 failures: %+v", a)
	}
	e.restart()
	e.d.set(nil)
	e.retry()
	if e.on(alice) {
		t.Fatal("disabled subscriber still on the server")
	}
	if len(e.waiting()) != 0 || e.alert() != nil {
		t.Fatalf("waiting=%v alert=%+v", e.waiting(), e.alert())
	}
	n := e.d.count()
	e.retry()
	if e.d.count() != n {
		t.Fatal("deployed again although nothing waits")
	}
}

// A change can start the next deploy before the end of the last one is
// handled: that end says nothing about the new one.
func TestPushLateJobEnd(t *testing.T) {
	for _, manual := range []bool{false, true} { // a manual deploy has no mark yet
		e := newPushEnv(t)
		alice := e.create("alice")
		e.idle()
		var once sync.Once
		s := e.s()
		s.jobs.OnDone = func(j relay.Job) {
			once.Do(func() {
				e.d.set(errors.New("down"))
				e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": false}), 200)
				if p := s.push[e.srv]; !manual && p.job != j.ID {
					t.Error("deployed again before the end of the last deploy was handled")
				}
			})
			s.jobDone(j)
		}
		if manual {
			e.deploy(202)
		} else {
			e.create("bob")
		}
		e.idle()
		if len(e.waiting()) != 1 {
			t.Fatalf("manual=%v: the failed deploy is forgotten", manual)
		}
		e.d.set(nil)
		e.retry()
		if e.on(alice) || len(e.waiting()) != 0 {
			t.Fatalf("manual=%v: alice=%v waiting=%v", manual, e.on(alice), e.waiting())
		}
	}
}

// A server whose 卸载 did not finish is not installed again by itself, also
// after a restart; the alert keeps the change from being forgotten.
func TestPushHeldAfterFailedUninstall(t *testing.T) {
	down := &relay.Error{Code: relay.CodeInternal, Msg: "连不上"}
	for _, during := range []bool{false, true} { // the change comes before / during the uninstall
		e := newPushEnv(t)
		alice := e.create("alice")
		e.idle()
		change := func() {
			e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/subscribers/%d", alice), nil), 204)
		}
		if during {
			hold := make(chan struct{})
			e.d.mu.Lock() // the uninstall blocks in Dial
			go func() { <-hold; e.d.err = down; e.d.mu.Unlock() }()
			e.uninstall()
			change()
			close(hold)
		} else {
			e.s().pushRetry = pushRetryFirst // the pause of this failure does not delay the alert
			e.d.set(down)
			change()
			e.idle()
			e.uninstall()
		}
		e.idle()
		if a := e.alert(); a == nil || !strings.Contains(a.Message, "卸载没有完成") {
			t.Fatalf("during=%v: %+v", during, a)
		}
		e.d.set(nil)
		n := e.d.count()
		e.retry()
		e.restart()
		e.retry()
		e.create("bob")
		e.idle()
		if e.d.count() != n || len(e.waiting()) != 1 {
			t.Fatalf("during=%v: %d deploys after the uninstall, waiting %v", during, e.d.count()-n, e.waiting())
		}
		if during { // uninstalled after all
			e.uninstall()
		} else { // 「立即部署」, the first thing after a restart
			e.restart()
			e.d.set(down)
			e.deploy(202)
			e.idle()
			if e.alert() != nil {
				t.Fatalf("no longer held: %+v", e.alert())
			}
			e.s().pushRetry = time.Millisecond
			e.restart()
			e.d.set(nil)
			e.retry()
			if e.on(alice) {
				t.Fatal("alice is still on the server")
			}
		}
		e.idle()
		if len(e.waiting()) != 0 || e.alert() != nil {
			t.Fatalf("during=%v: waiting=%v alert=%+v", during, e.waiting(), e.alert())
		}
	}
}

// A quota pause found by the usage check takes the same path.
func TestPushRetriesPause(t *testing.T) {
	e := newPushEnv(t)
	alice := e.create("alice")
	e.idle()
	x, _ := e.st.GetSubscriber(context.Background(), alice)
	past := time.Now().Add(-time.Minute)
	x.ExpiresAt = &past
	if _, err := e.st.SaveSubscriber(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	e.d.set(errors.New("down"))
	e.s().evaluateUsage(context.Background())
	e.idle()
	e.d.set(nil)
	e.retry()
	if e.on(alice) {
		t.Fatal("expired subscriber still on the server")
	}
}

// Retries back off and stop at pushRetryMax; the first one is not at once.
func TestPushBackoff(t *testing.T) {
	e := newPushEnv(t)
	s := e.s()
	s.pushRetry = pushRetryFirst
	now := time.Now()
	s.now = func() time.Time { return now }
	e.d.set(errors.New("down"))
	e.create("alice")
	e.idle()
	n := e.d.count()
	e.retry()
	if e.d.count() != n {
		t.Fatal("retried without a pause")
	}
	p := &serverPush{}
	var got []time.Duration
	for range 12 {
		s.pushFailed(context.Background(), model.Relay{ID: e.srv}, p, "x")
		got = append(got, p.next.Sub(now))
	}
	if got[0] != 2*time.Minute || got[1] != 4*time.Minute || got[7] != 256*time.Minute || got[8] != pushRetryMax || got[11] != pushRetryMax {
		t.Fatalf("%v", got)
	}
}

// The owner's own edits wait for 「立即部署」: retries touch only servers
// that wait for subscriber changes.
func TestPushLeavesOwnerEdits(t *testing.T) {
	e := newPushEnv(t)
	ctx := context.Background()
	e.create("alice")
	e.idle()
	n, dials := e.ex.configs(), e.d.count()
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", e.srv), map[string]any{"exitDns": "1.1.1.1"}), 200)
	pending := func() bool {
		rl, _ := e.st.GetRelay(ctx, e.srv)
		return e.s().pendingDeployOf(ctx, rl)
	}
	if !pending() {
		t.Fatal("edit does not make the server pending")
	}
	e.retry()
	// a manual deploy that fails
	e.d.set(errors.New("down"))
	e.deploy(202)
	e.idle()
	e.d.set(nil)
	e.retry()
	if e.ex.configs() != n || e.d.count() != dials+1 || !pending() {
		t.Fatalf("the owner's edit was deployed: %d configs, %d dials", e.ex.configs()-n, e.d.count()-dials)
	}
}

// A server that cannot be deployed unattended keeps waiting without noise.
func TestPushWaitsForDisabledServer(t *testing.T) {
	e := newPushEnv(t)
	ctx := context.Background()
	alice := e.create("alice")
	e.idle()
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", e.srv), map[string]any{"enabled": false}), 200)
	n := e.d.count()
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/subscribers/%d", alice), nil), 204)
	e.retry()
	if e.d.count() != n || len(e.waiting()) != 1 || e.alert() != nil {
		t.Fatalf("dials=%d waiting=%v alert=%v", e.d.count()-n, e.waiting(), e.alert())
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", e.srv), map[string]any{"enabled": true}), 200)
	e.retry()
	if e.on(alice) {
		t.Fatal("deleted subscriber still on the server")
	}
	// a deleted record does not wait forever
	if err := e.st.SetPushServers(ctx, map[int64]bool{999: true}, nil); err != nil {
		t.Fatal(err)
	}
	e.restart()
	e.retry()
	if w := e.waiting(); len(w) != 0 {
		t.Fatalf("%v", w)
	}
}

// A server deployed without subscribers and statistics has the plain
// SpecHash; its first subscriber must reach it too.
func TestPushFirstSubscriberWithoutStats(t *testing.T) {
	e := newPushEnv(t)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/server-extras/%d", e.srv), map[string]any{"statsEnabled": false}), 200)
	e.deploy(202)
	e.idle()
	alice := e.create("alice")
	e.idle()
	rl, _ := e.st.GetRelay(context.Background(), e.srv)
	if rl.DeployedHash == relay.SpecHash(rl) || !e.on(alice) {
		t.Fatal("alice is not on the server")
	}
}

func TestRunServerPushStops(t *testing.T) {
	e := newPushEnv(t)
	e.s().pushEvery = 5 * time.Millisecond
	e.d.set(errors.New("down"))
	alice := e.create("alice")
	e.idle()
	e.d.set(nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.s().RunServerPush(ctx); close(done) }()
	waitFor(t, "retry", func() bool { return e.on(alice) && len(e.waiting()) == 0 })
	cancel()
	<-done
}
