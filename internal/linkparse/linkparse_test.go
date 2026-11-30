package linkparse

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"switchyard/internal/model"
)

const (
	testUUID = "b513dd98-6f53-4115-b515-595342263515"
	testPBK  = "rp47G7Xc-SR_PqoSL6aUik3l6ss4nEwDiPrSNvHhIzU"
	ss128Key = "THrG/dIqrzMWT0Sln38nkw=="
	ss256Key = "cxuC1dBenhXS2PPMaO9618lQimrSSGq6pv82kB9bPn8="
)

func b64(s string) string    { return base64.StdEncoding.EncodeToString([]byte(s)) }
func b64url(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func vmessLink(m map[string]any) string {
	b, _ := json.Marshal(m)
	return "vmess://" + b64(string(b))
}

// want describes one expected node. Paths are dotted keys into the outbound JSON.
type want struct {
	name, protocol, server string
	port                   int
	transport, security    string
	fields                 map[string]any
}

type tc struct {
	name   string
	input  string
	want   []want
	errs   []int // expected LineError line numbers
	noLink bool  // ShareLink is expected to be empty
}

func lookup(o map[string]any, path string) (any, bool) {
	var cur any = o
	for _, p := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func runCases(t *testing.T, cases []tc) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			nodes, errs := Parse(c.input)
			var lines []int
			for _, e := range errs {
				lines = append(lines, e.Line)
			}
			if fmt.Sprint(lines) != fmt.Sprint(c.errs) {
				t.Fatalf("error lines = %v, want %v (errs: %+v)", lines, c.errs, errs)
			}
			if len(nodes) != len(c.want) {
				t.Fatalf("got %d nodes, want %d", len(nodes), len(c.want))
			}
			for i, w := range c.want {
				n := nodes[i]
				if n.Name != w.name || n.Protocol != w.protocol || n.Server != w.server || n.Port != w.port ||
					n.Transport != w.transport || n.Security != w.security || !n.Enabled {
					t.Errorf("node %d = {%q %s %s %d %q %q %v}, want {%q %s %s %d %q %q}", i,
						n.Name, n.Protocol, n.Server, n.Port, n.Transport, n.Security, n.Enabled,
						w.name, w.protocol, w.server, w.port, w.transport, w.security)
				}
				if c.noLink == (n.ShareLink != "") {
					t.Errorf("node %d ShareLink = %q", i, n.ShareLink)
				}
				var o map[string]any
				if err := json.Unmarshal(n.Outbound, &o); err != nil {
					t.Fatalf("outbound json: %v", err)
				}
				if _, ok := o["tag"]; ok {
					t.Errorf("node %d outbound has tag", i)
				}
				for p, v := range w.fields {
					got, ok := lookup(o, p)
					if v == nil {
						if ok {
							t.Errorf("node %d %s = %v, want absent", i, p, got)
						}
						continue
					}
					if !ok || fmt.Sprint(got) != fmt.Sprint(v) {
						t.Errorf("node %d %s = %v, want %v\n%s", i, p, got, v, n.Outbound)
					}
				}
				if err := CheckOutbound(n.Outbound); err != nil {
					t.Errorf("node %d fails CheckOutbound: %v\n%s", i, err, n.Outbound)
				}
				singBoxCheck(t, n)
			}
		})
	}
}

func singBoxCheck(t *testing.T, n model.Node) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		if _, e := os.Stat("/opt/homebrew/bin/sing-box"); e == nil {
			bin = "/opt/homebrew/bin/sing-box"
		} else {
			return
		}
	}
	var o map[string]any
	_ = json.Unmarshal(n.Outbound, &o)
	o["tag"] = "node"
	cfg, _ := json.Marshal(map[string]any{"log": map[string]any{"level": "error"}, "outbounds": []any{o}})
	f := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(f, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "check", "-c", f).CombinedOutput()
	if err != nil {
		t.Errorf("sing-box check failed for %s: %v\n%s\n%s", n.Name, err, out, cfg)
	}
}

