package api

// Host side of 旁路由 (gateway) mode: LAN detection, preflight checks,
// neighbour table and DHCP lease lookups (docs/API.md "旁路由 / gateway
// mode (v0.5)" → Preflight / Discovered clients). Everything goes through
// hostEnv so tests can fake a Linux host on any OS.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

const hostCmdTimeout = 3 * time.Second

type hostIface struct {
	Name  string
	Addrs []netip.Prefix // interface addresses with their prefix length
}

// hostEnv abstracts the host for gateway preflight / detection.
type hostEnv struct {
	goos, goarch string
	readFile     func(string) ([]byte, error)
	stat         func(string) (os.FileInfo, error)
	euid         func() int
	lookPath     func(string) (string, error)
	// run executes a read-only command (with hostCmdTimeout) and returns
	// its combined output.
	run        func(ctx context.Context, name string, args ...string) ([]byte, error)
	interfaces func() ([]hostIface, error)
}

func realHost() *hostEnv {
	return &hostEnv{
		goos: goruntime.GOOS, goarch: goruntime.GOARCH,
		readFile: os.ReadFile, stat: os.Stat, euid: os.Geteuid, lookPath: exec.LookPath,
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, hostCmdTimeout)
			defer cancel()
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		interfaces: realInterfaces,
	}
}

func realInterfaces() ([]hostIface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []hostIface
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		hi := hostIface{Name: ifc.Name}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			na, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ones, _ := ipn.Mask.Size()
			na = na.Unmap()
			if na.Is4() && ones > 32 {
				ones -= 96
			}
			hi.Addrs = append(hi.Addrs, netip.PrefixFrom(na, ones))
		}
		out = append(out, hi)
	}
	return out, nil
}

// lanInfo is the resolved LAN side.
type lanInfo struct {
	iface    string
	cidrs    []string // configured, else auto-detected masked IPv4 prefixes; never nil
	serverIP string   // first IPv4 of iface
	global6  bool     // iface has a global IPv6 address
	found    bool     // iface exists
}

// defaultRouteIface parses /proc/net/route for the IPv4 default route with
// the lowest metric ("" if none / not Linux).
func (h *hostEnv) defaultRouteIface() string {
	b, err := h.readFile("/proc/net/route")
	if err != nil {
		return ""
	}
	best, bestMetric := "", -1
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, _ := strconv.ParseUint(f[3], 16, 32)
		if flags&1 == 0 { // RTF_UP
			continue
		}
		metric, _ := strconv.Atoi(f[6])
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = f[0], metric
		}
	}
	return best
}

func usableLANAddr(a netip.Addr) bool {
	return a.IsValid() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsUnspecified() && !a.IsMulticast()
}

// detectLAN resolves the LAN interface / CIDRs / server IP from the gateway
// settings (configured values win) and the host. Cheap: no shell-outs.
func (h *hostEnv) detectLAN(g model.GatewaySettings) lanInfo {
	info := lanInfo{cidrs: []string{}}
	ifs, _ := h.interfaces()
	name := strings.TrimSpace(g.LANInterface)
	if name == "" {
		name = h.defaultRouteIface()
	}
	var pick *hostIface
	if name != "" {
		for i := range ifs {
			if ifs[i].Name == name {
				pick = &ifs[i]
			}
		}
	}
	if pick == nil && strings.TrimSpace(g.LANInterface) == "" {
		// No /proc/net/route (non-Linux) or the default-route interface has
		// no address: first interface with a private IPv4.
		for i := range ifs {
			for _, p := range ifs[i].Addrs {
				if p.Addr().Is4() && p.Addr().IsPrivate() && pick == nil {
					pick = &ifs[i]
				}
			}
		}
	}
	if pick != nil {
		info.iface, info.found = pick.Name, true
		for _, p := range pick.Addrs {
			a := p.Addr()
			if !usableLANAddr(a) {
				continue
			}
			if a.Is4() {
				if info.serverIP == "" {
					info.serverIP = a.String()
				}
				c := p.Masked().String()
				if !slices.Contains(info.cidrs, c) {
					info.cidrs = append(info.cidrs, c)
				}
			} else if a.IsGlobalUnicast() && !a.IsPrivate() {
				info.global6 = true
			}
		}
	} else {
		info.iface = name
	}
	if len(g.LANCIDRs) > 0 {
		info.cidrs = slices.Clone(g.LANCIDRs)
	}
	return info
}

