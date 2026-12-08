package store

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestDeviceSourcesRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	plain := mkDevice(t, s, "plain", "plain1", model.OutboundDirect)
	if plain.SourceIPs == nil || plain.SourceMACs == nil || len(plain.SourceIPs)+len(plain.SourceMACs) != 0 {
		t.Fatalf("new device sources = %#v %#v (want non-nil empty)", plain.SourceIPs, plain.SourceMACs)
	}
	d, err := s.CreateDevice(ctx, model.Device{Name: "tv", Username: "tv1", Password: "pw12", Access: model.AccessGateway,
		DefaultOutbound: model.OutboundDirect, Enabled: true,
		SourceIPs: []string{"192.168.1.23", "10.0.0.0/28"}, SourceMACs: []string{"aa:bb:cc:dd:ee:ff"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.SourceIPs, []string{"192.168.1.23", "10.0.0.0/28"}) || !reflect.DeepEqual(d.SourceMACs, []string{"aa:bb:cc:dd:ee:ff"}) {
		t.Fatalf("created = %v %v", d.SourceIPs, d.SourceMACs)
	}
	if d.Access != model.AccessGateway {
		t.Fatalf("access = %q", d.Access)
	}
	list, _ := s.ListDevices(ctx)
	if len(list) != 2 || !reflect.DeepEqual(list[1].SourceIPs, d.SourceIPs) || len(list[0].SourceIPs) != 0 || list[0].SourceIPs == nil {
		t.Fatalf("list = %+v", list)
	}

	// Exact duplicate on another device → ErrConflict naming the owner; nothing written.
	_, err = s.CreateDevice(ctx, model.Device{Name: "pc", Username: "pc1", Password: "pw12", Access: model.AccessGateway,
		DefaultOutbound: model.OutboundDirect, Enabled: true, SourceIPs: []string{"192.168.1.23"}})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "IP 192.168.1.23 已被设备「tv」使用") {
		t.Fatalf("dup ip err = %v", err)
	}
	if l, _ := s.ListDevices(ctx); len(l) != 2 {
		t.Fatalf("dup create left a device behind: %d", len(l))
	}
	plain.SourceMACs = []string{"aa:bb:cc:dd:ee:ff"}
	if _, err := s.UpdateDevice(ctx, plain); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "MAC aa:bb:cc:dd:ee:ff 已被设备「tv」使用") {
		t.Fatalf("dup mac err = %v", err)
	}

	// Update replaces the whole lists; re-saving its own entries is fine.
	d.SourceIPs = []string{"10.0.0.0/28", "192.168.1.24"}
	d.SourceMACs = []string{}
	got, err := s.UpdateDevice(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.SourceIPs, []string{"10.0.0.0/28", "192.168.1.24"}) || len(got.SourceMACs) != 0 {
		t.Fatalf("updated = %v %v", got.SourceIPs, got.SourceMACs)
	}
	// The freed entries can now be used elsewhere.
	plain.SourceIPs, plain.SourceMACs = []string{"192.168.1.23"}, []string{"aa:bb:cc:dd:ee:ff"}
	if _, err := s.UpdateDevice(ctx, plain); err != nil {
		t.Fatal(err)
	}
	// Delete cascades.
	if err := s.DeleteDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM device_sources WHERE device_id=?`, d.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("sources left after delete: %d", n)
	}
}

func TestGatewaySettingsDefaultsAndNodeRef(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.db.Exec(`UPDATE settings SET data=? WHERE id=1`, `{"proxyPort":3000,"gateway":{"enabled":true}}`); err != nil {
		t.Fatal(err)
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := model.DefaultGatewaySettings()
	want.Enabled = true
	if !reflect.DeepEqual(st.Gateway, want) {
		t.Fatalf("gateway = %+v want %+v", st.Gateway, want)
	}
	if st.Gateway.LocalDNS == nil || len(st.Gateway.LocalDNS) != 0 {
		t.Fatalf("v0.34 localDns missing in stored JSON → %#v", st.Gateway.LocalDNS)
	}
	// v0.34 本地解析 records round-trip; a record without ips reads [].
	if _, err := s.db.Exec(`UPDATE settings SET data=? WHERE id=1`,
		`{"proxyPort":3000,"gateway":{"enabled":true,"localDns":[{"domain":"nas.home","ips":["10.0.0.1"],"note":"n"},{"domain":"x.lan"}]}}`); err != nil {
		t.Fatal(err)
	}
	if st, err = s.GetSettings(ctx); err != nil {
		t.Fatal(err)
	}
	wantRecs := []model.LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}, Note: "n"}, {Domain: "x.lan", IPs: []string{}}}
	if !reflect.DeepEqual(st.Gateway.LocalDNS, wantRecs) {
		t.Fatalf("localDns = %#v", st.Gateway.LocalDNS)
	}
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	if st2, _ := s.GetSettings(ctx); !reflect.DeepEqual(st2.Gateway.LocalDNS, wantRecs) {
		t.Fatalf("after save: %#v", st2.Gateway.LocalDNS)
	}
	n := mkNode(t, s, "n1", "")
	st.Gateway.UnknownOutbound = model.NodeRef(n.ID)
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	err = s.DeleteNode(ctx, n.ID)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "设置 / settings: gateway.unknownOutbound") {
		t.Fatalf("delete referenced node err = %v", err)
	}
}
