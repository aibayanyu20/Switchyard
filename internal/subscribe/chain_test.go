package subscribe

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const hopPassword = "c2VydmVya2V5c2VydmVyaw==:dXNlcmtleXVzZXJrZXl1cw=="

// chainProfile is testProfile with 大阪 (a hy2 at an IP, a ShadowTLS) and a
// node at a host name behind the relay 香港.
func chainProfile(ready bool) Profile {
	p := testProfile()
	v := &Via{ID: 9, Name: "香港"}
	if ready {
		v.Outbound = []byte(`{"type":"shadowsocks","server":"9.9.9.9","server_port":31000,"method":"2022-blake3-aes-128-gcm","password":"` + hopPassword + `"}`)
	}
	p.Proxies[0].Via, p.Proxies[2].Via, p.Proxies[3].Via = v, v, v
	p.Proxies[0].Outbound = []byte(strings.Replace(string(p.Proxies[0].Outbound), `{"type"`, `{"domain_resolver":"x","type"`, 1))
	p.External[0].Proxies = append([]Proxy(nil), p.External[0].Proxies...)
	p.External[0].Proxies[0].Via, p.External[0].Proxies[0].ExtID = v, 7
	return p
}

func proxyWarn(ws []Warning, proxy, sub string) bool {
	for _, w := range ws {
		if w.Proxy == proxy && strings.Contains(w.Message, sub) {
			return true
		}
	}
	return false
}

type chainDoc struct {
	Proxies []map[string]any `yaml:"proxies"`
	Groups  []struct {
		Name    string   `yaml:"name"`
		Proxies []string `yaml:"proxies"`
	} `yaml:"proxy-groups"`
}

func renderChainDoc(t *testing.T, p Profile) (map[string]map[string]any, chainDoc, []Warning) {
	t.Helper()
	body, _, warns, err := Render(p, TargetClash)
	if err != nil {
		t.Fatal(err)
	}
	var d chainDoc
	if err := yaml.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	m := map[string]map[string]any{}
	for _, x := range d.Proxies {
		m[x["name"].(string)] = x
	}
	return m, d, warns
}

func TestChainClash(t *testing.T) {
	m, d, warns := renderChainDoc(t, chainProfile(true))
	hop := m["中转 · 香港"]
	if hop == nil || hop["type"] != "ss" || hop["server"] != "9.9.9.9" || hop["port"] != 31000 || hop["password"] != hopPassword || hop["udp"] != true ||
		hop["udp-over-tcp"] != true || fmt.Sprint(hop["udp-over-tcp-version"]) != "2" {
		t.Fatalf("relay: %+v", hop)
	}
	for n, want := range map[string]any{"东京 · Trojan": "中转 · 香港", "大阪 · Hy2": "中转 · 香港", "大阪 · STLS": "中转 · 香港", "东京 · Reality": nil, "HK 01": nil, "中转 · 香港": nil} {
		if m[n]["dialer-proxy"] != want {
			t.Errorf("%s: dialer-proxy %v", n, m[n]["dialer-proxy"])
		}
	}
	if len(d.Proxies) != 6 {
		t.Errorf("the relay must be there once: %d proxies", len(d.Proxies))
	}
	global := 0
	for _, g := range d.Groups {
		if g.Name == "GLOBAL" && contains(g.Proxies, "东京 · Trojan") {
			global++
		}
		if contains(g.Proxies, "中转 · 香港") {
			t.Errorf("the relay is in group %s", g.Name)
		}
	}
	if global != 1 {
		t.Error("全局 mode would offer the relay")
	}
	if !proxyWarn(warns, "HK 01", "外部订阅的节点") {
		t.Errorf("external node: %+v", warns)
	}

	// UDP to a host name does not work through the relay in mihomo
	p := chainProfile(true)
	p.Proxies[2].Outbound = []byte(strings.Replace(string(p.Proxies[2].Outbound), "5.6.7.8", "jp.example.com", 1))
	m, _, warns = renderChainDoc(t, p)
	if m["大阪 · Hy2"]["dialer-proxy"] != nil || !proxyWarn(warns, "大阪 · Hy2", "别的协议") {
		t.Errorf("hy2 at a name: %+v %+v", m["大阪 · Hy2"], warns)
	}

	// the name is taken
	p = chainProfile(true)
	p.Proxies[1].Name = "中转 · 香港"
	m, _, _ = renderChainDoc(t, p)
	if h := m["东京 · Trojan"]["dialer-proxy"]; h == nil || h == "中转 · 香港" || m[h.(string)]["server"] != "9.9.9.9" {
		t.Errorf("name clash: %v", h)
	}
}

