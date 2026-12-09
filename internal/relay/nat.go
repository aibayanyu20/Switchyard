package relay

import (
	"fmt"
	"slices"
	"strings"

	"switchyard/internal/model"
)

// NAT machines (v0.21): the provider forwards a few public ports to the
// machine, so ports cannot be random. Relay.NATPorts lists them; every
// stored port (InboundSpec.Port, ListenPort) is the LOCAL one and clients
// use Relay.PublicPort of it.

// MaxNATPorts bounds Relay.NATPorts.
const MaxNATPorts = 1000

// ValidateNATPorts checks the port list itself.
func ValidateNATPorts(list []model.NATPort) []string {
	if len(list) > MaxNATPorts {
		return []string{fmt.Sprintf("可用端口最多 %d 个", MaxNATPorts)}
	}
	var p []string
	pub, loc := map[int]bool{}, map[int]bool{}
	for _, m := range list {
		if m.Public < 1 || m.Public > 65535 || m.Local < 1 || m.Local > 65535 {
			p = append(p, fmt.Sprintf("可用端口 %d:%d 无效（1-65535）", m.Public, m.Local))
			continue
		}
		if pub[m.Public] {
			p = append(p, fmt.Sprintf("外网端口 %d 重复了", m.Public))
		}
		if loc[m.Local] {
			p = append(p, fmt.Sprintf("内网端口 %d 重复了", m.Local))
		}
		pub[m.Public], loc[m.Local] = true, true
	}
	return p
}

// natUsable: m can carry a service (it is not the SSH forward).
func natUsable(r model.Relay, m model.NATPort) bool { return m.Public != r.SSHPort && m.Local != 22 }

// NATHas reports whether local is a forwarded, usable port of r.
func NATHas(r model.Relay, local int) bool {
	for _, m := range r.NATPorts {
		if m.Local == local {
			return natUsable(r, m)
		}
	}
	return false
}

// minRelayPort is the lowest port of the relay inbound (its unit has no
// CAP_NET_BIND_SERVICE).
const minRelayPort = 1024

// PickListenPort returns a new port for the relay inbound of r: random (from
// the 放行的端口区间 when there is one), or on a NAT machine a forwarded port
// nothing else uses (the current one is skipped too; 0 = none left).
func PickListenPort(r model.Relay) int {
	if !r.IsNAT() {
		if !HasPortRange(r) {
			return RandomPort()
		}
		used := usedPorts(r)
		used[r.ListenPort] = true
		if p := PickPort(r, func(p int) bool { return !used[p] }); p > 0 {
			return p
		}
		// only ports kept for removed 转发端口 are left: take one of them
		r.SubFwdKept = nil
		used = usedPorts(r)
		used[r.ListenPort] = true
		return PickPort(r, func(p int) bool { return !used[p] })
	}
	used := map[int]bool{r.ListenPort: true, r.SubPort: true}
	for _, sp := range r.Inbounds {
		used[sp.Port] = true
	}
	for _, f := range r.SubFwd {
		used[f.Port] = true
	}
	for _, m := range r.NATPorts {
		if natUsable(r, m) && m.Local >= minRelayPort && !used[m.Local] {
			return m.Local
		}
	}
	return 0
}

// nextNATPort is the forwarded port after r.ListenPort usable for the relay
// inbound (0 = none left). The 订阅中转 and the 转发端口 keep theirs unless
// no other is left: before their first deploy nothing listens there yet, so
// the busy check cannot tell.
func nextNATPort(r model.Relay) int {
	for pass := range 2 {
		seen := !NATHas(r, r.ListenPort)
		for _, m := range r.NATPorts {
			if seen && m.Local != r.ListenPort && natUsable(r, m) && m.Local >= minRelayPort && (pass > 0 || !subUses(r, m.Local)) {
				return m.Local
			}
			seen = seen || m.Local == r.ListenPort
		}
	}
	return 0
}

// RelayPortFree reports whether ListenPort is forwarded and no protocol uses
// it.
func RelayPortFree(r model.Relay) bool {
	for _, sp := range r.Inbounds {
		if sp.Port == r.ListenPort {
			return false
		}
	}
	return NATHas(r, r.ListenPort)
}

func otherPortHint(r model.Relay) string {
	if r.IsNAT() {
		return "点「换一个端口」，用另一个可用端口重新部署"
	}
	return "点「换一个随机端口」重新部署"
}

