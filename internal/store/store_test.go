package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"switchyard/internal/model"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

var ctx = context.Background()

const vlessOB = `{"type":"vless","server":"la1.example.net","server_port":443,"uuid":"u","tls":{"enabled":true,"reality":{"enabled":true}}}`

func mkNode(t *testing.T, s *Store, name, source string) model.Node {
	t.Helper()
	ns, err := s.CreateNodes(ctx, []model.Node{{Name: name, Source: source, Outbound: json.RawMessage(vlessOB), Enabled: true}})
	if err != nil {
		t.Fatalf("CreateNodes: %v", err)
	}
	return ns[0]
}

func mkDevice(t *testing.T, s *Store, name, user string, def model.OutboundRef, rules ...model.Rule) model.Device {
	t.Helper()
	d, err := s.CreateDevice(ctx, model.Device{Name: name, Username: user, Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: def, Enabled: true, Rules: rules})
	if err != nil {
		t.Fatalf("CreateDevice: %v", err)
	}
	return d
}

func TestOpenPragmasAndReopen(t *testing.T) {
	s, path := newStore(t)
	var mode string
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}
	var bt, fk, ver int
	s.db.QueryRow("PRAGMA busy_timeout").Scan(&bt)
	s.db.QueryRow("PRAGMA foreign_keys").Scan(&fk)
	s.db.QueryRow("PRAGMA user_version").Scan(&ver)
	if bt != 5000 || fk != 1 || ver != len(migrations) {
		t.Fatalf("busy_timeout=%d foreign_keys=%d user_version=%d", bt, fk, ver)
	}
	mkDevice(t, s, "a", "aa", model.OutboundDirect)
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	ds, err := s2.ListDevices(ctx)
	if err != nil || len(ds) != 1 {
		t.Fatalf("after reopen: %v %v", ds, err)
	}
}

