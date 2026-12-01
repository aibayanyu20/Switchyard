package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"switchyard/internal/store"
)

func netDevText(rows map[string][2]uint64) string {
	s := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	for name, v := range rows {
		s += fmt.Sprintf("%6s: %d 10 0 0 0 0 0 0 %d 20 0 0 0 0 0 0\n", name, v[0], v[1])
	}
	return s
}

func TestParseNetDev(t *testing.T) {
	m := parseNetDev([]byte(netDevText(map[string][2]uint64{"eth0": {123456789012, 987654321}, "lo": {5, 5}, "sy-tun0": {1, 2}})))
	if m["eth0"] != [2]uint64{123456789012, 987654321} || m["lo"] != [2]uint64{5, 5} || len(m) != 3 {
		t.Fatalf("%+v", m)
	}
	if countableIface("lo") || countableIface("sy-tun0") || countableIface("docker0") || !countableIface("eth0") {
		t.Fatal("countable")
	}
}

// hostRig is an env whose host reads a mutable /proc/net/dev and boot id.
func hostRig(t *testing.T, st *store.Store) (*Server, map[string]string, *time.Time) {
	t.Helper()
	h, files, _ := fakeLinuxHost()
	files["/proc/sys/kernel/random/boot_id"] = "boot-1\n"
	clock := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	srv := New(Options{Store: st})
	srv.host = h
	srv.now = func() time.Time { return clock }
	return srv, files, &clock
}

func setDev(files map[string]string, rx, tx uint64) {
	files["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth0": {rx, tx}, "lo": {9, 9}})
}

// Deltas, a counter that goes backwards (wrap / reset), a reboot (new boot
// id), an interface change, and the bridge across a switchyard restart.
func TestHostTrafficSampler(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, files, clock := hostRig(t, st)
	today := func() [2]int64 {
		_, _, h := srv.traffic.todaySnapshot()
		return h
	}

	setDev(files, 1000, 2000)
	srv.sampleHost(ctx)
	if hs := srv.hostStatus(ctx); !hs.Available || hs.Iface != "eth0" || !hs.IfaceAuto || today() != [2]int64{} {
		t.Fatalf("baseline %+v %v", hs, today())
	}
	*clock = clock.Add(10 * time.Second)
	setDev(files, 1500, 4000)
	srv.sampleHost(ctx)
	if hs := srv.hostStatus(ctx); hs.RxRate != 50 || hs.TxRate != 200 || today() != [2]int64{500, 2000} {
		t.Fatalf("delta %+v %v", hs, today())
	}
	// counter went backwards (wrap): the new value is all new
	*clock = clock.Add(10 * time.Second)
	setDev(files, 100, 4100)
	srv.sampleHost(ctx)
	if today() != [2]int64{600, 2100} {
		t.Fatalf("wrap %v", today())
	}
	// reboot: counters restart, everything since boot is new
	*clock = clock.Add(10 * time.Second)
	files["/proc/sys/kernel/random/boot_id"] = "boot-2\n"
	setDev(files, 300, 300)
	srv.sampleHost(ctx)
	if today() != [2]int64{900, 2400} {
		t.Fatalf("reboot %v", today())
	}
	// interface change: new baseline, nothing counted
	if err := st.SetHostTrafficSettings(ctx, store.HostTrafficSettings{Iface: "eth1", TrafficMode: "both", WarnPercents: []int{80, 95}, ResetDay: 1}); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(10 * time.Second)
	files["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth0": {400, 400}, "eth1": {7000, 7000}})
	srv.sampleHost(ctx)
	if hs := srv.hostStatus(ctx); hs.Iface != "eth1" || hs.IfaceAuto || today() != [2]int64{900, 2400} {
		t.Fatalf("iface change %+v %v", hs, today())
	}
	*clock = clock.Add(10 * time.Second)
	files["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth1": {7100, 7050}})
	srv.sampleHost(ctx)
	if today() != [2]int64{1000, 2450} {
		t.Fatalf("eth1 delta %v", today())
	}
	if err := srv.traffic.flush(ctx); err != nil {
		t.Fatal(err)
	}
	rx, tx, _ := st.HostTrafficSince(ctx, clock.Add(-time.Hour))
	if rx != 1000 || tx != 2450 {
		t.Fatalf("persisted %d %d", rx, tx)
	}

	// Restart, same boot and interface: the downtime is bridged.
	srv2, files2, clock2 := hostRig(t, st)
	files2["/proc/sys/kernel/random/boot_id"] = "boot-2\n"
	*clock2 = clock.Add(time.Minute)
	files2["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth1": {7300, 7100}})
	srv2.sampleHost(ctx)
	_, _, h2 := srv2.traffic.todaySnapshot()
	if h2 != [2]int64{1200, 2500} {
		t.Fatalf("bridged %v", h2)
	}
	_ = srv2.traffic.flush(ctx)
	// Restart after a reboot: everything since boot counts.
	srv3, files3, clock3 := hostRig(t, st)
	files3["/proc/sys/kernel/random/boot_id"] = "boot-3\n"
	*clock3 = clock.Add(2 * time.Minute)
	files3["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth1": {10, 20}})
	srv3.sampleHost(ctx)
	_, _, h3 := srv3.traffic.todaySnapshot()
	if h3 != [2]int64{1210, 2520} {
		t.Fatalf("after reboot %v", h3)
	}
}

func TestHostTrafficUnavailable(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, _, _ := hostRig(t, st)
	srv.host.readFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	srv.sampleHost(ctx)
	hs := srv.hostStatus(ctx)
	if hs.Available || hs.Reason != "本机流量统计只支持 Linux" || hs.Quota.QuotaBytes != 0 {
		t.Fatalf("%+v", hs)
	}
}

