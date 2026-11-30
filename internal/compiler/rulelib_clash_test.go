package compiler

import (
	"net/netip"
	"os"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// The library in its recommended order routes every host of the source Clash
// list (and a few adversarial ones) exactly like Clash first-match did.
func TestRuleLibraryMatchesClashOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/rulelib-source-clash.txt")
	if err != nil {
		t.Fatal(err)
	}
	type cr struct{ typ, val, target string }
	var rules []cr
	for _, l := range strings.Split(string(raw), "\n") {
		p := strings.Split(strings.TrimSpace(l), ",")
		if len(p) >= 3 {
			rules = append(rules, cr{p[0], p[1], p[2]})
		}
	}
	clash := func(host string) string {
		a, perr := netip.ParseAddr(host)
		isIP := perr == nil
		for _, r := range rules {
			ok := false
			switch r.typ {
			case "DOMAIN":
				ok = !isIP && host == r.val
			case "DOMAIN-SUFFIX":
				ok = !isIP && (host == r.val || strings.HasSuffix(host, "."+r.val))
			case "DOMAIN-KEYWORD":
				ok = !isIP && strings.Contains(host, r.val)
			case "IP-CIDR", "IP-CIDR6":
				if isIP {
					p, _ := netip.ParsePrefix(r.val)
					ok = p.Contains(a)
				}
			}
			if ok {
				switch r.target {
				case "DIRECT":
					return "direct"
				case "REJECT":
					return "block"
				}
				return "proxy"
			}
		}
		return "default"
	}
	st := model.DefaultSettings()
	var devRules []model.Rule
	for _, ls := range model.RuleLibrary {
		st.RuleSets = append(st.RuleSets, ls.UserRuleSet)
		out := model.OutboundRef("direct")
		switch ls.Suggest {
		case "proxy":
			out = model.NodeRef(1)
		case "block":
			out = model.OutboundBlock
		}
		devRules = append(devRules, model.Rule{Enabled: true, Outbound: out, Match: model.RuleMatch{RuleSet: []string{ls.Name}}})
	}
	dev := model.Device{Username: "u", Enabled: true, DefaultOutbound: model.NodeRef(9), Rules: devRules}
	lib := func(host string) string {
		r := ExplainWithRuleSets(dev, nil, nil, st.RuleSets, host)
		switch r.Outbound {
		case "direct":
			return "direct"
		case model.OutboundBlock:
			return "block"
		case model.NodeRef(1):
			return "proxy"
		}
		return "default"
	}
	hosts := []string{}
	for _, r := range rules {
		switch r.typ {
		case "DOMAIN", "DOMAIN-SUFFIX":
			hosts = append(hosts, r.val, "sub."+r.val)
		case "DOMAIN-KEYWORD":
			hosts = append(hosts, "x"+r.val+"x.com", r.val+".qq.com", r.val+".google.com", r.val+".microsoft.com", r.val+".apple.com")
		case "IP-CIDR", "IP-CIDR6":
			if p, err := netip.ParsePrefix(r.val); err == nil {
				hosts = append(hosts, p.Addr().Next().String())
			}
		}
	}
	hosts = append(hosts, "adservice.google.com", "googleadservices.com", "adwords.google.com", "mopub.twitter.com", "usage.microsoft.com", "lianmeng.qq.com", "google.cn", "www.baidu.cn", "developer.apple.com", "www.apple.com", "foo.local", "example.org")
	bad := 0
	for _, h := range hosts {
		if strings.HasPrefix(h, "127.") {
			continue
		} // loopback is always rejected by the compiled config
		c, l := clash(h), lib(h)
		if c == "default" && l == "default" {
			continue
		}
		if c != l {
			bad++
			if bad < 40 {
				t.Errorf("%s: clash=%s library=%s", h, c, l)
			}
		}
	}
	if len(hosts) < 1000 {
		t.Fatalf("only %d hosts checked", len(hosts))
	}
}
