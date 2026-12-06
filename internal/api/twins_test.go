package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/linkparse"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// serverNodes splits the generated nodes of server id into the nodes and
// their direct twins (v0.30).
func (e *pushEnv) serverNodes(id int64) (nodes, twins []model.Node) {
	e.t.Helper()
	all, err := e.st.ListNodes(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, n := range all {
		if n.ServerID == nil || *n.ServerID != id || n.ViaTwin { // relay variants: (*pushEnv).variants
			continue
		}
		if n.DirectTwin {
			twins = append(twins, n)
		} else {
			nodes = append(nodes, n)
		}
	}
	return nodes, twins
}

// pair is the one node of server id and its twin (nil = none).
func (e *pushEnv) pair(id int64) (model.Node, *model.Node) {
	e.t.Helper()
	nodes, twins := e.serverNodes(id)
	if len(nodes) != 1 || len(twins) > 1 {
		e.t.Fatalf("nodes %+v twins %+v", nodes, twins)
	}
	if len(twins) == 0 {
		return nodes[0], nil
	}
	return nodes[0], &twins[0]
}

// gatewayOutbounds are the outbounds of a compiled config by tag.
func gatewayOutbounds(t *testing.T, cfg string) map[string]map[string]any {
	t.Helper()
	var c struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(cfg), &c); err != nil {
		t.Fatalf("%v\n%s", err, cfg)
	}
	out := map[string]map[string]any{}
	for _, o := range c.Outbounds {
		out[fmt.Sprint(o["tag"])] = o
	}
	return out
}

func (e *pushEnv) currentConfig() map[string]map[string]any {
	e.t.Helper()
	var cc struct {
		Config string `json:"config"`
	}
	e.mustStatus(e.do("GET", "/api/config/current", nil), 200).json(e.t, &cc)
	return gatewayOutbounds(e.t, cc.Config)
}

