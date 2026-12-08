package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"switchyard/internal/store"
)

// stallFirst returns a hook that stalls its first call until release is
// closed (entered is closed when it does); later calls pass through.
func stallFirst() (hook func(), entered, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	first := true
	return func() {
		if !first {
			return
		}
		first = false
		close(entered)
		<-release
	}, entered, release
}

// runRace runs a (stalled after its read), then b while a is stalled, then
// releases a, and waits for both.
func runRace(entered, release chan struct{}, a, b func()) {
	aDone, bDone := make(chan struct{}), make(chan struct{})
	go func() { a(); close(aDone) }()
	<-entered
	go func() { b(); close(bDone) }()
	select { // without serialization b finishes here, before a
	case <-bDone:
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	<-aDone
	<-bDone
}

// Concurrent alert publishers: one that read the list before an alert was
// resolved must not publish after one that read it afterwards.
func TestPublishAlertsNeverStale(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	c := &liveClient{notify: make(chan struct{}, 1), done: make(chan struct{})}
	e.srv.live.add(c)
	e.srv.live.setTopics(c, 1<<topicAlerts)
	if err := e.st.RaiseAlert(ctx, "server_quota", "server:12", "warn", "stale-alert"); err != nil {
		t.Fatal(err)
	}
	al, _ := e.st.ListAlerts(ctx, false)
	if len(al) != 1 {
		t.Fatalf("alerts %+v", al)
	}
	hook, entered, release := stallFirst()
	e.srv.hookAlertsRead = hook
	runRace(entered, release,
		func() { e.srv.publishAlertsIfChanged(ctx) }, // read with the alert, then stalls
		func() {
			if _, err := e.st.ResolveAlert(ctx, al[0].ID, 0); err != nil {
				t.Error(err)
			}
			e.srv.publishAlertsIfChanged(ctx)
		})
	frame := string(c.take()[topicAlerts])
	if frame == "" || strings.Contains(frame, "stale-alert") {
		t.Fatalf("last pushed alerts frame is stale: %s", frame)
	}
}

// A quota run that read the extras before a PUT must not re-raise the
// alert after the PUT's run cleared it.
func TestEvaluateQuotasSerialized(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	srv := e.mkServer(map[string]any{"name": "谷歌云", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	at := time.Now().UTC().Add(-48 * time.Hour)
	pat := &at
	if err := e.st.SetRelayDeploy(ctx, srv.ID, store.RelayDeployState{DeployedAt: &pat}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/server-extras/%d", srv.ID)
	e.mustStatus(e.do("PUT", path, map[string]any{"trafficQuotaGb": 10, "trafficMode": "both"}), 200)
	h := time.Now().UTC().Truncate(time.Hour)
	if err := e.st.UpsertUsage(ctx, srv.ID, nil, []store.TrafficHour{{Hour: h.Unix(), RX: 9 * gib, TX: 0}}, h.Unix()); err != nil {
		t.Fatal(err)
	}
	e.srv.evaluateQuotas(ctx)
	if al, _ := e.st.ListAlerts(ctx, false); len(al) != 1 {
		t.Fatalf("alerts %+v", al)
	}
	hook, entered, release := stallFirst()
	e.srv.hookQuotaRead = hook
	runRace(entered, release,
		func() { e.srv.evaluateQuotas(ctx) }, // the usage pull, with quota 10
		func() {
			ex, _ := e.st.GetServerExtras(ctx)
			x := ex[srv.ID]
			x.TrafficQuotaGB = 0
			if err := e.st.SetServerExtras(ctx, srv.ID, x); err != nil {
				t.Error(err)
			}
			e.srv.evaluateQuotas(ctx) // the PUT's run
		})
	if al, _ := e.st.ListAlerts(ctx, false); len(al) != 0 {
		t.Fatalf("stale quota alert re-raised: %+v", al)
	}
}
