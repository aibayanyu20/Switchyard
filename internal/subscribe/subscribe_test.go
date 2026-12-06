package subscribe

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
)

func init() { MatchJSON = compiler.MatchJSON }

func testProfile() Profile {
	own := []Proxy{
		{Name: "东京 · Trojan", ServerID: 1, ServerName: "东京",
			Outbound: []byte(`{"type":"trojan","server":"t.example.com","server_port":443,"password":"pw1","tls":{"enabled":true,"server_name":"t.example.com","utls":{"enabled":true,"fingerprint":"chrome"}}}`),
			Link:     "trojan://pw1@t.example.com:443?sni=t.example.com#x"},
		{Name: "东京 · Reality", ServerID: 1, ServerName: "东京",
			Outbound: []byte(`{"type":"vless","server":"1.2.3.4","server_port":31234,"uuid":"b831381d-6324-4d53-ad4f-8cda48b30811","flow":"xtls-rprx-vision","tls":{"enabled":true,"server_name":"www.microsoft.com","utls":{"enabled":true,"fingerprint":"chrome"},"reality":{"enabled":true,"public_key":"jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0","short_id":"0123abcd"}}}`),
			Link:     "vless://b831381d-6324-4d53-ad4f-8cda48b30811@1.2.3.4:31234?security=reality#y"},
		{Name: "大阪 · Hy2", ServerID: 2, ServerName: "大阪", CertSHA256: strings.Repeat("ab", 32),
			Outbound: []byte(`{"type":"hysteria2","server":"5.6.7.8","server_port":40000,"password":"pw2","tls":{"enabled":true,"server_name":"switchyard.invalid","alpn":["h3"],"certificate_public_key_sha256":["AAAA"]}}`),
			Link:     "hysteria2://pw2@5.6.7.8:40000?insecure=1#z"},
		{Name: "大阪 · STLS", ServerID: 2, ServerName: "大阪",
			Outbound: []byte(`{"type":"shadowsocks","server":"5.6.7.8","server_port":443,"method":"2022-blake3-aes-128-gcm","password":"a2V5a2V5a2V5a2V5a2V5aw==","udp_over_tcp":true}`),
			Wrapper:  []byte(`{"type":"shadowtls","server":"5.6.7.8","server_port":443,"version":3,"password":"stlspw","tls":{"enabled":true,"server_name":"www.apple.com","utls":{"enabled":true,"fingerprint":"chrome"}}}`)},
	}
	ext := ExtSource{ID: 7, Name: "机场A",
		Proxies: []Proxy{{Name: "HK 01", Outbound: []byte(`{"type":"shadowsocks","server":"hk.example.net","server_port":8388,"method":"aes-256-gcm","password":"p"}`), Link: "ss://YWVzLTI1Ni1nY206cA@hk.example.net:8388#HK"}},
		Rules: []Rule{
			{Match: model.RuleMatch{DomainSuffix: []string{"openai.com"}}, Target: ExtTarget(7)},
			{Match: model.RuleMatch{DomainSuffix: []string{"netflix.com"}}, Target: OutDirect},
		},
		Final: ExtTarget(7),
	}
	profile := []Rule{
		{Match: model.RuleMatch{DomainSuffix: []string{"openai.com", "chatgpt.com"}}, Target: ServerTarget(1)},
		{Match: model.RuleMatch{Geosite: []string{"cn"}}, Target: OutDirect},
		{Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: OutDirect},
		{Match: model.RuleMatch{DomainSuffix: []string{"ads.example"}, Network: "udp"}, Target: OutBlock},
		{Match: model.RuleMatch{IPVersion: 6}, Target: OutBlock},
		{Match: model.RuleMatch{DomainRegex: []string{`^ad\d+\.`}}, Target: OutBlock},
		{Match: model.RuleMatch{Port: []int{22}, PortRange: []string{"6000:7000"}}, Target: OutDirect},
		{Match: model.RuleMatch{Invert: true, Logical: &model.LogicalMatch{Mode: "or", Rules: []model.RuleMatch{{Domain: []string{"a.com"}}, {Domain: []string{"b.com"}}}}}, Target: OutAuto},
	}
	global := []Rule{{Match: model.RuleMatch{IPIsPrivate: true}, Target: OutDirect}}
	rules, final := Merge(MergeInput{Profile: profile, Post: global, Ext: []ExtSource{ext}})
	return Profile{Name: "alice", Proxies: own, External: []ExtSource{ext}, Rules: rules, Final: final,
		RuleSetURL: func(n, f string) string { return "http://sub.local/sub/TOKEN/rules/" + n + "." + f },
		GeositeURL: "https://example.com/geosite-{name}.srs"}
}