// Host settings: validation, save, and the host_quota alert follows.
func TestHostTrafficSettingsAPI(t *testing.T) {
	e := newAuthedEnv(t)
	h, files, _ := fakeLinuxHost()
	e.srv.host = h
	files["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth0": {0, 0}})
	ctx := context.Background()
	e.srv.sampleHost(ctx)

	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"trafficMode": "egress"}), 400)
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"warnPercents": []int{80, 80}}), 400)
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"warnPercents": []int{0}}), 400)
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"warnPercents": []int{10, 20, 30, 40, 50}}), 400)
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"iface": "nope0"}), 400)
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"resetDay": 29}), 400)
	var set store.HostTrafficSettings
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"quotaGb": 1, "trafficMode": "out", "warnPercents": []int{95, 50}}), 200).json(t, &set)
	if set.QuotaGB != 1 || set.TrafficMode != "out" || set.WarnPercents[0] != 50 {
		t.Fatalf("%+v", set)
	}

	// 0.6 GiB out (rx ignored in "out" mode) = 60 % of 1 GB: warn at 50 %.
	hr := time.Now().UTC().Truncate(time.Hour).Unix()
	if err := e.st.AddTraffic(ctx, store.TrafficBatch{Host: map[int64]store.HostBucket{hr: {Iface: "eth0", RX: 50 << 30, TX: 600 << 20}}}, nil); err != nil {
		t.Fatal(err)
	}
	e.srv.evaluateQuotas(ctx)
	al, _ := e.st.ListAlerts(ctx, false)
	if len(al) != 1 || al[0].Kind != "host_quota" || al[0].Ref != "host" || al[0].Level != "warn" {
		t.Fatalf("alerts %+v", al)
	}
	var hs struct {
		Quota quotaStatus `json:"quota"`
		Step  int64       `json:"step"`
	}
	e.mustStatus(e.do("GET", "/api/traffic/host?range=24h", nil), 200).json(t, &hs)
	if hs.Quota.Used != 600<<20 || hs.Quota.Mode != "out" || hs.Quota.Crossed != 50 || hs.Step != 3600 {
		t.Fatalf("status %+v", hs)
	}
	// Quota removed: the alert clears.
	e.mustStatus(e.do("PUT", "/api/traffic/host/settings", map[string]any{"quotaGb": 0}), 200)
	e.srv.evaluateQuotas(ctx)
	if al, _ := e.st.ListAlerts(ctx, false); len(al) != 0 {
		t.Fatalf("not cleared %+v", al)
	}
}

// A sample whose settings cannot be read is skipped: it must not meter the
// auto interface instead of the chosen one (two re-baselines would lose
// the chosen interface's traffic in between).
func TestHostSampleSkipsOnSettingsError(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, files, clock := hostRig(t, st)
	if err := st.SetHostTrafficSettings(ctx, store.HostTrafficSettings{Iface: "eth1", TrafficMode: "both", WarnPercents: []int{80, 95}, ResetDay: 1}); err != nil {
		t.Fatal(err)
	}
	dev := func(eth1 uint64) {
		files["/proc/net/dev"] = netDevText(map[string][2]uint64{"eth0": {5, 5}, "eth1": {eth1, eth1}})
	}
	dev(1000)
	srv.sampleHost(ctx)
	*clock = clock.Add(time.Minute)
	dev(1100)
	broken, cancel := context.WithCancel(ctx)
	cancel() // every store read fails
	srv.sampleHost(broken)
	if hs := srv.hostStatus(ctx); hs.Iface != "eth1" || !hs.Available {
		t.Fatalf("a failed settings read changed the sampler: %+v", hs)
	}
	*clock = clock.Add(time.Minute)
	dev(1200)
	srv.sampleHost(ctx)
	if _, _, h := srv.traffic.todaySnapshot(); h != [2]int64{200, 200} {
		t.Fatalf("eth1 traffic lost across the failed read: %v", h)
	}
}

// Concurrent samples (the poller and FlushTraffic at shutdown) are
// serialized: an older counter reading stored after a newer one must not
// look like a reset that credits the whole since-boot counter.
func TestHostSampleSerialized(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, files, _ := hostRig(t, st)
	var mu sync.Mutex
	setDev(files, 500_000, 500_000)
	read := srv.host.readFile
	entered, release := make(chan struct{}), make(chan struct{})
	blockNext := false
	srv.host.readFile = func(p string) ([]byte, error) {
		mu.Lock()
		b, err := read(p)
		block := p == "/proc/net/dev" && blockNext
		if block {
			blockNext = false
		}
		mu.Unlock()
		if block {
			close(entered)
			<-release
		}
		return b, err
	}
	srv.sampleHost(ctx) // baseline 500000

	mu.Lock()
	setDev(files, 500_100, 500_100)
	blockNext = true
	mu.Unlock()
	aDone := make(chan struct{})
	go func() { srv.sampleHost(ctx); close(aDone) }() // reads 500100, then stalls
	<-entered
	mu.Lock()
	setDev(files, 500_200, 500_200)
	mu.Unlock()
	bDone := make(chan struct{})
	go func() { srv.sampleHost(ctx); close(bDone) }() // reads 500200
	select {
	case <-bDone:
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-aDone
	<-bDone
	if _, _, h := srv.traffic.todaySnapshot(); h != [2]int64{200, 200} {
		t.Fatalf("concurrent samples counted %v, want 200 each way", h)
	}
}
