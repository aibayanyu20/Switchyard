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

func fwdExit() model.Relay {
	now := time.Now()
	return model.Relay{ID: 5, Host: "Home.Example.com", Enabled: true, DeployedAt: &now, Inbounds: []model.InboundSpec{
		{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Port: 443},
		{Key: "hy", Protocol: "hysteria2", Security: "tls", TLSMode: "self", Port: 8443},
		{Key: "ss", Protocol: "shadowsocks", Method: "2022-blake3-aes-128-gcm", Port: 8388},
		{Key: "st", Protocol: "shadowtls", Port: 9443, InnerPort: 9444},
	}, NATPorts: []model.NATPort{{Public: 40443, Local: 443}, {Public: 48443, Local: 8443}, {Public: 48388, Local: 8388}, {Public: 49443, Local: 9443}}}
}

func TestExitForwards(t *testing.T) {
	got := fmt.Sprint(ExitForwards(fwdExit()))
	// sorted by key; shadowsocks has no subscribers, no client without chains has ShadowTLS
	if want := "[{5 hy 0 home.example.com 48443} {5 tr 0 home.example.com 40443}]"; got != want {
		t.Fatalf("%s, want %s", got, want)
	}
}

func TestFwdConfig(t *testing.T) {
	r := hopRelay()
	opts := ServerOptions{Hop: []HopUser{{Name: "r5", Key: NewSS2022Key(model.RelaySS2022Method), Dests: []HopDest{{Host: "home.example.com", Port: 40443}}}},
		Fwd: []HopFwd{{Exit: 5, Key: "hy", Port: 20010, Host: "home.example.com", DestPort: 48443}, {Exit: 5, Key: "tr", Port: 20011, Host: "1.2.3.4", DestPort: 40443},
			{Exit: 5, Key: "x", Port: 0, Host: "home.example.com", DestPort: 1}}}
	r.Inbounds = []model.InboundSpec{{Key: "socks", Protocol: "socks", Port: 1080}} // has the private guard
	b, err := BuildServerConfigOpts(r, model.ServerSecrets{Inbounds: map[string]model.InboundSecret{"socks": {Username: "u", Password: "p"}}}, false, opts)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Inbounds []map[string]any `json:"inbounds"`
		Route    struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	json.Unmarshal(b, &c)
	var fwd []map[string]any
	for _, in := range c.Inbounds {
		if in["type"] == "direct" {
			fwd = append(fwd, in)
		}
	}
	if len(fwd) != 2 || fwd[0]["tag"] != "fwd-5-hy" || fwd[0]["listen_port"] != float64(20010) || fwd[0]["override_address"] != "home.example.com" ||
		fwd[0]["override_port"] != float64(48443) || fwd[0]["network"] != nil || fwd[1]["override_address"] != "1.2.3.4" {
		t.Fatalf("inbounds: %+v", fwd)
	}
	ru := c.Route.Rules
	if len(ru) < 2 || fmt.Sprint(ru[0]["inbound"]) != "[fwd-5-hy fwd-5-tr]" || ru[0]["outbound"] != "direct" || ru[0]["action"] != "route" || len(ru[0]) != 3 ||
		fmt.Sprint(ru[1]["inbound"]) != "[sub-in]" {
		t.Fatalf("the forwards go first: %s", b)
	}
	for i, x := range ru {
		if x["ip_is_private"] == true && i == 0 {
			t.Fatal("the private guard must come after the forwards")
		}
	}
	singBoxConfigCheck(t, b)

	// a relay-only deploy builds from a bare record
	bare, err := BuildServerConfigOpts(model.Relay{RoleRelay: true, ListenPort: 20001, Key: r.Key}, model.ServerSecrets{}, true, ServerOptions{Fwd: opts.Fwd})
	if err != nil || !strings.Contains(string(bare), `"fwd-5-tr"`) || !strings.Contains(string(bare), `"listen": "::"`) {
		t.Fatalf("%v %s", err, bare)
	}
	singBoxConfigCheck(t, bare)
	// an exit that is no relay gets none
	ex, _ := BuildServerConfigOpts(model.Relay{}, model.ServerSecrets{}, false, ServerOptions{Fwd: opts.Fwd})
	if strings.Contains(string(ex), "fwd-") {
		t.Fatalf("%s", ex)
	}
}

func singBoxConfigCheck(t *testing.T, cfg []byte) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Log("sing-box not installed: structural checks only")
		return
	}
	f := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(f, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "check", "-c", f).CombinedOutput(); err != nil {
		t.Fatalf("sing-box check: %v\n%s\n%s", err, out, cfg)
	}
}