func TestVLESS(t *testing.T) {
	runCases(t, []tc{
		{name: "reality vision", input: "vless://" + testUUID + "@la1.example.net:443?encryption=none&flow=xtls-rprx-vision&security=reality&sni=www.apple.com&fp=chrome&pbk=" + testPBK + "&sid=6ba85179e30d4fc2&type=tcp&headerType=none#%E7%BE%8E%E5%9B%BD%20LA",
			want: []want{{"美国 LA", "vless", "la1.example.net", 443, "", "reality", map[string]any{
				"uuid": testUUID, "flow": "xtls-rprx-vision", "tls.server_name": "www.apple.com",
				"tls.utls.fingerprint": "chrome", "tls.reality.public_key": testPBK, "tls.reality.short_id": "6ba85179e30d4fc2"}}}},
		{name: "ws tls early data", input: "vless://" + testUUID + "@cdn.example.com:443?encryption=none&security=tls&sni=v.example.com&alpn=h2%2Chttp%2F1.1&fp=firefox&type=ws&host=v.example.com&path=%2Fws%3Fed%3D2048#ws-node",
			want: []want{{"ws-node", "vless", "cdn.example.com", 443, "ws", "tls", map[string]any{
				"transport.path": "/ws", "transport.headers.Host": "v.example.com", "transport.max_early_data": 2048,
				"transport.early_data_header_name": "Sec-WebSocket-Protocol", "tls.alpn": "[h2 http/1.1]", "tls.utls.fingerprint": "firefox"}}}},
		{name: "grpc reality ipv6", input: "vless://" + testUUID + "@[2001:db8::1]:8443?security=reality&pbk=" + testPBK + "&sid=ab&type=grpc&serviceName=grpcsvc&sni=www.microsoft.com",
			want: []want{{"vless-2001:db8::1:8443", "vless", "2001:db8::1", 8443, "grpc", "reality", map[string]any{
				"transport.service_name": "grpcsvc", "tls.utls.fingerprint": "chrome"}}}},
		{name: "httpupgrade insecure", input: "vless://" + testUUID + "@1.2.3.4:80?type=httpupgrade&host=hu.example.com&path=%2Fup&security=tls&allowInsecure=1#hu",
			want: []want{{"hu", "vless", "1.2.3.4", 80, "httpupgrade", "tls", map[string]any{
				"transport.host": "hu.example.com", "transport.path": "/up", "tls.insecure": true, "tls.server_name": nil}}}},
		{name: "h2 plain", input: "vless://" + testUUID + "@h2.example.com:443?type=h2&host=a.example.com,b.example.com&path=/h2&security=tls#h2",
			want: []want{{"h2", "vless", "h2.example.com", 443, "http", "tls", map[string]any{"transport.host": "[a.example.com b.example.com]"}}}},
		{name: "unsupported transport", input: "vless://" + testUUID + "@x.example.com:443?type=kcp", errs: []int{1}},
		{name: "reality without pbk", input: "vless://" + testUUID + "@x.example.com:443?security=reality", errs: []int{1}},
	})
}

