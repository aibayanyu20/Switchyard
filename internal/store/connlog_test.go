package store

import (
	"context"
	"testing"
)

// v0.32 长期保存: the settings of the 连接 page, an older stored value
// (record only) and out-of-range values.
func TestConnLogSettings(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if c, err := s.GetConnLog(ctx); err != nil || c != DefaultConnLog() || !c.Record || !c.History || c.HistoryDays != 7 || c.HistoryMaxMB != 512 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if err := s.kvSet(ctx, kvConnLog, `{"record":false}`); err != nil {
		t.Fatal(err)
	}
	if c, err := s.GetConnLog(ctx); err != nil || c != (ConnLogSettings{Record: false, History: true, HistoryDays: 7, HistoryMaxMB: 512}) {
		t.Fatalf("legacy: %+v %v", c, err)
	}
	if err := s.kvSet(ctx, kvConnLog, `{"record":true,"history":false,"historyDays":99,"historyMaxMB":1}`); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetConnLog(ctx); c != (ConnLogSettings{Record: true, History: false, HistoryDays: 7, HistoryMaxMB: 512}) {
		t.Fatalf("out of range: %+v", c)
	}
	want := ConnLogSettings{Record: true, History: true, HistoryDays: 30, HistoryMaxMB: 4096}
	if err := s.SetConnLog(ctx, want); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetConnLog(ctx); c != want {
		t.Fatalf("stored: %+v", c)
	}
}
