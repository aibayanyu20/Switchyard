package subscribe

// v0.17 自定义分组 rendering.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"switchyard/internal/model"
)

func ssOut(server string) []byte {
	return []byte(`{"type":"shadowsocks","server":"` + server + `","server_port":8388,"method":"aes-256-gcm","password":"p"}`)
}

// groupsProfile is testProfile with node ids, more external nodes and a
// set of custom groups covering every kind and member form.
func groupsProfile() Profile {
	p := testProfile()
	for i := range p.Proxies {
		p.Proxies[i].NodeID = int64(11 + i)
	}
	ext := &p.External[0]
	ext.Proxies = []Proxy{
		{Name: "HK 01", NodeID: 21, ExtID: 7, Outbound: ssOut("hk.example.net"), Link: "ss://YWVzLTI1Ni1nY206cA@hk.example.net:8388#HK"},
		{Name: "US 01", NodeID: 22, ExtID: 7, Outbound: ssOut("us1.example.net"), Link: "ss://YWVzLTI1Ni1nY206cA@us1.example.net:8388#US"},
		{Name: "美国 家宽", NodeID: 23, ExtID: 7, Outbound: ssOut("us2.example.net"), Link: "ss://YWVzLTI1Ni1nY206cA@us2.example.net:8388#US"},
		{Name: "us-02", NodeID: 24, ExtID: 7, Outbound: ssOut("us3.example.net"), Link: "ss://YWVzLTI1Ni1nY206cA@us3.example.net:8388#US"},
		{Name: "AI", NodeID: 25, ExtID: 7, Outbound: ssOut("ai.example.net"), Link: "ss://YWVzLTI1Ni1nY206cA@ai.example.net:8388#AI"},
	}
	p.Groups = []CustomGroup{
		{ID: 1, Name: "AI", Kind: model.GroupKindSelect, Members: []string{"proxy", "server:1", "node:21", "server:1"}},
		{ID: 2, Name: "美国", Kind: model.GroupKindURLTest, Include: []string{"US", "美国"}, Exclude: []string{"家宽"}},
		{ID: 3, Name: "故障转移", Kind: model.GroupKindFallback, Members: []string{"server:2", "ext:7", "direct"}},
		{ID: 4, Name: "均衡", Kind: model.GroupKindLoadBalance, Members: []string{"group:2", "server:1", "block"}},
		{ID: 5, Name: "空", Kind: model.GroupKindSelect, Members: []string{"server:99", "node:999", "ext:99", "group:77"}},
		{ID: 6, Name: "东京", Kind: model.GroupKindSelect, Members: []string{"group:1", "auto"}},
	}
	// group targets: a known one and a deleted one
	p.Rules = append([]Rule{
		{Layer: LayerProfile, Index: 0, Match: model.RuleMatch{DomainSuffix: []string{"claude.ai"}}, Target: GroupTarget(1)},
		{Layer: LayerProfile, Index: 1, Match: model.RuleMatch{DomainSuffix: []string{"us.example"}}, Target: GroupTarget(2)},
		{Layer: LayerProfile, Index: 2, Match: model.RuleMatch{DomainSuffix: []string{"gone.example"}}, Target: GroupTarget(42)},
	}, p.Rules...)
	p.Final = GroupTarget(3)
	return p
}

type clashDoc struct {
	Proxies []map[string]any `yaml:"proxies"`
	Groups  []struct {
		Name      string   `yaml:"name"`
		Type      string   `yaml:"type"`
		Proxies   []string `yaml:"proxies"`
		URL       string   `yaml:"url"`
		Interval  int      `yaml:"interval"`
		Tolerance int      `yaml:"tolerance"`
		Strategy  string   `yaml:"strategy"`
	} `yaml:"proxy-groups"`
	Rules []string `yaml:"rules"`
}

func renderClashDoc(t *testing.T, p Profile) (clashDoc, []Warning) {
	t.Helper()
	body, _, warns, err := Render(p, TargetClash)
	if err != nil {
		t.Fatal(err)
	}
	var doc clashDoc
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("yaml: %v\n%s", err, body)
	}
	checkClashRefs(t, doc, string(body))
	return doc, warns
}