// DropUnmappedPorts clears the ports of r (a copy of its inbounds) that its
// NAT list does not forward, so AssignPorts chooses new ones.
func DropUnmappedPorts(r *model.Relay) {
	if !r.IsNAT() {
		return
	}
	r.Inbounds = append([]model.InboundSpec{}, r.Inbounds...)
	if r.ListenPort != 0 && !NATHas(*r, r.ListenPort) {
		r.ListenPort = 0
	}
	for i := range r.Inbounds {
		if sp := &r.Inbounds[i]; sp.Port != 0 && !NATHas(*r, sp.Port) {
			sp.Port, sp.PortAuto = 0, true
		}
	}
}

// assignNATPorts gives every port-less inbound (and the relay inbound) of a
// NAT machine a forwarded port: an unused one, else one whose other
// transport is taken (TCP and UDP protocols can share a port). Ports stay 0
// when none is left (ValidateServer reports it).
func assignNATPorts(r *model.Relay) {
	tcp, udp := map[int]bool{}, map[int]bool{}
	claim := func(p int, l4 PortL4) {
		tcp[p], udp[p] = tcp[p] || l4.TCP, udp[p] || l4.UDP
	}
	for _, sp := range r.Inbounds {
		if sp.Port > 0 {
			claim(sp.Port, L4Of(sp))
		}
		if sp.InnerPort > 0 {
			claim(sp.InnerPort, PortL4{TCP: true})
		}
	}
	if r.RoleRelay {
		if r.ListenPort == 0 {
			r.ListenPort = PickListenPort(*r)
		}
		if r.ListenPort > 0 {
			claim(r.ListenPort, PortL4{TCP: true, UDP: true})
		}
	}
	pick := func(l4 PortL4) int {
		// a free port, else one another protocol uses with the other of TCP and
		// UDP, else one of the 订阅中转 or a 转发端口: subscriptions have it
		for pass := range 3 {
			for _, m := range r.NATPorts {
				t, u := tcp[m.Local], udp[m.Local]
				if !natUsable(*r, m) || (pass == 0 && (t || u)) || (l4.TCP && t) || (l4.UDP && u) || (pass < 2 && r.RoleRelay && subUses(*r, m.Local)) {
					continue
				}
				return m.Local
			}
		}
		return 0
	}
	set := func(sp *model.InboundSpec, port int, auto bool) {
		if port > 0 {
			sp.Port, sp.PortAuto = port, auto
			claim(port, L4Of(*sp))
		}
	}
	// ACME first: only the forward 443 → 443 works for it.
	for i := range r.Inbounds {
		if sp := &r.Inbounds[i]; sp.Port == 0 && sp.TLSMode == "acme" && NATHas(*r, 443) && r.PublicPort(443) == 443 && !tcp[443] {
			set(sp, 443, false)
		}
	}
	for i := range r.Inbounds {
		if sp := &r.Inbounds[i]; sp.Port == 0 && sp.TLSMode != "acme" {
			set(sp, pick(L4Of(*sp)), true)
		}
	}
}

// validateNAT checks the ports of a NAT machine against its list.
func validateNAT(r model.Relay) []string {
	p := ValidateNATPorts(r.NATPorts)
	check := func(who string, port int) {
		switch {
		case port == 0:
			p = append(p, fmt.Sprintf("%s：可用端口不够用了，请多填几个端口，或者少选几个协议", who))
		case !NATHas(r, port):
			if pub := r.PublicPort(port); pub == r.SSHPort || port == 22 {
				p = append(p, fmt.Sprintf("%s：端口 %d 是 SSH 端口，请换一个", who, port))
			} else {
				p = append(p, fmt.Sprintf("%s：内网端口 %d 不在这台 NAT 机器的可用端口里", who, port))
			}
		}
	}
	if r.RoleRelay {
		if r.ListenPort == 0 && PickListenPort(model.Relay{NATPorts: r.NATPorts, SSHPort: r.SSHPort}) == 0 {
			p = append(p, "中转需要一个 1024 以上的内网端口，可用端口里没有")
		} else {
			check("中转", r.ListenPort)
		}
	}
	for _, sp := range r.Inbounds {
		if sp.TLSMode == "acme" && sp.Security == "tls" && (sp.Port != 443 || r.PublicPort(443) != 443) {
			if NATHas(r, 443) && r.PublicPort(443) == 443 {
				p = append(p, fmt.Sprintf("%s：自动申请证书只能用 443 端口，请把端口改成 443", InboundLabel(sp)))
				continue
			}
			p = append(p, fmt.Sprintf("%s：自动申请证书需要外网 443 端口转发到内网 443，这台 NAT 机器没有。请换成不需要证书的协议（推荐 VLESS Reality）", InboundLabel(sp)))
			continue
		}
		check(InboundLabel(sp), sp.Port)
	}
	return p
}

