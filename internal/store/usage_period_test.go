package store

import (
	"testing"
	"time"

	"switchyard/internal/model"
)

// day0 is UTC midnight n days ago.
func day0(n int) time.Time {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -n)
}

func setPeriod(t *testing.T, s *Store, x model.Subscriber, at time.Time) {
	t.Helper()
	x.PeriodStart = at
	if _, err := s.SaveSubscriber(ctx, x); err != nil {
		t.Fatal(err)
	}
}

func wantPeriod(t *testing.T, s *Store, what string, id int64, since time.Time, want int64) {
	t.Helper()
	up, down, err := s.SubscriberPeriodUsage(ctx, id, since)
	if err != nil || up != want || down != 2*want {
		t.Fatalf("%s: up=%d down=%d err=%v, want %d/%d", what, up, down, err, want, 2*want)
	}
}

// 不重置: the total of a period that started long ago does not shrink when
// old hours and days are pruned, and every hour counts once.
func TestPeriodUsageSurvivesPrune(t *testing.T) {
	for _, days := range []int{3, 34, 35, 36, 60, 500} {
		s, _ := newStore(t)
		x, y := mkSub(t, s, "x"), mkSub(t, s, "y")
		// mid-day, not on an hour: the hour it starts in counts
		since := day0(days).Add(10*time.Hour + 20*time.Minute)
		setPeriod(t, s, x, since)
		var want int64
		for relayID := int64(1); relayID <= 2; relayID++ {
			var rows []UsageHour
			last := time.Now().UTC().Truncate(time.Hour)
			for h := day0(days + 1); !h.After(last); h = h.Add(time.Hour) {
				if h.Hour()%5 != 0 && h.Hour() != 23 { // 0 5 10 15 20 23
					continue
				}
				rows = append(rows, UsageHour{SubscriberID: x.ID, Hour: h.Unix(), Up: 1, Down: 2}, UsageHour{SubscriberID: y.ID, Hour: h.Unix(), Up: 7, Down: 7})
				if !h.Before(since.Truncate(time.Hour)) {
					want++
				}
			}
			if err := s.UpsertUsage(ctx, relayID, rows, nil, last.Unix()); err != nil {
				t.Fatal(err)
			}
		}
		wantPeriod(t, s, "before prune", x.ID, since, want)
		for range 2 {
			if err := s.PruneUsage(ctx); err != nil {
				t.Fatal(err)
			}
			wantPeriod(t, s, "after prune", x.ID, since, want)
		}
		// only the first day is kept in hours
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_hourly WHERE subscriber_id=? AND hour < ?`, x.ID, day0(36).Unix()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if days > 36 && n != 2*6 {
			t.Fatalf("%d days: %d old hours kept, want 12", days, n)
		}
		// y's period is new: its old days go
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_daily WHERE subscriber_id=? AND day < ?`, y.ID, day0(401).Unix()).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d old days of y kept (%v)", n, err)
		}
		// a deleted subscriber's old days go too
		if err := s.DeleteSubscriber(ctx, x.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.PruneUsage(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_daily WHERE day < ?`, day0(401).Unix()).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d old days kept (%v)", n, err)
		}
	}
}

// Databases from before: the hours of the first day are gone already. A new
// subscriber has none before its period, so its daily row is exact.
func TestPeriodUsageFirstDayAlreadyPruned(t *testing.T) {
	s, _ := newStore(t)
	x := mkSub(t, s, "x")
	since := day0(60).Add(23*time.Hour + 59*time.Minute + 59*time.Second + 999999999)
	setPeriod(t, s, x, since)
	h1, h2 := day0(60).Add(23*time.Hour).Unix(), day0(59).Unix()
	if err := s.UpsertUsage(ctx, 1, []UsageHour{{SubscriberID: x.ID, Hour: h1, Up: 3, Down: 6}, {SubscriberID: x.ID, Hour: h2, Up: 4, Down: 8}}, nil, h2); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	wantPeriod(t, s, "hours kept", x.ID, since, 7)
	if _, err := s.db.Exec(`DELETE FROM usage_hourly`); err != nil {
		t.Fatal(err)
	}
	wantPeriod(t, s, "hours gone", x.ID, since, 7)
}

// A server that was away longer than the hourly retention: its next pull
// reads the last hours again, and their day is recomputed from the hours.
func TestPruneKeepsHoursToBeReadAgain(t *testing.T) {
	s, _ := newStore(t)
	x := mkSub(t, s, "x")
	setPeriod(t, s, x, day0(90))
	day := day0(40)
	at := func(h int) int64 { return day.Add(time.Duration(h) * time.Hour).Unix() }
	var rows []UsageHour
	for h := range 11 {
		rows = append(rows, UsageHour{SubscriberID: x.ID, Hour: at(h), Up: 10, Down: 20})
	}
	if err := s.UpsertUsage(ctx, 1, rows, []TrafficHour{{Hour: at(0), RX: 5}, {Hour: at(10), RX: 5}}, at(10)); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	again := []UsageHour{{SubscriberID: x.ID, Hour: at(9), Up: 10, Down: 20}, {SubscriberID: x.ID, Hour: at(10), Up: 11, Down: 22}, {SubscriberID: x.ID, Hour: at(11), Up: 1, Down: 2}}
	if err := s.UpsertUsage(ctx, 1, again, []TrafficHour{{Hour: at(10), RX: 6}}, at(11)); err != nil {
		t.Fatal(err)
	}
	wantPeriod(t, s, "after the server came back", x.ID, day0(90), 112)
	tr, err := s.ServerTraffic(ctx, day, day.AddDate(0, 0, 1), 86400)
	if err != nil || len(tr) != 1 || tr[0].RX != 11 {
		t.Fatalf("%+v %v", tr, err)
	}
	// once newer data was pulled they go like the others
	if err := s.UpsertUsage(ctx, 1, nil, nil, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM usage_hourly) + (SELECT COUNT(*) FROM server_traffic_hourly)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d old hours left (%v)", n, err)
	}
	wantPeriod(t, s, "after that", x.ID, day0(90), 112)
}

// The hours PruneUsage keeps say nothing about the last activity.
func TestLastActiveIgnoresKeptHours(t *testing.T) {
	s, _ := newStore(t)
	x := mkSub(t, s, "x")
	setPeriod(t, s, x, day0(60))
	if err := s.UpsertUsage(ctx, 1, []UsageHour{{SubscriberID: x.ID, Hour: day0(60).Unix(), Up: 1}, {SubscriberID: x.ID, Hour: day0(50).Unix(), Up: 1}}, nil, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneUsage(ctx); err != nil {
		t.Fatal(err)
	}
	if m, err := s.LastActive(ctx); err != nil || len(m) != 0 {
		t.Fatalf("%v %v", m, err)
	}
}
