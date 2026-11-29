package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRelayRef(t *testing.T) {
	if RelayRef(3) != "relay:3" {
		t.Fatal("RelayRef")
	}
	for ref, want := range map[OutboundRef]int64{"relay:3": 3, "relay:012": 12} {
		if id, ok := ref.RelayID(); !ok || id != want {
			t.Fatalf("%s → %d %v", ref, id, ok)
		}
	}
	for _, bad := range []OutboundRef{"relay:", "relay:0", "relay:-1", "relay:x", "node:3", "relay3"} {
		if _, ok := bad.RelayID(); ok {
			t.Fatalf("%s accepted", bad)
		}
	}
	for _, ok := range []OutboundRef{"direct", "block", "drop", "node:1", "relay:1"} {
		if err := ok.Validate(); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	err := OutboundRef("group:1").Validate()
	if err == nil || !strings.Contains(err.Error(), "want direct, block, drop, node:<id> or relay:<id>") {
		t.Fatalf("%v", err)
	}
}

func TestRelaySecretsNotMarshalled(t *testing.T) {
	r := Relay{ID: 1, Key: "KEYKEYKEY", Credentials: []byte("CREDS"), HasKey: true}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "KEYKEYKEY") || strings.Contains(string(b), "Q1JFRFM") {
		t.Fatalf("%s", b)
	}
	if r.DialAddress() != "" {
		t.Fatal("DialAddress")
	}
	r.Host, r.ServerAddress = "h", ""
	if r.DialAddress() != "h" {
		t.Fatal("host")
	}
	r.ServerAddress = "s"
	if r.DialAddress() != "s" {
		t.Fatal("serverAddress")
	}
}