func TestVMess(t *testing.T) {
	runCases(t, []tc{
		{name: "ws tls", input: vmessLink(map[string]any{"v": "2", "ps": "HK 01", "add": "hk.example.com", "port": "443", "id": testUUID, "aid": "0", "scy": "auto", "net": "ws", "type": "none", "host": "cdn.example.com", "path": "/vm", "tls": "tls", "sni": "cdn.example.com", "alpn": "http/1.1", "fp": "chrome"}),
			want: []want{{"HK 01", "vmess", "hk.example.com", 443, "ws", "tls", map[string]any{
				"security": "auto", "alter_id": nil, "transport.path": "/vm", "transport.headers.Host": "cdn.example.com", "tls.server_name": "cdn.example.com"}}}},
		{name: "tcp numeric port aid", input: vmessLink(map[string]any{"v": 2, "ps": "legacy", "add": "10.0.0.8", "port": 10086, "id": testUUID, "aid": 64, "net": "tcp", "type": "none", "tls": ""}),
			want: []want{{"legacy", "vmess", "10.0.0.8", 10086, "", "", map[string]any{"alter_id": 64, "security": "auto", "tls": nil}}}},
		{name: "grpc aes", input: vmessLink(map[string]any{"v": "2", "ps": "grpc", "add": "g.example.com", "port": "8443", "id": testUUID, "aid": "0", "scy": "aes-128-gcm", "net": "grpc", "path": "svc", "tls": "tls"}),
			want: []want{{"grpc", "vmess", "g.example.com", 8443, "grpc", "tls", map[string]any{"transport.service_name": "svc", "security": "aes-128-gcm"}}}},
		{name: "tcp http header", input: vmessLink(map[string]any{"v": "2", "ps": "obfs", "add": "o.example.com", "port": "80", "id": testUUID, "aid": "0", "net": "tcp", "type": "http", "host": "www.baidu.com", "path": "/"}),
			want: []want{{"obfs", "vmess", "o.example.com", 80, "http", "", map[string]any{"transport.host": "[www.baidu.com]"}}}},
		{name: "h2 url base64", input: "vmess://" + b64url(`{"v":"2","ps":"h2","add":"h.example.com","port":"443","id":"`+testUUID+`","net":"h2","host":"h.example.com","path":"/p","tls":"tls"}`),
			want: []want{{"h2", "vmess", "h.example.com", 443, "http", "tls", nil}}},
		{name: "bad base64", input: "vmess://!!!notbase64", errs: []int{1}},
		// Shadowrocket / Kitsunebi: base64("cipher:uuid@host:port") + query
		{name: "shadowrocket tcp", input: "vmess://" + b64url("auto:"+testUUID+"@nat-us.example.top:21952") + "?path=/&remarks=%E8%BF%9E%E9%80%9A%E6%B5%8B%E8%AF%95&udp=1&alterId=0",
			want: []want{{"连通测试", "vmess", "nat-us.example.top", 21952, "", "", map[string]any{"uuid": testUUID, "security": "auto", "alter_id": nil, "transport": nil, "tls": nil}}}},
		{name: "shadowrocket ws tls", input: "vmess://" + b64("aes-128-gcm:"+testUUID+"@vm.example.com:443") + "?remarks=WS&obfs=websocket&obfsParam=cdn.example.com&path=/ws&tls=1&peer=sni.example.com&alterId=0&allowInsecure=1",
			want: []want{{"WS", "vmess", "vm.example.com", 443, "ws", "tls", map[string]any{"security": "aes-128-gcm", "transport.path": "/ws", "transport.headers.Host": "cdn.example.com", "tls.server_name": "sni.example.com", "tls.insecure": true}}}},
		{name: "shadowrocket obfsParam json", input: "vmess://" + b64("auto:"+testUUID+"@vm.example.com:80") + "?obfs=websocket&obfsParam=%7B%22Host%22%3A%22h.example.com%22%7D&path=/x#frag-name",
			want: []want{{"frag-name", "vmess", "vm.example.com", 80, "ws", "", map[string]any{"transport.headers.Host": "h.example.com"}}}},
		{name: "kitsunebi grpc no cipher", input: "vmess://" + b64(testUUID+"@[2001:db8::1]:8443") + "?network=grpc&path=svc&tls=1&remark=g",
			want: []want{{"g", "vmess", "2001:db8::1", 8443, "grpc", "tls", map[string]any{"transport.service_name": "svc"}}}},
		{name: "v2rayN json with trailing query", input: vmessLink(map[string]any{"v": "2", "add": "j.example.com", "port": "443", "id": testUUID, "aid": "0", "net": "tcp"}) + "?remarks=JQ",
			want: []want{{"JQ", "vmess", "j.example.com", 443, "", "", nil}}},
		{name: "shadowrocket bad port", input: "vmess://" + b64("auto:"+testUUID+"@h.example.com:0") + "?remarks=x", errs: []int{1}},
		{name: "decoded neither json nor uri", input: "vmess://" + b64("hello world"), errs: []int{1}},
		{name: "kitsunebi wsPath wsHost", input: "vmess://" + b64("auto:"+testUUID+"@h.example.com:443") + "?network=ws&wspath=/w&wsHost=w.example.com&tls=1&aid=0&remark=k",
			want: []want{{"k", "vmess", "h.example.com", 443, "ws", "tls", map[string]any{"transport.path": "/w", "transport.headers.Host": "w.example.com", "tls.server_name": "w.example.com"}}}},
		// vmess://BASE64/?… for every unpadded length (len%4 = 2, 3, 0)
		{name: "slash before query len2", input: "vmess://" + b64url("auto:"+testUUID+"@h.example:443") + "/?remarks=a",
			want: []want{{"a", "vmess", "h.example", 443, "", "", nil}}},
		{name: "slash before query len3", input: "vmess://" + b64url("auto:"+testUUID+"@h.example:4430") + "/?remarks=b",
			want: []want{{"b", "vmess", "h.example", 4430, "", "", nil}}},
		{name: "slash before query len0", input: "vmess://" + b64url("auto:"+testUUID+"@h.example:44300") + "/?remarks=c",
			want: []want{{"c", "vmess", "h.example", 44300, "", "", nil}}},
		{name: "json slash before query", input: "vmess://" + b64url(`{"v":"2","ps":"js","add":"j.example.com","port":"443","id":"`+testUUID+`","net":"tcp"}`) + "/?remarks=x",
			want: []want{{"js", "vmess", "j.example.com", 443, "", "", nil}}},
	})
}

