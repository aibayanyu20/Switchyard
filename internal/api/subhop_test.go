package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

// A subscriber gets a key of their own on the relay an exit goes through, and
// loses it with their access, without any click.
func TestSubHopLifecycle(t *testing.T) {
	e := newPushEnv(t)
	ctx := context.Background()
	exit := e.srv
	rl := e.mkServer(map[string]any{"name": "香港", "host": "localhost", "hostKeyFingerprint": apiTestFP, "roleRelay": true,
		"listenPort": listener(t), "inbounds": []map[string]any{}})
	// a relay nobody needs for a subscription is not touched
	e.srv = rl.ID
	e.deploy(202)
	e.idle()
	before := e.d.count()
	alice := e.create("alice")
	e.idle()
	if n := e.d.count() - before; n != 1 {
		t.Fatalf("%d deploys, want only the exit", n)
	}
	cur := func() model.Relay {
		t.Helper()
		r, err := e.s().st.GetRelay(ctx, rl.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	preview := func(target string) (string, []subscribe.Warning) {
		t.Helper()
		var p struct {
			Body     string              `json:"body"`
			Warnings []subscribe.Warning `json:"warnings"`
		}
		e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=%s", alice, target), nil), 200).json(t, &p)
		return p.Body, p.Warnings
	}
	// relayConfig is the newest config of the relay
	relayConfig := func() string {
		e.ex.mu.Lock()
		defer e.ex.mu.Unlock()
		for i := len(e.ex.stdin) - 1; i >= 0; i-- {
			if strings.Contains(e.ex.stdin[i], `"ss-in"`) {
				return e.ex.stdin[i]
			}
		}
		return ""
	}
	user := fmt.Sprintf(`"name": "r%d"`, alice)
	if strings.Contains(relayConfig(), "sub-in") || cur().SubPort != 0 {
		t.Fatal("订阅中转 without need")
	}

	// the exit goes through the relay now
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"viaRelayId": rl.ID}), 200)
	e.idle()
	r := cur()
	if r.SubPort == 0 || r.SubKey == "" || !strings.Contains(relayConfig(), user) || e.s().pendingDeployOf(ctx, r) {
		t.Fatalf("port %d\n%s", r.SubPort, relayConfig())
	}
	var v subscriberView
	if e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d", alice), nil), 200).json(t, &v); v.ViaNodes != 1 {
		t.Fatalf("viaNodeCount %d", v.ViaNodes)
	}
	body, _ := preview("clash")
	if !strings.Contains(body, "dialer-proxy: 中转 · "+r.Name) || !strings.Contains(body, r.SubKey+":") {
		t.Fatalf("clash:\n%s", body)
	}
	if strings.Contains(body, r.Key) {
		t.Fatal("the shared key of the relay is in the subscription")
	}
	// Quantumult X dials the 转发端口 of the relay instead
	fwd := r.SubFwd
	if len(fwd) != 1 || fwd[0].Port == 0 || fwd[0].Exit != exit {
		t.Fatalf("forwards %+v", fwd)
	}
	if body, w := preview("quanx"); !strings.Contains(body, fmt.Sprintf("localhost:%d", fwd[0].Port)) || proxyWarned(w, "中转") || strings.Contains(body, r.SubKey) {
		t.Fatalf("quanx: %+v\n%s", w, body)
	}

	// the port is new: nothing answers in this test, so there is a reminder
	blocked := func() bool {
		al, _ := e.st.ListAlerts(ctx, false)
		for _, a := range al {
			if a.Kind == alertSubBlocked && strings.Contains(a.Message, fmt.Sprint(r.SubPort)) {
				return true
			}
		}
		return false
	}
	if !blocked() {
		t.Fatal("no reminder of the closed port")
	}

	// paused: the key is gone from the relay, the port is remembered
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": false}), 200)
	e.idle()
	if strings.Contains(relayConfig(), "sub-in") || cur().SubPort != r.SubPort || e.s().pendingDeployOf(ctx, cur()) {
		t.Fatalf("after pausing:\n%s", relayConfig())
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": true}), 200)
	e.idle()
	if !strings.Contains(relayConfig(), user) || cur().SubPort != r.SubPort {
		t.Fatal("the port must stay the same")
	}

	// not allowed on the exit any more
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"allServers": false, "serverIds": []int64{}}), 200)
	e.idle()
	if strings.Contains(relayConfig(), user) {
		t.Fatal("still on the relay")
	}

	// a new password is a new key here, too
	x, _ := e.st.GetSubscriber(ctx, alice)
	old := e.s().storedCreds(x)[relay.CredKey(rl.ID, relay.SubHopKey)].Password
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/subscribers/%d/password", alice), map[string]any{}), 200)
	e.idle()
	x, _ = e.st.GetSubscriber(ctx, alice)
	if now := e.s().storedCreds(x)[relay.CredKey(rl.ID, relay.SubHopKey)].Password; old == "" || now == "" || now == old {
		t.Fatalf("key %q → %q", old, now)
	}
}