func TestNodesCRUD(t *testing.T) {
	s, _ := newStore(t)
	nodes, err := s.CreateNodes(ctx, []model.Node{
		{Name: "b1", Source: "b", Outbound: json.RawMessage(vlessOB), Enabled: true, ShareLink: "vless://x"},
		{Name: "a1", Source: "a", Outbound: json.RawMessage(`{"type":"hysteria2","server":"h","server_port":8443}`)},
		{Name: "m", Source: "", Outbound: json.RawMessage(`{"type":"vmess","server":"v","server_port":80,"transport":{"type":"ws"}}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if nodes[0].ID == 0 || nodes[0].CreatedAt.IsZero() || nodes[0].CreatedAt.Location().String() != "UTC" {
		t.Fatalf("bad returned node %+v", nodes[0])
	}
	sum := []struct{ proto, server, transport, security string }{
		{"vless", "la1.example.net", "", "reality"}, {"hysteria2", "h", "", "tls"}, {"vmess", "v", "ws", ""},
	}
	for i, w := range sum {
		n := nodes[i]
		if n.Protocol != w.proto || n.Server != w.server || n.Transport != w.transport || n.Security != w.security {
			t.Errorf("node %d summary = %s/%s/%s/%s", i, n.Protocol, n.Server, n.Transport, n.Security)
		}
	}
	list, err := s.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, n := range list {
		order = append(order, n.Name)
	}
	if got := strings.Join(order, ","); got != "m,a1,b1" {
		t.Errorf("order = %s, want m,a1,b1 (source, id)", got)
	}
	got, err := s.GetNode(ctx, nodes[0].ID)
	if err != nil || got.ShareLink != "vless://x" || !got.Enabled || got.LatencyMs != nil || got.LatencyAt != nil {
		t.Fatalf("GetNode = %+v, %v", got, err)
	}
	if string(got.Outbound) != vlessOB {
		t.Errorf("outbound round trip = %s", got.Outbound)
	}

	upd := got
	upd.Name, upd.Enabled = "renamed", false
	upd.Outbound = json.RawMessage(`{"type":"trojan","server":"t","server_port":443,"tls":{"enabled":true}}`)
	u, err := s.UpdateNode(ctx, upd)
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "renamed" || u.Enabled || u.Protocol != "trojan" || u.Security != "tls" || u.ShareLink != "vless://x" {
		t.Errorf("UpdateNode = %+v", u)
	}
	if _, err := s.UpdateNode(ctx, model.Node{ID: 9999, Outbound: json.RawMessage(vlessOB)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: %v", err)
	}

	if err := s.SetNodeLatency(ctx, u.ID, 58); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetNode(ctx, u.ID)
	if got.LatencyMs == nil || *got.LatencyMs != 58 || got.LatencyAt == nil {
		t.Errorf("latency = %v %v", got.LatencyMs, got.LatencyAt)
	}
	if err := s.SetNodeLatency(ctx, 9999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("latency missing: %v", err)
	}

	if err := s.DeleteNode(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNode(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted: %v", err)
	}
	if err := s.DeleteNode(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	empty, err := s.CreateNodes(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("empty create: %v %v", empty, err)
	}
}

func TestNodeOutboundValidation(t *testing.T) {
	s, _ := newStore(t)
	n := mkNode(t, s, "ok", "")
	cases := []struct {
		name, ob string
	}{
		{"empty", ``},
		{"array", `[1,2]`},
		{"string", `"vless"`},
		{"null", `null`},
		{"no type", `{"server":"x"}`},
		{"invalid json", `{"type":`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.CreateNodes(ctx, []model.Node{{Name: "x", Outbound: json.RawMessage(c.ob)}}); err == nil {
				t.Error("CreateNodes accepted bad outbound")
			}
			bad := n
			bad.Outbound = json.RawMessage(c.ob)
			if _, err := s.UpdateNode(ctx, bad); err == nil {
				t.Error("UpdateNode accepted bad outbound")
			}
		})
	}
	// a bad node in a batch inserts nothing
	_, err := s.CreateNodes(ctx, []model.Node{{Name: "good", Outbound: json.RawMessage(vlessOB)}, {Name: "bad", Outbound: json.RawMessage(`{}`)}})
	if err == nil {
		t.Fatal("batch with bad node accepted")
	}
	list, _ := s.ListNodes(ctx)
	if len(list) != 1 {
		t.Errorf("nodes after failed batch = %d, want 1", len(list))
	}
}

func TestDevicesCRUDAndRules(t *testing.T) {
	s, _ := newStore(t)
	n := mkNode(t, s, "n", "")
	rules := []model.Rule{
		{ID: 77, Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}, Outbound: model.NodeRef(n.ID), Note: "first"},
		{Enabled: false, Match: model.RuleMatch{GeoIP: []string{"cn"}, Port: []int{443}}, Outbound: model.OutboundDirect},
		{Enabled: true, Match: model.RuleMatch{Network: "udp"}, Outbound: model.OutboundBlock, Note: "third"},
	}
	d := mkDevice(t, s, "笔记本", "laptop", model.OutboundDirect, rules...)
	if d.ID == 0 || len(d.Rules) != 3 || d.CreatedAt.IsZero() {
		t.Fatalf("created = %+v", d)
	}
	if d.Rules[0].ID == 77 || d.Rules[0].Note != "first" || d.Rules[2].Note != "third" || d.Rules[1].Enabled {
		t.Errorf("rules = %+v", d.Rules)
	}
	if d.Rules[1].Match.GeoIP[0] != "cn" || d.Rules[1].Match.Port[0] != 443 {
		t.Errorf("match round trip = %+v", d.Rules[1].Match)
	}

	empty := mkDevice(t, s, "vm", "vm-1", model.NodeRef(n.ID))
	if empty.Rules == nil {
		t.Error("Rules nil on create")
	}
	b, _ := json.Marshal(empty)
	if !strings.Contains(string(b), `"rules":[]`) {
		t.Errorf("json = %s", b)
	}

	list, err := s.ListDevices(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v %v", list, err)
	}
	if list[1].Rules == nil || len(list[0].Rules) != 3 || list[0].Rules[0].Note != "first" {
		t.Errorf("list rules = %+v / %+v", list[0].Rules, list[1].Rules)
	}

	// UpdateDevice keeps rules
	d.Note, d.Enabled, d.Password = "hello", false, "pw2"
	u, err := s.UpdateDevice(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if u.Note != "hello" || u.Enabled || u.Password != "pw2" || len(u.Rules) != 3 {
		t.Errorf("updated = %+v", u)
	}
	if _, err := s.UpdateDevice(ctx, model.Device{ID: 999, Name: "z", Username: "zz"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: %v", err)
	}

	// ReplaceRules reorders
	rev := []model.Rule{rules[2], rules[0]}
	got, err := s.ReplaceRules(ctx, d.ID, rev)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Note != "third" || got[1].Note != "first" {
		t.Errorf("replaced = %+v", got)
	}
	g, _ := s.GetDevice(ctx, d.ID)
	if len(g.Rules) != 2 || g.Rules[0].Note != "third" {
		t.Errorf("after replace = %+v", g.Rules)
	}
	got, err = s.ReplaceRules(ctx, d.ID, nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("replace with nil = %v %v", got, err)
	}
	if _, err := s.ReplaceRules(ctx, 999, rules); !errors.Is(err, ErrNotFound) {
		t.Errorf("replace missing: %v", err)
	}

	if err := s.DeleteDevice(ctx, empty.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDevice(ctx, empty.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted: %v", err)
	}
	if err := s.DeleteDevice(ctx, empty.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
}

func TestDeviceConflicts(t *testing.T) {
	s, _ := newStore(t)
	a := mkDevice(t, s, "alpha", "alpha", model.OutboundDirect)
	mkDevice(t, s, "beta", "beta", model.OutboundDirect)
	cases := []struct {
		name     string
		dev      model.Device
		update   bool
		wantWord string
	}{
		{"create dup name", model.Device{Name: "alpha", Username: "new1"}, false, "device name"},
		{"create dup username", model.Device{Name: "new", Username: "beta"}, false, "username"},
		{"update to dup name", model.Device{ID: a.ID, Name: "beta", Username: "alpha"}, true, "device name"},
		{"update to dup username", model.Device{ID: a.ID, Name: "alpha", Username: "beta"}, true, "username"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var err error
			if c.update {
				_, err = s.UpdateDevice(ctx, c.dev)
			} else {
				_, err = s.CreateDevice(ctx, c.dev)
			}
			if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), c.wantWord) {
				t.Errorf("err = %v, want ErrConflict naming %q", err, c.wantWord)
			}
		})
	}
	list, _ := s.ListDevices(ctx)
	if len(list) != 2 {
		t.Errorf("devices = %d", len(list))
	}
}

func TestRuleCascade(t *testing.T) {
	s, _ := newStore(t)
	d := mkDevice(t, s, "d", "dd", model.OutboundDirect,
		model.Rule{Enabled: true, Match: model.RuleMatch{Domain: []string{"a.com"}}, Outbound: model.OutboundBlock})
	var c int
	s.db.QueryRow("SELECT COUNT(*) FROM rules").Scan(&c)
	if c != 1 {
		t.Fatalf("rules = %d", c)
	}
	if err := s.DeleteDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	s.db.QueryRow("SELECT COUNT(*) FROM rules").Scan(&c)
	if c != 0 {
		t.Errorf("rules after cascade = %d", c)
	}
}

func TestDeleteNodeReferenced(t *testing.T) {
	s, _ := newStore(t)
	n1 := mkNode(t, s, "n1", "")
	n2 := mkNode(t, s, "n2", "")
	n3 := mkNode(t, s, "n3", "")
	free := mkNode(t, s, "free", "")
	mkDevice(t, s, "byDefault", "d1", model.NodeRef(n1.ID))
	mkDevice(t, s, "byRule", "d2", model.OutboundDirect,
		model.Rule{Enabled: false, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.NodeRef(n2.ID)})
	mkDevice(t, s, "both", "d3", model.NodeRef(n2.ID),
		model.Rule{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.NodeRef(n2.ID)})
	st, _ := s.GetSettings(ctx)
	st.RuleSetDetour = model.NodeRef(n3.ID)
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		id      int64
		want    []string
		notWant []string
	}{
		{"default outbound", n1.ID, []string{"byDefault"}, []string{"byRule", "both"}},
		{"rule outbound", n2.ID, []string{"both, byRule"}, []string{"byDefault"}},
		{"settings", n3.ID, []string{"ruleSetDetour"}, []string{"devices"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := s.DeleteNode(ctx, c.id)
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("err = %v", err)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q missing %q", err, w)
				}
			}
			for _, w := range c.notWant {
				if strings.Contains(err.Error(), w) {
					t.Errorf("%q should not contain %q", err, w)
				}
			}
			if _, err := s.GetNode(ctx, c.id); err != nil {
				t.Errorf("node deleted anyway: %v", err)
			}
		})
	}
	if err := s.DeleteNode(ctx, free.ID); err != nil {
		t.Errorf("free node: %v", err)
	}
	// node:1 must not match node:10-style prefixes: create many nodes
	var ids []int64
	for i := 0; i < 8; i++ {
		ids = append(ids, mkNode(t, s, fmt.Sprint(i), "").ID)
	}
	mkDevice(t, s, "ten", "d10", model.NodeRef(ids[len(ids)-1]))
	if err := s.DeleteNode(ctx, ids[0]); err != nil {
		t.Errorf("unrelated node delete: %v", err)
	}
}

func TestSettingsDefaultsBackfill(t *testing.T) {
	s, _ := newStore(t)
	def := model.DefaultSettings()
	got, err := s.GetSettings(ctx)
	// v0.11: a new database also carries the seeded rule library
	seeded := def
	for _, ls := range model.RuleLibrary {
		seeded.RuleSets = append(seeded.RuleSets, ls.UserRuleSet)
	}
	if err != nil || !reflect.DeepEqual(got, seeded) {
		t.Fatalf("seed = %+v %v", got, err)
	}
	custom := def
	custom.ProxyPort, custom.PublicHost, custom.LogLevel = 2080, "1.2.3.4", "debug"
	if err := s.SaveSettings(ctx, custom); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSettings(ctx); !reflect.DeepEqual(got, custom) {
		t.Errorf("round trip = %+v", got)
	}
	cases := []struct {
		name string
		raw  string
		want func(model.Settings) model.Settings
	}{
		{"older row missing fields", `{"proxyPort":3000,"logLevel":"info"}`, func(d model.Settings) model.Settings {
			d.ProxyPort, d.LogLevel = 3000, "info"
			return d
		}},
		{"empty object", `{}`, func(d model.Settings) model.Settings { return d }},
		{"zero values", `{"proxyPort":0,"dnsDirect":"","ruleSetDetour":""}`, func(d model.Settings) model.Settings { return d }},
		{"v0.6 http latency URL upgraded", `{"latencyTestUrl":"http://cp.cloudflare.com/"}`, func(d model.Settings) model.Settings {
			d.LatencyTestURL = "https://cp.cloudflare.com/"
			return d
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := s.db.Exec(`UPDATE settings SET data=? WHERE id=1`, c.raw); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if w := c.want(def); !reflect.DeepEqual(got, w) {
				t.Errorf("got %+v\nwant %+v", got, w)
			}
		})
	}
}

func TestConfigVersions(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.LastAppliedConfig(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty last applied: %v", err)
	}
	if _, err := s.GetConfigVersion(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing version: %v", err)
	}
	var lastApplied int64
	for i := 1; i <= 60; i++ {
		status := "applied"
		if i%7 == 0 {
			status = "check_failed"
		}
		v, err := s.AddConfigVersion(ctx, model.ConfigVersion{Reason: fmt.Sprint("r", i), Status: status, Config: fmt.Sprintf(`{"n":%d}`, i)})
		if err != nil {
			t.Fatal(err)
		}
		if v.ID != int64(i) || v.CreatedAt.IsZero() {
			t.Fatalf("version = %+v", v)
		}
		if status == "applied" {
			lastApplied = v.ID
		}
	}
	var c int
	s.db.QueryRow("SELECT COUNT(*) FROM config_versions").Scan(&c)
	if c != 50 {
		t.Errorf("kept %d, want 50", c)
	}
	list, err := s.ListConfigVersions(ctx, 0)
	if err != nil || len(list) != 50 || list[0].ID != 60 || list[49].ID != 11 {
		t.Fatalf("list len=%d err=%v", len(list), err)
	}
	for _, v := range list {
		if v.Config != "" {
			t.Fatal("list includes config")
		}
	}
	if l, _ := s.ListConfigVersions(ctx, 5); len(l) != 5 || l[0].ID != 60 {
		t.Errorf("limit 5 = %v", l)
	}
	if _, err := s.GetConfigVersion(ctx, 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("pruned version still there: %v", err)
	}
	v, err := s.GetConfigVersion(ctx, 42)
	if err != nil || v.Config != `{"n":42}` || v.Reason != "r42" {
		t.Errorf("get 42 = %+v %v", v, err)
	}
	la, err := s.LastAppliedConfig(ctx)
	if err != nil || la.ID != lastApplied || la.Config == "" {
		t.Errorf("last applied = %+v %v (want %d)", la, err, lastApplied)
	}
	if lastApplied != 60 {
		t.Fatalf("test setup: %d", lastApplied)
	}
	s.AddConfigVersion(ctx, model.ConfigVersion{Status: "start_failed", Error: "boom"})
	if la, _ := s.LastAppliedConfig(ctx); la.ID != 60 {
		t.Errorf("last applied after failure = %d", la.ID)
	}
}

func TestAdminPassword(t *testing.T) {
	s, _ := newStore(t)
	if h, err := s.AdminPasswordHash(ctx); err != nil || h != "" {
		t.Fatalf("initial = %q %v", h, err)
	}
	for _, h := range []string{"$2a$hash1", "$2a$hash2"} {
		if err := s.SetAdminPasswordHash(ctx, h); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.AdminPasswordHash(ctx); got != h {
			t.Errorf("got %q want %q", got, h)
		}
	}
}

func TestAdminAccountAndSetupToken(t *testing.T) {
	s, path := newStore(t)
	// Legacy install: only a hash, no username key -> "admin".
	if u, err := s.AdminUsername(ctx); err != nil || u != DefaultAdminUsername {
		t.Fatalf("default username = %q %v", u, err)
	}
	if tok, exp, err := s.SetupToken(ctx); err != nil || tok != "" || !exp.IsZero() {
		t.Fatalf("initial token = %q %v %v", tok, exp, err)
	}

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	n := 0
	gen := func() string { n++; return fmt.Sprintf("tok%d", n) }
	tok, exp, created, err := s.EnsureSetupToken(ctx, gen, now, 24*time.Hour, false)
	if err != nil || tok != "tok1" || !created || !exp.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("ensure #1 = %q %v %v %v", tok, exp, created, err)
	}
	// Still valid: reused (restarts print the same link).
	tok, _, created, err = s.EnsureSetupToken(ctx, gen, now.Add(23*time.Hour), 24*time.Hour, false)
	if err != nil || tok != "tok1" || created {
		t.Fatalf("ensure reuse = %q %v %v", tok, created, err)
	}
	// forceNew rotates.
	tok, _, created, _ = s.EnsureSetupToken(ctx, gen, now, 24*time.Hour, true)
	if tok != "tok2" || !created {
		t.Fatalf("ensure -new = %q %v", tok, created)
	}
	// Expired: regenerated.
	tok, exp, created, _ = s.EnsureSetupToken(ctx, gen, now.Add(25*time.Hour), 24*time.Hour, false)
	if tok != "tok3" || !created || !exp.Equal(now.Add(49*time.Hour)) {
		t.Fatalf("ensure expired = %q %v %v", tok, exp, created)
	}
	if got, gotExp, _ := s.SetupToken(ctx); got != "tok3" || !gotExp.Equal(exp) {
		t.Fatalf("SetupToken = %q %v", got, gotExp)
	}
	if err := s.SetSetupToken(ctx, "manual", now); err != nil {
		t.Fatal(err)
	}
	if got, gotExp, _ := s.SetupToken(ctx); got != "manual" || !gotExp.Equal(now) {
		t.Fatalf("SetSetupToken round trip = %q %v", got, gotExp)
	}

	// Claiming the instance consumes the token.
	if err := s.SetAdminAccount(ctx, "Alice_1", "$2a$hash"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.AdminUsername(ctx); u != "Alice_1" {
		t.Errorf("username = %q", u)
	}
	if h, _ := s.AdminPasswordHash(ctx); h != "$2a$hash" {
		t.Errorf("hash = %q", h)
	}
	if tok, _, _ := s.SetupToken(ctx); tok != "" {
		t.Errorf("token not consumed: %q", tok)
	}
	if _, _, _, err := s.EnsureSetupToken(ctx, gen, now, time.Hour, false); !errors.Is(err, ErrConflict) {
		t.Errorf("ensure after setup = %v, want ErrConflict", err)
	}

	if l, err := s.WebListen(ctx); err != nil || l != "" {
		t.Fatalf("web listen initial = %q %v", l, err)
	}
	if err := s.SetWebListen(ctx, "0.0.0.0:8880"); err != nil {
		t.Fatal(err)
	}
	// Survives a reopen (no schema change needed).
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if l, _ := s2.WebListen(ctx); l != "0.0.0.0:8880" {
		t.Errorf("web listen = %q", l)
	}
	if u, _ := s2.AdminUsername(ctx); u != "Alice_1" {
		t.Errorf("username after reopen = %q", u)
	}
}

func TestConcurrent(t *testing.T) {
	s, _ := newStore(t)
	n := mkNode(t, s, "n", "")
	var wg sync.WaitGroup
	errs := make(chan error, 1000)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				d, err := s.CreateDevice(ctx, model.Device{Name: fmt.Sprintf("d%d-%d", g, i), Username: fmt.Sprintf("u%d-%d", g, i),
					DefaultOutbound: model.NodeRef(n.ID), Enabled: true,
					Rules: []model.Rule{{Enabled: true, Match: model.RuleMatch{Domain: []string{"a"}}, Outbound: model.OutboundDirect}}})
				if err != nil {
					errs <- err
					continue
				}
				if _, err := s.ReplaceRules(ctx, d.ID, d.Rules); err != nil {
					errs <- err
				}
				if err := s.SetNodeLatency(ctx, n.ID, i); err != nil {
					errs <- err
				}
				if _, err := s.ListDevices(ctx); err != nil {
					errs <- err
				}
				if _, err := s.AddConfigVersion(ctx, model.ConfigVersion{Status: "applied"}); err != nil {
					errs <- err
				}
				if _, err := s.GetSettings(ctx); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	// contended unique username
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.CreateDevice(ctx, model.Device{Name: fmt.Sprint("dup", g), Username: "same"})
			if err != nil && !errors.Is(err, ErrConflict) {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	list, _ := s.ListDevices(ctx)
	if len(list) != 161 {
		t.Errorf("devices = %d, want 161", len(list))
	}
	vs, _ := s.ListConfigVersions(ctx, 100)
	if len(vs) != 50 {
		t.Errorf("versions = %d", len(vs))
	}
}

func TestOpenSpecialCharPaths(t *testing.T) {
	cases := []struct{ name, dir string }{
		{"hash", "a#b"},
		{"question", "x?y"},
		{"percent", "p%41q"},
		{"space", "with space"},
		{"mixed", "m%2#3?z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, c.dir)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "sy.db")
			s, err := Open(path)
			if err != nil {
				t.Fatalf("Open(%q): %v", path, err)
			}
			mkDevice(t, s, "a", "aa", model.OutboundDirect)
			s.Close()
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("db not at exact path: %v", err)
			}
			entries, _ := os.ReadDir(root)
			if len(entries) != 1 || entries[0].Name() != c.dir {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Fatalf("stray files in parent: %v", names)
			}
			s2, err := Open(path)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			defer s2.Close()
			if ds, err := s2.ListDevices(ctx); err != nil || len(ds) != 1 {
				t.Fatalf("after reopen: %v %v", ds, err)
			}
		})
	}
}

func TestNonCanonicalNodeRefs(t *testing.T) {
	s, _ := newStore(t)
	n := mkNode(t, s, "n", "")
	other := mkNode(t, s, "other", "")
	id := fmt.Sprint(n.ID)
	cases := []struct {
		name  string
		setup func(t *testing.T) // creates a reference to n via a non-canonical ref
		check func(t *testing.T) // asserts it was stored canonically
		undo  func(t *testing.T)
	}{
		{
			name: "device default",
			setup: func(t *testing.T) {
				mkDevice(t, s, "dd", "dd", model.OutboundRef("node:0"+id))
			},
			check: func(t *testing.T) {
				ds, _ := s.ListDevices(ctx)
				if ds[0].DefaultOutbound != model.NodeRef(n.ID) {
					t.Errorf("stored %q", ds[0].DefaultOutbound)
				}
			},
			undo: func(t *testing.T) {
				ds, _ := s.ListDevices(ctx)
				s.DeleteDevice(ctx, ds[0].ID)
			},
		},
		{
			name: "rule outbound",
			setup: func(t *testing.T) {
				mkDevice(t, s, "rr", "rr", model.OutboundDirect,
					model.Rule{Enabled: true, Match: model.RuleMatch{Domain: []string{"x"}}, Outbound: model.OutboundRef("node:+" + id)})
			},
			check: func(t *testing.T) {
				ds, _ := s.ListDevices(ctx)
				if ds[0].Rules[0].Outbound != model.NodeRef(n.ID) {
					t.Errorf("stored %q", ds[0].Rules[0].Outbound)
				}
			},
			undo: func(t *testing.T) {
				ds, _ := s.ListDevices(ctx)
				s.DeleteDevice(ctx, ds[0].ID)
			},
		},
		{
			name: "settings detour",
			setup: func(t *testing.T) {
				st, _ := s.GetSettings(ctx)
				st.RuleSetDetour = model.OutboundRef("node:00" + id)
				if err := s.SaveSettings(ctx, st); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T) {
				st, _ := s.GetSettings(ctx)
				if st.RuleSetDetour != model.NodeRef(n.ID) {
					t.Errorf("stored %q", st.RuleSetDetour)
				}
			},
			undo: func(t *testing.T) {
				st, _ := s.GetSettings(ctx)
				st.RuleSetDetour = model.OutboundDirect
				s.SaveSettings(ctx, st)
			},
		},
		{
			name: "legacy raw row",
			setup: func(t *testing.T) {
				d := mkDevice(t, s, "legacy", "lg", model.OutboundDirect)
				if _, err := s.db.Exec(`UPDATE devices SET default_outbound=? WHERE id=?`, "node:0"+id, d.ID); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T) {},
			undo: func(t *testing.T) {
				ds, _ := s.ListDevices(ctx)
				s.DeleteDevice(ctx, ds[0].ID)
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.setup(t)
			c.check(t)
			if err := s.DeleteNode(ctx, n.ID); !errors.Is(err, ErrConflict) {
				t.Fatalf("DeleteNode err = %v, want ErrConflict", err)
			}
			if err := s.DeleteNode(ctx, other.ID+100); !errors.Is(err, ErrNotFound) {
				t.Fatalf("missing node err = %v", err)
			}
			c.undo(t)
		})
	}
	if err := s.DeleteNode(ctx, n.ID); err != nil {
		t.Fatalf("unreferenced delete: %v", err)
	}
}
