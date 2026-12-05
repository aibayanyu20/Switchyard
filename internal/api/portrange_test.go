package api

import (
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/relay"
)

// 放行的端口区间 (v0.29): validated and normalized; the ports the panel picks
// come from it; ports already in use stay and are listed.
func TestServerPortRange(t *testing.T) {
	e, _ := newRelayEnv(t)
	body := map[string]any{"name": "gcp", "host": "127.0.0.1", "sshPort": 22, "hostKeyFingerprint": apiTestFP, "roleRelay": true,
		"inbounds": []map[string]any{{"catalogId": "vless-reality"}, {"catalogId": "hysteria2"}}, "portRange": "30100-30000"}
	if r := e.do("POST", "/api/servers", body); r.status != 400 || !strings.Contains(string(r.body), "写反了") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	body["portRange"] = " 30000 - 30009 ，40000"
	srv := e.mkServer(body)
	if srv.PortRange != "30000-30009, 40000" {
		t.Fatalf("normalized %q", srv.PortRange)
	}
	in := func(p int) bool { return (p >= 30000 && p <= 30009) || p == 40000 }
	if !in(srv.ListenPort) {
		t.Fatalf("relay port %d", srv.ListenPort)
	}
	for _, sp := range srv.Inbounds {
		if !in(sp.Port) || sp.Port == srv.ListenPort {
			t.Fatalf("the presets' 443 gives way to the range: %+v", srv.Inbounds)
		}
	}
	if len(srv.PortsOutsideRange) != 0 || srv.PortRangeFree != 11-3 {
		t.Fatalf("%v %d", srv.PortsOutsideRange, srv.PortRangeFree)
	}
	path := fmt.Sprintf("/api/servers/%d", srv.ID)

	// another range: nothing moves by itself, the page lists what is outside
	var sj serverJSON
	e.mustStatus(e.do("PUT", path, map[string]any{"portRange": "41000-41001"}), 200).json(t, &sj)
	if sj.Server.PortRange != "41000-41001" || sj.Server.ListenPort != srv.ListenPort || len(sj.Server.PortsOutsideRange) != 3 {
		t.Fatalf("%+v", sj.Server)
	}
	// a rename keeps the range
	e.mustStatus(e.do("PUT", path, map[string]any{"name": "gcp2"}), 200).json(t, &sj)
	if sj.Server.PortRange != "41000-41001" {
		t.Fatal("rename cleared the range")
	}
	// a new protocol: 2 ports in the range, one more protocol fits, then none
	var inbounds []map[string]any
	for _, sp := range sj.Server.Inbounds {
		inbounds = append(inbounds, map[string]any{"key": sp.Key, "protocol": sp.Protocol})
	}
	inbounds = append(inbounds, map[string]any{"catalogId": "tuic"})
	e.mustStatus(e.do("PUT", path, map[string]any{"inbounds": inbounds}), 200).json(t, &sj)
	if p := sj.Server.Inbounds[len(sj.Server.Inbounds)-1].Port; p != 41000 && p != 41001 {
		t.Fatalf("tuic %d", p)
	}
	inbounds = append(inbounds, map[string]any{"catalogId": "anytls"}, map[string]any{"catalogId": "ss2022"})
	if r := e.do("PUT", path, map[string]any{"inbounds": inbounds}); r.status != 400 || !strings.Contains(string(r.body), "新协议需要 1 个") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	// cleared
	e.mustStatus(e.do("PUT", path, map[string]any{"portRange": ""}), 200).json(t, &sj)
	if sj.Server.PortRange != "" || len(sj.Server.PortsOutsideRange) != 0 || sj.Server.PortRangeFree != -1 {
		t.Fatalf("%+v", sj.Server)
	}

	// NAT machines keep their own list: the range does not apply
	nat := e.mkServer(map[string]any{"name": "nat", "host": "127.0.0.2", "sshPort": 22, "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality"}}, "natPorts": []map[string]int{{"public": 31000, "local": 8443}},
		"portRange": "30000-30009"})
	if nat.Inbounds[0].Port != 8443 || relay.HasPortRange(nat.Relay) || nat.PortRangeFree != -1 {
		t.Fatalf("%+v", nat)
	}
}
