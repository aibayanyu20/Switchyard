package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

// pickEnv is extraEnv with 丽萨美国 (r2) an extra relay of the exit: the
// exit's node (through 香港, rl), its 「· 经 丽萨美国」 node and its
// 「· 直连」 node.
func pickEnv(t *testing.T) (e *pushEnv, exit, rl, r2, alice int64, src, twin, variant model.Node) {
	e, exit, rl, r2, alice = extraEnv(t)
	e.put(exit, map[string]any{"viaExtraIds": []int64{r2}, "keepDirect": true})
	s, tw := e.pair(exit)
	if tw == nil || len(e.variants(exit)) != 1 {
		t.Fatalf("twin %+v variants %+v", tw, e.variants(exit))
	}
	return e, exit, rl, r2, alice, s, *tw, e.variants(exit)[0]
}

func (e *pushEnv) putSub(id int64, body map[string]any) subscriberView {
	e.t.Helper()
	var v subscriberView
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", id), body), 200).json(e.t, &v)
	e.idle()
	return v
}

func (e *pushEnv) subProblem(method, path string, body map[string]any, want string) {
	e.t.Helper()
	r := e.do(method, path, body)
	if r.status != 400 || !strings.Contains(string(r.body), want) || !strings.Contains(string(r.body), "订阅用户无效") {
		e.t.Fatalf("%v: want 400 %q, got %d %s", body, want, r.status, r.body)
	}
}

func pickBody(ids ...int64) map[string]any {
	return map[string]any{"allServers": false, "pickNodes": true, "serverIds": []int64{}, "nodeIds": ids}
}

// The body is checked: at least one node, at most 1000, node ids of 我的服务器.
func TestSubscriberNodesValidation(t *testing.T) {
	e, _, _, _, alice, src, _, _ := pickEnv(t)
	ms, err := e.st.CreateNodes(context.Background(), []model.Node{{Name: "手动", Enabled: true,
		Outbound: []byte(`{"type":"socks","server":"1.2.3.4","server_port":1080}`)}})
	if err != nil {
		t.Fatal(err)
	}
	many := make([]int64, 1001)
	for i := range many {
		many[i] = int64(i + 1)
	}
	path := fmt.Sprintf("/api/subscribers/%d", alice)
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{pickBody(), "请至少选一个节点，或者改选「全部服务器」"},
		{map[string]any{"allServers": false, "pickNodes": true}, "请至少选一个节点"},
		{pickBody(many...), "最多选 1000 个节点"},
		{pickBody(src.ID, 99999), "选中的节点有 1 个已经不在了，或者不是「我的服务器」的节点，请刷新页面后重新选择"},
		{pickBody(ms[0].ID, 99998), "选中的节点有 2 个已经不在了"},
		{pickBody(0), "节点编号无效"},
		{pickBody(-3, src.ID), "节点编号无效"},
	} {
		e.subProblem("PUT", path, c.body, c.want)
	}
	b := pickBody()
	b["name"] = "bob"
	e.subProblem("POST", "/api/subscribers", b, "请至少选一个节点")
	if got := e.sub(alice); !got.AllServers || got.PickNodes || got.NodeIDs == nil || len(got.NodeIDs) != 0 {
		t.Fatalf("unchanged: %+v", got.Subscriber)
	}
	// created in node mode, duplicates dropped, sorted
	b = pickBody(src.ID, src.ID)
	b["name"] = "bob"
	var v subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", b), 201).json(t, &v)
	if !v.PickNodes || !slices.Equal(v.NodeIDs, []int64{src.ID}) || v.Servers != 1 || len(v.ServerIDs) != 1 {
		t.Fatalf("created: %+v", v.Subscriber)
	}
	// JSON: always arrays
	r := e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d", alice), nil), 200)
	var raw map[string]any
	if err := json.Unmarshal(r.body, &raw); err != nil {
		t.Fatal(err)
	}
	if l, ok := raw["nodeIds"].([]any); !ok || len(l) != 0 || raw["pickNodes"] != false {
		t.Fatalf("json: %s", r.body)
	}
}