// lanSettled reports whether cidrs, detected on iface, really are the LAN.
// Without a default route (no DHCP lease yet, cable out) detectLAN takes the
// first interface with a private address instead, which may be a Docker
// bridge: good enough to show, not to act on.
func (h *hostEnv) lanSettled(g model.GatewaySettings, iface string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return false
	}
	return len(g.LANCIDRs) > 0 || strings.TrimSpace(g.LANInterface) != "" || iface == h.defaultRouteIface()
}

// preflight runs the host checks. sbVersion is the first line of
// `sing-box version` ("" if unavailable).
func (h *hostEnv) preflight(ctx context.Context, g model.GatewaySettings, sbVersion string, sbOK bool, now time.Time) model.GatewayPreflight {
	lan := h.detectLAN(g)
	pf := model.GatewayPreflight{OK: true, Checks: []model.PreflightCheck{}, LANInterface: lan.iface,
		LANCIDRs: lan.cidrs, ServerIP: lan.serverIP, CheckedAt: now.UTC()}
	add := func(id, title string, st model.PreflightStatus, detail, fix string) {
		if st == model.PreflightOK {
			fix = ""
		}
		if st == model.PreflightFail {
			pf.OK = false
		}
		pf.Checks = append(pf.Checks, model.PreflightCheck{ID: id, Title: title, Status: st, Detail: detail, Fix: fix})
	}
	if h.goos != "linux" {
		add(model.CheckOS, "操作系统为 Linux", model.PreflightFail, h.goos+"/"+h.goarch,
			"旁路由只支持 Linux 主机（Docker Desktop / macOS / Windows 不行）。请把 switchyard 装在局域网里的一台 Linux 机器上（树莓派、NAS、软路由、虚拟机都可以），代理模式不受影响。")
		return pf
	}
	add(model.CheckOS, "操作系统为 Linux", model.PreflightOK, h.goos+"/"+h.goarch, "")

	// CAP_NET_ADMIN: the sing-box child needs it, i.e. root or an ambient cap.
	// Root in a container may still lack it (Docker drops NET_ADMIN unless
	// cap_add), so for root the effective set is checked too.
	const capNetAdmin = 12
	eff, amb, capsOK := procCaps(h.readFile)
	has := func(m uint64) bool { return m&(1<<capNetAdmin) != 0 }
	fix := "用 root 运行，或重新运行 install.sh --gateway（systemd 单元会加上 AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE）。\nDocker：cap_add: [NET_ADMIN]"
	if h.euid() == 0 {
		if !capsOK || has(eff) {
			add(model.CheckCapNetAdmin, "网络管理权限 (CAP_NET_ADMIN)", model.PreflightOK, "以 root 运行", "")
		} else {
			add(model.CheckCapNetAdmin, "网络管理权限 (CAP_NET_ADMIN)", model.PreflightFail, "以 root 运行，但没有 CAP_NET_ADMIN（容器没有加 NET_ADMIN？）", fix)
		}
	} else {
		switch {
		case has(eff) && has(amb):
			add(model.CheckCapNetAdmin, "网络管理权限 (CAP_NET_ADMIN)", model.PreflightOK, "已通过 ambient capability 授予", "")
		case has(eff):
			add(model.CheckCapNetAdmin, "网络管理权限 (CAP_NET_ADMIN)", model.PreflightFail, "当前进程有 CAP_NET_ADMIN，但不是 ambient，sing-box 子进程拿不到", fix)
		default:
			add(model.CheckCapNetAdmin, "网络管理权限 (CAP_NET_ADMIN)", model.PreflightFail, "不是 root，且没有 CAP_NET_ADMIN", fix)
		}
	}

	if fi, err := h.stat("/dev/net/tun"); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		detail := "不存在"
		if err == nil {
			detail = "不是字符设备"
		}
		add(model.CheckTunDevice, "TUN 设备 (/dev/net/tun)", model.PreflightFail, detail,
			"执行：sudo modprobe tun\nDocker：devices: [\"/dev/net/tun:/dev/net/tun\"]\nsystemd：DeviceAllow=/dev/net/tun rw（install.sh --gateway 会配置），且不要设置 PrivateDevices=yes")
	} else {
		add(model.CheckTunDevice, "TUN 设备 (/dev/net/tun)", model.PreflightOK, "存在", "")
	}

	// IPv4 only: v0.5 captures IPv4 (LAN CIDRs / unknown layer are IPv4)
	// and turning on IPv6 forwarding makes the kernel ignore router
	// advertisements, so a SLAAC host would lose its IPv6 route.
	fwdFix := "执行：echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system\n或重新运行 install.sh --gateway\nDocker（network_mode: host）：必须在宿主机上设置"
	if v := readTrim(h.readFile, "/proc/sys/net/ipv4/ip_forward"); v == "1" {
		add(model.CheckIPForward, "IP 转发 (net.ipv4.ip_forward)", model.PreflightOK, "当前值 1", "")
	} else {
		if v == "" {
			v = "无法读取"
		}
		add(model.CheckIPForward, "IP 转发 (net.ipv4.ip_forward)", model.PreflightFail, "当前值 "+v, fwdFix)
	}
	const v6Title = "IPv6 转发 (net.ipv6.conf.all.forwarding)"
	switch v := readTrim(h.readFile, "/proc/sys/net/ipv6/conf/all/forwarding"); v {
	case "":
		add(model.CheckIPv6Forward, v6Title, model.PreflightOK, "主机未启用 IPv6", "")
	case "1":
		ra := ""
		if lan.iface != "" && lanIfaceRe.MatchString(lan.iface) {
			ra = readTrim(h.readFile, "/proc/sys/net/ipv6/conf/"+lan.iface+"/accept_ra")
		}
		if lan.global6 && ra != "2" {
			add(model.CheckIPv6Forward, v6Title, model.PreflightWarn,
				"已开启；开启 IPv6 转发后内核不再接受路由器通告（RA），本机靠 SLAAC 获得的 IPv6 地址/路由过期后会断开 IPv6",
				"旁路由不需要 IPv6 转发：sudo sysctl -w net.ipv6.conf.all.forwarding=0（并从 /etc/sysctl.d 里删掉对应行）\n确实需要时改为：sudo sysctl -w net.ipv6.conf."+lan.iface+".accept_ra=2")
		} else {
			add(model.CheckIPv6Forward, v6Title, model.PreflightOK, "当前值 1", "")
		}
	default:
		add(model.CheckIPv6Forward, v6Title, model.PreflightOK, "未开启（旁路由只接管 IPv4，不需要）", "")
	}

	var missing []string
	mods, _ := h.readFile("/proc/modules")
	hasMod := func(name string, extra ...string) bool {
		if _, err := h.stat("/sys/module/" + name); err == nil {
			return true
		}
		for _, p := range extra {
			if _, err := h.stat(p); err == nil {
				return true
			}
		}
		return bytes.Contains(mods, []byte(name+" "))
	}
	if !hasMod("nf_tables") {
		missing = append(missing, "nf_tables")
	}
	if !hasMod("nfnetlink_queue", "/proc/net/netfilter/nfnetlink_queue") {
		missing = append(missing, "nfnetlink_queue")
	}
	if len(missing) == 0 {
		add(model.CheckNftables, "nftables 内核支持", model.PreflightOK, "nf_tables、nfnetlink_queue 可用", "")
	} else {
		add(model.CheckNftables, "nftables 内核支持", model.PreflightWarn, "未检测到 "+strings.Join(missing, "、")+"（也可能是编译进内核、无法探测）",
			"执行：sudo modprobe nf_tables nfnetlink_queue\nsing-box 直接通过 netlink 配置 nftables，旁路由本身不需要 nft 命令；断网保护需要 nft 命令（见「断网保护」一项）")
	}
	// 断网保护 installs its table through the nft command (internal/guard).
	const ksTitle = "断网保护 (nft 命令)"
	switch _, nftErr := h.lookPath("nft"); {
	case !g.KillSwitchOn():
		add(model.CheckKillSwitch, ksTitle, model.PreflightOK, "断网保护已关闭", "")
	case nftErr != nil:
		add(model.CheckKillSwitch, ksTitle, model.PreflightWarn, "没有找到 nft 命令：sing-box 停止时局域网设备会直连上网，断网保护无法生效",
			"断网保护需要 nft 命令：sudo apt install nftables（Alpine：apk add nftables；Fedora/CentOS：sudo dnf install nftables）\n装好后在旁路由页点断网保护旁的「重试」；不需要时可以关闭断网保护")
	default:
		add(model.CheckKillSwitch, ksTitle, model.PreflightOK, "nft 可用", "")
	}

	fw := h.firewall(ctx)
	fwFix := "放行 sy-tun0 的转发：\nsudo iptables -I FORWARD -i sy-tun0 -j ACCEPT; sudo iptables -I FORWARD -o sy-tun0 -j ACCEPT\n装了 Docker 的主机还要加到 DOCKER-USER 链（-I DOCKER-USER …）；ufw：sudo ufw route allow in on sy-tun0 && sudo ufw route allow out on sy-tun0\nnftables（如 /etc/nftables.conf）：在 hook forward 的链里加 iifname \"sy-tun0\" accept 和 oifname \"sy-tun0\" accept\ninstall.sh --gateway 会自动配置"
	add(model.CheckForwardPolicy, "防火墙转发策略 (FORWARD)", fw.forward.status, fw.forward.detail, fwFix)
	inFix := "放行被重定向到本机的连接（端口随机，不能按端口放行）：\nsudo iptables -I INPUT -m conntrack --ctstate DNAT -j ACCEPT\nnftables（如 /etc/nftables.conf）：在 hook input 的链里加 ct status dnat accept\nufw 想长期保存：把 -A ufw-before-input -m conntrack --ctstate DNAT -j ACCEPT 加到 /etc/ufw/before.rules\ninstall.sh --gateway 会自动配置（每次服务启动时重新添加）"
	add(model.CheckInputPolicy, "防火墙入站策略 (INPUT)", fw.input.status, fw.input.detail, inFix)

	if !sbOK {
		add(model.CheckSingbox, "sing-box 版本 ≥ 1.14", model.PreflightFail, "未找到 sing-box",
			"安装 sing-box 1.14.6（install.sh 会自动下载）")
	} else if ok, ver := singboxAtLeast(sbVersion, 1, 14); !ok {
		add(model.CheckSingbox, "sing-box 版本 ≥ 1.14", model.PreflightFail, "当前 "+ver,
			"升级到 sing-box 1.14.6（重新运行 install.sh）")
	} else {
		add(model.CheckSingbox, "sing-box 版本 ≥ 1.14", model.PreflightOK, ver, "")
	}

	switch {
	case len(lan.cidrs) > 0:
		d := strings.Join(lan.cidrs, ", ")
		if lan.iface != "" {
			d = lan.iface + "：" + d
		}
		add(model.CheckLAN, "局域网网段", model.PreflightOK, d, "")
	case lan.iface != "" && !lan.found:
		add(model.CheckLAN, "局域网网段", model.PreflightFail, "网卡 "+lan.iface+" 不存在",
			"在「旁路由 → 网络」里改成正确的网卡名，或留空自动检测；也可以手动填写局域网网段（如 192.168.1.0/24）")
	default:
		add(model.CheckLAN, "局域网网段", model.PreflightFail, "没有检测到局域网 IPv4 网段",
			"在「旁路由 → 网络」里手动填写局域网网段（如 192.168.1.0/24）")
	}

	if lan.global6 {
		add(model.CheckIPv6Leak, "IPv6 绕过风险", model.PreflightWarn, "局域网网卡有公网 IPv6 地址，主路由可能在下发 IPv6",
			"主路由开着 IPv6 时，客户端的 IPv6 流量（包括 DNS）会直接走主路由、绕过旁路由。需要完全分流时，请在客户端或主路由上关闭 IPv6；不在意的话可以忽略")
	} else {
		add(model.CheckIPv6Leak, "IPv6 绕过风险", model.PreflightOK, "未发现公网 IPv6", "")
	}
	return pf
}

