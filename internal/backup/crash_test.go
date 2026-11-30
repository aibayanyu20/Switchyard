package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"switchyard/internal/relay"
	"switchyard/internal/store"
)

type crash struct{ step string }

// applyCrashingAt runs ApplyPending and simulates a crash (power loss,
// kill) at the n-th step (n < 0: no crash). It returns the steps reached
// and whether it crashed.
func applyCrashingAt(t *testing.T, dir string, n int) (steps []string, crashed bool) {
	t.Helper()
	crashHook = func(s string) {
		steps = append(steps, s)
		if len(steps)-1 == n {
			panic(crash{s})
		}
	}
	defer func() {
		crashHook = nil
		if r := recover(); r != nil {
			if _, ok := r.(crash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	if _, err := ApplyPending(dir, quiet, time.Now()); err != nil {
		t.Fatalf("apply (crash at %d): %v", n, err)
	}
	return steps, false
}

// crashCase is a data dir of "bob" (with key keyB) with a restore of
// "alice" staged; broken makes the restored database fail to open.
type crashCase struct {
	dir        string
	keyA, keyB []byte
}

func newCrashCase(t *testing.T, data, keyA []byte, broken bool) *crashCase {
	t.Helper()
	b := newInstance(t, "b.example", "bob")
	keyB := make([]byte, 32)
	_, _ = rand.Read(keyB)
	if err := os.WriteFile(filepath.Join(b.dir, relay.SecretKeyFile), keyB, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Stage(context.Background(), b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.st.Close()
	if broken {
		if err := os.WriteFile(filepath.Join(b.dir, StagingDir, DBName), bytes.Repeat([]byte("x"), 4096), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &crashCase{dir: b.dir, keyA: keyA, keyB: keyB}
}

func adminOf(t *testing.T, dbPath string) string {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.AdminUsername(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// check: after the final (uninterrupted) start, nothing is staged and
// either the old data is in place, or the restore is and the old data is
// kept in a before dir. Never is the old database or key gone.
func (c *crashCase) check(t *testing.T, mustBeOld bool) {
	t.Helper()
	if exists(filepath.Join(c.dir, StagingDir)) {
		t.Fatal("staging left behind")
	}
	key, err := os.ReadFile(filepath.Join(c.dir, relay.SecretKeyFile))
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	switch u := adminOf(t, filepath.Join(c.dir, DBName)); {
	case u == "bob":
		if !bytes.Equal(key, c.keyB) {
			t.Fatal("old database with a different key")
		}
	case u == "alice" && !mustBeOld:
		if !bytes.Equal(key, c.keyA) {
			t.Fatal("restored database with a different key")
		}
		dirs := beforeDirs(t, c.dir)
		if len(dirs) != 1 {
			t.Fatalf("before dirs %v", dirs)
		}
		if adminOf(t, filepath.Join(dirs[0], DBName)) != "bob" {
			t.Fatal("old database not kept")
		}
		if k, _ := os.ReadFile(filepath.Join(dirs[0], relay.SecretKeyFile)); !bytes.Equal(k, c.keyB) {
			t.Fatal("old key not kept")
		}
	default:
		t.Fatalf("admin %q in the data dir (old data lost?)", u)
	}
}

// TestApplyCrashAnywhere simulates a crash at every step of an apply (and
// of the rollback it triggers), then a second crash at every step of the
// next start, then a clean start: the previous database and key always
// survive.
func TestApplyCrashAnywhere(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	keyA := readKey(t, a.dir)
	data := exportTo(t, a)

	for _, broken := range []bool{true, false} {
		t.Run(map[bool]string{true: "failing", false: "succeeding"}[broken], func(t *testing.T) {
			c := newCrashCase(t, data, keyA, broken)
			all, crashed := applyCrashingAt(t, c.dir, -1)
			if crashed || len(all) == 0 {
				t.Fatal("no steps")
			}
			c.check(t, broken)
			t.Logf("steps: %v", all)
			for i := range all {
				t.Run(fmt.Sprintf("crash@%s", all[i]), func(t *testing.T) {
					c := newCrashCase(t, data, keyA, broken)
					if _, crashed := applyCrashingAt(t, c.dir, i); !crashed {
						t.Fatal("did not crash")
					}
					// The next start, uninterrupted, to count its steps.
					probe := t.TempDir()
					if err := os.CopyFS(probe, os.DirFS(c.dir)); err != nil {
						t.Fatal(err)
					}
					second, _ := applyCrashingAt(t, probe, -1)
					(&crashCase{dir: probe, keyA: c.keyA, keyB: c.keyB}).check(t, broken)
					// Crash again at every step of that start.
					for j := range second {
						d := t.TempDir()
						if err := os.CopyFS(d, os.DirFS(c.dir)); err != nil {
							t.Fatal(err)
						}
						if _, crashed := applyCrashingAt(t, d, j); !crashed {
							t.Fatalf("second start did not crash at %d", j)
						}
						for range 3 { // later starts finish it
							applyCrashingAt(t, d, -1)
						}
						(&crashCase{dir: d, keyA: c.keyA, keyB: c.keyB}).check(t, broken)
					}
				})
			}
		})
	}
}

// A rollback that already ran (fully or partly) and is run again never
// removes a file of the previous data.
func TestRollbackIdempotent(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	keyA := readKey(t, a.dir)
	data := exportTo(t, a)
	c := newCrashCase(t, data, keyA, false)
	staging := filepath.Join(c.dir, StagingDir)
	before, err := makeBeforeDir(c.dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(filepath.Join(staging, applyingDir), filepath.Base(before)); err != nil {
		t.Fatal(err)
	}
	if err := swapIn(c.dir, staging, before); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := rollback(c.dir, staging, before); err != nil {
			t.Fatal(err)
		}
		if adminOf(t, filepath.Join(c.dir, DBName)) != "bob" {
			t.Fatal("old database gone")
		}
		if k, _ := os.ReadFile(filepath.Join(c.dir, relay.SecretKeyFile)); !bytes.Equal(k, c.keyB) {
			t.Fatal("old key gone")
		}
	}
	// A damaged placed marker stops the rollback instead of guessing.
	if err := os.WriteFile(filepath.Join(staging, placedFile), []byte("switchyard.db\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rollback(c.dir, staging, before); err == nil {
		t.Fatal("rolled back with a damaged marker")
	}
	if !exists(filepath.Join(c.dir, DBName)) {
		t.Fatal("removed a file")
	}
}
