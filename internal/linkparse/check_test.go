package linkparse

import (
	"strings"
	"testing"
)

func TestCheckOutbound(t *testing.T) {
	cases := []struct {
		name, raw, wantErr string
	}{
		{"socks ok", `{"type":"socks","server":"1.2.3.4","server_port":1080,"username":"u","password":"p"}`, ""},
		{"tag allowed", `{"type":"socks","tag":"x","server":"1.2.3.4","server_port":1080}`, ""},
		{"dial field ok", `{"type":"shadowsocks","server":"s","server_port":1,"method":"none","connect_timeout":"5s"}`, ""},
		{"ws path ok", `{"type":"vmess","server":"s","server_port":443,"uuid":"u","transport":{"type":"ws","path":"/ws"}}`, ""},
		{"tor rejected", `{"type":"tor","executable_path":"/bin/sh"}`, "不支持的 outbound 类型"},
		{"direct rejected", `{"type":"direct"}`, "不支持的 outbound 类型"},
		{"selector rejected", `{"type":"selector","outbounds":["a"]}`, "不支持的 outbound 类型"},
		{"unknown type", `{"type":"exec"}`, "不支持的 outbound 类型"},
		{"wireguard", `{"type":"wireguard"}`, "endpoint"},
		{"unknown field", `{"type":"socks","server":"s","server_port":1,"evil":1}`, "不允许字段: evil"},
		{"detour", `{"type":"socks","server":"s","server_port":1,"detour":"x"}`, "不允许字段: detour"},
		{"domain_resolver", `{"type":"socks","server":"s","server_port":1,"domain_resolver":"x"}`, "不允许字段: domain_resolver"},
		{"netns", `{"type":"socks","server":"s","server_port":1,"netns":"/run/netns/x"}`, "不允许字段: netns"},
		{"ssh key path", `{"type":"ssh","server":"s","server_port":22,"private_key_path":"/etc/shadow"}`, "不允许字段: private_key_path"},
		{"nested tls path", `{"type":"trojan","server":"s","server_port":443,"password":"p","tls":{"enabled":true,"certificate_path":"/etc/x"}}`, "tls.certificate_path"},
		{"deep ech path", `{"type":"vless","server":"s","server_port":443,"uuid":"u","tls":{"enabled":true,"ech":{"enabled":true,"config_path":"/x"}}}`, "tls.ech.config_path"},
		{"not object", `[1]`, "不是 JSON 对象"},
		{"no type", `{"server":"s"}`, "缺少"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckOutbound([]byte(c.raw))
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, c.wantErr)
			}
		})
	}
}

func TestSingBoxImportRejectsPathFields(t *testing.T) {
	runCases(t, []tc{
		{name: "tls cert path", noLink: true, input: `[{"type":"trojan","tag":"t","server":"t.example.com","server_port":443,"password":"p","tls":{"enabled":true,"certificate_path":"/etc/passwd"}}]`, errs: []int{1}},
		{name: "tor", noLink: true, input: `[{"type":"tor","tag":"t","executable_path":"/bin/sh"}]`, errs: []int{1}},
	})
}

func TestClashWSHostSNIFallback(t *testing.T) {
	yaml := `proxies:
  - {name: vm, type: vmess, server: 1.2.3.4, port: 443, uuid: ` + testUUID + `, alterId: 0, cipher: auto, tls: true, network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}
  - {name: vl, type: vless, server: 1.2.3.4, port: 443, uuid: ` + testUUID + `, tls: true, network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}
  - {name: vm-sn, type: vmess, server: 1.2.3.4, port: 443, uuid: ` + testUUID + `, alterId: 0, cipher: auto, tls: true, servername: sni.example.com, network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}
  - {name: vm-notls, type: vmess, server: 1.2.3.4, port: 80, uuid: ` + testUUID + `, alterId: 0, cipher: auto, network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}
  - {name: tj, type: trojan, server: 1.2.3.4, port: 443, password: pw, network: ws, ws-opts: {path: /ws, headers: {Host: cdn.example.com}}}
`
	runCases(t, []tc{{name: "clash ws sni", input: yaml, noLink: true, want: []want{
		{"vm", "vmess", "1.2.3.4", 443, "ws", "tls", map[string]any{"tls.server_name": "cdn.example.com", "transport.headers.Host": "cdn.example.com"}},
		{"vl", "vless", "1.2.3.4", 443, "ws", "tls", map[string]any{"tls.server_name": "cdn.example.com"}},
		{"vm-sn", "vmess", "1.2.3.4", 443, "ws", "tls", map[string]any{"tls.server_name": "sni.example.com"}},
		{"vm-notls", "vmess", "1.2.3.4", 80, "ws", "", map[string]any{"tls": nil}},
		{"tj", "trojan", "1.2.3.4", 443, "ws", "tls", map[string]any{"tls.server_name": nil}},
	}}})
}
