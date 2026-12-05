package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/linkparse"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

func (e *pushEnv) preview(id int64, target string) (string, []subscribe.Warning) {
	e.t.Helper()
	var p struct {
		Body     string              `json:"body"`
		Warnings []subscribe.Warning `json:"warnings"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=%s", id, target), nil), 200).json(e.t, &p)
	if target == subscribe.TargetLinks {
		b, _ := base64.StdEncoding.DecodeString(p.Body)
		p.Body = string(b)
	}
	return p.Body, p.Warnings
}

func (e *pushEnv) fwdAlert() string {
	al, _ := e.st.ListAlerts(context.Background(), false)
	for _, a := range al {
		if a.Kind == alertFwdBlocked {
			return a.Message
		}
	}
	return ""
}

// relayInbound is the inbound of the newest relay config with tag.
func (e *pushEnv) relayInbound(tag string) map[string]any {
	e.t.Helper()
	var c struct {
		Inbounds []map[string]any `json:"inbounds"`
	}
	if err := json.Unmarshal([]byte(e.relayConfig()), &c); err != nil {
		e.t.Fatal(err)
	}
	for _, in := range c.Inbounds {
		if in["tag"] == tag {
			return in
		}
	}
	return nil
}

// A relay gets a 转发端口 for each node behind it; clients without chains
// dial it with the exit's node, and it follows the exit by itself.
func TestSubFwdLifecycle(t *testing.T) {
	e, exit, rl, alice := hopEnv(t, nil)
	ctx := context.Background()
	e.put(exit, map[string]any{"keepDirect": false}) // only the node at the 转发端口 (保留直连节点: keepdirect_test.go)
	ex := e.relay(exit)
	sp := ex.Inbounds[0]
	r := e.relay(rl)
	if len(r.SubFwd) != 1 || r.SubFwd[0].Key != sp.Key || r.SubFwd[0].Port == 0 || r.SubFwd[0].Host != "127.0.0.1" || r.SubFwd[0].DestPort != sp.Port {
		t.Fatalf("forwards %+v", r.SubFwd)
	}
	port := r.SubFwd[0].Port
	in := e.relayInbound(relay.FwdTag(exit, sp.Key))
	if in == nil || in["type"] != "direct" || in["override_address"] != "127.0.0.1" || in["override_port"] != float64(sp.Port) || in["listen_port"] != float64(port) {
		t.Fatalf("inbound %+v\n%s", in, e.relayConfig())
	}
	if e.s().pendingDeployOf(ctx, r) || e.s().hopPending(ctx, r) {
		t.Fatal("pending right after the deploy")
	}
	if v := e.sub(alice); v.ViaFwdReady != 1 || len(v.ViaFwdPending)+len(v.ViaFwdNoPort) != 0 {
		t.Fatalf("view %+v", v)
	}
	// nothing answers in this test: the port is named in a reminder
	if a := e.fwdAlert(); !strings.Contains(a, fmt.Sprint(port)) || !strings.Contains(a, "安全组") {
		t.Fatalf("alert %q", a)
	}

	addr := fmt.Sprintf("localhost:%d", port)
	for _, target := range []string{subscribe.TargetQuanX, subscribe.TargetLinks} {
		body, w := e.preview(alice, target)
		if !strings.Contains(body, addr) || strings.Contains(body, fmt.Sprint(sp.Port)) || proxyWarned(w, "直接连接") {
			t.Errorf("%s: %+v\n%s", target, w, body)
		}
	}
	// the link imports as the exit's node at the relay
	links, _ := e.preview(alice, subscribe.TargetLinks)
	nodes, errs := linkparse.Parse(links)
	if len(nodes) != 1 || len(errs) != 0 {
		t.Fatalf("%+v %+v", nodes, errs)
	}
	var o map[string]any
	json.Unmarshal(nodes[0].Outbound, &o)
	if o["server"] != "localhost" || o["server_port"] != float64(port) || fmt.Sprint(o["tls"]) == "" || !strings.Contains(string(nodes[0].Outbound), `"reality"`) {
		t.Fatalf("%s", nodes[0].Outbound)
	}
	if _, w := e.preview(alice, subscribe.TargetShadowrocket); proxyWarned(w, "中转") {
		t.Errorf("shadowrocket: %+v", w)
	}
	// Clash still goes through the 订阅中转
	if body, _ := e.preview(alice, subscribe.TargetClash); !strings.Contains(body, "dialer-proxy") || strings.Contains(body, addr) {
		t.Errorf("clash:\n%s", body)
	}

	// a new password: the relay gets the new key, the forward stays
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/subscribers/%d/password", alice), map[string]any{}), 200)
	e.idle()
	if r := e.relay(rl); len(r.SubFwd) != 1 || r.SubFwd[0].Port != port {
		t.Fatalf("after a new password %+v", r.SubFwd)
	}

	// the exit gets another port: the relay follows by itself
	now := listener(t)
	sp.Port = now
	e.put(exit, map[string]any{"inbounds": []model.InboundSpec{sp}})
	e.srv = exit
	e.deploy(202)
	e.idle()
	if in := e.relayInbound(relay.FwdTag(exit, sp.Key)); in == nil || in["override_port"] != float64(now) || in["listen_port"] != float64(port) {
		t.Fatalf("after the port change %+v", in)
	}
	if v := e.sub(alice); v.ViaFwdReady != 1 {
		t.Fatalf("view %+v", v)
	}

	// nobody may use the exit any more: the forward goes
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": false}), 200)
	e.idle()
	if r := e.relay(rl); len(r.SubFwd) != 0 || strings.Contains(e.relayConfig(), `"fwd-`) || e.fwdAlert() != "" {
		t.Fatalf("still there %+v\n%s", r.SubFwd, e.relayConfig())
	}
	if r := e.relay(rl); len(r.SubFwdKept) != 1 || r.SubFwdKept[0].Port != port {
		t.Fatalf("kept %+v", r.SubFwdKept)
	}
	// a paused subscriber is not sent to deploy the relay
	if v := e.sub(alice); len(v.ViaFwdPending)+len(v.ViaFwdNoPort) != 0 {
		t.Fatalf("view while disabled %+v", v)
	}
	// back again (a quota pause ends, a renewal): the same port, so the
	// security group and the clients' nodes stay right
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", alice), map[string]any{"enabled": true}), 200)
	e.idle()
	if r := e.relay(rl); len(r.SubFwd) != 1 || r.SubFwd[0].Port != port || len(r.SubFwdKept) != 0 {
		t.Fatalf("after enabling again %+v kept %+v (port was %d)", r.SubFwd, r.SubFwdKept, port)
	}
	if in := e.relayInbound(relay.FwdTag(exit, sp.Key)); in == nil || in["listen_port"] != float64(port) {
		t.Fatalf("inbound %+v", in)
	}
	// uninstalling or another host forgets it
	if err := e.st.SetRelayFwd(ctx, rl, nil, nil); err != nil {
		t.Fatal(err)
	}
	if r := e.relay(rl); len(r.SubFwd)+len(r.SubFwdKept) != 0 {
		t.Fatalf("%+v %+v", r.SubFwd, r.SubFwdKept)
	}
}

