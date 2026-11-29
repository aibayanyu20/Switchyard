package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"switchyard/internal/model"
)

const testRelayKey = "c2VjcmV0LXBzay0xNmJ5dA==" // 16 bytes

func testRelay(id int64, enabled bool) model.Relay {
	return model.Relay{ID: id, Name: "r" + string(rune('0'+id)), Host: "203.0.113.7", SSHPort: 22, ListenPort: 34127,
		Method: model.RelaySS2022Method, Protocol: model.RelayProtocolSS2022, Key: testRelayKey, Enabled: enabled}
}

func outboundsByTag(t *testing.T, out []byte) map[string]map[string]any {
	t.Helper()
	cfg := decode(t, out)
	m := map[string]map[string]any{}
	for _, o := range cfg["outbounds"].([]any) {
		ob := o.(map[string]any)
		m[ob["tag"].(string)] = ob
	}
	return m
}

func ptr(v int64) *int64 { return &v }

func TestRelayNoRelaysUnchanged(t *testing.T) {
	a, err := Compile(snapshot())
	if err != nil {
		t.Fatal(err)
	}
	in := snapshot()
	in.Relays = []model.Relay{}
	b, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("empty relay list changed the output")
	}
}

func TestRelayChainedNode(t *testing.T) {
	in := snapshot()
	in.Relays = []model.Relay{testRelay(3, true)}
	in.Nodes[6].RelayID = ptr(3) // node 7 (socks)
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	obs := outboundsByTag(t, out)
	n7 := obs["node-7"]
	if n7["detour"] != "relay-3" {
		t.Fatalf("node-7 = %v", n7)
	}
	if _, has := n7["domain_resolver"]; has {
		t.Fatal("detoured node has domain_resolver")
	}
	// exact relay outbound shape and key order
	if !strings.Contains(string(out), `"type": "shadowsocks",
      "tag": "relay-3",
      "server": "203.0.113.7",
      "server_port": 34127,
      "method": "2022-blake3-aes-128-gcm",
      "password": "`+testRelayKey+`"`) {
		t.Fatalf("relay outbound shape:\n%s", out)
	}
	// relays come after the nodes
	cfg := decode(t, out)
	list := cfg["outbounds"].([]any)
	if list[len(list)-1].(map[string]any)["tag"] != "relay-3" {
		t.Fatal("relay not last")
	}
	raw, err := relayOutbound(testRelay(3, true))
	if err != nil || string(raw) != `{"type":"shadowsocks","tag":"relay-3","server":"203.0.113.7","server_port":34127,"method":"2022-blake3-aes-128-gcm","password":"`+testRelayKey+`"}` {
		t.Fatalf("relayOutbound = %s %v", raw, err)
	}
	r := testRelay(3, true)
	r.ServerAddress = "relay.example.net"
	raw, _ = relayOutbound(r)
	if !strings.Contains(string(raw), `"server":"relay.example.net"`) {
		t.Fatal("serverAddress not used")
	}
}

func TestRelayEmission(t *testing.T) {
	// disabled + unreferenced → omitted; enabled → emitted
	in := snapshot()
	in.Relays = []model.Relay{testRelay(1, false), testRelay(2, true)}
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	obs := outboundsByTag(t, out)
	if _, ok := obs["relay-1"]; ok {
		t.Fatal("disabled unreferenced relay emitted")
	}
	if _, ok := obs["relay-2"]; !ok {
		t.Fatal("enabled relay missing")
	}
	// disabled but chained → still emitted (no silent direct)
	in.Nodes[6].RelayID = ptr(1)
	out, err = Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	obs = outboundsByTag(t, out)
	if _, ok := obs["relay-1"]; !ok || obs["node-7"]["detour"] != "relay-1" {
		t.Fatal("disabled chained relay not emitted")
	}
	// relay status never matters
	in.Relays[0].Status = model.RelayUnreachable
	if out2, _ := Compile(in); !bytes.Equal(out, out2) {
		t.Fatal("status changed output")
	}
}