func TestShadowsocks(t *testing.T) {
	runCases(t, []tc{
		{name: "sip002 base64 userinfo", input: "ss://" + b64url("chacha20-ietf-poly1305:p@ss:word") + "@ss.example.com:8388#JP%20SS",
			want: []want{{"JP SS", "shadowsocks", "ss.example.com", 8388, "", "", map[string]any{"method": "chacha20-ietf-poly1305", "password": "p@ss:word"}}}},
		{name: "sip002 2022 plain", input: "ss://2022-blake3-aes-128-gcm:" + strings.ReplaceAll(strings.ReplaceAll(ss128Key, "/", "%2F"), "=", "%3D") + "@[2001:db8::2]:443#ss2022",
			want: []want{{"ss2022", "shadowsocks", "2001:db8::2", 443, "", "", map[string]any{"method": "2022-blake3-aes-128-gcm", "password": ss128Key}}}},
		{name: "sip002 2022 256 base64", input: "ss://" + b64("2022-blake3-aes-256-gcm:"+ss256Key) + "@5.6.7.8:9000",
			want: []want{{"shadowsocks-5.6.7.8:9000", "shadowsocks", "5.6.7.8", 9000, "", "", map[string]any{"password": ss256Key}}}},
		{name: "legacy", input: "ss://" + b64("aes-256-gcm:secret@legacy.example.com:8443") + "#legacy%20node",
			want: []want{{"legacy node", "shadowsocks", "legacy.example.com", 8443, "", "", map[string]any{"method": "aes-256-gcm", "password": "secret"}}}},
		{name: "obfs plugin", input: "ss://" + b64url("aes-128-gcm:pw") + "@obfs.example.com:8080/?plugin=obfs-local%3Bobfs%3Dhttp%3Bobfs-host%3Dwww.bing.com#obfs",
			want: []want{{"obfs", "shadowsocks", "obfs.example.com", 8080, "", "", map[string]any{"plugin": "obfs-local", "plugin_opts": "obfs=http;obfs-host=www.bing.com"}}}},
		{name: "v2ray plugin", input: "ss://" + b64url("aes-256-gcm:pw") + "@v2p.example.com:443?plugin=v2ray-plugin%3Bmode%3Dwebsocket%3Btls%3Bhost%3Dv2p.example.com%3Bpath%3D%2Fws#v2p",
			want: []want{{"v2p", "shadowsocks", "v2p.example.com", 443, "", "", map[string]any{"plugin": "v2ray-plugin", "plugin_opts": "mode=websocket;tls;host=v2p.example.com;path=/ws"}}}},
		{name: "bad cipher", input: "ss://" + b64url("foo-cipher:pw") + "@a.example.com:1", errs: []int{1}},
	})
}

