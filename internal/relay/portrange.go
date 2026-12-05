package relay

// 放行的端口区间 (v0.29): some clouds (GCP, …) make it easy to open one range
// of ports in the security group once. With Relay.PortRange set, every port
// the panel picks by itself for a server comes from it: the 转发端口, the
// 订阅中转, the ports of new protocols and the relay port. Ports the user
// typed in, and the ports of protocols clients already use, stay as they
// are (the server page lists those outside the range). NAT machines have
// their own list (NATPorts) and ignore the range.

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// PortSpan is one part of a port range, From..To inclusive.
type PortSpan struct{ From, To int }

// maxPortSpans bounds the parts of a range.
const maxPortSpans = 32

// ParsePortRange reads a range such as "30000-30100, 40000" (also "，"
// "、" ";" or spaces between parts, "~" or "：" for the dash). The parts come
// back sorted and merged; "" is no range.
func ParsePortRange(s string) ([]PortSpan, error) {
	s = strings.NewReplacer("，", ",", "、", ",", ";", ",", "；", ",", "～", "-", "~", "-", "—", "-", "–", "-", "：", "-", ":", "-").Replace(s)
	var parts []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		// "30000 - 30100" was split at the spaces: glue it back
		if n := len(parts); n > 0 && (f == "-" || strings.HasPrefix(f, "-") || strings.HasSuffix(parts[n-1], "-")) {
			parts[n-1] += f
			continue
		}
		parts = append(parts, f)
	}
	if len(parts) > maxPortSpans {
		return nil, fmt.Errorf("端口区间最多写 %d 段", maxPortSpans)
	}
	num := func(t string) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, fmt.Errorf("「%s」不是端口号", t)
		}
		if n < 1 || n > 65535 {
			return 0, fmt.Errorf("端口 %d 无效，端口号在 1-65535 之间", n)
		}
		return n, nil
	}
	var out []PortSpan
	for _, part := range parts {
		a, b, dash := strings.Cut(part, "-")
		from, err := num(a)
		if err != nil {
			return nil, err
		}
		to := from
		if dash {
			if to, err = num(b); err != nil {
				return nil, err
			}
		}
		if from > to {
			return nil, fmt.Errorf("「%s」写反了：开始的端口要比结束的小，比如 %d-%d", part, to, from)
		}
		out = append(out, PortSpan{from, to})
	}
	slices.SortFunc(out, func(a, b PortSpan) int { return a.From - b.From })
	var merged []PortSpan
	for _, sp := range out {
		if n := len(merged); n > 0 && sp.From <= merged[n-1].To+1 {
			merged[n-1].To = max(merged[n-1].To, sp.To)
			continue
		}
		merged = append(merged, sp)
	}
	if len(merged) > 0 && rangeSize(merged, minRelayPort) == 0 {
		return nil, fmt.Errorf("端口区间里没有 %d 以上的端口：面板只会自动选 %d-65535 的端口", minRelayPort, minRelayPort)
	}
	return merged, nil
}

// FormatPortRange is the normal way to write spans: "30000-30100, 40000".
func FormatPortRange(spans []PortSpan) string {
	var b []string
	for _, sp := range spans {
		if sp.From == sp.To {
			b = append(b, strconv.Itoa(sp.From))
		} else {
			b = append(b, fmt.Sprintf("%d-%d", sp.From, sp.To))
		}
	}
	return strings.Join(b, ", ")
}

// NormalizePortRange checks s and writes it the normal way ("" stays "").
func NormalizePortRange(s string) (string, error) {
	spans, err := ParsePortRange(s)
	if err != nil {
		return "", err
	}
	return FormatPortRange(spans), nil
}

// rangeSize counts the ports of spans from lo up.
func rangeSize(spans []PortSpan, lo int) int {
	n := 0
	for _, sp := range spans {
		if sp.To >= lo {
			n += sp.To - max(sp.From, lo) + 1
		}
	}
	return n
}

// portSpans is the range of r that applies (nil = none: not set, invalid
// or a NAT machine).
func portSpans(r model.Relay) []PortSpan {
	if r.PortRange == "" || r.IsNAT() {
		return nil
	}
	spans, err := ParsePortRange(r.PortRange)
	if err != nil {
		return nil
	}
	return spans
}

// HasPortRange: the panel picks the ports of r from its range.
func HasPortRange(r model.Relay) bool { return len(portSpans(r)) > 0 }

// InPortRange: p may be picked for r (always true without a range).
func InPortRange(r model.Relay, p int) bool {
	spans := portSpans(r)
	if spans == nil {
		return true
	}
	for _, sp := range spans {
		if p >= sp.From && p <= sp.To {
			return true
		}
	}
	return false
}

