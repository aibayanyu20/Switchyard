package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"switchyard/internal/model"
)

func (e *testEnv) sharingAlerts(ref string) []model.Alert {
	e.t.Helper()
	var al []model.Alert
	e.mustStatus(e.do("GET", "/api/alerts", nil), 200).json(e.t, &al)
	var out []model.Alert
	for _, a := range al {
		if a.Kind == "sharing" && a.Ref == ref {
			out = append(out, a)
		}
	}
	return out
}

// v0.36: 「标记已处理」 on 疑似共享 used to come back at the next usage run
// (~15 min) while the subscriber still looked shared. Now the same reminder
// stays away for 24 h (or the period picked), then is raised again if the
// subscriber still looks shared.
func TestSharingAlertQuietAfterResolve(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	mk := func(name string) string {
		x, err := e.st.SaveSubscriber(ctx, model.Subscriber{Name: name, TokenSealed: []byte{1}, TokenHash: "h-" + name, Enabled: true, AllServers: true})
		if err != nil {
			t.Fatal(err)
		}
		for i := range sharingFetchIPs {
			if err := e.st.RecordFetch(ctx, model.FetchLog{SubscriberID: x.ID, At: time.Now(), IP: fmt.Sprintf("203.0.113.%d", i+1), UA: "clash", Target: "clash", Status: 200}); err != nil {
				t.Fatal(err)
			}
		}
		return subRef(x.ID)
	}
	a, b := mk("iphone15pm"), mk("ipad")
	e.srv.evaluateUsage(ctx)
	al := e.sharingAlerts(a)
	if len(al) != 1 {
		t.Fatalf("no sharing alert: %+v", al)
	}

	// out-of-range periods are refused and change nothing
	for _, h := range []int{-1, 24*30 + 1} {
		e.mustStatus(e.do("POST", fmt.Sprintf("/api/alerts/%d/resolve", al[0].ID), map[string]int{"quietHours": h}), 400)
	}
	// the web UI's plain 「标记已处理」 (body {}) = 24 h
	var out struct {
		QuietUntil time.Time `json:"quietUntil"`
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/alerts/%d/resolve", al[0].ID), map[string]any{}), 200).json(t, &out)
	if d := time.Until(out.QuietUntil); d < 24*time.Hour-time.Minute || d > 24*time.Hour {
		t.Fatalf("quietUntil %v (in %v), want ~24h", out.QuietUntil, d)
	}
	for range 3 {
		e.srv.evaluateUsage(ctx)
	}
	if al := e.sharingAlerts(a); len(al) != 0 {
		t.Fatalf("handled sharing alert came back: %+v", al)
	}
	// a longer period from the ▾ menu
	bl := e.sharingAlerts(b)
	if len(bl) != 1 {
		t.Fatalf("other subscriber: %+v", bl)
	}
	e.mustStatus(e.do("POST", fmt.Sprintf("/api/alerts/%d/resolve", bl[0].ID), map[string]int{"quietHours": 24 * 7}), 200).json(t, &out)
	if d := time.Until(out.QuietUntil); d < 7*24*time.Hour-time.Minute || d > 7*24*time.Hour {
		t.Fatalf("quietUntil in %v, want ~7d", d)
	}

	// once the quiet period is over and the subscriber still looks shared,
	// the reminder is back
	c := mk("android")
	e.srv.evaluateUsage(ctx)
	cl := e.sharingAlerts(c)
	if len(cl) != 1 {
		t.Fatalf("third subscriber: %+v", cl)
	}
	if _, err := e.st.ResolveAlert(ctx, cl[0].ID, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	e.srv.evaluateUsage(ctx)
	if cl := e.sharingAlerts(c); len(cl) != 1 {
		t.Fatalf("not raised again after the quiet period: %+v", cl)
	}
	if al := e.sharingAlerts(a); len(al) != 0 {
		t.Fatalf("first one reopened: %+v", al)
	}
}