func TestMergeOrderExternalLast(t *testing.T) {
	p := testProfile()
	seenExt := false
	for _, r := range p.Rules {
		if strings.HasPrefix(r.Layer, "external:") {
			seenExt = true
		} else if seenExt {
			t.Fatalf("our rule %s after an external one", ruleLabel(r))
		}
	}
	if !seenExt {
		t.Fatal("no external rules")
	}
	if p.Final != ExtTarget(7) {
		t.Fatalf("final = %q, want external MATCH", p.Final)
	}
	_, f := Merge(MergeInput{Ext: []ExtSource{{ID: 7, Final: OutDirect}}, Final: OutAuto})
	if f != OutAuto {
		t.Fatalf("explicit final must win, got %q", f)
	}
}

func TestClash(t *testing.T) {
	body, ct, warns, err := Render(testProfile(), TargetClash)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ct, "text/yaml") {
		t.Fatal(ct)
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
		Groups  []map[string]any `yaml:"proxy-groups"`
		Rules   []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("yaml: %v\n%s", err, body)
	}
	if len(doc.Proxies) != 5 {
		t.Fatalf("proxies = %d", len(doc.Proxies))
	}
	idx := func(s string) int {
		for i, r := range doc.Rules {
			if r == s {
				return i
			}
		}
		t.Fatalf("rule %q missing in\n%s", s, strings.Join(doc.Rules, "\n"))
		return -1
	}
	ours := idx("DOMAIN-SUFFIX,openai.com,东京")
	theirs := idx("DOMAIN-SUFFIX,openai.com,机场A")
	if ours > theirs {
		t.Fatal("external rule before ours")
	}
	idx("RULE-SET,geosite-cn,DIRECT")
	idx("AND,((DOMAIN-SUFFIX,ads.example),(NETWORK,UDP)),REJECT")
	idx("NOT,((OR,((DOMAIN,a.com),(DOMAIN,b.com)))),自动选择")
	idx("DST-PORT,6000-7000,DIRECT")
	idx("IP-CIDR,10.0.0.0/8,DIRECT,no-resolve")
	if doc.Rules[len(doc.Rules)-1] != "MATCH,机场A" {
		t.Fatalf("last rule %q", doc.Rules[len(doc.Rules)-1])
	}
	var hy map[string]any
	for _, p := range doc.Proxies {
		if p["type"] == "hysteria2" {
			hy = p
		}
		if p["type"] == "ss" && p["plugin"] == "shadow-tls" {
			if p["port"] != 443 {
				t.Fatalf("shadowtls port %v", p["port"])
			}
		}
	}
	if hy["fingerprint"] != strings.Repeat("ab", 32) || hy["skip-cert-verify"] != false {
		t.Fatalf("hy2 pin: %v", hy)
	}
	if !hasWarn(warns, "IP 版本") {
		t.Fatalf("expected ip version warning: %+v", warns)
	}
	writeGolden(t, "clash.yaml", body)
}

