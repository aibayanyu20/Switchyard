package clashimport

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

// clashFirstMatch is a reference Clash evaluator for the simple rule types.
func clashFirstMatch(rules []string, host string) string {
	a, perr := netip.ParseAddr(host)
	isIP := perr == nil
	for _, l := range rules {
		p := strings.Split(l, ",")
		if len(p) < 3 {
			continue
		}
		typ, val, pol := strings.ToUpper(p[0]), strings.ToLower(p[1]), p[2]
		ok := false
		switch typ {
		case "DOMAIN":
			ok = !isIP && host == val
		case "DOMAIN-SUFFIX":
			ok = !isIP && (host == val || strings.HasSuffix(host, "."+val))
		case "DOMAIN-KEYWORD":
			ok = !isIP && strings.Contains(host, val)
		case "IP-CIDR", "IP-CIDR6":
			if pfx, err := netip.ParsePrefix(val); err == nil && isIP {
				ok = pfx.Contains(a)
			}
		}
		if ok {
			return pol
		}
	}
	return "default"
}

// Importing the full source list and referencing the sets in Order with one
// outbound per Clash policy routes every host exactly like Clash.
func TestImportMatchesClashOrder(t *testing.T) {
	raw, err := os.ReadFile("../compiler/testdata/rulelib-source-clash.txt")
	if err != nil {
		t.Fatal(err)
	}
	rules := Rules(string(raw))
	res := Split(rules, "我的 Clash", "c1")
	if len(res.Sets) == 0 || res.Stats.Final != "小小" || res.Stats.Dead == 0 {
		t.Fatalf("stats %+v sets %d", res.Stats, len(res.Sets))
	}
	if p := compiler.ValidateRuleSets(res.Sets); len(p) > 0 {
		t.Fatalf("invalid sets: %v", p)
	}
	outFor := map[string]model.OutboundRef{"DIRECT": "direct", "REJECT": model.OutboundBlock, "专线": model.NodeRef(1), "小小": model.NodeRef(2)}
	polFor := map[model.OutboundRef]string{"direct": "DIRECT", model.OutboundBlock: "REJECT", model.NodeRef(1): "专线", model.NodeRef(2): "小小"}
	var devRules []model.Rule
	for i, s := range res.Sets {
		if s.Order != i+1 || s.Group != "我的 Clash" || s.Name != fmt.Sprintf("c1-%02d", i+1) || s.Origin == "" {
			t.Fatalf("set %d: %+v", i, s)
		}
		devRules = append(devRules, model.Rule{Enabled: true, Outbound: outFor[s.Origin], Match: model.RuleMatch{RuleSet: []string{s.Name}}})
	}
	dev := model.Device{Username: "u", Enabled: true, DefaultOutbound: model.NodeRef(9), Rules: devRules}
	var hosts []string
	for _, l := range rules {
		p := strings.Split(l, ",")
		if len(p) < 3 {
			continue
		}
		switch strings.ToUpper(p[0]) {
		case "DOMAIN", "DOMAIN-SUFFIX":
			hosts = append(hosts, p[1], "sub."+p[1])
		case "DOMAIN-KEYWORD":
			hosts = append(hosts, "x"+p[1]+"x.com", p[1]+".qq.com", p[1]+".google.com", p[1]+".microsoft.com")
		case "IP-CIDR", "IP-CIDR6":
			if pfx, err := netip.ParsePrefix(p[1]); err == nil && !pfx.Addr().IsLoopback() {
				hosts = append(hosts, pfx.Addr().Next().String())
			}
		}
	}
	for _, h := range hosts {
		want := clashFirstMatch(rules, h)
		r := compiler.ExplainWithRuleSets(dev, nil, nil, res.Sets, h)
		got := polFor[r.Outbound]
		if got == "" {
			got = "default"
		}
		if got != want {
			t.Errorf("%s: clash=%s import=%s (%s)", h, want, got, r.Reason)
		}
	}
	if len(hosts) < 1000 {
		t.Fatalf("only %d hosts", len(hosts))
	}
}

