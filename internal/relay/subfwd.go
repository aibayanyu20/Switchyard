package relay

// 转发端口 (v0.29): Quantumult X, Shadowrocket and share links have no room
// for a node that is dialled through another one, so the 订阅中转 (subhop.go)
// cannot help them. A relay instead gets one port per exit inbound behind it
// that it passes on, as it is, to that inbound (a sing-box "direct" inbound
// with override_address / override_port, TCP and UDP). Such a client gets the
// exit's node with the relay's address and that port: the exit still signs
// the subscriber in (quotas, pausing and statistics stay as they are), and
// the relay holds no secret of anybody. Anyone may reach the exit through the
// port, but nobody gets further than its sign-in.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/model"
)

// HopFwd is a 转发端口 of a relay.
type HopFwd = model.HopFwd

// FwdTag is the relay inbound tag of a forward to inbound key of exit server
// exit.
func FwdTag(exit int64, key string) string {
	return "fwd-" + strconv.FormatInt(exit, 10) + "-" + key
}

// fwdUseful: some client that cannot chain has a node for sp, or dials it
// directly for a name (LooksUpItself). Only ShadowTLS has none of either.
func fwdUseful(sp model.InboundSpec) bool {
	return MultiUser(sp) && sp.Protocol != "shadowtls"
}

// ExitForwards are the forwards (without ports) a relay needs for exit server
// r: one per inbound that carries subscribers.
func ExitForwards(r model.Relay) []HopFwd {
	var out []HopFwd
	host := strings.ToLower(r.DialAddress())
	for _, sp := range SortedInbounds(r) {
		if p := r.PublicPort(sp.Port); fwdUseful(sp) && p > 0 && host != "" {
			out = append(out, HopFwd{Exit: r.ID, Key: sp.Key, Host: host, DestPort: p})
		}
	}
	return out
}

// sameFwd: a and b lead to the same inbound of the same exit.
func sameFwd(a, b HopFwd) bool { return a.Exit == b.Exit && a.Key == b.Key }

// WithFwdPorts gives every forward of want the port relay r used for it last
// time, or before a deploy left it out (0 = none yet).
func WithFwdPorts(r model.Relay, want []HopFwd) []HopFwd {
	out := make([]HopFwd, len(want))
	for i, f := range want {
		f.Port = 0
		for _, o := range slices.Concat(r.SubFwd, r.SubFwdKept) {
			if sameFwd(o, f) {
				f.Port = o.Port
				break
			}
		}
		out[i] = f
	}
	return out
}

// maxKeptFwd caps SubFwdKept.
const maxKeptFwd = 32

