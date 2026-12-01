package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"switchyard/internal/store"
)

const gib = int64(1) << 30

func TestComputeQuotaModesAndThresholds(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC) // 15 days into a period starting 11/1
	set := quotaSettings{QuotaGB: 100, Mode: "both", WarnPercents: []int{95, 80}, ResetDay: 1}
	cases := []struct {
		name      string
		mode      string
		rx, tx    int64
		used      int64
		level     string
		crossed   int
		projected bool
	}{
		{"both under", "both", 10 * gib, 10 * gib, 20 * gib, "ok", 0, false},
		{"both 80", "both", 40 * gib, 41 * gib, 81 * gib, "warn", 80, true},
		{"out ignores rx", "out", 500 * gib, 30 * gib, 30 * gib, "warn", 0, true}, // projected 60 GiB? no: 30/15*30 = 60 < 100
		{"out 95 is crit", "out", 0, 96 * gib, 96 * gib, "crit", 95, true},
		{"in only", "in", 100 * gib, 1, 100 * gib, "crit", 95, true},
	}
	for _, c := range cases {
		set.Mode = c.mode
		st := computeQuota(now, set, c.rx, c.tx)
		if c.name == "out ignores rx" {
			c.level = "ok"
		}
		if st.Used != c.used || st.Level != c.level || st.Crossed != c.crossed || st.Mode != c.mode {
			t.Errorf("%s: %+v", c.name, st)
		}
		if st.QuotaBytes != 100*gib || st.PeriodStart != time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) ||
			st.PeriodEnd != time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) || st.DaysLeft != 15 {
			t.Errorf("%s period: %+v", c.name, st)
		}
	}
	// Projection: 60 GiB in 15 of 30 days projects 120 GiB > 100: warn
	// without any threshold crossed.
	set.Mode, set.WarnPercents = "both", []int{80, 95}
	st := computeQuota(now, set, 30*gib, 30*gib)
	if st.Level != "warn" || st.Crossed != 0 || st.Projected != 120*gib {
		t.Fatalf("projection %+v", st)
	}
	// No projection during the first 24 h of a period.
	st = computeQuota(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), set, 50*gib, 0)
	if st.Projected != 0 || st.Level != "ok" {
		t.Fatalf("early %+v", st)
	}
	// No quota: always ok, nothing crossed.
	set.QuotaGB = 0
	st = computeQuota(now, set, 500*gib, 500*gib)
	if st.Level != "ok" || st.Pct != 0 || st.QuotaBytes != 0 || st.Used != 1000*gib {
		t.Fatalf("no quota %+v", st)
	}
	// Empty thresholds: only used-up (crit) and projection (warn).
	set.QuotaGB, set.WarnPercents = 100, []int{}
	if st := computeQuota(now, set, 0, 99*gib); st.Level != "warn" || st.Crossed != 0 {
		t.Fatalf("empty thresholds %+v", st)
	}
	if st := computeQuota(now, set, 0, 100*gib); st.Level != "crit" {
		t.Fatalf("used up %+v", st)
	}
	// Messages carry the mode.
	set.Mode = "out"
	st = computeQuota(now, set, 0, 100*gib)
	if lv, msg := quotaAlert("东京", 100, st); lv != "crit" || !strings.Contains(msg, "已用完") || !strings.Contains(msg, "（只计出站）") {
		t.Fatalf("%s %s", lv, msg)
	}
}

func TestValidateQuotaFields(t *testing.T) {
	if p, msg := validateQuotaFields("out", []int{95, 50}); msg != "" || p[0] != 50 {
		t.Fatal(p, msg)
	}
	if _, msg := validateQuotaFields("x", nil); msg != "计费方式无效" {
		t.Fatal(msg)
	}
	for _, bad := range [][]int{{0}, {100}, {5, 5}, {1, 2, 3, 4, 5}} {
		if _, msg := validateQuotaFields("both", bad); msg == "" {
			t.Fatal(bad)
		}
	}
	if p, msg := validateQuotaFields("in", nil); msg != "" || p == nil || len(p) != 0 {
		t.Fatal(p, msg)
	}
}

// Server quotas: the extras PUT validates and saves mode / thresholds, the
// alert follows the mode, and setting the quota to 0 clears it (it used to
// stay open forever).
func TestServerQuotaAlerts(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	srv := e.mkServer(map[string]any{"name": "谷歌云", "host": "127.0.0.1", "hostKeyFingerprint": apiTestFP, "roleRelay": false,
		"inbounds": []map[string]any{{"catalogId": "ss2022"}}})
	at := time.Now().UTC().Add(-48 * time.Hour)
	pat := &at
	if err := e.st.SetRelayDeploy(ctx, srv.ID, store.RelayDeployState{DeployedAt: &pat}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/server-extras/%d", srv.ID)
	e.mustStatus(e.do("PUT", path, map[string]any{"trafficMode": "ingress"}), 400)
	e.mustStatus(e.do("PUT", path, map[string]any{"warnPercents": []int{120}}), 400)
	var ex store.ServerExtras
	e.mustStatus(e.do("PUT", path, map[string]any{"trafficQuotaGb": 10, "trafficMode": "out", "warnPercents": []int{90, 50}}), 200).json(t, &ex)
	if ex.TrafficMode != "out" || ex.WarnPercents[0] != 50 || ex.TrafficQuotaGB != 10 {
		t.Fatalf("%+v", ex)
	}
	// 100 GiB in (free), 6 GiB out = 60 % of 10 GB.
	h := time.Now().UTC().Truncate(time.Hour)
	if err := e.st.UpsertUsage(ctx, srv.ID, nil, []store.TrafficHour{{Hour: h.Unix(), RX: 100 * gib, TX: 6 * gib}}, h.Unix()); err != nil {
		t.Fatal(err)
	}
	e.srv.evaluateQuotas(ctx)
	al, _ := e.st.ListAlerts(ctx, false)
	if len(al) != 1 || al[0].Kind != "server_quota" || al[0].Level != "warn" || !strings.Contains(al[0].Message, "（只计出站）") {
		t.Fatalf("alerts %+v", al)
	}
	var rows struct {
		Rows []usageServerRow `json:"rows"`
	}
	e.mustStatus(e.do("GET", "/api/usage/servers", nil), 200).json(t, &rows)
	if len(rows.Rows) != 1 || rows.Rows[0].PeriodUsed != 6*gib || rows.Rows[0].PeriodTraffic != 6*gib || rows.Rows[0].PeriodRx != 100*gib ||
		rows.Rows[0].Level != "warn" || rows.Rows[0].TrafficMode != "out" {
		t.Fatalf("rows %+v", rows.Rows)
	}
	// Counting both directions now: 106 GiB of 10 GB = used up, crit.
	e.mustStatus(e.do("PUT", path, map[string]any{"trafficMode": "both"}), 200)
	e.srv.evaluateQuotas(ctx)
	if al, _ := e.st.ListAlerts(ctx, false); len(al) != 1 || al[0].Level != "crit" || !strings.Contains(al[0].Message, "已用完") {
		t.Fatalf("crit %+v", al)
	}
	// Quota 0: cleared.
	e.mustStatus(e.do("PUT", path, map[string]any{"trafficQuotaGb": 0}), 200)
	e.srv.evaluateQuotas(ctx)
	if al, _ := e.st.ListAlerts(ctx, false); len(al) != 0 {
		t.Fatalf("not cleared %+v", al)
	}
}
