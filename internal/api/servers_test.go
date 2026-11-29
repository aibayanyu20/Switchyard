package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"switchyard/internal/linkparse"
	"switchyard/internal/model"
	"switchyard/internal/relay"
)

type serverJSON struct {
	Server relayView `json:"server"`
}

func (e *testEnv) mkServer(body map[string]any) relayView {
	e.t.Helper()
	var sj serverJSON
	e.mustStatus(e.do("POST", "/api/servers", body), 201).json(e.t, &sj)
	return sj.Server
}

func TestServerCatalog(t *testing.T) {
	e, _ := newRelayEnv(t)
	var c struct {
		Entries []relay.CatalogEntry `json:"entries"`
	}
	e.mustStatus(e.do("GET", "/api/servers/catalog", nil), 200).json(t, &c)
	if len(c.Entries) < 15 || c.Entries[0].ID != "vless-reality" || !c.Entries[0].Recommended || c.Entries[1].ID != "hysteria2" {
		t.Fatalf("catalog %+v", c.Entries[:2])
	}
	for _, x := range c.Entries {
		if x.ID == "naive" && x.Available {
			t.Fatal("naive must be unavailable without libcronet")
		}
	}
}

func TestServerLifecycle(t *testing.T) {
	e, d := newRelayEnv(t)
	tcpPort := listener(t)
	body := map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{
			{"catalogId": "vless-reality", "port": tcpPort},
			{"catalogId": "hysteria2", "port": tcpPort},
			{"catalogId": "ss2022"},
		}}
	// naive is refused here (no libcronet)
	bad := map[string]any{"name": "x", "host": "198.51.100.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "naive"}}}
	e.mustStatus(e.do("POST", "/api/servers", bad), 400)
	e.mustStatus(e.do("POST", "/api/servers", map[string]any{"host": "198.51.100.2", "hostKeyFingerprint": apiTestFP,
		"roleRelay": false, "inbounds": []map[string]any{}}), 400)

	srv := e.mkServer(body)
	if srv.RoleRelay || len(srv.Inbounds) != 3 || srv.ListenPort != 0 || !srv.PendingDeploy || srv.SecurityGroupPorts == "" {
		t.Fatalf("created %+v", srv)
	}
	var ss2022Port int
	for _, in := range srv.Inbounds {
		if in.Key == "ss2022" {
			ss2022Port = in.Port
			if !in.PortAuto || in.Port < 20000 {
				t.Fatalf("auto port %+v", in)
			}
		}
		if in.Key == "vless-reality" && (in.RealityPublicKey == "" || in.RealityTarget != "www.microsoft.com") {
			t.Fatalf("reality view %+v", in)
		}
	}
	raw := string(e.do("GET", "/api/servers", nil).body)
	stored, _ := e.st.GetRelay(context.Background(), srv.ID)
	sec, err := e.srv.sealer.OpenSecrets(srv.ID, stored.InboundSecrets)
	if err != nil || len(sec.Inbounds) != 3 {
		t.Fatalf("secrets %v %d", err, len(sec.Inbounds))
	}
	for _, v := range relay.SecretValues(sec) {
		if strings.Contains(raw, v) {
			t.Fatal("secret in GET /api/servers")
		}
	}
	// same host again → 409 server_exists
	r := e.do("POST", "/api/servers", map[string]any{"host": "127.0.0.1", "hostKeyFingerprint": apiTestFP})
	if r.status != 409 || !strings.Contains(string(r.body), "server_exists") {
		t.Fatalf("dup: %d %s", r.status, r.body)
	}
	// /api/relays alias lists it too
	if !strings.Contains(string(e.do("GET", "/api/relays", nil).body), `"roleRelay":false`) {
		t.Fatal("relays alias")
	}

	// deploy (fake SSH)
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote"}), 202).json(t, &jj)
	job := e.waitJob(jj.Job.ID)
	if job.Status != relay.JobSucceeded {
		b, _ := json.Marshal(job)
		t.Fatalf("deploy %s", b)
	}
	if stepByID(job, relay.StepMaterial) != relay.StepDone || stepByID(job, relay.StepNodes) != relay.StepDone {
		t.Fatalf("steps %+v", job.Steps)
	}
	jb, _ := json.Marshal(job)
	for _, v := range relay.SecretValues(sec) {
		if strings.Contains(string(jb), v) {
			t.Fatal("secret in job JSON")
		}
	}
	// the uploaded config carries the inbounds; no secret ever on a command line
	d.ex.mu.Lock()
	sawCfg := false
	for i, c := range d.ex.cmds {
		for _, v := range relay.SecretValues(sec) {
			if strings.Contains(c, v) {
				t.Fatal("secret in a command")
			}
		}
		if strings.Contains(d.ex.stdin[i], `"tag": "sy-vless-reality"`) {
			sawCfg = true
		}
	}
	d.ex.mu.Unlock()
	if !sawCfg {
		t.Fatal("server config not uploaded")
	}

	var nl struct {
		Nodes []model.Node `json:"nodes"`
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &nl)
	if len(nl.Nodes) != 3 {
		t.Fatalf("nodes %+v", nl.Nodes)
	}
	var vless model.Node
	ids := map[int64]bool{}
	for _, n := range nl.Nodes {
		ids[n.ID] = true
		if n.ServerID == nil || *n.ServerID != srv.ID || n.ServerName != "东京VPS" {
			t.Fatalf("node %+v", n)
		}
		if n.ServerInbound == "vless-reality" {
			vless = n
		}
	}
	var sv serverJSON
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/servers/%d", srv.ID), nil), 200).json(t, &sv)
	if sv.Server.PendingDeploy || sv.Server.Status != model.RelayReady || sv.Server.GeneratedNodeCount != 3 {
		t.Fatalf("after deploy %+v", sv.Server)
	}

	// guards: outbound edits, delete, setRelay
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", vless.ID), map[string]any{"name": "x", "outbound": map[string]any{"type": "socks", "server": "1.2.3.4", "server_port": 1}}), 409)
	var up struct {
		Node model.Node `json:"node"`
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/nodes/%d", vless.ID), map[string]any{"name": "东京 Reality", "outbound": vless.Outbound, "enabled": true}), 200).json(t, &up)
	if up.Node.Name != "东京 Reality" {
		t.Fatal("rename")
	}
	if r := e.do("DELETE", fmt.Sprintf("/api/nodes/%d", vless.ID), nil); r.status != 409 || !strings.Contains(string(r.body), "server_managed") {
		t.Fatalf("delete generated: %d %s", r.status, r.body)
	}

	// share
	var sh struct {
		Links []struct {
			Text    string `json:"text"`
			Warning string `json:"warning"`
		} `json:"links"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/nodes/%d/share", vless.ID), nil), 200).json(t, &sh)
	if len(sh.Links) != 1 || !strings.HasPrefix(sh.Links[0].Text, "vless://") {
		t.Fatalf("share %+v", sh)
	}
	parsed, errs := linkparse.Parse(sh.Links[0].Text)
	if len(errs) > 0 || len(parsed) != 1 || !sameJSON(parsed[0].Outbound, vless.Outbound) {
		t.Fatalf("share round-trip: %v\n%s\n%s", errs, parsed[0].Outbound, vless.Outbound)
	}

	// a device uses the ss2022 node; removing that inbound → 409 inbound_in_use
	var ssNode model.Node
	for _, n := range nl.Nodes {
		if n.ServerInbound == "ss2022" {
			ssNode = n
		}
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{"name": "pc", "access": "socks5",
		"defaultOutbound": string(model.NodeRef(ssNode.ID))}), 200)
	keepTwo := []map[string]any{}
	for _, in := range sv.Server.Inbounds {
		if in.Key != "ss2022" {
			keepTwo = append(keepTwo, map[string]any{"key": in.Key, "protocol": in.Protocol, "port": in.Port,
				"security": in.Security, "transport": in.Transport, "flow": in.Flow, "realityTarget": in.RealityTarget,
				"obfs": in.Obfs, "tlsMode": in.TLSMode})
		}
	}
	if r := e.do("PUT", fmt.Sprintf("/api/servers/%d", srv.ID), map[string]any{"inbounds": keepTwo}); r.status != 409 || !strings.Contains(string(r.body), "inbound_in_use") {
		t.Fatalf("remove used inbound: %d %s", r.status, r.body)
	}
	// add a tuic (new, no key) and keep all: pendingDeploy
	all := append(keepTwo, map[string]any{"key": "ss2022", "protocol": "shadowsocks", "port": ss2022Port, "method": "2022-blake3-aes-128-gcm"},
		map[string]any{"catalogId": "tuic"})
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", srv.ID), map[string]any{"inbounds": all}), 200).json(t, &sv)
	if !sv.Server.PendingDeploy || len(sv.Server.Inbounds) != 4 {
		t.Fatalf("after PUT %+v", sv.Server)
	}
	// redeploy: same node ids, a new tuic node
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote"}), 202).json(t, &jj)
	if job := e.waitJob(jj.Job.ID); job.Status != relay.JobSucceeded {
		t.Fatalf("redeploy %+v", job)
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &nl)
	if len(nl.Nodes) != 4 {
		t.Fatalf("nodes after redeploy %d", len(nl.Nodes))
	}
	for _, n := range nl.Nodes {
		if n.ServerInbound != "tuic" && !ids[n.ID] {
			t.Fatalf("node id changed: %+v", n)
		}
		if n.ID == vless.ID && n.Name != "东京 Reality" {
			t.Fatal("user-edited name lost on redeploy")
		}
	}

	// delete record: refused while a device uses a generated node
	if r := e.do("DELETE", fmt.Sprintf("/api/servers/%d", srv.ID), nil); r.status != 409 {
		t.Fatalf("delete while used %d %s", r.status, r.body)
	}
	if r := e.do("POST", fmt.Sprintf("/api/servers/%d/uninstall", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "removeRecord": true}); r.status != 409 || !strings.Contains(string(r.body), "inbound_in_use") {
		t.Fatalf("uninstall+remove while used %d %s", r.status, r.body)
	}
}

func TestServerViaRelay(t *testing.T) {
	e, _ := newRelayEnv(t)
	rl := e.mkRelay(listener(t))
	exitOnly := e.mkServer(map[string]any{"name": "出口", "host": "198.51.100.9", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	// an exit-only server cannot be used as a relay
	r := e.do("PUT", fmt.Sprintf("/api/servers/%d", rl.ID), map[string]any{"viaRelayId": exitOnly.ID})
	if r.status != 400 {
		t.Fatalf("via exit-only: %d %s", r.status, r.body)
	}
	var sv serverJSON
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exitOnly.ID), map[string]any{"viaRelayId": rl.ID}), 200).json(t, &sv)
	if sv.Server.ViaRelayID == nil || *sv.Server.ViaRelayID != rl.ID || sv.Server.ViaRelayName != "东京" {
		t.Fatalf("via %+v", sv.Server)
	}
	// the relay is now referenced: no delete, no role off
	if r := e.do("DELETE", fmt.Sprintf("/api/relays/%d", rl.ID), nil); r.status != 409 {
		t.Fatalf("delete via relay %d", r.status)
	}
	if r := e.do("PUT", fmt.Sprintf("/api/servers/%d", rl.ID), map[string]any{"roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}}); r.status != 409 || !strings.Contains(string(r.body), "relay_in_use") {
		t.Fatalf("role off while used %d %s", r.status, r.body)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", exitOnly.ID), map[string]any{"viaRelayId": nil}), 200).json(t, &sv)
	if sv.Server.ViaRelayID != nil {
		t.Fatal("via not cleared")
	}
}

func TestShareLinksRoundTrip(t *testing.T) {
	r := model.Relay{ID: 3, Name: "s", Host: "203.0.113.9", SSHPort: 22}
	specs := []string{"vless-reality", "ss2022", "hysteria2", "tuic", "anytls", "vless", "vmess", "trojan", "shadowsocks", "socks", "http", "https", "mixed"}
	for _, id := range specs {
		sp, _ := relay.ApplyPreset(id, model.InboundSpec{Port: 30000}, true)
		relay.NormalizeInbound(&sp)
		sp.Key = id
		r.Inbounds = []model.InboundSpec{sp}
		sec := model.ServerSecrets{}
		if _, err := relay.EnsureMaterial(r, &sec, e2eNow(), true); err != nil {
			t.Fatal(err)
		}
		ob, _, err := relay.ClientOutbound(r, sp, sec)
		if err != nil {
			t.Fatal(err)
		}
		links, _ := ShareLinks(r, sp, sec, "n")
		if len(links) != 1 {
			t.Fatalf("%s: links %+v", id, links)
		}
		nodes, errs := linkparse.Parse(links[0].Text)
		if len(errs) > 0 || len(nodes) != 1 {
			t.Fatalf("%s: parse %s: %+v", id, links[0].Text, errs)
		}
		if !equivalentOutbound(t, nodes[0].Outbound, ob) {
			t.Fatalf("%s: round trip\nlink %s\ngot  %s\nwant %s", id, links[0].Text, nodes[0].Outbound, ob)
		}
	}
}

// equivalentOutbound compares two outbounds ignoring TLS pin / verification
// details (a share link cannot carry the pin).
func equivalentOutbound(t *testing.T, a, b json.RawMessage) bool {
	norm := func(raw json.RawMessage) map[string]any {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if tls, ok := m["tls"].(map[string]any); ok {
			for _, k := range []string{"certificate_public_key_sha256", "insecure", "utls", "server_name", "alpn"} {
				delete(tls, k)
			}
		}
		for _, k := range []string{"udp_relay_mode", "security", "alter_id", "packet_encoding", "version"} {
			delete(m, k)
		}
		if m["type"] == "socks" || m["type"] == "mixed" {
			m["type"] = "socks"
		}
		return m
	}
	x, _ := json.Marshal(norm(a))
	y, _ := json.Marshal(norm(b))
	if string(x) != string(y) {
		t.Logf("a=%s\nb=%s", x, y)
	}
	return string(x) == string(y)
}

func stepByID(j relay.Job, id string) relay.StepStatus {
	for _, s := range j.Steps {
		if s.ID == id {
			return s.Status
		}
	}
	return ""
}

func e2eNow() time.Time { return time.Now() }

// Regression (v9 #4): editing a server whose secrets blob can't be opened must
// keep the old blob, so the next deploy still returns secrets_lost and asks to
// regenerate instead of silently pushing rotated credentials.
func TestServerEditKeepsLostSecrets(t *testing.T) {
	e, _ := newRelayEnv(t)
	srv := e.mkServer(map[string]any{"name": "lost", "host": "198.51.100.44", "hostKeyFingerprint": apiTestFP,
		"roleRelay": false, "inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	ctx := context.Background()
	garbage := []byte("this-blob-was-sealed-with-another-key-xxxxxxxxxxxx")
	if err := e.st.SetServerSecrets(ctx, srv.ID, garbage); err != nil {
		t.Fatal(err)
	}
	ins := []map[string]any{}
	for _, in := range srv.Inbounds {
		ins = append(ins, map[string]any{"key": in.Key, "protocol": in.Protocol, "port": in.Port,
			"method": "2022-blake3-aes-128-gcm", "name": "改个名"})
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/servers/%d", srv.ID), map[string]any{"name": "lost2", "inbounds": ins}), 200)
	stored, _ := e.st.GetRelay(ctx, srv.ID)
	if string(stored.InboundSecrets) != string(garbage) {
		t.Fatal("unreadable secrets blob was overwritten by an edit")
	}
	r := e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote"})
	if r.status != 409 || !strings.Contains(string(r.body), relay.CodeSecretsLost) {
		t.Fatalf("deploy after edit: %d %s", r.status, r.body)
	}
}
