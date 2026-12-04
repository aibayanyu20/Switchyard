package api

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"switchyard/internal/guard"
	"switchyard/internal/model"
)

// fakeGuardRec records nft scripts instead of running nft.
type fakeGuardRec struct {
	mu      sync.Mutex
	noNft   bool
	fail    string // non-empty: every nft run fails with this output
	scripts []string
	present bool // what the fake kernel holds
}

func newFakeGuard() *fakeGuardRec { return &fakeGuardRec{} }

func (f *fakeGuardRec) guard() *guard.Guard {
	return &guard.Guard{
		LookPath: func(n string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.noNft || n != "nft" {
				return "", exec.ErrNotFound
			}
			return "/usr/sbin/nft", nil
		},
		Run: func(_ context.Context, stdin, _ string, _ ...string) ([]byte, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.scripts = append(f.scripts, stdin)
			if f.fail != "" {
				return []byte(f.fail), errors.New("exit status 1")
			}
			f.present = strings.Contains(stdin, "chain forward")
			return nil, nil
		},
	}
}

func (f *fakeGuardRec) runs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.scripts...)
}

func (f *fakeGuardRec) has() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.present
}

type gwPut struct {
	Settings model.GatewaySettings `json:"settings"`
	Apply    ApplyResult           `json:"apply"`
}

func (e *testEnv) gatewayStatus(t *testing.T) model.GatewayState {
	t.Helper()
	var status struct {
		Gateway model.GatewayState `json:"gateway"`
	}
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &status)
	return status.Gateway
}

func TestKillSwitchDefaultOn(t *testing.T) {
	// Absent in stored JSON (installs before 断网保护) and in a PUT = on.
	var g model.GatewaySettings
	if !g.KillSwitchOn() {
		t.Fatal("nil KillSwitch must be on")
	}
	model.FillGatewayDefaults(&g)
	if g.KillSwitch == nil || !*g.KillSwitch {
		t.Fatalf("filled = %v", g.KillSwitch)
	}
	if d := model.DefaultGatewaySettings(); d.KillSwitch == nil || !*d.KillSwitch {
		t.Fatal("default must be on")
	}

	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	// A stored gateway object without killSwitch (older version).
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.Gateway.KillSwitch = nil
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	var gs struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200).json(t, &gs)
	if gs.Settings["killSwitch"] != true {
		t.Fatalf("GET killSwitch = %v", gs.Settings["killSwitch"])
	}
	var pr gwPut
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": false}), 200).json(t, &pr)
	if !pr.Settings.KillSwitchOn() || pr.Settings.KillSwitch == nil {
		t.Fatalf("PUT without killSwitch = %+v", pr.Settings)
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": false, "killSwitch": false}), 200).json(t, &pr)
	if pr.Settings.KillSwitchOn() {
		t.Fatal("killSwitch false not saved")
	}
	if st, _ := e.st.GetSettings(ctx); st.Gateway.KillSwitchOn() {
		t.Fatal("killSwitch false not persisted")
	}
}