// Precedence: allServers:true wins; an old client that only knows
// allServers / serverIds keeps node mode; pickNodes:false goes to servers.
func TestSubscriberNodesPrecedence(t *testing.T) {
	e, exit, _, _, alice, src, twin, _ := pickEnv(t)
	v := e.putSub(alice, pickBody(twin.ID, src.ID))
	want := []int64{src.ID, twin.ID}
	slices.Sort(want)
	if !v.PickNodes || v.AllServers || !slices.Equal(v.NodeIDs, want) || !slices.Equal(v.ServerIDs, []int64{exit}) || v.Servers != 1 {
		t.Fatalf("node mode: %+v", v.Subscriber)
	}
	v = e.putSub(alice, map[string]any{"allServers": false, "serverIds": []int64{exit, 12345}})
	if !v.PickNodes || !slices.Equal(v.NodeIDs, want) || !slices.Equal(v.ServerIDs, []int64{exit}) {
		t.Fatalf("an old client keeps node mode: %+v", v.Subscriber)
	}
	v = e.putSub(alice, map[string]any{"name": "alice2"})
	if !v.PickNodes || !slices.Equal(v.NodeIDs, want) {
		t.Fatalf("other fields keep node mode: %+v", v.Subscriber)
	}
	v = e.putSub(alice, map[string]any{"allServers": true, "pickNodes": true, "nodeIds": []int64{src.ID}})
	if v.PickNodes || !v.AllServers || len(v.NodeIDs) != 0 || len(v.ServerIDs) != 0 {
		t.Fatalf("allServers wins: %+v", v.Subscriber)
	}
	e.putSub(alice, pickBody(src.ID))
	v = e.putSub(alice, map[string]any{"allServers": false, "pickNodes": false, "serverIds": []int64{exit}, "nodeIds": []int64{}})
	if v.PickNodes || v.AllServers || len(v.NodeIDs) != 0 || !slices.Equal(v.ServerIDs, []int64{exit}) {
		t.Fatalf("servers: %+v", v.Subscriber)
	}
}

