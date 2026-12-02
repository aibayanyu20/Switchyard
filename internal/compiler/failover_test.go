package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func refs(rs ...model.OutboundRef) []model.OutboundRef { return rs }

// selectors returns the selector outbounds of a compiled config by tag.
func selectors(t *testing.T, out []byte) map[string]sbSelector {
	t.Helper()
	var doc sbConfig
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	m := map[string]sbSelector{}
	for _, raw := range doc.Outbounds {
		var s sbSelector
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if s.Type == "selector" {
			m[s.Tag] = s
		}
	}
	return m
}

// routeOutbounds lists the outbound of every route rule matching auth user u.
func routeOutboundsFor(doc sbConfig, user string) []string {
	var out []string
	var walk func(r sbRule) bool
	walk = func(r sbRule) bool {
		if slices.Contains(r.AuthUser, user) {
			return true
		}
		for _, c := range r.Rules {
			if walk(c) {
				return true
			}
		}
		return false
	}
	for _, r := range doc.Route.Rules {
		if walk(r) && r.Action == "route" {
			out = append(out, r.Outbound)
		}
	}
	return out
}

func TestFailoverNoBackupsByteIdentical(t *testing.T) {
	for name, mk := range map[string]func() Input{"proxy": snapshot, "gateway": gwInput} {
		base, err := Compile(mk())
		if err != nil {
			t.Fatal(err)
		}
		in := mk()
		// The store returns [] for devices and nil for rules.
		for i := range in.Devices {
			in.Devices[i].BackupOutbounds = []model.OutboundRef{}
		}
		got, groups, err := CompileWithFailover(in)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(base, got) {
			t.Fatalf("%s: empty backups changed the output", name)
		}
		if groups != nil || FailoverGroups(in) != nil {
			t.Fatalf("%s: groups without backups: %v", name, groups)
		}
		if bytes.Contains(got, []byte(`"selector"`)) || bytes.Contains(got, []byte(FailoverTagPrefix)) {
			t.Fatalf("%s: selector emitted without backups", name)
		}
	}
}

func TestFailoverTag(t *testing.T) {
	a := FailoverTag(refs(model.NodeRef(1), model.NodeRef(2)))
	if !strings.HasPrefix(a, "fo-") || len(a) != len("fo-")+12 {
		t.Fatalf("tag %q", a)
	}
	if a != FailoverTag(refs("node:01", "node:2")) {
		t.Fatal("non-canonical spelling changed the tag")
	}
	if a == FailoverTag(refs(model.NodeRef(2), model.NodeRef(1))) {
		t.Fatal("order must matter")
	}
	if a == FailoverTag(refs(model.NodeRef(1), model.RelayRef(2))) {
		t.Fatal("relay and node must differ")
	}
	if _, ok := RefFromTag(a); ok {
		t.Fatal("RefFromTag must not accept a failover tag")
	}
}

func TestFailoverDeviceDefault(t *testing.T) {
	in := snapshot()
	// vm-01 (default node:1): backups node:5 (disabled, otherwise unused)
	// and node:6.
	in.Devices[1].BackupOutbounds = refs(model.NodeRef(5), model.NodeRef(6))
	out, groups, err := CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	members := refs(model.NodeRef(1), model.NodeRef(5), model.NodeRef(6))
	tag := FailoverTag(members)
	sel := selectors(t, out)
	if len(sel) != 1 {
		t.Fatalf("want one selector, got %v", sel)
	}
	s, ok := sel[tag]
	if !ok || !slices.Equal(s.Outbounds, []string{"node-1", "node-5", "node-6"}) || s.Default != "node-1" || !s.InterruptExistConnections {
		t.Fatalf("selector %+v", s)
	}
	if !bytes.Contains(out, []byte(`"type": "selector",`)) {
		t.Fatal("selector type not first")
	}
	obs := outboundsByTag(t, out)
	if _, ok := obs["node-5"]; !ok {
		t.Fatal("disabled backup node not emitted")
	}
	var doc sbConfig
	_ = json.Unmarshal(out, &doc)
	ro := routeOutboundsFor(doc, "dev-01")
	if len(ro) == 0 || ro[len(ro)-1] != tag {
		t.Fatalf("fallback does not route to the selector: %v", ro)
	}
	// device rules without backups keep their plain node tag
	if ro[0] != "node-3" {
		t.Fatalf("rule without backups changed: %v", ro)
	}
	if len(groups) != 1 || groups[0].Tag != tag || !slices.Equal(groups[0].Members, members) {
		t.Fatalf("groups %+v", groups)
	}
	if fg := FailoverGroups(in); len(fg) != 1 || fg[0].Tag != tag {
		t.Fatalf("FailoverGroups %+v", fg)
	}
	// the selector comes after every node / relay outbound
	if last := doc.Outbounds[len(doc.Outbounds)-1]; !bytes.Contains(last, []byte(tag)) {
		t.Fatalf("selector not last: %s", last)
	}
}

