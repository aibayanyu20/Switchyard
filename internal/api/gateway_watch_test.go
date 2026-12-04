package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

// TestFakeSingBoxProcess is not a test: it is the "sing-box run" process of
// gwWatchEnv (this test binary, started by the script it writes). It serves
// the Clash API's /version; a config with a tun fails while $FAKE_SB_NOTUN
// exists and the config contains the file's text.
func TestFakeSingBoxProcess(t *testing.T) {
	if os.Getenv("FAKE_SB") == "" {
		t.Skip("helper process")
	}
	raw, err := os.ReadFile(os.Args[slices.Index(os.Args, "-c")+1])
	if err != nil {
		fmt.Println("FATAL", err)
		os.Exit(1)
	}
	if only, err := os.ReadFile(os.Getenv("FAKE_SB_NOTUN")); err == nil && strings.Contains(string(raw), `"in-tun"`) && strings.Contains(string(raw), string(only)) {
		fmt.Println("FATAL start inbound/tun[in-tun]: no tun for you")
		os.Exit(1)
	}
	var c struct {
		Experimental struct {
			Clash struct {
				Addr string `json:"external_controller"`
			} `json:"clash_api"`
		} `json:"experimental"`
	}
	_ = json.Unmarshal(raw, &c)
	fmt.Println(http.ListenAndServe(c.Experimental.Clash.Addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			w.WriteHeader(http.StatusNotFound)
		}
	})))
	os.Exit(1)
}

// gwWatchEnv is a fake Linux host with a fake sing-box that accepts a tun.
type gwWatchEnv struct {
	*testEnv
	fg    *fakeGuardRec
	files map[string]string
	noTun string // create this file: the tun fails to start
	route string
	w     gatewayWatch
}

func newGwWatchEnv(t *testing.T) *gwWatchEnv {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	dir := t.TempDir()
	noTun := filepath.Join(dir, "notun")
	bin := filepath.Join(dir, "sing-box")
	script := "#!/bin/sh\ncase \" $* \" in\n*' version '*) echo 'sing-box version 1.14.6' ;;\n*' run '*) FAKE_SB=1 FAKE_SB_NOTUN='" + noTun +
		"' exec '" + os.Args[0] + "' -test.run='^TestFakeSingBoxProcess$' -- \"$@\" ;;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &gwWatchEnv{testEnv: newEnv(t, bin, "127.0.0.1:"+strconv.Itoa(freePort(t))), fg: newFakeGuard(), noTun: noTun}
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	h, files, _ := fakeLinuxHost()
	e.files, e.route = files, files["/proc/net/route"]
	e.srv.host = h
	e.srv.guard = e.fg.guard()
	e.lease("192.168.1.5/24")
	return e
}

// lease gives eth0 its addresses and the default route; none = no DHCP
// lease (the Docker bridge is still there).
func (e *gwWatchEnv) lease(addrs ...string) {
	ifs := []hostIface{{Name: "docker0", Addrs: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}}, {Name: "eth0"}}
	for _, a := range addrs {
		ifs[1].Addrs = append(ifs[1].Addrs, netip.MustParsePrefix(a))
	}
	e.files["/proc/net/route"] = e.route
	if len(addrs) == 0 {
		e.files["/proc/net/route"] = "Iface\tDestination\n"
		ifs = ifs[:0]
	}
	e.srv.host.interfaces = func() ([]hostIface, error) { return ifs, nil }
}

