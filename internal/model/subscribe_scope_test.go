package model

import "testing"

// v0.31: the three scopes of a subscriber — 全部服务器 (wins over
// PickNodes), 选择服务器 and 选择节点.
func TestSubscriberScope(t *testing.T) {
	picks := []NodePick{{NodeID: 10, ServerID: 1, RelayID: 5}, {NodeID: 11, ServerID: 1, RelayID: 0}, {NodeID: 20, ServerID: 2, RelayID: 6}}
	all := Subscriber{AllServers: true, PickNodes: true, ServerIDs: []int64{9}, NodeIDs: []int64{10}, Picks: picks}
	servers := Subscriber{ServerIDs: []int64{1, 3}, NodeIDs: []int64{10}, Picks: picks}
	nodes := Subscriber{PickNodes: true, ServerIDs: []int64{1, 2}, NodeIDs: []int64{10, 11, 20}, Picks: picks}
	if all.NodeScope() || servers.NodeScope() || !nodes.NodeScope() {
		t.Fatal("NodeScope")
	}
	for _, c := range []struct {
		name string
		x    Subscriber
		id   int64
		want bool
	}{
		{"all 1", all, 1, true}, {"all 99", all, 99, true},
		{"servers 1", servers, 1, true}, {"servers 2", servers, 2, false}, {"servers 3", servers, 3, true},
		{"nodes 1", nodes, 1, true}, {"nodes 2", nodes, 2, true}, {"nodes 3", nodes, 3, false},
	} {
		if got := c.x.UsesServer(c.id); got != c.want {
			t.Errorf("UsesServer %s = %v", c.name, got)
		}
	}
	// a node-mode user follows its picks, not a stale ServerIDs
	stale := nodes
	stale.ServerIDs = []int64{3}
	if stale.UsesServer(3) || !stale.UsesServer(2) {
		t.Error("UsesServer follows the picks")
	}
	for _, c := range []struct {
		name      string
		x         Subscriber
		exit, rel int64
		want      bool
	}{
		{"all", all, 7, 8, true},
		{"servers yes", servers, 1, 99, true}, {"servers no", servers, 2, 6, false},
		{"nodes main relay", nodes, 1, 5, true}, {"nodes direct", nodes, 1, 0, true},
		{"nodes other relay", nodes, 1, 6, false}, {"nodes exit 2", nodes, 2, 6, true}, {"nodes exit 2 relay 5", nodes, 2, 5, false},
	} {
		if got := c.x.UsesVia(c.exit, c.rel); got != c.want {
			t.Errorf("UsesVia %s = %v", c.name, got)
		}
	}
	if !all.PicksNode(0) || !all.PicksNode(999) || !servers.PicksNode(999) {
		t.Error("PicksNode outside 选择节点 is always true")
	}
	if !nodes.PicksNode(11) || nodes.PicksNode(12) || nodes.PicksNode(0) {
		t.Error("PicksNode in 选择节点")
	}
}
