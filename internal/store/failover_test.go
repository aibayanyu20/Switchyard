package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestBackupsRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	n1, n2, n3 := mkNode(t, s, "n1", ""), mkNode(t, s, "n2", ""), mkNode(t, s, "n3", "")
	d := mkDevice(t, s, "plain", "plain", model.NodeRef(n1.ID),
		model.Rule{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.NodeRef(n1.ID)})
	if d.BackupOutbounds == nil || len(d.BackupOutbounds) != 0 {
		t.Fatalf("device backups must be [] by default: %#v", d.BackupOutbounds)
	}
	if d.Rules[0].Backups != nil {
		t.Fatalf("rule backups must be nil by default: %#v", d.Rules[0].Backups)
	}
	b, _ := json.Marshal(d.Rules[0])
	if strings.Contains(string(b), "backups") {
		t.Fatalf("rule JSON changed: %s", b)
	}

	d.BackupOutbounds = []model.OutboundRef{model.OutboundRef("node:0" + fmt.Sprint(n2.ID)), model.NodeRef(n3.ID)}
	d, err := s.UpdateDevice(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.BackupOutbounds, []model.OutboundRef{model.NodeRef(n2.ID), model.NodeRef(n3.ID)}) {
		t.Fatalf("stored backups not canonical: %v", d.BackupOutbounds)
	}
	rules := []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"y"}}, Outbound: model.NodeRef(n1.ID),
		Backups: []model.OutboundRef{model.NodeRef(n3.ID)}}}
	if _, err := s.ReplaceRules(ctx, d.ID, rules); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetDevice(ctx, d.ID)
	if !slices.Equal(got.Rules[0].Backups, rules[0].Backups) {
		t.Fatalf("device rule backups: %v", got.Rules[0].Backups)
	}
	all, _ := s.ListDevices(ctx)
	if !slices.Equal(all[0].Rules[0].Backups, rules[0].Backups) || len(all[0].BackupOutbounds) != 2 {
		t.Fatalf("ListDevices: %+v", all[0])
	}
	// node rules
	if _, err := s.SetNodeRules(ctx, n1.ID, rules); err != nil {
		t.Fatal(err)
	}
	nn, _ := s.GetNode(ctx, n1.ID)
	if !slices.Equal(nn.Rules[0].Backups, rules[0].Backups) {
		t.Fatalf("node rule backups: %v", nn.Rules[0].Backups)
	}
	ns, _ := s.ListNodes(ctx)
	if !slices.Equal(ns[0].Rules[0].Backups, rules[0].Backups) {
		t.Fatalf("ListNodes rule backups: %v", ns[0].Rules[0].Backups)
	}
	// global rules (both insert paths: new id and kept id)
	g, err := s.SetGlobalRules(ctx, rules)
	if err != nil {
		t.Fatal(err)
	}
	g, err = s.SetGlobalRules(ctx, g)
	if err != nil || !slices.Equal(g[0].Backups, rules[0].Backups) {
		t.Fatalf("global rule backups: %v %v", g, err)
	}
}

