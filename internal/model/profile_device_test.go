package model

import (
	"slices"
	"testing"
)

func i64(v int64) *int64 { return &v }

func profileNodes() []Node {
	return []Node{
		{ID: 1, Name: "US 01", Enabled: true, ServerID: i64(7)},
		{ID: 2, Name: "US 02", Enabled: true, ServerID: i64(7)},
		{ID: 3, Name: "香港 家宽", Enabled: true},
		{ID: 4, Name: "机场 US", Enabled: true, ExtSubID: i64(9)},
		{ID: 5, Name: "机场 JP", Enabled: false, ExtSubID: i64(9)},
		{ID: 6, Name: "停用", Enabled: false, ServerID: i64(8)},
		{ID: 8, Name: "Russia", Enabled: true},
	}
}

func TestResolveTarget(t *testing.T) {
	groups := []ProfileGroup{
		{ID: 1, Kind: GroupKindFallback, Members: []string{"node:3", "server:7", "direct"}},
		{ID: 2, Kind: GroupKindURLTest, Include: []string{"us"}},
		{ID: 3, Kind: GroupKindSelect, Members: []string{"group:99", "ext:9", "node:3"}},
		{ID: 4, Kind: GroupKindFallback, Members: []string{"direct", "node:3"}},
		{ID: 5, Kind: GroupKindURLTest, Members: []string{"node:6", "direct"}},
		{ID: 6, Kind: GroupKindFallback, Members: []string{"group:7"}},
		{ID: 7, Kind: GroupKindFallback, Members: []string{"group:6", "node:3"}},
		{ID: 8, Kind: GroupKindLoadBalance, Members: []string{"node:3", "node:1"}},
		{ID: 9, Kind: GroupKindSelect, Include: []string{"us"}, Exclude: []string{"机场"}},
		{ID: 10, Kind: GroupKindURLTest, Members: []string{"node:404"}},
	}
	viaNode := Device{DefaultOutbound: "node:2", BackupOutbounds: []OutboundRef{"node:3"}, Profile: &RuleProfile{Groups: groups}}
	direct := Device{DefaultOutbound: "direct", Profile: &RuleProfile{Groups: groups}}
	for _, c := range []struct {
		d       Device
		t       string
		want    []OutboundRef
		fastest bool
		dead    bool
	}{
		{viaNode, "direct", []OutboundRef{"direct"}, false, false},
		{viaNode, "drop", []OutboundRef{"drop"}, false, false},
		{viaNode, "proxy", []OutboundRef{"node:2", "node:3"}, false, false},
		{viaNode, "auto", []OutboundRef{"node:2", "node:3"}, false, false},
		{direct, "proxy", []OutboundRef{"direct"}, false, false},
		{direct, "server:7", []OutboundRef{"node:1", "node:2"}, false, false},
		{viaNode, "server:7", []OutboundRef{"node:2", "node:1"}, false, false}, // the default first
		{direct, "ext:9", []OutboundRef{"node:4"}, false, false},
		{direct, "server:8", []OutboundRef{"node:6"}, false, false}, // only disabled nodes: still them, never direct
		{direct, "server:404", []OutboundRef{"block"}, false, true},
		{direct, "group:404", []OutboundRef{"block"}, false, true},
		{direct, "group:1", []OutboundRef{"node:3", "node:1", "node:2"}, false, false}, // 直连 behind nodes is dropped
		{direct, "group:2", []OutboundRef{"node:1", "node:2", "node:4"}, true, false},  // not Russia
		{direct, "group:3", []OutboundRef{"node:4"}, false, false},                     // first usable member
		{direct, "group:4", []OutboundRef{"direct"}, false, false},
		{direct, "group:5", []OutboundRef{"node:6"}, false, false}, // a disabled node is no reason to go direct
		{direct, "group:6", []OutboundRef{"node:3"}, false, false}, // loop cut
		{direct, "group:8", []OutboundRef{"node:3", "node:1"}, true, false},
		{direct, "group:9", []OutboundRef{"node:1"}, false, false},
		{direct, "group:10", []OutboundRef{"block"}, false, true},
	} {
		r := ResolveTarget(c.d, profileNodes(), c.t)
		if got := Members(r.Outbound, r.Backups); !slices.Equal(got, c.want) || r.Fastest != c.fastest || r.Unresolved != c.dead {
			t.Errorf("%s (default %s): got %v fastest=%v dead=%v", c.t, c.d.DefaultOutbound, got, r.Fastest, r.Unresolved)
		}
	}
	// at most 1 + MaxBackups members
	var many []Node
	for i := int64(1); i <= 30; i++ {
		many = append(many, Node{ID: i, Enabled: true, ExtSubID: i64(9)})
	}
	if r := ResolveTarget(direct, many, "ext:9"); len(r.Backups) != MaxBackups {
		t.Errorf("backups not capped: %d", len(r.Backups))
	}
}

func TestEffectiveRulesProfileLayer(t *testing.T) {
	m := RuleMatch{Domain: []string{"x"}}
	p := &RuleProfile{ID: 5, Name: "家用", InheritGlobal: true, FinalTarget: "direct", Rules: []ProfileRule{
		{ID: 50, Enabled: false, Match: m, Target: "direct"}, {ID: 51, Enabled: true, Match: m, Target: "server:7"}}}
	nodes := profileNodes()
	nodes[0].Rules = []Rule{{Enabled: true, Match: m, Outbound: "direct"}}
	d := Device{DefaultOutbound: "node:1", InheritNodeRules: true, InheritGlobalRules: true, Profile: p,
		Rules: []Rule{{Enabled: true, Match: m, Outbound: "block"}}}
	eff := EffectiveRules(d, nodes, []Rule{{ID: 1, Enabled: true, Stage: StagePre, Match: m}, {ID: 2, Enabled: true, Match: m}})
	var layers []RuleLayer
	for _, e := range eff {
		layers = append(layers, e.Layer)
	}
	// the profile's 接上全局规则 does not add the global rules a second time
	if want := []RuleLayer{LayerGlobalPre, LayerDevice, LayerProfile, LayerProfile, LayerNode, LayerGlobal}; !slices.Equal(layers, want) {
		t.Fatalf("layers %v", layers)
	}
	if eff[2].Rule.Enabled || eff[3].Index != 1 || eff[3].Target != "server:7" || eff[3].Rule.Outbound != "node:1" ||
		eff[3].Source.ProfileName != "家用" {
		t.Fatalf("profile entries %+v", eff[2:4])
	}
}

// v0.32: 「这台设备用哪个」 lists a 手动选择 group's candidates in the order
// a device tries them and marks the one it uses.
func TestSelectPicks(t *testing.T) {
	groups := []ProfileGroup{
		{ID: 1, Name: "测速", Kind: GroupKindURLTest, Members: []string{"node:1", "node:2"}},
		{ID: 2, Name: "选", Kind: GroupKindSelect, Members: []string{"node:6", "node:5", "group:1", "direct", "node:1"}, Include: []string{"us"}, Exclude: []string{"机场"}},
		{ID: 3, Name: "空", Kind: GroupKindSelect, Members: []string{"node:6"}},
		{ID: 4, Name: "直连先", Kind: GroupKindSelect, Members: []string{"direct", "node:3"}},
	}
	d := Device{DefaultOutbound: "direct", Profile: &RuleProfile{Groups: groups}}
	ps := SelectPicks(d, profileNodes())
	if len(ps) != 3 || ps[0].GroupID != 2 || ps[1].GroupID != 3 || ps[2].GroupID != 4 {
		t.Fatalf("groups %+v", ps)
	}
	p := ps[0]
	var members []string
	for _, c := range p.Candidates {
		members = append(members, c.Member)
	}
	// explicit members, then the by-name nodes (node:1 is already explicit)
	if !slices.Equal(members, []string{"node:6", "node:5", "group:1", "direct", "node:1", "node:2"}) || !p.Candidates[5].ByName || p.Candidates[4].ByName {
		t.Fatalf("candidates %+v", p.Candidates)
	}
	// disabled-only members are skipped: the nested group is used
	if p.Current != 2 || !slices.Equal(p.Candidates[2].Exits, []OutboundRef{"node:1", "node:2"}) || len(p.Candidates[0].Exits) != 0 ||
		p.Candidates[3].Fixed != "direct" || len(p.Candidates[3].Exits) != 0 {
		t.Fatalf("pick %+v", p)
	}
	// the pick is what the device routes with
	if r := ResolveTarget(d, profileNodes(), "group:2"); r.Outbound != "node:1" || !slices.Equal(r.Backups, []OutboundRef{"node:2"}) {
		t.Fatalf("resolve %+v", r)
	}
	// only a disabled node: the device still uses it (never 直连), Stopped
	if ps[1].Current != 0 || !ps[1].Stopped || len(ps[1].Candidates) != 1 || len(ps[1].Candidates[0].Exits) != 0 ||
		!slices.Equal(ps[1].Candidates[0].Stopped, []OutboundRef{"node:6"}) || ResolveTarget(d, profileNodes(), "group:3").Outbound != "node:6" {
		t.Fatalf("only disabled: %+v", ps[1])
	}
	if ps[0].Stopped || !slices.Equal(ps[0].Candidates[0].Stopped, []OutboundRef{"node:6"}) || ps[0].Candidates[2].Stopped != nil {
		t.Fatalf("stopped only where no usable node: %+v", ps[0])
	}
	if ps[2].Current != 0 || ps[2].Candidates[0].Fixed != "direct" {
		t.Fatalf("direct first: %+v", ps[2])
	}
	// moving a member first moves the pick
	groups[1].Members = []string{"direct", "node:6", "node:5", "group:1", "node:1"}
	if ps := SelectPicks(d, profileNodes()); ps[0].Current != 0 || ResolveTarget(d, profileNodes(), "group:2").Outbound != "direct" {
		t.Fatalf("after reorder %+v", ps[0])
	}
	if ps := SelectPicks(Device{}, nil); ps == nil || len(ps) != 0 {
		t.Fatal("no profile: []")
	}
}

// v0.32 review: the picker follows resolve's second attempt. A disabled node
// before 直连 / 拦截 is what the device uses (never a direct connection), a
// disabled node the keywords add included; an enabled node anywhere wins.
func TestSelectPicksSecondAttempt(t *testing.T) {
	cases := []struct {
		members []string
		include []string
		want    string
		stopped bool
	}{
		{[]string{"node:6", "direct"}, nil, "node:6", true},
		{[]string{"block", "node:6"}, nil, "block", false},
		{[]string{"direct", "node:6"}, nil, "direct", false},
		// 直连 comes first in the first attempt, so the second one runs
		// and the disabled node wins over a later usable one
		{[]string{"node:6", "direct", "node:3"}, nil, "node:6", true},
		{[]string{"node:6", "node:3", "direct"}, nil, "node:3", false},
		{[]string{"direct"}, []string{"停用"}, "direct", false},
		{nil, []string{"停用"}, "node:6", true},
		{[]string{"node:404"}, nil, "", false},
	}
	for i, c := range cases {
		g := ProfileGroup{ID: 2, Name: "选", Kind: GroupKindSelect, Members: c.members, Include: c.include}
		d := Device{DefaultOutbound: "direct", Profile: &RuleProfile{Groups: []ProfileGroup{g}}}
		p := SelectPicks(d, profileNodes())[0]
		got := ""
		if p.Current >= 0 {
			cd := p.Candidates[p.Current]
			switch {
			case len(cd.Exits) > 0:
				got = string(cd.Exits[0])
			case len(cd.Stopped) > 0:
				got = string(cd.Stopped[0])
			default:
				got = string(cd.Fixed)
			}
		}
		r := ResolveTarget(d, profileNodes(), "group:2")
		want := string(r.Outbound)
		if r.Unresolved {
			want = ""
		}
		if got != c.want || want != c.want || p.Stopped != c.stopped {
			t.Errorf("case %d %v: pick %q (stopped %v), resolve %q, want %q (stopped %v): %+v", i, c.members, got, p.Stopped, want, c.want, c.stopped, p)
		}
	}
}

func TestProfileRulesPrivateSource(t *testing.T) {
	owner := int64(4)
	d := Device{DefaultOutbound: "direct", Profile: &RuleProfile{ID: 9, Name: "家用 · pc", OwnerDeviceID: &owner,
		Rules: []ProfileRule{{Enabled: true, Target: "direct", Match: RuleMatch{Domain: []string{"x"}}}}}}
	if er := profileRules(d, nil); len(er) != 1 || !er[0].Source.ProfilePrivate || er[0].Source.ProfileName != "家用 · pc" {
		t.Fatalf("%+v", er)
	}
	d.Profile.OwnerDeviceID = nil
	if er := profileRules(d, nil); er[0].Source.ProfilePrivate {
		t.Fatal("shared profile marked private")
	}
}