func TestFailoverDedupeAndOrder(t *testing.T) {
	in := snapshot()
	// laptop (id 2, default direct) gets node:1 with the same list.
	in.Devices[0].DefaultOutbound = model.NodeRef(1)
	in.Devices[0].BackupOutbounds = refs(model.NodeRef(6))
	in.Devices[1].BackupOutbounds = refs(model.NodeRef(6))
	// a global rule with the same list, inherited by nobody (validated only)
	out, groups, err := CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(selectors(t, out)) != 1 {
		t.Fatalf("identical lists must share one selector: %+v", groups)
	}
	// reversed order on a device rule → second selector
	in.Devices[0].Rules = append(in.Devices[0].Rules, model.Rule{Enabled: true, Outbound: model.NodeRef(6),
		Backups: refs(model.NodeRef(1)), Match: model.RuleMatch{Domain: []string{"rev.example"}}})
	out, groups, err = CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	if len(groups) != 2 || len(selectors(t, out)) != 2 {
		t.Fatalf("want 2 selectors: %+v", groups)
	}
	if !slices.IsSortedFunc(groups, func(a, b FailoverGroup) int { return strings.Compare(a.Tag, b.Tag) }) {
		t.Fatal("groups not sorted")
	}
}

func TestFailoverRulesEveryLayer(t *testing.T) {
	in := snapshot()
	in.Relays = []model.Relay{testRelay(2, false)}
	d := &in.Devices[1] // vm-01, default node:1
	d.InheritNodeRules, d.InheritGlobalRules = true, true
	d.Rules[0].Backups = refs(model.NodeRef(6)) // device rule node:3 → +node:6
	for i := range in.Nodes {
		if in.Nodes[i].ID == 1 {
			in.Nodes[i].Rules = []model.Rule{{Enabled: true, Outbound: model.NodeRef(7), Backups: refs(model.RelayRef(2)),
				Match: model.RuleMatch{DomainSuffix: []string{"node.example"}}}}
		}
	}
	in.GlobalRules = []model.Rule{
		{Enabled: true, Stage: model.StagePre, Outbound: model.NodeRef(3), Backups: refs(model.NodeRef(7)),
			Match: model.RuleMatch{DomainSuffix: []string{"pre.example"}}},
		{Enabled: true, Outbound: model.RelayRef(2), Backups: refs(model.NodeRef(3), model.NodeRef(4)),
			Match: model.RuleMatch{DomainSuffix: []string{"post.example"}}},
		// disabled: no selector
		{Enabled: false, Outbound: model.NodeRef(3), Backups: refs(model.NodeRef(1)),
			Match: model.RuleMatch{DomainSuffix: []string{"off.example"}}},
	}
	out, groups, err := CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	want := map[string][]string{
		FailoverTag(refs(model.NodeRef(3), model.NodeRef(6))):                    {"node-3", "node-6"},
		FailoverTag(refs(model.NodeRef(7), model.RelayRef(2))):                   {"node-7", "relay-2"},
		FailoverTag(refs(model.NodeRef(3), model.NodeRef(7))):                    {"node-3", "node-7"},
		FailoverTag(refs(model.RelayRef(2), model.NodeRef(3), model.NodeRef(4))): {"relay-2", "node-3", "node-4"},
	}
	sel := selectors(t, out)
	if len(sel) != len(want) || len(groups) != len(want) {
		t.Fatalf("selectors %v", sel)
	}
	for tag, members := range want {
		if s, ok := sel[tag]; !ok || !slices.Equal(s.Outbounds, members) {
			t.Fatalf("selector %s: %+v", tag, s)
		}
	}
	var doc sbConfig
	_ = json.Unmarshal(out, &doc)
	ro := routeOutboundsFor(doc, "dev-01")
	for tag := range want {
		if !slices.Contains(ro, tag) {
			t.Fatalf("no route to %s: %v", tag, ro)
		}
	}
	obs := outboundsByTag(t, out)
	if _, ok := obs["relay-2"]; !ok {
		t.Fatal("disabled backup relay not emitted")
	}
	if _, ok := obs["node-4"]; !ok {
		t.Fatal("disabled backup node not emitted")
	}
	// The rendered config round-trips to the same groups (what the
	// controller uses when it starts a config it did not compile).
	if got := GroupsFromConfig(out); !reflect.DeepEqual(got, groups) {
		t.Fatalf("GroupsFromConfig %+v, want %+v", got, groups)
	}
}

func TestGroupsFromConfig(t *testing.T) {
	tag := FailoverTag(refs(model.NodeRef(1), model.RelayRef(2)))
	cfg := `{"outbounds":[
		{"type":"direct","tag":"direct"},
		{"type":"selector","tag":"` + tag + `","outbounds":["node-1","relay-2"],"default":"node-1"},
		{"type":"selector","tag":"other","outbounds":["node-1","node-2"]},
		{"type":"selector","tag":"fo-bad","outbounds":["node-1","direct"]},
		{"type":"urltest","tag":"fo-x","outbounds":["node-1","node-2"]}]}`
	got := GroupsFromConfig([]byte(cfg))
	want := []FailoverGroup{{Tag: tag, Members: refs(model.NodeRef(1), model.RelayRef(2))}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if GroupsFromConfig([]byte("not json")) != nil || GroupsFromConfig([]byte(`{"outbounds":[]}`)) != nil {
		t.Fatal("expected nil")
	}
}

func TestFailoverBlockDirectRulesUnchanged(t *testing.T) {
	r := sbRule{}
	setTarget(&r, model.OutboundDrop, nil, false, failoverGroups{})
	if r.Action != "reject" || r.Method != "drop" {
		t.Fatalf("%+v", r)
	}
	g := failoverGroups{}
	r = sbRule{}
	setTarget(&r, model.NodeRef(2), refs(model.NodeRef(3)), false, g)
	if r.Action != "route" || r.Outbound != FailoverTag(refs(model.NodeRef(2), model.NodeRef(3))) || len(g) != 1 {
		t.Fatalf("%+v %v", r, g)
	}
}

func TestFailoverGatewayDNS(t *testing.T) {
	in := gwInput()
	// tv (gateway, id 10): default node:1 + backup node:6; its rule
	// (node:3, example.com) + backup node:7.
	for i := range in.Devices {
		if in.Devices[i].ID == 10 {
			in.Devices[i].DefaultOutbound = model.NodeRef(1)
			in.Devices[i].BackupOutbounds = refs(model.NodeRef(6))
			in.Devices[i].Rules[0].Backups = refs(model.NodeRef(7))
		}
	}
	// unknown clients: the global rule node:3 + backup node:7 (same group)
	in.GlobalRules[0].Backups = refs(model.NodeRef(7))
	out, groups, err := CompileWithFailover(in)
	if err != nil {
		t.Fatal(err)
	}
	gwSingboxCheck(t, out)
	defTag := FailoverTag(refs(model.NodeRef(1), model.NodeRef(6)))
	ruleTag := FailoverTag(refs(model.NodeRef(3), model.NodeRef(7)))
	if len(groups) != 2 {
		t.Fatalf("groups %+v", groups)
	}
	var doc sbConfig
	_ = json.Unmarshal(out, &doc)
	servers := map[string]sbDNSServer{}
	for _, s := range doc.DNS.Servers {
		servers[s.Tag] = s
	}
	for _, tag := range []string{defTag, ruleTag} {
		s, ok := servers["dns-via-"+tag]
		if !ok || s.Detour != tag {
			t.Fatalf("dns server for %s: %+v", tag, s)
		}
	}
	var dnsTargets []string
	for _, r := range doc.DNS.Rules {
		dnsTargets = append(dnsTargets, r.Server)
	}
	if !slices.Contains(dnsTargets, "dns-via-"+defTag) || !slices.Contains(dnsTargets, "dns-via-"+ruleTag) {
		t.Fatalf("dns rules %v", dnsTargets)
	}
	// route rules of the tun inbound point at the selectors
	var routeTargets []string
	for _, r := range doc.Route.Rules {
		routeTargets = append(routeTargets, r.Outbound)
	}
	if !slices.Contains(routeTargets, defTag) || !slices.Contains(routeTargets, ruleTag) {
		t.Fatalf("route rules %v", routeTargets)
	}
	// members do not get their own dns-via servers through a group
	if _, ok := servers["dns-via-node-6"]; ok {
		t.Fatal("a backup member must not get its own dns-via server")
	}
}

func TestFailoverValidation(t *testing.T) {
	cases := []struct {
		name    string
		primary model.OutboundRef
		backups []model.OutboundRef
		want    string
	}{
		{"direct primary", "direct", refs(model.NodeRef(1)), "只有走节点（或中转机）时才能设置备用节点，直连 / 拦截不能设置"},
		{"too many", model.NodeRef(1), refs("node:2", "node:3", "node:4", "node:5", "node:6", "node:7", "node:8", "node:9", "node:10"), "备用节点最多 8 个"},
		{"direct backup", model.NodeRef(1), refs("direct"), `备用节点 1（"direct"）无效：只能选节点或中转机，不能是直连 / 拦截`},
		{"bad syntax", model.NodeRef(1), refs(model.NodeRef(2), "node:x"), `备用节点 2（"node:x"）无效`},
		{"same as primary", model.NodeRef(1), refs("node:01"), "备用节点 1 和主节点相同"},
		{"duplicate", model.NodeRef(1), refs(model.NodeRef(2), model.RelayRef(1), "node:02"), "备用节点 3 与备用节点 1 重复"},
		{"missing node", model.NodeRef(1), refs(model.NodeRef(99)), "备用节点 1 引用的节点 #99 不存在"},
		{"missing relay", model.NodeRef(1), refs(model.RelayRef(42)), "备用节点 1 引用的中转机 #42 不存在"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := snapshot()
			in.Devices[1].DefaultOutbound = c.primary
			in.Devices[1].BackupOutbounds = c.backups
			_, err := Compile(in)
			var ve *ValidationError
			if !errors.As(err, &ve) || !strings.Contains(err.Error(), "设备 vm-01 默认出口: "+c.want) {
				t.Fatalf("device: %v", err)
			}
			in = snapshot()
			in.Devices[1].Rules[0].Outbound = c.primary
			in.Devices[1].Rules[0].Backups = c.backups
			_, err = Compile(in)
			if err == nil || !strings.Contains(err.Error(), "设备 vm-01 规则 #1: "+c.want) {
				t.Fatalf("rule: %v", err)
			}
			in = snapshot()
			in.GlobalRules = []model.Rule{{Enabled: true, Outbound: c.primary, Backups: c.backups,
				Match: model.RuleMatch{Domain: []string{"g.example"}}}}
			if _, err = Compile(in); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("global: %v", err)
			}
		})
	}
	// disabled items are not validated by the compiler (the API checks them)
	in := snapshot()
	in.Devices[2].BackupOutbounds = refs("direct") // device "off" is disabled
	if _, err := Compile(in); err != nil {
		t.Fatal(err)
	}
	// a backup server without the relay role is reported
	in = snapshot()
	r := testRelay(2, true)
	r.Inbounds = []model.InboundSpec{{Key: "x"}}
	in.Relays = []model.Relay{r}
	in.Devices[1].BackupOutbounds = refs(model.RelayRef(2))
	if _, err := Compile(in); err == nil || !strings.Contains(err.Error(), "没有开启中转功能") {
		t.Fatalf("exit-only backup relay: %v", err)
	}
}