// Until the relay has the forward, the node is direct and says why.
func TestSubFwdPending(t *testing.T) {
	e, _, rl, alice := hopEnv(t, nil)
	if err := e.st.SetRelayFwd(context.Background(), rl, nil, nil); err != nil {
		t.Fatal(err)
	}
	if v := e.sub(alice); v.ViaFwdReady != 0 || len(v.ViaFwdPending) != 1 || v.ViaFwdPending[0] != "香港" {
		t.Fatalf("view %+v", v)
	}
	if !e.s().hopPending(context.Background(), e.relay(rl)) {
		t.Fatal("the relay must be redeployed")
	}
	if _, w := e.preview(alice, subscribe.TargetQuanX); !proxyWarned(w, "还没有部署这个节点的转发端口") {
		t.Fatalf("%+v", w)
	}
}

// A NAT relay with no port left for the forward says so.
func TestSubFwdNoPort(t *testing.T) {
	a, b := listener(t), listener(t)
	nat := func(ports ...int) map[string]any {
		l := []map[string]any{}
		for _, p := range ports {
			l = append(l, map[string]any{"public": p + 1, "local": p})
		}
		return map[string]any{"natPorts": l}
	}
	body := nat(a, b)
	body["listenPort"] = a
	e, _, rl, alice := hopEnv(t, body)
	r := e.relay(rl)
	if r.SubPort != b || len(r.SubFwd) != 1 || r.SubFwd[0].Port != 0 {
		t.Fatalf("sub %d, forwards %+v", r.SubPort, r.SubFwd)
	}
	if v := e.sub(alice); len(v.ViaFwdNoPort) != 1 || len(v.ViaFwdPending) != 0 {
		t.Fatalf("view %+v", v)
	}
	if !strings.Contains(e.fwdAlert(), "NAT 端口") {
		t.Fatalf("alert %q", e.fwdAlert())
	}
	if _, w := e.preview(alice, subscribe.TargetQuanX); !proxyWarned(w, "没有空闲端口转发") {
		t.Fatalf("%+v", w)
	}
	// one more port: another deploy helps now, and the forward is dialled at
	// its public number
	c := listener(t)
	e.put(rl, nat(a, b, c))
	if v := e.sub(alice); len(v.ViaFwdNoPort) != 0 || len(v.ViaFwdPending) != 1 {
		t.Fatalf("with another port %+v", v)
	}
	e.srv = rl
	e.deploy(202)
	e.idle()
	r = e.relay(rl)
	if len(r.SubFwd) != 1 || r.SubFwd[0].Port != c || e.fwdAlert() == "" || strings.Contains(e.fwdAlert(), "NAT 端口里多填") {
		t.Fatalf("forwards %+v, alert %q", r.SubFwd, e.fwdAlert())
	}
	if body, _ := e.preview(alice, subscribe.TargetLinks); !strings.Contains(body, fmt.Sprintf("localhost:%d", c+1)) {
		t.Fatalf("links:\n%s", body)
	}
}

