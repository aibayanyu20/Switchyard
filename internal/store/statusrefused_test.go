package store

import (
	"testing"
	"time"
)

func TestStatusRefused(t *testing.T) {
	s, _ := newStore(t)
	if _, ok, err := s.GetStatusRefused(ctx, 1); err != nil || ok {
		t.Fatalf("empty %v %v", ok, err)
	}
	at := time.Unix(1_800_000_000, 0).UTC()
	if err := s.SetStatusRefused(ctx, 1, &StatusRefused{Key: "k1", At: at, Err: "登录失败"}); err != nil {
		t.Fatal(err)
	}
	// an entry a day older than a new one is dropped
	if err := s.SetStatusRefused(ctx, 2, &StatusRefused{Key: "k2", At: at.Add(-25 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatusRefused(ctx, 3, &StatusRefused{Key: "k3", At: at}); err != nil {
		t.Fatal(err)
	}
	if r, ok, err := s.GetStatusRefused(ctx, 1); err != nil || !ok || r.Key != "k1" || !r.At.Equal(at) || r.Err != "登录失败" {
		t.Fatalf("stored %+v %v %v", r, ok, err)
	}
	if _, ok, _ := s.GetStatusRefused(ctx, 2); ok {
		t.Fatal("old entry kept")
	}
	if err := s.SetStatusRefused(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.GetStatusRefused(ctx, 1); ok {
		t.Fatal("cleared entry kept")
	}
	if _, ok, _ := s.GetStatusRefused(ctx, 3); !ok {
		t.Fatal("other entry dropped")
	}
	if err := s.SetStatusRefused(ctx, 3, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.kvGet(ctx, kvStatusRefused); v != "" {
		t.Fatalf("kv left %q", v)
	}
	// unreadable: as if none
	if err := s.kvSet(ctx, kvStatusRefused, "{"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.GetStatusRefused(ctx, 1); err != nil || ok {
		t.Fatalf("bad json %v %v", ok, err)
	}
}