func TestFailoverBackupProblem(t *testing.T) {
	if model.BackupProblem("direct", nil) != "" || model.BackupProblem(model.NodeRef(1), []model.OutboundRef{}) != "" {
		t.Fatal("empty list must be fine")
	}
	if p := model.BackupProblem(model.RelayRef(1), refs(model.NodeRef(1))); p != "" {
		t.Fatalf("relay:1 and node:1 differ: %s", p)
	}
	got := model.SanitizeBackups(model.NodeRef(1), refs("node:01", "direct", "node:2", "node:02", model.RelayRef(3)))
	if !slices.Equal(got, refs(model.NodeRef(2), model.RelayRef(3))) {
		t.Fatalf("sanitize %v", got)
	}
	if model.SanitizeBackups("direct", refs(model.NodeRef(2))) != nil {
		t.Fatal("direct primary keeps no backups")
	}
	many := refs()
	for i := int64(2); i < 20; i++ {
		many = append(many, model.NodeRef(i))
	}
	if len(model.SanitizeBackups(model.NodeRef(1), many)) != model.MaxBackups {
		t.Fatal("sanitize must cap")
	}
}

func TestFailoverExplain(t *testing.T) {
	in := snapshot()
	d := in.Devices[1]
	d.BackupOutbounds = refs(model.NodeRef(6))
	d.Rules[0].Backups = refs(model.NodeRef(7))
	res := Explain(d, in.Nodes, nil, "unmatched.example:2000")
	if res.Layer != model.LayerDefault || !slices.Equal(res.Backups, refs(model.NodeRef(6))) || res.Outbound != model.NodeRef(1) {
		t.Fatalf("default: %+v", res)
	}
	res = Explain(d, in.Nodes, nil, "api.example.com:443")
	if res.Outbound != model.NodeRef(3) || !slices.Equal(res.Backups, refs(model.NodeRef(7))) {
		t.Fatalf("rule: %+v", res)
	}
	res = Simulate(d, in.Nodes, nil, SimulateOptions{Trace: true}, "api.example.com:443")
	if len(res.Steps) == 0 || !slices.Equal(res.Steps[0].Backups, refs(model.NodeRef(7))) {
		t.Fatalf("steps: %+v", res.Steps)
	}
	res = Explain(d, in.Nodes, nil, "localhost:80")
	if res.Backups != nil {
		t.Fatalf("builtin must not carry backups: %+v", res)
	}
	// JSON: omitted when empty
	b, _ := json.Marshal(Explain(in.Devices[1], in.Nodes, nil, "x.example"))
	if bytes.Contains(b, []byte(`"backups"`)) {
		t.Fatalf("backups not omitted: %s", b)
	}
}