// checkClashRefs: names are unique among proxies and groups, every group
// member and rule policy exists, and the group graph has no loop (mihomo
// refuses loops).
func checkClashRefs(t *testing.T, doc clashDoc, body string) {
	t.Helper()
	names := map[string]bool{"DIRECT": true, "REJECT": true, "REJECT-DROP": true}
	for _, p := range doc.Proxies {
		n, _ := p["name"].(string)
		if names[n] {
			t.Fatalf("duplicate name %q\n%s", n, body)
		}
		names[n] = true
	}
	kids := map[string][]string{}
	for _, g := range doc.Groups {
		if names[g.Name] {
			t.Fatalf("duplicate name %q\n%s", g.Name, body)
		}
		names[g.Name] = true
	}
	for _, g := range doc.Groups {
		if len(g.Proxies) == 0 {
			t.Fatalf("group %q without members", g.Name)
		}
		if !slices.Contains([]string{"select", "url-test", "fallback", "load-balance"}, g.Type) {
			t.Fatalf("group %q type %q", g.Name, g.Type)
		}
		for _, m := range g.Proxies {
			if !names[m] {
				t.Fatalf("group %q: unknown member %q\n%s", g.Name, m, body)
			}
			kids[g.Name] = append(kids[g.Name], m)
		}
	}
	for _, r := range doc.Rules {
		parts := strings.Split(r, ",")
		pol := parts[len(parts)-1]
		if pol == "no-resolve" {
			pol = parts[len(parts)-2]
		}
		if !names[pol] {
			t.Fatalf("rule %q: unknown policy %q", r, pol)
		}
	}
	state := map[string]int{}
	var visit func(n string)
	visit = func(n string) {
		state[n] = 1
		for _, k := range kids[n] {
			if state[k] == 1 {
				t.Fatalf("loop through %q and %q\n%s", n, k, body)
			}
			if state[k] == 0 {
				visit(k)
			}
		}
		state[n] = 2
	}
	for _, g := range doc.Groups {
		if state[g.Name] == 0 {
			visit(g.Name)
		}
	}
}

func TestCustomGroupsClash(t *testing.T) {
	doc, warns := renderClashDoc(t, groupsProfile())
	var order []string
	byName := map[string]int{}
	for i, g := range doc.Groups {
		order = append(order, g.Name)
		byName[g.Name] = i
	}
	want := []string{GroupSelect, GroupAuto, "AI", "美国", "故障转移", "均衡", "空", "东京", "服务器 1", "机场A"}
	if !slices.Equal(order, want) {
		t.Fatalf("group order %q, want %q", order, want)
	}
	g := func(n string) []string { return doc.Groups[byName[n]].Proxies }
	// the proxy named like a custom group is renamed
	if !slices.Contains(g("机场A"), "AI 2") || slices.Contains(g("机场A"), "AI") {
		t.Fatalf("proxy not renamed: %q", g("机场A"))
	}
	if got := g("AI"); !slices.Equal(got, []string{GroupSelect, "东京 · Trojan", "东京 · Reality", "HK 01"}) {
		t.Fatalf("AI members %q", got)
	}
	if got := g("美国"); !slices.Equal(got, []string{"US 01", "us-02"}) {
		t.Fatalf("美国 members %q", got)
	}
	if got := g("故障转移"); !slices.Equal(got, []string{"大阪 · Hy2", "大阪 · STLS", "HK 01", "US 01", "美国 家宽", "us-02", "AI 2", "DIRECT"}) {
		t.Fatalf("故障转移 members %q", got)
	}
	if got := g("均衡"); !slices.Equal(got, []string{"美国", "东京 · Trojan", "东京 · Reality", "REJECT"}) {
		t.Fatalf("均衡 members %q", got)
	}
	if got := g("空"); !slices.Equal(got, []string{GroupAuto}) {
		t.Fatalf("空 members %q", got)
	}
	if got := g("东京"); !slices.Equal(got, []string{"AI", GroupAuto}) {
		t.Fatalf("东京 members %q", got)
	}
	// 节点选择: 自动选择, the custom groups that do not lead back to it, …
	if got := g(GroupSelect); !slices.Equal(got[:6], []string{GroupAuto, "美国", "故障转移", "均衡", "空", "机场A"}) || slices.Contains(got, "AI") || slices.Contains(got, "东京") {
		t.Fatalf("节点选择 members %q", got)
	}
	ty := func(n string) (string, int, int, string) {
		x := doc.Groups[byName[n]]
		return x.Type, x.Interval, x.Tolerance, x.Strategy
	}
	if k, i, tol, _ := ty("美国"); k != "url-test" || i != 600 || tol != 50 {
		t.Fatal("url-test fields")
	}
	if k, i, tol, _ := ty("故障转移"); k != "fallback" || i != 600 || tol != 0 || doc.Groups[byName["故障转移"]].URL == "" {
		t.Fatal("fallback fields")
	}
	if k, i, _, st := ty("均衡"); k != "load-balance" || i != 600 || st != "consistent-hashing" {
		t.Fatal("load-balance fields")
	}
	for _, r := range []string{"DOMAIN-SUFFIX,claude.ai,AI", "DOMAIN-SUFFIX,us.example,美国", "DOMAIN-SUFFIX,gone.example," + GroupSelect,
		"DOMAIN-SUFFIX,openai.com,服务器 1", "MATCH,故障转移"} {
		if !slices.Contains(doc.Rules, r) {
			t.Fatalf("rule %q missing:\n%s", r, strings.Join(doc.Rules, "\n"))
		}
	}
	if !hasWarn(warns, "分组「空」在这份订阅里没有可用节点，改走「自动选择」") || !hasWarn(warns, "已删除的分组（group:42）") {
		t.Fatalf("warnings %+v", warns)
	}
	if hasWarn(warns, "分组「AI」在这份订阅里没有") {
		t.Fatal("non-empty group reported empty")
	}
}

