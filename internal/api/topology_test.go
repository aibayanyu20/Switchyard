package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

type topoJSON struct {
	Live      topoLive       `json:"live"`
	Inbounds  []topoInbound  `json:"inbounds"`
	Clients   []topoClient   `json:"clients"`
	Outbounds []topoOutbound `json:"outbounds"`
	Summary   topoSummary    `json:"summary"`
}

func (e *testEnv) topo(query string) topoJSON {
	e.t.Helper()
	var tj topoJSON
	e.mustStatus(e.do("GET", "/api/topology"+query, nil), 200).json(e.t, &tj)
	return tj
}

func (tj topoJSON) client(id string) *topoClient {
	for i := range tj.Clients {
		if tj.Clients[i].ID == id {
			return &tj.Clients[i]
		}
	}
	return nil
}

func (tj topoJSON) outbound(ref string) *topoOutbound {
	for i := range tj.Outbounds {
		if string(tj.Outbounds[i].Ref) == ref {
			return &tj.Outbounds[i]
		}
	}
	return nil
}

func routesString(rs []topoRoute) string {
	var b []string
	for _, r := range rs {
		b = append(b, string(r.Layer)+">"+string(r.Outbound)+"("+itoa(int64(r.Rules))+","+itoa(int64(r.First))+")")
	}
	return strings.Join(b, " ")
}

func TestTopologyEmpty(t *testing.T) {
	e, _, _ := newActivityEnv(t)
	r := e.mustStatus(e.do("GET", "/api/topology", nil), 200)
	for _, want := range []string{`"clients":[]`, `"available":false`, `"polledAt":null`} {
		if !strings.Contains(string(r.body), want) {
			t.Fatalf("missing %s in %s", want, r.body)
		}
	}
	tj := e.topo("")
	if len(tj.Outbounds) != 1 || tj.Outbounds[0].Ref != model.OutboundDirect || tj.Outbounds[0].Label != "直连" {
		t.Fatalf("outbounds %+v", tj.Outbounds)
	}
	if len(tj.Inbounds) != 1 || tj.Inbounds[0].ID != "proxy" || tj.Inbounds[0].Port != 1080 || !tj.Inbounds[0].Enabled {
		t.Fatalf("inbounds %+v", tj.Inbounds)
	}
	if tj.Live.IntervalSec != 10 {
		t.Fatalf("interval %d", tj.Live.IntervalSec)
	}
}