func TestTrojan(t *testing.T) {
	runCases(t, []tc{
		{name: "basic", input: "trojan://p%40ssw0rd@tj.example.com:443?sni=tj.example.com&allowInsecure=0#Trojan%20SG",
			want: []want{{"Trojan SG", "trojan", "tj.example.com", 443, "", "tls", map[string]any{"password": "p@ssw0rd", "tls.server_name": "tj.example.com", "tls.insecure": nil}}}},
		{name: "ws peer", input: "trojan://pw@1.1.1.1:8443?peer=cdn.example.com&type=ws&host=cdn.example.com&path=%2Ftrojan&allowInsecure=1&fp=safari#ws",
			want: []want{{"ws", "trojan", "1.1.1.1", 8443, "ws", "tls", map[string]any{"tls.server_name": "cdn.example.com", "tls.insecure": true, "tls.utls.fingerprint": "safari", "transport.path": "/trojan"}}}},
		{name: "grpc alpn", input: "trojan://pw@g.example.com:443?security=tls&type=grpc&serviceName=tj&alpn=h2&sni=g.example.com",
			want: []want{{"trojan-g.example.com:443", "trojan", "g.example.com", 443, "grpc", "tls", map[string]any{"transport.service_name": "tj", "tls.alpn": "[h2]"}}}},
		{name: "missing password", input: "trojan://g.example.com:443", errs: []int{1}},
	})
}

func TestHysteria2(t *testing.T) {
	runCases(t, []tc{
		{name: "hysteria2 obfs", input: "hysteria2://letmein@hy.example.com:443/?sni=hy.example.com&obfs=salamander&obfs-password=gawrgura&insecure=1#Hy2",
			want: []want{{"Hy2", "hysteria2", "hy.example.com", 443, "", "tls", map[string]any{"password": "letmein", "obfs.type": "salamander", "obfs.password": "gawrgura", "tls.insecure": true}}}},
		{name: "hy2 multiport", input: "hy2://a:b@5.5.5.5:20000-30000?sni=real.example.com&mport=20000-30000#ports",
			want: []want{{"ports", "hysteria2", "5.5.5.5", 20000, "", "tls", map[string]any{"password": "a:b", "tls.server_name": "real.example.com"}}}},
		{name: "hy2 ipv6 default port", input: "hy2://pw@[2001:db8::3]?insecure=1",
			want: []want{{"hysteria2-2001:db8::3:443", "hysteria2", "2001:db8::3", 443, "", "tls", nil}}},
		{name: "bad obfs", input: "hy2://pw@h.example.com:443?obfs=xor", errs: []int{1}},
	})
}

func TestTUIC(t *testing.T) {
	runCases(t, []tc{
		{name: "bbr", input: "tuic://" + testUUID + ":pass@tuic.example.com:443?congestion_control=bbr&alpn=h3&sni=tuic.example.com&udp_relay_mode=native&allow_insecure=0#TUIC",
			want: []want{{"TUIC", "tuic", "tuic.example.com", 443, "", "tls", map[string]any{"uuid": testUUID, "password": "pass", "congestion_control": "bbr", "udp_relay_mode": "native", "tls.alpn": "[h3]"}}}},
		{name: "cubic quic insecure", input: "tuic://" + testUUID + ":p%3Aw@9.9.9.9:8443?congestion_control=cubic&udp_relay_mode=quic&insecure=1&alpn=h3,spdy/3.1",
			want: []want{{"tuic-9.9.9.9:8443", "tuic", "9.9.9.9", 8443, "", "tls", map[string]any{"password": "p:w", "tls.insecure": true}}}},
		{name: "new_reno ipv6", input: "tuic://" + testUUID + ":pw@[2001:db8::4]:443?congestion_control=new_reno&sni=t.example.com#v6",
			want: []want{{"v6", "tuic", "2001:db8::4", 443, "", "tls", map[string]any{"congestion_control": "new_reno"}}}},
		{name: "bad cc", input: "tuic://" + testUUID + ":pw@t.example.com:443?congestion_control=reno2", errs: []int{1}},
	})
}

