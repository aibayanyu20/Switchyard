package subscribe

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// twinProfile is chainProfile (relay ready, 转发端口 for trojan and hy2)
// with 保留直连节点 on every node behind the relay, the external one
// included (it never gets a twin), and two custom groups of 东京: one
// chosen by hand, one automatic.
func twinProfile(ready, fwd bool) Profile {
	p := chainProfile(ready)
	if fwd {
		p = withFwd(p)
	}
	p.Proxies = append([]Proxy(nil), p.Proxies...)
	// chainProfile's test resolver would reach the direct twin of sing-box
	p.Proxies[0].Outbound = []byte(strings.Replace(string(p.Proxies[0].Outbound), `"domain_resolver":"x",`, "", 1))
	for i := range p.Proxies {
		p.Proxies[i].KeepDirect = p.Proxies[i].Via != nil
	}
	p.External[0].Proxies[0].KeepDirect = true
	p.Groups = []CustomGroup{
		{ID: 1, Name: "手选", Kind: model.GroupKindSelect, Members: []string{ServerTarget(1)}},
		{ID: 2, Name: "测速", Kind: model.GroupKindURLTest, Members: []string{ServerTarget(1)}},
	}
	return p
}

const trojanTwin = "东京 · Trojan · 直连"

func groupMembers(d chainDoc, name string) []string {
	for _, g := range d.Groups {
		if g.Name == name {
			return g.Proxies
		}
	}
	return nil
}

func after(l []string, a, b string) bool {
	for i, x := range l {
		if x == a {
			return i+1 < len(l) && l[i+1] == b
		}
	}
	return false
}

func TestTwinClash(t *testing.T) {
	m, d, warns := renderChainDoc(t, twinProfile(true, true))
	tw := m[trojanTwin]
	if tw == nil || tw["server"] != "t.example.com" || tw["port"] != 443 || tw["dialer-proxy"] != nil {
		t.Fatalf("twin: %+v", tw)
	}
	if m["东京 · Trojan"]["dialer-proxy"] != "中转 · 香港" {
		t.Errorf("the node keeps its name and its relay: %+v", m["东京 · Trojan"])
	}
	// the hy2 at a name dials the 转发端口: relayed, so it has a twin too
	if hy := m["大阪 · Hy2 · 直连"]; hy == nil || hy["server"] != "jp.example.com" || hy["port"] != 40000 {
		t.Errorf("hy2 twin: %+v", hy)
	}
	if m["东京 · Reality · 直连"] != nil || m["HK 01 · 直连"] != nil {
		t.Errorf("twins of direct nodes: %v", m)
	}
	for _, g := range []string{GroupSelect, "东京", "手选"} {
		if !after(groupMembers(d, g), "东京 · Trojan", trojanTwin) {
			t.Errorf("%s: %v", g, groupMembers(d, g))
		}
	}
	if l := groupMembers(d, "东京"); l[0] != "东京 · Trojan" {
		t.Errorf("the relayed node stays the default: %v", l)
	}
	for _, g := range []string{GroupAuto, "测速"} {
		if contains(groupMembers(d, g), trojanTwin) {
			t.Errorf("automatic group %s has the twin: %v", g, groupMembers(d, g))
		}
	}
	if !after(groupMembers(d, "GLOBAL"), "东京 · Trojan", trojanTwin) {
		t.Errorf("GLOBAL: %v", groupMembers(d, "GLOBAL"))
	}
	if proxyWarn(warns, trojanTwin, "") {
		t.Errorf("twin warned about: %+v", warns)
	}
}

// Where the node itself stays direct there is no twin: it would be the same.
func TestTwinNotWhenDirect(t *testing.T) {
	m, d, warns := renderChainDoc(t, twinProfile(false, false))
	if m[trojanTwin] != nil || contains(groupMembers(d, GroupSelect), trojanTwin) {
		t.Errorf("twin of a direct node: %v %v", m[trojanTwin], groupMembers(d, GroupSelect))
	}
	if !proxyWarn(warns, "东京 · Trojan", "直接连接") {
		t.Errorf("%+v", warns)
	}
	for _, target := range []string{TargetQuanX, TargetLinks, TargetShadowrocket, TargetSingBox} {
		body, _, _, err := Render(twinProfile(true, false), target)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		if target == TargetLinks {
			b, _ := base64.StdEncoding.DecodeString(s)
			s = string(b)
		}
		// sing-box chains, so it has the twins; the others dial a 转发端口
		// that is not there: one direct node, no twin
		has := strings.Contains(s, "· 直连") || strings.Contains(s, fragmentEscape(" · 直连"))
		if has != (target == TargetSingBox) {
			t.Errorf("%s:\n%s", target, s)
		}
	}
}

