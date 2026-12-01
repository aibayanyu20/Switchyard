package api

// v0.17 自定义分组: validation of a rule profile's groups and the groups in
// a real subscription.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/subscribe"
)

// groupRefs creates a server, an external subscription with two nodes and
// returns their ids and the node ids.
func groupRefs(t *testing.T, e *testEnv) (serverID, extID int64, nodes []int64) {
	t.Helper()
	ctx := context.Background()
	rl, err := e.st.CreateRelay(ctx, model.Relay{Name: "东京", Host: "203.0.113.7", SSHPort: 22, SSHUser: "root",
		AuthType: model.RelayAuthPassword, HostKeyFingerprint: "SHA256:x", ListenPort: 34127,
		Key: "c2VjcmV0LXBzay0xNmJ5dA==", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	x, err := e.st.SaveExternalSub(ctx, model.ExternalSub{Name: "机场A", URLSealed: []byte{1}, IntervalMin: 720, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ss := func(h string) json.RawMessage {
		return json.RawMessage(`{"type":"shadowsocks","server":"` + h + `","server_port":8388,"method":"aes-256-gcm","password":"p"}`)
	}
	if _, err := e.st.ApplyExtRefresh(ctx, x.ID, model.ExtRefresh{Nodes: []model.ExtNode{
		{Key: "a", Name: "US 01", Outbound: ss("us1.example.net")}, {Key: "b", Name: "HK 01", Outbound: ss("hk1.example.net")}}}); err != nil {
		t.Fatal(err)
	}
	all, _ := e.st.ListNodes(ctx)
	for _, n := range all {
		if n.ExtSubID != nil && *n.ExtSubID == x.ID {
			nodes = append(nodes, n.ID)
		}
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes %v", nodes)
	}
	return rl.ID, x.ID, nodes
}

func TestRuleProfileGroupsValidation(t *testing.T) {
	e := newAuthedEnv(t)
	srvID, extID, nodes := groupRefs(t, e)
	type G = map[string]any
	body := func(groups []G, final string, rules ...map[string]any) map[string]any {
		if rules == nil {
			rules = []map[string]any{}
		}
		return map[string]any{"name": "方案", "inheritGlobal": false, "finalTarget": final, "rules": rules, "groups": groups}
	}
	bad := func(b map[string]any, want ...string) {
		t.Helper()
		r := e.mustStatus(e.do("POST", "/api/rule-profiles", b), 400)
		var eb errorBody
		r.json(t, &eb)
		all := strings.Join(eb.Problems, "\n")
		for _, w := range want {
			if !strings.Contains(all, w) {
				t.Fatalf("problem %q missing in:\n%s", w, all)
			}
		}
	}
	ok := G{"id": 1, "name": "AI", "kind": "select", "members": []string{"proxy"}}
	bad(body([]G{{"id": 1, "name": "", "kind": "select", "members": []string{"proxy"}}}, ""), "分组 #1：名称不能为空，最多 40 个字符")
	bad(body([]G{{"id": 1, "name": strings.Repeat("长", 41), "kind": "select", "members": []string{"proxy"}}}, ""), "最多 40 个字符")
	bad(body([]G{{"id": 1, "name": "a,b", "kind": "select", "members": []string{"proxy"}}}, ""), "分组 #1「a,b」：名称不能包含逗号、等号或换行")
	bad(body([]G{{"id": 1, "name": "x=y", "kind": "select", "members": []string{"proxy"}}}, ""), "名称不能包含逗号、等号或换行")
	for _, n := range []string{"节点选择", "自动选择", "DIRECT", "reject", "REJECT-DROP", "PASS", "compatible", "Proxy", "REJECT-TINYGIF"} {
		bad(body([]G{{"id": 1, "name": n, "kind": "select", "members": []string{"proxy"}}}, ""), "客户端内置的名字")
	}
	bad(body([]G{ok, {"id": 2, "name": " AI ", "kind": "select", "members": []string{"proxy"}}}, ""), "分组 #2「AI」：名称和其他分组重复")
	bad(body([]G{{"id": 1, "name": "x", "kind": "random", "members": []string{"proxy"}}}, ""), "类型 \"random\" 无效")
	bad(body([]G{ok, {"id": 1, "name": "y", "kind": "select", "members": []string{"proxy"}}}, ""), "编号 1 重复")
	bad(body([]G{{"id": -1, "name": "x", "kind": "select", "members": []string{"proxy"}}}, ""), "编号无效")
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{" ", ""}, "include": []string{"  "}}}, ""), "分组至少要有一个成员或一个名字关键词")
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{"drop"}}}, ""), "成员 \"drop\" 无效")
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{"server:999", "ext:999", "node:999", "group:9"}}}, ""),
		"成员不存在（group:9）")
	// v0.17: names Shadowrocket would read as a comment / section header
	for _, n := range []string{"#1 美国", " ;x", "[HK]", "//y"} {
		bad(body([]G{{"id": 1, "name": n, "kind": "select", "members": []string{"proxy"}}}, ""), "名称不能以 # ; [ 或 // 开头")
	}
	// v0.17: ids are bounded, so numbering a new group cannot overflow
	bad(body([]G{
		{"id": int64(math.MaxInt64), "name": "a", "kind": "select", "members": []string{"proxy"}},
		{"id": 0, "name": "b", "kind": "select", "members": []string{"proxy"}},
	}, ""), "分组 #1「a」：编号无效")
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{"group:1"}}}, ""), "分组不能包含它自己")
	bad(body([]G{
		{"id": 1, "name": "A", "kind": "select", "members": []string{"group:2"}},
		{"id": 2, "name": "B", "kind": "select", "members": []string{"group:3"}},
		{"id": 3, "name": "C", "kind": "select", "members": []string{"group:1", "proxy"}},
	}, ""), "分组之间不能互相包含（A → B → C → A）")
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprint("k", i)
	}
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "include": many}}, ""), "名字关键词最多 20 个")
	bad(body([]G{{"id": 1, "name": "x", "kind": "select", "exclude": []string{strings.Repeat("k", 41)}, "members": []string{"auto"}}}, ""), "名字关键词最多 40 个字符")
	var fifty []G
	for i := 1; i <= 51; i++ {
		fifty = append(fifty, G{"id": i, "name": fmt.Sprint("g", i), "kind": "select", "members": []string{"proxy"}})
	}
	bad(body(fifty, ""), "最多 50 个分组")
	// group targets must be submitted groups
	bad(body([]G{ok}, "group:2"), "兜底：出口指向的分组不存在")
	bad(body([]G{ok}, "", map[string]any{"enabled": true, "match": map[string]any{"domainSuffix": []string{"a.com"}}, "target": "group:5"}),
		"规则 #1：出口指向的分组不存在")
	bad(body(nil, "group:1"), "出口指向的分组不存在")

	// valid: ids assigned to new groups, lists trimmed / deduped, never null
	valid := body([]G{
		{"id": 3, "name": " AI ", "kind": "select", "members": []string{"proxy", fmt.Sprint("server:", srvID), " proxy ", fmt.Sprint("node:", nodes[0])}},
		{"id": 0, "name": "美国", "kind": "url-test", "include": []string{" US ", "美国", "US", ""}, "exclude": nil},
		{"id": 0, "name": "全部", "kind": "fallback", "members": []string{fmt.Sprint("ext:", extID), "group:3", "direct", "block"}},
		{"name": "均衡", "kind": "load-balance", "members": []string{"auto"}},
	}, "group:3", map[string]any{"enabled": true, "match": map[string]any{"domainSuffix": []string{"claude.ai"}}, "target": "group:3"})
	var got model.RuleProfile
	e.mustStatus(e.do("POST", "/api/rule-profiles", valid), 201).json(t, &got)
	if len(got.Groups) != 4 || got.Groups[0].ID != 3 || got.Groups[1].ID != 4 || got.Groups[2].ID != 5 || got.Groups[3].ID != 6 {
		t.Fatalf("ids: %+v", got.Groups)
	}
	if g := got.Groups[0]; g.Name != "AI" || !slices.Equal(g.Members, []string{"proxy", fmt.Sprint("server:", srvID), fmt.Sprint("node:", nodes[0])}) {
		t.Fatalf("group 0: %+v", g)
	}
	if g := got.Groups[1]; !slices.Equal(g.Include, []string{"US", "美国"}) || g.Members == nil || g.Exclude == nil {
		t.Fatalf("group 1: %+v", g)
	}
	if got.FinalTarget != "group:3" || got.Rules[0].Target != "group:3" {
		t.Fatalf("%+v", got)
	}
	// served JSON: groups and their lists are arrays
	raw := string(e.mustStatus(e.do("GET", "/api/rule-profiles", nil), 200).body)
	if !strings.Contains(raw, `"groups":[{"id":3,"name":"AI","kind":"select","members":["proxy"`) {
		t.Fatalf("list: %s", raw)
	}
	var listed []struct {
		Groups []map[string]any `json:"groups"`
	}
	if err := json.Unmarshal([]byte(raw), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("list: %v %s", err, raw)
	}
	for _, g := range listed[0].Groups {
		for _, k := range []string{"members", "include", "exclude"} {
			if _, ok := g[k].([]any); !ok {
				t.Fatalf("%s of %v is not an array: %s", k, g["name"], raw)
			}
		}
	}
	// PUT replaces the whole list; a profile without groups has []
	upd := body([]G{{"id": 6, "name": "均衡", "kind": "load-balance", "members": []string{"auto"}}}, "")
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/rule-profiles/%d", got.ID), upd), 200).json(t, &got)
	if len(got.Groups) != 1 || got.Groups[0].ID != 6 {
		t.Fatalf("after put: %+v", got.Groups)
	}
	var other map[string]any
	e.mustStatus(e.do("POST", "/api/rule-profiles", map[string]any{"name": "空方案"}), 201).json(t, &other)
	if gs, ok := other["groups"].([]any); !ok || len(gs) != 0 {
		t.Fatalf("groups of a profile without any: %#v", other["groups"])
	}
	// deleting a referenced node is not blocked by a group (the member vanishes at render)
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/rule-profiles/%d", got.ID), body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{fmt.Sprint("ext:", extID)}}}, "")), 200)
	e.mustStatus(e.do("DELETE", fmt.Sprintf("/api/external-subs/%d", extID), nil), 200)
	// v0.17: and the profile still saves with the stale member (and with
	// members deleted before they were added); they vanish at render
	stale := body([]G{{"id": 1, "name": "x", "kind": "select", "members": []string{fmt.Sprint("ext:", extID), "server:999", "node:999", "auto"}}}, "")
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/rule-profiles/%d", got.ID), stale), 200).json(t, &got)
	if !slices.Equal(got.Groups[0].Members, []string{fmt.Sprint("ext:", extID), "server:999", "node:999", "auto"}) {
		t.Fatalf("stale members: %+v", got.Groups[0])
	}

	// external group mappings never take a group target
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/external-subs/%d/groups", extID), map[string]any{"targets": map[string]string{"Proxy": "group:1"}}), 400)
}

