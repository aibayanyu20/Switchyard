package store

import (
	"path/filepath"
	"testing"

	"switchyard/internal/model"
)

// The library is seeded once: an upgraded database gets every set next to
// the user's own, a deleted set does not come back on the next open, and a
// name the user already uses is left alone.
func TestRuleLibrarySeededOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.GetSettings(ctx)
	if len(st.RuleSets) != len(model.RuleLibrary) {
		t.Fatalf("seeded %d sets", len(st.RuleSets))
	}
	// user deletes one library set and keeps another under its own content
	var kept []model.UserRuleSet
	for _, rs := range st.RuleSets {
		if rs.Name == "lib-ads" {
			continue
		}
		if rs.Name == "lib-ai" {
			rs.Label = "我的 AI"
		}
		kept = append(kept, rs)
	}
	st.RuleSets = kept
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st, _ = s.GetSettings(ctx)
	if _, ok := st.RuleSetByName("lib-ads"); ok {
		t.Fatal("deleted library set came back")
	}
	if ai, _ := st.RuleSetByName("lib-ai"); ai.Label != "我的 AI" {
		t.Fatalf("user edit overwritten: %+v", ai)
	}
	if len(st.RuleSets) != len(model.RuleLibrary)-1 {
		t.Fatalf("sets after reopen: %d", len(st.RuleSets))
	}
}

// An existing database (library version 0) with a user set of the same name
// keeps the user's set.
func TestRuleLibraryNameTaken(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM kv WHERE key=?`, kvRuleLibrary); err != nil {
		t.Fatal(err)
	}
	st, _ := s.GetSettings(ctx)
	st.RuleSets = []model.UserRuleSet{{Name: "lib-ai", Kind: model.RuleSetRemote, URL: "https://x.example/a.srs"}}
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	tx, _ := s.db.BeginTx(ctx, nil)
	if err := seedRuleLibrary(ctx, tx); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	st, _ = s.GetSettings(ctx)
	if ai, _ := st.RuleSetByName("lib-ai"); ai.Kind != model.RuleSetRemote {
		t.Fatalf("user set replaced: %+v", ai)
	}
	if len(st.RuleSets) != len(model.RuleLibrary) {
		t.Fatalf("sets: %d", len(st.RuleSets))
	}
}