func TestKillSwitchLifecycle(t *testing.T) {
	e := newAuthedEnv(t)
	h, files, _ := fakeLinuxHost()
	e.srv.host = h
	fg := newFakeGuard()
	e.srv.guard = fg.guard()
	e.srv.ks = killSwitchRuntime{} // as after a process start
	ctx := context.Background()

	// Boot with gateway off: one best-effort removal (a table may be left
	// from before), then no more nft runs while it stays off.
	e.srv.Apply(ctx, "启动")
	if r := fg.runs(); len(r) != 1 || r[0] != guard.RemoveScript() {
		t.Fatalf("boot (off) runs = %q", r)
	}
	e.srv.Apply(ctx, "again")
	if r := fg.runs(); len(r) != 1 {
		t.Fatalf("off again runs = %q", r)
	}
	if ks := e.gatewayStatus(t).KillSwitch; ks.Wanted || ks.Active || ks.Error != "" {
		t.Fatalf("off status = %+v", ks)
	}

	// Enable gateway while it cannot be active (no sing-box; ip_forward 0):
	// the guard is installed anyway.
	files["/proc/sys/net/ipv4/ip_forward"] = "0"
	var pr gwPut
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true}), 200).json(t, &pr)
	if pr.Apply.Gateway == nil || pr.Apply.Gateway.Active {
		t.Fatalf("apply = %+v", pr.Apply)
	}
	r := fg.runs()
	if len(r) != 2 || !strings.Contains(r[1], "ip saddr { 192.168.1.0/24 }") || !fg.has() {
		t.Fatalf("enable runs = %q", r)
	}
	ks := e.gatewayStatus(t).KillSwitch
	if !ks.Wanted || !ks.Active || ks.Error != "" || strings.Join(ks.LANCIDRs, ",") != "192.168.1.0/24" {
		t.Fatalf("enabled status = %+v", ks)
	}

	// Every apply re-installs (atomic replace), e.g. with new LAN CIDRs.
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true, "lanCidrs": []string{"192.168.1.0/24", "10.8.0.0/16"}}), 200)
	if r := fg.runs(); len(r) != 3 || !strings.Contains(r[2], "ip saddr { 10.8.0.0/16, 192.168.1.0/24 }") {
		t.Fatalf("re-apply runs = %q", r)
	}

	// Boot of a new process with gateway enabled installs it again.
	e.srv.ks = killSwitchRuntime{}
	e.srv.Apply(ctx, "启动")
	if r := fg.runs(); len(r) != 4 || !strings.Contains(r[3], "counter drop") {
		t.Fatalf("boot (on) runs = %q", r)
	}

	// Switch off → removed; status not wanted.
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true, "killSwitch": false}), 200)
	if r := fg.runs(); len(r) != 5 || r[4] != guard.RemoveScript() || fg.has() {
		t.Fatalf("switch off runs = %q", r)
	}
	if ks := e.gatewayStatus(t).KillSwitch; ks.Wanted || ks.Active {
		t.Fatalf("switch off status = %+v", ks)
	}
	// Switch on again, then gateway off → removed.
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true, "killSwitch": true}), 200)
	if !fg.has() {
		t.Fatal("not reinstalled")
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": false}), 200)
	if fg.has() {
		t.Fatal("gateway off must remove the guard")
	}
	if r := fg.runs(); r[len(r)-1] != guard.RemoveScript() {
		t.Fatalf("gateway off runs = %q", r)
	}
}

func TestKillSwitchErrorsReported(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	fg := newFakeGuard()
	fg.noNft = true
	e.srv.guard = fg.guard()

	// nft missing: the apply still goes through, the status says why.
	var pr gwPut
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true}), 200).json(t, &pr)
	if pr.Apply.Status == "invalid" {
		t.Fatalf("apply = %+v", pr.Apply)
	}
	ks := e.gatewayStatus(t).KillSwitch
	if !ks.Wanted || ks.Active || !strings.Contains(ks.Error, "没有找到 nft") {
		t.Fatalf("no nft status = %+v", ks)
	}

	// nft fails (no permission).
	fg.mu.Lock()
	fg.noNft, fg.fail = false, "Error: Could not process rule: Operation not permitted"
	fg.mu.Unlock()
	e.srv.Apply(context.Background(), "retry")
	ks = e.gatewayStatus(t).KillSwitch
	if !ks.Wanted || ks.Active || !strings.Contains(ks.Error, "nft 执行失败") || !strings.Contains(ks.Error, "CAP_NET_ADMIN") {
		t.Fatalf("nft failure status = %+v", ks)
	}

	// Works again.
	fg.mu.Lock()
	fg.fail = ""
	fg.mu.Unlock()
	e.srv.Apply(context.Background(), "retry")
	if ks = e.gatewayStatus(t).KillSwitch; !ks.Active || ks.Error != "" {
		t.Fatalf("recovered status = %+v", ks)
	}

	// No LAN CIDR detected: the last ones of this host stay protected; an
	// error only when none were ever detected.
	h.interfaces = func() ([]hostIface, error) { return nil, nil }
	e.srv.Apply(context.Background(), "no lan")
	if ks = e.gatewayStatus(t).KillSwitch; !ks.Active || ks.Error != "" || strings.Join(ks.LANCIDRs, ",") != "192.168.1.0/24" {
		t.Fatalf("last LAN status = %+v", ks)
	}
	if err := e.st.SetLastLANCIDRs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	e.srv.Apply(context.Background(), "no lan")
	if ks = e.gatewayStatus(t).KillSwitch; !strings.Contains(ks.Error, "局域网") {
		t.Fatalf("no LAN status = %+v", ks)
	}

	// Removal failure is reported too.
	fg.mu.Lock()
	fg.fail = "Error: boom"
	fg.mu.Unlock()
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": false}), 200)
	if ks = e.gatewayStatus(t).KillSwitch; ks.Wanted || !ks.Active || !strings.Contains(ks.Error, "关闭断网保护失败") {
		t.Fatalf("remove failure status = %+v", ks)
	}
}

