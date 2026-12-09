package relay

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

func udpRelay() model.Relay {
	return model.Relay{Inbounds: []model.InboundSpec{
		{Key: "vless-reality", Protocol: "vless", Port: 443, Security: "reality"},
		{Key: "hysteria2", Protocol: "hysteria2", Port: 443, Security: "tls"},
		{Key: "ss2022", Protocol: "shadowsocks", Port: 31000, Method: "2022-blake3-aes-128-gcm"},
	}}
}

func TestUDPBlockedHint(t *testing.T) {
	r := udpRelay()
	if h := UDPBlockedHint(r, nil); h != "" {
		t.Fatal("nothing failed:", h)
	}
	if h := UDPBlockedHint(r, map[string]string{"vless-reality": "", "ss2022": "i/o timeout"}); h != "" {
		t.Fatal("no UDP-only inbound failed:", h)
	}
	h := UDPBlockedHint(r, map[string]string{"hysteria2": `delay test "node-111": Timeout`})
	for _, want := range []string{"Hysteria2 只走 UDP", "放行 UDP 443", "0.0.0.0/0", "允许 HTTPS 流量"} {
		if !strings.Contains(h, want) {
			t.Fatalf("missing %q: %s", want, h)
		}
	}
	if strings.Contains(h, "端口区间") {
		t.Fatal("443 is outside any range:", h)
	}
	// a TLS / certificate error is not about the firewall
	if h := UDPBlockedHint(r, map[string]string{"hysteria2": "tls: failed to verify certificate"}); h != "" {
		t.Fatal(h)
	}
	if h := UDPBlockedHint(r, map[string]string{"hysteria2": ""}); h == "" {
		t.Fatal("no error text: still the hint")
	}

	// inside the 放行的端口区间, off 443: the range rule is what to check, no Google note
	r.PortRange = "30000-32000"
	r.Inbounds[1].Port = 31443
	h = UDPBlockedHint(r, map[string]string{"hysteria2": `delay test "node-111": Timeout`})
	if !strings.Contains(h, "UDP 31443") || !strings.Contains(h, "放行的端口区间 30000-32000") || strings.Contains(h, "HTTPS") {
		t.Fatal(h)
	}

	// through a relay: the exit must let the relay in
	via := int64(3)
	r = udpRelay()
	r.ViaRelayID = &via
	if h := UDPBlockedHint(r, map[string]string{"hysteria2": `delay test "node-111": Timeout`}); !strings.Contains(h, "允许中转机访问 UDP 443") {
		t.Fatal(h)
	}

	// NAT: the mapping must forward UDP too
	r = udpRelay()
	r.NATPorts = []model.NATPort{{Public: 20443, Local: 443}, {Public: 21000, Local: 31000}}
	if h := UDPBlockedHint(r, map[string]string{"hysteria2": `delay test "node-111": Timeout`}); !strings.Contains(h, "外网 20443 → 内网 443（UDP）") || strings.Contains(h, "HTTPS") {
		t.Fatal(h)
	}
}
