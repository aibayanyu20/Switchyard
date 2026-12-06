package subscribe

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"switchyard/internal/model"
)

const trojanAlt = "东京 · Trojan · 经 丽萨"

// altVia is the extra relay 丽萨 (ready: it has the subscriber's way through).
func altVia(ready bool) *Via {
	v := &Via{ID: 10, Name: "丽萨"}
	if ready {
		v.Outbound = []byte(`{"type":"shadowsocks","server":"9.9.9.10","server_port":31001,"method":"2022-blake3-aes-128-gcm","password":"` + hopPassword + `"}`)
	}
	return v
}

func altFwd8() *Fwd {
	return &Fwd{Outbound: []byte(`{"type":"trojan","server":"8.8.8.1","server_port":20020,"password":"pw1","tls":{"enabled":true,"server_name":"t.example.com"}}`),
		Link: "trojan://pw1@8.8.8.1:20020?sni=t.example.com#x"}
}

// altProfile is twinProfile with the trojan node of 东京 also by way of the
// extra relay 丽萨 (gateway variant node 88).
func altProfile(ready, fwd bool) Profile {
	p := twinProfile(true, true)
	a := Alt{Via: altVia(ready), NodeID: 88}
	if fwd {
		a.Fwd = altFwd8()
	}
	p.Proxies[0].Alts = []Alt{a}
	return p
}

func TestAltClash(t *testing.T) {
	p := altProfile(true, true)
	m, d, warns := renderChainDoc(t, p)
	a := m[trojanAlt]
	if a == nil || a["server"] != "t.example.com" || a["dialer-proxy"] != "中转 · 丽萨" {
		t.Fatalf("alt: %+v", a)
	}
	if m["中转 · 丽萨"]["server"] != "9.9.9.10" || m["东京 · Trojan"]["dialer-proxy"] != "中转 · 香港" {
		t.Fatalf("relays: %+v %+v", m["中转 · 丽萨"], m["东京 · Trojan"])
	}
	for _, g := range []string{GroupSelect, "东京", "手选", "GLOBAL"} {
		l := groupMembers(d, g)
		if !after(l, "东京 · Trojan", trojanAlt) || !after(l, trojanAlt, trojanTwin) {
			t.Errorf("%s: %v", g, l)
		}
	}
	for _, g := range []string{GroupAuto, "测速"} {
		if contains(groupMembers(d, g), trojanAlt) {
			t.Errorf("automatic %s: %v", g, groupMembers(d, g))
		}
	}
	if proxyWarn(warns, trojanAlt, "") {
		t.Errorf("%+v", warns)
	}
	if p.Proxies[0].Alts[0].Name != "" {
		t.Error("the caller's profile was changed")
	}
}

// The relay not ready: by way of its 转发端口, or left out with a warning
// (never a direct node).
func TestAltNotReady(t *testing.T) {
	m, d, _ := renderChainDoc(t, altProfile(false, true))
	if a := m[trojanAlt]; a == nil || a["server"] != "8.8.8.1" || a["dialer-proxy"] != nil {
		t.Fatalf("forwarded alt: %+v", a)
	}
	m, d, warns := renderChainDoc(t, altProfile(false, false))
	if m[trojanAlt] != nil || contains(groupMembers(d, GroupSelect), trojanAlt) || contains(groupMembers(d, "东京"), trojanAlt) {
		t.Fatalf("alt without a way: %+v %v", m[trojanAlt], groupMembers(d, GroupSelect))
	}
	if !proxyWarn(warns, trojanAlt, "暂时不在订阅里") {
		t.Errorf("%+v", warns)
	}
	if !after(groupMembers(d, GroupSelect), "东京 · Trojan", trojanTwin) {
		t.Errorf("the twin still follows: %v", groupMembers(d, GroupSelect))
	}
}

func TestAltSingBox(t *testing.T) {
	body, _, _, err := Render(altProfile(true, true), TargetSingBox)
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
	var alt map[string]any
	for _, o := range d.Outbounds {
		if l, ok := o["outbounds"].([]any); ok {
			for _, x := range l {
				groups[o["tag"].(string)] = append(groups[o["tag"].(string)], x.(string))
			}
		}
		if o["tag"] == trojanAlt {
			alt = o
		}
	}
	if alt == nil || alt["detour"] != "中转 · 丽萨" || alt["server"] != "t.example.com" {
		t.Fatalf("alt: %+v", alt)
	}
	for _, g := range []string{GroupSelect, "东京", "手选"} {
		if !after(groups[g], "东京 · Trojan", trojanAlt) || !after(groups[g], trojanAlt, trojanTwin) {
			t.Errorf("%s: %v", g, groups[g])
		}
	}
	if contains(groups[GroupAuto], trojanAlt) || contains(groups["测速"], trojanAlt) {
		t.Errorf("automatic: %v %v", groups[GroupAuto], groups["测速"])
	}
}

