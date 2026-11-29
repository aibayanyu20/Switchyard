package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"switchyard/internal/model"
)

func TestSubscribersAndProfiles(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	p, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "默认", InheritGlobal: true,
		Rules: []model.ProfileRule{{Enabled: true, Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: "direct"}}})
	if err != nil || p.ID == 0 || len(p.Rules) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := s.SaveRuleProfile(ctx, model.RuleProfile{Name: "默认"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup: %v", err)
	}
	x, err := s.SaveSubscriber(ctx, model.Subscriber{Name: "alice", TokenSealed: []byte{1}, TokenHash: "h1", Enabled: true,
		AllServers: true, RuleProfileID: &p.ID, QuotaBytes: 1 << 30, QuotaResetDay: 1})
	if err != nil || x.ID == 0 || x.PeriodStart.IsZero() {
		t.Fatalf("%+v %v", x, err)
	}
	got, err := s.GetSubscriberByTokenHash(ctx, "h1")
	if err != nil || got.ID != x.ID || *got.RuleProfileID != p.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.SetSubscriberPause(ctx, x.ID, model.PauseQuota, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetch(ctx, model.FetchLog{SubscriberID: x.ID, At: time.Now(), IP: "1.2.3.4", UA: "clash", Target: "clash", Status: 200}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSubscriber(ctx, x.ID)
	if got.PausedReason != model.PauseQuota || got.LastFetchUA != "clash" || got.LastFetchAt == nil {
		t.Fatalf("%+v", got)
	}
	ips, _ := s.FetchIPsSince(ctx, time.Now().Add(-time.Hour))
	if ips[x.ID] != 1 {
		t.Fatal(ips)
	}
	// deleting the profile detaches it
	if err := s.DeleteRuleProfile(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSubscriber(ctx, x.ID)
	if got.RuleProfileID != nil {
		t.Fatal("profile not detached")
	}
}

func TestUsageUpsertIdempotentAndAlerts(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	users := []UsageHour{{SubscriberID: 3, Hour: h, Up: 10, Down: 100, Conns: 2, IPs: 1}, {SubscriberID: 0, Hour: h, Up: 1, Down: 1}}
	for range 2 {
		if err := s.UpsertUsage(ctx, 1, users, []TrafficHour{{Hour: h, RX: 500, TX: 50}}, h); err != nil {
			t.Fatal(err)
		}
	}
	up, down, _ := s.SubscriberPeriodUsage(ctx, 3, time.Now().Add(-2*time.Hour))
	if up != 10 || down != 100 {
		t.Fatalf("%d %d", up, down)
	}
	series, _ := s.UsageSeries(ctx, time.Now().Add(-48*time.Hour), time.Now().Add(time.Hour), 86400, "subscriber")
	if len(series) != 2 {
		t.Fatalf("%+v", series)
	}
	tr, _ := s.ServerTrafficSince(ctx, time.Now().Add(-2*time.Hour))
	if tr[1] != 550 {
		t.Fatal(tr)
	}
	cur, _ := s.UsageCursors(ctx)
	if cur[1].Cursor != h || cur[1].LastOKAt == nil {
		t.Fatal(cur)
	}
	for range 2 {
		if err := s.RaiseAlert(ctx, "quota_near", "subscriber:3", model.AlertWarn, "快用完了"); err != nil {
			t.Fatal(err)
		}
	}
	al, _ := s.ListAlerts(ctx, false)
	if len(al) != 1 {
		t.Fatalf("%+v", al)
	}
	_ = s.ClearAlert(ctx, "quota_near", "subscriber:3")
	al, _ = s.ListAlerts(ctx, false)
	if len(al) != 0 {
		t.Fatal("not cleared")
	}
	_ = s.RaiseAlert(ctx, "quota_near", "subscriber:3", model.AlertWarn, "again")
	all, _ := s.ListAlerts(ctx, true)
	if len(all) != 2 {
		t.Fatalf("%+v", all)
	}
}

func TestExternalRefresh(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	e, err := s.SaveExternalSub(ctx, model.ExternalSub{Name: "机场A", URLSealed: []byte{1}, URLHint: "https://x/…", IntervalMin: 720, Enabled: true, ImportRules: true, ApplyLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	ob := func(port int) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"type": "shadowsocks", "server": "hk.example.net", "server_port": port, "method": "aes-256-gcm", "password": "p"})
		return b
	}
	r1 := model.ExtRefresh{Nodes: []model.ExtNode{{Key: "a", Name: "HK 01", Outbound: ob(1)}, {Key: "b", Name: "HK 02", Outbound: ob(2)}, {Key: "c", Name: "HK 03", Outbound: ob(3)}},
		Rules:  []model.ExtRule{{Raw: "DOMAIN-SUFFIX,a.com,Proxy", Match: &model.RuleMatch{DomainSuffix: []string{"a.com"}}, Group: "Proxy"}, {Raw: "PROCESS-NAME,x,DIRECT", Group: "DIRECT", Warning: "不支持"}},
		Groups: []model.ExtGroup{{Name: "Proxy", Target: "ext:1", Auto: true}}, FinalGroup: "Proxy", Userinfo: &model.SubUserinfo{Upload: 1, Download: 2, Total: 100}}
	res, err := s.ApplyExtRefresh(ctx, e.ID, r1)
	if err != nil || res.Added != 3 || res.Rules != 1 || res.Warnings != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	nodes, _ := s.ListNodes(ctx)
	var b, c model.Node
	for _, n := range nodes {
		switch n.Name {
		case "HK 02":
			b = n
		case "HK 03":
			c = n
		}
	}
	if b.ExtSubID == nil || *b.ExtSubID != e.ID || b.ExtSubName != "机场A" {
		t.Fatalf("%+v", b)
	}
	// user renames c, sets group target; b is referenced by a device
	c.Name = "我的香港"
	if _, err := s.UpdateNode(ctx, c); err != nil {
		t.Fatal(err)
	}
	mkDevice(t, s, "phone", "phone", model.NodeRef(b.ID))
	if err := s.SetExtGroupTargets(ctx, e.ID, map[string]string{"Proxy": "direct"}); err != nil {
		t.Fatal(err)
	}
	// refresh: a gone, b gone (referenced → disabled), c renamed upstream, d new
	r2 := model.ExtRefresh{Nodes: []model.ExtNode{{Key: "c", Name: "HK 03 新", Outbound: ob(3)}, {Key: "d", Name: "JP", Outbound: ob(4)}},
		Groups: []model.ExtGroup{{Name: "Proxy", Target: "ext:1", Auto: true}}}
	res, err = s.ApplyExtRefresh(ctx, e.ID, r2)
	if err != nil || res.Added != 1 || res.Removed != 1 || res.Disabled != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	nodes, _ = s.ListNodes(ctx)
	names := map[string]model.Node{}
	for _, n := range nodes {
		names[n.Name] = n
	}
	if _, ok := names["我的香港"]; !ok {
		t.Fatalf("user rename lost: %v", names)
	}
	if nb := names["HK 02"]; !nb.ExtRemoved || nb.Enabled {
		t.Fatalf("referenced node: %+v", nb)
	}
	gs, _ := s.ExtGroups(ctx, e.ID)
	if gs[0].Target != "direct" || gs[0].Auto {
		t.Fatalf("user group target lost: %+v", gs)
	}
	got, _ := s.GetExternalSub(ctx, e.ID)
	if got.NodeCount != 3 || got.LastOKAt == nil {
		t.Fatalf("%+v", got)
	}
	kept, err := s.DeleteExternalSub(ctx, e.ID)
	if err != nil || len(kept) != 1 || kept[0] != "HK 02" {
		t.Fatalf("%v %v", kept, err)
	}
	nodes, _ = s.ListNodes(ctx)
	if len(nodes) != 1 || nodes[0].ExtSubID != nil {
		t.Fatalf("%+v", nodes)
	}
}
