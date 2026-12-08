package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

// fakeFileInfo implements os.FileInfo for fakeHost.stat.
type fakeFileInfo struct{ mode fs.FileMode }

func (f fakeFileInfo) Name() string       { return "x" }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }

// fakeLinuxHost is a healthy Linux side-router host on 192.168.1.5/24.
func fakeLinuxHost() (*hostEnv, map[string]string, map[string]fs.FileMode) {
	files := map[string]string{
		"/proc/net/route": "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
			"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
			"eth0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n",
		"/proc/sys/net/ipv4/ip_forward":          "1\n",
		"/proc/sys/net/ipv6/conf/all/forwarding": "1\n",
		"/proc/self/status":                      "Name:\tswitchyard\nCapEff:\t000001ffffffffff\nCapAmb:\t0000000000000000\n",
		"/proc/net/arp": "IP address       HW type     Flags       HW address            Mask     Device\n" +
			"192.168.1.37     0x1         0x2         3C:22:FB:AA:BB:CC     *        eth0\n" +
			"192.168.1.50     0x1         0x2         02:00:00:00:00:50     *        eth0\n" +
			"192.168.1.60     0x1         0x0         00:00:00:00:00:00     *        eth0\n",
		"/var/lib/misc/dnsmasq.leases": "1700000000 3c:22:fb:aa:bb:cc 192.168.1.37 ipad-kitchen *\n",
	}
	stats := map[string]fs.FileMode{
		"/dev/net/tun":                fs.ModeDevice | fs.ModeCharDevice | 0o666,
		"/sys/module/nf_tables":       fs.ModeDir,
		"/sys/module/nfnetlink_queue": fs.ModeDir,
	}
	h := &hostEnv{
		goos: "linux", goarch: "arm64",
		readFile: func(p string) ([]byte, error) {
			if v, ok := files[p]; ok {
				return []byte(v), nil
			}
			return nil, os.ErrNotExist
		},
		stat: func(p string) (os.FileInfo, error) {
			if m, ok := stats[p]; ok {
				return fakeFileInfo{m}, nil
			}
			return nil, os.ErrNotExist
		},
		euid:     func() int { return 0 },
		lookPath: func(string) (string, error) { return "", exec.ErrNotFound },
		run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("not available")
		},
		interfaces: func() ([]hostIface, error) {
			return []hostIface{
				{Name: "docker0", Addrs: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}},
				{Name: "eth0", Addrs: []netip.Prefix{netip.MustParsePrefix("192.168.1.5/24"), netip.MustParsePrefix("fe80::1/64")}},
			}, nil
		},
	}
	return h, files, stats
}

func checkByID(pf model.GatewayPreflight, id string) model.PreflightCheck {
	for _, c := range pf.Checks {
		if c.ID == id {
			return c
		}
	}
	return model.PreflightCheck{}
}

func TestPreflightFakeLinux(t *testing.T) {
	h, files, stats := fakeLinuxHost()
	h.lookPath = func(n string) (string, error) {
		if n == "iptables" {
			return "/sbin/iptables", nil
		}
		return "", exec.ErrNotFound
	}
	iptables := "-P INPUT ACCEPT\n-P FORWARD ACCEPT\n-P OUTPUT ACCEPT\n"
	h.run = func(_ context.Context, name string, args ...string) ([]byte, error) { return []byte(iptables), nil }
	now := time.Now()
	pf := h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, now)
	if !pf.OK || pf.LANInterface != "eth0" || pf.ServerIP != "192.168.1.5" || strings.Join(pf.LANCIDRs, ",") != "192.168.1.0/24" {
		t.Fatalf("healthy preflight = %+v", pf)
	}
	h2, _, _ := fakeLinuxHost()
	h2.lookPath = func(n string) (string, error) { return "/usr/sbin/" + n, nil }
	h2.run = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if c := checkByID(h2.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, now), "kill_switch"); c.Status != model.PreflightOK || c.Detail != "nft 可用" {
		t.Fatalf("kill_switch with nft = %+v", c)
	}
	// DefaultGatewaySettings has 断网保护 on and this host has no nft: the
	// only warn of an otherwise healthy host.
	if c := checkByID(pf, "kill_switch"); c.Status != model.PreflightWarn || !strings.Contains(c.Fix, "sudo apt install nftables") {
		t.Fatalf("kill_switch without nft = %+v", c)
	}
	off := model.DefaultGatewaySettings()
	off.KillSwitch = new(false)
	pf = h.preflight(context.Background(), off, "sing-box version 1.14.6", true, now)
	wantIDs := []string{"os", "cap_net_admin", "tun_device", "ip_forward", "ipv6_forward", "nftables", "kill_switch", "forward_policy", "input_policy", "singbox", "lan", "ipv6_leak"}
	if len(pf.Checks) != len(wantIDs) {
		t.Fatalf("checks = %+v", pf.Checks)
	}
	for i, c := range pf.Checks {
		if c.ID != wantIDs[i] || c.Status != model.PreflightOK || c.Fix != "" {
			t.Errorf("check %d = %+v", i, c)
		}
	}

	// Break things one at a time.
	files["/proc/sys/net/ipv4/ip_forward"] = "0\n"
	delete(stats, "/dev/net/tun")
	delete(stats, "/sys/module/nfnetlink_queue")
	h.euid = func() int { return 1000 }
	files["/proc/self/status"] = "CapEff:\t0000000000001000\nCapAmb:\t0000000000000000\n"
	iptables = "-P FORWARD DROP\n-A FORWARD -i docker0 -j ACCEPT\n"
	pf = h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.13.2", true, now)
	if pf.OK {
		t.Fatal("broken host passed preflight")
	}
	for id, want := range map[string]model.PreflightStatus{
		"ip_forward": model.PreflightFail, "tun_device": model.PreflightFail, "cap_net_admin": model.PreflightFail,
		"nftables": model.PreflightWarn, "forward_policy": model.PreflightWarn, "singbox": model.PreflightFail,
	} {
		c := checkByID(pf, id)
		if c.Status != want || c.Fix == "" {
			t.Errorf("%s = %+v, want %s with fix", id, c, want)
		}
	}
	if !strings.Contains(checkByID(pf, "ip_forward").Fix, "sysctl") || !strings.Contains(checkByID(pf, "forward_policy").Fix, "sy-tun0") {
		t.Errorf("fix hints lack commands: %+v", pf.Checks)
	}
	if got := preflightSummary(pf); !strings.HasPrefix(got, "旁路由未启用：主机检查未通过（") || !strings.Contains(got, "IP 转发") {
		t.Errorf("summary = %q", got)
	}
	// Ambient cap + ACCEPT for sy-tun0 fix those two.
	files["/proc/self/status"] = "CapEff:\t0000000000001000\nCapAmb:\t0000000000001000\n"
	iptables = "-P FORWARD DROP\n-A DOCKER-USER -i sy-tun0 -j ACCEPT\n"
	pf = h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, now)
	if checkByID(pf, "cap_net_admin").Status != model.PreflightOK || checkByID(pf, "forward_policy").Status != model.PreflightOK {
		t.Errorf("ambient/accept not recognised: %+v", pf.Checks)
	}
	// No tools at all → warn "无法检测".
	h.lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	pf = h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, now)
	if c := checkByID(pf, "forward_policy"); c.Status != model.PreflightWarn || !strings.Contains(c.Detail, "无法检测") {
		t.Errorf("forward_policy without tools = %+v", c)
	}
	// Configured interface that does not exist, no CIDRs → lan fail.
	g := model.DefaultGatewaySettings()
	g.LANInterface = "eth9"
	pf = h.preflight(context.Background(), g, "sing-box version 1.14.6", true, now)
	if c := checkByID(pf, "lan"); c.Status != model.PreflightFail {
		t.Errorf("lan with missing iface = %+v", c)
	}
	g.LANCIDRs = []string{"10.1.0.0/16"}
	pf = h.preflight(context.Background(), g, "sing-box version 1.14.6", true, now)
	if c := checkByID(pf, "lan"); c.Status != model.PreflightOK || strings.Join(pf.LANCIDRs, ",") != "10.1.0.0/16" {
		t.Errorf("lan with configured CIDRs = %+v %v", c, pf.LANCIDRs)
	}
	// Root without NET_ADMIN (container without cap_add) fails.
	h.euid = func() int { return 0 }
	files["/proc/self/status"] = "CapEff:\t00000000a80425fb\nCapAmb:\t0000000000000000\n"
	pf = h.preflight(context.Background(), g, "sing-box version 1.14.6", true, now)
	if c := checkByID(pf, "cap_net_admin"); c.Status != model.PreflightFail {
		t.Errorf("root without NET_ADMIN = %+v", c)
	}
}