// putApplied PUTs body to server id and returns the outbounds of the config
// that PUT applied.
func (e *pushEnv) putApplied(id int64, body map[string]any) map[string]map[string]any {
	e.t.Helper()
	var pr struct {
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", id), body), 200).json(e.t, &pr)
	e.idle()
	if pr.Apply.VersionID == 0 {
		e.t.Fatalf("not applied: %+v", pr.Apply)
	}
	var vr struct {
		Version struct {
			Config string `json:"config"`
		} `json:"version"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/config/versions/%d", pr.Apply.VersionID), nil), 200).json(e.t, &vr)
	return gatewayOutbounds(e.t, vr.Version.Config)
}

func nodeTag(id int64) string { return compiler.OutboundTag(model.NodeRef(id)) }

// 保留直连节点 on the gateway (v0.30): an exit behind a relay also gets the
// direct twin of each generated node, kept in sync with the node and the
// server's settings, with a stable id.
func TestDirectTwinsOnGateway(t *testing.T) {
	e, exit, rl, alice := hopEnv(t, nil)
	src, tw := e.pair(exit)
	if tw == nil {
		t.Fatal("no direct twin")
	}
	if src.RelayID == nil || *src.RelayID != rl || tw.RelayID != nil || !tw.Enabled || tw.ServerInbound != src.ServerInbound ||
		tw.Name != src.Name+" · 直连" || !sameJSON(tw.Outbound, src.Outbound) || tw.Source != src.Source {
		t.Fatalf("node %+v\ntwin %+v", src, *tw)
	}
	obs := e.currentConfig()
	relayed, direct := obs[nodeTag(src.ID)], obs[nodeTag(tw.ID)]
	if relayed == nil || relayed["detour"] != compiler.OutboundTag(model.RelayRef(rl)) {
		t.Fatalf("the node goes through the relay: %+v", relayed)
	}
	if direct == nil || direct["detour"] != nil || direct["server"] != relayed["server"] || direct["server_port"] != relayed["server_port"] {
		t.Fatalf("the twin dials the exit itself: %+v / %+v", direct, relayed)
	}
	var list struct {
		Nodes []map[string]any `json:"nodes"`
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &list)
	twins := 0
	for _, n := range list.Nodes {
		if n["directTwin"] == true {
			twins++
		}
	}
	if twins != 1 {
		t.Fatalf("directTwin in /api/nodes: %+v", list.Nodes)
	}
	// the server page still shows the node behind the relay
	var sv struct {
		Server relayView `json:"server"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", exit), nil), 200).json(t, &sv)
	if len(sv.Server.Inbounds) != 1 || sv.Server.Inbounds[0].NodeID == nil || *sv.Server.Inbounds[0].NodeID != src.ID {
		t.Fatalf("inbound view: %+v", sv.Server.Inbounds)
	}

	// a redeploy keeps the id (rules that picked the twin keep working)
	e.srv = exit
	e.deploy(202)
	e.idle()
	if _, again := e.pair(exit); again == nil || again.ID != tw.ID {
		t.Fatalf("redeploy: %+v (was %d)", again, tw.ID)
	}
	// subscriptions keep their own twin, after the node
	links, _ := e.preview(alice, subscribe.TargetLinks)
	if sn, _ := linkparse.Parse(links); len(sn) != 2 || sn[0].Name != src.Name || sn[1].Name != tw.Name {
		t.Fatalf("subscription: %+v", sn)
	}

	// a used twin blocks turning it off (nothing is changed)
	dev, err := e.st.CreateDevice(context.Background(), model.Device{Name: "tv", Username: "tv", Password: "pw-123456",
		Access: model.AccessSOCKS5, DefaultOutbound: model.NodeRef(tw.ID), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{{"keepDirect": false}, {"viaRelayId": nil}} {
		r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), body), 409)
		if !strings.Contains(string(r.body), "direct_twin_in_use") || !strings.Contains(string(r.body), "tv") {
			t.Fatalf("%v: %s", body, r.body)
		}
	}
	if ex := e.relay(exit); !ex.KeepDirect || ex.ViaRelayID == nil {
		t.Fatalf("changed anyway: %+v", ex)
	}
	if _, still := e.pair(exit); still == nil || still.ID != tw.ID {
		t.Fatal("twin removed anyway")
	}
	if err := e.st.DeleteDevice(context.Background(), dev.ID); err != nil {
		t.Fatal(err)
	}

	// off: gone from the gateway at once, no deploy
	obs = e.putApplied(exit, map[string]any{"keepDirect": false})
	if _, none := e.pair(exit); none != nil || obs[nodeTag(tw.ID)] != nil || obs[nodeTag(src.ID)] == nil {
		t.Fatalf("off: %+v", none)
	}
	if e.s().pendingDeployOf(context.Background(), e.relay(exit)) {
		t.Fatal("keepDirect asks for a deploy")
	}
	// on again: back, applied
	obs = e.putApplied(exit, map[string]any{"keepDirect": true})
	_, tw2 := e.pair(exit)
	if tw2 == nil || obs[nodeTag(tw2.ID)] == nil || obs[nodeTag(tw2.ID)]["detour"] != nil {
		t.Fatalf("on: %+v", tw2)
	}

	// a twin is managed: no own name, no delete
	r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", tw2.ID), map[string]any{"name": "别的名字"}), 400)
	if !strings.Contains(string(r.body), "直连节点的名字") {
		t.Fatalf("rename twin: %s", r.body)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", tw2.ID), map[string]any{"name": tw2.Name, "enabled": false}), 200)
	if _, off := e.pair(exit); off.Enabled {
		t.Fatal("a twin can be disabled on its own")
	}
	r = e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/nodes/%d", tw2.ID), nil), 409)
	if !strings.Contains(string(r.body), "同时保留直连节点") {
		t.Fatalf("delete twin: %s", r.body)
	}

	// no relay: no twin, the node is direct
	obs = e.putApplied(exit, map[string]any{"viaRelayId": nil})
	n, none := e.pair(exit)
	if none != nil || n.RelayID != nil || obs[nodeTag(tw2.ID)] != nil || obs[nodeTag(n.ID)]["detour"] != nil {
		t.Fatalf("no relay: %+v %+v", n, none)
	}
}

// Renaming a server renames its generated nodes, their twins and the
// subscription nodes (ids unchanged); a name given by hand is kept.
func TestServerRenameFollowsNodes(t *testing.T) {
	e, exit, _, alice := hopEnv(t, nil)
	src, tw := e.pair(exit)
	label := strings.TrimPrefix(src.Name, e.relay(exit).Name)
	if !strings.HasPrefix(label, " · ") || tw == nil {
		t.Fatalf("automatic name %q", src.Name)
	}
	e.put(exit, map[string]any{"name": "美国家宽"})
	n, nt := e.pair(exit)
	if n.ID != src.ID || nt.ID != tw.ID || n.Name != "美国家宽"+label || nt.Name != "美国家宽"+label+" · 直连" ||
		n.Source != "美国家宽" || nt.Source != "美国家宽" || n.ServerName != "美国家宽" {
		t.Fatalf("renamed: %+v / %+v", n, nt)
	}
	links, _ := e.preview(alice, subscribe.TargetLinks)
	if sn, _ := linkparse.Parse(links); len(sn) != 2 || sn[0].Name != n.Name || sn[1].Name != nt.Name {
		t.Fatalf("subscription: %+v", sn)
	}
	// renamed by hand: the twin follows, a later server rename keeps it
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n.ID), map[string]any{"name": "家宽 VLESS"}), 200)
	if _, nt := e.pair(exit); nt.Name != "家宽 VLESS · 直连" {
		t.Fatalf("twin after a hand rename: %q", nt.Name)
	}
	var pr struct {
		KeptNodeNames []string `json:"keptNodeNames"`
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"name": "丽萨美国"}), 200).json(t, &pr)
	e.idle()
	n, nt = e.pair(exit)
	if n.Name != "家宽 VLESS" || nt.Name != "家宽 VLESS · 直连" || n.Source != "丽萨美国" || nt.Source != "丽萨美国" ||
		len(pr.KeptNodeNames) != 1 || pr.KeptNodeNames[0] != "家宽 VLESS" {
		t.Fatalf("hand name kept: %+v / %+v %v", n, nt, pr.KeptNodeNames)
	}
	// a name from an older label (or an earlier version) that still starts
	// with the server's name follows it
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", n.ID), map[string]any{"name": "丽萨美国 · 旧的叫法"}), 200)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), map[string]any{"name": "美国家宽"}), 200).json(t, &pr)
	e.idle()
	if n, nt = e.pair(exit); n.Name != "美国家宽 · 旧的叫法" || nt.Name != "美国家宽 · 旧的叫法 · 直连" || len(pr.KeptNodeNames) != 0 {
		t.Fatalf("older automatic name: %+v / %+v %v", n, nt, pr.KeptNodeNames)
	}
}

