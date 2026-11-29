package compiler

import (
	"slices"
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestExplain(t *testing.T) {
	dev := model.Device{
		Username: "dev-01", DefaultOutbound: model.NodeRef(9), Enabled: true,
		Rules: []model.Rule{
			/*0*/ {Enabled: false, Outbound: "block", Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}},
			/*1*/ rule("direct", model.RuleMatch{IPCIDR: []string{"10.0.0.0/8", "fd00::/8"}}),
			/*2*/ rule("block", model.RuleMatch{Geosite: []string{"category-ads-all"}}),
			/*3*/ rule(model.NodeRef(1), model.RuleMatch{DomainSuffix: []string{"openai.com"}, DomainKeyword: []string{"chatgpt"}}),
			/*4*/ rule(model.NodeRef(2), model.RuleMatch{Domain: []string{"ssh.example.com"}, Port: []int{22}}),
			/*5*/ rule(model.NodeRef(3), model.RuleMatch{DomainRegex: []string{`^cdn\d+\.example\.net$`}, PortRange: []string{"8000:9000"}}),
			/*6*/ rule("block", model.RuleMatch{Domain: []string{"dns.example"}, Network: "udp"}),
			/*7*/ rule("direct", model.RuleMatch{GeoIP: []string{"cn"}, IPCIDR: []string{"1.1.1.1/32"}}),
			/*8*/ rule(model.NodeRef(4), model.RuleMatch{PortRange: []string{"60000:"}}),
		},
	}
	cases := []struct {
		target    string
		host      string
		port      int
		isIP      bool
		idx       int
		out       model.OutboundRef
		uncertain []int
		reason    []string
	}{
		{"api.openai.com", "api.openai.com", 443, false, 3, model.NodeRef(1), []int{2},
			[]string{`命中规则 #4：域名后缀 "openai.com"`, "IP 段", "#3 依赖 geosite"}},
		{"https://openai.com/v1", "openai.com", 443, false, 3, model.NodeRef(1), []int{2}, []string{`域名后缀 "openai.com"`}},
		{"http://notopenai.com", "notopenai.com", 80, false, -1, model.NodeRef(9), []int{2}, []string{"无规则命中"}},
		{"my-chatgpt.io:8443", "my-chatgpt.io", 8443, false, 3, model.NodeRef(1), []int{2}, []string{`域名关键字 "chatgpt"`}},
		{"ssh.example.com:22", "ssh.example.com", 22, false, 4, model.NodeRef(2), []int{2}, []string{`域名 "ssh.example.com"`, "端口 22"}},
		{"ssh.example.com", "ssh.example.com", 443, false, -1, model.NodeRef(9), []int{2}, []string{"使用默认出口"}},
		{"cdn12.example.net:8080", "cdn12.example.net", 8080, false, 5, model.NodeRef(3), []int{2}, []string{"域名正则", `端口范围 "8000:9000"`}},
		{"dns.example:53", "dns.example", 53, false, -1, model.NodeRef(9), []int{2}, nil}, // udp-only rule, tcp assumed
		{"10.1.2.3", "10.1.2.3", 443, true, 1, "direct", []int{}, []string{`命中规则 #2：IP 段 "10.0.0.0/8"`}},
		{"[fd00::1]:53", "fd00::1", 53, true, 1, "direct", []int{}, []string{"fd00::/8"}},
		{"fd00::2", "fd00::2", 443, true, 1, "direct", []int{}, nil},
		{"1.1.1.1", "1.1.1.1", 443, true, 7, "direct", []int{2, 3}, []string{`IP 段 "1.1.1.1/32"`, "#3、#4 含域名条件", "嗅探"}},
		{"8.8.8.8", "8.8.8.8", 443, true, -1, model.NodeRef(9), []int{2, 3, 7}, []string{"#8 依赖 geosite/geoip", "#3、#4 含域名条件"}},
		{"8.8.8.8:60001", "8.8.8.8", 60001, true, 8, model.NodeRef(4), []int{2, 3, 7}, []string{`端口范围 "60000:"`}},
		{"8.8.8.8:22", "8.8.8.8", 22, true, -1, model.NodeRef(9), []int{2, 3, 4, 7}, []string{"#3、#4、#5 含域名条件"}},
		{"API.OpenAI.com.", "api.openai.com", 443, false, 3, model.NodeRef(1), []int{2}, nil},
	}
	for _, c := range cases {
		t.Run(c.target, func(t *testing.T) {
			r := Explain(dev, nil, nil, c.target)
			if r.Host != c.host || r.Port != c.port || r.IsIP != c.isIP {
				t.Fatalf("parsed %q:%d ip=%v", r.Host, r.Port, r.IsIP)
			}
			if r.RuleIndex != c.idx || r.Outbound != c.out {
				t.Fatalf("idx=%d out=%q reason=%s", r.RuleIndex, r.Outbound, r.Reason)
			}
			if !slices.Equal(r.Uncertain, c.uncertain) {
				t.Fatalf("uncertain=%v want %v", r.Uncertain, c.uncertain)
			}
			for _, w := range c.reason {
				if !strings.Contains(r.Reason, w) {
					t.Errorf("reason %q missing %q", r.Reason, w)
				}
			}
		})
	}
}