type fwVerdict struct {
	status model.PreflightStatus
	detail string
}

type firewallReport struct{ forward, input fwVerdict }

// fwChain is one netfilter base chain as seen by iptables -S or nft.
type fwChain struct {
	where string // "iptables FORWARD", "nft inet filter forward"
	hook  string // "forward" | "input"
	drop  bool   // default verdict drop/reject (policy, or a final catch-all drop/reject rule)
	allow bool   // has the accept rule gateway mode needs
}

// firewall inspects the FORWARD and INPUT paths gateway mode needs
// (read-only): forwarded traffic of sy-tun0, and connections that
// auto_redirect DNATs to sing-box's local port (those go through INPUT,
// not FORWARD). Both iptables (legacy or nft-backed) and native nftables
// base chains are checked and combined: a packet is dropped if any base
// chain on its hook drops it.
func (h *hostEnv) firewall(ctx context.Context) firewallReport {
	var chains []fwChain
	ipt, nftOK := false, false
	if p, err := h.lookPath("iptables"); err == nil {
		if out, err := h.run(ctx, p, "-S"); err == nil {
			ipt = true
			chains = append(chains, parseIptablesS(string(out))...)
		}
	}
	if p, err := h.lookPath("nft"); err == nil {
		if out, err := h.run(ctx, p, "list", "ruleset"); err == nil {
			nftOK = true
			chains = append(chains, parseNftRuleset(string(out), ipt)...)
		}
	}
	if !ipt && !nftOK {
		u := fwVerdict{model.PreflightWarn, "无法检测（没有可用的 iptables / nft 命令，或没有权限）；如果主机装了 Docker、ufw 或 firewalld，默认会丢弃"}
		return firewallReport{forward: u, input: u}
	}
	verdict := func(hook string) fwVerdict {
		var bad, guarded []string
		for _, c := range chains {
			if c.hook != hook || !c.drop {
				continue
			}
			if c.allow {
				guarded = append(guarded, c.where)
			} else {
				bad = append(bad, c.where)
			}
		}
		switch {
		case len(bad) > 0 && hook == "forward":
			return fwVerdict{model.PreflightWarn, strings.Join(bad, "、") + " 默认丢弃，且没有放行 " + model.GatewayTunInterface + " 的规则：客户端会完全断网"}
		case len(bad) > 0:
			return fwVerdict{model.PreflightWarn, strings.Join(bad, "、") + " 默认丢弃，且没有放行被重定向（DNAT）的连接：客户端的 TCP 连接会全部超时（DNS 仍正常）。如果已经放行了整个局域网网段，可以忽略"}
		case len(guarded) > 0 && hook == "forward":
			return fwVerdict{model.PreflightOK, strings.Join(guarded, "、") + " 默认丢弃，已放行 " + model.GatewayTunInterface}
		case len(guarded) > 0:
			return fwVerdict{model.PreflightOK, strings.Join(guarded, "、") + " 默认丢弃，已放行被重定向（DNAT）的连接"}
		case hook == "forward":
			return fwVerdict{model.PreflightOK, "FORWARD 默认放行"}
		default:
			return fwVerdict{model.PreflightOK, "INPUT 默认放行"}
		}
	}
	return firewallReport{forward: verdict("forward"), input: verdict("input")}
}