func TestSocksHTTPAnyTLS(t *testing.T) {
	runCases(t, []tc{
		{name: "socks plain", input: "socks://user:pass@10.1.1.1:1080#office", want: []want{{"office", "socks", "10.1.1.1", 1080, "", "", map[string]any{"username": "user", "password": "pass", "version": "5"}}}},
		{name: "socks5 base64", input: "socks5://" + b64("alice:s3cret") + "@proxy.example.com:7890", want: []want{{"socks-proxy.example.com:7890", "socks", "proxy.example.com", 7890, "", "", map[string]any{"username": "alice", "password": "s3cret"}}}},
		{name: "socks noauth default port", input: "socks5://[::1]", want: []want{{"socks-::1:1080", "socks", "::1", 1080, "", "", map[string]any{"username": nil}}}},
		{name: "http", input: "http://bob:pw@192.168.1.10:3128#squid", want: []want{{"squid", "http", "192.168.1.10", 3128, "", "", map[string]any{"username": "bob", "tls": nil}}}},
		{name: "https", input: "https://u:p@secure.example.com#tls-proxy", want: []want{{"tls-proxy", "http", "secure.example.com", 443, "", "tls", map[string]any{"tls.server_name": "secure.example.com"}}}},
		{name: "http noauth", input: "http://8.8.4.4:8080", want: []want{{"http-8.8.4.4:8080", "http", "8.8.4.4", 8080, "", "", nil}}},
		{name: "anytls", input: "anytls://pw@any.example.com:443?sni=any.example.com#AnyTLS", want: []want{{"AnyTLS", "anytls", "any.example.com", 443, "", "tls", map[string]any{"password": "pw", "tls.server_name": "any.example.com"}}}},
		{name: "anytls insecure ip", input: "anytls://p%2Fw@3.3.3.3:8443/?insecure=1", want: []want{{"anytls-3.3.3.3:8443", "anytls", "3.3.3.3", 8443, "", "tls", map[string]any{"password": "p/w", "tls.insecure": true}}}},
		{name: "anytls ipv6 fp", input: "anytls://pw@[2001:db8::5]:443?sni=a.example.com&fp=chrome#v6", want: []want{{"v6", "anytls", "2001:db8::5", 443, "", "tls", map[string]any{"tls.utls.fingerprint": "chrome"}}}},
		{name: "bad port", input: "socks5://h.example.com:99999", errs: []int{1}},
	})
}

func TestMixedLines(t *testing.T) {
	input := strings.Join([]string{
		"# my nodes",
		"",
		"trojan://pw@a.example.com:443#a",
		"wireguard://whatever@b.example.com:51820",
		"garbage line",
		"  socks5://c.example.com:1080#c  ",
		b64("http://d.example.com:8080#d"),
	}, "\n")
	runCases(t, []tc{{name: "mixed", input: input, errs: []int{4, 5}, want: []want{
		{"a", "trojan", "a.example.com", 443, "", "tls", nil},
		{"c", "socks", "c.example.com", 1080, "", "", nil},
		{"d", "http", "d.example.com", 8080, "", "", nil},
	}}})
}

