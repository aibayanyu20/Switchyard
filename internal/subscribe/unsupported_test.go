package subscribe

// What a client cannot use must neither widen a rule, nor turn it into a
// direct connection, nor go missing without a word.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

// headless is an inline set the way the panel serves it.
func headless(t *testing.T, rules []model.RuleMatch) RuleSetSource {
	t.Helper()
	var src RuleSetSource
	for _, m := range rules {
		b, _ := json.Marshal(compiler.MatchJSON(m))
		var h HeadlessRule
		if err := json.Unmarshal(b, &h); err != nil {
			t.Fatal(err)
		}
		src.Rules = append(src.Rules, h)
	}
	return src
}

func and(ms ...model.RuleMatch) model.RuleMatch {
	return model.RuleMatch{Logical: &model.LogicalMatch{Mode: model.LogicalAnd, Rules: ms}}
}

func TestInlineSetConditions(t *testing.T) {
	rules := []model.RuleMatch{
		and(model.RuleMatch{DomainSuffix: []string{"youtube.com"}}, model.RuleMatch{Network: "udp"}),
		{Port: []int{25}, PortRange: []string{"6000:7000"}},
		{DomainSuffix: []string{"ads.example"}, IPCIDR: []string{"203.0.113.7"}},
		{Network: "udp"},
		{Domain: []string{"keep.example"}, Invert: true},
		{SourceIPCIDR: []string{"192.168.1.9"}, SourcePort: []int{5}, IPCIDR: []string{"198.51.100.0/24"}},
		and(model.RuleMatch{DomainRegex: []string{"^a{2,3}$"}}, model.RuleMatch{Network: "udp"}), // cut at the comma it is a wider regex
	}
	const note = "# 有 1 条规则无法转换，已跳过\n"
	plain := func(a, b string) string { return "# 有 7 条规则无法转换，已跳过\n" + a + b }
	for format, want := range map[string]string{
		"clash": note + "AND,((DOMAIN-SUFFIX,youtube.com),(NETWORK,UDP))\nDST-PORT,25\nDST-PORT,6000-7000\nDOMAIN-SUFFIX,ads.example\nIP-CIDR,203.0.113.7/32\n" +
			"NETWORK,UDP\nNOT,((DOMAIN,keep.example))\nAND,((IP-CIDR,198.51.100.0/24),(SRC-IP-CIDR,192.168.1.9/32),(SRC-PORT,5))\n",
		"shadowrocket": plain("DOMAIN-SUFFIX,ads.example\n", "IP-CIDR,203.0.113.7/32,no-resolve\n"),
		// Quantumult X lists: rule lines only (v0.31.1), the count is returned
		"quanx": "HOST-SUFFIX,ads.example,proxy\nIP-CIDR,203.0.113.7/32,proxy\n",
		// each half counts its own: the source + IP rule is the IP half's
		quanxHost: "HOST-SUFFIX,ads.example,proxy\n",
		quanxIP:   "IP-CIDR,203.0.113.7/32,proxy\n",
	} {
		if b, _, err := RuleSetList(headless(t, rules), format, true); err != nil || string(b) != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", format, err, b, want)
		}
	}
	for format, n := range map[string]int{"quanx": 7, quanxHost: 6, quanxIP: 1} {
		if _, skipped, _ := RuleSetList(headless(t, rules), format, true); skipped != n {
			t.Errorf("%s: skipped %d, want %d", format, skipped, n)
		}
	}

	p := testProfile()
	p.External = nil
	p.UserRuleSets = map[string]RuleSetRef{
		"old":  {Name: "old", Label: "旧配置", NoResolve: true, Rules: rules},
		"fine": {Name: "fine", NoResolve: true, Rules: []model.RuleMatch{{DomainSuffix: []string{"fine.example"}, IPCIDR: []string{"203.0.113.0/24"}}}},
	}
	p.Rules = []Rule{
		{Layer: LayerProfile, Index: 0, Match: model.RuleMatch{RuleSet: []string{"fine"}}, Target: OutDirect},
		{Layer: LayerProfile, Index: 1, Match: model.RuleMatch{RuleSet: []string{"old"}}, Target: OutBlock},
		{Layer: LayerProfile, Index: 2, Match: model.RuleMatch{RuleSet: []string{"old"}}, Target: OutBlock},
		{Layer: LayerProfile, Index: 3, Match: model.RuleMatch{RuleSet: []string{"old"}, Invert: true}, Target: OutDirect},
		{Layer: LayerProfile, Index: 4, Match: model.RuleMatch{RuleSet: []string{"fine"}, Invert: true}, Target: OutDirect},
	}
	for target, n := range map[string]string{TargetClash: "1", TargetShadowrocket: "7", TargetQuanX: "7"} {
		body, _, warns, err := Render(p, target)
		if err != nil {
			t.Fatal(err)
		}
		var got []Warning
		for _, w := range warns {
			if strings.Contains(w.Message, "已跳过这几条") {
				got = append(got, w)
			}
		}
		if len(got) != 1 || got[0].Index != 1 || !strings.Contains(got[0].Message, "「旧配置」里有 "+n+" 条") {
			t.Errorf("%s: %+v", target, got)
		}
		// what the list lacks would match the inverted rule
		if strings.Contains(string(body), "NOT,((RULE-SET,user-old") {
			t.Errorf("%s: inverted set with something missing:\n%s", target, body)
		}
		if target == TargetClash && (!strings.Contains(string(body), "NOT,((RULE-SET,user-fine)),DIRECT") || !hasWarn(warns, "取反后会多匹配")) {
			t.Errorf("clash: %+v\n%s", warns, body)
		}
	}
	if _, _, warns, _ := Render(p, TargetSingBox); hasWarn(warns, "已跳过") {
		t.Errorf("sing-box has every condition: %+v", warns)
	}
}

