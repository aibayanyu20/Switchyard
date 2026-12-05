package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func hopRelay() model.Relay {
	now := time.Now()
	return model.Relay{ID: 1, Host: "127.0.0.1", SSHPort: 22, RoleRelay: true, Enabled: true, DeployedAt: &now,
		ListenPort: 20001, Key: NewSS2022Key(model.RelaySS2022Method), SubPort: 20002, SubKey: NewSS2022Key(model.RelaySS2022Method)}
}

func TestHopConfig(t *testing.T) {
	r := hopRelay()
	plain, _ := BuildServerConfigOpts(r, model.ServerSecrets{}, false, ServerOptions{})
	if string(plain) != string(RelayConfig(r.ListenPort, r.Key, false)) || FullHash(r, ServerOptions{}) != SpecHash(r) {
		t.Fatal("without subscribers nothing may change")
	}
	opts := ServerOptions{Hop: []HopUser{{Name: "r5", Key: "K5", Dests: []HopDest{{Host: "us.example.com", Port: 443}, {Host: "1.2.3.4", Port: 8443}, {Host: "2001:db8::1", Port: 9}}}}}
	r.Inbounds = []model.InboundSpec{{Key: "socks", Protocol: "socks", Port: 1080}} // has the private guard
	b, err := BuildServerConfigOpts(r, model.ServerSecrets{Inbounds: map[string]model.InboundSecret{"socks": {Username: "u", Password: "p"}}}, false, opts)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	json.Unmarshal(b, &c)
	ru := c.Route.Rules
	if len(ru) < 5 || fmt.Sprint(ru[0]["domain"]) != "[us.example.com]" || fmt.Sprint(ru[1]["ip_cidr"]) != "[1.2.3.4/32]" ||
		fmt.Sprint(ru[2]["ip_cidr"]) != "[2001:db8::1/128]" || fmt.Sprint(ru[0]["auth_user"]) != "[r5]" || ru[0]["udp_connect"] != true ||
		ru[3]["action"] != "reject" || fmt.Sprint(ru[3]["inbound"]) != "[sub-in]" || len(ru[3]) != 2 {
		t.Fatalf("rules: %s", b)
	}
	if _, ok := ParseUserName("r5"); ok {
		t.Fatal("traffic of the relay must not count for a subscriber")
	}
	h := FullHash(r, opts)
	opts.Hop = nil
	if h == FullHash(r, opts) {
		t.Fatal("removing a subscriber must make the server pending")
	}
}

func TestSubPort(t *testing.T) {
	r := hopRelay()
	if PickSubPort(r) != 20002 {
		t.Fatal("a good port stays")
	}
	r.Inbounds = []model.InboundSpec{{Key: "x", Protocol: "trojan", Port: 20002}}
	if p := PickSubPort(r); p == 0 || p == 20002 || p == 20001 {
		t.Fatal(p)
	}
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}, {Public: 30003, Local: 20003}}
	if p := PickSubPort(r); p != 20003 {
		t.Fatal(p)
	}
	r.SubPort = 20003
	ob, ok := HopOutbound(r, map[string]model.InboundSecret{CredKey(1, SubHopKey): {Password: "U"}})
	if !ok || !strings.Contains(string(ob), `"server_port":30003`) || !strings.Contains(string(ob), r.SubKey+":U") || strings.Contains(string(ob), r.Key) {
		t.Fatalf("%v %s", ok, ob)
	}
	if !strings.Contains(OpenPortsHint(r), "30003") {
		t.Fatal("the port is missing in the hint")
	}
	r.NATPorts = r.NATPorts[:2]
	if p := PickSubPort(r); p != 0 {
		t.Fatal(p)
	}
	// not forwarded any more: no longer in subscriptions, and to be deployed
	users := []HopUser{{Name: "r1"}}
	r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30003, Local: 20003})
	h := HopHash(r, users, nil)
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}}
	if _, ok := HopOutbound(r, map[string]model.InboundSecret{CredKey(1, SubHopKey): {Password: "U"}}); ok || HopHash(r, users, nil) == h {
		t.Fatal("the port is gone")
	}
	// nothing left: the relay is deployed without it
	msgs, err := repickSubPort(context.Background(), &fakeExec{}, &r, ProbeResult{}, []HopUser{{Name: "r1"}})
	if err != nil || r.SubPort != 0 || len(msgs) != 1 {
		t.Fatal(msgs, err)
	}
	// tried once; another port is worth another deploy
	h = HopHash(r, users, nil)
	r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30004, Local: 20004})
	if HopHash(r, users, nil) == h {
		t.Fatal("a new port must be noticed")
	}
}

// A new protocol leaves the port alone that subscriptions have.
func TestSubPortKept(t *testing.T) {
	r := hopRelay()
	for p := 20001; p <= 20003; p++ {
		r.NATPorts = append(r.NATPorts, model.NATPort{Public: p + 10000, Local: p})
	}
	for i, want := range []int{20003, 20002} { // the last one only when nothing else is left
		r.Inbounds = append(r.Inbounds, model.InboundSpec{Key: fmt.Sprint("t", i), Protocol: "trojan", Transport: "tcp"})
		AssignPorts(&r)
		if p := r.Inbounds[i].Port; p != want {
			t.Errorf("protocol %d: port %d, want %d", i, p, want)
		}
	}
}