func TestFwdPorts(t *testing.T) {
	r := hopRelay() // ListenPort 20001, SubPort 20002
	r.Inbounds = []model.InboundSpec{{Key: "x", Protocol: "trojan", Port: 20003}}
	want := ExitForwards(fwdExit())
	r.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Port: 20020}, {Exit: 5, Key: "gone", Port: 20021}}
	got := WithFwdPorts(r, want)
	if got[0].Port != 0 || got[1].Port != 20020 || got[1].Key != "tr" {
		t.Fatalf("the ports of the last deploy: %+v", got)
	}
	picked := PickFwdPorts(r, got)
	if picked[1].Port != 20020 {
		t.Fatal("a good port stays")
	}
	if p := picked[0].Port; p == 0 || p == 20001 || p == 20002 || p == 20003 || p == 20020 || p == 22 {
		t.Fatal(p)
	}

	// NAT: only forwarded ports, none taken twice, and the exhaustion is said
	r.SubFwd = nil
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}, {Public: 30003, Local: 20003}, {Public: 30004, Local: 20004}, {Public: 22, Local: 22}}
	picked = PickFwdPorts(r, want)
	if picked[0].Port != 20004 || picked[1].Port != 0 {
		t.Fatalf("%+v", picked)
	}
	r.SubFwd = picked
	if PickListenPort(r) != 0 {
		t.Fatal("the relay port must not take a forward")
	}
	host, port, ok := FwdEndpoint(r, want[0])
	if !ok || host != "127.0.0.1" || port != 30004 {
		t.Fatal(host, port, ok)
	}
	if _, _, ok := FwdEndpoint(r, want[1]); ok || !FwdNoPort(r, want[1]) || FwdNoPort(r, want[0]) {
		t.Fatal("no port for the second one")
	}
	moved := want[0]
	moved.DestPort = 1
	if _, _, ok := FwdEndpoint(r, moved); ok {
		t.Fatal("the exit has moved: not ready until the relay is deployed again")
	}
	free := &fakeExec{handle: func(string, string) (string, string, int) { return "", "", 0 }}
	msgs, err := repickFwdPorts(context.Background(), free, &r, ProbeResult{})
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0], "1 个") || r.SubFwd[0].Port != 20004 {
		t.Fatal(msgs, err, r.SubFwd)
	}
	ports := fmt.Sprint(subPorts(r))
	if !strings.Contains(ports, "20004") || !strings.Contains(ports, "20002") {
		t.Fatal(ports)
	}
	if !strings.Contains(FwdBlockedHint(r, []int{20004}), "外网 30004 → 内网 20004") {
		t.Fatal(FwdBlockedHint(r, []int{20004}))
	}
	// a busy port moves
	r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30005, Local: 20005})
	msgs, err = repickFwdPorts(context.Background(), free, &r, ProbeResult{Ports: []PortState{{Port: 20004, TCP: true, BusyTCP: true}}})
	if err != nil || r.SubFwd[0].Port != 20005 || r.SubFwd[1].Port != 0 || len(msgs) != 2 || !strings.Contains(msgs[0], "20005") {
		t.Fatal(msgs, err, r.SubFwd)
	}
	// a protocol added later leaves the forwards alone while it can
	r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30006, Local: 20006})
	for i, want := range []int{20004, 20006} { // 20005 is the forward
		r.Inbounds = append(r.Inbounds, model.InboundSpec{Key: fmt.Sprint("y", i), Protocol: "trojan", Transport: "tcp"})
		AssignPorts(&r)
		if p := r.Inbounds[i+1].Port; p != want {
			t.Fatal(i, p)
		}
	}
}