func TestDeleteReferencedOnlyAsBackup(t *testing.T) {
	s, _ := newStore(t)
	n1, n2, n3, n4 := mkNode(t, s, "n1", ""), mkNode(t, s, "n2", ""), mkNode(t, s, "n3", ""), mkNode(t, s, "n4", "")
	d, err := s.CreateDevice(ctx, model.Device{Name: "客厅电视", Username: "tv", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: model.NodeRef(n1.ID), BackupOutbounds: []model.OutboundRef{model.NodeRef(n2.ID)}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// "书房" refers to n2 as its primary
	mkDevice(t, s, "书房", "study", model.NodeRef(n2.ID))
	err = s.DeleteNode(ctx, n2.ID)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "设备 / devices: 书房, 客厅电视（备用）") {
		t.Fatalf("device backup: %v", err)
	}
	// n3 only as a disabled device rule's backup
	if _, err := s.ReplaceRules(ctx, d.ID, []model.Rule{{Enabled: false, Match: model.RuleMatch{Domain: []string{"x"}},
		Outbound: model.NodeRef(n1.ID), Backups: []model.OutboundRef{model.NodeRef(n3.ID)}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, n3.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "客厅电视（备用）") {
		t.Fatalf("device rule backup: %v", err)
	}
	// n4 as another node's rule backup, then as a global rule backup
	if _, err := s.SetNodeRules(ctx, n1.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}},
		Outbound: model.NodeRef(n1.ID), Backups: []model.OutboundRef{model.NodeRef(n4.ID)}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, n4.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "节点规则 / node rules: n1") {
		t.Fatalf("node rule backup: %v", err)
	}
	if _, err := s.SetNodeRules(ctx, n1.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGlobalRules(ctx, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}},
		Outbound: model.NodeRef(n1.ID), Backups: []model.OutboundRef{model.NodeRef(n4.ID)}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, n4.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "全局规则 / global rules") {
		t.Fatalf("global rule backup: %v", err)
	}
	// nodeRefParts (server-generated nodes, external subscriptions)
	parts := refParts(t, s, func(tx *sql.Tx) ([]string, error) { return nodeRefParts(ctx, tx, n2.ID) })
	if !slices.Equal(parts, []string{"设备 书房, 客厅电视（备用）"}) {
		t.Fatalf("nodeRefParts n2: %v", parts)
	}
	parts = refParts(t, s, func(tx *sql.Tx) ([]string, error) { return nodeRefParts(ctx, tx, n4.ID) })
	if !slices.Equal(parts, []string{"「全局规则」"}) {
		t.Fatalf("nodeRefParts n4: %v", parts)
	}
	// a node's own rules never block (node rule backups on itself)
	if _, err := s.SetGlobalRules(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNodeRules(ctx, n4.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}},
		Outbound: model.NodeRef(n1.ID), Backups: []model.OutboundRef{model.NodeRef(n4.ID)}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, n4.ID); err != nil {
		t.Fatalf("own rules must not block: %v", err)
	}
}

func refParts(t *testing.T, s *Store, f func(tx *sql.Tx) ([]string, error)) []string {
	t.Helper()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	p, err := f(tx)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDeleteRelayReferencedOnlyAsBackup(t *testing.T) {
	s, _ := newStore(t)
	n1 := mkNode(t, s, "n1", "")
	r := mkRelay(t, s, "r1")
	if _, err := s.CreateDevice(ctx, model.Device{Name: "pc", Username: "pc", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: model.NodeRef(n1.ID), BackupOutbounds: []model.OutboundRef{model.RelayRef(r.ID)}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	err := s.DeleteRelay(ctx, r.ID, false)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "设备 pc（备用）") {
		t.Fatalf("relay backup: %v", err)
	}
	parts := refParts(t, s, func(tx *sql.Tx) ([]string, error) { return relayRefParts(ctx, tx, r.ID) })
	if !slices.Equal(parts, []string{"设备 pc（备用）"}) {
		t.Fatalf("relayRefParts: %v", parts)
	}
	if _, err := s.SetNodeRules(ctx, n1.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}},
		Outbound: model.NodeRef(n1.ID), Backups: []model.OutboundRef{model.RelayRef(r.ID)}}}); err != nil {
		t.Fatal(err)
	}
	parts = refParts(t, s, func(tx *sql.Tx) ([]string, error) { return relayRefParts(ctx, tx, r.ID) })
	if !slices.Contains(parts, "「节点 n1 的规则」") {
		t.Fatalf("relayRefParts node rules: %v", parts)
	}
}