func TestRelayAsExit(t *testing.T) {
	cases := map[string]func(in *Input){
		"device default": func(in *Input) { in.Devices[0].DefaultOutbound = model.RelayRef(1) },
		"device rule": func(in *Input) {
			in.Devices[0].Rules = append(in.Devices[0].Rules, rule(model.RelayRef(1), model.RuleMatch{Domain: []string{"x.org"}}))
		},
		"global rule": func(in *Input) {
			in.GlobalRules = []model.Rule{rule(model.RelayRef(1), model.RuleMatch{Domain: []string{"x.org"}})}
			for i := range in.Devices {
				in.Devices[i].InheritGlobalRules = true
			}
		},
		"ruleSetDetour": func(in *Input) { in.Settings.RuleSetDetour = model.RelayRef(1) },
	}
	for name, mod := range cases {
		in := snapshot()
		in.Relays = []model.Relay{testRelay(1, false)}
		mod(&in)
		out, err := Compile(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := outboundsByTag(t, out)["relay-1"]; !ok {
			t.Fatalf("%s: referenced disabled relay not emitted", name)
		}
		if !strings.Contains(string(out), `"relay-1"`) {
			t.Fatalf("%s: relay-1 not referenced", name)
		}
		singboxCheck(t, out)
	}
	// gateway unknownOutbound + dns-via-relay
	in := gwInput()
	in.Relays = []model.Relay{testRelay(1, false)}
	in.Settings.Gateway.UnknownOutbound = model.RelayRef(1)
	in.Devices = append(in.Devices, model.Device{ID: 20, Name: "pc", Username: "pc", Password: "pw-pc1",
		Access: model.AccessGateway, DefaultOutbound: "direct", Enabled: true, SourceIPs: []string{"192.168.1.30"},
		Rules: []model.Rule{rule(model.RelayRef(1), model.RuleMatch{DomainSuffix: []string{"relay.example"}})}})
	doc, out := compileDoc(t, in)
	gwSingboxCheck(t, out)
	var srv *sbDNSServer
	for i := range doc.DNS.Servers {
		if doc.DNS.Servers[i].Tag == "dns-via-relay-1" {
			srv = &doc.DNS.Servers[i]
		}
	}
	if srv == nil || srv.Detour != "relay-1" {
		t.Fatalf("dns-via-relay-1 missing: %+v", doc.DNS.Servers)
	}
	found := false
	for _, r := range doc.DNS.Rules {
		if r.Server == "dns-via-relay-1" && len(r.DomainSuffix) == 1 && r.DomainSuffix[0] == "relay.example" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no DNS rule mirrors the relay route: %+v", doc.DNS.Rules)
	}
}

func TestRelayValidation(t *testing.T) {
	check := func(name string, in Input, want string) {
		t.Helper()
		_, err := Compile(in)
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(ve.Error(), want) {
			t.Fatalf("%s: err = %v, want %q", name, err, want)
		}
	}
	in := snapshot()
	in.Devices[0].DefaultOutbound = model.RelayRef(9)
	check("missing relay ref", in, "出口引用的中转机 #9 不存在")

	in = snapshot()
	in.Nodes[6].RelayID = ptr(9)
	check("missing node relay", in, "经由的中转机 #9 不存在")

	in = snapshot()
	r := testRelay(1, true)
	r.Key = "short"
	in.Relays = []model.Relay{r}
	check("bad key", in, "密钥无效")

	in = snapshot()
	r = testRelay(1, true)
	r.Host = "bad host!"
	in.Relays = []model.Relay{r}
	check("bad address", in, "地址")

	in = snapshot()
	r = testRelay(1, true)
	r.ListenPort = 0
	in.Relays = []model.Relay{r}
	check("bad port", in, "端口")
}

func TestRelayTags(t *testing.T) {
	if OutboundTag(model.RelayRef(3)) != "relay-3" {
		t.Fatal("OutboundTag")
	}
	for tag, want := range map[string]model.OutboundRef{"relay-3": "relay:3", "relay-12": "relay:12"} {
		if got, ok := RefFromTag(tag); !ok || got != want {
			t.Fatalf("RefFromTag(%s) = %s %v", tag, got, ok)
		}
	}
	for _, bad := range []string{"relay-0", "relay-", "relay-x", "relay-01", "probe-r-3", "dns-via-relay-1"} {
		if _, ok := RefFromTag(bad); ok {
			t.Fatalf("RefFromTag(%s) accepted", bad)
		}
	}
	if (model.OutboundRef("relay:01")).Validate() != nil || model.OutboundRef("relay:0").Validate() == nil ||
		model.OutboundRef("relay:x").Validate() == nil {
		t.Fatal("Validate relay")
	}
	if id, ok := model.OutboundRef("relay:7").RelayID(); !ok || id != 7 {
		t.Fatal("RelayID")
	}
	if _, ok := model.OutboundRef("node:7").RelayID(); ok {
		t.Fatal("node ref as relay")
	}
	if !strings.Contains(model.OutboundRef("x").Validate().Error(), "relay:<id>") {
		t.Fatal("Validate message")
	}
}

func TestExplainRelayID(t *testing.T) {
	in := snapshot()
	in.Nodes[6].RelayID = ptr(4)
	d := model.Device{ID: 1, Name: "d", Username: "dd", Enabled: true, DefaultOutbound: model.NodeRef(7),
		Rules: []model.Rule{rule(model.RelayRef(5), model.RuleMatch{Domain: []string{"r.example"}})}}
	if got := Explain(d, in.Nodes, nil, "x.example"); got.RelayID != 4 {
		t.Fatalf("chained node: %+v", got)
	}
	if got := Explain(d, in.Nodes, nil, "r.example"); got.RelayID != 5 || got.Outbound != model.RelayRef(5) {
		t.Fatalf("relay exit: %+v", got)
	}
	d.DefaultOutbound = model.NodeRef(1)
	got := Explain(d, in.Nodes, nil, "x.example")
	if got.RelayID != 0 {
		t.Fatal("unchained node has relayId")
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "relayId") {
		t.Fatal("relayId not omitted")
	}
}

func TestProbeConfig(t *testing.T) {
	s := model.DefaultSettings()
	nodes := []model.Node{node(7, true, `{"type":"socks","server":"upstream","server_port":1080,"version":"5"}`),
		node(2, true, `{"type":"http","server":"1.2.3.4","server_port":8080}`)}
	nodes[0].RelayID = ptr(9) // ignored: probe-d is always direct
	cfg, tags, err := ProbeConfig(s, nodes, testRelay(3, false), "127.0.0.1:19999", "sec")
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, cfg)
	if tags[7] != [2]string{"probe-d-7", "probe-r-7"} || tags[2] != [2]string{"probe-d-2", "probe-r-2"} {
		t.Fatalf("tags %v", tags)
	}
	obs := outboundsByTag(t, cfg)
	if _, has := obs["probe-d-7"]["detour"]; has {
		t.Fatal("direct probe has detour")
	}
	if obs["probe-r-7"]["detour"] != "relay-3" || obs["relay-3"] == nil {
		t.Fatal("via probe")
	}
	doc := decode(t, cfg)
	if len(doc["inbounds"].([]any)) != 0 {
		t.Fatal("probe config has inbounds")
	}
	if doc["experimental"].(map[string]any)["clash_api"].(map[string]any)["external_controller"] != "127.0.0.1:19999" {
		t.Fatal("clash api")
	}
	if doc["route"].(map[string]any)["default_domain_resolver"] != "dns-direct" {
		t.Fatal("resolver")
	}
}
