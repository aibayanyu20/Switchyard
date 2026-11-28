package linkparse

import (
	"encoding/base64"
	"strings"
	"testing"
)

func stdPBK() string {
	b, _ := base64.RawURLEncoding.DecodeString(testPBK)
	return base64.StdEncoding.EncodeToString(b)
}

func TestClashRawScalars(t *testing.T) {
	y := func(body string) string { return "proxies:\n" + body }
	runCases(t, []tc{
		{name: "octal-like password", noLink: true, input: y("  - {name: a, type: ss, server: s.example.com, port: 8388, cipher: aes-128-gcm, password: 0123456}\n"),
			want: []want{{"a", "shadowsocks", "s.example.com", 8388, "", "", map[string]any{"password": "0123456"}}}},
		{name: "hex password", noLink: true, input: y("  - {name: a, type: trojan, server: t.example.com, port: 443, password: 0x1F}\n"),
			want: []want{{"a", "trojan", "t.example.com", 443, "", "tls", map[string]any{"password": "0x1F"}}}},
		{name: "exponent password", noLink: true, input: y("  - {name: a, type: trojan, server: t.example.com, port: 443, password: 1e10}\n"),
			want: []want{{"a", "trojan", "t.example.com", 443, "", "tls", map[string]any{"password": "1e10"}}}},
		{name: "huge number password", noLink: true, input: y("  - {name: a, type: anytls, server: t.example.com, port: 443, password: 12345678901234567890123}\n"),
			want: []want{{"a", "anytls", "t.example.com", 443, "", "tls", map[string]any{"password": "12345678901234567890123"}}}},
		{name: "bool-like password", noLink: true, input: y("  - {name: a, type: trojan, server: t.example.com, port: 443, password: yes}\n"),
			want: []want{{"a", "trojan", "t.example.com", 443, "", "tls", map[string]any{"password": "yes"}}}},
		{name: "reality short-id leading zero", noLink: true,
			input: y("  - name: r\n    type: vless\n    server: r.example.com\n    port: 443\n    uuid: " + testUUID + "\n    tls: true\n    reality-opts:\n      public-key: " + testPBK + "\n      short-id: 0123\n"),
			want:  []want{{"r", "vless", "r.example.com", 443, "", "reality", map[string]any{"tls.reality.short_id": "0123"}}}},
		{name: "anchors and merge keys", noLink: true,
			input: "base: &b {type: trojan, port: 443, password: 007}\nproxies:\n  - {<<: *b, name: m, server: m.example.com}\n",
			want:  []want{{"m", "trojan", "m.example.com", 443, "", "tls", map[string]any{"password": "007"}}}},
		{name: "udp false -> tcp only", noLink: true, input: y("  - {name: a, type: ss, server: s.example.com, port: 8388, cipher: aes-128-gcm, password: p, udp: false}\n"),
			want: []want{{"a", "shadowsocks", "s.example.com", 8388, "", "", map[string]any{"network": "tcp"}}}},
		{name: "udp true untouched", noLink: true, input: y("  - {name: a, type: ss, server: s.example.com, port: 8388, cipher: aes-128-gcm, password: p, udp: true}\n"),
			want: []want{{"a", "shadowsocks", "s.example.com", 8388, "", "", map[string]any{"network": nil}}}},
		{name: "udp false http ignored", noLink: true, input: y("  - {name: a, type: http, server: h.example.com, port: 80, udp: false}\n"),
			want: []want{{"a", "http", "h.example.com", 80, "", "", map[string]any{"network": nil}}}},
	})
}