// natPortsText lists the forwards r needs, e.g. "外网 30001 → 内网 443（TCP）".
func natPortsText(r model.Relay) string {
	var parts []string
	for _, x := range ServerPorts(r) {
		l4 := "TCP"
		switch {
		case x.TCP && x.UDP:
			l4 = "TCP+UDP"
		case x.UDP:
			l4 = "UDP"
		}
		parts = append(parts, fmt.Sprintf("外网 %d → 内网 %d（%s）", r.PublicPort(x.Port), x.Port, l4))
	}
	return strings.Join(parts, "、")
}

// OpenPortsHint tells the user what to open when r cannot be reached.
func OpenPortsHint(r model.Relay) string {
	if r.SSHViaID != nil && r.ViaRelayID == nil && r.IsExit() {
		return "这台服务器是经由另一台连接的，本机多半直接连不上它：请在它的详情页「经过哪台中转」里选一台中转机"
	}
	if r.SSHViaID != nil && !r.IsExit() {
		r.SSHViaID = nil
		return "经由别的服务器只用于登录和安装，上网时仍然从家里直接连这台中转机：家里连不上它，它就不能当中转机。如果家里本来能连上它，" + OpenPortsHint(r)
	}
	if r.IsNAT() {
		return "请到服务商后台的「端口映射 / NAT 转发」里确认这些映射都已添加：" + natPortsText(r)
	}
	var ports []int
	for _, x := range ServerPorts(r) {
		ports = append(ports, x.Port)
	}
	return "请到云厂商控制台的「安全组/防火墙」放行：" + SecurityGroupText(r) + rangeBlockedNote(r, ports)
}

// UDPBlockedHint explains the failed inbounds of r (key → delay test
// error) that use UDP only (Hysteria2, TUIC…) while another protocol
// works: TCP getting through says nothing about UDP, and a security group
// that opens only TCP drops UDP without a reply, so the delay test just
// times out. Other errors (TLS, certificate…) are not about the firewall.
// "" when none of them is a UDP-only timeout.
func UDPBlockedHint(r model.Relay, failed map[string]string) string {
	var names, ports []string
	in443, inRange := false, true
	for _, sp := range SortedInbounds(r) {
		l4 := L4Of(sp)
		e, bad := failed[sp.Key]
		if !bad || !timeoutLike(e) || !l4.UDP || l4.TCP || sp.Port <= 0 {
			continue
		}
		pub := r.PublicPort(sp.Port)
		names = append(names, InboundLabel(sp))
		if r.IsNAT() {
			ports = append(ports, fmt.Sprintf("外网 %d → 内网 %d（UDP）", pub, sp.Port))
		} else {
			ports = append(ports, fmt.Sprintf("UDP %d", sp.Port))
		}
		in443 = in443 || pub == 443
		inRange = inRange && InPortRange(r, sp.Port)
	}
	if len(names) == 0 {
		return ""
	}
	msg := strings.Join(names, "、") + " 只走 UDP，别的协议能连通不代表 UDP 也放行了。"
	list := strings.Join(ports, "、")
	switch {
	case r.IsNAT():
		return msg + "请到服务商后台的「端口映射 / NAT 转发」确认这些映射也转发了 UDP：" + list
	case r.ViaRelayID != nil:
		msg += "请确认这台服务器的安全组/防火墙允许中转机访问 " + list + "，中转机自己的端口也要放行 UDP"
	default:
		msg += "请到云厂商控制台的「安全组/防火墙」放行 " + list + "，来源 0.0.0.0/0"
	}
	if HasPortRange(r) && inRange {
		msg += fmt.Sprintf("。这些端口在你放行的端口区间 %s 里，请确认那条规则也选了 UDP", r.PortRange)
	}
	if in443 {
		msg += "。谷歌云建机器时勾选的「允许 HTTPS 流量」只放行 TCP 443，UDP 443 要在「VPC 网络 → 防火墙」里另加一条规则"
	}
	return msg
}

// timeoutLike: a delay test error that means "no reply" (or none was given).
func timeoutLike(e string) bool {
	e = strings.ToLower(e)
	return e == "" || strings.Contains(e, "timeout") || strings.Contains(e, "timed out") ||
		strings.Contains(e, "deadline") || strings.Contains(e, "超时")
}

// subUses: port p is the 订阅中转 or a 转发端口 of r, or kept for one.
func subUses(r model.Relay, p int) bool {
	if p > 0 && p == r.SubPort {
		return true
	}
	for _, f := range slices.Concat(r.SubFwd, r.SubFwdKept) {
		if f.Port > 0 && f.Port == p {
			return true
		}
	}
	return false
}
