package subscribe

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// sing-box ORs domain-ish and ip_cidr conditions of one rule: the client
// lines must too (v0.11 fix: they used to be AND-ed).
func TestDomainAndIPAreOR(t *testing.T) {
	w := &warner{target: "clash"}
	r := Rule{Match: model.RuleMatch{Domain: []string{"a.com"}, IPCIDR: []string{"1.2.3.0/24"}}, Target: OutDirect}
	lines := surgeLines(r, "DIRECT", clashAtom, w, "Clash")
	if strings.Join(lines, "|") != "DOMAIN,a.com,DIRECT|IP-CIDR,1.2.3.0/24,DIRECT,no-resolve" {
		t.Fatalf("lines %v warnings %+v", lines, w.list)
	}
	// still ANDed with a port group
	r.Match.Port = []int{443}
	lines = surgeLines(r, "DIRECT", clashAtom, w, "Clash")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "AND,((OR,") {
		t.Fatalf("with port: %v", lines)
	}

	src, err := ParseRuleSetSource([]byte(`{"version":3,"rules":[{"domain":"a.com","ip_cidr":"1.2.3.0/24"},{"domain":"b.com","process_name":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	body, skipped, err := RuleSetList(src, "clash", false)
	if err != nil || skipped != 1 || !strings.Contains(string(body), "DOMAIN,a.com") || !strings.Contains(string(body), "IP-CIDR,1.2.3.0/24") || strings.Contains(string(body), "b.com") {
		t.Fatalf("rule set list %q skipped %d %v", body, skipped, err)
	}
}