// The forwards are part of the hop hash: where they lead and their ports, not
// the keys of the subscribers.
func TestFwdHash(t *testing.T) {
	r := hopRelay()
	users := []HopUser{{Name: "r5", Key: "K5"}}
	if HopHash(r, users, nil) != HopHash(r, users, []HopFwd{}) {
		t.Fatal("no forwards: as before")
	}
	fwd := []HopFwd{{Exit: 5, Key: "tr", Port: 20010, Host: "home.example.com", DestPort: 40443}}
	h := HopHash(r, users, fwd)
	if h == HopHash(r, users, nil) || HopHash(r, nil, fwd) == "" {
		t.Fatal("a forward must count, also without hop users")
	}
	if HopHash(r, []HopUser{{Name: "r5", Key: "other"}}, fwd) == h {
		t.Fatal("the keys still count for the 订阅中转")
	}
	if fwdHash(r, fwd) != fwdHash(hopRelay(), fwd) {
		t.Fatal("forwards do not depend on keys")
	}
	for name, f := range map[string]func(*HopFwd){"address": func(f *HopFwd) { f.Host = "new.example.com" },
		"port": func(f *HopFwd) { f.DestPort = 1 }, "local": func(f *HopFwd) { f.Port = 20011 }} {
		g := append([]HopFwd(nil), fwd...)
		f(&g[0])
		if HopHash(r, users, g) == h {
			t.Errorf("%s: the relay must be redeployed", name)
		}
	}
	if HopHash(r, users, append(fwd, HopFwd{Exit: 6, Key: "x", Host: "a", DestPort: 1})) == h {
		t.Error("a new forward needs a deploy")
	}
	// a NAT relay without a port: a new mapping is worth another deploy
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}}
	none := []HopFwd{{Exit: 5, Key: "tr", Host: "h", DestPort: 1}}
	h = HopHash(r, nil, none)
	r.NATPorts = append(r.NATPorts, model.NATPort{Public: 30002, Local: 20002})
	if HopHash(r, nil, none) == h {
		t.Fatal("a new port must be noticed")
	}
	o := ServerOptions{Fwd: fwd}
	if FullHash(r, o) == FullHash(r, ServerOptions{}) {
		t.Fatal("FullHash")
	}
}

func TestForwardedOutbound(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"ip", `{"type":"trojan","server":"1.2.3.4","server_port":443,"password":"p","tls":{"enabled":true}}`,
			`{"type":"trojan","password":"p","server":"9.9.9.9","server_port":20010,"tls":{"enabled":true}}`},
		{"name", `{"type":"trojan","server":"home.example.com","server_port":443,"password":"p","tls":{"enabled":true}}`,
			`{"type":"trojan","password":"p","server":"9.9.9.9","server_port":20010,"tls":{"enabled":true,"server_name":"home.example.com"}}`},
		{"pinned", `{"type":"hysteria2","server":"home.example.com","server_port":8443,"password":"p","tls":{"alpn":["h3"],"enabled":true,"server_name":"switchyard.local","certificate_public_key_sha256":["x"]}}`,
			`{"type":"hysteria2","password":"p","server":"9.9.9.9","server_port":20010,"tls":{"alpn":["h3"],"certificate_public_key_sha256":["x"],"enabled":true,"server_name":"switchyard.local"}}`},
		{"reality", `{"type":"vless","server":"home.example.com","server_port":443,"uuid":"u","tls":{"enabled":true,"server_name":"www.apple.com","reality":{"enabled":true,"public_key":"k","short_id":"s"}}}`,
			`{"type":"vless","server":"9.9.9.9","server_port":20010,"tls":{"enabled":true,"reality":{"enabled":true,"public_key":"k","short_id":"s"},"server_name":"www.apple.com"},"uuid":"u"}`},
		{"ws", `{"type":"vless","server":"home.example.com","server_port":443,"uuid":"u","transport":{"type":"ws","path":"/x"}}`,
			`{"type":"vless","server":"9.9.9.9","server_port":20010,"transport":{"headers":{"Host":"home.example.com"},"path":"/x","type":"ws"},"uuid":"u"}`},
		{"ws host kept", `{"type":"vless","server":"home.example.com","server_port":443,"uuid":"u","transport":{"type":"ws","headers":{"Host":"cdn.example.com"}}}`,
			`{"type":"vless","server":"9.9.9.9","server_port":20010,"transport":{"headers":{"Host":"cdn.example.com"},"type":"ws"},"uuid":"u"}`},
		{"httpupgrade", `{"type":"vmess","server":"home.example.com","server_port":80,"uuid":"u","transport":{"type":"httpupgrade","path":"/"}}`,
			`{"type":"vmess","server":"9.9.9.9","server_port":20010,"transport":{"host":"home.example.com","path":"/","type":"httpupgrade"},"uuid":"u"}`},
		// naive at an IP pins its certificate, whose SANs are the exit's IP and CertDNSName
		{"naive ip", `{"type":"naive","server":"1.2.3.4","server_port":443,"username":"u","password":"p","tls":{"enabled":true,"certificate":"PEM"}}`,
			`{"type":"naive","password":"p","server":"9.9.9.9","server_port":20010,"tls":{"certificate":"PEM","enabled":true,"server_name":"switchyard.local"},"username":"u"}`},
		{"naive name", `{"type":"naive","server":"home.example.com","server_port":443,"username":"u","password":"p","tls":{"enabled":true,"certificate":"PEM","server_name":"home.example.com"}}`,
			`{"type":"naive","password":"p","server":"9.9.9.9","server_port":20010,"tls":{"certificate":"PEM","enabled":true,"server_name":"home.example.com"},"username":"u"}`},
		{"no tls", `{"type":"socks","server":"home.example.com","server_port":1080,"version":"5"}`,
			`{"type":"socks","server":"9.9.9.9","server_port":20010,"version":"5"}`},
	}
	for _, c := range cases {
		got, err := ForwardedOutbound(json.RawMessage(c.in), "9.9.9.9", 20010)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %v\n got %s\nwant %s", c.name, err, got, c.want)
		}
	}
}

