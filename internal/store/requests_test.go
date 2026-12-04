package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// The table stays within its limits with every write.
func TestRequestLimits(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := time.Now()
	add := func(dev int64, n int, ip bool, at time.Time) {
		t.Helper()
		var rows []RequestRow
		for i := range n {
			h := fmt.Sprintf("h%d-%d-%v.com", dev, i, ip)
			rows = append(rows, RequestRow{RequestKey: RequestKey{DeviceID: dev, Kind: "unmatched", Host: h}, Site: h, IsIP: ip, Hits: 1, FirstSeen: at, LastSeen: at.Add(time.Duration(i) * time.Second)})
		}
		if err := s.AddRequests(ctx, rows); err != nil {
			t.Fatal(err)
		}
	}
	count := func() map[string]int {
		t.Helper()
		rows, err := s.ListRequests(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, r := range rows {
			out[fmt.Sprintf("%d %v", r.DeviceID, r.IsIP)]++
			out[fmt.Sprintf("all %v", r.IsIP)]++
		}
		return out
	}
	add(1, 10, false, now.Add(-time.Hour))
	add(2, 2000, false, now)
	add(2, 2000, true, now)
	if c := count(); c["1 false"] != 10 || c["2 false"] != maxDeviceRequests || c["2 true"] != maxDeviceRequestIPs {
		t.Fatalf("one device: %v", c)
	}
	for d := int64(3); d < 9; d++ {
		add(d, 2000, false, now)
		add(d, 500, true, now)
	}
	if c := count(); c["all false"] != MaxRequestRows || c["all true"] != MaxRequestIPs {
		t.Fatalf("all: %v", c)
	}
}