func TestKillSwitchBootCleanupFailureQuiet(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	fg := newFakeGuard()
	fg.fail = "Error: Operation not permitted"
	e.srv.guard = fg.guard()
	e.srv.ks = killSwitchRuntime{}
	e.srv.Apply(context.Background(), "启动")
	e.srv.Apply(context.Background(), "again")
	if r := fg.runs(); len(r) != 1 {
		t.Fatalf("runs = %q", r)
	}
	if ks := e.gatewayStatus(t).KillSwitch; ks.Active || ks.Error != "" {
		t.Fatalf("status = %+v", ks)
	}
}

func TestKillSwitchNonLinux(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	h.goos = "darwin"
	e.srv.host = h
	fg := newFakeGuard()
	e.srv.guard = fg.guard()
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true}), 200)
	if r := fg.runs(); len(r) != 0 {
		t.Fatalf("non-linux ran nft: %q", r)
	}
	if ks := e.gatewayStatus(t).KillSwitch; ks.Active || !strings.Contains(ks.Error, "Linux") {
		t.Fatalf("non-linux status = %+v", ks)
	}
}

// Registered devices outside the LAN CIDRs (another VLAN routed to this
// host, a second NIC) are proxied through the tun too, so the guard covers
// their IPv4 source prefixes (enabled or not), but not all of RFC 1918.
func TestKillSwitchCoversDeviceSources(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	fg := newFakeGuard()
	e.srv.guard = fg.guard()
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true}), 200)
	e.mkDevice(map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"10.20.0.5", "192.168.1.30", "fd00::5"}})
	e.mkDevice(map[string]any{"name": "nas", "access": "gateway", "enabled": false, "sourceIps": []string{"172.20.0.17/28"}})
	e.mkDevice(map[string]any{"name": "laptop"}) // proxy-mode device without source IPs
	r := fg.runs()
	want := "ip saddr { 10.20.0.5/32, 172.20.0.16/28, 192.168.1.0/24 } "
	if last := r[len(r)-1]; !strings.Contains(last, want) || strings.Contains(last, "fd00") || strings.Contains(last, "10.0.0.0/8 }") {
		t.Fatalf("last run = %s", last)
	}
	ks := e.gatewayStatus(t).KillSwitch
	if !ks.Active || strings.Join(ks.LANCIDRs, ",") != "10.20.0.5/32,172.20.0.16/28,192.168.1.0/24" {
		t.Fatalf("status = %+v", ks)
	}

	// No LAN ever detected: the device prefixes alone are still protected;
	// ErrNoLAN only when there is nothing at all.
	if err := e.st.SetLastLANCIDRs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	h.interfaces = func() ([]hostIface, error) { return nil, nil }
	e.srv.Apply(context.Background(), "no lan")
	if ks = e.gatewayStatus(t).KillSwitch; !ks.Active || ks.Error != "" || strings.Join(ks.LANCIDRs, ",") != "10.20.0.5/32,172.20.0.16/28,192.168.1.30/32" {
		t.Fatalf("devices only status = %+v", ks)
	}
}

func TestKillSwitchSources(t *testing.T) {
	got := killSwitchSources([]string{"192.168.1.0/24"}, []model.Device{
		{SourceIPs: []string{"10.0.0.7", "fd00::1", "10.1.0.0/16", "bogus"}},
		{Enabled: false, SourceIPs: []string{"172.16.5.5"}},
	})
	if strings.Join(got, ",") != "192.168.1.0/24,10.0.0.7/32,fd00::1/128,10.1.0.0/16,172.16.5.5/32" {
		t.Fatalf("sources = %v", got)
	}
	if len(killSwitchSources(nil, nil)) != 0 {
		t.Fatal("want empty")
	}
}