// Real sing-box processes: a client that only knows the relay's address and a
// forward reaches the exit over TCP (trojan) and UDP (hysteria2), signing in
// at the exit; a wrong key gets nowhere.
func TestFwdEndToEnd(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	target := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") })}
	tl, _ := net.Listen("tcp", "127.0.0.1:0")
	go target.Serve(tl)
	defer target.Close()

	now := time.Now()
	exit := model.Relay{ID: 2, Host: "localhost", Enabled: true, DeployedAt: &now, ExitAllowPrivate: true, Inbounds: []model.InboundSpec{
		{Key: "hy", Protocol: "hysteria2", Security: "tls", TLSMode: "self", Port: freePort(t)},
		{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Transport: "tcp", Port: freePort(t)}}}
	sec := model.ServerSecrets{}
	if _, err := EnsureMaterial(exit, &sec, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	r := hopRelay()
	r.ListenPort, r.SubPort = freePort(t), 0
	fwd := ExitForwards(exit)
	for i := range fwd {
		fwd[i].Port = freePort(t)
	}
	r.SubFwd = fwd
	creds, other := map[string]model.InboundSecret{}, map[string]model.InboundSecret{}
	EnsureUserSecrets(creds, "s5", []model.Relay{exit})
	EnsureUserSecrets(other, "s6", []model.Relay{exit})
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
	rc, err := BuildServerConfigOpts(r, model.ServerSecrets{}, false, ServerOptions{Fwd: fwd})
	if err != nil {
		t.Fatal(err)
	}
	start("relay", rc)

	client := func(name, key string, cr map[string]model.InboundSecret) int {
		for _, sp := range exit.Inbounds {
			if sp.Key != key {
				continue
			}
			ob, _, err := ClientOutbound(exit, sp, UserView(exit, sec, cr))
			if err != nil {
				t.Fatal(err)
			}
			want := HopFwd{Exit: exit.ID, Key: key, Host: "localhost", DestPort: sp.Port}
			host, port, ok := FwdEndpoint(r, want)
			if !ok {
				t.Fatal("no forward", key)
			}
			if ob, err = ForwardedOutbound(ob, host, port); err != nil {
				t.Fatal(err)
			}
			var o map[string]any
			json.Unmarshal(ob, &o)
			o["tag"] = "out"
			port = freePort(t)
			c, _ := json.Marshal(map[string]any{"log": map[string]any{"level": "warn"},
				"inbounds":  []any{map[string]any{"type": "mixed", "listen": "127.0.0.1", "listen_port": port}},
				"outbounds": []any{o}})
			start(name, c)
			return port
		}
		t.Fatal("no inbound", key)
		return 0
	}
	ports := map[string]int{"tcp": client("c1", "tr", creds), "udp": client("c2", "hy", creds), "removed user": client("c3", "tr", other)}
	time.Sleep(1500 * time.Millisecond)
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
		if want := name != "removed user"; (got == "hello") != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

// A forward a deploy leaves out (nobody active needs it for a while) keeps
// its port: the next deploy that wants it again gives it back, and nothing
// else takes it meanwhile while another port is free.
func TestFwdKeptPorts(t *testing.T) {
	r := hopRelay() // ListenPort 20001, SubPort 20002
	want := ExitForwards(fwdExit())
	r.SubFwd = PickFwdPorts(r, WithFwdPorts(r, want))
	old := map[string]int{}
	for _, f := range r.SubFwd {
		old[f.Key] = f.Port
	}

	// the deploy without them keeps them
	spec := r
	spec.SubFwd = nil
	kept := KeptFwd(r, spec)
	if len(kept) != len(want) {
		t.Fatalf("kept %+v", kept)
	}
	r.SubFwd, r.SubFwdKept = nil, kept
	// back again: the same ports, never a new random one
	for range 20 {
		got := PickFwdPorts(r, WithFwdPorts(r, want))
		for _, f := range got {
			if f.Port != old[f.Key] {
				t.Fatalf("%s moved from %d to %d", f.Key, old[f.Key], f.Port)
			}
		}
	}
	// only one comes back: the other stays kept, and a new forward avoids its port
	one := WithFwdPorts(r, want[:1])
	spec.SubFwd = one
	r2 := r
	r2.SubFwd, r2.SubFwdKept = one, KeptFwd(r, spec)
	if len(r2.SubFwdKept) != 1 || r2.SubFwdKept[0].Key != want[1].Key {
		t.Fatalf("kept %+v", r2.SubFwdKept)
	}
	other := HopFwd{Exit: 9, Key: "x", Host: "1.2.3.4", DestPort: 1}
	if keptFor(r2, []HopFwd{other}, 0, old[want[1].Key]) != true || keptFor(r2, want, 1, old[want[1].Key]) {
		t.Fatal("keptFor")
	}
	if !subUses(r2, old[want[1].Key]) {
		t.Fatal("a kept port is the 转发端口's")
	}

	// a port something else got meanwhile is not kept, nor a missing one
	spec = r
	spec.SubFwd = nil
	spec.ListenPort = old[want[0].Key]
	prev := r
	prev.SubFwd, prev.SubFwdKept = []HopFwd{{Exit: 5, Key: want[0].Key, Port: old[want[0].Key]}, {Exit: 5, Key: "none"}}, kept[1:]
	if k := KeptFwd(prev, spec); len(k) != 1 || k[0].Key != want[1].Key {
		t.Fatalf("kept %+v", k)
	}

	// NAT: a new forward takes a kept port only when no other is left
	n := hopRelay()
	n.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}, {Public: 30003, Local: 20003}, {Public: 30004, Local: 20004}}
	n.SubFwdKept = []HopFwd{{Exit: 9, Key: "gone", Port: 20003}}
	got := PickFwdPorts(n, want)
	if got[0].Port != 20004 || got[1].Port != 20003 {
		t.Fatalf("%+v", got)
	}
}

