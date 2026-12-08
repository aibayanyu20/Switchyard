// Package guard implements 断网保护 (the gateway kill switch): a small
// nftables table, independent of sing-box and of the service lifecycle,
// that drops IPv4 packets FORWARDED from LAN clients to the internet unless
// they go through the sing-box tun (sy-tun0). While sing-box runs every
// captured packet is routed into the tun (or redirected to the local
// listener, which is INPUT, not FORWARD), so the drop never matches; while
// it is down (restart, upgrade, crash) the kernel would forward LAN traffic
// through the default route — "direct" — and the drop turns that into "no
// network" instead.
//
// Only packets ROUTED by this host are dropped. On hosts whose LAN NIC is a
// Linux bridge (Proxmox, Docker, k8s) with br_netfilter loaded and
// net.bridge.bridge-nf-call-iptables=1, frames merely BRIDGED between other
// machines (VMs / containers that use the main router) also traverse the
// inet forward hook, with iif = oif = the bridge; they are accepted early
// because their Ethernet destination is not one of this host's MACs (a
// packet this host routes was addressed to this host at L2).
//
// The table is installed while gateway mode is enabled with the switch on
// and is removed only when the user turns gateway mode or the switch off;
// never on shutdown, crash or handover — that is exactly when it matters.
package guard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"switchyard/internal/model"
)

// Table is the nftables table (family inet) owned by the guard.
const Table = "switchyard_guard"

// Priority of the forward chain: just before the usual filter chains (0),
// numeric so nft < 0.9.1 (no symbolic priority arithmetic) accepts it.
const Priority = -5

// RuleComment marks the drop rule (visible in `nft list table`).
const RuleComment = "switchyard: LAN direct blocked while proxy is down"

// PrivateDestinations are never dropped: LAN-to-LAN, the host, VPN/CGNAT,
// link-local, multicast and broadcast keep working while sing-box is down.
var PrivateDestinations = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4", "255.255.255.255/32",
}

// Action is what the lifecycle decides for one apply.
type Action int

const (
	ActionRemove  Action = iota // gateway off or switch off: the table must not exist
	ActionInstall               // gateway enabled (active or not) and switch on
)

// Decide returns the action for the stored gateway settings. It does not
// depend on whether the tun is active: requested-but-not-active (preflight
// failed, tun failed to start) is the case that needs protection most.
func Decide(g model.GatewaySettings) Action {
	if g.Enabled && g.KillSwitchOn() {
		return ActionInstall
	}
	return ActionRemove
}

// Collapse parses IPv4 prefixes (IPv6 and invalid entries are skipped),
// masks them and drops every prefix contained in another one, so the nft
// set has no overlapping intervals (nft rejects those). Sorted by address.
func Collapse(cidrs []string) []netip.Prefix {
	var ps []netip.Prefix
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(strings.TrimSpace(c))
		if err != nil {
			continue
		}
		if p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr().Unmap(), max(p.Bits()-96, 0))
		}
		if !p.Addr().Is4() {
			continue
		}
		ps = append(ps, p.Masked())
	}
	slices.SortFunc(ps, func(a, b netip.Prefix) int {
		if c := a.Bits() - b.Bits(); c != 0 {
			return c // widest first
		}
		return a.Addr().Compare(b.Addr())
	})
	var out []netip.Prefix
	for _, p := range ps {
		if !slices.ContainsFunc(out, func(o netip.Prefix) bool { return o.Bits() <= p.Bits() && o.Contains(p.Addr()) }) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	return out
}

func join(ps []netip.Prefix) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.String()
	}
	return strings.Join(s, ", ")
}

// HostMACs returns the unicast EUI-48 addresses of every interface of this
// host (up or down, bridge ports, VLANs and veths included), lowercase,
// sorted and deduplicated.
func HostMACs() ([]string, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	hws := make([]net.HardwareAddr, 0, len(ifs))
	for _, ifc := range ifs {
		hws = append(hws, ifc.HardwareAddr)
	}
	return NormMACs(hws), nil
}

