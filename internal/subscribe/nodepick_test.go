package subscribe

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// loneAltProfile (v0.31 选择节点) is testProfile where 东京 · Trojan was not
// chosen but its 「· 经 丽萨」 node (gateway node 88) was: that node on its
// own (NoDirect). ready: 丽萨 has the subscriber's way through; fwd: it has
// the node's 转发端口.
func loneAltProfile(ready, fwd bool) Profile {
	p := testProfile()
	p.Proxies = append([]Proxy(nil), p.Proxies...)
	x := p.Proxies[0]
	x.Name, x.Via, x.NodeID, x.NoDirect, x.Link = trojanAlt, altVia(ready), 88, true, ""
	if fwd {
		x.Fwd = altFwd8()
	}
	p.Proxies[0] = x
	p.Groups = []CustomGroup{{ID: 6, Name: "单个", Kind: model.GroupKindSelect, Members: []string{NodeMember(88)}}}
	return p
}

func TestNoDirectClash(t *testing.T) {
	for _, c := range []struct {
		name       string
		ready, fwd bool
		server     string
		dialer     any
	}{
		{"chain", true, true, "t.example.com", "中转 · 丽萨"},
		{"chain without 转发端口", true, false, "t.example.com", "中转 · 丽萨"},
		{"转发端口", false, true, "8.8.8.1", nil},
		{"neither", false, false, "", nil},
	} {
		m, d, warns := renderChainDoc(t, loneAltProfile(c.ready, c.fwd))
		a := m[trojanAlt]
		if c.server == "" {
			if a != nil || !proxyWarn(warns, trojanAlt, "暂时不在订阅里") {
				t.Errorf("%s: left out with a warning, never direct: %+v %+v", c.name, a, warns)
			}
			for _, g := range []string{GroupSelect, GroupAuto, "东京", "单个"} {
				if contains(groupMembers(d, g), trojanAlt) {
					t.Errorf("%s: in %s: %v", c.name, g, groupMembers(d, g))
				}
			}
			if m["东京 · Trojan"] != nil {
				t.Errorf("%s: the node itself is not chosen: %v", c.name, m)
			}
			continue
		}
		if a == nil || a["server"] != c.server || a["dialer-proxy"] != c.dialer {
			t.Errorf("%s: %+v", c.name, a)
		}
		for _, g := range []string{GroupSelect, GroupAuto, "东京"} {
			if !contains(groupMembers(d, g), trojanAlt) {
				t.Errorf("%s: not in %s: %v", c.name, g, groupMembers(d, g))
			}
		}
		if l := groupMembers(d, "单个"); !reflect.DeepEqual(l, []string{trojanAlt}) {
			t.Errorf("%s: node member: %v", c.name, l)
		}
		if m["东京 · Trojan"] != nil || m[trojanTwin] != nil {
			t.Errorf("%s: only the chosen node: %v", c.name, m)
		}
	}
}

func TestNoDirectSingBox(t *testing.T) {
	body, _, _, err := Render(loneAltProfile(true, false), TargetSingBox)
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
	var alt map[string]any
	auto := []any{}
	for _, o := range d.Outbounds {
		if o["tag"] == trojanAlt {
			alt = o
		}
		if o["tag"] == GroupAuto {
			auto, _ = o["outbounds"].([]any)
		}
	}
	if alt == nil || alt["detour"] != "中转 · 丽萨" || alt["server"] != "t.example.com" {
		t.Fatalf("alt: %+v", alt)
	}
	if !contains(anyStrings(auto), trojanAlt) {
		t.Fatalf("自动选择: %v", auto)
	}
	body, _, warns, _ := Render(loneAltProfile(false, false), TargetSingBox)
	if strings.Contains(string(body), trojanAlt) || !proxyWarn(warns, trojanAlt, "暂时不在订阅里") {
		t.Fatalf("left out: %+v", warns)
	}
}

func anyStrings(l []any) []string {
	var out []string
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// Quantumult X, Shadowrocket and links: only by way of the 转发端口, even
// when the relay could carry it in a client with chains.
func TestNoDirectNoChainFormats(t *testing.T) {
	for _, fwd := range []bool{true, false} {
		p := loneAltProfile(true, fwd)
		body, _, warns, _ := Render(p, TargetLinks)
		b, _ := base64.StdEncoding.DecodeString(string(body))
		has := strings.Contains(string(b), "trojan://pw1@8.8.8.1:20020") && strings.Contains(string(b), "#"+fragmentEscape(trojanAlt))
		if has != fwd || strings.Contains(string(b), "pw1@t.example.com") || (!fwd && !proxyWarn(warns, trojanAlt, "暂时不在订阅里")) {
			t.Errorf("links (fwd %v):\n%s\n%+v", fwd, b, warns)
		}

		body, _, _, _ = Render(p, TargetQuanX)
		s := string(body)
		if strings.Contains(s, "trojan=8.8.8.1:20020") != fwd || strings.Contains(s, "tag="+trojanAlt) != fwd || strings.Contains(s, "trojan=t.example.com") {
			t.Errorf("quanx (fwd %v):\n%s", fwd, s)
		}
		for _, l := range strings.Split(s, "\n") {
			if (strings.HasPrefix(l, "static = "+GroupSelect+",") || strings.HasPrefix(l, "url-latency-benchmark = "+GroupAuto+",")) &&
				strings.Contains(l, trojanAlt) != fwd {
				t.Errorf("quanx group (fwd %v): %s", fwd, l)
			}
		}

		body, _, _, _ = Render(p, TargetShadowrocket)
		for _, l := range strings.Split(string(body), "\n") {
			if (strings.HasPrefix(l, GroupSelect+" = ") || strings.HasPrefix(l, GroupAuto+" = ")) && strings.Contains(l, trojanAlt) != fwd {
				t.Errorf("shadowrocket group (fwd %v): %s", fwd, l)
			}
		}
	}
}