func TestSingBoxPassthroughValidation(t *testing.T) {
	ss := `{"type":"shadowsocks","tag":"ss","server":"1.1.1.1","server_port":8388,"method":"aes-128-gcm","password":"pw"`
	runCases(t, []tc{
		{name: "detour rejected", noLink: true, input: "[\n" + ss + `,"detour":"stls"}` + "\n]", errs: []int{2}},
		{name: "shadowtls rejected", noLink: true, input: `[{"type":"shadowtls","tag":"stls","server":"x.com","server_port":443,"version":3,"password":"p","tls":{"enabled":true}}]`, errs: []int{1}},
		{name: "legacy wireguard rejected", noLink: true, input: `[{"type":"wireguard","tag":"wg","server":"x.com","server_port":51820,"local_address":["10.0.0.2/32"],"private_key":"k"}]`, errs: []int{1}},
		{name: "unknown field rejected", noLink: true, input: `[{"type":"vless","tag":"v","server":"x.com","server_port":443,"uuid":"` + testUUID + `","bogus_field":1}]`, errs: []int{1}},
		{name: "unknown type rejected", noLink: true, input: `[{"type":"mystery","tag":"v","server":"x.com","server_port":443}]`, errs: []int{1}},
		{name: "bad flow rejected", noLink: true, input: `[{"type":"vless","tag":"v","server":"x.com","server_port":443,"uuid":"` + testUUID + `","flow":"xtls-rprx-direct","tls":{"enabled":true}}]`, errs: []int{1}},
		{name: "udp443 flow normalised, dial fields dropped", noLink: true,
			input: `[{"type":"vless","tag":"v","server":"x.com","server_port":443,"uuid":"` + testUUID + `","flow":"xtls-rprx-vision-udp443","tls":{"enabled":true},"domain_resolver":"local","routing_mark":1,"detour":""}]`,
			want:  []want{{"v", "vless", "x.com", 443, "", "tls", map[string]any{"flow": "xtls-rprx-vision", "domain_resolver": nil, "routing_mark": nil, "detour": nil}}}},
		{name: "plain ss ok", noLink: true, input: "[" + ss + "}]",
			want: []want{{"ss", "shadowsocks", "1.1.1.1", 8388, "", "", nil}}},
	})
}

func TestSpecFieldValidation(t *testing.T) {
	base := "vless://" + testUUID + "@example.com:443?"
	runCases(t, []tc{
		{name: "reality fp=none gets chrome", input: base + "security=reality&pbk=" + testPBK + "&sid=ab&fp=none",
			want: []want{{"vless-example.com:443", "vless", "example.com", 443, "", "reality", map[string]any{"tls.utls.fingerprint": "chrome"}}}},
		{name: "reality std base64 pbk normalised", input: base + "security=reality&pbk=" + strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(stdPBK()),
			want: []want{{"vless-example.com:443", "vless", "example.com", 443, "", "reality", map[string]any{"tls.reality.public_key": testPBK}}}},
		{name: "reality bad pbk", input: base + "security=reality&pbk=notbase64!!", errs: []int{1}},
		{name: "reality short pbk", input: base + "security=reality&pbk=" + b64url("short"), errs: []int{1}},
		{name: "reality non-hex sid", input: base + "security=reality&pbk=" + testPBK + "&sid=zz", errs: []int{1}},
		{name: "reality odd sid", input: base + "security=reality&pbk=" + testPBK + "&sid=abc", errs: []int{1}},
		{name: "reality long sid", input: base + "security=reality&pbk=" + testPBK + "&sid=0123456789abcdef01", errs: []int{1}},
		{name: "flow udp443 mapped", input: base + "security=tls&flow=xtls-rprx-vision-udp443",
			want: []want{{"vless-example.com:443", "vless", "example.com", 443, "", "tls", map[string]any{"flow": "xtls-rprx-vision"}}}},
		{name: "xtls direct flow rejected", input: base + "security=xtls&flow=xtls-rprx-direct", errs: []int{1}},
		{name: "splice flow rejected", input: base + "security=tls&flow=xtls-rprx-splice", errs: []int{1}},
		{name: "tuic bad uuid", input: "tuic://xyz:pw@t.example.com:443", errs: []int{1}},
		{name: "ss2022 bad key", input: "ss://" + b64url("2022-blake3-aes-256-gcm:short") + "@s.example.com:8388", errs: []int{1}},
		{name: "ss2022 wrong length", input: "ss://" + b64url("2022-blake3-aes-256-gcm:"+ss128Key) + "@s.example.com:8388", errs: []int{1}},
		{name: "ss2022 multi psk ok", input: "ss://" + b64url("2022-blake3-aes-128-gcm:"+ss128Key+":"+ss128Key) + "@s.example.com:8388#m",
			want: []want{{"m", "shadowsocks", "s.example.com", 8388, "", "", map[string]any{"password": ss128Key + ":" + ss128Key}}}},
		{name: "ss plain -> none", input: "ss://" + b64url("plain:pw") + "@s.example.com:8388#p",
			want: []want{{"p", "shadowsocks", "s.example.com", 8388, "", "", map[string]any{"method": "none"}}}},
		{name: "hy2 salamander without password", input: "hysteria2://pw@h.example.com:443?obfs=salamander", errs: []int{1}},
	})
}