func (e *gwWatchEnv) enable() {
	e.t.Helper()
	st, err := e.st.GetSettings(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	st.ProxyListen, st.Gateway.Enabled = "127.0.0.1", true
	if err := e.st.SaveSettings(context.Background(), st); err != nil {
		e.t.Fatal(err)
	}
}

func (e *gwWatchEnv) tick(n int) {
	for range n {
		e.srv.gatewayTick(context.Background(), &e.w)
	}
}

// versions returns the reasons of the config versions, oldest first.
func (e *gwWatchEnv) versions() []string {
	vs, err := e.st.ListConfigVersions(context.Background(), 50)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, v := range vs {
		out = append(out, v.Reason+":"+v.Status)
	}
	slices.Reverse(out)
	return out
}

// After a power cut the DHCP lease arrives after the boot apply: the tun and
// 断网保护 come up by themselves, once.
func TestGatewayWatchLateLease(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	e.lease()
	res := e.srv.Apply(context.Background(), "启动")
	if !res.OK || res.Gateway == nil || res.Gateway.Active || e.fg.has() {
		t.Fatalf("boot without a lease = %+v %+v", res, res.Gateway)
	}
	pid := e.srv.rt.Status().PID
	e.tick(3)
	if v := e.versions(); len(v) != 1 || e.srv.rt.Status().PID != pid {
		t.Fatalf("no lease yet: versions = %q", v)
	}

	e.lease("192.168.1.5/24")
	e.tick(1)
	st := e.gatewayStatus(t)
	if !st.Active || !st.KillSwitch.Active || !slices.Equal(st.KillSwitch.LANCIDRs, []string{"192.168.1.0/24"}) {
		t.Fatalf("after the lease = %+v", st)
	}
	pid = e.srv.rt.Status().PID
	runs := len(e.fg.runs())
	e.tick(5)
	if v := e.versions(); len(v) != 2 || v[1] != "主机检查已通过，自动开启旁路由:applied" {
		t.Fatalf("versions = %q", v)
	}
	if e.srv.rt.Status().PID != pid || len(e.fg.runs()) != runs {
		t.Fatal("an unchanged host caused a restart or a new guard")
	}

	// The next boot without a lease already has the guard.
	e.srv.gw, e.srv.ks = gatewayRuntime{}, killSwitchRuntime{}
	e.lease()
	e.srv.Apply(context.Background(), "启动")
	if ks := e.gatewayStatus(t).KillSwitch; !ks.Active || !slices.Equal(ks.LANCIDRs, []string{"192.168.1.0/24"}) {
		t.Fatalf("second boot guard = %+v", ks)
	}
	// The stored networks never go into sing-box's config.
	if cfg, _ := e.srv.rt.CurrentConfig(); strings.Contains(string(cfg), "192.168.1.0") || strings.Contains(string(cfg), "in-tun") {
		t.Fatalf("stored networks used for the gateway: %s", cfg)
	}
}

// A Docker bridge standing in for the missing default route is not the LAN.
func TestGatewayWatchIgnoresStandIn(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	e.lease("192.168.1.5/24")
	e.srv.Apply(context.Background(), "启动")
	docker := func() ([]hostIface, error) {
		return []hostIface{{Name: "docker0", Addrs: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}}}, nil
	}
	e.files["/proc/net/route"] = ""
	e.srv.host.interfaces = docker
	e.tick(4)
	if v := e.versions(); len(v) != 1 {
		t.Fatalf("versions = %q", v)
	}
	if ks := e.gatewayStatus(t).KillSwitch; !slices.Contains(ks.LANCIDRs, "192.168.1.0/24") {
		t.Fatalf("guard lost the LAN: %+v", ks)
	}
	if last, _ := e.st.LastLANCIDRs(context.Background()); !slices.Equal(last, []string{"192.168.1.0/24"}) {
		t.Fatalf("stored = %v", last)
	}
	// Nor does it start the tun of a gateway that waits for its LAN.
	e.srv.gw = gatewayRuntime{waiting: true}
	e.tick(2)
	if active, _, _ := e.srv.gw.get(); active {
		t.Fatal("started on the Docker bridge")
	}
}

