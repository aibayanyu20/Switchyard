package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"switchyard/internal/model"
)

// undoProfileCopy undoes the v0.32 设备专用规则方案 migration and the
// 家到服务器的延迟, 状态上报 and 提醒静默 ones after it (tests that downgrade a database
// to an older schema run it first).
var undoProfileCopy = []string{`DROP TABLE alert_quiet`, `ALTER TABLE relays DROP COLUMN report_hash`, `DROP TABLE server_ping_rounds`, `DROP INDEX rule_profiles_owner`,
	`ALTER TABLE rule_profiles DROP COLUMN owner_device_id`, `ALTER TABLE rule_profiles DROP COLUMN copied_from_id`,
	`ALTER TABLE rule_profiles DROP COLUMN copied_from_name`, `ALTER TABLE rule_profiles DROP COLUMN copied_at`}

// homeProfile is a profile with every field set: 3 rules (one disabled,
// notes, a rule set), groups 3 and 7 (a select group with group:7 as a
// member), final group:3, inherit / exclude global, 防 DNS 泄露.
func homeProfile(t *testing.T, s *Store, name string) model.RuleProfile {
	t.Helper()
	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: name, InheritGlobal: true, ExcludeGlobal: []int64{4, 9},
		FinalTarget: "group:3", GeoIPNoResolve: true,
		Groups: []model.ProfileGroup{
			{ID: 3, Name: "选", Kind: model.GroupKindSelect, Members: []string{"group:7", "direct"}, Include: []string{"us"}},
			{ID: 7, Name: "快", Kind: model.GroupKindURLTest, Members: []string{"proxy"}, Exclude: []string{"x"}},
		},
		Rules: []model.ProfileRule{
			{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}, Target: "group:3", Note: "AI"},
			{Enabled: false, Match: model.RuleMatch{RuleSet: []string{"mine"}}, Target: "group:7", Note: "关着"},
			{Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func useProfile(t *testing.T, s *Store, d model.Device, id *int64) (model.Device, error) {
	t.Helper()
	cur, err := s.GetDevice(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	cur.RuleProfileID = id
	return s.UpdateDevice(ctx, cur)
}

func mustUse(t *testing.T, s *Store, d model.Device, id int64) model.Device {
	t.Helper()
	d, err := useProfile(t, s, d, &id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// content is the part of a profile a copy must keep (rules without ids).
func content(p model.RuleProfile) string {
	rules := slices.Clone(p.Rules)
	for i := range rules {
		rules[i].ID = 0
	}
	b, _ := json.Marshal([]any{p.InheritGlobal, p.ExcludeGlobal, p.FinalTarget, p.GeoIPNoResolve, p.Groups, rules})
	return string(b)
}

func copyCode(err error) string {
	var ce *ProfileCopyError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func TestCopyRuleProfileForDevice(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mkDevice(t, s, "pc", "pc", "direct")
	if _, err := s.CopyRuleProfileForDevice(ctx, d.ID); copyCode(err) != "no_rule_profile" || !errors.Is(err, ErrConflict) {
		t.Fatalf("no profile: %v", err)
	}
	if _, err := s.CopyRuleProfileForDevice(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no device: %v", err)
	}
	d = mustUse(t, s, d, src.ID)
	before := time.Now().Add(-time.Second)
	cp, err := s.CopyRuleProfileForDevice(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.ID == src.ID || cp.Name != "家用 · pc" || content(cp) != content(src) {
		t.Fatalf("copy %+v\nsrc %+v", cp, src)
	}
	gs, _ := json.Marshal(src.Groups)
	gc, _ := json.Marshal(cp.Groups)
	if string(gs) != string(gc) {
		t.Fatalf("groups %s != %s", gc, gs)
	}
	if !cp.Private() || *cp.OwnerDeviceID != d.ID || cp.OwnerDeviceName != "pc" || cp.CopiedFromID == nil || *cp.CopiedFromID != src.ID ||
		cp.CopiedFromName != "家用" || cp.CopiedAt == nil || cp.CopiedAt.Before(before) {
		t.Fatalf("copy meta %+v", cp)
	}
	for i := range cp.Rules {
		if cp.Rules[i].ID == src.Rules[i].ID {
			t.Fatal("rule ids must be new")
		}
	}
	got, _ := s.GetDevice(ctx, d.ID)
	if got.RuleProfileID == nil || *got.RuleProfileID != cp.ID || got.Profile == nil || !got.Profile.Private() {
		t.Fatalf("device %+v", got)
	}
	again, _ := s.GetRuleProfile(ctx, src.ID)
	if content(again) != content(src) || again.Private() || again.CopiedFromID != nil || !again.UpdatedAt.Equal(src.UpdatedAt) {
		t.Fatalf("source changed %+v", again)
	}
	if _, err := s.CopyRuleProfileForDevice(ctx, d.ID); copyCode(err) != "already_private" {
		t.Fatalf("again: %v", err)
	}
	// one copy per device, enforced by the index too
	if _, err := s.db.Exec(`INSERT INTO rule_profiles (name, created_at, updated_at, owner_device_id) VALUES ('x', 'a', 'a', ?)`, d.ID); err == nil {
		t.Fatal("second private profile of one device")
	}
	all, err := s.ListRuleProfiles(ctx)
	if err != nil || len(all) != 2 || all[0].Private() || !all[1].Private() || all[1].OwnerDeviceName != "pc" {
		t.Fatalf("list %+v %v", all, err)
	}
	// a clash with a shared profile's name
	if _, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "家用 · tv"}); err != nil {
		t.Fatal(err)
	}
	tv := mustUse(t, s, mkDevice(t, s, "tv", "tv", "direct"), src.ID)
	if cp2, err := s.CopyRuleProfileForDevice(ctx, tv.ID); err != nil || cp2.Name != "家用 · tv (2)" {
		t.Fatalf("clash %+v %v", cp2, err)
	}
}

func TestPrivateProfileName(t *testing.T) {
	taken := map[string]bool{}
	f := func(n string) (bool, error) { return taken[n], nil }
	if n, _ := privateProfileName("家用", "我的电脑", f); n != "家用 · 我的电脑" {
		t.Fatal(n)
	}
	taken["家用 · 我的电脑"] = true
	taken["家用 · 我的电脑 (2)"] = true
	if n, _ := privateProfileName("家用", "我的电脑", f); n != "家用 · 我的电脑 (3)" {
		t.Fatal(n)
	}
	long := strings.Repeat("长", 64)
	for _, c := range [][2]string{{long, "pc"}, {"家用", long}, {long, long}, {"a", strings.Repeat("b", 70)}} {
		n, _ := privateProfileName(c[0], c[1], f)
		if utf8.RuneCountInString(n) > 64 || !strings.Contains(n, " · ") {
			t.Fatalf("%q: %d runes", n, utf8.RuneCountInString(n))
		}
		if c[1] == "pc" && !strings.HasSuffix(n, " · pc") {
			t.Fatalf("the source is cut first: %q", n)
		}
		taken[n] = true
		n2, _ := privateProfileName(c[0], c[1], f)
		if utf8.RuneCountInString(n2) > 64 || !strings.HasSuffix(n2, " (2)") {
			t.Fatalf("suffix %q", n2)
		}
		if !autoPrivateName(n2, c[0], c[1]) || autoPrivateName(n2+"x", c[0], c[1]) {
			t.Fatalf("autoPrivateName %q", n2)
		}
	}
}

func TestPrivateProfileGuards(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	a := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	b := mustUse(t, s, mkDevice(t, s, "tv", "tv", "direct"), src.ID)
	cp, err := s.CopyRuleProfileForDevice(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// another device, a new device, a subscriber: refused
	if _, err := useProfile(t, s, b, &cp.ID); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "是设备「pc」专用的") {
		t.Fatalf("other device: %v", err)
	}
	if _, err := s.CreateDevice(ctx, model.Device{Name: "new", Username: "new", Password: "pw", Access: model.AccessSOCKS5,
		DefaultOutbound: "direct", RuleProfileID: &cp.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("new device: %v", err)
	}
	if _, err := s.SaveSubscriber(ctx, model.Subscriber{Name: "u", TokenSealed: []byte{1}, TokenHash: "h", RuleProfileID: &cp.ID}); !errors.Is(err, ErrConflict) ||
		!strings.Contains(err.Error(), "订阅用户不能用") {
		t.Fatalf("subscriber: %v", err)
	}
	x, err := s.SaveSubscriber(ctx, model.Subscriber{Name: "u", TokenSealed: []byte{1}, TokenHash: "h", RuleProfileID: &src.ID})
	if err != nil {
		t.Fatal(err)
	}
	x.RuleProfileID = &cp.ID
	if _, err := s.SaveSubscriber(ctx, x); !errors.Is(err, ErrConflict) {
		t.Fatalf("subscriber update: %v", err)
	}
	// the owner keeps it through other edits
	cur, _ := s.GetDevice(ctx, a.ID)
	cur.Note = "x"
	if got, err := s.UpdateDevice(ctx, cur); err != nil || *got.RuleProfileID != cp.ID {
		t.Fatalf("same id: %+v %v", got, err)
	}
	if _, err := s.GetRuleProfile(ctx, cp.ID); err != nil {
		t.Fatal("copy gone after an unrelated edit")
	}
	// deleting a used private profile is refused like any used one
	if err := s.DeleteRuleProfile(ctx, cp.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete: %v", err)
	}
}

func TestPrivateProfileSwitchAway(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	other, _ := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "办公"})
	for _, to := range []*int64{&other.ID, nil} {
		d := mustUse(t, s, mkDevice(t, s, fmt.Sprint("d", to == nil), fmt.Sprint("u", to == nil), "direct"), src.ID)
		cp, err := s.CopyRuleProfileForDevice(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := useProfile(t, s, d, to)
		if err != nil {
			t.Fatal(err)
		}
		if (to == nil) != (got.RuleProfileID == nil) {
			t.Fatalf("device %+v", got)
		}
		if _, err := s.GetRuleProfile(ctx, cp.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("copy kept: %v", err)
		}
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM rule_profile_rules WHERE profile_id=?`, cp.ID).Scan(&n)
		if n != 0 {
			t.Fatal("rules of the copy kept")
		}
	}
}

func TestPrivateProfileRename(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	cp, _ := s.CopyRuleProfileForDevice(ctx, d.ID)
	cur, _ := s.GetDevice(ctx, d.ID)
	cur.Name = "laptop"
	if _, err := s.UpdateDevice(ctx, cur); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetRuleProfile(ctx, cp.ID); p.Name != "家用 · laptop" || p.OwnerDeviceName != "laptop" || !p.UpdatedAt.After(cp.UpdatedAt) {
		t.Fatalf("auto name not followed (or updatedAt kept, so an open editor would write the old name back): %+v", p)
	}
	// a name the user typed is kept
	p, _ := s.GetRuleProfile(ctx, cp.ID)
	p.Name = "我自己的"
	if _, err := s.SaveRuleProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	cur.Name = "pc2"
	if _, err := s.UpdateDevice(ctx, cur); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetRuleProfile(ctx, cp.ID); p.Name != "我自己的" {
		t.Fatalf("user name changed: %+v", p)
	}
	// a renamed source is not followed (the join shows its current name)
	src.Name = "家里"
	if _, err := s.SaveRuleProfile(ctx, src); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetRuleProfile(ctx, cp.ID); p.Name != "我自己的" || p.CopiedFromName != "家里" {
		t.Fatalf("after source rename: %+v", p)
	}
}

func TestPrivateProfileDeleteDevice(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	cp, _ := s.CopyRuleProfileForDevice(ctx, d.ID)
	if err := s.DeleteDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRuleProfile(ctx, cp.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("copy kept: %v", err)
	}
	if _, err := s.GetRuleProfile(ctx, src.ID); err != nil {
		t.Fatal("source deleted")
	}
}

func TestPrivateProfileSourceDeleted(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	cp, _ := s.CopyRuleProfileForDevice(ctx, d.ID)
	if err := s.DeleteRuleProfile(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetRuleProfile(ctx, cp.ID)
	if err != nil || p.CopiedFromID != nil || p.CopiedFromName != "家用" || content(p) != content(cp) {
		t.Fatalf("copy after source delete %+v %v", p, err)
	}
	if _, err := s.RecopyDeviceProfile(ctx, d.ID); copyCode(err) != "source_deleted" || !strings.Contains(err.Error(), "「家用」已经删除，不能重新复制") {
		t.Fatalf("recopy: %v", err)
	}
	if _, _, err := s.RevertDeviceProfile(ctx, d.ID); copyCode(err) != "source_deleted" || !strings.Contains(err.Error(), "请在上面换一个方案") {
		t.Fatalf("revert: %v", err)
	}
	// a new profile reusing the old id never revives the link
	if _, err := s.GetRuleProfile(ctx, cp.ID); err != nil {
		t.Fatal(err)
	}
}

// v0.32 review: a source renamed after the copy and then deleted leaves its
// LAST name in the copy's captions, not the one it had when copied.
func TestPrivateProfileSourceRenamedThenDeleted(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	cp, _ := s.CopyRuleProfileForDevice(ctx, d.ID)
	other := mustUse(t, s, mkDevice(t, s, "tv", "tv", "direct"), homeProfile(t, s, "办公").ID)
	ocp, _ := s.CopyRuleProfileForDevice(ctx, other.ID)
	src.Name = "家庭"
	if _, err := s.SaveRuleProfile(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRuleProfile(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.GetRuleProfile(ctx, cp.ID); p.CopiedFromID != nil || p.CopiedFromName != "家庭" {
		t.Fatalf("source name after delete: %+v", p)
	}
	if p, _ := s.GetRuleProfile(ctx, ocp.ID); p.CopiedFromID == nil || p.CopiedFromName != "办公" {
		t.Fatalf("another copy touched: %+v", p)
	}
}

// v0.32 review: the 兜底 of a private copy is hidden and never used, so it
// is not a use of a node: it never blocks removing a 直连节点; a shared
// profile's 兜底 still does.
func TestPrivateProfileFinalNotATwinRef(t *testing.T) {
	s, _ := newStore(t)
	srv := mkServer(t, s, "东京VPS", "198.51.100.1")
	hop := mkRelay(t, s, "香港")
	on, off := true, false
	cfg := viaConfig(srv, &hop.ID)
	cfg.KeepDirect = &on
	if _, err := s.SetServerConfig(ctx, srv.ID, cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.UpsertServerNodes(ctx, srv.ID, []GeneratedNode{genNode("a", 1, &hop.ID)}); err != nil {
		t.Fatal(err)
	}
	_, tw := twinsOf(t, s, srv.ID)
	src, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "家用", FinalTarget: string(model.NodeRef(tw["a"].ID))})
	if err != nil {
		t.Fatal(err)
	}
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	cp, err := s.CopyRuleProfileForDevice(ctx, d.ID)
	if err != nil || cp.FinalTarget != src.FinalTarget {
		t.Fatalf("copy %+v %v", cp, err)
	}
	noTwin := cfg
	noTwin.KeepDirect = &off
	var iu *InboundInUseError
	if _, err := s.SetServerConfig(ctx, srv.ID, noTwin); !errors.As(err, &iu) || !strings.Contains(strings.Join(iu.Refs, ""), "规则方案「家用」") ||
		strings.Contains(strings.Join(iu.Refs, ""), cp.Name) {
		t.Fatalf("shared 兜底 is a use, the copy's is not: %v", err)
	}
	// the shared one switched away: nothing left but the copy's 兜底
	src.FinalTarget = "proxy"
	if _, err := s.SaveRuleProfile(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetServerConfig(ctx, srv.ID, noTwin); err != nil {
		t.Fatalf("the copy's hidden 兜底 blocks removing the twin: %v", err)
	}
}

func TestRecopyAndRevert(t *testing.T) {
	s, _ := newStore(t)
	src := homeProfile(t, s, "家用")
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	if _, err := s.RecopyDeviceProfile(ctx, d.ID); copyCode(err) != "not_private" {
		t.Fatalf("recopy shared: %v", err)
	}
	if _, _, err := s.RevertDeviceProfile(ctx, d.ID); copyCode(err) != "not_private" {
		t.Fatalf("revert shared: %v", err)
	}
	cp, _ := s.CopyRuleProfileForDevice(ctx, d.ID)
	// edit both
	e := cp
	e.Rules = e.Rules[:1]
	e.Rules[0].Target = "direct"
	if _, err := s.SaveRuleProfile(ctx, e); err != nil {
		t.Fatal(err)
	}
	src.Rules = append(src.Rules, model.ProfileRule{Enabled: true, Match: model.RuleMatch{Domain: []string{"x.example"}}, Target: "block"})
	src.Name = "家里"
	src, _ = s.SaveRuleProfile(ctx, src)
	time.Sleep(2 * time.Millisecond)
	re, err := s.RecopyDeviceProfile(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if content(re) != content(src) || re.ID != cp.ID || re.Name != cp.Name || *re.OwnerDeviceID != d.ID ||
		re.CopiedFromName != "家里" || !re.CopiedAt.After(*cp.CopiedAt) {
		t.Fatalf("recopy %+v", re)
	}
	del, now, err := s.RevertDeviceProfile(ctx, d.ID)
	if err != nil || del != cp.ID || now != src.ID {
		t.Fatalf("revert %d %d %v", del, now, err)
	}
	got, _ := s.GetDevice(ctx, d.ID)
	if got.RuleProfileID == nil || *got.RuleProfileID != src.ID {
		t.Fatalf("device %+v", got)
	}
	if _, err := s.GetRuleProfile(ctx, cp.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("copy kept")
	}
}

func TestRuleSetRefsPrivateProfile(t *testing.T) {
	s, _ := newStore(t)
	src, _ := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "家用", Rules: []model.ProfileRule{
		{Enabled: true, Target: "direct", Match: model.RuleMatch{RuleSet: []string{"mine"}}}}})
	d := mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	if _, err := s.CopyRuleProfileForDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	refs, err := s.RuleSetRefs(ctx, "mine")
	if err != nil || len(refs) != 2 || refs[0] != "规则方案 家用 的规则 #1" || refs[1] != "规则方案 家用 · pc（设备 pc 专用）的规则 #1" {
		t.Fatalf("refs %q %v", refs, err)
	}
}

// A database before 设备专用规则方案 (schema 28) opens with every profile
// shared and every device as it was.
func TestMigrationProfileCopy(t *testing.T) {
	s, path := newStore(t)
	src := homeProfile(t, s, "家用")
	mustUse(t, s, mkDevice(t, s, "pc", "pc", "direct"), src.ID)
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(slices.Clone(undoProfileCopy), fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations)-4)) {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps, err := s.ListRuleProfiles(ctx)
	if err != nil || len(ps) != 1 || ps[0].Private() || ps[0].CopiedFromID != nil || ps[0].CopiedAt != nil || content(ps[0]) != content(src) {
		t.Fatalf("profiles %+v %v", ps, err)
	}
	ds, err := s.ListDevices(ctx)
	if err != nil || len(ds) != 1 || ds[0].Profile == nil || ds[0].Profile.ID != src.ID {
		t.Fatalf("devices %+v %v", ds, err)
	}
	if _, err := s.CopyRuleProfileForDevice(ctx, ds[0].ID); err != nil {
		t.Fatalf("copy after migration: %v", err)
	}
}
