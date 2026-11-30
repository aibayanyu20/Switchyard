package relay

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func exitDNSServerFor(t *testing.T, r model.Relay) []byte {
	t.Helper()
	AssignPorts(&r)
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(r, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	cfg, err := BuildServerConfig(r, sec, false)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestExitDNSConfig(t *testing.T) {
	base := testServer([]model.InboundSpec{{Key: "ss", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm"}})
	for _, c := range []struct {
		spec, typ, server string
		port              int
		path              string
		named             bool
		allowPriv         bool
	}{
		{spec: "1.1.1.1", typ: "udp", server: "1.1.1.1"},
		{spec: "udp://8.8.8.8:5353", typ: "udp", server: "8.8.8.8", port: 5353},
		{spec: "tcp://[2606:4700:4700::1111]", typ: "tcp", server: "2606:4700:4700::1111"},
		{spec: "tls://1.1.1.1", typ: "tls", server: "1.1.1.1", allowPriv: true},
		{spec: "quic://dns.adguard-dns.com", typ: "quic", server: "dns.adguard-dns.com", named: true},
		{spec: "https://1.1.1.1/dns-query", typ: "https", server: "1.1.1.1"},
		{spec: "https://dns.google/resolve", typ: "https", server: "dns.google", path: "/resolve", named: true, allowPriv: true},
		{spec: "h3://dns.google/dns-query", typ: "h3", server: "dns.google", named: true},
	} {
		r := base
		r.ExitDNS, r.ExitAllowPrivate = c.spec, c.allowPriv
		cfg := exitDNSServerFor(t, r)
		var doc struct {
			DNS struct {
				Servers []map[string]any `json:"servers"`
				Final   string           `json:"final"`
			} `json:"dns"`
			Route map[string]any `json:"route"`
		}
		if err := json.Unmarshal(cfg, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.DNS.Final != ExitDNSTag || doc.Route["default_domain_resolver"] != ExitDNSTag || len(doc.DNS.Servers) != 2 {
			t.Fatalf("%s: dns %+v route %+v", c.spec, doc.DNS, doc.Route)
		}
		if doc.DNS.Servers[0]["type"] != "local" {
			t.Fatalf("%s: bootstrap missing: %+v", c.spec, doc.DNS.Servers)
		}
		s := doc.DNS.Servers[1]
		port, _ := s["server_port"].(float64)
		path, _ := s["path"].(string)
		_, named := s["domain_resolver"]
		if s["type"] != c.typ || s["server"] != c.server || int(port) != c.port || path != c.path || named != c.named {
			t.Fatalf("%s: server %+v", c.spec, s)
		}
		// the private guard keeps resolving (and rejecting private answers)
		rules, _ := doc.Route["rules"].([]any)
		if guard := strings.Contains(string(cfg), `"ip_is_private": true`); guard == c.allowPriv || (!c.allowPriv && len(rules) < 3) {
			t.Fatalf("%s: private guard = %v, rules %v", c.spec, guard, rules)
		}
		out := sbCheck(t, cfg)
		if strings.Contains(strings.ToLower(out), "deprecated") {
			t.Fatalf("%s: deprecated options:\n%s", c.spec, out)
		}
	}
}

func TestExitDNSDefaultUnchanged(t *testing.T) {
	r := testServer([]model.InboundSpec{{Key: "ss", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm"}})
	AssignPorts(&r)
	h := SpecHash(r)
	cfg := exitDNSServerFor(t, r)
	if strings.Contains(string(cfg), ExitDNSTag) {
		t.Fatalf("default config mentions exit dns:\n%s", cfg)
	}
	r.ExitAllowPrivate = true
	if cfg := exitDNSServerFor(t, r); strings.Contains(string(cfg), `"dns"`) {
		t.Fatalf("allow-private default config has a dns section:\n%s", cfg)
	}
	r.ExitAllowPrivate = false
	r.ExitDNS = "1.1.1.1"
	if SpecHash(r) == h {
		t.Fatal("exit dns does not change the spec hash")
	}
	// relay-only servers ignore it (no exit traffic): config and hash unchanged
	rl := model.Relay{ID: 3, RoleRelay: true, ListenPort: 34567, Method: model.RelaySS2022Method, Key: "AAAAAAAAAAAAAAAAAAAAAA==", Inbounds: []model.InboundSpec{}}
	plain, _ := BuildServerConfig(rl, model.ServerSecrets{}, false)
	hr := SpecHash(rl)
	rl.ExitDNS = "1.1.1.1"
	withDNS, _ := BuildServerConfig(rl, model.ServerSecrets{}, false)
	if string(plain) != string(withDNS) || SpecHash(rl) != hr {
		t.Fatal("relay-only config or hash changed by exit dns")
	}
}

func TestValidateExitDNS(t *testing.T) {
	for _, ok := range []string{"", "1.1.1.1", "1.1.1.1:53", "[2001:4860:4860::8888]:53", "tls://dns.google", "https://doh.pub/dns-query", "quic://94.140.14.14"} {
		if err := ValidateExitDNS(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"dhcp://auto", "ftp://1.1.1.1", "tls://1.1.1.1/x", "1.1.1.1:0", "1.1.1.1:99999", "https://", "bad_host!", "256.1.1.1", "8.8.8", "1.1.1.1.1", "tls://999.1.1.1:853", "tls://" + strings.Repeat("a", 600)} {
		if err := ValidateExitDNS(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