// Off: nothing changes.
func TestTwinOff(t *testing.T) {
	p := twinProfile(true, true)
	for i := range p.Proxies {
		p.Proxies[i].KeepDirect = false
	}
	for _, target := range Targets {
		body, _, _, err := Render(p, target)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		if target == TargetLinks {
			b, _ := base64.StdEncoding.DecodeString(s)
			s = string(b)
		}
		if strings.Contains(s, "· 直连") || strings.Contains(s, "%C2%B7%20%E7%9B%B4%E8%BF%9E") {
			t.Errorf("%s:\n%s", target, s)
		}
	}
}

func TestTwinNames(t *testing.T) {
	p := twinProfile(true, true)
	p.Proxies[1].Name = trojanTwin // taken by another node
	m, d, _ := renderChainDoc(t, p)
	if m[trojanTwin]["server"] != "1.2.3.4" || m[trojanTwin+" 2"]["server"] != "t.example.com" {
		t.Errorf("%+v / %+v", m[trojanTwin], m[trojanTwin+" 2"])
	}
	if !after(groupMembers(d, GroupSelect), "东京 · Trojan", trojanTwin+" 2") {
		t.Errorf("%v", groupMembers(d, GroupSelect))
	}
}

func TestTwinSingBox(t *testing.T) {
	body, _, _, err := Render(twinProfile(true, true), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	singBoxCheck(t, body)
	var d struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	groups := map[string][]string{}
	var tw map[string]any
	for _, o := range d.Outbounds {
		if l, ok := o["outbounds"].([]any); ok {
			for _, x := range l {
				groups[o["tag"].(string)] = append(groups[o["tag"].(string)], x.(string))
			}
		}
		if o["tag"] == trojanTwin {
			tw = o
		}
		if o["tag"] == "东京 · Trojan" && o["detour"] != "中转 · 香港" {
			t.Errorf("relayed: %+v", o)
		}
	}
	if tw == nil || tw["server"] != "t.example.com" || tw["detour"] != nil {
		t.Fatalf("twin: %+v", tw)
	}
	for _, g := range []string{GroupSelect, "东京", "手选"} {
		if !after(groups[g], "东京 · Trojan", trojanTwin) {
			t.Errorf("%s: %v", g, groups[g])
		}
	}
	for _, g := range []string{GroupAuto, "测速"} {
		if contains(groups[g], trojanTwin) {
			t.Errorf("automatic %s: %v", g, groups[g])
		}
	}
	// the ShadowTLS twin has a wrapper of its own
	n := 0
	for _, o := range d.Outbounds {
		if tag, _ := o["tag"].(string); strings.HasPrefix(tag, "大阪 · STLS") && strings.HasSuffix(tag, "(stls)") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("stls wrappers: %d", n)
	}
}

// Quantumult X, Shadowrocket and links: the twin right after the node at the
// 转发端口, in the groups chosen by hand only.
func TestTwinNoChainFormats(t *testing.T) {
	p := twinProfile(true, true)
	body, _, _, _ := Render(p, TargetLinks)
	b, _ := base64.StdEncoding.DecodeString(string(body))
	lines := strings.Split(string(b), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "trojan://pw1@8.8.4.4:20010") || !strings.HasPrefix(lines[1], "trojan://pw1@t.example.com:443") ||
		!strings.HasSuffix(lines[1], "#"+fragmentEscape(trojanTwin)) {
		t.Errorf("links:\n%s", b)
	}
	if strings.Count(string(b), "· 直连") != 0 || strings.Count(string(b), fragmentEscape(" · 直连")) != 2 { // trojan, hy2
		t.Errorf("links twins:\n%s", b)
	}

	body, _, _, _ = Render(p, TargetQuanX)
	s := string(body)
	i, j := strings.Index(s, "trojan=8.8.4.4:20010"), strings.Index(s, "trojan=t.example.com:443")
	if i < 0 || j < i || !strings.Contains(s[j:], "tag="+trojanTwin) {
		t.Errorf("quanx:\n%s", s)
	}
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(l, "static = "+GroupSelect), strings.HasPrefix(l, "static = 东京"), strings.HasPrefix(l, "static = 手选"):
			if !strings.Contains(l, "东京 · Trojan, "+trojanTwin) {
				t.Errorf("quanx group: %s", l)
			}
		case strings.HasPrefix(l, "url-latency-benchmark"):
			if strings.Contains(l, "直连") {
				t.Errorf("quanx auto group: %s", l)
			}
		}
	}

	body, _, _, _ = Render(p, TargetShadowrocket)
	for _, l := range strings.Split(string(body), "\n") {
		switch {
		case strings.HasPrefix(l, GroupSelect+" = "), strings.HasPrefix(l, "东京 = "), strings.HasPrefix(l, "手选 = "):
			if !strings.Contains(l, "东京 · Trojan,"+trojanTwin) || strings.Contains(l, "大阪 · STLS · 直连") {
				t.Errorf("shadowrocket group: %s", l)
			}
		case strings.Contains(l, "url-test"):
			if strings.Contains(l, "直连") {
				t.Errorf("shadowrocket auto group: %s", l)
			}
		}
	}
}