func TestShadowrocketAndQuanX(t *testing.T) {
	body, _, warns, err := Render(testProfile(), TargetShadowrocket)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, want := range []string{"DOMAIN-SUFFIX,openai.com,东京\n", "RULE-SET,http://sub.local/sub/TOKEN/rules/geosite-cn.shadowrocket,DIRECT\n", "FINAL,机场A\n", "节点选择 = select,自动选择,机场A,"} {
		if !strings.Contains(s, want) {
			t.Fatalf("shadowrocket missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "DOMAIN-REGEX") || !hasWarn(warns, "正则") {
		t.Fatal("regex must be dropped with a warning")
	}
	if strings.Index(s, "openai.com,东京") > strings.Index(s, "openai.com,机场A") {
		t.Fatal("order")
	}
	writeGolden(t, "shadowrocket.conf", body)

	body, _, warns, err = Render(testProfile(), TargetQuanX)
	if err != nil {
		t.Fatal(err)
	}
	q := string(body)
	for _, want := range []string{"rule-f13f1e3256b3fa5d.quanx, tag=单独写的规则 1, force-policy=东京", "trojan=t.example.com:443, password=pw1, over-tls=true, tls-host=t.example.com, tls-verification=true", "final, 机场A", "geosite-cn.quanx-host, tag=geosite-cn, force-policy=direct", "vless=1.2.3.4:31234, method=none"} {
		if !strings.Contains(q, want) {
			t.Fatalf("quanx missing %q:\n%s", want, q)
		}
	}
	if !hasWarn(warns, "组合规则") || !hasWarn(warns, "ShadowTLS") {
		t.Fatalf("warnings: %+v", warns)
	}
	writeGolden(t, "quanx.conf", body)
}

func TestLinks(t *testing.T) {
	body, _, warns, err := Render(testProfile(), TargetLinks)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(dec), "\n")
	if len(lines) != 4 || !strings.HasSuffix(lines[0], "#%E4%B8%9C%E4%BA%AC%20%C2%B7%20Trojan") {
		t.Fatalf("%q", lines)
	}
	if !hasWarn(warns, "分享链接") {
		t.Fatal("missing link warning")
	}
}

func TestSingBoxChecks(t *testing.T) {
	body, _, _, err := Render(testProfile(), TargetSingBox)
	if err != nil {
		t.Fatal(err)
	}
	writeGolden(t, "singbox.json", body)
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("sing-box not installed")
	}
	f := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(f, body, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "check", "-c", f).CombinedOutput()
	if err != nil {
		t.Fatalf("sing-box check: %v\n%s\n%s", err, out, body)
	}
}

func TestRuleSetList(t *testing.T) {
	src, err := ParseRuleSetSource([]byte(`{"version":3,"rules":[{"domain":"a.com","domain_suffix":[".b.com"],"domain_regex":["^x"]},{"ip_cidr":["1.1.1.1","2001:db8::/32"]},{"type":"logical","mode":"and","rules":[]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, n, _ := RuleSetList(src, "clash", false)
	if n != 1 || !strings.Contains(string(b), "DOMAIN-SUFFIX,b.com\n") || !strings.Contains(string(b), "IP-CIDR,1.1.1.1/32\n") || !strings.Contains(string(b), "IP-CIDR6,2001:db8::/32\n") {
		t.Fatalf("%d %s", n, b)
	}
	b, n, _ = RuleSetList(src, "quanx", false)
	if n != 2 || !strings.Contains(string(b), "HOST,a.com,proxy\n") || !strings.Contains(string(b), "IP6-CIDR,2001:db8::/32,proxy\n") {
		t.Fatalf("%d %s", n, b)
	}
}

func TestDetectTarget(t *testing.T) {
	cases := map[string]string{
		"clash-verge/v2.0.3": TargetClash, "mihomo/1.19": TargetClash, "Shadowrocket/2070 CFNetwork": TargetLinks,
		"Quantumult%20X/1.4": TargetQuanXNodes, "SFI/1.11 (sing-box 1.14.6)": TargetSingBox, "curl/8": "",
	}
	for ua, want := range cases {
		if got := DetectTarget(ua); got != want {
			t.Errorf("%s: %q want %q", ua, got, want)
		}
	}
}

func hasWarn(ws []Warning, sub string) bool {
	for _, w := range ws {
		if strings.Contains(w.Message, sub) {
			return true
		}
	}
	return false
}

// writeGolden compares with testdata/<name>; UPDATE_GOLDEN=1 rewrites.
func writeGolden(t *testing.T, name string, body []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("golden %s missing (run with UPDATE_GOLDEN=1): %v", name, err)
	}
	if string(want) != string(body) {
		t.Fatalf("golden %s differs; got:\n%s", name, body)
	}
}