func TestPreflightNonLinux(t *testing.T) {
	h := realHost()
	if goruntime.GOOS == "linux" {
		h.goos = "darwin"
	}
	pf := h.preflight(context.Background(), model.DefaultGatewaySettings(), "", false, time.Now())
	if pf.OK || len(pf.Checks) != 1 || pf.Checks[0].ID != "os" || pf.Checks[0].Status != model.PreflightFail ||
		!strings.Contains(pf.Checks[0].Fix, "Linux") || pf.LANCIDRs == nil {
		t.Fatalf("non-linux preflight = %+v", pf)
	}
	// Through the API too.
	e := newAuthedEnv(t)
	e.srv.host = h
	var got model.GatewayPreflight
	e.mustStatus(e.do("GET", "/api/gateway/preflight", nil), 200).json(t, &got)
	if got.OK || len(got.Checks) != 1 || got.Checks[0].ID != "os" {
		t.Fatalf("GET preflight = %+v", got)
	}
}

func TestTunStartHint(t *testing.T) {
	cases := map[string]string{
		"FATAL[0000] start service: start inbound/tun[in-tun]: configure tun interface: open tun: open /dev/net/tun: no such file or directory": "缺少 /dev/net/tun",
		"FATAL start inbound/tun[in-tun]: configure tun interface: open tun: TUNSETIFF: operation not permitted":                                "CAP_NET_ADMIN",
		"sing-box exited: exit status 1\nFATAL[0000] something else broke":                                                                      "something else broke",
	}
	for in, want := range cases {
		if got := tunStartHint(in); !strings.Contains(got, want) {
			t.Errorf("tunStartHint(%q) = %q", in, got)
		}
	}
}

