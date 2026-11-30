package api

import (
	"context"
	"testing"

	"switchyard/internal/relay"
)

func TestServerExitDNS(t *testing.T) {
	e, _ := newRelayEnv(t)
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "s1", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}}, "exitDns": " tls://1.1.1.1 "})
	if srv.ExitDNS != "tls://1.1.1.1" {
		t.Fatalf("create: %q", srv.ExitDNS)
	}
	ctx := context.Background()
	// pretend the current spec is deployed
	r, err := e.st.GetRelay(ctx, srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetDeployedHash(ctx, srv.ID, relay.SpecHash(r)); err != nil {
		t.Fatal(err)
	}
	var sj serverJSON
	path := "/api/servers/" + itoa(srv.ID)
	e.mustStatus(e.do("PUT", path, map[string]any{"name": "s1b"}), 200).json(t, &sj)
	if sj.Server.ExitDNS != "tls://1.1.1.1" || sj.Server.PendingDeploy {
		t.Fatalf("rename: dns %q pending %v", sj.Server.ExitDNS, sj.Server.PendingDeploy)
	}
	e.mustStatus(e.do("PUT", path, map[string]any{"exitDns": "https://dns.google/dns-query"}), 200).json(t, &sj)
	if sj.Server.ExitDNS != "https://dns.google/dns-query" || !sj.Server.PendingDeploy {
		t.Fatalf("change: dns %q pending %v", sj.Server.ExitDNS, sj.Server.PendingDeploy)
	}
	for _, bad := range []string{"ftp://1.1.1.1", "tls://1.1.1.1/x", "1.1.1.1:70000", "bad host"} {
		e.mustStatus(e.do("PUT", path, map[string]any{"exitDns": bad}), 400)
	}
	e.mustStatus(e.do("PUT", path, map[string]any{"exitDns": "tls://1.1.1.1"}), 200).json(t, &sj)
	if sj.Server.ExitDNS != "tls://1.1.1.1" || sj.Server.PendingDeploy {
		t.Fatalf("back to deployed value: dns %q pending %v", sj.Server.ExitDNS, sj.Server.PendingDeploy)
	}
	e.mustStatus(e.do("PUT", path, map[string]any{"exitDns": ""}), 200).json(t, &sj)
	if sj.Server.ExitDNS != "" || !sj.Server.PendingDeploy {
		t.Fatalf("clear: dns %q pending %v", sj.Server.ExitDNS, sj.Server.PendingDeploy)
	}
	if got, _ := e.st.GetRelay(ctx, srv.ID); got.ExitDNS != "" {
		t.Fatalf("stored %q", got.ExitDNS)
	}
}
