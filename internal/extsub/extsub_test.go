package extsub

import (
	"errors"
	"strings"
	"testing"
)

const clashSample = `
proxies:
  - {name: "🇭🇰 香港 01", type: ss, server: hk.example.net, port: 8388, cipher: aes-256-gcm, password: "p1"}
  - {name: "🇯🇵 日本 01", type: trojan, server: jp.example.net, port: 443, password: "p2", sni: jp.example.net}
proxy-groups:
  - {name: "🚀 节点选择", type: select, proxies: ["🇭🇰 香港 01", "🇯🇵 日本 01", DIRECT]}
  - {name: "🎯 全球直连", type: select, proxies: [DIRECT]}
  - {name: "🛑 广告拦截", type: select, proxies: [REJECT, DIRECT]}
  - {name: "🍃 应用净化", type: select, proxies: ["🛑 广告拦截"]}
rule-providers:
  ads: {type: http, behavior: domain, url: "https://example.com/ads.yaml", format: yaml}
  cnip: {type: http, behavior: ipcidr, url: "https://example.com/cnip.txt", format: text}
  bin: {type: http, behavior: domain, url: "https://example.com/x.mrs", format: mrs}
rules:
  - DOMAIN-SUFFIX,openai.com,🚀 节点选择
  - RULE-SET,ads,🛑 广告拦截
  - RULE-SET,bin,🛑 广告拦截
  - PROCESS-NAME,Telegram,🚀 节点选择
  - AND,((DOMAIN-SUFFIX,example.org),(NETWORK,UDP)),REJECT
  - NOT,((DOMAIN,keep.example)),🎯 全球直连
  - DST-PORT,6000-7000/22,DIRECT
  - GEOIP,LAN,DIRECT
  - RULE-SET,cnip,🎯 全球直连,no-resolve
  - GEOSITE,CN,🎯 全球直连
  - MATCH,🚀 节点选择
  - DOMAIN,never.example,DIRECT
`

func fakeFetch(url string) (string, error) {
	switch {
	case strings.HasSuffix(url, "ads.yaml"):
		return "payload:\n  - '+.doubleclick.net'\n  - 'ads.example.com'\n  - '*.track.example'\n  - 'a*b.example'\n", nil
	case strings.HasSuffix(url, "cnip.txt"):
		return "1.0.1.0/24\n# comment\n1.0.2.0/23\n", nil
	}
	return "", errors.New("404")
}