func TestGatewayDeviceAPI(t *testing.T) {
	e := newAuthedEnv(t)
	// access gateway needs an identifier.
	r := e.do("POST", "/api/devices", map[string]any{"name": "tv", "access": "gateway"})
	if r.status != 400 || !strings.Contains(string(r.body), "旁路由设备至少需要填写一个 IP 或 MAC 地址") {
		t.Fatalf("no identifiers: %d %s", r.status, r.body)
	}
	r = e.do("POST", "/api/devices", map[string]any{"name": "tv", "access": "wireguard"})
	if r.status != 400 || !strings.Contains(string(r.body), "socks5、http 或 gateway") {
		t.Fatalf("bad access: %d %s", r.status, r.body)
	}
	r = e.do("POST", "/api/devices", map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"127.0.0.1"}})
	if r.status != 400 {
		t.Fatalf("loopback source ip: %d %s", r.status, r.body)
	}
	tv := e.mkDevice(map[string]any{"name": "tv", "access": "gateway",
		"sourceIps": []string{" 192.168.1.23 ", "192.168.1.23", "::ffff:192.168.1.24", "10.0.0.7/24"}, "sourceMacs": []string{"AA-BB-CC-DD-EE-FF"}})
	if strings.Join(tv.SourceIPs, ",") != "192.168.1.23,192.168.1.24,10.0.0.0/24" || strings.Join(tv.SourceMACs, ",") != "aa:bb:cc:dd:ee:ff" ||
		tv.Access != model.AccessGateway || tv.Password == "" || tv.Username != "tv" {
		t.Fatalf("created = %+v", tv)
	}
	plain := e.mkDevice(map[string]any{"name": "laptop"})
	if plain.SourceIPs == nil || plain.SourceMACs == nil || plain.Access != model.AccessSOCKS5 {
		t.Fatalf("plain device = %+v", plain)
	}
	// Overlap / duplicate → 409.
	r = e.do("POST", "/api/devices", map[string]any{"name": "pc", "access": "gateway", "sourceIps": []string{"10.0.0.128/25"}})
	if r.status != 409 || !strings.Contains(string(r.body), "IP 10.0.0.128/25 与设备「tv」的 10.0.0.0/24 重叠") {
		t.Fatalf("overlap: %d %s", r.status, r.body)
	}
	r = e.do("PUT", "/api/devices/"+strconv.FormatInt(plain.ID, 10), map[string]any{"name": "laptop", "sourceMacs": []string{"aa:bb:cc:dd:ee:ff"}})
	if r.status != 409 || !strings.Contains(string(r.body), "MAC aa:bb:cc:dd:ee:ff 已被设备「tv」使用") {
		t.Fatalf("dup mac: %d %s", r.status, r.body)
	}
	// PUT without the lists keeps them; [] replaces (and then fails the
	// gateway identifier requirement).
	var dr struct {
		Device model.Device `json:"device"`
	}
	id := strconv.FormatInt(tv.ID, 10)
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv2", "access": "gateway"}), 200).json(t, &dr)
	if strings.Join(dr.Device.SourceIPs, ",") != "192.168.1.23,192.168.1.24,10.0.0.0/24" || len(dr.Device.SourceMACs) != 1 {
		t.Fatalf("PUT without lists = %+v", dr.Device)
	}
	e.mustStatus(e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv2", "access": "gateway", "sourceMacs": []string{}}), 200).json(t, &dr)
	if len(dr.Device.SourceMACs) != 0 || len(dr.Device.SourceIPs) != 3 {
		t.Fatalf("PUT sourceMacs [] = %+v", dr.Device)
	}
	r = e.do("PUT", "/api/devices/"+id, map[string]any{"name": "tv2", "access": "gateway", "sourceIps": []string{}})
	if r.status != 400 {
		t.Fatalf("PUT removing last identifier: %d %s", r.status, r.body)
	}
	// Proxy device may carry identifiers too.
	e.mustStatus(e.do("PUT", "/api/devices/"+strconv.FormatInt(plain.ID, 10), map[string]any{"name": "laptop", "sourceIps": []string{"192.168.1.30"}}), 200).json(t, &dr)
	if dr.Device.Access != model.AccessSOCKS5 || strings.Join(dr.Device.SourceIPs, ",") != "192.168.1.30" {
		t.Fatalf("proxy device with identifier = %+v", dr.Device)
	}
}

// v0.34 本地解析: GatewaySettings.localDns.
func TestGatewayLocalDNSAPI(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	ctx := context.Background()
	// Always present, [] on a fresh store.
	r := e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200)
	if !bytes.Contains(r.body, []byte(`"localDns":[]`)) {
		t.Fatalf("fresh GET: %s", r.body)
	}
	rec := func(d string, ips ...string) map[string]any { return map[string]any{"domain": d, "ips": ips} }
	many := make([]map[string]any, 201)
	for i := range many {
		many[i] = rec(fmt.Sprintf("h%d.lan", i), "10.0.0.1")
	}
	bad := []struct {
		recs any
		want string
	}{
		{[]any{rec("bad_name.com", "10.0.0.1")}, "本地解析第 1 条：域名「bad_name.com」无效"},
		{[]any{rec("10.10.10.107", "10.10.10.107")}, "本地解析第 1 条：左边填域名，IP 填右边"},
		{[]any{rec("nas.home", "10.0.0.0/24")}, "本地解析「nas.home」：「10.0.0.0/24」是网段，这里只能填一个 IP"},
		{[]any{rec("nas.home", "127.0.0.1")}, "本地解析「nas.home」：127.0.0.1 不能用"},
		{[]any{rec("nas.home", "fd00::1")}, "本地解析「nas.home」：暂时只支持 IPv4 地址"},
		{[]any{rec("nas.local", "10.0.0.1")}, "本地解析「nas.local」：.local 结尾的域名"},
		{[]any{rec("Nas.home", "10.0.0.1"), rec("nas.home.", "10.0.0.2")}, "本地解析第 1、2 条都是「nas.home.」，删掉一条"},
		{many, "本地解析最多 200 条"},
	}
	for _, b := range bad {
		// Reported even next to a bad tun address (which returns early).
		r := e.do("PUT", "/api/gateway/settings", map[string]any{"localDns": b.recs, "tunAddress": "bad"})
		if r.status != 400 || !strings.Contains(string(r.body), "旁路由: "+b.want) || !strings.Contains(string(r.body), "tun 地址") {
			t.Errorf("PUT %v: %d %s", b.want, r.status, r.body)
		}
	}
	// Canonical list returned; an unknown "enabled" key is ignored.
	var pr struct {
		Settings json.RawMessage `json:"settings"`
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"localDns": []map[string]any{
		{"domain": "Git.Lingyu.org.cn.", "ips": []string{"10.10.10.107", " 10.10.10.107"}, "enabled": true},
		{"domain": "+.Home.example.com", "ips": []string{"192.168.1.20"}, "note": " NAS "},
	}}), 200).json(t, &pr)
	const canon = `"localDns":[{"domain":"git.lingyu.org.cn","ips":["10.10.10.107"],"note":""},{"domain":"*.home.example.com","ips":["192.168.1.20"],"note":"NAS"}]`
	if !bytes.Contains(pr.Settings, []byte(canon)) {
		t.Fatalf("PUT settings: %s", pr.Settings)
	}
	r = e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200)
	if !bytes.Contains(r.body, []byte(canon)) {
		t.Fatalf("GET: %s", r.body)
	}
	// A PUT without localDns, or with null, keeps the records.
	for _, body := range []map[string]any{{"unknownPolicy": "block"}, {"unknownPolicy": "allow", "localDns": nil}} {
		e.mustStatus(e.do("PUT", "/api/gateway/settings", body), 200).json(t, &pr)
		if !bytes.Contains(pr.Settings, []byte(canon)) {
			t.Fatalf("PUT %v dropped the records: %s", body, pr.Settings)
		}
	}
	// PUT /api/settings does not clobber them.
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["gateway"] = map[string]any{"localDns": []any{}}
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)
	if st, _ := e.st.GetSettings(ctx); len(st.Gateway.LocalDNS) != 2 {
		t.Fatalf("PUT /api/settings changed the records: %+v", st.Gateway.LocalDNS)
	}
	// [] clears them.
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"localDns": []any{}}), 200).json(t, &pr)
	if !bytes.Contains(pr.Settings, []byte(`"localDns":[]`)) {
		t.Fatalf("[] did not clear: %s", pr.Settings)
	}
	if st, _ := e.st.GetSettings(ctx); st.Gateway.LocalDNS == nil || len(st.Gateway.LocalDNS) != 0 {
		t.Fatalf("stored: %#v", st.Gateway.LocalDNS)
	}
}

