package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func remoteSetConfig(clash, url string) []byte {
	return []byte(fmt.Sprintf(`{
  "http_clients": [{"tag": "dl"}],
  "outbounds": [{"type": "direct", "tag": "direct"}],
  "route": {"default_http_client": "dl",
    "rule_set": [{"type": "remote", "tag": "user-slow", "format": "source", "url": %q, "http_client": "dl"}],
    "rules": [{"rule_set": ["user-slow"], "action": "reject"}]},
  "experimental": {"clash_api": {"external_controller": %q, "secret": %q}}
}`, url, clash, testSecret))
}

// sing-box opens the Clash API only after it has downloaded its remote rule
// sets: such a config gets the time for that.
func TestApplySlowRuleSetDownload(t *testing.T) {
	m, clash := newTestManager(t)
	m.readyTimeout = 500 * time.Millisecond
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		_, _ = io.WriteString(w, `{"version":3,"rules":[{"domain":"a.test"}]}`)
	}))
	defer up.Close()
	if err := m.Apply(context.Background(), remoteSetConfig(clash, up.URL+"/x.json")); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRuleSetDownloadErrorNamesSet(t *testing.T) {
	m, clash := newTestManager(t)
	m.setsTimeout = time.Second
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer up.Close()
	defer close(release)
	for _, url := range []string{up.URL + "/x.json", "http://127.0.0.1:1/x.json"} { // hangs, refused
		err := m.Apply(context.Background(), remoteSetConfig(clash, url))
		var se *StartError
		if !errors.As(err, &se) || !strings.Contains(se.Output, "user-slow") || !strings.Contains(se.Output, "rule-set") {
			t.Fatalf("%s: %v", url, err)
		}
	}
	for cfg, want := range map[string]bool{`{"route":{"rule_set":[{"type":"local","tag":"user-x"},{"type":"inline","tag":"user-y"}]}}`: true,
		`{"route":{"rule_set":[{"type":"inline","tag":"user-y"}]}}`: false, `{}`: false} {
		if remote, local := loadedRuleSets([]byte(cfg)); remote != nil || local != want {
			t.Errorf("%s: %v %v", cfg, remote, local)
		}
	}
}

// A helper is reachable when RunHelper returns and gone after stop and Stop;
// the main process is not touched.
func TestRunHelper(t *testing.T) {
	m, clash := newTestManager(t)
	ctx := context.Background()
	if err := m.Apply(ctx, testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	pid := m.Status().PID
	left := func() int {
		d, _ := filepath.Glob(filepath.Join(m.opts.WorkDir, "probe-*"))
		return len(d)
	}
	run := func() (string, func(), error) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		_, port, _ := net.SplitHostPort(addr)
		stop, err := m.RunHelper(ctx, []byte(`{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":`+port+`}]}`), addr)
		return addr, stop, err
	}
	up := func(addr string) bool {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	for _, how := range []string{"stop", "Stop"} {
		addr, stop, err := run()
		if err != nil || !up(addr) || left() != 1 || m.Status().PID != pid {
			t.Fatalf("%s: %v", how, err)
		}
		if how == "Stop" {
			_ = m.Stop()
		} else {
			stop()
		}
		if up(addr) || left() != 0 {
			t.Fatalf("still there after %s", how)
		}
		stop() // again
	}
	if _, _, err := run(); err == nil {
		t.Fatal("a helper started after Stop")
	}
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RunHelper(ctx, []byte(`{"inbounds":[{"type":"nope"}]}`), "127.0.0.1:1"); err == nil || !strings.Contains(err.Error(), "nope") || left() != 0 {
		t.Fatalf("%v", err)
	}
}