// Quantumult X, Shadowrocket and links: an alt only by way of its 转发端口.
func TestAltNoChainFormats(t *testing.T) {
	for _, fwd := range []bool{true, false} {
		p := altProfile(true, fwd)
		body, _, warns, _ := Render(p, TargetLinks)
		b, _ := base64.StdEncoding.DecodeString(string(body))
		lines := strings.Split(string(b), "\n")
		has := len(lines) > 2 && strings.HasPrefix(lines[1], "trojan://pw1@8.8.8.1:20020") && strings.HasSuffix(lines[1], "#"+fragmentEscape(trojanAlt)) &&
			strings.HasPrefix(lines[2], "trojan://pw1@t.example.com:443")
		if has != fwd || (!fwd && (strings.Contains(string(b), fragmentEscape(" · 经 ")) || !proxyWarn(warns, trojanAlt, "暂时不在订阅里"))) {
			t.Errorf("links (fwd %v):\n%s\n%+v", fwd, b, warns)
		}

		body, _, _, _ = Render(p, TargetQuanX)
		s := string(body)
		if strings.Contains(s, "trojan=8.8.8.1:20020") != fwd || strings.Contains(s, "tag="+trojanAlt) != fwd {
			t.Errorf("quanx (fwd %v):\n%s", fwd, s)
		}
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "static = "+GroupSelect) && strings.Contains(l, "东京 · Trojan, "+trojanAlt+", "+trojanTwin) != fwd {
				t.Errorf("quanx group (fwd %v): %s", fwd, l)
			}
			if strings.HasPrefix(l, "url-latency-benchmark") && strings.Contains(l, "经") {
				t.Errorf("quanx auto group: %s", l)
			}
		}

		body, _, _, _ = Render(p, TargetShadowrocket)
		for _, l := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(l, GroupSelect+" = ") && strings.Contains(l, "东京 · Trojan,"+trojanAlt+","+trojanTwin) != fwd {
				t.Errorf("shadowrocket group (fwd %v): %s", fwd, l)
			}
		}
	}
}

// Custom groups: keywords of the relay's name bring only the alts into a
// group chosen by hand, never into an automatic one; a node member of the
// gateway's variant is the alt.
func TestAltCustomGroups(t *testing.T) {
	p := altProfile(true, true)
	p.Groups = append(p.Groups,
		CustomGroup{ID: 3, Name: "经丽萨", Kind: model.GroupKindSelect, Include: []string{"丽萨"}},
		CustomGroup{ID: 4, Name: "测速丽萨", Kind: model.GroupKindURLTest, Include: []string{"丽萨"}},
		CustomGroup{ID: 5, Name: "不要丽萨", Kind: model.GroupKindSelect, Members: []string{ServerTarget(1)}, Exclude: []string{"丽萨"}},
		CustomGroup{ID: 6, Name: "单个", Kind: model.GroupKindURLTest, Members: []string{NodeMember(88)}},
	)
	_, d, _ := renderChainDoc(t, p)
	if l := groupMembers(d, "经丽萨"); !reflect.DeepEqual(l, []string{trojanAlt}) {
		t.Errorf("Include 丽萨: %v", l)
	}
	if contains(groupMembers(d, "测速丽萨"), trojanAlt) {
		t.Errorf("automatic: %v", groupMembers(d, "测速丽萨"))
	}
	if l := groupMembers(d, "不要丽萨"); contains(l, trojanAlt) || !contains(l, trojanTwin) {
		t.Errorf("Exclude 丽萨: %v", l)
	}
	if l := groupMembers(d, "单个"); !reflect.DeepEqual(l, []string{trojanAlt}) {
		t.Errorf("node member: %v", l)
	}
}

// A region keyword that matches nodes does not pull in another country's
// alts through the relay part of their names (「… · 经 美国丽萨」 in 「美国」),
// as on the gateway; the alts of the nodes it matches still follow them.
func TestAltRegionKeyword(t *testing.T) {
	p := altProfile(true, true)
	v := *p.Proxies[0].Alts[0].Via
	v.Name = "美国丽萨"
	p.Proxies[0].Alts[0].Via = &v
	alt := "东京 · Trojan · 经 美国丽萨"
	p.Proxies[1].Name = "美国 · VLESS"
	p.Groups = append(p.Groups,
		CustomGroup{ID: 3, Name: "美国", Kind: model.GroupKindSelect, Include: []string{"美国"}},
		CustomGroup{ID: 4, Name: "东京", Kind: model.GroupKindSelect, Include: []string{"东京"}},
		CustomGroup{ID: 5, Name: "经丽萨", Kind: model.GroupKindSelect, Include: []string{"丽萨"}},
	)
	_, d, _ := renderChainDoc(t, p)
	if l := groupMembers(d, "美国"); contains(l, alt) || !contains(l, "美国 · VLESS") {
		t.Errorf("美国: %v", l)
	}
	if l := groupMembers(d, "东京"); !after(l, "东京 · Trojan", alt) {
		t.Errorf("东京: %v", l)
	}
	if l := groupMembers(d, "经丽萨"); !reflect.DeepEqual(l, []string{alt}) {
		t.Errorf("丽萨: %v", l)
	}
}

func TestAltNames(t *testing.T) {
	p := altProfile(true, true)
	p.Proxies[1].Name = trojanAlt // taken by another node
	m, d, _ := renderChainDoc(t, p)
	if m[trojanAlt]["server"] != "1.2.3.4" || m[trojanAlt+" 2"]["dialer-proxy"] != "中转 · 丽萨" {
		t.Errorf("%+v / %+v", m[trojanAlt], m[trojanAlt+" 2"])
	}
	if !after(groupMembers(d, GroupSelect), "东京 · Trojan", trojanAlt+" 2") || m[trojanTwin] == nil {
		t.Errorf("%v", groupMembers(d, GroupSelect))
	}
}

// Without alts every format renders as before.
func TestAltNoneSameOutput(t *testing.T) {
	for _, target := range Targets {
		a, _, _, err := Render(twinProfile(true, true), target)
		if err != nil {
			t.Fatal(err)
		}
		p := twinProfile(true, true)
		for i := range p.Proxies {
			p.Proxies[i].Alts = []Alt{}
		}
		b, _, _, _ := Render(p, target)
		if string(a) != string(b) {
			t.Errorf("%s differs", target)
		}
	}
}
