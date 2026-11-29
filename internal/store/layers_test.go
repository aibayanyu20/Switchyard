package store

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestMigrateFromV2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(ON)")
	db, err := sql.Open("sqlite", "file:"+sqliteURIPath(path)+"?"+q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:2] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	stmts := []string{
		`PRAGMA user_version = 2`,
		`INSERT INTO nodes(name, outbound, created_at, updated_at) VALUES ('hk', '{"type":"socks","server":"1.2.3.4","server_port":1080}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO devices(name, access, username, password, default_outbound, created_at, updated_at)
			VALUES ('old', 'socks5', 'old-1', 'pw', 'node:1', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open v2 db: %v", err)
	}
	defer s.Close()
	var ver int
	s.db.QueryRow("PRAGMA user_version").Scan(&ver)
	if ver != len(migrations) || len(migrations) < 3 {
		t.Fatalf("user_version = %d (migrations %d)", ver, len(migrations))
	}
	ds, err := s.ListDevices(ctx)
	if err != nil || len(ds) != 1 || !ds[0].InheritNodeRules || !ds[0].InheritGlobalRules {
		t.Fatalf("devices after migrate: %+v %v", ds, err)
	}
	ns, err := s.ListNodes(ctx)
	if err != nil || len(ns) != 1 || ns[0].Rules == nil || len(ns[0].Rules) != 0 {
		t.Fatalf("nodes after migrate: %+v %v", ns, err)
	}
	g, err := s.GetGlobalRules(ctx)
	if err != nil || g == nil || len(g) != 0 {
		t.Fatalf("global after migrate: %v %v", g, err)
	}
}

func TestNodeAndGlobalRules(t *testing.T) {
	s, _ := newStore(t)
	a := mkNode(t, s, "香港-01", "manual")
	b := mkNode(t, s, "b", "manual")
	if got, _ := s.GetNode(ctx, a.ID); got.Rules == nil || len(got.Rules) != 0 {
		t.Fatalf("fresh node rules %v", got.Rules)
	}
	before, _ := s.GetNode(ctx, a.ID)
	rules := []model.Rule{
		{ID: 77, Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"nf.example"}}, Outbound: "direct", Note: "奈飞"},
		{Enabled: false, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.OutboundRef("node:0" + strconv.FormatInt(a.ID, 10))}, // self ref, non-canonical
	}
	got, err := s.SetNodeRules(ctx, a.ID, rules)
	if err != nil || len(got) != 2 || got[0].ID == 77 || got[0].Note != "奈飞" || got[1].Enabled ||
		got[1].Outbound != model.NodeRef(a.ID) {
		t.Fatalf("SetNodeRules: %+v %v", got, err)
	}
	n, _ := s.GetNode(ctx, a.ID)
	if len(n.Rules) != 2 || !n.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("GetNode rules %+v updatedAt changed=%v", n.Rules, !n.UpdatedAt.Equal(before.UpdatedAt))
	}
	// UpdateNode keeps rules; CreateNodes ignores them.
	n.Name = "renamed"
	n.Rules = nil
	up, err := s.UpdateNode(ctx, n)
	if err != nil || len(up.Rules) != 2 {
		t.Fatalf("UpdateNode dropped rules: %+v %v", up.Rules, err)
	}
	created, err := s.CreateNodes(ctx, []model.Node{{Name: "c", Outbound: []byte(vlessOB), Rules: rules}})
	if err != nil || len(created[0].Rules) != 0 {
		t.Fatalf("CreateNodes kept rules: %+v", created[0].Rules)
	}
	if c, _ := s.GetNode(ctx, created[0].ID); len(c.Rules) != 0 {
		t.Fatalf("created node stored rules %+v", c.Rules)
	}
	ns, _ := s.ListNodes(ctx)
	for _, x := range ns {
		if x.Rules == nil || (x.ID == a.ID) != (len(x.Rules) == 2) {
			t.Fatalf("ListNodes rules for %d: %+v", x.ID, x.Rules)
		}
	}
	if _, err := s.SetNodeRules(ctx, 9999, rules); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	// Replace with empty.
	if got, err := s.SetNodeRules(ctx, b.ID, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}

	g, err := s.SetGlobalRules(ctx, []model.Rule{
		{Enabled: true, Match: model.RuleMatch{Domain: []string{"g"}}, Outbound: model.NodeRef(b.ID)},
		{Enabled: true, Match: model.RuleMatch{Domain: []string{"h"}}, Outbound: "block"},
	})
	if err != nil || len(g) != 2 || g[0].Match.Domain[0] != "g" {
		t.Fatalf("SetGlobalRules: %+v %v", g, err)
	}
	if g2, _ := s.GetGlobalRules(ctx); len(g2) != 2 || g2[1].Outbound != "block" {
		t.Fatalf("GetGlobalRules: %+v", g2)
	}

	// Device inherit flags persist through create + update.
	d, err := s.CreateDevice(ctx, model.Device{Name: "d", Username: "dd", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: "direct", Enabled: true, InheritNodeRules: true})
	if err != nil || !d.InheritNodeRules || d.InheritGlobalRules {
		t.Fatalf("create flags: %+v %v", d, err)
	}
	d.InheritNodeRules, d.InheritGlobalRules = false, true
	if d, err = s.UpdateDevice(ctx, d); err != nil || d.InheritNodeRules || !d.InheritGlobalRules {
		t.Fatalf("update flags: %+v %v", d, err)
	}

	// b is referenced by global rules → refuse.
	err = s.DeleteNode(ctx, b.ID)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "全局规则 / global rules") {
		t.Fatalf("delete b: %v", err)
	}
	// Reference b from a's rules too.
	if _, err := s.SetNodeRules(ctx, a.ID, []model.Rule{{Enabled: false, Match: model.RuleMatch{Domain: []string{"y"}}, Outbound: model.NodeRef(b.ID)}}); err != nil {
		t.Fatal(err)
	}
	err = s.DeleteNode(ctx, b.ID)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "节点规则 / node rules: renamed") {
		t.Fatalf("delete b (node rules): %v", err)
	}
	// a references only itself and b → deletable; its rules cascade.
	if _, err := s.SetNodeRules(ctx, a.ID, []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"y"}}, Outbound: model.NodeRef(a.ID)}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, a.ID); err != nil {
		t.Fatalf("delete self-referencing node: %v", err)
	}
	var cnt int
	s.db.QueryRow(`SELECT COUNT(*) FROM node_rules WHERE node_id=?`, a.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("node rules not cascaded: %d", cnt)
	}
	if _, err := s.SetGlobalRules(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, b.ID); err != nil {
		t.Fatalf("delete b after clearing refs: %v", err)
	}
}