// A lost address changes nothing, not even when something is applied
// meanwhile; a new network is applied once it is stable.
func TestGatewayWatchLANChanges(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	ctx := context.Background()
	if res := e.srv.Apply(ctx, "启动"); !res.Gateway.Active {
		t.Fatalf("boot = %+v", res.Gateway)
	}
	pid := e.srv.rt.Status().PID
	e.lease()
	e.tick(4)
	if res := e.srv.Apply(ctx, "更新外部订阅"); !res.OK || !res.Gateway.Active {
		t.Fatalf("apply while the address is gone = %+v %+v", res, res.Gateway)
	}
	if e.srv.rt.Status().PID != pid || !e.gatewayStatus(t).KillSwitch.Active {
		t.Fatal("a lost address disturbed the running gateway")
	}
	// A different problem still turns it off, and it comes back.
	e.files["/proc/sys/net/ipv4/ip_forward"] = "0"
	if res := e.srv.Apply(ctx, "x"); res.Gateway.Active {
		t.Fatal("ip_forward=0 ignored")
	}
	e.files["/proc/sys/net/ipv4/ip_forward"] = "1"
	e.lease("192.168.1.5/24")
	e.tick(1)
	if active, _, _ := e.srv.gw.get(); !active {
		t.Fatal("not active again")
	}

	n := len(e.versions())
	// Seen once, then back: nothing.
	e.lease("192.168.1.5/24", "10.9.0.1/24")
	e.tick(1)
	e.lease("192.168.1.5/24")
	e.tick(1)
	if v := e.versions(); len(v) != n {
		t.Fatalf("flap applied: %q", v)
	}
	e.lease("192.168.7.5/24")
	e.tick(6)
	v := e.versions()
	if len(v) != n+1 || v[n] != "局域网网段变化:applied" {
		t.Fatalf("versions = %q", v)
	}
	if active, _, lan := e.srv.gw.get(); !active || !slices.Equal(lan, []string{"192.168.7.0/24"}) {
		t.Fatalf("lan = %v", lan)
	}
	if ks := e.gatewayStatus(t).KillSwitch; !slices.Equal(ks.LANCIDRs, []string{"192.168.7.0/24"}) {
		t.Fatalf("guard = %+v", ks)
	}
	// A change that cannot be applied is tried once; the old config stays.
	if err := os.WriteFile(e.noTun, []byte("192.168.8.0/24"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.lease("192.168.8.5/24")
	e.tick(1)
	n = len(e.versions())
	e.tick(1)
	first := len(e.versions())
	if first == n {
		t.Fatal("change not tried")
	}
	e.tick(6)
	if v := e.versions(); len(v) != first {
		t.Fatalf("a failed change is retried: %q", v)
	}
	if active, _, lan := e.srv.gw.get(); !active || !e.srv.rt.Status().Running || !slices.Equal(lan, []string{"192.168.7.0/24"}) {
		t.Fatalf("previous gateway not kept: %v %v", active, lan)
	}
}

func TestGatewayWatchDoesNotRetryTunFailure(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	if err := os.WriteFile(e.noTun, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.lease()
	e.srv.Apply(context.Background(), "启动")
	e.lease("192.168.1.5/24")
	e.tick(1) // passes the preflight; the tun fails
	if st := e.gatewayStatus(t); st.Active || !strings.Contains(st.Error, "旁路由启动失败") || !e.srv.rt.Status().Running {
		t.Fatalf("status = %+v", st)
	}
	n, pid := len(e.versions()), e.srv.rt.Status().PID
	e.tick(5)
	if v := e.versions(); len(v) != n || e.srv.rt.Status().PID != pid {
		t.Fatalf("tun failure retried: %q", v)
	}
}

func TestGatewayWatchStaysOut(t *testing.T) {
	ctx := context.Background()
	boot := func(t *testing.T) *gwWatchEnv {
		e := newGwWatchEnv(t)
		e.enable()
		e.lease()
		e.srv.Apply(ctx, "启动")
		e.lease("192.168.1.5/24")
		return e
	}
	check := func(t *testing.T, e *gwWatchEnv) {
		t.Helper()
		if v := e.versions(); len(v) != 1 || e.fg.has() {
			t.Fatalf("acted: %q, guard %v", v, e.fg.has())
		}
	}
	t.Run("disabled", func(t *testing.T) {
		e := boot(t)
		st, _ := e.st.GetSettings(ctx)
		st.Gateway.Enabled = false
		_ = e.st.SaveSettings(ctx, st)
		e.tick(3)
		check(t, e)
	})
	t.Run("stopped", func(t *testing.T) {
		e := boot(t)
		_ = e.srv.rt.Stop()
		e.tick(3)
		check(t, e)
		if e.srv.rt.Status().Running {
			t.Fatal("started a stopped sing-box")
		}
	})
	t.Run("ctx ended", func(t *testing.T) {
		e := boot(t)
		c, cancel := context.WithCancel(ctx)
		cancel()
		e.srv.gatewayTick(c, &e.w)
		check(t, e)
		done := make(chan struct{})
		go func() { e.srv.RunGatewayWatch(c); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RunGatewayWatch ignores ctx")
		}
	})
}

// The guard is repaired without an apply, and its failures are not spammed.
func TestGatewayWatchGuardOnly(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	e.files["/proc/sys/net/ipv4/ip_forward"] = "0" // the tun stays off
	e.fg.noNft = true
	e.srv.Apply(context.Background(), "启动")
	n := len(e.versions())
	e.tick(2)
	if ks := e.gatewayStatus(t).KillSwitch; ks.Active || !strings.Contains(ks.Error, "没有找到 nft") {
		t.Fatalf("without nft = %+v", ks)
	}
	e.fg.mu.Lock()
	e.fg.noNft = false
	e.fg.mu.Unlock()
	e.tick(3)
	if ks := e.gatewayStatus(t).KillSwitch; !ks.Active || ks.Error != "" {
		t.Fatalf("with nft = %+v", ks)
	}
	if r := e.fg.runs(); len(r) != 1 {
		t.Fatalf("guard installed %d times", len(r))
	}
	// A network card that appeared later is part of the guard, too.
	macs := []string{"02:00:00:00:00:01"}
	e.srv.guard.MACs = func() ([]string, error) { return macs, nil }
	e.tick(2)
	macs = append(macs, "02:00:00:00:00:02")
	e.tick(2)
	if r := e.fg.runs(); len(r) != 3 || !strings.Contains(r[2], "02:00:00:00:00:02") {
		t.Fatalf("runs = %q", r)
	}
	if v := e.versions(); len(v) != n {
		t.Fatalf("versions = %q", v)
	}
}

// The inactive gateway's text follows the guard: it must not say "forwarded
// directly" once 断网保护 blocks that.
func TestGatewayErrFollowsGuard(t *testing.T) {
	e := newGwWatchEnv(t)
	g := model.DefaultGatewaySettings()
	g.Enabled = true
	e.srv.gw.setSource("", true, "why", "192.168.1.5")
	e.srv.gw.set(false, e.srv.gatewayErrText(g, "why", "192.168.1.5"), nil)
	if _, msg, _ := e.srv.gw.get(); !strings.Contains(msg, "直接转发") {
		t.Fatalf("msg = %q", msg)
	}
	e.srv.syncKillSwitch(context.Background(), g, []string{"192.168.1.0/24"})
	e.srv.refreshGatewayErr(g)
	if _, msg, _ := e.srv.gw.get(); !strings.HasPrefix(msg, "why。断网保护已开启") {
		t.Fatalf("msg = %q", msg)
	}
}

// Renaming a device compiles to the same config: sing-box keeps running.
// 手动重新应用 restarts it.
func TestApplyUnchangedKeepsSingBox(t *testing.T) {
	e := newGwWatchEnv(t)
	st, _ := e.st.GetSettings(context.Background())
	st.ProxyListen = "127.0.0.1"
	_ = e.st.SaveSettings(context.Background(), st)
	d := e.mkDevice(map[string]any{"name": "laptop"})
	pid := e.srv.rt.Status().PID
	if pid == 0 {
		t.Fatal("not running")
	}
	var r applyJSON
	e.mustStatus(e.do("PUT", fmt.Sprintf("/api/devices/%d", d.ID), map[string]any{
		"name": "notebook", "username": d.Username, "enabled": true, "defaultOutbound": d.DefaultOutbound}), 200).json(t, &r)
	if !r.Apply.OK || r.Apply.Status != "applied" || r.Apply.VersionID == 0 {
		t.Fatalf("apply = %+v", r.Apply)
	}
	if got := e.srv.rt.Status().PID; got != pid {
		t.Fatalf("rename restarted sing-box: %d -> %d", pid, got)
	}
	e.mustStatus(e.do("POST", "/api/apply", nil), 200).json(t, &r)
	if got := e.srv.rt.Status().PID; !r.Apply.OK || got == pid || got == 0 {
		t.Fatalf("手动重新应用: %+v, pid %d -> %d", r.Apply, pid, got)
	}
}