func proxyWarned(ws []subscribe.Warning, sub string) bool {
	for _, w := range ws {
		if w.Proxy != "" && strings.Contains(w.Message, sub) {
			return true
		}
	}
	return false
}

// hopEnv is an exit server behind a relay, both deployed, and a subscriber.
func hopEnv(t *testing.T, relayBody map[string]any) (e *pushEnv, exit, rl, alice int64) {
	e = newPushEnv(t)
	exit = e.srv
	b := map[string]any{"name": "香港", "host": "localhost", "hostKeyFingerprint": apiTestFP, "roleRelay": true, "inbounds": []map[string]any{}}
	for k, v := range relayBody {
		b[k] = v
	}
	e.srv = e.mkServer(b).ID
	rl = e.srv
	e.deploy(202)
	e.idle()
	alice = e.create("alice")
	e.idle()
	e.put(exit, map[string]any{"viaRelayId": rl})
	return e, exit, rl, alice
}

func (e *pushEnv) put(id int64, body map[string]any) {
	e.t.Helper()
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", id), body), 200)
	e.idle()
}

func (e *pushEnv) relay(id int64) model.Relay {
	e.t.Helper()
	r, err := e.s().st.GetRelay(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// relayConfig is the newest config of the relay.
func (e *pushEnv) relayConfig() string {
	e.ex.mu.Lock()
	defer e.ex.mu.Unlock()
	for i := len(e.ex.stdin) - 1; i >= 0; i-- {
		if strings.Contains(e.ex.stdin[i], `"ss-in"`) {
			return e.ex.stdin[i]
		}
	}
	return ""
}

// The old port of an exit works until the exit has the new one.
func TestSubHopExitPortChange(t *testing.T) {
	e, exit, rl, _ := hopEnv(t, nil)
	r := e.relay(exit)
	old, sp := r.Inbounds[0].Port, r.Inbounds[0]
	now := listener(t)
	sp.Port = now
	e.put(exit, map[string]any{"inbounds": []model.InboundSpec{sp}})
	if c := e.relayConfig(); !strings.Contains(c, fmt.Sprint(old)) || !strings.Contains(c, fmt.Sprint(now)) {
		t.Fatalf("before the deploy: want ports %d and %d\n%s", old, now, c)
	}
	e.srv = exit
	e.deploy(202)
	e.idle()
	if c := e.relayConfig(); strings.Contains(c, fmt.Sprint(old)) || !strings.Contains(c, fmt.Sprint(now)) || e.s().pendingDeployOf(context.Background(), e.relay(rl)) {
		t.Fatalf("after the deploy: want only %d\n%s", now, c)
	}
}

// A relay an exit no longer goes through loses the keys and the reminder.
func TestSubHopLeavesRelay(t *testing.T) {
	gone := func(e *pushEnv, rl int64) {
		t.Helper()
		if strings.Contains(e.relayConfig(), "sub-in") || e.s().pendingDeployOf(context.Background(), e.relay(rl)) {
			t.Fatalf("still there:\n%s", e.relayConfig())
		}
		al, _ := e.st.ListAlerts(context.Background(), false)
		for _, a := range al {
			if a.Kind == alertSubBlocked {
				t.Fatalf("alert: %s", a.Message)
			}
		}
	}
	e, exit, rl, _ := hopEnv(t, nil)
	if !strings.Contains(e.relayConfig(), "sub-in") {
		t.Fatal("not there at first")
	}
	e.put(exit, map[string]any{"viaRelayId": 0})
	gone(e, rl)
	e.put(exit, map[string]any{"viaRelayId": rl})
	n := e.d.count()
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/uninstall", exit), map[string]any{"credentials": map[string]string{"password": "ssh-pw-123"}}), 202)
	e.idle()
	gone(e, rl)
	if n = e.d.count() - n; n != 2 {
		t.Errorf("%d logins, want the uninstall and one deploy", n)
	}
}

// After an upgrade nothing has changed, but the relay has no 订阅中转 yet.
func TestSubHopAfterUpgrade(t *testing.T) {
	e, exit, rl, alice := hopEnv(t, map[string]any{"enabled": true})
	ctx := context.Background()
	if err := e.s().st.SetRelaySub(ctx, rl, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.s().st.SetRelaySubState(ctx, rl, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.s().st.SetRelaySubState(ctx, exit, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.s().st.SetDeployedHash(ctx, rl, relay.SpecHash(e.relay(rl))); err != nil {
		t.Fatal(err)
	}
	var v subscriberView
	get := func() subscriberView {
		v = subscriberView{}
		e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d", alice), nil), 200).json(t, &v)
		return v
	}
	if get(); v.ViaNodes != 1 || len(v.ViaPending) != 1 || v.ViaPending[0] != "香港" {
		t.Fatalf("%+v", v)
	}
	n := e.d.count()
	start := func() {
		run, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		e.s().RunServerPush(run)
		e.idle()
	}
	start()
	if r := e.relay(rl); r.SubPort == 0 || r.SubHash == "" || e.d.count()-n != 1 {
		t.Fatalf("port %d, %d logins", r.SubPort, e.d.count()-n)
	}
	if get(); len(v.ViaPending) != 0 {
		t.Fatalf("%+v", v.ViaPending)
	}
	// and nothing more the next time
	n = e.d.count()
	start()
	if e.d.count() != n {
		t.Fatal("deployed again")
	}
}

// An edit of the relay itself waits for the owner when another server changes.
func TestSubHopLeavesOwnerEdits(t *testing.T) {
	e, exit, rl, _ := hopEnv(t, nil)
	e.put(rl, map[string]any{"exitAllowPrivate": true, "inbounds": []map[string]any{{"catalogId": "trojan", "port": listener(t)}}})
	n := e.d.count()
	e.put(exit, map[string]any{"name": "东京 2"})
	if e.d.count() != n {
		t.Fatal("deployed although nothing changed for subscribers")
	}
}

func (e *pushEnv) sub(id int64) (v subscriberView) {
	e.t.Helper()
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d", id), nil), 200).json(e.t, &v)
	return v
}

func (e *pushEnv) clash(id int64) (string, []subscribe.Warning) {
	e.t.Helper()
	var p struct {
		Body     string              `json:"body"`
		Warnings []subscribe.Warning `json:"warnings"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=clash", id), nil), 200).json(e.t, &p)
	return p.Body, p.Warnings
}

// 停用 of a relay only ends its checks: the nodes do not turn direct.
func TestSubHopDisabledRelay(t *testing.T) {
	e, _, rl, alice := hopEnv(t, nil)
	e.put(rl, map[string]any{"enabled": false})
	if body, w := e.clash(alice); !strings.Contains(body, "dialer-proxy") || len(w) != 0 || len(e.sub(alice).ViaPending) != 0 {
		t.Fatalf("%+v %+v", w, e.sub(alice).ViaPending)
	}
	// so the keys of new subscribers still go there
	bob := e.create("bob")
	e.idle()
	e.retry()
	if c := e.relayConfig(); !strings.Contains(c, fmt.Sprintf(`"r%d"`, bob)) || len(e.waiting()) != 0 || len(e.sub(bob).ViaPending) != 0 {
		t.Fatalf("waiting %v\n%s", e.waiting(), c)
	}
}

// Clients refresh hours after an exit got another address, so the old one
// stays on the relay after the deploy; not when the exit is another machine.
func TestSubHopExitAddressChange(t *testing.T) {
	e, exit, rl, _ := hopEnv(t, nil)
	port := e.relay(exit).Inbounds[0].Port
	e.put(exit, map[string]any{"serverAddress": "localhost"})
	e.create("bob") // deploys the exit
	e.idle()
	if c := e.relayConfig(); !strings.Contains(c, "127.0.0.1/32") || !strings.Contains(c, `"localhost"`) || e.s().pendingDeployOf(context.Background(), e.relay(rl)) {
		t.Fatalf("want both addresses of port %d\n%s", port, c)
	}
	e.put(exit, map[string]any{"host": "127.0.0.2"})
	if c := e.relayConfig(); strings.Contains(c, "127.0.0.1/32") {
		t.Fatalf("the old machine is still reachable\n%s", c)
	}
}

// A NAT relay without a free port says so instead of promising a deploy.
func TestSubHopNoPort(t *testing.T) {
	port := listener(t)
	nat := func(ports ...int) map[string]any {
		l := []map[string]any{}
		for _, p := range ports {
			l = append(l, map[string]any{"public": p, "local": p})
		}
		return map[string]any{"natPorts": l}
	}
	b := nat(port)
	b["listenPort"] = port
	e, _, rl, alice := hopEnv(t, b)
	alert := func() string {
		al, _ := e.st.ListAlerts(context.Background(), false)
		for _, a := range al {
			if a.Kind == alertSubBlocked {
				return a.Message
			}
		}
		return ""
	}
	v := e.sub(alice)
	_, w := e.clash(alice)
	if len(v.ViaPending) != 0 || len(v.ViaNoPort) != 1 || !strings.Contains(alert(), "NAT 端口") || len(w) != 1 || !strings.Contains(w[0].Message, "没有空闲端口") {
		t.Fatalf("%v %v %q %+v", v.ViaPending, v.ViaNoPort, alert(), w)
	}
	e.put(rl, nat(port, listener(t)))
	if v := e.sub(alice); len(v.ViaPending) != 1 || len(v.ViaNoPort) != 0 || !e.s().pendingDeployOf(context.Background(), e.relay(rl)) {
		t.Fatalf("with another port: %v %v", v.ViaPending, v.ViaNoPort)
	}
	e.srv = rl
	e.deploy(202)
	e.idle()
	if v := e.sub(alice); e.relay(rl).SubPort == 0 || len(v.ViaPending)+len(v.ViaNoPort) != 0 || strings.Contains(alert(), "空闲端口") {
		t.Fatalf("deployed: %v %v %q", v.ViaPending, v.ViaNoPort, alert())
	}
}

// Another machine under the same record has no 订阅中转 yet.
func TestSubHopRelayMoved(t *testing.T) {
	e, _, rl, alice := hopEnv(t, nil)
	n := e.d.count()
	e.put(rl, map[string]any{"host": "127.0.0.3", "hostKeyFingerprint": apiTestFP, "saveCredentials": true, "credentials": map[string]string{"password": "ssh-pw-123"}})
	if v := e.sub(alice); len(v.ViaPending) != 1 || !e.s().pendingDeployOf(context.Background(), e.relay(rl)) || e.d.count() != n {
		t.Fatalf("%v, %d deploys", v.ViaPending, e.d.count()-n)
	}
	e.create("bob")
	e.idle()
	if v := e.sub(alice); len(v.ViaPending) != 0 || e.s().pendingDeployOf(context.Background(), e.relay(rl)) {
		t.Fatalf("%v", v.ViaPending)
	}
}

// Nodes a client cannot chain are counted.
func TestSubHopDirectNodes(t *testing.T) {
	e, exit, rl, alice := hopEnv(t, nil)
	in := append(e.relay(exit).Inbounds, model.InboundSpec{})[:1]
	e.put(exit, map[string]any{"inbounds": []any{in[0], map[string]any{"catalogId": "hysteria2", "port": listener(t)}}})
	if v := e.sub(alice); v.ViaNodes != 2 || len(v.ViaDirect) != 0 {
		t.Fatalf("at an IP: %d %v", v.ViaNodes, v.ViaDirect)
	}
	e.put(exit, map[string]any{"serverAddress": "localhost"})
	// the relay has a 转发端口 for the hy2 node now
	if v := e.sub(alice); v.ViaNodes != 2 || len(v.ViaDirect) != 0 || v.ViaFwdReady != 2 {
		t.Fatalf("at a name: %d %v %d", v.ViaNodes, v.ViaDirect, v.ViaFwdReady)
	}
	if err := e.st.SetRelayFwd(context.Background(), rl, nil, nil); err != nil {
		t.Fatal(err)
	}
	if v := e.sub(alice); v.ViaNodes != 2 || v.ViaDirect["clash"] != 1 || v.ViaDirect["singbox"] != 0 || v.ViaFwdReady != 0 || len(v.ViaFwdPending) != 1 {
		t.Fatalf("at a name, no forward: %d %v %v", v.ViaNodes, v.ViaDirect, v.ViaFwdPending)
	}
}

// during runs f while the next job of the relay waits in Dial.
func (e *pushEnv) during(start, f func()) {
	e.t.Helper()
	e.d.mu.Lock()
	start()
	f()
	e.d.mu.Unlock()
	e.idle()
}

// A change undone while the relay is deployed for it is sent, too.
func TestSubHopUndoneDuringDeploy(t *testing.T) {
	e, exit, rl, _ := hopEnv(t, map[string]any{"listenPort": listener(t)})
	via := func(id int64) func() {
		return func() {
			e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"viaRelayId": id}), 200)
		}
	}
	e.during(via(0), via(rl))
	if r := e.relay(rl); e.s().hopPending(context.Background(), r) || !strings.Contains(e.relayConfig(), "sub-in") {
		t.Fatalf("the relay kept the config from in between\n%s", e.relayConfig())
	}
	n := e.d.count()
	e.retry()
	if e.d.count() != n || len(e.waiting()) != 0 {
		t.Fatal("deployed again")
	}
}

// An exit that starts using a relay during its first deploy gets there, too.
func TestSubHopFirstDeploy(t *testing.T) {
	e := newPushEnv(t)
	exit := e.srv
	e.create("alice")
	e.idle()
	rl := e.mkServer(map[string]any{"name": "香港", "host": "localhost", "hostKeyFingerprint": apiTestFP, "roleRelay": true,
		"listenPort": listener(t), "inbounds": []map[string]any{}}).ID
	e.srv = rl
	e.during(func() { e.deploy(202) }, func() {
		e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"viaRelayId": rl}), 200)
	})
	if r := e.relay(rl); r.SubPort == 0 || e.s().hopPending(context.Background(), r) {
		t.Fatal("no 订阅中转")
	}
}

// A relay whose 卸载 failed is not installed again because an exit leaves it.
func TestSubHopHeldAfterFailedUninstall(t *testing.T) {
	e, exit, rl, _ := hopEnv(t, nil)
	e.srv = rl
	e.d.set(&relay.Error{Code: relay.CodeInternal, Msg: "连不上"})
	e.uninstall()
	e.idle()
	if e.alert() != nil {
		t.Fatalf("nothing waits yet: %+v", e.alert())
	}
	e.d.set(nil)
	n := e.d.count()
	e.restart()
	e.put(exit, map[string]any{"viaRelayId": 0})
	e.retry()
	if a := e.alert(); e.d.count() != n || a == nil || !strings.Contains(a.Message, "卸载没有完成") {
		t.Fatalf("%d deploys, alert %+v", e.d.count()-n, a)
	}
	e.uninstall()
	e.idle()
	if len(e.waiting()) != 0 || e.alert() != nil {
		t.Fatalf("waiting %v, alert %+v", e.waiting(), e.alert())
	}
}
