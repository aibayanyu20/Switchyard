package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestReapSingBoxCmd(t *testing.T) {
	var out, errb bytes.Buffer
	if code := reapSingBoxCmd(nil, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage") {
		t.Fatalf("without -data: code %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := reapSingBoxCmd([]string{"-data", t.TempDir(), "extra"}, &out, &errb); code != 2 {
		t.Fatalf("extra argument: code %d", code)
	}
	if code := reapSingBoxCmd([]string{"-data", t.TempDir()}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(out.String(), "reap-sing-box: no sing-box pidfile") {
		t.Fatalf("stdout %q", out.String())
	}
}
