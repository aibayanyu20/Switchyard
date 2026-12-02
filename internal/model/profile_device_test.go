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