// The groups in a real subscription: own-server nodes (node:<id> of the
// server's node), whole servers, external nodes, 按名字自动加入.
func TestSubscriptionCustomGroups(t *testing.T) {
	e := newAuthedEnv(t)
	ex := &v10Exec{}
	e.srv.dialer = &v10Dialer{ex: ex}
	ctx := context.Background()
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}, {"catalogId": "hysteria2", "port": tcpPort}}})
	var jj jobJSON
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/servers/%d/deploy", srv.ID), map[string]any{
		"credentials": map[string]string{"password": "ssh-pw-123"}, "binarySource": "remote", "saveCredentials": true}), 202).json(t, &jj)
	if job := e.waitJob(jj.Job.ID); job.Status != relay.JobSucceeded {
		t.Fatalf("deploy %+v", job)
	}
	var sub subscriberView
	e.mustStatus(e.do("POST", "/api/subscribers", map[string]any{"name": "alice"}), 201).json(t, &sub)
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
	x, err := e.st.SaveExternalSub(ctx, model.ExternalSub{Name: "机场A", URLSealed: []byte{1}, IntervalMin: 720, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ss := func(h string) json.RawMessage {
		return json.RawMessage(`{"type":"shadowsocks","server":"` + h + `","server_port":8388,"method":"aes-256-gcm","password":"p"}`)
	}
	if _, err := e.st.ApplyExtRefresh(ctx, x.ID, model.ExtRefresh{Nodes: []model.ExtNode{
		{Key: "a", Name: "US 01", Outbound: ss("us1.example.net")}, {Key: "b", Name: "HK 01", Outbound: ss("hk1.example.net")}}}); err != nil {
		t.Fatal(err)
	}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/subscribers/%d", sub.ID), map[string]any{"includeExternal": true}), 200)
	waitFor(t, "idle", func() bool { return e.srv.jobs.Active(srv.ID) == "" })
	nodes, _ := e.st.ListNodes(ctx)
	var ownNode model.Node
	var hk int64
	for _, n := range nodes {
		if n.ServerID != nil && *n.ServerID == srv.ID && strings.Contains(strings.ToLower(n.Name), "hy") {
			ownNode = n
		}
		if n.Name == "HK 01" {
			hk = n.ID
		}
	}
	if ownNode.ID == 0 || hk == 0 {
		t.Fatalf("nodes %+v", nodes)
	}
	prof, err := e.st.GetRuleProfile(ctx, *sub.RuleProfileID)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": prof.Name, "inheritGlobal": prof.InheritGlobal, "finalTarget": "group:2", "rules": []map[string]any{
		{"enabled": true, "match": map[string]any{"domainSuffix": []string{"claude.ai"}}, "target": "group:1"}},
		"groups": []map[string]any{
			{"id": 1, "name": "AI", "kind": "select", "members": []string{subscribe.NodeMember(ownNode.ID), subscribe.NodeMember(hk), "proxy"}},
			{"id": 2, "name": "兜底", "kind": "url-test", "members": []string{subscribe.ServerTarget(srv.ID), "group:3"}},
			{"id": 3, "name": "美国", "kind": "fallback", "include": []string{"us"}},
			{"id": 4, "name": "整个机场", "kind": "select", "members": []string{subscribe.ExtTarget(x.ID)}},
		}}
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/rule-profiles/%d", prof.ID), body), 200)

	subTS := httptest.NewServer(e.srv.SubHandler())
	defer subTS.Close()
	res, err := http.Get(subTS.URL + "/sub/" + sub.Token + "/clash")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	var doc struct {
		Groups []struct {
			Name    string   `yaml:"name"`
			Type    string   `yaml:"type"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	g := map[string][]string{}
	var order []string
	for _, x := range doc.Groups {
		g[x.Name] = x.Proxies
		order = append(order, x.Name)
	}
	if !slices.Equal(order[:6], []string{subscribe.GroupSelect, subscribe.GroupAuto, "AI", "兜底", "美国", "整个机场"}) {
		t.Fatalf("order %q\n%s", order, b)
	}
	if !slices.Equal(g["AI"], []string{ownNode.Name, "HK 01", subscribe.GroupSelect}) {
		t.Fatalf("AI %q\n%s", g["AI"], b)
	}
	if len(g["兜底"]) != 3 || g["兜底"][2] != "美国" {
		t.Fatalf("兜底 %q", g["兜底"])
	}
	if !slices.Equal(g["美国"], []string{"US 01"}) || !slices.Equal(g["整个机场"], []string{"US 01", "HK 01"}) {
		t.Fatalf("美国 %q 整个机场 %q", g["美国"], g["整个机场"])
	}
	if !slices.Contains(doc.Rules, "DOMAIN-SUFFIX,claude.ai,AI") || doc.Rules[len(doc.Rules)-1] != "MATCH,兜底" {
		t.Fatalf("rules %q", doc.Rules)
	}
	// preview warnings name groups, not ids
	var prev struct {
		Warnings []subscribe.Warning `json:"warnings"`
	}
	e.mustStatus(e.do("GET", fmt.Sprintf("/api/subscribers/%d/preview?target=singbox", sub.ID), nil), 200).json(t, &prev)
	found := false
	for _, w := range prev.Warnings {
		if strings.Contains(w.Message, "分组「美国」改为自动测速") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings %+v", prev.Warnings)
	}
}