// A custom group named like the server group of a rule target / an
// external subscription / a built-in: the automatic names move away.
func TestCustomGroupNameCollisions(t *testing.T) {
	p := testProfile()
	p.Groups = []CustomGroup{
		{ID: 1, Name: "机场A", Kind: "select", Members: []string{"ext:7"}},
		{ID: 2, Name: "东京", Kind: "select", Members: []string{"server:1"}},
		{ID: 3, Name: " DIRECT ", Kind: "select", Members: []string{"direct"}},
		{ID: 4, Name: "a,b=c", Kind: "bogus", Members: []string{"auto"}},
		{ID: 4, Name: "dup id", Kind: "select", Members: []string{"auto"}},
		{ID: 5, Name: "东京 · Trojan", Kind: "select", Members: []string{"server:1"}},
	}
	doc, warns := renderClashDoc(t, p)
	var names []string
	for _, g := range doc.Groups {
		names = append(names, g.Name)
	}
	want := []string{GroupSelect, GroupAuto, "机场A", "东京", "DIRECT 分组", "a b c", "东京 · Trojan", "服务器 1", "外部订阅 7"}
	if !slices.Equal(names, want) {
		t.Fatalf("groups %q, want %q", names, want)
	}
	if doc.Groups[5].Type != "select" {
		t.Fatal("unknown kind not select")
	}
	if !hasWarn(warns, "编号 4 重复") {
		t.Fatalf("warnings %+v", warns)
	}
	// the proxy named like group 5 is renamed, the rule to server:1 goes to its group
	if !slices.Contains(doc.Rules, "DOMAIN-SUFFIX,openai.com,服务器 1") || !slices.Contains(doc.Rules, "DOMAIN-SUFFIX,openai.com,外部订阅 7") {
		t.Fatalf("rules:\n%s", strings.Join(doc.Rules, "\n"))
	}
	if doc.Groups[6].Proxies[0] != "东京 · Trojan 2" {
		t.Fatalf("renamed proxy %q", doc.Groups[6].Proxies)
	}
}

