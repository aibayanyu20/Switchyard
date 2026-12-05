package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/linkparse"
	"switchyard/internal/subscribe"
)

// 保留直连节点: on for a new exit; its subscriptions get the node behind the
// relay and, after it, the same node direct at the exit's own port. Turning
// it off needs no deploy.
func TestKeepDirectRoundTrip(t *testing.T) {
	e, exit, rl, alice := hopEnv(t, nil)
	ex := e.relay(exit)
	if !ex.KeepDirect {
		t.Fatal("a new exit keeps the direct node")
	}
	var got struct {
		Server struct {
			KeepDirect bool `json:"keepDirect"`
		} `json:"server"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", exit), nil), 200).json(t, &got)
	if !got.Server.KeepDirect {
		t.Fatal("keepDirect not in the API")
	}
	sp := ex.Inbounds[0]
	port := e.relay(rl).SubFwd[0].Port

	links, w := e.preview(alice, subscribe.TargetLinks)
	nodes, errs := linkparse.Parse(links)
	if len(nodes) != 2 || len(errs) != 0 {
		t.Fatalf("%+v %+v\n%s", nodes, errs, links)
	}
	var o0, o1 map[string]any
	json.Unmarshal(nodes[0].Outbound, &o0)
	json.Unmarshal(nodes[1].Outbound, &o1)
	if o0["server_port"] != float64(port) || o1["server_port"] != float64(sp.Port) || nodes[1].Name != nodes[0].Name+" · 直连" {
		t.Fatalf("%s %s / %s %s", nodes[0].Name, nodes[0].Outbound, nodes[1].Name, nodes[1].Outbound)
	}
	if proxyWarned(w, "直接连接") {
		t.Errorf("the twin is no fallback: %+v", w)
	}
	clash, w := e.preview(alice, subscribe.TargetClash)
	if !strings.Contains(clash, "dialer-proxy") || !strings.Contains(clash, nodes[1].Name) || proxyWarned(w, "直接连接") {
		t.Errorf("clash: %+v\n%s", w, clash)
	}
	if v := e.sub(alice); v.ViaNodes != 1 || len(v.ViaDirect) != 0 || v.ViaKeepDirect != 1 || v.ViaKeepDirectFwd != 1 {
		t.Errorf("view %+v", v)
	}
	// without its 转发端口 the node has no twin in clients without chains:
	// the view does not count it for them
	saved := e.relay(rl)
	if err := e.st.SetRelayFwd(t.Context(), rl, nil, nil); err != nil {
		t.Fatal(err)
	}
	if v := e.sub(alice); v.ViaKeepDirect != 1 || v.ViaKeepDirectFwd != 0 {
		t.Errorf("no forward: view %+v", v)
	}
	if links, _ := e.preview(alice, subscribe.TargetLinks); strings.Contains(links, "%E7%9B%B4%E8%BF%9E") || strings.Contains(links, "直连") {
		t.Errorf("no forward, yet a twin in the links:\n%s", links)
	}
	if err := e.st.SetRelayFwd(t.Context(), rl, saved.SubFwd, saved.SubFwdKept); err != nil {
		t.Fatal(err)
	}

	e.put(exit, map[string]any{"keepDirect": false})
	if ex := e.relay(exit); ex.KeepDirect || e.s().pendingDeployOf(t.Context(), ex) {
		t.Fatalf("off: %+v", ex.KeepDirect)
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", exit), nil), 200).json(t, &got)
	if got.Server.KeepDirect {
		t.Fatal("still on")
	}
	links, _ = e.preview(alice, subscribe.TargetLinks)
	if nodes, _ := linkparse.Parse(links); len(nodes) != 1 {
		t.Fatalf("off: %+v", nodes)
	}
	if clash, _ := e.preview(alice, subscribe.TargetClash); strings.Contains(clash, "· 直连") {
		t.Errorf("off, clash:\n%s", clash)
	}
	e.put(exit, map[string]any{"keepDirect": true})
	if !e.relay(exit).KeepDirect {
		t.Fatal("on again")
	}
}
