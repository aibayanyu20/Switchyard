package api

import (
	"context"
	"testing"
	"time"

	"switchyard/internal/model"
)

func TestServerInfo(t *testing.T) {
	e, _ := newRelayEnv(t)
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "东京VPS", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}},
		"info":     map[string]any{"provider": "搬瓦工", "price": "$49.99/年", "purchasedAt": "2026-01-02", "expiresAt": "2027-01-02", "renewUrl": "https://bwh.example.com/renew", "autoRenew": true, "note": "CN2 GIA\n备注第二行"}})
	if srv.Info.Provider != "搬瓦工" || !srv.Info.AutoRenew || srv.Info.Note != "CN2 GIA\n备注第二行" {
		t.Fatalf("create: %+v", srv.Info)
	}
	pending := srv.PendingDeploy

	var sj serverJSON
	path := "/api/servers/" + itoa(srv.ID) + "/info"
	e.mustStatus(e.do("PUT", path, map[string]any{"provider": " 搬瓦工 ", "expiresAt": "2027-02-01", "autoRenew": false, "note": "  换了套餐  "}), 200).json(t, &sj)
	if sj.Server.Info.Provider != "搬瓦工" || sj.Server.Info.Note != "换了套餐" || sj.Server.Info.Price != "" || sj.Server.PendingDeploy != pending {
		t.Fatalf("update: %+v pending %v→%v", sj.Server.Info, pending, sj.Server.PendingDeploy)
	}
	// the info survives an ordinary rename
	e.mustStatus(e.do("PUT", "/api/servers/"+itoa(srv.ID), map[string]any{"name": "东京2"}), 200).json(t, &sj)
	if sj.Server.Info.ExpiresAt != "2027-02-01" {
		t.Fatalf("rename lost info: %+v", sj.Server.Info)
	}
	for _, bad := range []map[string]any{
		{"expiresAt": "2027/02/01"},
		{"purchasedAt": "2027-03-01", "expiresAt": "2027-02-01"},
		{"renewUrl": "javascript:alert(1)"},
		{"provider": "a\nb"},
	} {
		e.mustStatus(e.do("PUT", path, bad), 400)
	}
	e.mustStatus(e.do("PUT", "/api/servers/999/info", map[string]any{}), 404)
}

func TestServerExpiryAlerts(t *testing.T) {
	e, _ := newRelayEnv(t)
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "s1", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}}})
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local)
	alert := func() *model.Alert {
		as, err := e.st.ListAlerts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			if a.Kind == serverInfoAlert {
				return &a
			}
		}
		return nil
	}
	set := func(i model.ServerInfo) {
		if _, err := e.st.SetServerInfo(ctx, srv.ID, i); err != nil {
			t.Fatal(err)
		}
		e.srv.evaluateServerExpiry(ctx, now)
	}
	set(model.ServerInfo{ExpiresAt: "2026-12-20"})
	if alert() != nil {
		t.Fatal("alert 21 days ahead")
	}
	set(model.ServerInfo{ExpiresAt: "2026-12-03"})
	if a := alert(); a == nil || a.Level != model.AlertWarn {
		t.Fatalf("4 days: %+v", a)
	}
	set(model.ServerInfo{ExpiresAt: "2026-12-03", AutoRenew: true})
	if a := alert(); a != nil {
		t.Fatalf("auto-renew should not warn ahead: %+v", a)
	}
	set(model.ServerInfo{ExpiresAt: "2026-11-28", AutoRenew: true})
	if a := alert(); a == nil || a.Level != model.AlertCrit {
		t.Fatalf("expired: %+v", a)
	}
	set(model.ServerInfo{})
	if alert() != nil {
		t.Fatal("cleared")
	}
	if d, ok := daysLeft("2026-11-29", now); !ok || d != 0 {
		t.Fatalf("today: %d", d)
	}
}

func TestServerInfoDSTAndDelete(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata")
	}
	// spring forward 2027-03-14
	if d, _ := daysLeft("2027-03-14", time.Date(2027, 3, 15, 10, 0, 0, 0, ny)); d != -1 {
		t.Fatalf("after DST: %d", d)
	}
	if d, _ := daysLeft("2027-03-17", time.Date(2027, 3, 10, 10, 0, 0, 0, ny)); d != 7 {
		t.Fatalf("across DST: %d", d)
	}

	e, _ := newRelayEnv(t)
	tcpPort := listener(t)
	srv := e.mkServer(map[string]any{"name": "gone", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "vless-reality", "port": tcpPort}},
		"info":     map[string]any{"expiresAt": "2020-01-01"}})
	ctx := context.Background()
	e.srv.evaluateServerExpiry(ctx, time.Now())
	if as, _ := e.st.ListAlerts(ctx, false); len(as) != 1 {
		t.Fatalf("alerts before delete: %+v", as)
	}
	e.mustStatus(e.do("DELETE", "/api/servers/"+itoa(srv.ID), nil), 200)
	if as, _ := e.st.ListAlerts(ctx, false); len(as) != 0 {
		t.Fatalf("alert left after delete: %+v", as)
	}
}
