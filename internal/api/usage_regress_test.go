package api

import (
	"context"
	"testing"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

// #7: evaluateUsage must read subscribers under s.mu, so a quota raise saved
// while it waits for the lock is honoured instead of re-pausing the user.
func TestEvaluateUsageReadsSubscribersUnderLock(t *testing.T) {
	e := newAuthedEnv(t)
	ctx := context.Background()
	x, err := e.st.SaveSubscriber(ctx, model.Subscriber{Name: "x", TokenSealed: []byte{1}, TokenHash: "hx", Enabled: true, AllServers: true, QuotaBytes: 1000})
	if err != nil {
		t.Fatal(err)
	}
	h := time.Now().UTC().Truncate(time.Hour).Unix()
	if err := e.st.UpsertUsage(ctx, 1, []store.UsageHour{{SubscriberID: x.ID, Hour: h, Up: 600, Down: 500}}, nil, h); err != nil {
		t.Fatal(err)
	}
	e.srv.mu.Lock() // an admin edit in progress
	done := make(chan struct{})
	go func() { e.srv.evaluateUsage(ctx); close(done) }()
	time.Sleep(100 * time.Millisecond) // let evaluateUsage reach the lock
	x.QuotaBytes = 50000
	if _, err := e.st.SaveSubscriber(ctx, x); err != nil {
		e.srv.mu.Unlock()
		t.Fatal(err)
	}
	e.srv.mu.Unlock()
	<-done
	got, _ := e.st.GetSubscriber(ctx, x.ID)
	if got.PausedReason != "" {
		t.Fatalf("paused on a stale quota: %+v", got)
	}
}