func TestTopologyLayers(t *testing.T) {
	e, _, _ := newActivityEnv(t)
	ctx := context.Background()
	a := e.mkNode("A")
	x := e.mkNode("X")
	aRef, xRef := "node:"+itoa(a), "node:"+itoa(x)
	e.mustStatus(e.do("PUT", "/api/nodes/"+itoa(a)+"/rules", map[string]any{"rules": []any{domainRule(xRef, "n.example")}}), 200)
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		domainRule("direct", "g1.example"), domainRule("block", "ads.example"), domainRule("direct", "g2.example"),
		map[string]any{"match": map[string]any{"domain": []string{"off.example"}}, "outbound": "direct", "enabled": false},
	}}), 200)
	d := e.mkDevice(map[string]any{"name": "pc", "username": "pc", "defaultOutbound": aRef,
		"rules": []any{domainRule(aRef, "d.example"),
			map[string]any{"match": map[string]any{"domain": []string{"off.example"}}, "outbound": "block", "enabled": false}}})

	tj := e.topo("")
	c := tj.client("device:" + itoa(d.ID))
	if c == nil {
		t.Fatalf("no client %+v", tj.Clients)
	}
	// device(0,1 disabled) node(2) global(3,4,5,6 disabled)
	want := "device>" + aRef + "(1,0) node>" + xRef + "(1,2) global>direct(2,3) global>block(1,4) default>" + aRef + "(0,-1)"
	if got := routesString(c.Routes); got != want {
		t.Fatalf("routes\n got %s\nwant %s", got, want)
	}
	if c.Mode != "proxy" || strings.Join(c.Inbounds, ",") != "proxy" || !c.Enabled || c.Live == nil {
		t.Fatalf("client %+v", c)
	}
	// Outbounds: direct, nodes (A then X: same client count, by name), block last.
	var refs []string
	for _, o := range tj.Outbounds {
		refs = append(refs, string(o.Ref))
	}
	if strings.Join(refs, ",") != "direct,"+aRef+","+xRef+",block" {
		t.Fatalf("outbound order %v", refs)
	}
	if o := tj.outbound(aRef); o.Label != "A" || o.Kind != "node" || o.NodeID != a || o.Clients != 1 || !o.Enabled || o.Protocol != "socks" {
		t.Fatalf("node A %+v", o)
	}
	if tj.Summary.Devices != 1 || tj.Summary.Nodes != 2 || tj.Summary.UnusedNodes != 0 {
		t.Fatalf("summary %+v", tj.Summary)
	}

	dev, _ := e.st.GetDevice(ctx, d.ID)
	dev.InheritGlobalRules = false
	if _, err := e.st.UpdateDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	tj = e.topo("")
	if got := routesString(tj.client("device:" + itoa(d.ID)).Routes); got != "device>"+aRef+"(1,0) node>"+xRef+"(1,2) default>"+aRef+"(0,-1)" {
		t.Fatalf("without global: %s", got)
	}
	if tj.outbound("block") != nil {
		t.Fatal("unreferenced block drawn")
	}

	dev.Enabled = false
	if _, err := e.st.UpdateDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	tj = e.topo("")
	if c := tj.client("device:" + itoa(d.ID)); c.Enabled || c.Routes == nil || len(c.Routes) != 0 {
		t.Fatalf("disabled device %+v", c)
	}
	if tj.Summary.UnusedNodes != 2 {
		t.Fatalf("unused nodes %+v", tj.Summary)
	}
}

const connsJSON2 = `{"connections":[
 {"chains":["direct"],"download":1192,"id":"1","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev-01 => route(direct)","upload":178},
 {"chains":["node-3"],"download":2000,"id":"2","metadata":{"type":"mixed/in-mixed"},"rule":"network=tcp auth_user=dev-01 domain_suffix=example.com port=443 => route(node-3)","upload":22},
 {"chains":["node-3"],"download":5,"id":"3","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => route(node-3)","upload":6},
 {"chains":["direct"],"download":9,"id":"4","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=[x y] => route(direct)","upload":9},
 {"chains":["direct"],"download":9,"id":"5","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=ghost => route(direct)","upload":9},
 {"download":50,"id":"6","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => route(node-3)","upload":40},
 {"chains":["weird"],"download":1,"id":"7","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => final","upload":1}
]}`