// v0.34 本地解析: a stored record that does not validate (restored from a
// newer version's backup, say) fails only the tun config; the DNS fallback
// config still applies, with the usable part of the records.
func TestGatewayLocalDNSInvalidStoredKeepsProxyMode(t *testing.T) {
	e := newGwWatchEnv(t)
	e.enable()
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.Gateway.LocalDNS = []model.LocalDNSRecord{
		{Domain: "nas.home", IPs: []string{"10.0.0.2", "fd00::2"}},
		{Domain: "v6.home", IPs: []string{"fd00::3"}},
	}
	if err := e.st.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	res := e.srv.Apply(ctx, "启动")
	if !res.OK || res.Status != "applied" || res.Gateway == nil || res.Gateway.Active ||
		!strings.Contains(res.Gateway.Error, "暂时只支持 IPv4 地址") {
		t.Fatalf("apply = %+v %+v", res, res.Gateway)
	}
	cfg, _ := e.srv.rt.CurrentConfig()
	if !strings.Contains(string(cfg), compiler.GatewayDNSFallbackTag) || strings.Contains(string(cfg), `"in-tun"`) ||
		!strings.Contains(string(cfg), "IN A 10.0.0.2") || strings.Contains(string(cfg), "fd00::") || strings.Contains(string(cfg), "v6.home") {
		t.Fatalf("applied config: %s", cfg)
	}
	if e.srv.gw.dnsFallbackBad("192.168.1.5") {
		t.Error("DNS fallback marked bad")
	}
}

func TestLocalDNSOnlyChange(t *testing.T) {
	a := model.DefaultGatewaySettings()
	b := a
	if localDNSOnlyChange(a, b) {
		t.Fatal("nothing changed")
	}
	b.LocalDNS = []model.LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}}}
	if !localDNSOnlyChange(a, b) {
		t.Fatal("only records changed")
	}
	b.UnknownPolicy = model.UnknownBlock
	if localDNSOnlyChange(a, b) {
		t.Fatal("policy changed too")
	}
}