// NormMACs keeps the unicast, non-zero EUI-48 addresses of hws, lowercase,
// sorted and deduplicated.
func NormMACs(hws []net.HardwareAddr) []string {
	var out []string
	for _, hw := range hws {
		if len(hw) != 6 || hw[0]&1 != 0 || slices.Equal(hw, net.HardwareAddr{0, 0, 0, 0, 0, 0}) {
			continue
		}
		out = append(out, strings.ToLower(hw.String()))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ErrNoLAN means there is no IPv4 client network to protect.
var ErrNoLAN = errors.New("没有检测到局域网 IPv4 网段，断网保护没有生效；请在「旁路由 → 网络」里填写局域网网段")

// Ruleset returns the `nft -f -` script that atomically (one transaction)
// replaces the guard table, and the source prefixes it covers. "add table"
// + "delete table" make it work whether or not the table exists; the whole
// script is one transaction, so re-applying never leaves a gap.
//
// lanCIDRs are the client sources (LAN CIDRs plus the registered devices'
// IPv4 source prefixes). hostMACs are this host's interface MACs: when
// given, Ethernet frames NOT addressed to one of them (bridged by this
// host, not routed) are accepted before the drop. Packets from interfaces
// without an Ethernet header (WireGuard, PPP) never match that accept.
func Ruleset(lanCIDRs, hostMACs []string) (script string, lan []string, err error) {
	ps := Collapse(lanCIDRs)
	if len(ps) == 0 {
		return "", nil, ErrNoLAN
	}
	for _, p := range ps {
		lan = append(lan, p.String())
	}
	tun := model.GatewayTunInterface
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %s\n", Table)
	fmt.Fprintf(&b, "delete table inet %s\n", Table)
	fmt.Fprintf(&b, "table inet %s {\n", Table)
	b.WriteString("\tchain forward {\n")
	fmt.Fprintf(&b, "\t\ttype filter hook forward priority %d; policy accept;\n", Priority)
	fmt.Fprintf(&b, "\t\tiifname %q accept\n", tun)
	fmt.Fprintf(&b, "\t\toifname %q accept\n", tun)
	if len(hostMACs) > 0 {
		fmt.Fprintf(&b, "\t\tether daddr != { %s } accept\n", strings.Join(hostMACs, ", "))
	}
	fmt.Fprintf(&b, "\t\tip saddr { %s } ip daddr != { %s } counter drop comment %q\n",
		join(ps), join(Collapse(PrivateDestinations)), RuleComment)
	b.WriteString("\t}\n}\n")
	return b.String(), lan, nil
}

// RemoveScript deletes the table; "add" first so a missing table is no
// error.
func RemoveScript() string {
	return fmt.Sprintf("add table inet %s\ndelete table inet %s\n", Table, Table)
}

// Runner runs name with args, feeding stdin, and returns combined output.
type Runner func(ctx context.Context, stdin string, name string, args ...string) ([]byte, error)

// Guard installs / removes the table through nft.
type Guard struct {
	LookPath func(string) (string, error)
	Run      Runner
	Timeout  time.Duration
	// MACs lists this host's interface MACs (HostMACs), read on every
	// install so an apply picks up new interfaces; nil = no exemption for
	// bridged frames.
	MACs func() ([]string, error)

	mu        sync.Mutex
	installed string // script of the last successful Install ("" after Remove)
}

// New returns a Guard using the real nft (the service has CAP_NET_ADMIN,
// like runtime's cleanup of sing-box's own table).
func New() *Guard {
	return &Guard{LookPath: exec.LookPath, Run: execRun, Timeout: 5 * time.Second, MACs: HostMACs}
}

func execRun(ctx context.Context, stdin string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.CombinedOutput()
}

// ErrNoNft means the nft command is missing.
var ErrNoNft = errors.New("没有找到 nft 命令，断网保护没有生效；请安装 nftables（Debian/Ubuntu：sudo apt install nftables）后点断网保护旁的「重试」")

func (g *Guard) nft(ctx context.Context, script string) error {
	path, err := g.LookPath("nft")
	if err != nil {
		return ErrNoNft
	}
	if g.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, g.Timeout)
		defer cancel()
	}
	out, err := g.Run(ctx, script, path, "-f", "-")
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if r := []rune(msg); len(r) > 300 {
			msg = string(r[:300]) + "…"
		}
		hint := ""
		if strings.Contains(msg, "Operation not permitted") || strings.Contains(msg, "Permission denied") {
			hint = "（没有权限：服务需要 CAP_NET_ADMIN）"
		}
		return fmt.Errorf("nft 执行失败%s：%s", hint, msg)
	}
	return nil
}

// ruleset is Ruleset with this host's current MACs.
func (g *Guard) ruleset(lanCIDRs []string) (script string, lan []string, err error) {
	var macs []string
	if g.MACs != nil {
		if macs, err = g.MACs(); err != nil {
			return "", nil, fmt.Errorf("读取本机网卡 MAC 失败，断网保护没有生效：%w", err)
		}
	}
	return Ruleset(lanCIDRs, macs)
}

// Install atomically installs or replaces the table for the client source
// prefixes lanCIDRs and returns the prefixes covered.
func (g *Guard) Install(ctx context.Context, lanCIDRs []string) ([]string, error) {
	script, lan, err := g.ruleset(lanCIDRs)
	if err != nil {
		return nil, err
	}
	if err := g.nft(ctx, script); err != nil {
		return nil, err
	}
	g.setInstalled(script)
	return lan, nil
}

// Current reports whether the table this process installed last is what
// Install would install now: same client prefixes, same host MACs (frames to
// a network card that appeared later would count as merely bridged).
func (g *Guard) Current(lanCIDRs []string) bool {
	script, _, err := g.ruleset(lanCIDRs)
	g.mu.Lock()
	defer g.mu.Unlock()
	return err == nil && script == g.installed
}

func (g *Guard) setInstalled(script string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.installed = script
}

// Remove deletes the table (a missing table is not an error). Without nft
// this process cannot have installed it: nothing to do.
func (g *Guard) Remove(ctx context.Context) error {
	if _, err := g.LookPath("nft"); err != nil {
		return nil
	}
	if err := g.nft(ctx, RemoveScript()); err != nil {
		return err
	}
	g.setInstalled("")
	return nil
}
