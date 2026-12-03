package subscribe

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// v0.19 防 DNS 泄露: with GeoIPNoResolve, Clash and Shadowrocket render GEOIP
// with no-resolve (after the policy); Quantumult X is unchanged; off keeps
// the old output (the goldens).
func TestGeoIPNoResolve(t *testing.T) {
	for _, on := range []bool{false, true} {
		p := testProfile()
		p.GeoIPNoResolve = on
		clash, _, _, err := Render(p, TargetClash)
		if err != nil {
			t.Fatal(err)
		}
		rocket, _, _, err := Render(p, TargetShadowrocket)
		if err != nil {
			t.Fatal(err)
		}
		quanx, _, _, err := Render(p, TargetQuanX)
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string][]byte{"clash": clash, "rocket": rocket} {
			has := strings.Contains(string(body), "GEOIP,CN,DIRECT,no-resolve\n")
			if has != on {
				t.Fatalf("%s on=%v:\n%s", name, on, body)
			}
			if on && strings.Contains(string(body), "GEOIP,CN,DIRECT\n") {
				t.Fatalf("%s: plain GEOIP left:\n%s", name, body)
			}
			// IP-CIDR keeps its no-resolve either way
			if !strings.Contains(string(body), "IP-CIDR,10.0.0.0/8,DIRECT,no-resolve") {
				t.Fatalf("%s: IP-CIDR:\n%s", name, body)
			}
		}
		if strings.Contains(string(quanx), "no-resolve") || !strings.Contains(string(quanx), "GEOIP,CN, direct") {
			t.Fatalf("quanx must be unchanged:\n%s", quanx)
		}
	}
}

// Inside a logical rule no-resolve is not a sub-rule option, so it is
// dropped there (like IP-CIDR).
func TestGeoIPNoResolveLogical(t *testing.T) {
	w := &warner{}
	r := Rule{Layer: LayerProfile, Match: model.RuleMatch{GeoIP: []string{"us"}, Port: []int{443}}, Target: OutDirect}
	lines := surgeLines(r, "DIRECT", noResolve(clashAtom, Profile{GeoIPNoResolve: true}, true), w, "Clash")
	if len(lines) != 1 || lines[0] != "AND,((GEOIP,US),(DST-PORT,443)),DIRECT" {
		t.Fatalf("%q", lines)
	}
	lines = surgeLines(Rule{Match: model.RuleMatch{GeoIP: []string{"us", "jp"}}}, "PROXY", noResolve(clashAtom, Profile{GeoIPNoResolve: true}, true), w, "Clash")
	if strings.Join(lines, "|") != "GEOIP,US,PROXY,no-resolve|GEOIP,JP,PROXY,no-resolve" {
		t.Fatalf("%q", lines)
	}
}