// A condition the lists do not know, at any depth, takes the whole rule along.
func TestRuleSetListUnknownConditions(t *testing.T) {
	src, err := ParseRuleSetSource([]byte(`{"version":3,"rules":[
		{"type":"logical","mode":"and","rules":[{"domain":"a.example"},{"process_name":"x"}]},
		{"port":25,"network":["tcp","udp"]},
		{"port":26,"network_type":"wifi"},
		{"type":"logical","mode":"or","rules":[{"domain":"b.example"},{"port_range":"1:2"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if b, n, _ := RuleSetList(src, "clash", false); n != 3 || !strings.HasSuffix(string(b), "已跳过\nDOMAIN,b.example\nDST-PORT,1-2\n") {
		t.Fatalf("%d %s", n, b)
	}
}

// No list format and no client gets a bare address: mihomo refuses the config.
func TestBareAddress(t *testing.T) {
	w := &warner{}
	r := Rule{Match: model.RuleMatch{IPCIDR: []string{"1.2.3.4", "2001:db8::1"}}}
	if l := strings.Join(surgeLines(r, "DIRECT", clashAtom, w, "Clash"), "|"); l != "IP-CIDR,1.2.3.4/32,DIRECT,no-resolve|IP-CIDR6,2001:db8::1/128,DIRECT,no-resolve" {
		t.Fatal(l)
	}
}

// Quantumult X has no Hysteria2 and no ShadowTLS, Shadowrocket's node list no
// ShadowTLS: nothing that loses all its nodes there may become direct.
func TestUnsupportedNodesNeverDirect(t *testing.T) {
	p := testProfile()
	for i := range p.Proxies {
		p.Proxies[i].NodeID = int64(11 + i)
	}
	stls := p.Proxies[3]
	p.External[0].Proxies = []Proxy{{Name: "ext", NodeID: 21, ExtID: 7, Outbound: stls.Outbound, Wrapper: stls.Wrapper}}
	p.Proxies[2].Link = "" // 大阪 has nothing for Shadowrocket either
	p.Groups = []CustomGroup{
		{ID: 1, Name: "AI", Kind: model.GroupKindURLTest, Members: []string{"node:13"}},
		{ID: 2, Name: "备用", Kind: model.GroupKindFallback, Members: []string{"node:13", "direct"}},
		{ID: 3, Name: "直连优先", Kind: model.GroupKindSelect, Members: []string{"direct", "node:13"}},
		{ID: 4, Name: "别人的", Kind: model.GroupKindSelect, Members: []string{"server:99", "direct", "proxy"}},
	}
	p.Rules = []Rule{
		{Layer: LayerProfile, Match: model.RuleMatch{DomainSuffix: []string{"y.example"}}, Target: ServerTarget(2)},
		{Layer: LayerProfile, Match: model.RuleMatch{DomainSuffix: []string{"z.example"}}, Target: GroupTarget(1)},
	}
	for target, want := range map[string][]string{
		TargetQuanX: {"static = AI, 自动选择\n", "static = 大阪, 节点选择\n", "static = 机场A, 自动选择\n",
			"available = 备用, 自动选择, direct\n", "static = 直连优先, direct\n", "static = 别人的, 节点选择, direct\n"},
		TargetShadowrocket: {"AI = select,自动选择\n", "大阪 = select,节点选择\n", "机场A = select,自动选择\n",
			"备用 = fallback,自动选择,DIRECT,", "直连优先 = select,DIRECT\n", "别人的 = select,节点选择,DIRECT\n"},
	} {
		body, _, warns, err := Render(p, target)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range want {
			if !strings.Contains(string(body), l) {
				t.Errorf("%s: no %q\n%s", target, l, body)
			}
		}
		for _, m := range []string{"「大阪」在这份订阅里没有可用节点，改走「节点选择」", "「机场A」在这份订阅里没有可用节点", "「AI」在这份订阅里没有可用节点，改走「自动选择」", "「备用」里排在直连前面"} {
			if !hasWarn(warns, m) {
				t.Errorf("%s: no warning %q: %+v", target, m, warns)
			}
		}
		if hasWarn(warns, "「直连优先」") {
			t.Errorf("%s: 直连 first was the user's choice: %+v", target, warns)
		}
	}
	renderClashDoc(t, p) // no loops, no unknown members

	// nothing usable at all
	p.Proxies, p.Groups = p.Proxies[2:], nil
	body, _, warns, _ := Render(p, TargetQuanX)
	if !strings.Contains(string(body), "static = 自动选择, reject\n") || !hasWarn(warns, "要走代理的网站会打不开") {
		t.Errorf("%+v\n%s", warns, body)
	}
}

// sing-box: a group that only blocks blocks, and without any node the proxied
// sites are blocked while DNS and the rule sets still work.
func TestSingBoxBlockGroup(t *testing.T) {
	p := Profile{Name: "x", Final: OutProxy, GeositeURL: "https://example.com/geosite-{name}.srs",
		Groups: []CustomGroup{{ID: 1, Name: "block", Kind: model.GroupKindSelect, Members: []string{"block"}}},
		Rules:  []Rule{{Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: GroupTarget(1)}}}
	body, _, _, err := Render(p, TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		DNS struct {
			Final string `json:"final"`
		} `json:"dns"`
		Outbounds []struct {
			Type, Tag string
			Outbounds []string
		} `json:"outbounds"`
		Route struct {
			RuleSet []map[string]any `json:"rule_set"`
		} `json:"route"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, o := range cfg.Outbounds {
		if o.Tag == "block" || o.Tag == GroupAuto {
			n++
			if o.Type != "selector" || !slices.Equal(o.Outbounds, []string{"block 2"}) {
				t.Errorf("%+v", o)
			}
		}
		if o.Tag == "block 2" && o.Type != "block" {
			t.Errorf("%+v", o)
		}
	}
	if n != 2 || cfg.DNS.Final != "dns-local" || cfg.Route.RuleSet[0]["download_detour"] != "direct" {
		t.Errorf("%s", body)
	}
	singBoxCheck(t, body)
}

// 拦截 in a group with other members, for sing-box: a 手动选择 group keeps it
// (first = the default, as in the other clients), a urltest drops it without
// putting a proxy in front of the 直连 that followed.
func TestSingBoxBlockMember(t *testing.T) {
	p := testProfile()
	p.Groups = []CustomGroup{
		{ID: 1, Name: "广告", Kind: model.GroupKindSelect, Members: []string{"block", "direct"}},
		{ID: 2, Name: "游戏", Kind: model.GroupKindSelect, Members: []string{"block", "auto"}},
		{ID: 3, Name: "测速", Kind: model.GroupKindURLTest, Members: []string{"block", "direct"}},
		{ID: 4, Name: "缺节点", Kind: model.GroupKindURLTest, Members: []string{"block", "server:99", "direct"}},
	}
	body, _, warns, err := Render(p, TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Outbounds []struct {
			Type, Tag, Default string
			Outbounds          []string
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range cfg.Outbounds {
		got[o.Tag] = o.Type + " " + strings.Join(o.Outbounds, ",") + " " + o.Default
	}
	for tag, want := range map[string]string{"广告": "selector block,direct block", "游戏": "selector block,自动选择 block",
		"测速": "urltest direct ", "缺节点": "urltest 自动选择,direct ", "block": "block  "} {
		if got[tag] != want {
			t.Errorf("%s: %q, want %q", tag, got[tag], want)
		}
	}
	for name, want := range map[string]bool{"「广告」": false, "「游戏」": false, "自动测速分组里不能放「拦截 REJECT」，已从分组「测速」": true, "「测速」里排在直连前面": false, "「缺节点」里排在直连前面": true} {
		if hasWarn(warns, name) != want {
			t.Errorf("warning %q = %v: %+v", name, !want, warns)
		}
	}
	singBoxCheck(t, body)
}

// Separators of the clients' formats in names.
func TestServerNamesClientSafe(t *testing.T) {
	for name, want := range map[string]string{
		"US, 1=2": "US  1 2", "#1 东京": "1 东京", "[HK]": "HK]", "; // x": "x", "a\nb c": "a b c",
		",": "服务器 1", "Direct": "服务器 1", "proxy": "服务器 1", "机场A": "服务器 1", "n1": "服务器 1", "东京": "东京",
	} {
		p := testProfile()
		p.Proxies = p.Proxies[:1]
		p.Proxies[0].ServerName, p.Proxies[0].Name = name, "n1"
		doc, _ := renderClashDoc(t, p)
		if !slices.Contains(doc.Rules, "DOMAIN-SUFFIX,openai.com,"+want) {
			t.Errorf("%q: %q", name, doc.Rules[0])
		}
		for target, l := range map[string]string{TargetShadowrocket: "\n" + want + " = select,n1\n", TargetQuanX: "\nstatic = " + want + ", n1\n"} {
			if b, _, _, err := Render(p, target); err != nil || !strings.Contains(string(b), l) {
				t.Errorf("%s %q: no %q\n%s", target, name, l, b)
			}
		}
	}
	// nodes and external subscriptions
	p := testProfile()
	p.Proxies[0].Name, p.Proxies[1].Name, p.External[0].Name = "direct", "a,\vb=c", "reject"
	body, _, _, err := Render(p, TargetQuanX)
	if err != nil || !strings.Contains(string(body), "tag=direct 2\n") || !strings.Contains(string(body), "tag=a  b c\n") || !strings.Contains(string(body), "static = 外部订阅 7, HK 01\n") {
		t.Errorf("%v\n%s", err, body)
	}
	if body, _, _, err = Render(p, TargetSingBox); err != nil {
		t.Fatal(err)
	}
	singBoxCheck(t, body) // "direct" twice would be refused
}
