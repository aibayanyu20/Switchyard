package model

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"switchyard/internal/dnsspec"
)

// 本地解析 (v0.34): LAN DNS records the gateway DNS answers itself.
// See docs/API.md "本地解析 / localDns (v0.34)".

// Limits shared with the UI (web/src/utils/localDns.ts copies them).
const (
	MaxLocalDNS        = 200 // records
	MaxLocalDNSIPs     = 4   // IPv4 addresses per record (v0.34: IPv4 only)
	MaxLocalDNSNote    = 200 // runes
	maxLocalDNSNameLen = 253 // whole name, "*." included
)

// LocalDNSRecord (v0.34 本地解析) is one name the gateway DNS answers
// itself. Deleting a record is how it is turned off (no enabled flag).
type LocalDNSRecord struct {
	// Domain: lowercase ASCII (punycode for IDN), no trailing dot, ≥ 2
	// labels. Either an exact name ("git.example.com") or "*.example.com" =
	// every subdomain at any depth, not example.com itself.
	Domain string `json:"domain"`
	// IPs: 1–4 plain IPv4 addresses, canonical, deduped, in the order typed.
	// The JSON shape is a list of strings so IPv6 can be added later.
	IPs []string `json:"ips"`
	// Note: free text, ≤ 200 runes, no control characters.
	Note string `json:"note"`
}

// Wildcard reports a "*.example.com" record.
func (r LocalDNSRecord) Wildcard() bool { return strings.HasPrefix(r.Domain, "*.") }

// Base is the name without the "*." of a wildcard.
func (r LocalDNSRecord) Base() string { return strings.TrimPrefix(r.Domain, "*.") }

// NormalizeLocalDNS canonicalises 本地解析 records and returns the problems
// (without the "旁路由: " prefix). Pure and idempotent: a canonical list comes
// back unchanged with no problems (the 体检 one-click fix re-validates the
// stored settings). A record whose domain and IPs are both empty is dropped
// silently. The result is never nil.
func NormalizeLocalDNS(in []LocalDNSRecord) ([]LocalDNSRecord, []string) {
	var problems []string
	add := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	n := 0
	for _, r := range in {
		if !localDNSEmpty(r) {
			n++
		}
	}
	if n > MaxLocalDNS {
		add("本地解析最多 %d 条", MaxLocalDNS)
	}

	out := make([]LocalDNSRecord, 0, n)
	firstRow := map[string]int{} // canonical domain → 1-based row
	for i, r := range in {
		if localDNSEmpty(r) {
			continue
		}
		row := i + 1
		typed := strings.TrimSpace(r.Domain)
		domain, ok := normalizeLocalDNSDomain(typed, row, add)

		var ips []string
		ipBad, v6 := false, false
		for _, raw := range r.IPs {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			a, err := netip.ParseAddr(s)
			if err != nil || a.Zone() != "" {
				if _, perr := netip.ParsePrefix(s); perr == nil {
					add("本地解析「%s」：「%s」是网段，这里只能填一个 IP", typed, s)
				} else {
					add("本地解析「%s」：IP「%s」无效（例如 192.168.1.10）", typed, s)
				}
				ipBad = true
				continue
			}
			a = a.Unmap()
			if a.Is6() {
				if !v6 {
					add("本地解析「%s」：暂时只支持 IPv4 地址（例如 192.168.1.10）", typed)
				}
				v6, ipBad = true, true
				continue
			}
			// 240/4 (reserved, 255.255.255.255 included) is never a LAN host either.
			if a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.As4()[0] >= 240 {
				add("本地解析「%s」：%s 不能用（填局域网里那台机器的 IP）", typed, a)
				ipBad = true
				continue
			}
			if c := a.String(); !slices.Contains(ips, c) {
				ips = append(ips, c)
			}
		}
		switch {
		case len(ips) == 0 && !ipBad:
			add("本地解析「%s」至少要填一个 IP", typed)
		case len(ips) > MaxLocalDNSIPs:
			add("本地解析「%s」最多填 %d 个 IP", typed, MaxLocalDNSIPs)
		}

		note := strings.TrimSpace(r.Note)
		if utf8.RuneCountInString(note) > MaxLocalDNSNote {
			add("本地解析「%s」：备注最多 %d 个字", typed, MaxLocalDNSNote)
		} else if localDNSHasControl(note) {
			add("本地解析「%s」：备注不能换行", typed)
		}

		if !ok {
			continue
		}
		if first, dup := firstRow[domain]; dup {
			add("本地解析第 %d、%d 条都是「%s」，删掉一条", first, row, typed)
			continue
		}
		firstRow[domain] = row
		if ips == nil {
			ips = []string{}
		}
		out = append(out, LocalDNSRecord{Domain: domain, IPs: ips, Note: note})
	}
	return out, problems
}

func localDNSEmpty(r LocalDNSRecord) bool {
	if strings.TrimSpace(r.Domain) != "" {
		return false
	}
	for _, s := range r.IPs {
		if strings.TrimSpace(s) != "" {
			return false
		}
	}
	return true
}

// normalizeLocalDNSDomain returns the canonical domain of one record (typed
// is already trimmed); problems go to add.
func normalizeLocalDNSDomain(typed string, row int, add func(string, ...any)) (string, bool) {
	if typed == "" {
		add("本地解析第 %d 条：还没填域名", row)
		return "", false
	}
	d := strings.TrimSuffix(strings.ToLower(typed), ".")
	wild := false
	for _, p := range []string{"*.", "+.", "."} { // ".x.com" / "+.x.com" (Clash style) = "*.x.com"
		if strings.HasPrefix(d, p) {
			d, wild = d[len(p):], true
			break
		}
	}
	if strings.Contains(d, "*") || strings.Contains(d, "+") {
		add("本地解析第 %d 条：通配只能写在最前面，例如 *.example.com", row)
		return "", false
	}
	if a, err := netip.ParseAddr(strings.Trim(d, "[]")); err == nil && a.IsValid() {
		add("本地解析第 %d 条：左边填域名，IP 填右边", row)
		return "", false
	}
	if !isASCII(d) {
		ascii, err := idna.Lookup.ToASCII(d)
		if err != nil {
			add("本地解析第 %d 条：域名「%s」无效（例如 nas.home 或 git.example.com）", row, typed)
			return "", false
		}
		d = ascii
	}
	if d == "local" || strings.HasSuffix(d, ".local") {
		add("本地解析「%s」：.local 结尾的域名苹果设备不会来这里查，换成 .home 或 .lan", typed)
		return "", false
	}
	if d != "" && !strings.Contains(d, ".") && dnsspec.ValidHostname(d) {
		add("本地解析第 %d 条：域名「%s」至少要有两段（例如 nas.home），通配只能写成 *.example.com", row, typed)
		return "", false
	}
	full := d
	if wild {
		full = "*." + d
	}
	if !dnsspec.ValidHostname(d) || len(full) > maxLocalDNSNameLen || !localDNSLabelsOK(d) {
		add("本地解析第 %d 条：域名「%s」无效（例如 nas.home 或 git.example.com）", row, typed)
		return "", false
	}
	return full, true
}

// localDNSLabelsOK: no label starts or ends with '-', and the last label is
// not all digits.
func localDNSLabelsOK(d string) bool {
	labels := strings.Split(d, ".")
	for _, l := range labels {
		if strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
	}
	last := labels[len(labels)-1]
	return strings.TrimLeft(last, "0123456789") != ""
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// localDNSHasControl: C0/C1 controls (NEL included) and the Unicode line
// and paragraph separators.
func localDNSHasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}