// On a NAT machine the relay port that is busy moves to a free forwarded
// port, not to the 订阅中转 or a 转发端口 (nothing listens there before their
// first deploy), unless no other is left.
func TestNATRepickAvoidsSubPorts(t *testing.T) {
	r := hopRelay() // ListenPort 20001, SubPort 20002
	r.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}, {Public: 30003, Local: 20003}, {Public: 30004, Local: 20004}}
	r.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Port: 20003}}
	if p := nextNATPort(r); p != 20004 {
		t.Fatal(p)
	}
	r.SubFwdKept, r.SubFwd = r.SubFwd, nil
	if p := nextNATPort(r); p != 20004 {
		t.Fatal("kept", p)
	}
	r.NATPorts = r.NATPorts[:3]
	if p := nextNATPort(r); p != 20002 {
		t.Fatal("none other left", p)
	}

	// relay and exit: the relay port is repicked by pickPublic
	s := hopRelay()
	s.NATPorts = []model.NATPort{{Public: 30001, Local: 20001}, {Public: 30002, Local: 20002}, {Public: 30003, Local: 20003}, {Public: 30004, Local: 20004}, {Public: 30005, Local: 20005}}
	s.Inbounds = []model.InboundSpec{{Key: "tr", Protocol: "trojan", Security: "tls", TLSMode: "self", Port: 20005}}
	s.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Port: 20003}}
	free := &fakeExec{handle: func(string, string) (string, string, int) { return "", "", 0 }}
	spec := s
	if _, err := repickPorts(context.Background(), free, &spec, ProbeResult{PortBusy: true}, false); err != nil || spec.ListenPort != 20004 {
		t.Fatal(err, spec.ListenPort)
	}
	s.NATPorts = s.NATPorts[:3]
	s.Inbounds[0].Port, s.ListenPort, s.SubPort = 20001, 20003, 0
	s.SubFwd = []HopFwd{{Exit: 5, Key: "tr", Port: 20002}}
	spec = s
	if _, err := repickPorts(context.Background(), free, &spec, ProbeResult{PortBusy: true}, false); err != nil || spec.ListenPort != 20002 {
		t.Fatal("none other left", err, spec.ListenPort)
	}
}
