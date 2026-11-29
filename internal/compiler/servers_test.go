package compiler

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func exitServer(id int64) model.Relay {
	r := testRelay(id, true)
	r.Name = "exit"
	r.RoleRelay, r.ListenPort = false, 0
	r.Inbounds = []model.InboundSpec{{Key: "ss2022", Protocol: "shadowsocks", Method: model.RelaySS2022Method, Port: 30000}}
	return r
}

func TestServerExitOnlyNotEmittedAsRelay(t *testing.T) {
	in := snapshot()
	in.Relays = []model.Relay{exitServer(4)}
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := outboundsByTag(t, out)["relay-4"]; ok {
		t.Fatal("exit-only server emitted as relay")
	}
	// chaining a node through it is invalid
	in.Nodes[6].RelayID = ptr(4)
	_, err = Compile(in)
	var ve *ValidationError
	if !errors.As(err, &ve) || !strings.Contains(err.Error(), "没有开启中转功能") {
		t.Fatalf("want 没有开启中转功能, got %v", err)
	}
	// a server whose via is itself / an exit-only server
	in = snapshot()
	r := exitServer(4)
	r.ViaRelayID = ptr(4)
	in.Relays = []model.Relay{r}
	if _, err := Compile(in); err == nil || !strings.Contains(err.Error(), "不能经过自己中转") {
		t.Fatalf("self via: %v", err)
	}
}

func TestServerShadowTLSWrapper(t *testing.T) {
	in := snapshot()
	in.Relays = []model.Relay{testRelay(3, true)}
	ss := `{"type":"shadowsocks","server":"198.51.100.1","server_port":8443,"method":"2022-blake3-aes-128-gcm","password":"AAAAAAAAAAAAAAAAAAAAAA==","udp_over_tcp":true}`
	wr := `{"type":"shadowtls","server":"198.51.100.1","server_port":8443,"version":3,"password":"pw","tls":{"enabled":true,"server_name":"www.microsoft.com","utls":{"enabled":true,"fingerprint":"chrome"}}}`
	n := model.Node{ID: 50, Name: "stls", Enabled: true, Outbound: json.RawMessage(ss), Wrapper: json.RawMessage(wr),
		ServerID: ptr(9), ServerInbound: "shadowtls", RelayID: ptr(3)}
	in.Nodes = append(in.Nodes, n)
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	obs := outboundsByTag(t, out)
	if obs["node-50"]["detour"] != "node-50-stls" || obs["node-50-stls"]["detour"] != "relay-3" || obs["node-50-stls"]["type"] != "shadowtls" {
		t.Fatalf("wrapper chain %v %v", obs["node-50"], obs["node-50-stls"])
	}
	// a wrapper of another type is rejected
	in.Nodes[len(in.Nodes)-1].Wrapper = json.RawMessage(`{"type":"socks","server":"x","server_port":1}`)
	if _, err := Compile(in); err == nil {
		t.Fatal("non-shadowtls wrapper accepted")
	}
}

func TestServerNaiveGated(t *testing.T) {
	in := snapshot()
	in.Nodes = append(in.Nodes, model.Node{ID: 60, Name: "nv", Enabled: true, Protocol: "naive",
		Outbound: json.RawMessage(`{"type":"naive","server":"198.51.100.1","server_port":443,"username":"u","password":"p","tls":{"enabled":true}}`)})
	if _, err := Compile(in); err != nil {
		t.Fatal(err)
	}
	in.NaiveUnavailable = true
	if _, err := Compile(in); err == nil || !strings.Contains(err.Error(), "libcronet") {
		t.Fatalf("naive not gated: %v", err)
	}
}