func TestTopologyLiveFlows(t *testing.T) {
	e, fc, clock := newActivityEnv(t)
	d1 := e.mkDevice(map[string]any{"name": "d1", "username": "dev-01"})
	d2 := e.mkDevice(map[string]any{"name": "d2", "username": "dev_2"})

	fc.set(200, connsJSON)
	e.srv.pollActivity(context.Background())
	tj := e.topo("")
	if !tj.Live.Available || tj.Live.PolledAt == nil || tj.Live.Unmapped != 0 {
		t.Fatalf("live %+v", tj.Live)
	}
	c1 := tj.client("device:" + itoa(d1.ID))
	if len(c1.Live) != 2 || c1.Live[0].Outbound != "direct" || c1.Live[1].Outbound != "node:3" || c1.Live[0].Via != "proxy" {
		t.Fatalf("d1 live %+v", c1.Live)
	}
	if c1.Totals.Connections != 2 || c1.Totals.Upload != 100 || c1.Totals.Download != 1192 || c1.Totals.UpRate != 0 || c1.Totals.DownRate != 0 {
		t.Fatalf("d1 totals (first poll must have rate 0) %+v", c1.Totals)
	}
	if !c1.Online {
		t.Fatal("d1 offline")
	}
	// node 3 does not exist: drawn as missing.
	if o := tj.outbound("node:3"); o == nil || !o.Missing || o.Label != "节点 #3（已删除）" || o.Totals.Connections != 2 {
		t.Fatalf("node:3 %+v", o)
	}
	if tj.Summary.Totals.Connections != 3 {
		t.Fatalf("summary totals (multi-user / ghost must be skipped) %+v", tj.Summary.Totals)
	}

	clock.Add(int64(10 * time.Second))
	fc.set(200, connsJSON2)
	e.srv.pollActivity(context.Background())
	tj = e.topo("")
	c1 = tj.client("device:" + itoa(d1.ID))
	if f := c1.Live[0]; f.UpRate != 10 || f.DownRate != 100 || f.Connections != 1 {
		t.Fatalf("d1 direct %+v", f)
	}
	if f := c1.Live[1]; f.UpRate != 0 || f.DownRate != 100 {
		t.Fatalf("d1 node-3 %+v", f)
	}
	// d2: conn 3 unchanged (rate 0), conn 6 without chains falls back to the
	// rule text and is new (its whole byte count / 10 s); conn 7 is unmapped.
	c2 := tj.client("device:" + itoa(d2.ID))
	if len(c2.Live) != 1 || c2.Live[0].Outbound != "node:3" || c2.Live[0].Connections != 2 || c2.Live[0].UpRate != 4 || c2.Live[0].DownRate != 5 {
		t.Fatalf("d2 live %+v", c2.Live)
	}
	if tj.Live.Unmapped != 1 {
		t.Fatalf("unmapped %d", tj.Live.Unmapped)
	}
	// v0.16: the device's activity rate matches its flows here (conn 7's
	// single byte truncates away over 10 s) ...
	var act activityJSON
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &act)
	if d := act.Devices["dev_2"]; d.UpRate != 4 || d.DownRate != 5 {
		t.Fatalf("dev_2 activity rate %+v", d)
	}
	if d := act.Devices["dev-01"]; d.UpRate != 10 || d.DownRate != 200 {
		t.Fatalf("dev-01 activity rate %+v", d)
	}
	// ... and it includes the unmapped conn 7, which no flow carries: +1 s,
	// conn 7 moves 100 / 300 bytes, everything else is unchanged.
	clock.Add(int64(time.Second))
	fc.set(200, strings.Replace(connsJSON2, `"download":1,"id":"7","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => final","upload":1`,
		`"download":301,"id":"7","metadata":{"type":"mixed/in-mixed"},"rule":"auth_user=dev_2 => final","upload":101`, 1))
	e.srv.pollActivity(context.Background())
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &act)
	if d := act.Devices["dev_2"]; d.UpRate != 100 || d.DownRate != 300 {
		t.Fatalf("dev_2 activity rate with unmapped conn 7 %+v", d)
	}
	tj = e.topo("")
	if c2 := tj.client("device:" + itoa(d2.ID)); len(c2.Live) != 1 || c2.Live[0].UpRate != 0 || c2.Live[0].DownRate != 0 {
		t.Fatalf("d2 flows must not carry the unmapped conn %+v", c2.Live)
	}
	if d := act.Devices["dev-01"]; d.UpRate != 0 || d.DownRate != 0 {
		t.Fatalf("dev-01 unchanged conns %+v", d)
	}

	// Poll failure: flows cleared, unavailable; static routes kept.
	fc.set(500, "boom")
	e.srv.pollActivity(context.Background())
	tj = e.topo("")
	if tj.Live.Available || len(tj.client("device:"+itoa(d1.ID)).Live) != 0 || len(tj.client("device:"+itoa(d1.ID)).Routes) != 1 {
		t.Fatalf("after failure %+v", tj)
	}
}