// portCands are the ports to try, in order, when the panel picks a port
// for r that clients dial: every port of the range from minRelayPort up in
// random order, or without a range n random ones.
func portCands(r model.Relay, n int) []int {
	spans := portSpans(r)
	if spans == nil {
		out := make([]int, n)
		for i := range out {
			out[i] = RandomPort()
		}
		return out
	}
	var out []int
	for _, sp := range spans {
		for p := max(sp.From, minRelayPort); p <= sp.To; p++ {
			out = append(out, p)
		}
	}
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// PickPort is a port for r that ok accepts: from the range, or random
// (0 = none left in the range).
func PickPort(r model.Relay, ok func(int) bool) int {
	for _, p := range portCands(r, 200) {
		if ok(p) {
			return p
		}
	}
	return 0
}

// usedPorts are the ports r has for anything clients dial or the SSH
// login, the 转发端口 kept for later included.
func usedPorts(r model.Relay) map[int]bool {
	used := map[int]bool{r.SSHPort: true}
	if r.RoleRelay {
		used[r.ListenPort] = true
	}
	if r.SubPort > 0 {
		used[r.SubPort] = true
	}
	for _, f := range slices.Concat(r.SubFwd, r.SubFwdKept) {
		used[f.Port] = true
	}
	for _, sp := range r.Inbounds {
		used[sp.Port], used[sp.InnerPort] = true, true
	}
	delete(used, 0)
	return used
}

// FreeInRange counts the ports of the range of r nothing of r uses (-1 = no
// range).
func FreeInRange(r model.Relay) int {
	spans := portSpans(r)
	if spans == nil {
		return -1
	}
	used := usedPorts(r)
	n := 0
	for _, sp := range spans {
		for p := max(sp.From, minRelayPort); p <= sp.To; p++ {
			if !used[p] {
				n++
			}
		}
	}
	return n
}

// RangeShortMsg: the range of r has free ports for fewer than need things
// (what, e.g. "转发端口"); free of them were free.
func RangeShortMsg(r model.Relay, what string, need, free int) string {
	return fmt.Sprintf("放行的端口区间 %s 里空闲端口不够：%s需要 %d 个，区间里只剩 %d 个空闲。请在云服务器的安全组里放行更大的区间，并在服务器设置里改好「放行的端口区间」后重新部署",
		r.PortRange, what, need, max(free, 0))
}

// OutsideRange lists what of r clients dial on a port outside its range
// (the 订阅中转 and 转发端口 move there by themselves on the next deploy),
// e.g. "VLESS Reality（443）".
func OutsideRange(r model.Relay) []string {
	if !HasPortRange(r) {
		return nil
	}
	var out []string
	if r.RoleRelay && r.ListenPort > 0 && !InPortRange(r, r.ListenPort) {
		out = append(out, fmt.Sprintf("中转（%d）", r.ListenPort))
	}
	for _, sp := range SortedInbounds(r) {
		if sp.Port > 0 && !InPortRange(r, sp.Port) {
			out = append(out, fmt.Sprintf("%s（%d）", InboundLabel(sp), sp.Port))
		}
	}
	return out
}

// rangeBlockedNote follows a "连不上" hint of r when it has a range: the
// port is inside it, so the rule for the range is what to check.
func rangeBlockedNote(r model.Relay, ports []int) string {
	if !HasPortRange(r) {
		return ""
	}
	for _, p := range ports {
		if !InPortRange(r, p) {
			return ""
		}
	}
	return fmt.Sprintf("。这些端口在你放行的端口区间 %s 里，请确认安全组里这条规则真的放行了 TCP 和 UDP 两种（只放行 TCP 的话 UDP 会不通），来源是 0.0.0.0/0，并且套用在这台服务器上", r.PortRange)
}

// innerPortCands are up to n ports that ok accepts for a port only the
// machine itself uses (the inner port of ShadowTLS): random ones of
// RandomPortMin-RandomPortMax outside the 放行的端口区间 first, then any of
// minRelayPort-65535 outside it, and only when none of those is left one in
// it. Bounded: a range of 1024-65535 leaves no port outside.
func innerPortCands(r model.Relay, n int, ok func(int) bool) []int {
	spans := portSpans(r)
	inRange := func(p int) bool {
		for _, sp := range spans {
			if p >= sp.From && p <= sp.To {
				return true
			}
		}
		return false
	}
	var out []int
	add := func(p int, rangeOK bool) {
		if len(out) < n && (rangeOK || !inRange(p)) && !slices.Contains(out, p) && ok(p) {
			out = append(out, p)
		}
	}
	for k := 0; k < 20*n && len(out) < n; k++ {
		add(RandomPort(), false)
	}
	const all = 65535 - minRelayPort + 1
	for _, rangeOK := range []bool{false, true} {
		start := rand.IntN(all)
		for k := 0; k < all && len(out) < n; k++ {
			add(minRelayPort+(start+k)%all, rangeOK)
		}
	}
	return out
}

// withoutRange is r as if it had no 放行的端口区间.
func withoutRange(r model.Relay) model.Relay {
	r.PortRange = ""
	return r
}

// rangeTag is what hashes add to a "none" marker of r: the 放行的端口区间,
// so that changing it lets the next deploy look again ("" = no range).
func rangeTag(r model.Relay) string {
	if !HasPortRange(r) {
		return ""
	}
	return ":" + r.PortRange
}

// RangeBusyMsg: the range of r still has free ports, but the ones tried
// for n things (what, e.g. "转发端口") were all taken by other programs.
func RangeBusyMsg(r model.Relay, what string, n int) string {
	return fmt.Sprintf("放行的端口区间 %s 里试过的空闲端口都被服务器上其他程序占用了，%d 个%s暂时没有端口。请停掉占用这些端口的程序后重新部署",
		r.PortRange, n, what)
}
