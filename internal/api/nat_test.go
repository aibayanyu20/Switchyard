package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/model"
	"switchyard/internal/relay"
)

// NAT machines (v0.21): ports come from natPorts, nodes / links / the relay
// outbound use the public ones.
func TestNATServer(t *testing.T) {
	e, _ := newRelayEnv(t)
	pub := listener(t)
	nat := func(p ...int) []map[string]int {
		out := []map[string]int{}
		for i := 0; i < len(p); i += 2 {
			out = append(out, map[string]int{"public": p[i], "local": p[i+1]})
		}
		return out
	}
	body := map[string]any{"name": "nat", "host": "127.0.0.1", "sshPort": 30000, "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality"}}, "natPorts": nat(0, 1)}
	e.mustStatus(e.do("POST", "/api/servers", body), 400)
	body["natPorts"] = nat(30000, 30000) // only the SSH port
	if r := e.do("POST", "/api/servers", body); r.status != 400 || !strings.Contains(string(r.body), "不够用") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	body["natPorts"] = nat(pub, 8443)
	srv := e.mkServer(body)
	if len(srv.NATPorts) != 1 || srv.Inbounds[0].Port != 8443 || srv.Inbounds[0].PublicPort != pub || !strings.Contains(srv.SecurityGroupPorts, "内网 8443") {
		t.Fatalf("%+v", srv)
	}
	path := fmt.Sprintf("/api/servers/%d", srv.ID)

	var jj jobJSON
	e.mustStatus(e.do("POST", path+"/deploy", map[string]any{"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote"}), 202).json(t, &jj)
	if job := e.waitJob(jj.Job.ID); job.Status != relay.JobSucceeded {
		t.Fatalf("deploy %+v", job)
	}
	var nl struct {
		Nodes []model.Node `json:"nodes"`
	}
	e.mustStatus(e.do("GET", "/api/nodes", nil), 200).json(t, &nl)
	if len(nl.Nodes) != 1 || !strings.Contains(string(nl.Nodes[0].Outbound), fmt.Sprintf(`"server_port":%d`, pub)) {
		t.Fatalf("node %s", nl.Nodes[0].Outbound)
	}
	if b := string(e.do("GET", fmt.Sprintf("/api/nodes/%d/share", nl.Nodes[0].ID), nil).body); !strings.Contains(b, fmt.Sprintf("@127.0.0.1:%d?", pub)) {
		t.Fatalf("share %s", b)
	}

	var sj serverJSON
	// the deploy kept the list; a rename keeps it too
	e.mustStatus(e.do("PUT", path, map[string]any{"name": "nat2"}), 200).json(t, &sj)
	if len(sj.Server.NATPorts) != 1 || sj.Server.PendingDeploy {
		t.Fatalf("rename %+v", sj.Server)
	}
	// another list: the protocol moves to a forwarded port and waits for a deploy
	e.mustStatus(e.do("PUT", path, map[string]any{"natPorts": nat(30005, 30005, 30006, 30006)}), 200).json(t, &sj)
	if in := sj.Server.Inbounds[0]; in.Port != 30005 || !sj.Server.PendingDeploy {
		t.Fatalf("moved %+v", in)
	}
	// the relay role takes a listed port; its outbound dials the public one
	e.mustStatus(e.do("PUT", path, map[string]any{"roleRelay": true, "natPorts": nat(30005, 30005, 40006, 30006)}), 200).json(t, &sj)
	if sj.Server.ListenPort != 30006 || sj.Server.PublicListenPort != 40006 {
		t.Fatalf("relay %+v", sj.Server)
	}
	if r := e.do("POST", path+"/deploy", map[string]any{"credentials": map[string]string{"password": "x"}, "listenPort": 31234}); r.status != 400 {
		t.Fatalf("unlisted relay port %d %s", r.status, r.body)
	}
	if r := e.do("POST", path+"/deploy", map[string]any{"credentials": map[string]string{"password": "x"}, "listenPort": 0}); r.status != 400 {
		t.Fatalf("no port left %d %s", r.status, r.body)
	}
	// the relay role off and on again: its old port may be taken or unlisted by now
	e.mustStatus(e.do("PUT", path, map[string]any{"roleRelay": false}), 200)
	if r := e.do("POST", path+"/deploy", map[string]any{"credentials": map[string]string{"password": "ssh-pw-123"}, "listenPort": 0, "binarySource": "remote"}); r.status != 202 {
		t.Fatalf("exit only deploy %d %s", r.status, r.body)
	} else {
		r.json(t, &jj)
		e.waitJob(jj.Job.ID)
	}
	key := sj.Server.Inbounds[0].Key
	e.mustStatus(e.do("PUT", path, map[string]any{"natPorts": nat(30005, 30005, 40006, 30006, 30007, 30007),
		"inbounds": []map[string]any{{"key": key, "protocol": "vless", "port": 30006}}}), 200)
	e.mustStatus(e.do("PUT", path, map[string]any{"roleRelay": true}), 200).json(t, &sj)
	if sj.Server.ListenPort != 30005 || sj.Server.Inbounds[0].Port != 30006 {
		t.Fatalf("relay on again, port taken: %+v", sj.Server)
	}
	e.mustStatus(e.do("PUT", path, map[string]any{"roleRelay": false}), 200)
	e.mustStatus(e.do("PUT", path, map[string]any{"natPorts": nat(30006, 30006, 30008, 30008)}), 200)
	e.mustStatus(e.do("PUT", path, map[string]any{"roleRelay": true}), 200).json(t, &sj)
	if sj.Server.ListenPort != 30008 {
		t.Fatalf("relay on again, port unlisted: %+v", sj.Server)
	}
	// back to a normal server
	e.mustStatus(e.do("PUT", path, map[string]any{"natPorts": nat()}), 200).json(t, &sj)
	if got, _ := e.st.GetRelay(context.Background(), srv.ID); got.IsNAT() || got.PublicPort(30006) != 30006 {
		t.Fatalf("off %+v", got.NATPorts)
	}
}