// KeptFwd is SubFwdKept after relay prev was deployed as spec: the
// forwards prev had or kept that spec leaves out, newest first, as long as
// their port is still free.
func KeptFwd(prev, spec model.Relay) []HopFwd {
	var out []HopFwd
	for _, f := range slices.Concat(prev.SubFwd, prev.SubFwdKept) {
		if f.Port == 0 || len(out) >= maxKeptFwd ||
			slices.ContainsFunc(spec.SubFwd, func(g HopFwd) bool { return sameFwd(f, g) || g.Port == f.Port }) ||
			slices.ContainsFunc(out, func(g HopFwd) bool { return sameFwd(f, g) || g.Port == f.Port }) ||
			!fwdPortOK(spec, nil, -1, f.Port) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// keptFor: port p is kept for a forward other than fwd[i] that fwd does not
// have (fwd[i] may take it only if no other port is left).
func keptFor(r model.Relay, fwd []HopFwd, i, p int) bool {
	for _, k := range r.SubFwdKept {
		if k.Port == p && (i < 0 || !sameFwd(k, fwd[i])) && !slices.ContainsFunc(fwd, func(g HopFwd) bool { return sameFwd(k, g) }) {
			return true
		}
	}
	return false
}

// fwdPortOK: port p could be forward i of fwd on relay r (nothing else of r
// uses it, and clients can reach it).
func fwdPortOK(r model.Relay, fwd []HopFwd, i, p int) bool {
	if p < minRelayPort || p > 65535 || p == r.SSHPort || (r.RoleRelay && p == r.ListenPort) || (r.SubPort > 0 && p == r.SubPort) ||
		(r.IsNAT() && !NATHas(r, p)) || !InPortRange(r, p) {
		return false
	}
	for _, sp := range r.Inbounds {
		if p == sp.Port || p == sp.InnerPort {
			return false
		}
	}
	for j, f := range fwd {
		if j != i && f.Port == p {
			return false
		}
	}
	return true
}

// fwdCands are up to n ports forward i of fwd could get, other than those in
// avoid. Ports kept for other forwards come last (a NAT machine may have
// no other).
func fwdCands(r model.Relay, fwd []HopFwd, i, n int, avoid map[int]bool) []int {
	var out []int
	add := func(p int, kept bool) {
		if len(out) < n && !avoid[p] && !slices.Contains(out, p) && keptFor(r, fwd, i, p) == kept && fwdPortOK(r, fwd, i, p) {
			out = append(out, p)
		}
	}
	if r.IsNAT() {
		for _, kept := range []bool{false, true} {
			for _, m := range r.NATPorts {
				add(m.Local, kept)
			}
		}
		return out
	}
	if HasPortRange(r) { // the whole range: kept ports come last, as above
		cands := portCands(r, 0)
		for _, kept := range []bool{false, true} {
			for _, p := range cands {
				add(p, kept)
			}
		}
		return out
	}
	for k := 0; k < 8*n && len(out) < n; k++ {
		add(RandomPort(), false)
	}
	return out
}

// PickFwdPorts keeps the port of every forward of fwd that can stay (one the
// user may have opened by hand) and chooses one for the others. A port
// outside the 放行的端口区间 moves only when the range has a free one: it
// works today, a full range must not take it away. Port 0 = no free port
// (a NAT machine or a full range).
func PickFwdPorts(r model.Relay, fwd []HopFwd) []HopFwd {
	out := append([]HopFwd(nil), fwd...)
	old := make([]int, len(out))
	for i := range out { // those that stay come first: a new one must not take theirs
		old[i] = out[i].Port
		if out[i].Port > 0 && !fwdPortOK(r, out, i, out[i].Port) {
			out[i].Port = 0
		}
	}
	for i := range out {
		if out[i].Port == 0 {
			if c := fwdCands(r, out, i, 1, nil); len(c) > 0 {
				out[i].Port = c[0]
			} else if fwdOutsideOnly(r, out, i, old[i]) {
				out[i].Port = old[i]
			}
		}
	}
	return out
}

// fwdOutsideOnly: port p could be forward i of fwd on relay r but for the
// 放行的端口区间.
func fwdOutsideOnly(r model.Relay, fwd []HopFwd, i, p int) bool {
	return p > 0 && HasPortRange(r) && !InPortRange(r, p) && fwdPortOK(withoutRange(r), fwd, i, p)
}

// fwdMissing counts the forwards without a port.
func fwdMissing(fwd []HopFwd) int {
	n := 0
	for _, f := range fwd {
		if f.Port == 0 {
			n++
		}
	}
	return n
}

// NoFwdPortMsg: a NAT machine has no port left for n forwards.
func NoFwdPortMsg(n int) string {
	return fmt.Sprintf("没有空闲端口给 %d 个「转发端口」用：Quantumult X、Shadowrocket 和分享链接里经由这台中转的这些节点仍是直接连接。请在「NAT 端口」里多填 %d 个 1024 以上的端口后重新部署", n, n)
}

// repickFwdPorts moves the forwards of spec whose port another program (or a
// port chosen meanwhile) has. Never fatal: the relay works without them.
func repickFwdPorts(ctx context.Context, ex Executor, spec *model.Relay, pr ProbeResult) ([]string, error) {
	fwd := append([]HopFwd(nil), spec.SubFwd...)
	spec.SubFwd = fwd
	busy := map[int]bool{}
	for _, ps := range pr.Ports {
		busy[ps.Port] = busy[ps.Port] || ps.Busy()
	}
	ranged := HasPortRange(*spec)
	var msgs []string
	for i := range fwd {
		old := fwd[i].Port
		if old > 0 && !busy[old] && fwdPortOK(*spec, fwd, i, old) {
			continue
		}
		oldBusy := busy[old]
		fwd[i].Port = 0
		busy[old] = old > 0
		n := 8
		if ranged {
			n = len(fwd) + 128 // tried in batches below
		}
		port, err := firstFree(ctx, ex, fwdCands(*spec, fwd, i, n, busy), busy)
		if err != nil {
			return nil, err
		}
		switch {
		case port > 0:
			fwd[i].Port = port
			if old > 0 && !oldBusy && ranged && !InPortRange(*spec, old) {
				msgs = append(msgs, fmt.Sprintf("转发端口 %d 不在放行的端口区间里，已换用区间里的端口 %d", old, port))
			} else if old > 0 {
				msgs = append(msgs, fmt.Sprintf("转发端口 %d 已被占用，已自动换用端口 %d", old, port))
			}
		case !oldBusy && fwdOutsideOnly(*spec, fwd, i, old):
			fwd[i].Port = old // outside the range, but nowhere to move to: it works today
		}
	}
	if n := fwdMissing(fwd); n > 0 && ranged && FreeInRange(*spec) > 0 {
		msgs = append(msgs, RangeBusyMsg(*spec, "转发端口", n)+
			"。在那之前，Quantumult X、Shadowrocket 和分享链接里经由这台中转的部分节点仍是直接连接")
	} else if n > 0 && ranged {
		msgs = append(msgs, RangeShortMsg(*spec, "转发端口", len(fwd), len(fwd)-n)+
			"。在那之前，Quantumult X、Shadowrocket 和分享链接里经由这台中转的部分节点仍是直接连接")
	} else if n > 0 {
		msgs = append(msgs, NoFwdPortMsg(n))
	}
	return msgs, nil
}

// firstFree is the first of cands no program listens on (0 = none), checked
// on the server in batches of 16, at most 8 of them; the busy ones go into
// busy.
func firstFree(ctx context.Context, ex Executor, cands []int, busy map[int]bool) (int, error) {
	for k := 0; len(cands) > 0 && k < 8; k++ {
		batch := cands[:min(16, len(cands))]
		cands = cands[len(batch):]
		out, _, _, err := runRoot(ctx, ex, portsBusyScript(batch), nil, stepTimeout)
		if err != nil {
			return 0, err
		}
		kv := parseKV(out)
		for _, c := range batch {
			if n := strconv.Itoa(c); kv["busy_tcp_"+n] != "1" && kv["busy_udp_"+n] != "1" {
				return c, nil
			}
			busy[c] = true
		}
	}
	return 0, nil
}

// fwdConfig returns the forward inbounds and their route rule (nil = none).
// The rule goes before all others: what comes in there only ever goes to
// the exit, which may be in a private network of the relay, too.
func fwdConfig(fwd []HopFwd, listen string) ([]any, obj) {
	var ins []any
	var tags []string
	for _, f := range fwd {
		if f.Port == 0 || f.Host == "" || f.DestPort == 0 {
			continue
		}
		t := FwdTag(f.Exit, f.Key)
		// no "network": TCP and UDP
		ins = append(ins, obj{"type": "direct", "tag": t, "listen": listen, "listen_port": f.Port,
			"override_address": f.Host, "override_port": f.DestPort})
		tags = append(tags, t)
	}
	if len(ins) == 0 {
		return nil, nil
	}
	return ins, obj{"inbound": tags, "action": "route", "outbound": "direct"}
}

// fwdHash is the 转发端口 part of hopHash: where each one leads and its port
// (a missing or unusable one waits for the next deploy, if the NAT list has
// a port for it then).
func fwdHash(r model.Relay, fwd []HopFwd) string {
	if len(fwd) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("|fwd")
	for _, f := range fwd {
		port := strconv.Itoa(f.Port)
		if f.Port == 0 || (r.IsNAT() && !NATHas(r, f.Port)) {
			port = fmt.Sprintf("none%v", r.NATPorts) + rangeTag(r)
		} else if !InPortRange(r, f.Port) && FreeInRange(r) > 0 { // moves into the 放行的端口区间 on the next deploy
			port = "none:" + r.PortRange
		}
		fmt.Fprintf(&b, ":%s=%s>%s", FwdTag(f.Exit, f.Key), port, net.JoinHostPort(f.Host, strconv.Itoa(f.DestPort)))
	}
	return b.String()
}

// FwdEndpoint is the address clients dial for forward want (Port unused) on
// relay r: ok only when the last deploy of r put it there, to the address
// want names.
func FwdEndpoint(r model.Relay, want HopFwd) (host string, port int, ok bool) {
	if !r.RoleRelay || r.DeployedAt == nil {
		return "", 0, false
	}
	for _, f := range r.SubFwd {
		if f.Exit == want.Exit && f.Key == want.Key {
			if f.Port == 0 || f.Host != want.Host || f.DestPort != want.DestPort || (r.IsNAT() && !NATHas(r, f.Port)) {
				return "", 0, false
			}
			return r.DialAddress(), r.PublicPort(f.Port), true
		}
	}
	return "", 0, false
}

// FwdNoPort: the last deploy of r found no port for forward want (a NAT
// machine, or a full 放行的端口区间; another deploy only helps with more
// ports).
func FwdNoPort(r model.Relay, want HopFwd) bool {
	if !(r.IsNAT() || HasPortRange(r)) || r.DeployedAt == nil {
		return false
	}
	for _, f := range r.SubFwd {
		if f.Exit == want.Exit && f.Key == want.Key {
			return f.Port == 0
		}
	}
	return false
}

// fwdPorts is what the system step probes and the firewall opens for the
// forwards.
func fwdPorts(r model.Relay) []PortL4 {
	if !r.RoleRelay {
		return nil
	}
	var out []PortL4
	for _, f := range r.SubFwd {
		if f.Port > 0 {
			out = append(out, PortL4{Port: f.Port, TCP: true, UDP: true})
		}
	}
	return out
}

// PortProbe is a port the deploy dials from the control plane to see
// whether the security group / NAT mapping lets it through: Port is local
// (what the hints name), Addr what is dialled (address and public port).
type PortProbe struct {
	Port int
	Addr string
}

func probeOf(r model.Relay, port int) PortProbe {
	return PortProbe{Port: port, Addr: net.JoinHostPort(r.DialAddress(), strconv.Itoa(r.PublicPort(port)))}
}

// SubProbe is the 订阅中转 port of r as the deploy dials it (false = none).
func SubProbe(r model.Relay) (PortProbe, bool) {
	if r.SubPort <= 0 {
		return PortProbe{}, false
	}
	return probeOf(r, r.SubPort), true
}

// FwdProbes are the 转发端口 of r as the deploy dials them (forwards without
// a port left out). A forward listens for TCP whatever the exit speaks, so a
// TCP connect shows whether it is let through.
func FwdProbes(r model.Relay) []PortProbe {
	var out []PortProbe
	for _, p := range fwdPorts(r) {
		out = append(out, probeOf(r, p.Port))
	}
	return out
}

// ProbeWait is how long a probe waits for the TCP connect (the deploy's).
const ProbeWait = tcpVerifyWait

// ProbeAll dials ps with at most parallel connects at a time (< 1 = one),
// each waiting ProbeWait, and reports which of them dial could not reach.
func ProbeAll(ps []PortProbe, dial func(string, time.Duration) error, parallel int) []bool {
	bad := make([]bool, len(ps))
	sem := make(chan struct{}, max(parallel, 1))
	var wg sync.WaitGroup
	for i, p := range ps {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			bad[i] = dial(p.Addr, ProbeWait) != nil
		}()
	}
	wg.Wait()
	return bad
}

// ProbeBlocked is ProbeAll as the local ports that could not be reached, in
// the order of ps.
func ProbeBlocked(ps []PortProbe, dial func(string, time.Duration) error, parallel int) []int {
	var out []int
	for i, b := range ProbeAll(ps, dial, parallel) {
		if b {
			out = append(out, ps[i].Port)
		}
	}
	return out
}

// fwdBlocked lists the forwards of r (local ports) that dial cannot reach.
func fwdBlocked(r model.Relay, dial func(string, time.Duration) error) []int {
	var out []int
	for _, p := range FwdProbes(r) {
		if dial(p.Addr, tcpVerifyWait) != nil {
			out = append(out, p.Port)
		}
	}
	return out
}

// AutoRecheckNote ends a reminder of a closed 订阅中转 / 转发端口: the panel
// dials them again by itself (api.RunPortRecheck), every minute at first and
// every 10 minutes once slow (the reminder is older than an hour).
func AutoRecheckNote(r model.Relay, slow bool) string { return autoRecheckNote(r.IsNAT(), slow) }

func autoRecheckNote(nat, slow bool) string {
	what, when := "放行后", "一分钟内"
	if nat {
		what = "加好映射后"
	}
	if slow {
		when = "十分钟内"
	}
	return what + when + "会自动确认，这条提醒会自己消失，不用重新部署。"
}

// AutoRecheckStepNote is AutoRecheckNote for the 验证 step of a deploy: the
// step text stays as it is, the reminder is on the 「流量与用量」 page.
func AutoRecheckStepNote(r model.Relay) string {
	what := "放行后"
	if r.IsNAT() {
		what = "加好映射后"
	}
	return what + "一分钟内面板会自动确认，「流量与用量」页的提醒会自己消失，不用重新部署。"
}

// RedeployNote ends a reminder of a closed 订阅中转 / 转发端口 that the panel
// does not dial again (the last deploy failed or was cancelled, the address
// changed): only a deploy judges it now.
func RedeployNote(r model.Relay) string {
	what := "放行后"
	if r.IsNAT() {
		what = "加好映射后"
	}
	return what + "点「重新部署」，这条提醒就会消失。"
}

// WithRedeployNote replaces the AutoRecheckNote at the end of reminder msg
// by RedeployNote(r); false when msg does not end with one.
func WithRedeployNote(msg string, r model.Relay) (string, bool) {
	for _, nat := range []bool{false, true} {
		for _, slow := range []bool{false, true} {
			if base, ok := strings.CutSuffix(msg, autoRecheckNote(nat, slow)); ok {
				return base + RedeployNote(r), true
			}
		}
	}
	return msg, false
}

// FwdBlockedHint is what to do when the forward ports (local) cannot be
// reached.
func FwdBlockedHint(r model.Relay, ports []int) string {
	if r.IsNAT() {
		var m []string
		for _, p := range ports {
			m = append(m, fmt.Sprintf("外网 %d → 内网 %d", r.PublicPort(p), p))
		}
		return "转发端口连不上，请到服务商后台确认这些映射已添加（TCP+UDP）：" + strings.Join(m, "、")
	}
	var ps []string
	for _, p := range ports {
		ps = append(ps, strconv.Itoa(p))
	}
	return "转发端口连不上，请到云厂商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 " + strings.Join(ps, "、") + rangeBlockedNote(r, ports)
}

// ForwardedOutbound is outbound ob (sing-box, without tag) dialled at
// host:port, a 转发端口 that passes everything on to the server ob names. When
// that is a name, TLS and the HTTP host keep naming it; Reality and pinned
// certificates name their own.
func ForwardedOutbound(ob json.RawMessage, host string, port int) (json.RawMessage, error) {
	if len(ob) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(string(ob)))
	dec.UseNumber()
	var o obj
	if err := dec.Decode(&o); err != nil {
		return nil, err
	}
	orig, _ := o["server"].(string)
	o["server"], o["server_port"] = host, port
	if orig == "" || net.ParseIP(strings.Trim(orig, "[]")) != nil {
		// A pinned self-signed certificate (naive) names the exit's IP and
		// CertDNSName: without a server_name the client would check it
		// against the relay's address.
		if t, ok := o["tls"].(map[string]any); ok && t["enabled"] == true && t["certificate"] != nil {
			if sn, _ := t["server_name"].(string); sn == "" {
				t["server_name"] = CertDNSName
			}
		}
		return marshalSorted(o)
	}
	if t, ok := o["tls"].(map[string]any); ok && t["enabled"] == true {
		if sn, _ := t["server_name"].(string); sn == "" {
			t["server_name"] = orig
		}
	}
	if tr, ok := o["transport"].(map[string]any); ok {
		switch tr["type"] {
		case "ws":
			h, _ := tr["headers"].(map[string]any)
			if h == nil {
				h = map[string]any{}
			}
			if v, _ := h["Host"].(string); v == "" {
				h["Host"] = orig
			}
			tr["headers"] = h
		case "httpupgrade":
			if v, _ := tr["host"].(string); v == "" {
				tr["host"] = orig
			}
		case "http":
			if v, ok := tr["host"].([]any); !ok || len(v) == 0 {
				tr["host"] = []string{orig}
			}
		}
	}
	return marshalSorted(o)
}