func TestExplainNoRules(t *testing.T) {
	r := Explain(model.Device{DefaultOutbound: "block", Enabled: true}, nil, nil, "example.com")
	if r.RuleIndex != -1 || r.Outbound != "block" || r.Reason != "无规则命中，使用默认出口" || r.Uncertain == nil {
		t.Fatalf("%+v", r)
	}
}

func TestExplainDisabledDevice(t *testing.T) {
	d := model.Device{DefaultOutbound: model.NodeRef(1), Enabled: false, Rules: []model.Rule{
		rule(model.NodeRef(2), model.RuleMatch{DomainSuffix: []string{"example.com"}}),
	}}
	for _, target := range []string{"example.com", "1.2.3.4", "other.org:80"} {
		r := Explain(d, nil, nil, target)
		if r.RuleIndex != -1 || r.Outbound != model.OutboundBlock || !strings.Contains(r.Reason, "设备已停用") || r.Uncertain == nil || len(r.Uncertain) != 0 {
			t.Fatalf("%s: %+v", target, r)
		}
	}
}

// Domain matchers are case-insensitive in Explain; the compiled config must
// agree (sing-box lowercases the host but not the rule value).
func TestUppercaseDomainRules(t *testing.T) {
	cases := []struct {
		name  string
		match model.RuleMatch
		key   string
		want  string
	}{
		{"domain", model.RuleMatch{Domain: []string{"Api.Example.COM"}}, "domain", "api.example.com"},
		{"suffix", model.RuleMatch{DomainSuffix: []string{".Example.COM"}}, "domain_suffix", ".example.com"},
		{"keyword", model.RuleMatch{DomainKeyword: []string{"EXAMPLE"}}, "domain_keyword", "example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := model.Device{Username: "u1", Password: "pass1234", Enabled: true, DefaultOutbound: "direct",
				Rules: []model.Rule{rule("block", c.match)}}
			cfg := compileJSON(t, d)
			found := false
			for _, r := range routeRules(t, cfg) {
				if r["auth_user"] == nil {
					continue // built-in rules (self-reject, sniff)
				}
				if vals, ok := r[c.key].([]any); ok {
					found = true
					if len(vals) != 1 || vals[0] != c.want {
						t.Fatalf("%s = %v, want [%q]", c.key, vals, c.want)
					}
				}
			}
			if !found {
				t.Fatalf("no rule with %s in %s", c.key, cfg)
			}
			host := "api.example.com"
			if r := Explain(d, nil, nil, host); r.RuleIndex != 0 {
				t.Fatalf("explain %s: %+v", host, r)
			}
		})
	}
}

func compileJSON(t *testing.T, d model.Device) []byte {
	t.Helper()
	out, err := Compile(Input{Settings: model.DefaultSettings(), Devices: []model.Device{d}})
	if err != nil {
		t.Fatal(err)
	}
	singboxCheck(t, out)
	return out
}

func routeRules(t *testing.T, cfg []byte) []map[string]any {
	t.Helper()
	var rs []map[string]any
	for _, r := range decode(t, cfg)["route"].(map[string]any)["rules"].([]any) {
		rs = append(rs, r.(map[string]any))
	}
	return rs
}

// v0.9 finding #10: after the device's first protocol / client rule the
// compiled config sniffs every connection of the device, so later domain
// conditions match the sniffed SNI / Host. The tester keeps its verdict but
// says so; rules before the sniff point get no note.
func TestExplainSniffedNameNote(t *testing.T) {
	const note = "域名条件实际按 TLS SNI / HTTP Host 匹配"
	dev := model.Device{Username: "dev-01", DefaultOutbound: model.NodeRef(3), Enabled: true,
		Rules: []model.Rule{
			rule("block", model.RuleMatch{Protocol: []string{"bittorrent"}}),
			rule("block", model.RuleMatch{DomainSuffix: []string{"blocked.com"}}),
		}}
	r := Explain(dev, nil, nil, "blocked.com:443")
	if r.RuleIndex != 1 || r.Outbound != "block" || !strings.Contains(r.Reason, "设备规则 #2 前面有流量类型") || !strings.Contains(r.Reason, note) {
		t.Fatalf("after sniff point: %+v", r)
	}
	// Default result also carries the note for the skipped domain rule.
	if r := Explain(dev, nil, nil, "other.com"); r.RuleIndex != -1 || !strings.Contains(r.Reason, note) {
		t.Fatalf("default after sniff point: %+v", r)
	}
	// Same domain rule before the protocol rule: no note.
	dev.Rules = []model.Rule{dev.Rules[1], dev.Rules[0]}
	if r := Explain(dev, nil, nil, "blocked.com:443"); r.RuleIndex != 0 || strings.Contains(r.Reason, note) {
		t.Fatalf("before sniff point: %+v", r)
	}
	// Gateway-only device (no mixed inbound, tun always sniffs): no note.
	dev.Rules = []model.Rule{dev.Rules[1], dev.Rules[0]}
	dev.Access = model.AccessGateway
	if r := Explain(dev, nil, nil, "blocked.com:443"); strings.Contains(r.Reason, note) {
		t.Fatalf("gateway-only device: %+v", r)
	}
}