func TestChainNotReady(t *testing.T) {
	for _, target := range []string{TargetClash, TargetSingBox} {
		body, _, warns, err := Render(chainProfile(false), target)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "中转 · ") || !proxyWarn(warns, "东京 · Trojan", "还没有准备好") {
			t.Errorf("%s: %+v", target, warns)
		}
	}
}

// The relay is there but its last changes are not: still through it.
func TestChainPending(t *testing.T) {
	p := chainProfile(true)
	for _, x := range p.Proxies {
		if x.Via != nil {
			x.Via.Pending = true
		}
	}
	m, _, warns := renderChainDoc(t, p)
	if m["东京 · Trojan"]["dialer-proxy"] != "中转 · 香港" || !proxyWarn(warns, "东京 · Trojan", "最新的改动") {
		t.Errorf("%+v %+v", m["东京 · Trojan"], warns)
	}
}

// sing-box looks up the server of a NaiveProxy node itself.
func TestChainNaiveName(t *testing.T) {
	for host, via := range map[string]bool{"jp.example.com": false, "1.2.3.4": true} {
		p := chainProfile(true)
		p.Proxies[0].Outbound = []byte(`{"type":"naive","server":"` + host + `","server_port":443,"username":"u","password":"p","tls":{"enabled":true}}`)
		body, _, warns, err := Render(p, TargetSingBox)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Outbounds []map[string]any `json:"outbounds"`
		}
		json.Unmarshal(body, &d)
		for _, o := range d.Outbounds {
			if o["type"] == "naive" && ((o["detour"] != nil) != via || proxyWarn(warns, p.Proxies[0].Name, "别的协议") == via) {
				t.Errorf("%s: %v %+v", host, o, warns)
			}
		}
	}
}