// The direct twins follow the Include / Exclude keywords of a group chosen
// by hand: Exclude 「直连」 keeps them out, Include 「直连」 brings only them.
func TestTwinGroupKeywords(t *testing.T) {
	p := twinProfile(true, true)
	p.Groups = append(p.Groups,
		CustomGroup{ID: 3, Name: "不要直连", Kind: model.GroupKindSelect, Members: []string{ServerTarget(1)}, Exclude: []string{"直连"}},
		CustomGroup{ID: 4, Name: "只要直连", Kind: model.GroupKindSelect, Include: []string{"直连"}},
		CustomGroup{ID: 5, Name: "测速直连", Kind: model.GroupKindURLTest, Include: []string{"直连"}},
	)
	_, d, _ := renderChainDoc(t, p)
	no := groupMembers(d, "不要直连")
	if !contains(no, "东京 · Trojan") || contains(no, trojanTwin) {
		t.Errorf("Exclude 直连: %v", no)
	}
	only := groupMembers(d, "只要直连")
	if !contains(only, trojanTwin) || contains(only, "东京 · Trojan") {
		t.Errorf("Include 直连: %v", only)
	}
	for _, n := range only {
		if !strings.HasSuffix(n, "· 直连") {
			t.Errorf("Include 直连 has %q: %v", n, only)
		}
	}
	if contains(groupMembers(d, "测速直连"), trojanTwin) {
		t.Error("automatic groups never get twins")
	}
	if !after(groupMembers(d, "手选"), "东京 · Trojan", trojanTwin) {
		t.Errorf("no keywords: the twin follows its node: %v", groupMembers(d, "手选"))
	}
}

// A vmess:// link carries its name in the base64 JSON ("ps"): the 直连 twin in
// the links subscription must not keep the relayed node's name.
func TestRenameVMessLink(t *testing.T) {
	js := `{"v":"2","ps":"东京VPS · VMess","add":"10.0.0.1","port":"443","id":"x","aid":0}`
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawURLEncoding} {
		got := renameLink("vmess://"+enc.EncodeToString([]byte(js)), "东京VPS · VMess · 直连")
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, "vmess://"))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if m["ps"] != "东京VPS · VMess · 直连" || m["add"] != "10.0.0.1" || m["port"] != "443" || fmt.Sprint(m["aid"]) != "0" {
			t.Fatalf("renamed vmess link: %v", m)
		}
	}
	if got := renameLink("vmess://%%%", "x"); got != "vmess://%%%" {
		t.Fatalf("unreadable link changed: %q", got)
	}
}

// v0.30: a custom group member "node:<id>" of the gateway's direct twin
// is the twin in the subscription (an automatic group too: picked by hand).
func TestTwinNodeMember(t *testing.T) {
	p := twinProfile(true, true)
	for i := range p.Proxies {
		if p.Proxies[i].Name == "东京 · Trojan" {
			p.Proxies[i].TwinNodeID = 77
		}
	}
	p.Groups = append(p.Groups, CustomGroup{ID: 3, Name: "直连测速", Kind: model.GroupKindURLTest, Members: []string{NodeMember(77)}})
	_, d, _ := renderChainDoc(t, p)
	if l := groupMembers(d, "直连测速"); len(l) != 1 || l[0] != trojanTwin {
		t.Fatalf("node member of the twin: %v", l)
	}
}
