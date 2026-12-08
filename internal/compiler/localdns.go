package compiler

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"switchyard/internal/model"
)

// 本地解析 (v0.34): the gateway DNS answers the records' names itself with
// the LAN IPs, for captured clients only (in-tun, or in-dns-fallback while
// the tun cannot run), before every other DNS rule. See docs/API.md
// "本地解析 / localDns (v0.34)".

// localDNSTTL of the answers, seconds.
const localDNSTTL = 120

// localDNSOwner is the owner of every answer RR: sing-box (1.14) rewrites a
// "*."-prefixed owner to the question name, case kept, so one owner serves
// exact names and every subdomain of a wildcard.
const localDNSOwner = "*."

// localDNSRules returns the predefined DNS rules of canonical records (see
// model.NormalizeLocalDNS), scoped to inbound. Exact names first (stored
// order), then wildcards with the longest suffix first (then by name), so
// the most specific record wins. Per record: A → its IPv4 addresses; AAAA,
// HTTPS and SVCB → NOERROR with no answer (no public IPv6 / ipv4hint leak).
// Other query types go upstream. A record without an IPv4 address is
// skipped. Pure; nil when there are no records.
func localDNSRules(recs []model.LocalDNSRecord, inbound string) []sbDNSRule {
	var exact, wild []model.LocalDNSRecord
	for _, r := range recs {
		if r.Wildcard() {
			wild = append(wild, r)
		} else {
			exact = append(exact, r)
		}
	}
	slices.SortStableFunc(wild, func(a, b model.LocalDNSRecord) int {
		if la, lb := strings.Count(a.Domain, "."), strings.Count(b.Domain, "."); la != lb {
			return lb - la
		}
		return strings.Compare(a.Domain, b.Domain)
	})
	var out []sbDNSRule
	for _, r := range append(exact, wild...) {
		match := func(qt ...string) sbDNSRule {
			d := sbDNSRule{Inbound: []string{inbound}, QueryType: qt, Action: "predefined", Rcode: "NOERROR"}
			if r.Wildcard() {
				// A leading dot = subdomains only, not the apex.
				d.DomainSuffix = []string{"." + r.Base()}
			} else {
				d.Domain = []string{r.Domain}
			}
			return d
		}
		var answer []string
		for _, s := range r.IPs {
			if a, err := netip.ParseAddr(s); err == nil && a.Is4() {
				answer = append(answer, localDNSOwner+" "+strconv.Itoa(localDNSTTL)+" IN A "+a.String())
			}
		}
		if len(answer) == 0 {
			// No usable IPv4 (only when a record that did not validate
			// reaches the DNS fallback config): leave the name alone.
			continue
		}
		a := match("A")
		a.Answer = answer
		out = append(out, a, match("AAAA", "HTTPS", "SVCB"))
	}
	return out
}