// The relays a node-mode user is on: the relay each chosen node goes through.
func TestSubscriberNodesHops(t *testing.T) {
	e, exit, rl, r2, alice, src, twin, variant := pickEnv(t)
	s := e.s()
	ctx := context.Background()
	count := func(rid int64) (hop, fwd int) {
		r := e.relay(rid)
		h, err := s.hopUsers(ctx, r, false)
		if err != nil {
			t.Fatal(err)
		}
		f, err := s.hopForwards(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return len(h), len(f)
	}
	if h, f := count(rl); h != 1 || f != 1 {
		t.Fatalf("all: %d %d on the main relay", h, f)
	}
	if h, f := count(r2); h != 1 || f != 1 {
		t.Fatalf("all: %d %d on the extra relay", h, f)
	}
	// only the 直连 node: no relay
	e.putSub(alice, pickBody(twin.ID))
	if h, f := count(rl); h != 0 || f != 0 {
		t.Fatalf("twin only: %d %d on the main relay", h, f)
	}
	if h, f := count(r2); h != 0 || f != 0 {
		t.Fatalf("twin only: %d %d on the extra relay", h, f)
	}
	if v := e.sub(alice); v.Servers != 1 || v.ViaNodes != 0 || v.ViaAltNodes != 0 || v.ViaKeepDirect != 0 {
		t.Fatalf("twin only view: %+v", v)
	}
	// only 「· 经 丽萨美国」: the extra relay, not the main one
	e.putSub(alice, pickBody(variant.ID))
	if h, f := count(rl); h != 0 || f != 0 {
		t.Fatalf("variant only: %d %d on the main relay", h, f)
	}
	if h, f := count(r2); h != 1 || f != 1 {
		t.Fatalf("variant only: %d %d on the extra relay", h, f)
	}
	if hf, _ := s.hopForwards(ctx, e.relay(r2)); hf[0].Exit != exit {
		t.Fatalf("forward: %+v", hf)
	}
	if v := e.sub(alice); v.ViaNodes != 0 || v.ViaAltNodes != 1 || len(v.ViaPending) != 0 || len(v.ViaAltPending) != 0 {
		t.Fatalf("variant only view: %+v", v)
	}
	// only the node: the main relay
	e.putSub(alice, pickBody(src.ID))
	if h, _ := count(rl); h != 1 {
		t.Fatalf("node only: %d on the main relay", h)
	}
	if h, f := count(r2); h != 0 || f != 0 {
		t.Fatalf("node only: %d %d on the extra relay", h, f)
	}
	if v := e.sub(alice); v.ViaNodes != 1 || v.ViaAltNodes != 0 || v.ViaKeepDirect != 0 {
		t.Fatalf("node only view: %+v", v)
	}
	// the node and its twin
	if v := e.putSub(alice, pickBody(src.ID, twin.ID)); v.ViaNodes != 1 || v.ViaKeepDirect != 1 || v.ViaAltNodes != 0 {
		t.Fatalf("node + twin view: %+v", v)
	}
}

// Choosing every node gives exactly what 全部服务器 gives: the same users on
// the exit, the same hop users and forwards, the same profile, and nothing
// to redeploy. Going back to 全部 gives the old state again.
func TestSubscriberNodesAllEqualsAll(t *testing.T) {
	e, exit, rl, r2, alice, src, twin, variant := pickEnv(t)
	s := e.s()
	ctx := context.Background()
	state := func() string {
		var b strings.Builder
		for _, id := range []int64{exit, rl, r2} {
			r := e.relay(id)
			o, err := s.serverOptionsP(ctx, r, false)
			if err != nil {
				t.Fatal(err)
			}
			j, _ := json.Marshal(o)
			fmt.Fprintf(&b, "%d %s %s %s %v\n", id, j, r.SubHash, r.DeployedHash, s.pendingDeployOf(ctx, r))
		}
		sub, err := e.st.GetSubscriber(ctx, alice)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.buildProfile(ctx, sub, "", "")
		if err != nil {
			t.Fatal(err)
		}
		j, _ := json.Marshal(p.Proxies)
		b.Write(j)
		for _, target := range []string{subscribe.TargetClash, subscribe.TargetQuanX, subscribe.TargetLinks} {
			body, _ := e.preview(alice, target)
			b.WriteString("\n" + body)
		}
		return b.String()
	}
	viewOf := func() string {
		v := e.sub(alice)
		v.Subscriber = model.Subscriber{}
		j, _ := json.Marshal(v)
		return string(j)
	}
	all, allView := state(), viewOf()
	if len(e.waiting()) != 0 {
		t.Fatalf("waiting: %v", e.waiting())
	}
	e.putSub(alice, pickBody(variant.ID, src.ID, twin.ID))
	if got := state(); got != all {
		t.Fatalf("every node ≠ 全部服务器:\n%s\n---\n%s", got, all)
	}
	if got := viewOf(); got != allView {
		t.Fatalf("view:\n%s\n---\n%s", got, allView)
	}
	if len(e.waiting()) != 0 {
		t.Fatalf("waiting: %v", e.waiting())
	}
	e.putSub(alice, map[string]any{"allServers": false, "pickNodes": false, "serverIds": []int64{exit}, "nodeIds": []int64{}})
	if got := state(); got != all {
		t.Fatalf("选择服务器 ≠ 全部服务器:\n%s\n---\n%s", got, all)
	}
	e.putSub(alice, map[string]any{"allServers": true})
	if got := state(); got != all {
		t.Fatalf("back to 全部服务器:\n%s\n---\n%s", got, all)
	}
}

// The profile of a node-mode user has the chosen nodes only: a node alone,
// with its twin, a 「· 经 X」 node alone (NoDirect), a 「· 直连」 node alone.
func TestSubscriberNodesProfile(t *testing.T) {
	e, _, _, r2, alice, src, twin, variant := pickEnv(t)
	s := e.s()
	ctx := context.Background()
	profile := func(ids ...int64) []subscribe.Proxy {
		t.Helper()
		e.putSub(alice, pickBody(ids...))
		sub, err := e.st.GetSubscriber(ctx, alice)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.buildProfile(ctx, sub, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return p.Proxies
	}
	if p := profile(src.ID); len(p) != 1 || p[0].NodeID != src.ID || p[0].KeepDirect || len(p[0].Alts) != 0 || p[0].Via == nil || p[0].NoDirect {
		t.Fatalf("node only: %+v", p)
	}
	if p := profile(src.ID, twin.ID); len(p) != 1 || !p[0].KeepDirect || p[0].TwinNodeID != twin.ID || len(p[0].Alts) != 0 {
		t.Fatalf("node + twin: %+v", p)
	}
	if p := profile(src.ID, variant.ID); len(p) != 1 || p[0].KeepDirect || len(p[0].Alts) != 1 || p[0].Alts[0].NodeID != variant.ID {
		t.Fatalf("node + variant: %+v", p)
	}
	p := profile(variant.ID)
	if len(p) != 1 || p[0].Name != variant.Name || p[0].NodeID != variant.ID || !p[0].NoDirect || p[0].Via == nil || p[0].Via.ID != r2 ||
		p[0].Link != "" || p[0].KeepDirect || len(p[0].Alts) != 0 || p[0].Fwd == nil {
		t.Fatalf("variant only: %+v", p)
	}
	clash, _ := e.preview(alice, subscribe.TargetClash)
	if !strings.Contains(clash, variant.Name) || strings.Contains(clash, "name: "+src.Name+"\n") || strings.Contains(clash, twin.Name) {
		t.Fatalf("variant only, clash:\n%s", clash)
	}
	if links, _ := e.preview(alice, subscribe.TargetLinks); len(strings.Split(links, "\n")) != 1 || !strings.Contains(links, "@127.0.0.3:") {
		t.Fatalf("variant only, links (its 转发端口 on 丽萨美国):\n%s", links)
	}
	p = profile(twin.ID)
	if len(p) != 1 || p[0].Name != twin.Name || p[0].NodeID != twin.ID || p[0].Via != nil || p[0].Fwd != nil || p[0].NoDirect || p[0].Link == "" {
		t.Fatalf("twin only: %+v", p)
	}
	if links, _ := e.preview(alice, subscribe.TargetLinks); len(strings.Split(links, "\n")) != 1 || !strings.Contains(links, "@127.0.0.1:") {
		t.Fatalf("twin only, links (the exit itself):\n%s", links)
	}
	if p := profile(variant.ID, twin.ID); len(p) != 2 || p[0].NodeID != variant.ID || p[1].NodeID != twin.ID {
		t.Fatalf("variant + twin: %+v", p)
	}
}

// A node-mode user whose chosen nodes are all gone (here: 保留直连 turned
// off) can still be paused, resumed and renamed; only choosing again
// (pickNodes / nodeIds in the body) asks for at least one node.
func TestSubscriberNodesEmptyAfterCascade(t *testing.T) {
	e, exit, _, _, alice, _, twin, _ := pickEnv(t)
	e.putSub(alice, pickBody(twin.ID))
	e.put(exit, map[string]any{"keepDirect": false})
	if got := e.sub(alice); !got.PickNodes || len(got.NodeIDs) != 0 {
		t.Fatalf("cascade: %+v", got.Subscriber)
	}
	if v := e.putSub(alice, map[string]any{"enabled": false}); v.Enabled || !v.PickNodes || len(v.NodeIDs) != 0 {
		t.Fatalf("paused: %+v", v.Subscriber)
	}
	if v := e.putSub(alice, map[string]any{"enabled": true, "name": "alice2"}); !v.Enabled || v.Name != "alice2" || !v.PickNodes {
		t.Fatalf("resumed: %+v", v.Subscriber)
	}
	path := fmt.Sprintf("/api/subscribers/%d", alice)
	e.subProblem("PUT", path, map[string]any{"nodeIds": []int64{}}, "请至少选一个节点")
	e.subProblem("PUT", path, map[string]any{"pickNodes": true}, "请至少选一个节点")
}