func TestTopologyGateway(t *testing.T) {
	e, _, _ := newActivityEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	ctx := context.Background()
	tv := e.mkDevice(map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"192.168.1.10"}})
	both := e.mkDevice(map[string]any{"name": "Laptop", "sourceIps": []string{"192.168.1.11"}})
	proxy := e.mkDevice(map[string]any{"name": "box"})
	proxy2 := e.mkDevice(map[string]any{"name": "Alpha"})
	e.mustStatus(e.do("PUT", "/api/rules/global", map[string]any{"rules": []any{
		domainRule("block", "ads.example"), domainRule("block", "ads2.example"),
	}}), 200)

	// Gateway disabled: no tun inbound, no discovered / unknown clients.
	tj := e.topo("")
	if len(tj.Inbounds) != 1 || tj.client("unknown") != nil {
		t.Fatalf("gateway off %+v", tj)
	}
	if c := tj.client("device:" + itoa(tv.ID)); c.Mode != "gateway" || len(c.Inbounds) != 0 || c.Routes == nil || len(c.Routes) != 0 {
		t.Fatalf("tv while gateway off (no inbound, so no routes) %+v", c)
	}
	if c := tj.client("device:" + itoa(both.ID)); c.Mode != "proxy" || strings.Join(c.Inbounds, ",") != "proxy" {
		t.Fatalf("laptop while gateway off is proxy-only %+v", c)
	}
	if o := tj.outbound("direct"); o == nil || o.Clients != 3 {
		t.Fatalf("direct clients while gateway off (tv excluded) %+v", o)
	}

	st, _ := e.st.GetSettings(ctx)
	st.Gateway.Enabled = true
	st.Gateway.UnknownPolicy = model.UnknownAllow
	_ = e.st.SaveSettings(ctx, st)
	// Enabled but not active: inbound present, inactive, with an error.
	tj = e.topo("")
	if len(tj.Inbounds) != 2 || tj.Inbounds[1].ID != "gateway" || tj.Inbounds[1].Active || tj.Inbounds[1].Error == "" ||
		tj.Inbounds[1].Listen != "192.168.1.5" {
		t.Fatalf("inactive gateway inbound %+v", tj.Inbounds)
	}

	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	conns := []clashConnection{
		{ID: "a", Chains: []string{"direct"}, Rule: "inbound=in-tun source_ip_cidr=192.168.1.10/32 => route(direct)", Upload: 10, Download: 100,
			Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.10"}},
		{ID: "b", Chains: []string{"direct"}, Rule: "inbound=in-tun => route(direct)", Upload: 5, Download: 50,
			Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.37"}},
		{ID: "c", Rule: "inbound=in-tun => route(direct)", Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "172.17.0.2"}}, // not LAN
		{ID: "d", Chains: []string{"direct"}, Rule: "auth_user=" + proxy.Username + " => route(direct)", Upload: 3, Download: 4,
			Metadata: clashMetadata{Type: "mixed/in-proxy"}},
		{ID: "e", Chains: []string{"direct"}, Metadata: clashMetadata{Type: "direct/in-dns"}},
	}
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	tj = e.topo("")
	if !tj.Inbounds[1].Active || tj.Inbounds[1].Error != "" {
		t.Fatalf("active gateway inbound %+v", tj.Inbounds[1])
	}
	// Order: proxy devices by name (Alpha, box), both (Laptop), gateway (tv),
	// discovered, unknown.
	var ids []string
	for _, c := range tj.Clients {
		ids = append(ids, c.ID)
	}
	wantIDs := []string{"device:" + itoa(proxy2.ID), "device:" + itoa(proxy.ID), "device:" + itoa(both.ID), "device:" + itoa(tv.ID),
		"discovered:192.168.1.37", "unknown"}
	if strings.Join(ids, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("client order %v, want %v", ids, wantIDs)
	}
	if c := tj.client("device:" + itoa(both.ID)); c.Mode != "both" || strings.Join(c.Inbounds, ",") != "proxy,gateway" {
		t.Fatalf("both %+v", c)
	}
	c := tj.client("device:" + itoa(tv.ID))
	if len(c.Live) != 1 || c.Live[0].Via != "gateway" || c.Live[0].Outbound != "direct" || c.SourceIP != "192.168.1.10" || !c.Online {
		t.Fatalf("tv %+v", c)
	}
	if c := tj.client("device:" + itoa(proxy.ID)); len(c.Live) != 1 || c.Live[0].Via != "proxy" {
		t.Fatalf("box %+v", c)
	}
	dc := tj.client("discovered:192.168.1.37")
	if dc.Name != "ipad-kitchen" || dc.MAC != "3c:22:fb:aa:bb:cc" || !dc.Online || len(dc.Live) != 1 || len(dc.Routes) != 0 || dc.Mode != "gateway" {
		t.Fatalf("discovered %+v", dc)
	}
	unk := tj.client("unknown")
	if got := routesString(unk.Routes); got != "global>block(2,0) default>direct(0,-1)" {
		t.Fatalf("unknown allow routes %s", got)
	}
	if len(unk.Live) != 1 || unk.Live[0].Connections != 1 || unk.Live[0].Download != 50 || unk.Name != "其他设备（默认策略）" {
		t.Fatalf("unknown live %+v", unk)
	}
	if tj.Summary.Discovered != 1 || tj.Summary.DiscoveredHidden != 0 || tj.Summary.Online != 2 {
		t.Fatalf("summary %+v", tj.Summary)
	}
	// Discovered flows are counted once (via unknown), not twice: a + b + d.
	if o := tj.outbound("direct"); o == nil || o.Totals.Connections != 3 || o.Totals.Upload != 18 || o.Totals.Download != 154 {
		t.Fatalf("direct totals %+v", o)
	}
	if tj.Summary.Totals.Connections != 3 {
		t.Fatalf("summary totals %+v", tj.Summary.Totals)
	}

	st.Gateway.UnknownPolicy = model.UnknownBlock
	_ = e.st.SaveSettings(ctx, st)
	tj = e.topo("")
	if got := routesString(tj.client("unknown").Routes); got != "default>block(0,-1)" {
		t.Fatalf("unknown block routes %s", got)
	}
	if last := tj.Outbounds[len(tj.Outbounds)-1]; last.Ref != "block" || last.Kind != "block" || last.Label != "拦截" {
		t.Fatalf("block not last %+v", tj.Outbounds)
	}

	// ?device= only reports that device; summary stays global.
	one := e.topo("?device=" + itoa(tv.ID))
	if len(one.Clients) != 1 || one.Clients[0].ID != "device:"+itoa(tv.ID) || one.Summary.Devices != 4 {
		t.Fatalf("device filter %+v", one)
	}
	for _, o := range one.Outbounds {
		if o.Ref != "direct" && o.Ref != "block" {
			t.Fatalf("unrelated outbound %+v", o)
		}
	}
}

func TestTopologyQueryAndMissingNode(t *testing.T) {
	e, _, _ := newActivityEnv(t)
	ctx := context.Background()
	e.mustStatus(e.do("GET", "/api/topology?device=abc", nil), 400)
	e.mustStatus(e.do("GET", "/api/topology?device=0", nil), 400)
	e.mustStatus(e.do("GET", "/api/topology?device=999", nil), 404)
	d := e.mkDevice(map[string]any{"name": "pc"})
	if tj := e.topo("?device=" + itoa(d.ID)); len(tj.Clients) != 1 {
		t.Fatalf("one device %+v", tj.Clients)
	}

	// A route to a node that is gone (written via the store, bypassing the
	// API's reference checks).
	if _, err := e.st.ReplaceRules(ctx, d.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x.example"}}, Outbound: model.NodeRef(42)}}); err != nil {
		t.Skipf("store refuses a dangling node ref: %v", err)
	}
	tj := e.topo("")
	o := tj.outbound("node:42")
	if o == nil || !o.Missing || o.Label != "节点 #42（已删除）" || o.Clients != 1 {
		t.Fatalf("missing node %+v", tj.Outbounds)
	}
}