// A database at schema 12 (before 备用节点) migrates to 13 with empty lists.
func TestMigration14Backups(t *testing.T) {
	s, path := newStore(t)
	n := mkNode(t, s, "n", "")
	mkDevice(t, s, "d", "d", model.NodeRef(n.ID),
		model.Rule{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.NodeRef(n.ID)})
	if _, err := s.SetNodeRules(ctx, n.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: "direct"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGlobalRules(ctx, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: "direct"}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// (the 流量统计, v0.17 自定义分组 and v0.19 防 DNS 泄露 migrations are undone too, so they re-run on top)
	for _, q := range append(slices.Clone(undoProfileCopy), `ALTER TABLE devices DROP COLUMN backup_outbounds`, `ALTER TABLE rules DROP COLUMN backups`,
		`ALTER TABLE node_rules DROP COLUMN backups`, `ALTER TABLE global_rules DROP COLUMN backups`,
		`DROP TABLE gateway_traffic_hourly`, `DROP TABLE node_traffic_hourly`, `DROP TABLE node_traffic_daily`,
		`DROP TABLE host_traffic_hourly`, `ALTER TABLE server_extras DROP COLUMN traffic_mode`, `ALTER TABLE server_extras DROP COLUMN warn_pcts`,
		`ALTER TABLE rule_profiles DROP COLUMN "groups"`, `ALTER TABLE rule_profiles DROP COLUMN geoip_no_resolve`,
		`ALTER TABLE devices DROP COLUMN rule_profile_id`, `ALTER TABLE relays DROP COLUMN nat_ports`, `ALTER TABLE relays DROP COLUMN ssh_via_id`, `ALTER TABLE relays DROP COLUMN sub_port`, `ALTER TABLE relays DROP COLUMN sub_key`, `ALTER TABLE relays DROP COLUMN sub_hash`, `ALTER TABLE relays DROP COLUMN sub_dests`, `ALTER TABLE relays DROP COLUMN sub_fwd`, `ALTER TABLE relays DROP COLUMN port_range`, `ALTER TABLE relays DROP COLUMN keep_direct`, `ALTER TABLE subscribers DROP COLUMN ipv6_proxy`, `DROP TABLE request_log`, `DROP TABLE request_ignored`,
		`DROP TABLE subscriber_nodes`, `ALTER TABLE subscribers DROP COLUMN pick_nodes`,
		`DROP INDEX nodes_server_inbound`, `ALTER TABLE nodes DROP COLUMN via_twin`, `ALTER TABLE relays DROP COLUMN via_extra`, `ALTER TABLE nodes DROP COLUMN direct_twin`,
		`CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL`,
		fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-20)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	// v0.16 added two migrations on top of the 12 shipped before (备用节点,
	// then 流量统计); v0.17 one more (自定义分组); v0.19 and v0.20 one each;
	// v0.21 one more (NAT 端口), v0.25 one more (待处理请求), v0.27 one more
	// (连接方式), another one (订阅中转), one more (转发端口), one more (放行的端口区间)
	// and one more (保留直连节点), one more (我的网络有 IPv6); v0.30 one
	// more (直连节点 on the gateway); v0.31 two more (额外中转, 选择节点);
	// v0.32 one more (设备专用规则方案), then one more (家到服务器的延迟) and
	// one more (状态上报); v0.36 one more (提醒静默).
	if SchemaVersion() != 32 {
		t.Fatalf("schema version %d, want 32", SchemaVersion())
	}
	var ver int
	if err := s2.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != SchemaVersion() {
		t.Fatalf("user_version %d %v", ver, err)
	}
	devs, err := s2.ListDevices(ctx)
	if err != nil || len(devs) != 1 || devs[0].BackupOutbounds == nil || len(devs[0].BackupOutbounds) != 0 || devs[0].Rules[0].Backups != nil {
		t.Fatalf("migrated devices: %+v %v", devs, err)
	}
	ns, _ := s2.ListNodes(ctx)
	g, _ := s2.GetGlobalRules(ctx)
	if ns[0].Rules[0].Backups != nil || g[0].Backups != nil {
		t.Fatal("migrated rules must have no backups")
	}
}