func TestChainSingBox(t *testing.T) {
	body, _, _, err := Render(chainProfile(true), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	m := map[string]map[string]any{}
	for _, o := range d.Outbounds {
		m[o["tag"].(string)] = o
		if l, ok := o["outbounds"].([]any); ok {
			for _, x := range l {
				if x == "中转 · 香港" {
					t.Errorf("the relay is in group %v", o["tag"])
				}
			}
		}
	}
	if h := m["中转 · 香港"]; h == nil || h["password"] != hopPassword || h["detour"] != nil {
		t.Fatalf("relay: %+v", h)
	}
	// ShadowTLS: the wrapper dials the server
	for n, want := range map[string]any{"东京 · Trojan": "中转 · 香港", "大阪 · Hy2": "中转 · 香港", "大阪 · STLS": "大阪 · STLS (stls)",
		"大阪 · STLS (stls)": "中转 · 香港", "东京 · Reality": nil, "HK 01": nil} {
		if m[n]["detour"] != want {
			t.Errorf("%s: detour %v", n, m[n]["detour"])
		}
	}
	if _, ok := m["东京 · Trojan"]["domain_resolver"]; ok {
		t.Error("the relay has to resolve the server's name")
	}
	singBoxCheck(t, body)
}

// The other formats stay direct without a 转发端口 and say so; the key of the
// relay is not there.
func TestChainUnsupported(t *testing.T) {
	for _, target := range []string{TargetShadowrocket, TargetQuanX, TargetLinks} {
		want := "中转「香港」还没有部署这个节点的转发端口"
		body, _, warns, err := Render(chainProfile(true), target)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		if target == TargetLinks {
			b, _ := base64.StdEncoding.DecodeString(s)
			s = string(b)
		}
		if !proxyWarn(warns, "东京 · Trojan", want) || proxyWarn(warns, "东京 · Reality", "中转") {
			t.Errorf("%s: %+v", target, warns)
		}
		if strings.Contains(s, "9.9.9.9") || strings.Contains(s, "dXNlcmtl") {
			t.Errorf("%s has the relay:\n%s", target, s)
		}
	}
}

// withFwd gives the trojan and hy2 nodes of chainProfile a 转发端口 at
// 8.8.4.4 (the node at a host name: hy2).
func withFwd(p Profile) Profile {
	p.Proxies = append([]Proxy(nil), p.Proxies...)
	p.Proxies[0].Fwd = &Fwd{Outbound: []byte(`{"type":"trojan","server":"8.8.4.4","server_port":20010,"password":"pw1","tls":{"enabled":true,"server_name":"t.example.com"}}`),
		Link: "trojan://pw1@8.8.4.4:20010?sni=t.example.com#x"}
	p.Proxies[2].Outbound = []byte(strings.Replace(string(p.Proxies[2].Outbound), "5.6.7.8", "jp.example.com", 1))
	p.Proxies[2].Fwd = &Fwd{Outbound: []byte(`{"type":"hysteria2","server":"8.8.4.4","server_port":20011,"password":"pw2","tls":{"enabled":true,"server_name":"switchyard.invalid","alpn":["h3"],"certificate_public_key_sha256":["AAAA"]}}`),
		Link: "hysteria2://pw2@8.8.4.4:20011?insecure=1#z"}
	p.Proxies[3].Fwd = &Fwd{NoPort: true}
	return p
}

// Formats without chains dial the 转发端口; the key of the relay is not there.
func TestChainForward(t *testing.T) {
	for _, target := range []string{TargetShadowrocket, TargetQuanX, TargetLinks} {
		body, _, warns, err := Render(withFwd(chainProfile(true)), target)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		if target == TargetLinks {
			b, _ := base64.StdEncoding.DecodeString(s)
			s = string(b)
			if !strings.Contains(s, "trojan://pw1@8.8.4.4:20010?sni=t.example.com#") || !strings.Contains(s, "hysteria2://pw2@8.8.4.4:20011") || strings.Contains(s, "t.example.com:443") {
				t.Errorf("links:\n%s", s)
			}
		}
		if target == TargetQuanX && (!strings.Contains(s, "trojan=8.8.4.4:20010") || !strings.Contains(s, "tls-host=t.example.com") || strings.Contains(s, "t.example.com:443")) {
			t.Errorf("quanx:\n%s", s)
		}
		if proxyWarn(warns, "东京 · Trojan", "中转") || proxyWarn(warns, "大阪 · Hy2", "中转") {
			t.Errorf("%s: %+v", target, warns)
		}
		if strings.Contains(s, "9.9.9.9") || strings.Contains(s, "dXNlcmtl") {
			t.Errorf("%s has the relay:\n%s", target, s)
		}
	}
	// no port: direct, and the reason (ShadowTLS has no link, so: quanx skips it; links say it)
	p := withFwd(chainProfile(true))
	p.Proxies[0].Fwd = &Fwd{NoPort: true}
	if _, _, warns, _ := Render(p, TargetQuanX); !proxyWarn(warns, "东京 · Trojan", "没有空闲端口转发这个节点") {
		t.Errorf("%+v", warns)
	}
}

// Clash and sing-box keep the chain, but take the 转发端口 for what the relay
// cannot carry for them, and while it is not ready.
func TestChainForwardClash(t *testing.T) {
	m, _, warns := renderChainDoc(t, withFwd(chainProfile(true)))
	if m["东京 · Trojan"]["dialer-proxy"] != "中转 · 香港" || m["东京 · Trojan"]["server"] != "t.example.com" {
		t.Errorf("trojan: %+v", m["东京 · Trojan"])
	}
	if hy := m["大阪 · Hy2"]; hy["dialer-proxy"] != nil || hy["server"] != "8.8.4.4" || hy["port"] != 20011 || proxyWarn(warns, "大阪 · Hy2", "") {
		t.Errorf("hy2 at a name: %+v %+v", hy, warns)
	}
	m, _, warns = renderChainDoc(t, withFwd(chainProfile(false)))
	if tr := m["东京 · Trojan"]; tr["dialer-proxy"] != nil || tr["server"] != "8.8.4.4" || proxyWarn(warns, "东京 · Trojan", "") {
		t.Errorf("relay not ready: %+v %+v", tr, warns)
	}
	if !proxyWarn(warns, "大阪 · STLS", "还没有准备好") {
		t.Errorf("no forward for ShadowTLS: %+v", warns)
	}
	body, _, warns, err := Render(withFwd(chainProfile(true)), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	json.Unmarshal(body, &d)
	for _, o := range d.Outbounds {
		if o["tag"] == "大阪 · Hy2" && (o["server"] != "jp.example.com" || o["detour"] != "中转 · 香港") { // sing-box lets the relay look it up
			t.Errorf("sing-box hy2: %+v", o)
		}
		if o["tag"] == "东京 · Trojan" && o["detour"] != "中转 · 香港" {
			t.Errorf("sing-box trojan: %+v", o)
		}
	}
	if proxyWarn(warns, "大阪 · Hy2", "") {
		t.Errorf("%+v", warns)
	}
	singBoxCheck(t, body)
}
