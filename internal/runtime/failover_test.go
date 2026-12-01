package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeClash serves the parts of the Clash API the failover controller uses.
func fakeClash(t *testing.T, h http.HandlerFunc) *Manager {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h(w, r)
	}))
	t.Cleanup(ts.Close)
	return New(Options{WorkDir: t.TempDir(), ClashAPI: strings.TrimPrefix(ts.URL, "http://"), Secret: testSecret})
}

func TestSelectProxyAndProxy(t *testing.T) {
	var gotBody string
	m := fakeClash(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/fo-1":
			_, _ = io.WriteString(w, `{"type":"Selector","name":"fo-1","now":"node-2","all":["node-1","node-2"]}`)
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/fo-1":
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			var req struct{ Name string }
			_ = json.Unmarshal(b, &req)
			if req.Name == "node-9" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"message":"Selector update error: not found"}`)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Resource not found"}`)
		}
	})
	ctx := context.Background()
	now, all, err := m.Proxy(ctx, "fo-1")
	if err != nil || now != "node-2" || !slices.Equal(all, []string{"node-1", "node-2"}) {
		t.Fatalf("Proxy: %q %v %v", now, all, err)
	}
	if _, _, err := m.Proxy(ctx, "fo-x"); !errors.Is(err, ErrNoSuchProxy) {
		t.Fatalf("missing: %v", err)
	}
	if err := m.SelectProxy(ctx, "fo-1", "node-1"); err != nil || gotBody != `{"name":"node-1"}` {
		t.Fatalf("select: %v %q", err, gotBody)
	}
	if err := m.SelectProxy(ctx, "fo-1", "node-9"); err == nil || errors.Is(err, ErrNoSuchProxy) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("400: %v", err)
	}
	if err := m.SelectProxy(ctx, "fo-x", "node-1"); !errors.Is(err, ErrNoSuchProxy) {
		t.Fatalf("404: %v", err)
	}
	// transport error: neither sentinel
	dead := New(Options{WorkDir: t.TempDir(), ClashAPI: "127.0.0.1:1"})
	if _, _, err := dead.Proxy(ctx, "fo-1"); err == nil || errors.Is(err, ErrNoSuchProxy) {
		t.Fatalf("transport: %v", err)
	}
}

func TestDelayFailedOnly503And504(t *testing.T) {
	codes := map[string]int{"node-503": 503, "node-504": 504, "node-404": 404, "node-400": 400}
	m := fakeClash(t, func(w http.ResponseWriter, r *http.Request) {
		tag := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/proxies/"), "/delay")
		if c, ok := codes[tag]; ok {
			w.WriteHeader(c)
			_, _ = io.WriteString(w, `{"message":"An error occurred in the delay test"}`)
			return
		}
		_, _ = io.WriteString(w, `{"delay":42}`)
	})
	ctx := context.Background()
	for tag, c := range codes {
		_, err := m.Delay(ctx, tag, "https://example.com", time.Second)
		if err == nil {
			t.Fatalf("%s: no error", tag)
		}
		if got := errors.Is(err, ErrDelayFailed); got != (c == 503 || c == 504) {
			t.Fatalf("%s: Is(ErrDelayFailed)=%v", tag, got)
		}
		if want := fmt.Sprintf("delay test %q: An error occurred in the delay test", tag); err.Error() != want {
			t.Fatalf("message changed: %q", err.Error())
		}
	}
	if ms, err := m.Delay(ctx, "node-1", "https://example.com", time.Second); err != nil || ms != 42 {
		t.Fatalf("ok: %d %v", ms, err)
	}
	dead := New(Options{WorkDir: t.TempDir(), ClashAPI: "127.0.0.1:1"})
	if _, err := dead.Delay(ctx, "node-1", "https://example.com", time.Second); err == nil || errors.Is(err, ErrDelayFailed) {
		t.Fatalf("transport error must not be ErrDelayFailed: %v", err)
	}
}

// TestSelectorRealSingBox switches a real sing-box selector through the
// Clash API without restarting it.
func TestSelectorRealSingBox(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		if _, e := os.Stat("/opt/homebrew/bin/sing-box"); e != nil {
			t.Skip("sing-box not installed")
		}
		bin = "/opt/homebrew/bin/sing-box"
	}
	clash := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	m := New(Options{Binary: bin, WorkDir: filepath.Join(t.TempDir(), "work"), ClashAPI: clash, Secret: testSecret})
	t.Cleanup(func() { _ = m.Stop() })
	cfg := fmt.Sprintf(`{
  "log": {"level": "warn"},
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"type": "direct", "tag": "node-1"},
    {"type": "direct", "tag": "node-2"},
    {"type": "selector", "tag": "fo-abc", "outbounds": ["node-1", "node-2"], "default": "node-1", "interrupt_exist_connections": true}
  ],
  "experimental": {"clash_api": {"external_controller": %q, "secret": %q}}
}`, clash, testSecret)
	ctx := context.Background()
	if err := m.Apply(ctx, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	pid := m.Status().PID
	now, all, err := m.Proxy(ctx, "fo-abc")
	if err != nil || now != "node-1" || !slices.Equal(all, []string{"node-1", "node-2"}) {
		t.Fatalf("Proxy: %q %v %v", now, all, err)
	}
	if err := m.SelectProxy(ctx, "fo-abc", "node-2"); err != nil {
		t.Fatal(err)
	}
	if now, _, _ := m.Proxy(ctx, "fo-abc"); now != "node-2" {
		t.Fatalf("now %q after select", now)
	}
	if err := m.SelectProxy(ctx, "fo-abc", "direct"); err == nil {
		t.Fatal("a non-member must be refused")
	}
	if _, _, err := m.Proxy(ctx, "fo-missing"); !errors.Is(err, ErrNoSuchProxy) {
		t.Fatalf("missing group: %v", err)
	}
	if m.Status().PID != pid {
		t.Fatal("switching restarted sing-box")
	}
}
