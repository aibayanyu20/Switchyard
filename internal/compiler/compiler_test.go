package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func node(id int64, enabled bool, ob string) model.Node {
	return model.Node{ID: id, Name: "n" + string(rune('0'+id)), Enabled: enabled, Outbound: json.RawMessage(ob)}
}

func rule(out model.OutboundRef, m model.RuleMatch) model.Rule {
	return model.Rule{Enabled: true, Outbound: out, Match: m}
}

func snapshot() Input {
	s := model.DefaultSettings()
	return Input{
		Settings: s,
		Nodes: []model.Node{
			node(3, true, `{"type":"trojan","server":"tj.example.net","server_port":443,"password":"pw","tls":{"enabled":true,"server_name":"tj.example.net"}}`),
			node(1, true, `{"type":"vless","server":"la1.example.net","server_port":443,"uuid":"b831381d-6324-4d53-ad4f-8cda48b30811","flow":"xtls-rprx-vision","tls":{"enabled":true,"server_name":"www.apple.com","utls":{"enabled":true,"fingerprint":"chrome"},"reality":{"enabled":true,"public_key":"jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0","short_id":"0123abcd"}}}`),
			node(2, true, `{"type":"shadowsocks","server":"1.2.3.4","server_port":8388,"method":"2022-blake3-aes-128-gcm","password":"8JCsPssfgS8tiRwiMlhARg==","tag":"evil"}`),
			node(4, false, `{"type":"hysteria2","server":"hy.example.net","server_port":8443,"password":"x","tls":{"enabled":true,"server_name":"hy.example.net"}}`),
			node(5, false, `{"type":"vmess","server":"vm.example.net","server_port":443,"uuid":"b831381d-6324-4d53-ad4f-8cda48b30811","security":"auto","transport":{"type":"ws","path":"/ws"}}`),
			node(6, true, `{"type":"tuic","server":"tu.example.net","server_port":443,"uuid":"b831381d-6324-4d53-ad4f-8cda48b30811","password":"p","tls":{"enabled":true,"server_name":"tu.example.net","alpn":["h3"]}}`),
			node(7, true, `{"type":"socks","server":"10.0.0.9","server_port":1080,"version":"5"}`),
		},
		Devices: []model.Device{
			{ID: 2, Name: "laptop", Username: "laptop", Password: "abcd1234", DefaultOutbound: "direct", Enabled: true,
				Rules: []model.Rule{
					rule("block", model.RuleMatch{Geosite: []string{"category-ads-all"}}),
					rule(model.NodeRef(4), model.RuleMatch{DomainSuffix: []string{"openai.com"}, DomainKeyword: []string{"chatgpt"}}),
					rule("direct", model.RuleMatch{GeoIP: []string{"cn", "private"}, Geosite: []string{"cn"}}),
					{Enabled: false, Outbound: model.NodeRef(5), Match: model.RuleMatch{Domain: []string{"x.com"}}},
				}},
			{ID: 1, Name: "vm-01", Username: "dev-01", Password: "s3cret!#", DefaultOutbound: model.NodeRef(1), Enabled: true,
				Rules: []model.Rule{
					rule(model.NodeRef(3), model.RuleMatch{Domain: []string{"api.example.com"}, DomainRegex: []string{`^.*\.netflix\.(com|net)$`}, Port: []int{443}, PortRange: []string{"8000:9000"}}),
					rule("block", model.RuleMatch{IPCIDR: []string{"10.0.0.0/8", "fd00::/8", "1.1.1.1"}, Network: "udp"}),
					rule("direct", model.RuleMatch{PortRange: []string{":1024", "60000:"}}),
				}},
			{ID: 3, Name: "off", Username: "off", Password: "xxxx", DefaultOutbound: model.NodeRef(5), Enabled: false},
			{ID: 4, Name: "blocked", Username: "blk", Password: "yyyy", DefaultOutbound: "block", Enabled: true},
		},
		ClashAPIListen: "127.0.0.1:9090",
		ClashAPISecret: "sekret",
	}
}