func TestImportSkipsAndPositions(t *testing.T) {
	text := `
mixed-port: 7890
rules:
  - 'DOMAIN-SUFFIX,a.com,PROXY'
  - 'DOMAIN,[www.v2ny.com,DIRECT](https://www.v2ny.com,DIRECT)'
  - 'GEOSITE,google,PROXY'
  - 'DOMAIN-SUFFIX,b.com,PROXY'
  - 'RULE-SET,reject,REJECT'
  - 'PROCESS-NAME,curl,DIRECT'
  - 'DOMAIN-SUFFIX,a.com,DIRECT'
  - 'GEOIP,LAN,DIRECT'
  - 'GEOIP,CN,DIRECT'
  - 'AND,((DOMAIN-SUFFIX,c.com),(DST-PORT,443)),PROXY'
  - 'MATCH,PROXY'
prepend-rules:
  - 'DOMAIN,first.example,DIRECT'
`
	rules := Rules(text)
	if rules[0] != "DOMAIN,first.example,DIRECT" || len(rules) != 12 {
		t.Fatalf("rules %v", rules)
	}
	res := Split(rules, "测试", "c2")
	if res.Stats.Final != "PROXY" || res.Stats.Dead != 1 {
		t.Fatalf("stats %+v", res.Stats)
	}
	var names []string
	for _, s := range res.Sets {
		names = append(names, s.Origin+":"+s.Name)
	}
	// first.example | a.com | (geosite) b.com | (rule-set, process) private | (geoip) and-rule
	if strings.Join(names, " ") != "DIRECT:c2-01 PROXY:c2-02 PROXY:c2-03 DIRECT:c2-04 PROXY:c2-05" {
		t.Fatalf("sets: %v", names)
	}
	pos := map[string]int{}
	for _, s := range res.Skipped {
		pos[strings.Split(s.Line, ",")[0]] = s.After
	}
	if pos["DOMAIN"] != -1 || pos["GEOSITE"] != 2 || pos["RULE-SET"] != 3 || pos["PROCESS-NAME"] != 3 || pos["GEOIP"] != 4 || pos["MATCH"] != -1 {
		t.Fatalf("skip positions %v / %+v", pos, res.Skipped)
	}
	if res.Sets[3].Rules[0].IPCIDR[0] != "10.0.0.0/8" || res.Sets[4].Rules[0].Logical == nil {
		t.Fatalf("%+v", res.Sets[3:])
	}
	if p := compiler.ValidateRuleSets(res.Sets); len(p) > 0 {
		t.Fatal(p)
	}
}

func TestImportPlainLinesAndBigLists(t *testing.T) {
	var b strings.Builder
	b.WriteString("# comment\n")
	for i := 0; i < 12000; i++ {
		fmt.Fprintf(&b, "- DOMAIN-SUFFIX,d%d.example,PROXY\n", i)
	}
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "DST-PORT,%d,PROXY\n", 1000+i)
	}
	res := Split(Rules(b.String()), "大列表", "c3")
	if p := compiler.ValidateRuleSets(res.Sets); len(p) > 0 {
		t.Fatal(p[:min(3, len(p))])
	}
	if res.Stats.Imported != 12300 || len(res.Sets) != 2 {
		t.Fatalf("stats %+v sets %d", res.Stats, len(res.Sets))
	}
	if res.Sets[0].Origin != "PROXY" || res.Sets[1].Order != 2 {
		t.Fatalf("%+v", res.Sets[1])
	}
}

