package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// connLogFiles puts 连接 page log files (v0.32 长期保存) into a data dir.
func connLogFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	logs := filepath.Join(dir, "logs", "connections")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"requests-2026-12-05.jsonl.gz": []byte("gz-bytes-of-yesterday"),
		"closed-2026-12-05.jsonl.gz":   []byte("closed-yesterday"),
		"requests-2026-12-06.jsonl":    []byte(`{"v":1,"host":"www.example.com"}` + "\n"),
		"closed-2026-12-06.1.jsonl":    []byte(`{"v":1,"host":"a.example.com"}` + "\n"),
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(logs, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// The archive holds the database snapshot, the key and the manifest only:
// the household's browsing history (logs/connections) never goes into a
// backup.
func TestBackupExcludesConnectionLogs(t *testing.T) {
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	connLogFiles(t, a.dir)
	data := exportTo(t, a)
	pr, err := NewReader(bytes.NewReader(data), testPW)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(pr)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		body, _ := io.ReadAll(tr)
		if bytes.Contains(body, []byte("www.example.com")) {
			t.Fatalf("%s holds a log row", h.Name)
		}
	}
	slices.Sort(names)
	want := []string{DBName, KeyName, ManifestName}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("entries %v, want %v", names, want)
	}
	out := t.TempDir()
	if _, err := Extract(bytes.NewReader(data), testPW, out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "logs")); !os.IsNotExist(err) {
		t.Fatalf("logs extracted: %v", err)
	}
}

// A restore swaps the database and the key only: the log files of the
// machine restored onto stay as they are (same names, same bytes), and
// none of them is moved into before-restore-*.
func TestRestoreLeavesConnectionLogs(t *testing.T) {
	ctx := context.Background()
	a := newInstance(t, "a.example", "alice")
	addData(t, a)
	connLogFiles(t, a.dir)
	data := exportTo(t, a)
	b := newInstance(t, "b.example", "bob")
	logs := filepath.Join(b.dir, "logs", "connections")
	files := connLogFiles(t, b.dir)
	if err := os.WriteFile(filepath.Join(logs, "requests-2026-12-04.jsonl.gz"), []byte("only-on-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	files["requests-2026-12-04.jsonl.gz"] = []byte("only-on-b")
	if _, p, err := Stage(ctx, b.st, b.dir, bytes.NewReader(data), testPW, StageOptions{}, time.Now()); err != nil || p != "" {
		t.Fatalf("stage: %v %q", err, p)
	}
	b.st.Close()
	if res, err := ApplyPending(b.dir, quiet, time.Now()); err != nil || res == nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	b.reopen(t)
	ents, err := os.ReadDir(logs)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != len(files) {
		t.Fatalf("log files %d, want %d", len(ents), len(files))
	}
	for n, want := range files {
		got, err := os.ReadFile(filepath.Join(logs, n))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %q %v", n, got, err)
		}
	}
	befores, _ := filepath.Glob(filepath.Join(b.dir, BeforePrefix+"*"))
	if len(befores) == 0 {
		t.Fatal("no before-restore dir")
	}
	for _, d := range befores {
		if _, err := os.Stat(filepath.Join(d, "logs")); !os.IsNotExist(err) {
			t.Fatalf("logs moved into %s: %v", d, err)
		}
	}
}
