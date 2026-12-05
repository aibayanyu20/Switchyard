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

// hopHash is the 订阅中转 part of FullHash ("" = none).
func hopHash(r model.Relay, users []HopUser) string {
	if len(users) == 0 {
		return ""
	}
	port := strconv.Itoa(r.SubPort)
	if !subPortOK(r) { // the next deploy chooses one, if these have any
		port = fmt.Sprintf("none%v", r.NATPorts)
	}
	return fmt.Sprintf("|hop:%s:%s:%+v", port, r.SubKey, users)
}

// HopHash fingerprints the 订阅中转 of r ("" = none): Relay.SubHash.
func HopHash(r model.Relay, users []HopUser) string {
	h := hopHash(r, users)
	if !r.RoleRelay || h == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(h))
	return hex.EncodeToString(sum[:])
}

// subPortOK: nothing else of r uses SubPort, and clients can reach it.
func subPortOK(r model.Relay) bool {
	p := r.SubPort
	if p < minRelayPort || p == r.ListenPort || p == r.SSHPort || (r.IsNAT() && !NATHas(r, p)) {
		return false
	}
	for _, sp := range r.Inbounds {
		if p == sp.Port || p == sp.InnerPort {
			return false
		}
	}
	return true
}

// subPortCands are up to n ports SubPort could be.
func subPortCands(r model.Relay, n int) []int {
	var out []int
	old := r.SubPort
	add := func(p int) {
		r.SubPort = p
		if p != old && len(out) < n && subPortOK(r) {
			out = append(out, p)
		}
	}
	if r.IsNAT() {
		for _, m := range r.NATPorts {
			add(m.Local)
		}
		return out
	}
	for i := 0; i < 8*n && len(out) < n; i++ {
		add(RandomPort())
	}
	return out
}

// PickSubPort keeps SubPort (a port the user may have opened by hand) or
// chooses one; 0 = a NAT machine without a free port.
func PickSubPort(r model.Relay) int {
	if subPortOK(r) {
		return r.SubPort
	}
	if c := subPortCands(r, 1); len(c) > 0 {
		return c[0]
	}
	return 0
}

// NoSubPortMsg: a NAT machine has no port left for the 订阅中转.
const NoSubPortMsg = "没有空闲端口给「订阅中转」用：订阅里经由这台中转的节点仍是直接连接。请在「NAT 端口」里多填一个 1024 以上的端口后重新部署"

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
	if cands := subPortCands(*spec, 8); len(cands) > 0 {
		out, _, _, err := runRoot(ctx, ex, portsBusyScript(cands), nil, stepTimeout)
		if err != nil {
			return nil, err
		}
		kv := parseKV(out)
		for _, c := range cands {
			if n := strconv.Itoa(c); kv["busy_tcp_"+n] != "1" && kv["busy_udp_"+n] != "1" {
				spec.SubPort = c
				return []string{fmt.Sprintf("订阅中转的端口 %d 已被占用，已自动换用端口 %d", old, c)}, nil
			}
		}
	}
	spec.SubPort = 0
	return []string{NoSubPortMsg}, nil
}

// subPorts is what the system step probes for the 订阅中转.
func subPorts(r model.Relay) []PortL4 {
	if !r.RoleRelay || r.SubPort == 0 {
		return nil
	}
	return []PortL4{{Port: r.SubPort, TCP: true, UDP: true}}
}

// SubBlockedHint is what to do when the 订阅中转 port cannot be reached.
func SubBlockedHint(r model.Relay) string {
	if r.IsNAT() {
		return fmt.Sprintf("订阅中转的端口连不上，请到服务商后台确认这个映射已添加：外网 %d → 内网 %d（TCP+UDP）", r.PublicPort(r.SubPort), r.SubPort)
	}
	return fmt.Sprintf("订阅中转的端口连不上，请到云厂商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 %d", r.SubPort)
}