func TestBase64Blob(t *testing.T) {
	links := strings.Join([]string{
		"vless://" + testUUID + "@la1.example.net:443?security=reality&pbk=" + testPBK + "&sid=01&flow=xtls-rprx-vision&sni=www.apple.com#r",
		"ss://" + b64url("aes-128-gcm:pw") + "@s.example.com:8388#s",
		"hy2://pw@h.example.com:443#h",
		"bogus://x",
	}, "\n")
	std := base64.StdEncoding.EncodeToString([]byte(links))
	var wrapped strings.Builder
	for i := 0; i < len(std); i += 76 {
		wrapped.WriteString(std[i:min(i+76, len(std))] + "\r\n")
	}
	ws := []want{
		{"r", "vless", "la1.example.net", 443, "", "reality", nil},
		{"s", "shadowsocks", "s.example.com", 8388, "", "", nil},
		{"h", "hysteria2", "h.example.com", 443, "", "tls", nil},
	}
	runCases(t, []tc{
		{name: "std padded", input: std, want: ws, errs: []int{4}},
		{name: "url unpadded", input: base64.RawURLEncoding.EncodeToString([]byte(links)), want: ws, errs: []int{4}},
		{name: "wrapped", input: wrapped.String(), want: ws, errs: []int{4}},
	})
}

const clashYAML = `mixed-port: 7890
mode: rule
proxies:
  - name: "SS obfs"
    type: ss
    server: ss.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "pw"
    udp: true
    plugin: obfs
    plugin-opts:
      mode: tls
      host: bing.com
  - {name: vmess-ws, type: vmess, server: vm.example.com, port: 443, uuid: ` + testUUID + `, alterId: 0, cipher: auto, tls: true, servername: cdn.example.com, network: ws, ws-opts: {path: /vm, headers: {Host: cdn.example.com}}}
  - name: vless-reality
    type: vless
    server: 1.2.3.4
    port: 443
    uuid: ` + testUUID + `
    network: tcp
    tls: true
    udp: true
    flow: xtls-rprx-vision
    servername: www.apple.com
    reality-opts:
      public-key: ` + testPBK + `
      short-id: 6ba85179
    client-fingerprint: chrome
  - name: trojan-grpc
    type: trojan
    server: tj.example.com
    port: 443
    password: pw
    sni: tj.example.com
    skip-cert-verify: true
    network: grpc
    grpc-opts:
      grpc-service-name: tjgrpc
  - name: hy2
    type: hysteria2
    server: hy.example.com
    port: 443
    password: pw
    obfs: salamander
    obfs-password: ob
    sni: hy.example.com
  - name: tuic
    type: tuic
    server: tuic.example.com
    port: 443
    uuid: ` + testUUID + `
    password: pw
    alpn: [h3]
    congestion-controller: bbr
    udp-relay-mode: native
  - name: socks
    type: socks5
    server: 10.0.0.1
    port: 1080
    username: u
    password: p
  - name: http-tls
    type: http
    server: h.example.com
    port: 443
    tls: true
    username: u
    password: p
  - name: anytls
    type: anytls
    server: a.example.com
    port: 443
    password: pw
    client-fingerprint: chrome
  - name: vmess-h2
    type: vmess
    server: h2.example.com
    port: 443
    uuid: ` + testUUID + `
    alterId: 0
    cipher: auto
    tls: true
    network: h2
    h2-opts:
      host: [h2.example.com]
      path: /h2
  - name: ss-v2ray
    type: ss
    server: v2.example.com
    port: 443
    cipher: chacha20-ietf-poly1305
    password: pw
    plugin: v2ray-plugin
    plugin-opts:
      mode: websocket
      tls: true
      host: v2.example.com
      path: /ws
  - name: wg
    type: wireguard
    server: wg.example.com
    port: 51820
proxy-groups:
  - name: PROXY
    type: select
    proxies: [vmess-ws]
`