// Loops slipping past validation are cut with a warning; nothing loops in
// the output.
func TestCustomGroupLoopsCut(t *testing.T) {
	p := testProfile()
	p.Groups = []CustomGroup{
		{ID: 1, Name: "A", Kind: "select", Members: []string{"group:2", "server:1"}},
		{ID: 2, Name: "B", Kind: "select", Members: []string{"group:1", "group:2"}},
	}
	doc, warns := renderClashDoc(t, p)
	if !hasWarn(warns, "分组「B」和「A」互相包含，已从「B」里去掉「A」") || !hasWarn(warns, "分组「B」不能包含它自己") {
		t.Fatalf("warnings %+v", warns)
	}
	for _, g := range doc.Groups {
		if g.Name == "B" && !slices.Equal(g.Proxies, []string{GroupAuto}) {
			t.Fatalf("B = %q", g.Proxies)
		}
	}
	for _, target := range []string{TargetSingBox, TargetShadowrocket, TargetQuanX} {
		if _, _, _, err := Render(p, target); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCustomGroupsSingBox(t *testing.T) {
	body, _, warns, err := Render(groupsProfile(), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Outbounds []struct {
			Type      string   `json:"type"`
			Tag       string   `json:"tag"`
			Outbounds []string `json:"outbounds"`
			Default   string   `json:"default"`
			Detour    string   `json:"detour"`
		} `json:"outbounds"`
		Route struct {
			Rules []map[string]any `json:"rules"`
			Final string           `json:"final"`
		} `json:"route"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for _, o := range cfg.Outbounds {
		if _, dup := tags[o.Tag]; dup {
			t.Fatalf("duplicate tag %q", o.Tag)
		}
		tags[o.Tag] = o.Type
	}
	for _, o := range cfg.Outbounds {
		for _, m := range o.Outbounds {
			if _, ok := tags[m]; !ok {
				t.Fatalf("%s: unknown member %q\n%s", o.Tag, m, body)
			}
		}
		if o.Default != "" && !slices.Contains(o.Outbounds, o.Default) {
			t.Fatalf("%s: default %q not a member", o.Tag, o.Default)
		}
		if _, ok := tags[o.Detour]; o.Detour != "" && !ok {
			t.Fatalf("%s: unknown detour %q", o.Tag, o.Detour)
		}
	}
	for _, r := range cfg.Route.Rules {
		if ob, ok := r["outbound"].(string); ok {
			if _, ok := tags[ob]; !ok {
				t.Fatalf("rule outbound %q unknown", ob)
			}
		}
	}
	if cfg.Route.Final != "故障转移" {
		t.Fatalf("final %q", cfg.Route.Final)
	}
	want := map[string]string{"AI": "selector", "美国": "urltest", "故障转移": "urltest", "均衡": "urltest", "空": "selector", "东京": "selector"}
	for n, ty := range want {
		if tags[n] != ty {
			t.Fatalf("%s: type %q, want %q", n, tags[n], ty)
		}
	}
	for _, o := range cfg.Outbounds {
		if o.Tag == "均衡" && !slices.Equal(o.Outbounds, []string{"美国", "东京 · Trojan", "东京 · Reality"}) {
			t.Fatalf("均衡 = %q (REJECT must be dropped)", o.Outbounds)
		}
		if o.Tag == "空" && !slices.Equal(o.Outbounds, []string{GroupAuto}) {
			t.Fatalf("空 = %q", o.Outbounds)
		}
	}
	for _, s := range []string{"sing-box 不支持「故障转移 / 负载均衡」，分组「故障转移」改为自动测速", "分组「均衡」改为自动测速", "不能放「拦截 REJECT」"} {
		if !hasWarn(warns, s) {
			t.Fatalf("missing warning %q: %+v", s, warns)
		}
	}
	singBoxCheck(t, body)
}

// singBoxCheck runs `sing-box check` when sing-box is installed.
func singBoxCheck(t *testing.T, body []byte) {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Log("sing-box not installed: structural checks only")
		return
	}
	f := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(f, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "check", "-c", f).CombinedOutput(); err != nil {
		t.Fatalf("sing-box check: %v\n%s\n%s", err, out, body)
	}
}

func TestCustomGroupsShadowrocketQuanX(t *testing.T) {
	body, _, warns, err := Render(groupsProfile(), TargetShadowrocket)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, want := range []string{
		"AI = select,节点选择,东京 · Trojan,东京 · Reality,HK 01\n",
		"美国 = url-test,US 01,us-02,url=https://www.gstatic.com/generate_204,interval=600,tolerance=50,timeout=5\n",
		"故障转移 = fallback,大阪 · Hy2,HK 01,US 01,美国 家宽,us-02,AI 2,DIRECT,url=https://www.gstatic.com/generate_204,interval=600,timeout=5\n",
		"均衡 = load-balance,美国,东京 · Trojan,东京 · Reality,REJECT,url=https://www.gstatic.com/generate_204,interval=600\n",
		"空 = select,自动选择\n",
		"节点选择 = select,自动选择,美国,故障转移,均衡,空,机场A,",
		"DOMAIN-SUFFIX,claude.ai,AI\n", "FINAL,故障转移\n",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("shadowrocket missing %q:\n%s", want, s)
		}
	}
	if !hasWarn(warns, "分组「空」在这份订阅里没有可用节点") {
		t.Fatalf("%+v", warns)
	}

	body, _, warns, err = Render(groupsProfile(), TargetQuanX)
	if err != nil {
		t.Fatal(err)
	}
	q := string(body)
	for _, want := range []string{
		"static = AI, 节点选择, 东京 · Trojan, 东京 · Reality, HK 01\n",
		"url-latency-benchmark = 美国, US 01, us-02, check-interval=600, tolerance=50\n",
		"available = 故障转移, HK 01, US 01, 美国 家宽, us-02, AI 2, direct, check-interval=600\n",
		"round-robin = 均衡, 美国, 东京 · Trojan, 东京 · Reality, reject, check-interval=600\n",
		"static = 空, 自动选择\n",
		"static = 东京, AI, 自动选择\n",
		"tag=单独写的规则 1, force-policy=AI,", "final, 故障转移\n",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("quanx missing %q:\n%s", want, q)
		}
	}
	if !hasWarn(warns, "分组「空」在这份订阅里没有可用节点") {
		t.Fatalf("%+v", warns)
	}
	// links carry nodes only
	_, _, warns, err = Render(groupsProfile(), TargetLinks)
	if err != nil || hasWarn(warns, "分组") {
		t.Fatalf("links: %v %+v", err, warns)
	}
}

// Without custom groups the output does not change (golden files of the
// other tests), and a profile whose groups all vanish still renders.
func TestCustomGroupsHelpers(t *testing.T) {
	for _, c := range []struct {
		s  string
		ok bool
	}{{"group:3", true}, {"group:0", false}, {"group:03", false}, {"group:x", false}} {
		if ValidTarget(c.s) != c.ok {
			t.Errorf("ValidTarget(%q) != %v", c.s, c.ok)
		}
	}
	for _, m := range []string{"proxy", "auto", "direct", "block", "server:1", "node:2", "ext:3", "group:4"} {
		if !ValidMember(m) {
			t.Errorf("member %q", m)
		}
	}
	for _, m := range []string{"drop", "", "node:0", "server:", "group:-1", "节点选择"} {
		if ValidMember(m) {
			t.Errorf("member %q accepted", m)
		}
	}
	if id, ok := GroupID(GroupTarget(12)); !ok || id != 12 {
		t.Fatal("GroupID")
	}
	if id, ok := NodeMemberID(NodeMember(5)); !ok || id != 5 {
		t.Fatal("NodeMemberID")
	}
	g := func(id int64, members ...string) model.ProfileGroup {
		return model.ProfileGroup{ID: id, Members: members}
	}
	if c := GroupCycle([]model.ProfileGroup{g(1, "group:2"), g(2, "group:3"), g(3)}); c != nil {
		t.Fatalf("acyclic: %v", c)
	}
	if c := GroupCycle([]model.ProfileGroup{g(1, "group:2"), g(2, "group:3"), g(3, "proxy", "group:1")}); !slices.Equal(c, []int64{1, 2, 3, 1}) {
		t.Fatalf("cycle %v", c)
	}
	if c := GroupCycle([]model.ProfileGroup{g(1, "group:1")}); !slices.Equal(c, []int64{1, 1}) {
		t.Fatalf("self %v", c)
	}
	for _, n := range []string{"节点选择", "自动选择", "direct", "Reject", "REJECT-DROP"} {
		if !ReservedGroupName(n) {
			t.Errorf("%q not reserved", n)
		}
	}
	// a subscriber without any node: nothing goes direct unasked
	p := Profile{Name: "x", Final: GroupTarget(1), Groups: []CustomGroup{{ID: 1, Name: "AI", Kind: "url-test", Members: []string{"server:1"}, Include: []string{"us"}}}}
	doc, warns := renderClashDoc(t, p)
	if doc.Rules[len(doc.Rules)-1] != "MATCH,AI" || !hasWarn(warns, "分组「AI」在这份订阅里没有可用节点") {
		t.Fatalf("%+v %+v", doc.Rules, warns)
	}
	if a := doc.Groups[1]; a.Name != GroupAuto || a.Type != "select" || !slices.Equal(a.Proxies, []string{"REJECT"}) || !hasWarn(warns, "这份订阅里没有可用节点") {
		t.Fatalf("自动选择 %+v %+v", a, warns)
	}
	body, _, _, err := Render(p, TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	singBoxCheck(t, body)
}

// v0.17: names the clients reserve are renamed, a wrapper tag never takes a
// group name, and no Shadowrocket [Proxy Group] line starts a comment or a
// section.
func TestCustomGroupNamesClientSafe(t *testing.T) {
	for _, n := range []string{"PASS", "compatible", "Proxy", "REJECT-TINYGIF"} {
		if !ReservedGroupName(n) {
			t.Errorf("%q not reserved", n)
		}
	}
	p := testProfile()
	p.External[0].Name = "; 机场A"
	p.Groups = []CustomGroup{
		{ID: 1, Name: "PASS", Kind: "select", Members: []string{"server:1"}},
		{ID: 2, Name: "COMPATIBLE", Kind: "select", Members: []string{"server:1"}},
		{ID: 3, Name: "大阪 · STLS (stls)", Kind: "select", Members: []string{"server:2"}},
		{ID: 4, Name: "#1 美国", Kind: "select", Members: []string{"auto"}},
		{ID: 5, Name: "[HK] // ;x", Kind: "select", Members: []string{"auto"}},
		{ID: 6, Name: "//", Kind: "select", Members: []string{"auto"}},
	}
	p.Rules = append([]Rule{{Layer: LayerProfile, Match: model.RuleMatch{DomainSuffix: []string{"a.example"}}, Target: GroupTarget(4)}}, p.Rules...)
	doc, _ := renderClashDoc(t, p)
	var names []string
	for _, g := range doc.Groups {
		names = append(names, g.Name)
	}
	want := []string{GroupSelect, GroupAuto, "PASS 分组", "COMPATIBLE 分组", "大阪 · STLS (stls)", "1 美国", "HK] // ;x", "分组 6", "东京", "机场A"}
	if !slices.Equal(names, want) {
		t.Fatalf("groups %q, want %q", names, want)
	}
	if !slices.Contains(doc.Rules, "DOMAIN-SUFFIX,a.example,1 美国") {
		t.Fatalf("rules:\n%s", strings.Join(doc.Rules, "\n"))
	}

	body, _, _, err := Render(p, TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Outbounds []struct {
			Type   string `json:"type"`
			Tag    string `json:"tag"`
			Detour string `json:"detour"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for _, o := range cfg.Outbounds {
		if _, dup := tags[o.Tag]; dup {
			t.Fatalf("duplicate tag %q\n%s", o.Tag, body)
		}
		tags[o.Tag] = o.Type
	}
	if tags["大阪 · STLS (stls)"] != "selector" || tags["大阪 · STLS (stls) 2"] != "shadowtls" {
		t.Fatalf("tags %v", tags)
	}
	for _, o := range cfg.Outbounds {
		if o.Tag == "大阪 · STLS" && o.Detour != "大阪 · STLS (stls) 2" {
			t.Fatalf("detour %q", o.Detour)
		}
	}
	singBoxCheck(t, body)

	body, _, _, err = Render(p, TargetShadowrocket)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	sec := s[strings.Index(s, "[Proxy Group]\n")+len("[Proxy Group]\n"):]
	sec = sec[:strings.Index(sec, "\n[")]
	for _, l := range strings.Split(strings.TrimSpace(sec), "\n") {
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";") || strings.HasPrefix(l, "[") || strings.HasPrefix(l, "//") {
			t.Fatalf("bad [Proxy Group] line %q", l)
		}
	}
	if !strings.Contains(sec, "1 美国 = select,") || !strings.Contains(sec, "机场A = select,") {
		t.Fatalf("[Proxy Group]:\n%s", sec)
	}
}

func TestKeywordInWholeEnglishWords(t *testing.T) {
	cases := []struct {
		name, k string
		want    bool
	}{
		{"🇺🇸 us 01", "us", true},
		{"lisa-us-600g", "us", true},
		{"us01", "us", true},
		{"us", "us", true},
		{"russia 01", "us", false},
		{"australia", "us", false},
		{"cyprus-us", "us", true}, // a later occurrence counts
		{"la 02", "la", true},
		{"thailand", "la", false},
		{"united states", "united states", true},
		{"美国洛杉矶", "洛杉矶", true},
		{"香港01", "香港", true},
		{"节点 1", "1", true},
		{"x", "", false},
	}
	for _, c := range cases {
		if got := model.KeywordIn(c.name, c.k); got != c.want {
			t.Errorf("keywordIn(%q, %q) = %v, want %v", c.name, c.k, got, c.want)
		}
	}
}