func singboxCheck(t *testing.T, cfg []byte) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		if _, e := os.Stat("/opt/homebrew/bin/sing-box"); e == nil {
			bin = "/opt/homebrew/bin/sing-box"
		} else {
			t.Skip("sing-box not installed")
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "check", "-c", p, "-D", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sing-box check failed: %v\n%s\nconfig:\n%s", err, out, cfg)
	}
}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCompileSnapshot(t *testing.T) {
	in := snapshot()
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	again, _ := Compile(in)
	if !bytes.Equal(out, again) {
		t.Fatal("output not deterministic")
	}
	cfg := decode(t, out)

	// outbounds: direct + enabled nodes 1,2,3,6,7 + disabled-but-referenced 4. Not 5 (only disabled rule / disabled device).
	var tags []string
	for _, o := range cfg["outbounds"].([]any) {
		tags = append(tags, o.(map[string]any)["tag"].(string))
	}
	want := []string{"direct", "node-1", "node-2", "node-3", "node-4", "node-6", "node-7"}
	if !slices.Equal(tags, want) {
		t.Fatalf("outbound tags = %v, want %v", tags, want)
	}
	inb := cfg["inbounds"].([]any)
	if len(inb) != 1 {
		t.Fatalf("want 1 inbound, got %d", len(inb))
	}
	users := inb[0].(map[string]any)["users"].([]any)
	var names []string
	for _, u := range users {
		names = append(names, u.(map[string]any)["username"].(string))
	}
	if !slices.Equal(names, []string{"dev-01", "laptop", "blk"}) {
		t.Fatalf("users = %v", names)
	}
	route := cfg["route"].(map[string]any)
	if route["default_domain_resolver"] != "dns-direct" {
		t.Fatal("default_domain_resolver missing")
	}
	var rsTags []string
	for _, rs := range route["rule_set"].([]any) {
		m := rs.(map[string]any)
		rsTags = append(rsTags, m["tag"].(string))
		if m["http_client"] != "dl-direct" || m["download_detour"] != nil || !strings.HasSuffix(m["url"].(string), m["tag"].(string)+".srs") {
			t.Fatalf("bad rule_set %v", m)
		}
	}
	if !slices.Equal(rsTags, []string{"geosite-category-ads-all", "geosite-cn", "geoip-cn", "geoip-private"}) {
		t.Fatalf("rule_set tags = %v", rsTags)
	}
	rules := route["rules"].([]any)
	// self-reject + sniff + dev-01(3 rules + fallback) + laptop(3 + fallback) + blk(fallback) + final reject
	if len(rules) != 2+4+4+1+1 {
		t.Fatalf("rule count = %d", len(rules))
	}
	self := rules[0].(map[string]any)
	if self["action"] != "reject" || fmt.Sprint(self["inbound"]) != "[in-proxy]" ||
		fmt.Sprint(self["ip_cidr"]) != "[127.0.0.0/8 ::1/128]" || fmt.Sprint(self["domain"]) != "[localhost]" ||
		fmt.Sprint(self["domain_suffix"]) != "[.localhost]" || self["auth_user"] != nil {
		t.Fatalf("self-reject rule wrong: %v", self)
	}
	first := rules[1].(map[string]any)
	last := rules[len(rules)-1].(map[string]any)
	// Sniff must be guarded by ip_cidr so domain destinations route on the
	// requested name, not a client-controlled Host / SNI.
	if first["action"] != "sniff" || fmt.Sprint(first["ip_cidr"]) != "[0.0.0.0/0 ::/0]" ||
		last["action"] != "reject" || last["inbound"] == nil {
		t.Fatalf("first/last rule wrong: %v %v", first, last)
	}
	r1 := rules[2].(map[string]any)
	if r1["auth_user"].([]any)[0] != "dev-01" || r1["outbound"] != "node-3" {
		t.Fatalf("rule 1 = %v", r1)
	}
	if blk := rules[len(rules)-2].(map[string]any); blk["action"] != "reject" || blk["auth_user"].([]any)[0] != "blk" {
		t.Fatalf("blk fallback = %v", blk)
	}
	if strings.Contains(string(out), "evil") {
		t.Fatal("node tag not overwritten")
	}
	exp := cfg["experimental"].(map[string]any)
	if exp["clash_api"].(map[string]any)["secret"] != "sekret" {
		t.Fatal("clash api secret missing")
	}
}

func TestCompileZeroDevices(t *testing.T) {
	in := snapshot()
	for i := range in.Devices {
		in.Devices[i].Enabled = false
	}
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	cfg := decode(t, out)
	if n := len(cfg["inbounds"].([]any)); n != 0 {
		t.Fatalf("zero devices must produce no inbound (open proxy), got %d", n)
	}
	if strings.Contains(string(out), `"mixed"`) {
		t.Fatal("mixed inbound present")
	}
	if strings.Contains(string(out), "node-5") || strings.Contains(string(out), "node-4") {
		t.Fatal("disabled unreferenced nodes emitted")
	}
	// No device: nothing references rule sets.
	if _, ok := cfg["route"].(map[string]any)["rule_set"]; ok {
		t.Fatal("unreferenced rule_set emitted")
	}
}

func TestCompileDNSVariants(t *testing.T) {
	cases := []struct {
		spec, typ, server string
		port              int
		path              string
		wantErr           bool
	}{
		{spec: "223.5.5.5", typ: "udp", server: "223.5.5.5"},
		{spec: "", typ: "udp", server: "223.5.5.5"},
		{spec: "1.1.1.1:5353", typ: "udp", server: "1.1.1.1", port: 5353},
		{spec: "2400:3200::1", typ: "udp", server: "2400:3200::1"},
		{spec: "udp://8.8.8.8", typ: "udp", server: "8.8.8.8"},
		{spec: "tcp://8.8.8.8:53", typ: "tcp", server: "8.8.8.8", port: 53},
		{spec: "tls://1.1.1.1", typ: "tls", server: "1.1.1.1"},
		{spec: "https://1.1.1.1/dns-query", typ: "https", server: "1.1.1.1"},
		{spec: "https://dns.alidns.com/resolve", typ: "https", server: "dns.alidns.com", path: "/resolve"},
		{spec: "quic://dns.adguard.com", typ: "quic", server: "dns.adguard.com"},
		{spec: "ftp://1.1.1.1", wantErr: true},
		{spec: "tls://1.1.1.1:99999", wantErr: true},
		{spec: "tls://1.1.1.1/x", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.spec, func(t *testing.T) {
			in := snapshot()
			in.Settings.DNSDirect = c.spec
			out, err := Compile(in)
			if c.wantErr {
				var ve *ValidationError
				if !errors.As(err, &ve) {
					t.Fatalf("want ValidationError, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			srv := decode(t, out)["dns"].(map[string]any)["servers"].([]any)[0].(map[string]any)
			if srv["type"] != c.typ || srv["server"] != c.server || srv["tag"] != "dns-direct" {
				t.Fatalf("server = %v", srv)
			}
			if p, _ := srv["server_port"].(float64); int(p) != c.port {
				t.Fatalf("port = %v", srv["server_port"])
			}
			if p, _ := srv["path"].(string); p != c.path {
				t.Fatalf("path = %v", srv["path"])
			}
			singboxCheck(t, out)
		})
	}
}

func TestCompileNodeDetour(t *testing.T) {
	in := snapshot()
	in.Settings.RuleSetDetour = model.NodeRef(5) // disabled node, referenced by settings → emitted
	out, err := Compile(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"http_client": "dl-node-5"`) || !strings.Contains(string(out), `"tag": "node-5"`) {
		t.Fatalf("detour node missing:\n%s", out)
	}
	singboxCheck(t, out)
}

func TestValidation(t *testing.T) {
	type mut func(*Input)
	dev := func(f func(*model.Device)) mut { return func(in *Input) { f(&in.Devices[1]) } } // vm-01 (dev-01)
	cases := []struct {
		name string
		mut  mut
		want []string // substrings expected among problems
	}{
		{"bad cidr", dev(func(d *model.Device) { d.Rules[1].Match.IPCIDR = []string{"10.0.0/8"} }),
			[]string{`设备 vm-01 规则 #2: IP 段 "10.0.0/8" 无效`}},
		{"bad regex", dev(func(d *model.Device) { d.Rules[0].Match.DomainRegex = []string{"(a"} }),
			[]string{`设备 vm-01 规则 #1: 正则 "(a" 无效`}},
		{"bad port", dev(func(d *model.Device) { d.Rules[0].Match.Port = []int{0, 70000} }),
			[]string{"规则 #1: 端口 0 无效", "规则 #1: 端口 70000 无效"}},
		{"bad port ranges", dev(func(d *model.Device) { d.Rules[2].Match.PortRange = []string{"9:1", ":", "a:b", "80", "1:70000"} }),
			[]string{`端口范围 "9:1"`, `端口范围 ":"`, `端口范围 "a:b"`, `端口范围 "80"`, `端口范围 "1:70000"`}},
		{"bad network", dev(func(d *model.Device) { d.Rules[1].Match.Network = "sctp" }),
			[]string{`网络类型 "sctp" 无效`}},
		{"icmp on proxy device", dev(func(d *model.Device) { d.Rules[1].Match.Network = "icmp" }),
			[]string{"ICMP（ping）只在旁路由模式下能分流"}},
		{"drop detour", func(in *Input) { in.Settings.RuleSetDetour = "drop" }, []string{"规则集下载出口不能为 drop"}},
		{"empty rule", dev(func(d *model.Device) { d.Rules[0].Match = model.RuleMatch{} }),
			[]string{"设备 vm-01 规则 #1: 没有任何匹配条件"}},
		{"bad geosite", dev(func(d *model.Device) { d.Rules[0].Match.Geosite = []string{"Netflix"} }),
			[]string{`geosite 名称 "Netflix" 无效`}},
		{"bad geoip", dev(func(d *model.Device) { d.Rules[0].Match.GeoIP = []string{"c n"} }),
			[]string{`geoip 名称 "c n" 无效`}},
		{"missing node", dev(func(d *model.Device) { d.Rules[0].Outbound = model.NodeRef(99) }),
			[]string{"规则 #1: 出口引用的节点 #99 不存在"}},
		{"bad ref syntax", dev(func(d *model.Device) { d.DefaultOutbound = "group:1" }),
			[]string{`设备 vm-01 默认出口: 出口 "group:1" 无效`}},
		{"empty ref", dev(func(d *model.Device) { d.Rules[2].Outbound = "" }),
			[]string{`规则 #3: 出口 "" 无效`}},
		{"bad username", dev(func(d *model.Device) { d.Username = "Dev 01" }),
			[]string{`用户名 "Dev 01" 无效`}},
		{"short password", dev(func(d *model.Device) { d.Password = "abc" }),
			[]string{"密码长度须为 4-64"}},
		{"password colon", dev(func(d *model.Device) { d.Password = "ab:cd" }),
			[]string{"密码不能包含"}},
		{"password non-ascii", dev(func(d *model.Device) { d.Password = "密码密码" }),
			[]string{"可打印 ASCII"}},
		{"duplicate username", func(in *Input) { in.Devices[0].Username = "dev-01" },
			[]string{`用户名 "dev-01" 与设备`}},
		{"bad port setting", func(in *Input) { in.Settings.ProxyPort = 0 }, []string{"代理端口 0 无效"}},
		{"bad listen", func(in *Input) { in.Settings.ProxyListen = "localhost" }, []string{`监听地址 "localhost" 不是合法 IP`}},
		{"block detour", func(in *Input) { in.Settings.RuleSetDetour = "block" }, []string{"规则集下载出口不能为 block"}},
		{"missing detour node", func(in *Input) { in.Settings.RuleSetDetour = model.NodeRef(42) }, []string{"节点 #42 不存在"}},
		{"bad node json", func(in *Input) { in.Nodes[0].Outbound = json.RawMessage(`[1]`) }, []string{"节点 #3", "不是 JSON 对象"}},
		{"node no type", func(in *Input) { in.Nodes[0].Outbound = json.RawMessage(`{"server":"x"}`) }, []string{"缺少 \"type\""}},
		{"bad log level", func(in *Input) { in.Settings.LogLevel = "loud" }, []string{`日志级别 "loud" 无效`}},
		{"geosite url without name", func(in *Input) { in.Settings.GeositeURL = "https://x.example/a.srs" }, []string{"必须包含 {name}"}},
		{"multiple problems", dev(func(d *model.Device) {
			d.Rules[0].Match.IPCIDR = []string{"bad"}
			d.Rules[2].Match.Port = []int{-1}
		}), []string{`规则 #1: IP 段 "bad" 无效`, "规则 #3: 端口 -1 无效"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := snapshot()
			c.mut(&in)
			out, err := Compile(in)
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("want *ValidationError, got %v (out %d bytes)", err, len(out))
			}
			if out != nil {
				t.Fatal("config produced despite errors")
			}
			all := strings.Join(ve.Problems, "\n")
			for _, w := range c.want {
				if !strings.Contains(all, w) {
					t.Errorf("missing %q in problems:\n%s", w, all)
				}
			}
			if ve.Error() != strings.Join(ve.Problems, "; ") {
				t.Error("Error() mismatch")
			}
		})
	}
}

func TestValidationIgnoresDisabled(t *testing.T) {
	in := snapshot()
	in.Devices[2].Rules = []model.Rule{rule(model.NodeRef(99), model.RuleMatch{IPCIDR: []string{"nope"}})} // disabled device
	in.Devices[0].Rules[3].Match.DomainRegex = []string{"(("}                                              // disabled rule
	if _, err := Compile(in); err != nil {
		t.Fatalf("disabled device/rule should not be validated: %v", err)
	}
}

func TestOutboundTag(t *testing.T) {
	for in, want := range map[model.OutboundRef]string{"direct": "direct", "block": "block", "node:12": "node-12"} {
		if got := OutboundTag(in); got != want {
			t.Errorf("OutboundTag(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRefFromTag(t *testing.T) {
	for _, ref := range []model.OutboundRef{model.OutboundDirect, model.OutboundBlock, model.NodeRef(1), model.NodeRef(12), model.NodeRef(9007199254740993)} {
		got, ok := RefFromTag(OutboundTag(ref))
		if !ok || got != ref {
			t.Errorf("RefFromTag(OutboundTag(%q)) = %q, %v", ref, got, ok)
		}
	}
	for _, tag := range []string{"", "node-0", "node-x", "node-", "node-01", "node-1a", "in-proxy", "dns-out", "Direct", "node-99999999999999999999"} {
		if got, ok := RefFromTag(tag); ok {
			t.Errorf("RefFromTag(%q) = %q, want reject", tag, got)
		}
	}
}