func TestGatewaySettingsAPI(t *testing.T) {
	e := newAuthedEnv(t)
	h, files, _ := fakeLinuxHost()
	e.srv.host = h
	var gs struct {
		Settings model.GatewaySettings `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/gateway/settings", nil), 200).json(t, &gs)
	if gs.Settings.Enabled || gs.Settings.UnknownPolicy != "allow" || gs.Settings.TunAddress != "198.18.0.1/30" || gs.Settings.LANCIDRs == nil {
		t.Fatalf("defaults = %+v", gs.Settings)
	}
	bad := []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"remoteDns": "udp://1.1.1.1"}, "远程 DNS"},
		{map[string]any{"tunAddress": "192.168.1.0/30"}, "与局域网网段 192.168.1.0/24 重叠"},
		{map[string]any{"tunAddress": "10.0.0.0/16"}, "tun 地址"},
		{map[string]any{"unknownPolicy": "direct"}, "未知设备策略"},
		{map[string]any{"unknownOutbound": "node:42"}, "节点 #42 不存在"},
		{map[string]any{"lanInterface": "eth0; rm -rf"}, "网卡名"},
		{map[string]any{"lanCidrs": []string{"0.0.0.0/0"}}, "范围太大"},
	}
	for _, b := range bad {
		r := e.do("PUT", "/api/gateway/settings", b.body)
		if r.status != 400 || !strings.Contains(string(r.body), "旁路由: ") || !strings.Contains(string(r.body), b.want) {
			t.Errorf("PUT %v: %d %s", b.body, r.status, r.body)
		}
	}
	// Enabling while preflight fails is allowed and reported.
	files["/proc/sys/net/ipv4/ip_forward"] = "0"
	var pr struct {
		Settings  model.GatewaySettings  `json:"settings"`
		Preflight model.GatewayPreflight `json:"preflight"`
		Apply     ApplyResult            `json:"apply"`
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true, "lanCidrs": []string{"192.168.1.9/24", "192.168.1.0/24"}}), 200).json(t, &pr)
	if !pr.Settings.Enabled || strings.Join(pr.Settings.LANCIDRs, ",") != "192.168.1.0/24" || pr.Settings.RemoteDNS != "tcp://1.1.1.1" {
		t.Fatalf("saved = %+v", pr.Settings)
	}
	if pr.Preflight.OK || pr.Apply.Gateway == nil || !pr.Apply.Gateway.Requested || pr.Apply.Gateway.Active ||
		!strings.HasPrefix(pr.Apply.Gateway.Error, "旁路由未启用：主机检查未通过（") {
		t.Fatalf("apply = %+v preflight ok %v", pr.Apply, pr.Preflight.OK)
	}
	vs, _ := e.st.ListConfigVersions(context.Background(), 1)
	if len(vs) == 0 || vs[0].Reason != "开启旁路由" || strings.Contains(vs[0].Config, "in-tun") {
		t.Fatalf("version = %+v", vs)
	}
	// PUT /api/settings ignores the gateway key.
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sr.Settings["gateway"] = map[string]any{"enabled": false, "unknownPolicy": "block"}
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)
	st, _ := e.st.GetSettings(context.Background())
	if !st.Gateway.Enabled || st.Gateway.UnknownPolicy != "allow" {
		t.Fatalf("PUT /api/settings changed gateway: %+v", st.Gateway)
	}
	// Status reports the state with resolved LAN info.
	var status struct {
		Gateway model.GatewayState `json:"gateway"`
	}
	e.mustStatus(e.do("GET", "/api/status", nil), 200).json(t, &status)
	if !status.Gateway.Enabled || status.Gateway.Active || status.Gateway.Error == "" || status.Gateway.ServerIP != "192.168.1.5" ||
		status.Gateway.LANInterface != "eth0" {
		t.Fatalf("status gateway = %+v", status.Gateway)
	}
	// The unknown outbound node blocks deleting it.
	nodes := e.mkNodes(t)
	var off struct {
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": false, "unknownOutbound": "node:" + strconv.FormatInt(nodes[0], 10)}), 200).json(t, &off)
	if off.Apply.Gateway != nil { // neither enabled nor previously active
		t.Fatalf("disable apply = %+v", off.Apply)
	}
	r := e.do("DELETE", "/api/nodes/"+strconv.FormatInt(nodes[0], 10), nil)
	if r.status != 409 || !strings.Contains(string(r.body), "未知设备默认出口") {
		t.Fatalf("delete referenced node: %d %s", r.status, r.body)
	}
}

// mkNodes creates one node via import and returns its id.
func (e *testEnv) mkNodes(t *testing.T) []int64 {
	t.Helper()
	ns, err := e.st.CreateNodes(context.Background(), []model.Node{{Name: "n1", Enabled: true,
		Outbound: []byte(`{"type":"socks","server":"10.9.9.9","server_port":1080}`)}})
	if err != nil {
		t.Fatal(err)
	}
	return []int64{ns[0].ID}
}

func TestGatewayActivityAndDiscovery(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	ctx := context.Background()
	tv := e.mkDevice(map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"192.168.1.10"}})
	byMAC := e.mkDevice(map[string]any{"name": "pad", "access": "gateway", "sourceMacs": []string{"02:00:00:00:00:50"}})
	proxy := e.mkDevice(map[string]any{"name": "laptop"})

	// Inactive: captured connections are ignored, clients endpoint is empty.
	conns := []clashConnection{
		{Rule: "inbound=in-tun source_ip_cidr=192.168.1.10/32 => route(direct)", Upload: 10, Download: 100,
			Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.10"}},
		{Rule: "inbound=in-tun => route(direct)", Upload: 1, Download: 2, Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.50"}},
		{Rule: "inbound=in-tun source_ip_cidr=192.168.1.0/24 => route(direct)", Upload: 5, Download: 50,
			Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.37"}},
		{Rule: "inbound=in-tun source_ip_cidr=192.168.1.0/24 => route(direct)", Upload: 5, Download: 50,
			Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.37"}},
		{Rule: "inbound=in-tun => route(direct)", Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "172.17.0.2"}}, // not LAN
		{Rule: "auth_user=" + proxy.Username + " => route(direct)", Upload: 3, Download: 4, Metadata: clashMetadata{Type: "mixed/in-proxy", SourceIP: "192.168.1.10"}},
	}
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	var cr struct {
		Active  bool                     `json:"active"`
		Clients []model.DiscoveredClient `json:"clients"`
	}
	e.mustStatus(e.do("GET", "/api/gateway/clients", nil), 200).json(t, &cr)
	if cr.Active || len(cr.Clients) != 0 {
		t.Fatalf("inactive clients = %+v", cr)
	}

	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	var a struct {
		Available     bool                      `json:"available"`
		GatewayActive bool                      `json:"gatewayActive"`
		Devices       map[string]deviceActivity `json:"devices"`
	}
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
	if !a.Available || !a.GatewayActive {
		t.Fatalf("activity = %+v", a)
	}
	if d := a.Devices[tv.Username]; !d.Online || d.GatewayConnections != 1 || d.ProxyConnections != 0 || d.SourceIP != "192.168.1.10" ||
		d.GatewayLastSeen == nil || d.Upload != 10 {
		t.Errorf("tv = %+v", d)
	}
	if d := a.Devices[byMAC.Username]; d.GatewayConnections != 1 || d.SourceIP != "192.168.1.50" {
		t.Errorf("pad (by MAC) = %+v", d)
	}
	if d := a.Devices[proxy.Username]; d.ProxyConnections != 1 || d.GatewayConnections != 0 || d.GatewayLastSeen != nil {
		t.Errorf("laptop = %+v", d)
	}
	e.mustStatus(e.do("GET", "/api/gateway/clients", nil), 200).json(t, &cr)
	if !cr.Active || len(cr.Clients) != 1 {
		t.Fatalf("clients = %+v", cr)
	}
	c := cr.Clients[0]
	if c.IP != "192.168.1.37" || c.MAC != "3c:22:fb:aa:bb:cc" || c.Hostname != "ipad-kitchen" || c.Connections != 2 || c.Download != 100 || c.LastSeen.IsZero() {
		t.Fatalf("client = %+v", c)
	}

	// Only tun connections with no proxy attribution: still available.
	e.srv.act.recordAll(e.srv.now(), conns[:3], e.srv.gatewayAttribution(ctx, conns[:3]))
	e.mustStatus(e.do("GET", "/api/devices/activity", nil), 200).json(t, &a)
	if !a.Available {
		t.Fatal("tun-only connections made activity unavailable")
	}

	// Gateway check of the tv device: traffic seen → ok.
	st, _ := e.st.GetSettings(ctx)
	st.Gateway.Enabled = true
	_ = e.st.SaveSettings(ctx, st)
	tvDev, _ := e.st.GetDevice(ctx, tv.ID)
	res, ce := e.srv.checkDevice(ctx, tvDev, st)
	if ce != nil || !res.OK || res.Mode != model.PathGateway || res.SourceIP != "192.168.1.10" || res.LastSeen == nil || res.ExitIP != "" {
		t.Fatalf("gateway check = %+v %v", res, ce)
	}
	if got, _ := e.st.GetDevice(ctx, tv.ID); got.LastCheck == nil || got.LastCheck.Mode != model.PathGateway || !got.LastCheck.OK {
		t.Fatalf("persisted check = %+v", got.LastCheck)
	}
	// No traffic for a while → hint with the server IP.
	e.srv.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	e.srv.act.recordAll(e.srv.now(), nil, e.srv.gatewayAttribution(ctx, nil))
	res, _ = e.srv.checkDevice(ctx, tvDev, st)
	if res.OK || !strings.Contains(res.Error, "最近 5 分钟没有收到这台设备的流量：请确认它的网关和 DNS 都设为 192.168.1.5") {
		t.Fatalf("stale gateway check = %+v", res)
	}
	e.srv.gw.set(false, "boom", nil)
	if res, _ = e.srv.checkDevice(ctx, tvDev, st); res.Error != "旁路由未生效：boom" {
		t.Fatalf("inactive check = %+v", res)
	}
	st.Gateway.Enabled = false
	if res, _ = e.srv.checkDevice(ctx, tvDev, st); res.Error != "旁路由模式未开启" {
		t.Fatalf("disabled check = %+v", res)
	}

	// Dismiss; adding the client as a device removes it from discovery.
	e.srv.now = time.Now
	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	e.mustStatus(e.do("DELETE", "/api/gateway/clients/192.168.1.37", nil), 200)
	e.mustStatus(e.do("DELETE", "/api/gateway/clients/192.168.1.37", nil), 404)
	e.mustStatus(e.do("DELETE", "/api/gateway/clients/not-an-ip", nil), 400)
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	e.mustStatus(e.do("GET", "/api/gateway/clients", nil), 200).json(t, &cr)
	if len(cr.Clients) != 1 {
		t.Fatalf("dismissed client did not come back: %+v", cr)
	}
	// One-click add (by MAC only): gone from the list right away, before any
	// poll, and a poll with no captured connections forgets it.
	e.mkDevice(map[string]any{"name": "ipad", "access": "gateway", "sourceMacs": []string{c.MAC}})
	e.mustStatus(e.do("GET", "/api/gateway/clients", nil), 200).json(t, &cr)
	if len(cr.Clients) != 0 {
		t.Fatalf("added client still listed before the next poll: %+v", cr)
	}
	e.srv.act.recordAll(e.srv.now(), nil, e.srv.gatewayAttribution(ctx, nil))
	if e.srv.act.mu.Lock(); len(e.srv.act.discovered) != 0 {
		t.Errorf("idle poll kept the added client: %v", e.srv.act.discovered)
	}
	e.srv.act.mu.Unlock()
	e.srv.act.recordAll(e.srv.now(), conns, e.srv.gatewayAttribution(ctx, conns))
	e.mustStatus(e.do("GET", "/api/gateway/clients", nil), 200).json(t, &cr)
	if len(cr.Clients) != 0 {
		t.Fatalf("added client still discovered: %+v", cr)
	}
}

// v0.16: a device reached both through the proxy and as a 旁路由 client
// reports one live speed, the sum of both paths; discovered clients do not
// leak into it.
func TestGatewayActivityRateSum(t *testing.T) {
	e := newAuthedEnv(t)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	ctx := context.Background()
	tv := e.mkDevice(map[string]any{"name": "tv", "access": "gateway", "sourceIps": []string{"192.168.1.10"}})
	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	conns := func(gwUp, gwDown, pxUp, pxDown, discUp int64) []clashConnection {
		return []clashConnection{
			{ID: "g1", Rule: "inbound=in-tun => route(direct)", Upload: gwUp, Download: gwDown,
				Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.10"}},
			{ID: "p1", Rule: "auth_user=" + tv.Username + " => route(direct)", Upload: pxUp, Download: pxDown,
				Metadata: clashMetadata{Type: "mixed/in-proxy", SourceIP: "192.168.1.10"}},
			{ID: "d1", Rule: "inbound=in-tun => route(direct)", Upload: discUp, Download: discUp,
				Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: "192.168.1.37"}},
		}
	}
	t0 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	c0 := conns(100, 1000, 10, 10, 0)
	e.srv.act.recordAll(t0, c0, e.srv.gatewayAttribution(ctx, c0))
	t1 := t0.Add(2 * time.Second)
	c1 := conns(300, 5000, 50, 1010, 1<<20)
	e.srv.act.recordAll(t1, c1, e.srv.gatewayAttribution(ctx, c1))
	_, m := e.srv.act.snapshot(t1, nil)
	d := m[tv.Username]
	// gateway 200/4000 + proxy 40/1000 over 2 s.
	if d.GatewayConnections != 1 || d.ProxyConnections != 1 || d.UpRate != 120 || d.DownRate != 2500 {
		t.Fatalf("tv = %+v", d)
	}
}

func TestDiscoveredCapAndTTL(t *testing.T) {
	a := newActivityTracker()
	gw := &gatewayAttribution{lan: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, neigh: (&hostEnv{goos: "darwin"}).newNeighbours()}
	now := time.Now()
	var conns []clashConnection
	for i := 0; i < maxDiscovered+20; i++ {
		ip := netip.AddrFrom4([4]byte{10, 0, byte(i / 250), byte(i%250 + 1)})
		conns = append(conns, clashConnection{Metadata: clashMetadata{Type: "tun/in-tun", SourceIP: ip.String()}})
	}
	a.recordAll(now, conns, gw)
	if n := len(a.discoveredList(now)); n != maxDiscovered {
		t.Fatalf("discovered = %d", n)
	}
	later := now.Add(discoveredTTL + time.Minute)
	a.recordAll(later, conns[:1], gw)
	if l := a.discoveredList(later); len(l) != 1 || l[0].IP != "10.0.0.1" {
		t.Fatalf("after ttl = %+v", l)
	}
}

// With a real sing-box on a non-Linux host and a fake host that passes
// preflight, the tun config fails `sing-box check` (auto_redirect is
// Linux-only), and apply must fall back to a working proxy-only config.
func TestGatewayApplyFallbackRealSingBox(t *testing.T) {
	if goruntime.GOOS == "linux" {
		t.Skip("would create a real tun on Linux; covered by scripts/e2e-gateway.sh")
	}
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	clash := "127.0.0.1:" + strconv.Itoa(freePort(t))
	e := newEnv(t, bin, clash)
	e.mustStatus(e.do("POST", "/api/auth/setup", map[string]string{"token": testSetupToken, "password": "password123"}), 204)
	h, _, _ := fakeLinuxHost()
	e.srv.host = h
	ctx := context.Background()
	st, _ := e.st.GetSettings(ctx)
	st.ProxyListen, st.ProxyPort = "127.0.0.1", freePort(t)
	_ = e.st.SaveSettings(ctx, st)
	e.mkDevice(map[string]any{"name": "laptop"})
	var pr struct {
		Apply ApplyResult `json:"apply"`
	}
	e.mustStatus(e.do("PUT", "/api/gateway/settings", map[string]any{"enabled": true}), 200).json(t, &pr)
	if !pr.Apply.OK || pr.Apply.Status != "applied" || pr.Apply.Gateway == nil || pr.Apply.Gateway.Active ||
		!strings.HasPrefix(pr.Apply.Gateway.Error, "旁路由启动失败，已自动关闭旁路由并恢复代理模式：") {
		t.Fatalf("apply = %+v", pr.Apply)
	}
	// tun config (check_failed) → DNS fallback on the fake server IP (cannot
	// bind 192.168.1.5:53 here: start_failed) → plain proxy (applied).
	vs, _ := e.st.ListConfigVersions(ctx, 3)
	for i := range vs {
		full, _ := e.st.GetConfigVersion(ctx, vs[i].ID)
		vs[i].Config = full.Config
	}
	if len(vs) != 3 || vs[2].Status != "check_failed" || !strings.Contains(vs[2].Config, "in-tun") ||
		vs[1].Status != "start_failed" || !strings.Contains(vs[1].Config, compiler.GatewayDNSFallbackTag) ||
		vs[0].Status != "applied" || strings.Contains(vs[0].Config, "in-tun") || strings.Contains(vs[0].Config, compiler.GatewayDNSFallbackTag) {
		t.Fatalf("versions = %+v", vs)
	}
	if !e.srv.gw.dnsFallbackBad("192.168.1.5") {
		t.Error("failed DNS fallback not remembered")
	}
	// The next apply skips the DNS fallback that cannot start.
	all, _ := e.st.ListConfigVersions(ctx, 50)
	n := len(all)
	e.srv.Apply(ctx, "again")
	vs, _ = e.st.ListConfigVersions(ctx, 50)
	if len(vs) != n+2 || vs[0].Status != "applied" || vs[1].Status != "check_failed" {
		t.Fatalf("re-apply versions = %d %+v", len(vs), vs[:2])
	}
	if !e.srv.rt.Status().Running {
		t.Fatal("proxy mode not running after fallback")
	}
	// A running tun config (simulated: the state says active) whose
	// successor fails is kept: no proxy-only fallback is applied.
	e.srv.gw.set(true, "", []string{"192.168.1.0/24"})
	all, _ = e.st.ListConfigVersions(ctx, 50)
	n = len(all)
	res := e.srv.Apply(ctx, "edit")
	if res.OK || res.Status != "check_failed" || res.Gateway == nil || !res.Gateway.Active ||
		!strings.HasPrefix(res.Gateway.Error, "新配置未能生效，旁路由继续运行上一版配置：") {
		t.Fatalf("kept-previous apply = %+v %+v", res, res.Gateway)
	}
	if vs, _ = e.st.ListConfigVersions(ctx, 50); len(vs) != n+1 {
		t.Fatalf("kept-previous applied a fallback: %d versions, want %d", len(vs), n+1)
	}
	if active, _, _ := e.srv.gw.get(); !active || !e.srv.rt.Status().Running {
		t.Fatal("previous config not kept")
	}
}

func TestFirewallPreflight(t *testing.T) {
	h, _, _ := fakeLinuxHost()
	var ipt, nft string
	h.lookPath = func(n string) (string, error) {
		if (n == "iptables" && ipt != "") || (n == "nft" && nft != "") {
			return "/usr/sbin/" + n, nil
		}
		return "", exec.ErrNotFound
	}
	h.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if strings.HasSuffix(name, "iptables") {
			return []byte(ipt), nil
		}
		return []byte(nft), nil
	}
	check := func(name string, wantFwd, wantIn model.PreflightStatus) {
		t.Helper()
		pf := h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, time.Now())
		f, i := checkByID(pf, "forward_policy"), checkByID(pf, "input_policy")
		if f.Status != wantFwd || i.Status != wantIn {
			t.Errorf("%s: forward=%s (%s) input=%s (%s), want %s/%s", name, f.Status, f.Detail, i.Status, i.Detail, wantFwd, wantIn)
		}
		if i.Status != model.PreflightOK && !strings.Contains(i.Fix, "--ctstate DNAT") {
			t.Errorf("%s: input fix = %q", name, i.Fix)
		}
	}
	// ufw: INPUT DROP, only established/related accepted.
	ipt = "-P INPUT DROP\n-P FORWARD DROP\n-P OUTPUT ACCEPT\n-A INPUT -j ufw-before-input\n" +
		"-A ufw-before-input -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT\n" +
		"-A ufw-user-forward -i sy-tun0 -j ACCEPT\n-A ufw-user-forward -o sy-tun0 -j ACCEPT\n"
	check("ufw", model.PreflightOK, model.PreflightWarn)
	ipt += "-A INPUT -m conntrack --ctstate DNAT -j ACCEPT\n"
	check("ufw+dnat", model.PreflightOK, model.PreflightOK)
	// An INPUT accept for sy-tun0 is not a FORWARD accept.
	ipt = "-P INPUT ACCEPT\n-P FORWARD DROP\n-A INPUT -i sy-tun0 -j ACCEPT\n"
	check("input-only tun accept", model.PreflightWarn, model.PreflightOK)

	// iptables-nft says FORWARD is fine, but a native nft forward chain drops.
	ipt = "-P INPUT ACCEPT\n-P FORWARD ACCEPT\n-P OUTPUT ACCEPT\n"
	nft = `table ip filter {
	chain FORWARD {
		type filter hook forward priority filter; policy accept;
	}
}
table inet sing-box {
	chain prerouting {
		type nat hook prerouting priority dstnat; policy accept;
		meta l4proto tcp redirect to :38207
	}
}
table inet filter {
	set lan {
		type ipv4_addr
		elements = { 192.168.1.2, 192.168.1.3 }
	}
	chain input {
		type filter hook input priority filter; policy drop;
		ct state established,related accept
		tcp dport { 22, 58880 } accept
	}
	chain forward {
		type filter hook forward priority filter; policy drop;
	}
}
`
	check("native nft drop", model.PreflightWarn, model.PreflightWarn)
	nft = strings.Replace(nft, "priority filter; policy drop;\n\t}", "priority filter; policy drop;\n\t\tiifname \"sy-tun0\" accept comment \"switchyard\"\n\t\toifname \"sy-tun0\" accept comment \"switchyard\"\n\t}", 1)
	nft = strings.Replace(nft, "tcp dport { 22, 58880 } accept", "tcp dport { 22, 58880 } accept\n\t\tct status dnat accept comment \"switchyard\"", 1)
	check("native nft fixed", model.PreflightOK, model.PreflightOK)

	// firewalld: policy accept but a final catch-all reject; filter_INPUT
	// already accepts DNAT.
	ipt = ""
	nft = `table inet firewalld {
	chain filter_INPUT {
		type filter hook input priority filter + 10; policy accept;
		ct state { established, related } accept
		ct status dnat accept
		iifname "lo" accept
		reject with icmpx admin-prohibited
	}
	chain filter_FORWARD {
		type filter hook forward priority filter + 10; policy accept;
		ct state { established, related } accept
		counter packets 3 bytes 180 reject with icmpx admin-prohibited
	}
}
`
	check("firewalld", model.PreflightWarn, model.PreflightOK)
	// With only nft and no iptables, xtables-style chains are inspected too.
	nft = "table ip filter {\n\tchain FORWARD {\n\t\ttype filter hook forward priority filter; policy drop;\n\t}\n}\n"
	check("nft-only xtables chain", model.PreflightWarn, model.PreflightOK)
}

func TestIPv6ForwardPreflight(t *testing.T) {
	h, files, _ := fakeLinuxHost()
	get := func() model.PreflightCheck {
		pf := h.preflight(context.Background(), model.DefaultGatewaySettings(), "sing-box version 1.14.6", true, time.Now())
		return checkByID(pf, "ipv6_forward")
	}
	files["/proc/sys/net/ipv6/conf/all/forwarding"] = "0\n"
	if c := get(); c.Status != model.PreflightOK || !strings.Contains(c.Detail, "不需要") {
		t.Errorf("ipv6 forwarding off = %+v", c)
	}
	// On, with a SLAAC (global) IPv6 on the LAN interface and accept_ra 1:
	// the host would stop accepting RAs.
	files["/proc/sys/net/ipv6/conf/all/forwarding"] = "1\n"
	files["/proc/sys/net/ipv6/conf/eth0/accept_ra"] = "1\n"
	h.interfaces = func() ([]hostIface, error) {
		return []hostIface{{Name: "eth0", Addrs: []netip.Prefix{netip.MustParsePrefix("192.168.1.5/24"), netip.MustParsePrefix("2001:db8::5/64")}}}, nil
	}
	if c := get(); c.Status != model.PreflightWarn || !strings.Contains(c.Fix, "accept_ra=2") {
		t.Errorf("ipv6 forwarding on with SLAAC = %+v", c)
	}
	files["/proc/sys/net/ipv6/conf/eth0/accept_ra"] = "2\n"
	if c := get(); c.Status != model.PreflightOK {
		t.Errorf("ipv6 forwarding on with accept_ra=2 = %+v", c)
	}
}