// parseIptablesS reads `iptables -S` (all chains). Rules in user chains
// (DOCKER-USER, ufw-*) count for the built-in chain of the same hook: a
// rule there is only reached from FORWARD / INPUT anyway.
func parseIptablesS(out string) []fwChain {
	fwd := fwChain{where: "iptables FORWARD", hook: "forward"}
	inp := fwChain{where: "iptables INPUT", hook: "input"}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		switch ln {
		case "-P FORWARD DROP", "-P FORWARD REJECT":
			fwd.drop = true
		case "-P INPUT DROP", "-P INPUT REJECT":
			inp.drop = true
		}
		f := strings.Fields(ln)
		if len(f) < 2 || f[0] != "-A" || !strings.Contains(ln, "-j ACCEPT") {
			continue
		}
		chain := strings.ToLower(f[1])
		if strings.Contains(chain, "output") {
			continue
		}
		if strings.Contains(ln, model.GatewayTunInterface) && !strings.Contains(chain, "input") {
			fwd.allow = true
		}
		if strings.Contains(ln, "--ctstate DNAT") && !strings.Contains(chain, "forward") && !strings.HasPrefix(chain, "docker") {
			inp.allow = true
		}
	}
	return []fwChain{fwd, inp}
}

// parseNftRuleset reads `nft list ruleset` into its forward / input base
// chains. With iptables available, the xtables-managed built-in chains
// (ip filter FORWARD / INPUT) are already covered by parseIptablesS. IPv6
// families, sing-box's own table and non-filter chains are ignored.
func parseNftRuleset(out string, skipXtables bool) []fwChain {
	var chains []fwChain
	var family, table string
	var cur *fwChain
	var last string // last rule line of the current chain
	depth := 0
	finish := func() {
		if cur == nil {
			return
		}
		r := strings.Fields(last)
		// A final catch-all verdict (firewalld ends filter_INPUT /
		// filter_FORWARD with "reject with icmpx admin-prohibited").
		for len(r) > 0 && (r[0] == "counter" || r[0] == "packets" || r[0] == "bytes" || isDigits(r[0]) || r[0] == "log") {
			r = r[1:]
		}
		if len(r) > 0 && (r[0] == "drop" || r[0] == "reject") {
			cur.drop = true
		}
		chains = append(chains, *cur)
		cur = nil
	}
	for _, raw := range strings.Split(out, "\n") {
		ln := strings.TrimSpace(raw)
		f := strings.Fields(ln)
		switch {
		case depth == 0 && len(f) >= 3 && f[0] == "table":
			family, table = f[1], f[2]
		case depth == 1 && len(f) >= 2 && f[0] == "chain":
			name := f[1]
			cur = &fwChain{where: "nft " + family + " " + table + " " + name}
			if family == "ip6" || table == "sing-box" ||
				(skipXtables && (family == "ip" || family == "ip6") && strings.ToUpper(name) == name) {
				cur = &fwChain{} // tracked for brace depth only; hook stays ""
			}
			last = ""
		case depth == 2 && cur != nil && ln != "" && ln != "}":
			if strings.HasPrefix(ln, "type ") && strings.Contains(ln, " hook ") {
				if cur.where != "" && strings.HasPrefix(ln, "type filter ") {
					for i := range f {
						if f[i] == "hook" && i+1 < len(f) {
							cur.hook = f[i+1]
						}
					}
				}
				if strings.Contains(ln, "policy drop") {
					cur.drop = true
				}
				break
			}
			if strings.HasPrefix(ln, "#") {
				break
			}
			last = ln
			if strings.Contains(ln, "accept") {
				if strings.Contains(ln, "\""+model.GatewayTunInterface+"\"") && cur.hook == "forward" {
					cur.allow = true
				}
				if strings.Contains(ln, "ct status dnat") && cur.hook == "input" {
					cur.allow = true
				}
			}
		}
		depth += strings.Count(ln, "{") - strings.Count(ln, "}")
		if depth < 2 && cur != nil {
			finish()
		}
		if depth < 0 {
			depth = 0
		}
	}
	finish()
	out2 := chains[:0]
	for _, c := range chains {
		if c.hook == "forward" || c.hook == "input" {
			out2 = append(out2, c)
		}
	}
	return out2
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func readTrim(read func(string) ([]byte, error), path string) string {
	b, err := read(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// procCaps reads CapEff and CapAmb from /proc/self/status (ok=false if it
// cannot be read or has no CapEff line).
func procCaps(read func(string) ([]byte, error)) (eff, amb uint64, ok bool) {
	b, err := read("/proc/self/status")
	if err != nil {
		return 0, 0, false
	}
	for _, ln := range strings.Split(string(b), "\n") {
		k, v, found := strings.Cut(ln, ":")
		if !found {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
		if err != nil {
			continue
		}
		switch k {
		case "CapEff":
			eff, ok = n, true
		case "CapAmb":
			amb = n
		}
	}
	return eff, amb, ok
}

// singboxAtLeast parses "sing-box version 1.14.6" and compares major.minor.
func singboxAtLeast(version string, major, minor int) (bool, string) {
	f := strings.Fields(version)
	ver := ""
	for _, x := range f {
		if len(x) > 0 && x[0] >= '0' && x[0] <= '9' && strings.Contains(x, ".") {
			ver = x
			break
		}
	}
	if ver == "" {
		return false, strings.TrimSpace(version)
	}
	parts := strings.SplitN(strings.SplitN(ver, "-", 2)[0], ".", 3)
	ma, _ := strconv.Atoi(parts[0])
	mi := 0
	if len(parts) > 1 {
		mi, _ = strconv.Atoi(parts[1])
	}
	return ma > major || (ma == major && mi >= minor), ver
}

// ---------------------------------------------------------------------------
// Neighbour table / DHCP leases (discovery + MAC attribution)
// ---------------------------------------------------------------------------

// neighbours is a lazily loaded IP → MAC map of the host neighbour table.
type neighbours struct {
	h      *hostEnv
	loaded bool
	v6     bool
	m      map[netip.Addr]string
}

func (h *hostEnv) newNeighbours() *neighbours { return &neighbours{h: h, m: map[netip.Addr]string{}} }

func (n *neighbours) lookup(ip netip.Addr) string {
	if n == nil || n.h == nil || n.h.goos != "linux" {
		return ""
	}
	if !n.loaded {
		n.loaded = true
		if b, err := n.h.readFile("/proc/net/arp"); err == nil {
			parseProcARP(b, n.m)
		} else {
			n.loadIP(false)
		}
	}
	if mac, ok := n.m[ip]; ok {
		return mac
	}
	if ip.Is6() && !n.v6 {
		n.v6 = true
		n.loadIP(true)
		return n.m[ip]
	}
	return ""
}

func (n *neighbours) loadIP(v6 bool) {
	p, err := n.h.lookPath("ip")
	if err != nil {
		return
	}
	args := []string{"-j", "neigh", "show"}
	if v6 {
		args = append([]string{"-6"}, args...)
	}
	out, err := n.h.run(context.Background(), p, args...)
	if err != nil {
		return
	}
	parseIPNeighJSON(out, n.m)
}

// parseProcARP parses /proc/net/arp:
// "IP address  HW type  Flags  HW address  Mask  Device".
func parseProcARP(b []byte, into map[netip.Addr]string) {
	for i, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if i == 0 || len(f) < 4 || f[2] == "0x0" {
			continue
		}
		a, err := netip.ParseAddr(f[0])
		if err != nil {
			continue
		}
		if mac, err := model.NormalizeMAC(f[3]); err == nil {
			into[a.Unmap()] = mac
		}
	}
}

func parseIPNeighJSON(b []byte, into map[netip.Addr]string) {
	var list []struct {
		Dst    string `json:"dst"`
		LLAddr string `json:"lladdr"`
	}
	if json.Unmarshal(b, &list) != nil {
		return
	}
	for _, e := range list {
		a, err := netip.ParseAddr(e.Dst)
		if err != nil {
			continue
		}
		if mac, err := model.NormalizeMAC(e.LLAddr); err == nil {
			into[a.Unmap()] = mac
		}
	}
}

var leaseFiles = []string{"/var/lib/misc/dnsmasq.leases", "/tmp/dhcp.leases"}

// leaseHostnames reads local DHCP lease files (dnsmasq / OpenWrt format
// "expiry mac ip hostname clientid") into IP → hostname. Usually empty on a
// side router (the main router runs DHCP).
func (h *hostEnv) leaseHostnames() map[netip.Addr]string {
	out := map[netip.Addr]string{}
	if h.goos != "linux" {
		return out
	}
	for _, f := range leaseFiles {
		b, err := h.readFile(f)
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(string(b), "\n") {
			x := strings.Fields(ln)
			if len(x) < 4 || x[3] == "*" {
				continue
			}
			if a, err := netip.ParseAddr(x[2]); err == nil {
				out[a.Unmap()] = truncRunes(x[3], 64)
			}
		}
	}
	return out
}

// tunStartHint maps a sing-box start error to a short Chinese hint.
func tunStartHint(out string) string {
	low := strings.ToLower(out)
	switch {
	case strings.Contains(low, "open /dev/net/tun: no such file"):
		return "缺少 /dev/net/tun（容器需 --device /dev/net/tun）"
	case strings.Contains(low, "tunsetiff: operation not permitted"), strings.Contains(low, "operation not permitted"):
		return "缺少 CAP_NET_ADMIN 权限（用 root 运行或 install.sh --gateway）"
	}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		// Prefer the FATAL line sing-box prints.
		if strings.Contains(ln, "FATAL") || strings.Contains(ln, "start inbound") {
			return truncRunes(ln, 300)
		}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return truncRunes(first, 300)
}
