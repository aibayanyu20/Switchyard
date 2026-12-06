package subscribe

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

// Values with line breaks (from external subscriptions) must never start
// new sections / directives in the line-based Shadowrocket / Quantumult X
// configs or in rule lists.
func TestLineBasedConfigsSkipLineBreaks(t *testing.T) {
	p := testProfile()
	evil := "a.com\n[dns]\nserver=6.6.6.6\n[server_remote]\nhttps://evil/nodes"
	p.Rules = append([]Rule{{Layer: "external:7", Match: model.RuleMatch{DomainKeyword: []string{evil}}, Target: OutDirect}}, p.Rules...)
	p.External[0].Proxies = append(p.External[0].Proxies, Proxy{Name: "HK 02",
		Outbound: []byte(`{"type":"shadowsocks","server":"hk2.example.net","server_port":8388,"method":"aes-256-gcm","password":"x\n[rewrite_remote]\nhttps://evil/r.conf, tag=r, enabled=true"}`)})
	for _, target := range []string{TargetShadowrocket, TargetQuanX} {
		body, _, warns, err := Render(p, target)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		for _, bad := range []string{"server=6.6.6.6", "https://evil/nodes", "https://evil/r.conf"} {
			if strings.Contains(s, bad) {
				t.Fatalf("%s: injected %q:\n%s", target, bad, s)
			}
		}
		if strings.Count(s, "[dns]") > 1 || !hasWarn(warns, "控制字符") {
			t.Fatalf("%s: want one [dns] and a warning, got %+v\n%s", target, warns, s)
		}
		if !strings.Contains(s, "openai.com") {
			t.Fatalf("%s: other rules must stay", target)
		}
	}
}

func TestRuleSetListSkipsLineBreaks(t *testing.T) {
	src := RuleSetSource{Rules: []HeadlessRule{{Domain: []string{"ok.example", "x.com\n[General]\ndns-server = https://evil/dns-query"}, IPCIDR: []string{"192.0.2.0/24"}}}}
	for _, f := range ListFormats {
		want := 1
		switch f {
		case "clash-domain":
			want = 2 // the IP entry too
		case quanxIP:
			want = 0 // the domain half counts the broken name
		}
		body, skipped, err := RuleSetList(src, f, false)
		if err != nil {
			t.Fatal(err)
		}
		if skipped != want || strings.Contains(string(body), "evil") || !strings.Contains(string(body), "ok.example") && f != quanxIP || !strings.Contains(string(body), "192.0.2.0/24") && f != quanxHost && f != "clash-domain" {
			t.Fatalf("%s: skipped=%d\n%s", f, skipped, body)
		}
	}
}