func TestClash(t *testing.T) {
	runCases(t, []tc{{name: "clash", input: clashYAML, noLink: true, errs: []int{100}, want: []want{
		{"SS obfs", "shadowsocks", "ss.example.com", 8388, "", "", map[string]any{"plugin": "obfs-local", "plugin_opts": "obfs=tls;obfs-host=bing.com"}},
		{"vmess-ws", "vmess", "vm.example.com", 443, "ws", "tls", map[string]any{"transport.headers.Host": "cdn.example.com", "tls.server_name": "cdn.example.com"}},
		{"vless-reality", "vless", "1.2.3.4", 443, "", "reality", map[string]any{"flow": "xtls-rprx-vision", "tls.reality.short_id": "6ba85179"}},
		{"trojan-grpc", "trojan", "tj.example.com", 443, "grpc", "tls", map[string]any{"transport.service_name": "tjgrpc", "tls.insecure": true}},
		{"hy2", "hysteria2", "hy.example.com", 443, "", "tls", map[string]any{"obfs.password": "ob"}},
		{"tuic", "tuic", "tuic.example.com", 443, "", "tls", map[string]any{"congestion_control": "bbr"}},
		{"socks", "socks", "10.0.0.1", 1080, "", "", nil},
		{"http-tls", "http", "h.example.com", 443, "", "tls", nil},
		{"anytls", "anytls", "a.example.com", 443, "", "tls", map[string]any{"tls.utls.fingerprint": "chrome"}},
		{"vmess-h2", "vmess", "h2.example.com", 443, "http", "tls", map[string]any{"transport.path": "/h2"}},
		{"ss-v2ray", "shadowsocks", "v2.example.com", 443, "", "", map[string]any{"plugin": "v2ray-plugin", "plugin_opts": "mode=websocket;tls;host=v2.example.com;path=/ws"}},
	}}})
}

const singBoxJSON = `{
  "log": {"level": "info"},
  "outbounds": [
    {"type": "selector", "tag": "proxy", "outbounds": ["jp"]},
    {"type": "vless", "tag": "jp", "server": "jp.example.com", "server_port": 443, "uuid": "` + testUUID + `",
     "tls": {"enabled": true, "server_name": "jp.example.com"}, "transport": {"type": "ws", "path": "/x"}},
    {"type": "shadowsocks", "tag": "ss", "server": "1.1.1.1", "server_port": 8388, "method": "aes-128-gcm", "password": "pw"},
    {"type": "hysteria2", "tag": "hy", "server": "hy.example.com", "server_port": 443, "password": "pw", "tls": {"enabled": true}},
    {"type": "urltest", "tag": "auto", "outbounds": ["jp"]},
    {"type": "direct", "tag": "direct"},
    {"type": "trojan", "tag": "broken"},
    {"type": "block", "tag": "block"},
    {"type": "dns", "tag": "dns-out"}
  ]
}`

func TestSingBox(t *testing.T) {
	runCases(t, []tc{
		{name: "config", input: singBoxJSON, noLink: true, errs: []int{11}, want: []want{
			{"jp", "vless", "jp.example.com", 443, "ws", "tls", map[string]any{"transport.path": "/x"}},
			{"ss", "shadowsocks", "1.1.1.1", 8388, "", "", nil},
			{"hy", "hysteria2", "hy.example.com", 443, "", "tls", nil},
		}},
		{name: "bare array", input: `[{"type":"socks","tag":"s","server":"2.2.2.2","server_port":1080,"version":"5"}]`, noLink: true,
			want: []want{{"s", "socks", "2.2.2.2", 1080, "", "", nil}}},
		{name: "invalid json", input: `{"outbounds": [`, errs: []int{1}},
	})
}

func TestEmptyAndTruncate(t *testing.T) {
	if n, e := Parse("  \n# only comment\n"); len(n) != 0 || len(e) != 0 {
		t.Fatalf("got %v %v", n, e)
	}
	_, errs := Parse("vless://" + strings.Repeat("x", 300))
	if len(errs) != 1 || len([]rune(errs[0].Input)) != 120 {
		t.Fatalf("errs = %+v", errs)
	}
}
