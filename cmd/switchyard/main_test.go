package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestAbsDir(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, want string }{
		{"./data", filepath.Join(wd, "data")},
		{"data/", filepath.Join(wd, "data")},
		{"../x/../data", filepath.Join(filepath.Dir(wd), "data")},
		{"/abs/data", "/abs/data"},
	}
	for _, c := range cases {
		got, err := absDir(c.in)
		if err != nil || got != c.want || !filepath.IsAbs(got) {
			t.Errorf("absDir(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }
