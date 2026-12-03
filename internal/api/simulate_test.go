package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/subscribe"
)

func TestSimulateEndpoint(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.dataDir = t.TempDir()
	// seed the rule-set cache so nothing is downloaded
	dir := e.srv.rulesetDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := `{"version":3,"rules":[{"domain_suffix":["cn","Bilibili.com"]},{"domain":["opaque.example"],"process_name":["x"]}]}`
	st, _ := e.st.GetSettings(context.Background())
	if err := os.WriteFile(e.srv.rulesetCache(st, "geosite-bilibili"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var dr struct {
		Device struct {
			ID int64 `json:"id"`
		} `json:"device"`
	}
	e.mustStatus(e.do("POST", "/api/devices", map[string]any{
		"name": "sim", "defaultOutbound": "block",
		"rules": []map[string]any{
			{"match": map[string]any{"geosite": []string{"bilibili"}}, "outbound": "direct"},
		},
	}), 200).json(t, &dr)

	type res struct {
		Via     string `json:"via"`
		Results []struct {
			Target       string `json:"target"`
			Outbound     string `json:"outbound"`
			Reason       string `json:"reason"`
			Layer        string `json:"layer"`
			Steps        []map[string]any
			RuleSetsUsed []map[string]any `json:"ruleSetsUsed"`
		} `json:"results"`
	}
	var out res
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{
		"deviceId": dr.Device.ID,
		"targets":  []string{"https://www.bilibili.com/video/1", "opaque.example", " ", "example.org"},
	}), 200).json(t, &out)
	if out.Via != "proxy" || len(out.Results) != 3 {
		t.Fatalf("%+v", out)
	}
	if r := out.Results[0]; r.Outbound != "direct" || !strings.Contains(r.Reason, "geosite:bilibili") || len(r.Steps) != 1 || len(r.RuleSetsUsed) != 1 {
		t.Fatalf("bilibili: %+v", r)
	}
	if r := out.Results[1]; r.Outbound != "block" || !strings.Contains(r.Reason, "geosite") {
		t.Fatalf("opaque rule must stay uncertain: %+v", r)
	}
	if r := out.Results[2]; r.Outbound != "block" || r.Layer != "default" {
		t.Fatalf("default: %+v", r)
	}

	// validation
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{"deviceId": dr.Device.ID, "targets": []string{}}), 400)
	many := make([]string, maxSimTargets+1)
	for i := range many {
		many[i] = "a.com"
	}
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{"deviceId": dr.Device.ID, "targets": many}), 400)
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{"deviceId": dr.Device.ID, "targets": []string{"a.com"}, "via": "tun"}), 400)
	// not gateway-identified
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{"deviceId": dr.Device.ID, "targets": []string{"a.com"}, "via": "gateway"}), 400)
	e.mustStatus(e.do("POST", "/api/simulate", map[string]any{"deviceId": 999, "targets": []string{"a.com"}}), 404)
}

func TestHeadlessMatchConversion(t *testing.T) {
	var src subscribe.RuleSetSource
	if err := json.Unmarshal([]byte(`{"version":3,"rules":[
		{"domain":"A.com"},
		{"ip_cidr":["1.0.0.0/8"],"invert":true},
		{"type":"logical","mode":"and","rules":[{"domain_suffix":["x.com"]},{"port":[443]}]},
		{"type":"logical","mode":"xor","rules":[{"domain":["y"]}]},
		{"type":"logical","mode":"or","rules":[{"domain":["y"]},{"network":"udp"}]},
		{"source_ip_cidr":["10.0.0.0/8"]},
		{}
	]}`), &src); err != nil {
		t.Fatal(err)
	}
	got := convertSetRules(src.Rules)
	wantOpaque := []bool{false, false, false, true, true, true, true}
	if len(got) != len(wantOpaque) {
		t.Fatalf("%d rules", len(got))
	}
	for i, w := range wantOpaque {
		if got[i].Opaque != w {
			t.Errorf("rule %d opaque=%v", i, got[i].Opaque)
		}
	}
	if got[0].Match.Domain[0] != "a.com" || !got[1].Match.Invert || got[2].Match.Logical == nil || got[2].Match.Logical.Mode != "and" {
		t.Fatalf("%+v", got[:3])
	}
}

// A slow first download outlives the request that started it and fills the
// cache; concurrent waiters share one download.
func TestSimSetRulesDetachedDownload(t *testing.T) {
	e := newAuthedEnv(t)
	e.srv.dataDir = t.TempDir()
	var hits atomic.Int32
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		_, _ = w.Write([]byte(`{"version":3,"rules":[{"domain_suffix":"slow.example","port":443}]}`))
	}))
	defer up.Close()
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "slow", Kind: model.RuleSetRemote, URL: up.URL + "/slow.json"}}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := e.srv.simSetRules(short, st, compiler.SetUser, "slow"); err == nil || !strings.Contains(err.Error(), "还在下载") {
		t.Fatalf("first call: %v", err)
	}
	// a second waiter joins the same download
	done := make(chan []compiler.SetRule, 1)
	go func() {
		rs, _ := e.srv.simSetRules(ctx, st, compiler.SetUser, "slow")
		done <- rs
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	select {
	case rs := <-done:
		if len(rs) != 1 || rs[0].Opaque || rs[0].Match.Port[0] != 443 {
			t.Fatalf("rules: %+v", rs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter never finished")
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("downloads: %d", n)
	}
	// cached now
	rs, err := e.srv.simSetRules(short, st, compiler.SetUser, "slow")
	if err != nil || len(rs) != 1 {
		t.Fatalf("cached: %v %v", rs, err)
	}
}