// A twin a 规则方案 uses (rule target, custom group member) is in use:
// turning 保留直连节点 off or clearing the relay is refused (409), with a
// message of its own when the relay is cleared.
func TestDirectTwinUsedByProfile(t *testing.T) {
	e, exit, _, _ := hopEnv(t, nil)
	_, tw := e.pair(exit)
	if tw == nil {
		t.Fatal("no twin")
	}
	ref := string(model.NodeRef(tw.ID))
	for _, p := range []model.RuleProfile{
		{Name: "看视频", Rules: []model.ProfileRule{{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"youtube.com"}}, Target: ref}}},
		{Name: "分组", Groups: []model.ProfileGroup{{ID: 1, Name: "备用", Kind: model.GroupKindSelect, Members: []string{ref}}}},
	} {
		saved, err := e.st.SaveRuleProfile(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		for body, want := range map[string]string{"keepDirect": "保留直连节点", "viaRelayId": "去掉中转后"} {
			b := map[string]any{body: nil}
			if body == "keepDirect" {
				b[body] = false
			}
			r := e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exit), b), 409)
			if msg := string(r.body); !strings.Contains(msg, "direct_twin_in_use") || !strings.Contains(msg, "规则方案「"+p.Name+"」") ||
				!strings.Contains(msg, want) {
				t.Fatalf("%s: %s", body, msg)
			}
		}
		if ex := e.relay(exit); !ex.KeepDirect || ex.ViaRelayID == nil {
			t.Fatalf("changed anyway: %+v", ex)
		}
		if err := e.st.DeleteRuleProfile(context.Background(), saved.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.put(exit, map[string]any{"keepDirect": false})
	if _, none := e.pair(exit); none != nil {
		t.Fatal("twin left")
	}
}

// The PUT renames for a server or protocol name only, with the label of
// the deployed protocol; a transport change renames at the deploy.
func TestNodeRenames(t *testing.T) {
	sp := model.InboundSpec{Key: "a", Protocol: "vless", Transport: "ws", Security: "tls"}
	prev := model.Relay{Name: "google-tw", Inbounds: []model.InboundSpec{sp}}
	next := prev
	next.Inbounds = []model.InboundSpec{sp}
	next.Inbounds[0].Transport = "grpc"
	if r := nodeRenames(prev, next); len(r) != 0 {
		t.Fatalf("transport only: %+v", r)
	}
	next.Name = "台湾节点"
	r := nodeRenames(prev, next)["a"]
	if r.Old != "google-tw · VLESS ws TLS" || r.New != "台湾节点 · VLESS ws TLS" || r.OldPrefix != "google-tw · " || r.NewPrefix != "台湾节点 · " {
		t.Fatalf("server rename: %+v", r)
	}
	next.Name, next.Inbounds[0].Name = prev.Name, "我的 VLESS"
	if r := nodeRenames(prev, next)["a"]; r.Old != "google-tw · VLESS ws TLS" || r.New != "我的 VLESS" || r.OldPrefix != "" {
		t.Fatalf("protocol name: %+v", r)
	}
	names := autoNodeNames(next, model.InboundSpec{Protocol: "vless", Transport: "grpc"})
	if !slices.Contains(names, "google-tw · VLESS ws TLS") || !slices.Contains(names, "google-tw · VLESS grpc TLS") ||
		autoNodeNames(next, next.Inbounds[0]) != nil {
		t.Fatalf("auto names: %v", names)
	}
}
