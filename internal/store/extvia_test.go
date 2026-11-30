package store

import (
	"errors"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// 下载订阅经由 / 节点经由中转机 on external subscriptions: defaults, round
// trip, new nodes take the relay, a change moves every node (and drops
// its stale delay), and a referenced server cannot be deleted.
func TestExternalSubFetchAndNodesRelay(t *testing.T) {
	s, _ := newStore(t)
	rl := mkRelay(t, s, "东京")
	e, err := s.SaveExternalSub(ctx, model.ExternalSub{Name: "机场", URLSealed: []byte{1}, IntervalMin: 720, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if e.FetchServerID != nil || e.NodesRelayID != nil {
		t.Fatalf("defaults not direct: %+v %+v", e.FetchServerID, e.NodesRelayID)
	}
	// a node added while no relay is set
	if _, err := s.ApplyExtRefresh(ctx, e.ID, model.ExtRefresh{Nodes: []model.ExtNode{extNode("a", "1.1.1.1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE nodes SET latency_ms=42, latency_at='2026-01-01T00:00:00Z' WHERE ext_sub_id=?`, e.ID); err != nil {
		t.Fatal(err)
	}
	e.FetchServerID, e.NodesRelayID = &rl.ID, &rl.ID
	if e, err = s.SaveExternalSub(ctx, e); err != nil {
		t.Fatal(err)
	}
	if e.FetchServerID == nil || *e.FetchServerID != rl.ID || e.NodesRelayID == nil || *e.NodesRelayID != rl.ID {
		t.Fatalf("round trip: %+v %+v", e.FetchServerID, e.NodesRelayID)
	}
	// the existing node moved, its delay is gone; a new one takes the relay
	if _, err := s.ApplyExtRefresh(ctx, e.ID, model.ExtRefresh{Nodes: []model.ExtNode{extNode("a", "1.1.1.1"), extNode("b", "2.2.2.2")}}); err != nil {
		t.Fatal(err)
	}
	nodes, _ := s.ListNodes(ctx)
	got := 0
	for _, n := range nodes {
		if n.ExtSubID == nil {
			continue
		}
		got++
		if n.RelayID == nil || *n.RelayID != rl.ID || n.LatencyMs != nil {
			t.Fatalf("node %s: relay %v latency %v", n.Name, n.RelayID, n.LatencyMs)
		}
	}
	if got != 2 {
		t.Fatalf("want 2 ext nodes, got %d", got)
	}
	// deleting the referenced server is refused, naming the subscription
	if err := s.DeleteRelay(ctx, rl.ID, true); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "外部订阅 机场 的下载订阅经由和节点经由中转机") {
		t.Fatalf("delete: %v", err)
	}
	// back to direct: nodes follow
	e.FetchServerID, e.NodesRelayID = nil, nil
	if _, err = s.SaveExternalSub(ctx, e); err != nil {
		t.Fatal(err)
	}
	nodes, _ = s.ListNodes(ctx)
	for _, n := range nodes {
		if n.ExtSubID != nil && n.RelayID != nil {
			t.Fatalf("node %s still via relay", n.Name)
		}
	}
	if err := s.DeleteRelay(ctx, rl.ID, false); err != nil {
		t.Fatalf("delete after clearing: %v", err)
	}
}

func extNode(key, server string) model.ExtNode {
	return model.ExtNode{Key: key, Name: key, Outbound: []byte(`{"type":"socks","server":"` + server + `","server_port":1080}`)}
}