func TestHopDests(t *testing.T) {
	r := model.Relay{Host: "US.example.com", Inbounds: []model.InboundSpec{{Key: "a", Protocol: "trojan", Port: 443}, {Key: "b", Protocol: "hysteria2", Port: 443}},
		SubDests: []HopDest{{Host: "us.example.com", Port: 443}, {Host: "us.example.com", Port: 8443}}}
	if d := fmt.Sprint(HopDests(r)); d != "[{us.example.com 443} {us.example.com 8443}]" {
		t.Error(d)
	}
}

// Real sing-box processes: a subscriber reaches the exit (TCP and UDP) through
// the relay, with the key of nobody else, and nothing else through it.
func TestHopEndToEnd(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	target := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") })}
	tl, _ := net.Listen("tcp", "127.0.0.1:0")
	go target.Serve(tl)
	defer target.Close()

	exit := model.Relay{ID: 2, Host: "localhost", Enabled: true, ExitAllowPrivate: true, Inbounds: []model.InboundSpec{
		{Key: "hy", Protocol: "hysteria2", Security: "tls", TLSMode: "self", Port: freePort(t)},
		{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Transport: "tcp", Port: freePort(t)}}}
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(exit, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	r := hopRelay()
	r.ListenPort, r.SubPort = freePort(t), freePort(t)
	creds, other := map[string]model.InboundSecret{}, map[string]model.InboundSecret{}
	EnsureUserSecrets(creds, "s5", []model.Relay{r, exit})
	EnsureUserSecrets(other, "s6", []model.Relay{r, exit})
	dir := t.TempDir()
	start := func(name string, c []byte) {
		t.Helper()
		c = []byte(strings.ReplaceAll(string(c), `"listen": "0.0.0.0"`, `"listen": "127.0.0.1"`))
		p := filepath.Join(dir, name+".json")
		os.WriteFile(p, c, 0o600)
		cmd := exec.Command(bin, "run", "-c", p, "-D", dir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	}
	ec, err := BuildServerConfigOpts(exit, sec, false, ServerOptions{Users: ServerUsersFor(exit, map[int64]map[string]model.InboundSecret{5: creds})})
	if err != nil {
		t.Fatal(err)
	}
	start("exit", ec)
	rc, err := BuildServerConfigOpts(r, model.ServerSecrets{}, false, ServerOptions{Hop: []HopUser{
		{Name: HopUserName(5), Key: creds[CredKey(1, SubHopKey)].Password, Dests: HopDests(exit)}}})
	if err != nil {
		t.Fatal(err)
	}
	start("relay", rc)

	// client runs a mixed proxy for one outbound ("" = only the relay)
	client := func(name, key string, cr map[string]model.InboundSecret) int {
		hop, ok := HopOutbound(r, cr)
		if !ok {
			t.Fatal("no way through the relay")
		}
		var h map[string]any
		json.Unmarshal(hop, &h)
		h["tag"] = "hop"
		outs := []any{h}
		for _, sp := range exit.Inbounds {
			if sp.Key != key {
				continue
			}
			ob, _, err := ClientOutbound(exit, sp, UserView(exit, sec, creds))
			if err != nil {
				t.Fatal(err)
			}
			var o map[string]any
			json.Unmarshal(ob, &o)
			o["tag"], o["detour"] = "out", "hop"
			outs = []any{o, h}
		}
		port := freePort(t)
		c, _ := json.Marshal(map[string]any{"log": map[string]any{"level": "warn"},
			"inbounds":  []any{map[string]any{"type": "mixed", "listen": "127.0.0.1", "listen_port": port}},
			"outbounds": outs})
		start(name, c)
		return port
	}
	// one UDP session: after a packet to the exit the rest must not go elsewhere
	secret, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer secret.Close()
	sp := client("c5", "", creds)
	ports := map[string]int{"tcp": client("c1", "tr", creds), "udp": client("c2", "hy", creds),
		"relay alone": client("c3", "", creds), "removed user": client("c4", "tr", other)}
	time.Sleep(1500 * time.Millisecond)
	hy := exit.Inbounds[0].Port
	socksUDP(t, sp, fmt.Sprintf("localhost:%d", hy), secret.LocalAddr().String())
	secret.SetReadDeadline(time.Now().Add(time.Second))
	if n, _, err := secret.ReadFrom(make([]byte, 64)); err == nil {
		t.Errorf("%d bytes reached a forbidden UDP address", n)
	}
	for name, p := range ports {
		pu, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", p))
		hc := &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return pu, nil }}, Timeout: 6 * time.Second}
		resp, err := hc.Get("http://" + tl.Addr().String() + "/")
		got := ""
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			got = string(b)
		}
		if want := name == "tcp" || name == "udp"; (got == "hello") != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

// socksUDP sends one packet to each address over one SOCKS5 UDP association.
func socksUDP(t *testing.T, port int, addrs ...string) {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	b := make([]byte, 64)
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, b[:2])
	c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	if _, err := io.ReadFull(c, b[:10]); err != nil || b[1] != 0 {
		t.Fatal("udp associate", b[:10], err)
	}
	u, err := net.Dial("udp", fmt.Sprintf("127.0.0.1:%d", int(b[8])<<8|int(b[9])))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	for _, a := range addrs {
		host, ps, _ := net.SplitHostPort(a)
		p := 0
		fmt.Sscan(ps, &p)
		pkt := append([]byte{0, 0, 0, 3, byte(len(host))}, host...)
		u.Write(append(pkt, byte(p>>8), byte(p), 'h', 'i'))
		time.Sleep(300 * time.Millisecond)
	}
}