func TestImportReviewCases(t *testing.T) {
	setsOf := func(r Result) string {
		var out []string
		for _, s := range r.Sets {
			b := fmt.Sprintf("%s:%v", s.Origin, s.Rules)
			out = append(out, b)
		}
		return strings.Join(out, " | ")
	}
	// NOT,((GEOIP,LAN)) keeps the inversion
	r := Split([]string{"NOT,((GEOIP,LAN)),PROXY"}, "g", "c1")
	if len(r.Sets) != 1 || !r.Sets[0].Rules[0].Invert || len(r.Sets[0].Rules[0].IPCIDR) == 0 || r.Sets[0].Rules[0].IPIsPrivate {
		t.Fatalf("not lan: %s", setsOf(r))
	}
	// nested GEOIP,LAN inside AND is converted, nested GEOIP,CN cuts and keeps its place
	r = Split([]string{"DOMAIN,a.com,PROXY", "AND,((GEOIP,CN),(DST-PORT,443)),DIRECT", "DOMAIN,b.com,PROXY", "AND,((GEOIP,LAN),(DST-PORT,22)),DIRECT"}, "g", "c1")
	if len(r.Sets) != 3 || r.Skipped[0].After != 1 || !strings.Contains(r.Skipped[0].Reason, "geoip:cn") {
		t.Fatalf("nested geo: %s / %+v", setsOf(r), r.Skipped)
	}
	if p := compiler.ValidateRuleSets(r.Sets); len(p) > 0 {
		t.Fatal(p)
	}
	// NOT,((GEOSITE,cn)) tells the user to add an inverted rule
	r = Split([]string{"NOT,((GEOSITE,cn)),PROXY"}, "g", "c1")
	if len(r.Skipped) != 1 || !strings.Contains(r.Skipped[0].Reason, "不是") || !strings.Contains(r.Skipped[0].Reason, "geosite:cn") {
		t.Fatalf("not geosite: %+v", r.Skipped)
	}
	// a rule the set cannot hold keeps its place instead of being called dead
	r = Split([]string{"DOMAIN,a.com,PROXY", `DOMAIN-REGEX,^(?!foo).*\.com$,DIRECT`, "DOMAIN,b.com,PROXY"}, "g", "c1")
	if len(r.Sets) != 2 || r.Skipped[0].After != 1 || r.Stats.Dead != 0 {
		t.Fatalf("invalid regex: %s / %+v", setsOf(r), r.Skipped)
	}
	// rules after MATCH never apply
	r = Split([]string{"DOMAIN,a.com,PROXY", "MATCH,PROXY", "DOMAIN,b.com,DIRECT"}, "g", "c1")
	if len(r.Sets) != 1 || r.Stats.Dead != 1 || r.Stats.Final != "PROXY" {
		t.Fatalf("after match: %s %+v", setsOf(r), r.Stats)
	}
	// src: source address
	r = Split([]string{"IP-CIDR,192.168.1.0/24,DIRECT,src", "GEOIP,LAN,DIRECT,src", "DOMAIN,x.com,DIRECT,src", "AND,((IP-CIDR,10.0.0.0/8,src),(DST-PORT,22)),DIRECT"}, "g", "c1")
	if len(r.Sets) != 1 || len(r.Sets[0].Rules) != 2 || r.Sets[0].Rules[0].SourceIPCIDR[0] != "192.168.1.0/24" || len(r.Sets[0].Rules[0].IPCIDR) != 0 || len(r.Skipped) != 2 {
		t.Fatalf("src: %s / %+v", setsOf(r), r.Skipped)
	}
	if p := compiler.ValidateRuleSets(r.Sets); len(p) > 0 {
		t.Fatal(p)
	}
	// append-rules and trailing comments
	rules := Rules("prepend-rules:\n  - DOMAIN,p.com,DIRECT\nrules:\n  - DOMAIN,r.com,DIRECT\nappend-rules:\n  - DOMAIN,a.com,DIRECT\n")
	if strings.Join(rules, " ") != "DOMAIN,p.com,DIRECT DOMAIN,r.com,DIRECT DOMAIN,a.com,DIRECT" {
		t.Fatalf("append: %v", rules)
	}
	rules = Rules("DOMAIN-SUFFIX,a.com,PROXY # work\nDOMAIN-SUFFIX,b.com,PROXY // ai\n")
	r = Split(rules, "g", "c1")
	if len(r.Sets) != 1 || r.Sets[0].Origin != "PROXY" {
		t.Fatalf("comments: %v %s", rules, setsOf(r))
	}
}
