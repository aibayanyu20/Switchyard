package relay

// 订阅中转: the way of subscribers to exit servers whose nodes go through a
// relay (Relay.ViaRelayID).
//
// The relay inbound "ss-in" has one key for everybody and reaches any address,
// so it must never be in a subscription: its holder would be outside quotas
// and pausing. The relay gets a second inbound instead, "sub-in", with one key
// per subscriber. It only reaches the exits that subscriber may use through
// this relay; there the subscriber signs in and is counted as everywhere else.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// SubHopKey is the inbound key of a subscriber's 订阅中转 credentials (no
// InboundSpec.Key can be it).
const SubHopKey = "~relay"

const subHopTag = "sub-in"

// HopDest is an address subscribers may reach through the relay.
type HopDest = model.HopDest

// HopUser is one subscriber on the 订阅中转 inbound.
type HopUser struct {
	// Name is "r<id>": with the "s<id>" of the exits a server that is both
	// would count the traffic twice (sy-agent goes by the user name).
	Name  string
	Key   string
	Dests []HopDest
}

// HopUserName is the 订阅中转 user name of subscriber id.
func HopUserName(id int64) string { return "r" + strconv.FormatInt(id, 10) }

// SpecHopDests lists the addresses of the subscriber nodes of exit server r.
func SpecHopDests(r model.Relay) []HopDest {
	var out []HopDest
	for _, sp := range SortedInbounds(r) {
		d := HopDest{Host: strings.ToLower(r.DialAddress()), Port: r.PublicPort(sp.Port)}
		if MultiUser(sp) && d.Port > 0 && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// HopDests is what relays let through to exit server r: SpecHopDests, and the
// addresses of its last deploy, which are in use until the next one.
func HopDests(r model.Relay) []HopDest {
	out := SpecHopDests(r)
	for _, d := range r.SubDests {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// HopCarries: the last deploy of relay r let subscribers through to exit
// server exit. A deploy plans the 转发端口 of every exit it lets subscribers
// through to (SubFwd, with or without a port), so an exit there was one of
// them. An exit whose inbounds are all ShadowTLS has no 转发端口 and never
// counts: false only means "not known to".
func HopCarries(r model.Relay, exit int64) bool {
	if !HopReady(r) {
		return false
	}
	return slices.ContainsFunc(r.SubFwd, func(f HopFwd) bool { return f.Exit == exit })
}

// HopReady: r has a 订阅中转 that clients can reach. 停用 does not count: it
// only ends the checks, nodes never turn direct because of it.
func HopReady(r model.Relay) bool {
	return r.RoleRelay && r.DeployedAt != nil && r.SubPort > 0 && r.SubKey != "" && (!r.IsNAT() || NATHas(r, r.SubPort))
}

// maxOldDests bounds the former addresses KeptDests keeps.
const maxOldDests = 16

// KeptDests are the addresses to remember when old was let through to an exit
// and spec is on it now. Clients refresh hours later, so a former address of
// the machine stays as long as its port is served.
func KeptDests(old []HopDest, spec model.Relay) []HopDest {
	out := SpecHopDests(spec)
	served := map[int]bool{}
	for _, d := range out {
		served[d.Port] = true
	}
	end := len(out) + maxOldDests
	for _, d := range old {
		if served[d.Port] && len(out) < end && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// HopOutbound is the sing-box outbound (without tag) of a subscriber to the
// 订阅中转 of r; ok=false = not deployed there.
func HopOutbound(r model.Relay, creds map[string]model.InboundSecret) (json.RawMessage, bool) {
	c := creds[CredKey(r.ID, SubHopKey)]
	if !HopReady(r) || c.Password == "" {
		return nil, false
	}
	b, err := marshalSorted(obj{"type": "shadowsocks", "server": r.DialAddress(), "server_port": r.PublicPort(r.SubPort),
		"method": model.RelaySS2022Method, "password": r.SubKey + ":" + c.Password})
	return b, err == nil
}

// hopConfig returns the 订阅中转 inbound and its route rules (nil = none).
// The rules go before all others.
func hopConfig(r model.Relay, listen string, users []HopUser) (obj, []any) {
	if !r.RoleRelay || r.SubPort == 0 || r.SubKey == "" || len(users) == 0 {
		return nil, nil
	}
	var us []obj
	var rules []any
	for _, u := range users {
		us = append(us, obj{"name": u.Name, "password": u.Key})
		for _, d := range u.Dests {
			// udp_connect: only the first packet of a UDP session is matched;
			// without it the rest could go anywhere
			m := obj{"inbound": []string{subHopTag}, "auth_user": []string{u.Name}, "port": []int{d.Port}, "action": "route", "outbound": "direct", "udp_connect": true}
			if ip := net.ParseIP(d.Host); ip == nil {
				m["domain"] = []string{d.Host}
			} else if ip.To4() != nil {
				m["ip_cidr"] = []string{ip.String() + "/32"}
			} else {
				m["ip_cidr"] = []string{ip.String() + "/128"}
			}
			rules = append(rules, m)
		}
	}
	in := obj{"type": "shadowsocks", "tag": subHopTag, "listen": listen, "listen_port": r.SubPort,
		"method": model.RelaySS2022Method, "password": r.SubKey, "users": us}
	return in, append(rules, obj{"inbound": []string{subHopTag}, "action": "reject"})
}

// hopHash is the 订阅中转 and 转发端口 part of FullHash ("" = none). The
// forwards do not depend on the subscribers' keys.
func hopHash(r model.Relay, users []HopUser, fwd []HopFwd) string {
	if len(users) == 0 {
		return fwdHash(r, fwd)
	}
	port := strconv.Itoa(r.SubPort)
	if subOutsideOnly(r) && FreeInRange(r) == 0 {
		// outside the 放行的端口区间, but it has no room: the port stays
	} else if !subPortOK(r) { // the next deploy chooses one, if these have any
		port = fmt.Sprintf("none%v", r.NATPorts) + rangeTag(r)
	}
	return fmt.Sprintf("|hop:%s:%s:%+v", port, r.SubKey, users) + fwdHash(r, fwd)
}

// HopHash fingerprints the 订阅中转 and 转发端口 of r ("" = none):
// Relay.SubHash.
func HopHash(r model.Relay, users []HopUser, fwd []HopFwd) string {
	h := hopHash(r, users, fwd)
	if !r.RoleRelay || h == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(h))
	return hex.EncodeToString(sum[:])
}

// subPortOK: nothing else of r uses SubPort, and clients can reach it.
func subPortOK(r model.Relay) bool {
	p := r.SubPort
	if p < minRelayPort || p == r.ListenPort || p == r.SSHPort || (r.IsNAT() && !NATHas(r, p)) || !InPortRange(r, p) {
		return false
	}
	for _, sp := range r.Inbounds {
		if p == sp.Port || p == sp.InnerPort {
			return false
		}
	}
	for _, f := range r.SubFwd {
		if p == f.Port {
			return false
		}
	}
	return true
}

// subOutsideOnly: SubPort is in use and could stay but for the 放行的端口区间.
func subOutsideOnly(r model.Relay) bool {
	return r.SubPort > 0 && HasPortRange(r) && !InPortRange(r, r.SubPort) && subPortOK(withoutRange(r))
}

// subPortCands are up to n ports SubPort could be. Ports kept for removed
// 转发端口 come last: old nodes of clients may still dial them.
func subPortCands(r model.Relay, n int) []int {
	var out []int
	old := r.SubPort
	add := func(p int, kept bool) {
		r.SubPort = p
		if p != old && len(out) < n && keptFor(r, nil, -1, p) == kept && !slices.Contains(out, p) && subPortOK(r) {
			out = append(out, p)
		}
	}
	var cands []int
	if r.IsNAT() {
		for _, m := range r.NATPorts {
			cands = append(cands, m.Local)
		}
	} else {
		cands = portCands(r, 8*n)
	}
	for _, kept := range []bool{false, true} {
		for _, p := range cands {
			add(p, kept)
		}
	}
	return out
}

// PickSubPort keeps SubPort (a port the user may have opened by hand) or
// chooses one; 0 = no free port (a NAT machine or a full 放行的端口区间). A
// port outside the range moves only when the range has a free one.
func PickSubPort(r model.Relay) int {
	if subPortOK(r) {
		return r.SubPort
	}
	if c := subPortCands(r, 1); len(c) > 0 {
		return c[0]
	}
	if subOutsideOnly(r) {
		return r.SubPort
	}
	return 0
}

// NoSubPortMsg: a NAT machine has no port left for the 订阅中转.
const NoSubPortMsg = "没有空闲端口给「订阅中转」用：订阅里经由这台中转的节点仍是直接连接" + altNote + "。请在「NAT 端口」里多填一个 1024 以上的端口后重新部署"

// altNote: the nodes of the exits that have the relay as an extra one (额外中转)
// are left out of subscriptions instead, never direct.
const altNote = "（把它当作额外中转的服务器，经它的节点暂时不在订阅里）"

// SubDirectNote follows a message on a 订阅中转 that has no port yet.
const SubDirectNote = "。在那之前，订阅里经由这台中转的节点仍是直接连接" + altNote

// FwdDirectNote follows a message on 转发端口 that have no port yet.
const FwdDirectNote = "。在那之前，Quantumult X、Shadowrocket 和分享链接里经由这台中转的部分节点仍是直接连接" + altNote

// repickSubPort moves the 订阅中转 of spec when another program (or a port
// chosen meanwhile) has its port. Never fatal: the relay works without it.
func repickSubPort(ctx context.Context, ex Executor, spec *model.Relay, pr ProbeResult, users []HopUser) ([]string, error) {
	if len(users) == 0 {
		return nil, nil
	}
	busy := !subPortOK(*spec)
	for _, ps := range pr.Ports {
		busy = busy || (ps.Port == spec.SubPort && ps.Busy())
	}
	if spec.SubPort > 0 && !busy {
		return nil, nil
	}
	old := spec.SubPort
	oldBusy := false
	for _, ps := range pr.Ports {
		oldBusy = oldBusy || (ps.Port == old && ps.Busy())
	}
	ranged := HasPortRange(*spec)
	n := 8
	if ranged {
		n = 128 // tried in batches
	}
	c, err := firstFree(ctx, ex, subPortCands(*spec, n), map[int]bool{})
	if err != nil {
		return nil, err
	}
	switch {
	case c > 0 && !oldBusy && ranged && old > 0 && !InPortRange(*spec, old):
		spec.SubPort = c
		return []string{fmt.Sprintf("订阅中转的端口 %d 不在放行的端口区间里，已换用区间里的端口 %d", old, c)}, nil
	case c > 0:
		spec.SubPort = c
		return []string{fmt.Sprintf("订阅中转的端口 %d 已被占用，已自动换用端口 %d", old, c)}, nil
	case !oldBusy && subOutsideOnly(*spec):
		return nil, nil // outside the range, but nowhere to move to: it works today
	}
	spec.SubPort = 0
	switch {
	case ranged && FreeInRange(*spec) > 0:
		return []string{RangeBusyMsg(*spec, "订阅中转", 1) + SubDirectNote}, nil
	case ranged:
		return []string{RangeShortMsg(*spec, "订阅中转", 1, 0) + SubDirectNote}, nil
	}
	return []string{NoSubPortMsg}, nil
}

// subPorts is what the system step probes (and the firewall opens) for the
// 订阅中转 and the 转发端口.
func subPorts(r model.Relay) []PortL4 {
	if !r.RoleRelay {
		return nil
	}
	var out []PortL4
	if r.SubPort > 0 {
		out = append(out, PortL4{Port: r.SubPort, TCP: true, UDP: true})
	}
	return append(out, fwdPorts(r)...)
}

// SubBlockedHint is what to do when the 订阅中转 port cannot be reached.
func SubBlockedHint(r model.Relay) string {
	if r.IsNAT() {
		return fmt.Sprintf("订阅中转的端口连不上，请到服务商后台确认这个映射已添加：外网 %d → 内网 %d（TCP+UDP）", r.PublicPort(r.SubPort), r.SubPort)
	}
	return fmt.Sprintf("订阅中转的端口连不上，请到云厂商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 %d", r.SubPort) + rangeBlockedNote(r, []int{r.SubPort})
}