// The links of a forwarded node keep naming the exit where a name counts.
func TestForwardedShareLinks(t *testing.T) {
	r := model.Relay{ID: 5, Host: "home.example.com", Inbounds: []model.InboundSpec{
		{Key: "ws", Protocol: "vless", Transport: "ws", Path: "/p", Security: "tls", TLSMode: "acme", Domain: "home.example.com", Port: 443},
		{Key: "vm", Protocol: "vmess", Transport: "ws", Path: "/v", Port: 8080},
		{Key: "re", Protocol: "vless", Security: "reality", RealityTarget: "www.apple.com", Port: 8443}}}
	sec := model.ServerSecrets{Inbounds: map[string]model.InboundSecret{"ws": {UUID: "u1"}, "vm": {UUID: "u2"}, "re": {UUID: "u3", RealityPublic: "pk", ShortID: "ab"}}}
	l := ForwardedShareLinks(r, r.Inbounds[0], sec, "n", "9.9.9.9", 20010)
	if len(l) != 1 || !strings.Contains(l[0].Text, "@9.9.9.9:20010?") || !strings.Contains(l[0].Text, "host=home.example.com") || !strings.Contains(l[0].Text, "sni=home.example.com") {
		t.Fatalf("%+v", l)
	}
	l = ForwardedShareLinks(r, r.Inbounds[1], sec, "n", "9.9.9.9", 20011)
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(l[0].Text, "vmess://"))
	var v map[string]any
	json.Unmarshal(raw, &v)
	if v["add"] != "9.9.9.9" || v["port"] != "20011" || v["host"] != "home.example.com" {
		t.Fatalf("%v", v)
	}
	l = ForwardedShareLinks(r, r.Inbounds[2], sec, "n", "9.9.9.9", 20012)
	if !strings.Contains(l[0].Text, "sni=www.apple.com") || strings.Contains(l[0].Text, "host=") {
		t.Fatalf("%+v", l)
	}
	// the server itself: unchanged
	own, _ := ShareLinks(r, r.Inbounds[0], sec, "n")
	if strings.Contains(own[0].Text, "host=") {
		t.Fatalf("%+v", own)
	}
}
