package runtime

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestHasTunInbound(t *testing.T) {
	cases := map[string]bool{
		`{"inbounds":[{"type":"mixed"},{"type":"tun","tag":"in-tun"}]}`: true,
		`{"inbounds":[{"type":"mixed"}]}`:                               false,
		`{"inbounds":[]}`:                                               false,
		`not json`:                                                      false,
	}
	for cfg, want := range cases {
		if got := hasTunInbound([]byte(cfg)); got != want {
			t.Errorf("hasTunInbound(%s) = %v", cfg, got)
		}
	}
}

// After an unexpected exit while the config on disk has a tun inbound, the
// nft cleanup hook runs (a SIGKILLed sing-box leaves `table inet sing-box`
// behind and blackholes LAN clients).
func TestNftCleanupAfterUnexpectedExit(t *testing.T) {
	m, clash := newTestManager(t)
	called := make(chan struct{}, 4)
	m.stMu.Lock()
	m.nftCleanup = func() { called <- struct{}{} }
	m.stMu.Unlock()
	if err := m.Apply(context.Background(), testConfig(clash, 0)); err != nil {
		t.Fatal(err)
	}
	// Plain config: a crash does not call the hook.
	pid := m.Status().PID
	_ = syscall.Kill(pid, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (m.Status().PID == pid || !m.Status().Running) {
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-called:
		t.Fatal("cleanup called for a config without tun")
	default:
	}
	// Pretend the running config has a tun inbound (the restart then fails
	// on the bogus outbound, which is fine for this test).
	if err := os.WriteFile(m.configPath(), []byte(`{"inbounds":[{"type":"tun"}],"outbounds":[{"type":"bogus-type"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(m.Status().PID, syscall.SIGKILL)
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup not called after unexpected exit with tun config")
	}
}
