package model

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDirectTwinName(t *testing.T) {
	if got := DirectTwinName("美国家宽 · VLESS Reality"); got != "美国家宽 · VLESS Reality · 直连" {
		t.Fatal(got)
	}
	long := strings.Repeat("长", MaxNodeName)
	got := DirectTwinName(long)
	if utf8.RuneCountInString(got) != MaxNodeName || !strings.HasSuffix(got, DirectTwinSuffix) {
		t.Fatalf("%d %q", utf8.RuneCountInString(got), got)
	}
}

// v0.30: on a device, a whole server and the automatic groups take the
// nodes behind the relay; a direct twin only when picked by hand (as the
// default, a member, or a select group by name).
func TestResolveTargetDirectTwins(t *testing.T) {
	nodes := []Node{
		{ID: 1, Name: "美国家宽 · VLESS", Enabled: true, ServerID: i64(7), ServerInbound: "a", RelayID: i64(3)},
		{ID: 2, Name: "美国家宽 · VLESS · 直连", Enabled: true, ServerID: i64(7), ServerInbound: "a", DirectTwin: true},
		{ID: 4, Name: "美国家宽 · Hy2", Enabled: true, ServerID: i64(7), ServerInbound: "b", RelayID: i64(3)},
		{ID: 5, Name: "美国家宽 · Hy2 · 直连", Enabled: true, ServerID: i64(7), ServerInbound: "b", DirectTwin: true},
	}
	groups := []ProfileGroup{
		{ID: 1, Kind: GroupKindURLTest, Include: []string{"美国"}},
		{ID: 2, Kind: GroupKindSelect, Include: []string{"直连"}},
		{ID: 3, Kind: GroupKindFallback, Members: []string{"node:2", "server:7"}},
		{ID: 4, Kind: GroupKindSelect, Include: []string{"美国"}},
	}
	plain := Device{DefaultOutbound: "direct", Profile: &RuleProfile{Groups: groups}}
	onTwin := Device{DefaultOutbound: "node:5", Profile: &RuleProfile{Groups: groups}}
	for _, c := range []struct {
		d    Device
		t    string
		want []OutboundRef
	}{
		{plain, "server:7", []OutboundRef{"node:1", "node:4"}},
		{onTwin, "server:7", []OutboundRef{"node:5", "node:1", "node:4"}}, // the device's own choice
		{plain, "group:1", []OutboundRef{"node:1", "node:4"}},             // url-test: no twins
		{plain, "group:2", []OutboundRef{"node:2"}},                       // select by name: the first twin
		{plain, "group:3", []OutboundRef{"node:2", "node:1", "node:4"}},   // a twin added by hand
		{plain, "group:4", []OutboundRef{"node:1"}},                       // select: a node behind the relay first
	} {
		r := ResolveTarget(c.d, nodes, c.t)
		got := append([]OutboundRef{r.Outbound}, r.Backups...)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s (default %s): got %v want %v", c.t, c.d.DefaultOutbound, got, c.want)
		}
	}
}

// A select group by name never falls back to a direct twin when the nodes
// behind the relay it matches are disabled: the traffic stays on them
// (like any group whose nodes are all disabled). A manual node the
// keywords match also comes before a twin.
func TestResolveTargetDirectTwinNotAFallback(t *testing.T) {
	nodes := []Node{
		{ID: 1, Name: "台湾节点 · VLESS Reality", Enabled: false, ServerID: i64(7), ServerInbound: "a", RelayID: i64(3)},
		{ID: 2, Name: "台湾节点 · VLESS Reality · 直连", Enabled: true, ServerID: i64(7), ServerInbound: "a", DirectTwin: true},
		{ID: 8, Name: "台湾 手动", Enabled: true},
	}
	groups := []ProfileGroup{
		{ID: 1, Kind: GroupKindSelect, Include: []string{"台湾节点"}},
		{ID: 2, Kind: GroupKindSelect, Include: []string{"台湾"}},
		{ID: 3, Kind: GroupKindSelect, Include: []string{"直连"}},
	}
	d := Device{DefaultOutbound: "direct", Profile: &RuleProfile{Groups: groups}}
	for g, want := range map[string]OutboundRef{"group:1": "node:1", "group:2": "node:8", "group:3": "node:2"} {
		if r := ResolveTarget(d, nodes, g); r.Outbound != want || r.Unresolved {
			t.Errorf("%s: got %+v want %s", g, r, want)
		}
	}
}

func TestProfileRefersToNode(t *testing.T) {
	p := RuleProfile{FinalTarget: "proxy", Rules: []ProfileRule{{Target: "node:3"}},
		Groups: []ProfileGroup{{ID: 1, Members: []string{"server:7", "node:05"}, Include: []string{"node:9"}}}}
	for id, want := range map[int64]bool{3: true, 5: true, 7: false, 9: false} {
		if got := ProfileRefersToNode(p, id); got != want {
			t.Errorf("node %d: %v", id, got)
		}
	}
	if !ProfileRefersToNode(RuleProfile{FinalTarget: "node:4"}, 4) {
		t.Error("final target")
	}
}