func TestParseClash(t *testing.T) {
	r, err := Parse(clashSample, 3, fakeFetch)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Nodes) != 2 || r.Nodes[0].Key == r.Nodes[1].Key || !r.HasRules {
		t.Fatalf("%+v", r.Nodes)
	}
	if r.FinalGroup != "🚀 节点选择" {
		t.Fatal(r.FinalGroup)
	}
	byRaw := map[string]int{}
	for i, x := range r.Rules {
		byRaw[x.Raw] = i
		if strings.Contains(x.Raw, "never.example") {
			t.Fatal("rule after MATCH imported")
		}
	}
	get := func(raw string) (int, bool) { i, ok := byRaw[raw]; return i, ok }
	if i, ok := get("PROCESS-NAME,Telegram,🚀 节点选择"); !ok || r.Rules[i].Match != nil || r.Rules[i].Warning == "" {
		t.Fatal("process rule must be kept with a warning")
	}
	if i, _ := get("RULE-SET,bin,🛑 广告拦截"); r.Rules[i].Match != nil || !strings.Contains(r.Rules[i].Warning, "mrs") {
		t.Fatalf("%+v", r.Rules[i])
	}
	// the ads provider: suffix + exact + wildcard → regex, one skipped
	var adsParts int
	for _, x := range r.Rules {
		if strings.HasPrefix(x.Raw, "RULE-SET,ads,") && x.Match != nil {
			adsParts++
			if adsParts == 1 && !strings.Contains(x.Warning, "1 条无法转换") {
				t.Fatalf("warning %q", x.Warning)
			}
		}
	}
	if adsParts != 3 {
		t.Fatalf("ads parts = %d", adsParts)
	}
	i, _ := get("AND,((DOMAIN-SUFFIX,example.org),(NETWORK,UDP)),REJECT")
	if m := r.Rules[i].Match; m == nil || m.Logical == nil || len(m.Logical.Rules) != 2 || m.Logical.Rules[1].Network != "udp" {
		t.Fatalf("%+v", r.Rules[i])
	}
	i, _ = get("NOT,((DOMAIN,keep.example)),🎯 全球直连")
	if m := r.Rules[i].Match; m == nil || !m.Invert || m.Domain[0] != "keep.example" {
		t.Fatalf("%+v", r.Rules[i])
	}
	i, _ = get("DST-PORT,6000-7000/22,DIRECT")
	if m := r.Rules[i].Match; m == nil || m.Port[0] != 22 || m.PortRange[0] != "6000:7000" {
		t.Fatalf("%+v", r.Rules[i])
	}
	i, _ = get("GEOIP,LAN,DIRECT")
	if m := r.Rules[i].Match; m == nil || !m.IPIsPrivate {
		t.Fatal("lan")
	}
	i, _ = get("RULE-SET,cnip,🎯 全球直连,no-resolve")
	if m := r.Rules[i].Match; m == nil || len(m.IPCIDR) != 2 {
		t.Fatalf("%+v", r.Rules[i])
	}
	groups := map[string]string{}
	for _, g := range r.Groups {
		groups[g.Name] = g.Target
	}
	want := map[string]string{"🚀 节点选择": "ext:3", "🎯 全球直连": "direct", "🛑 广告拦截": "ext:3", "REJECT": "block", "DIRECT": "direct"}
	for k, v := range want {
		if groups[k] != v {
			t.Errorf("group %s = %q want %q", k, groups[k], v)
		}
	}
	mapped := Resolve(r.Rules, r.Groups, "ext:3")
	if mapped[0].Target != "ext:3" || len(mapped) == len(r.Rules) {
		t.Fatalf("%+v", mapped[0])
	}
	if TargetOf(r.FinalGroup, r.Groups, "ext:3") != "ext:3" {
		t.Fatal("final")
	}
}

func TestParseLinksAndSingBox(t *testing.T) {
	r, err := Parse("trojan://pw@a.example.com:443?sni=a.example.com#A\nss://YWVzLTI1Ni1nY206cA@b.example.com:8388#B\n", 1, nil)
	if err != nil || len(r.Nodes) != 2 || r.HasRules {
		t.Fatalf("%+v %v", r, err)
	}
	sb := `{"outbounds":[{"type":"shadowsocks","tag":"HK","server":"h.example.com","server_port":8388,"method":"aes-256-gcm","password":"x"},
	{"type":"selector","tag":"Proxy","outbounds":["HK"]},{"type":"direct","tag":"direct"}],
	"route":{"rules":[{"action":"sniff"},{"domain_suffix":["a.com"],"outbound":"Proxy"},{"rule_set":["geosite-cn"],"outbound":"direct"},
	{"ip_is_private":true,"action":"reject"},{"protocol":"bittorrent","outbound":"direct"}],"final":"Proxy"}}`
	r, err = Parse(sb, 2, nil)
	if err != nil || len(r.Nodes) != 1 || len(r.Rules) != 4 || r.FinalGroup != "Proxy" {
		t.Fatalf("%+v %v", r.Rules, err)
	}
	if r.Rules[1].Match.Geosite[0] != "cn" || r.Rules[2].Group != "REJECT" || r.Rules[3].Match != nil {
		t.Fatalf("%+v", r.Rules)
	}
	m := Resolve(r.Rules, r.Groups, "ext:2")
	if m[1].Target != "direct" || m[2].Target != "block" {
		t.Fatalf("%+v", m)
	}
	if _, err := Parse("garbage line\n", 1, nil); err == nil {
		t.Fatal("expected error")
	}
}
