package subscribe

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"switchyard/internal/model"
)

// quanxFlat renders p and replays the order Quantumult X matches in: inserted
// lists, [filter_local], the other lists, final. Lists of lines are expanded.
func quanxFlat(t *testing.T, p Profile) []string {
	t.Helper()
	body, _, _, err := Render(p, TargetQuanX)
	if err != nil {
		t.Fatal(err)
	}
	_, s, _ := strings.Cut(string(body), "[filter_remote]\n")
	remote, s, _ := strings.Cut(s, "\n[filter_local]\n")
	local, _, _ := strings.Cut(s, "\n[server_local]")
	var first, last []string
	re := regexp.MustCompile(`/rules/([^,]+)\.([a-z-]+), tag=[^,]+, force-policy=([^,]+),`)
	for _, l := range strings.Split(strings.TrimSpace(remote), "\n") {
		m := re.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		var got []string
		if name, _ := url.PathUnescape(m[1]); strings.HasPrefix(name, QuanXListPrefix) {
			b, ok := QuanXList(p, name)
			if !ok {
				t.Fatalf("%s is not served", name)
			}
			for _, x := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				got = append(got, strings.TrimSuffix(x, ",proxy")+" "+m[3])
			}
		} else {
			got = []string{name + "." + m[2] + " " + m[3]}
		}
		if strings.Contains(l, "inserted-resource=true") {
			first = append(first, got...)
		} else {
			last = append(last, got...)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(local), "\n") {
		first = append(first, strings.Replace(l, ", ", " ", 1))
	}
	fin := first[len(first)-1]
	return append(append(first[:len(first)-1:len(first)-1], last...), fin)
}

func TestQuanXOrder(t *testing.T) {
	p := testProfile()
	p.External, p.Final = nil, OutProxy
	rule := func(target string, m model.RuleMatch) Rule {
		return Rule{Layer: LayerProfile, Match: m, Target: target}
	}
	p.Rules = []Rule{
		rule(OutDirect, model.RuleMatch{DomainSuffix: []string{"mine.example"}}),
		rule(OutDirect, model.RuleMatch{Domain: []string{"two.example"}, IPCIDR: []string{"203.0.113.0/24"}}),
		rule(OutDirect, model.RuleMatch{RuleSet: []string{"builtin-lan"}}),
		rule(OutProxy, model.RuleMatch{DomainKeyword: []string{"mid"}}),
		rule(OutBlock, model.RuleMatch{RuleSet: []string{"builtin-ads", "own"}}),
		rule(OutProxy, model.RuleMatch{IPCIDR: []string{"198.51.100.0/24"}}),
		rule(OutDirect, model.RuleMatch{RuleSet: []string{"builtin-lan"}}), // again
		rule(OutDirect, model.RuleMatch{Domain: []string{"last.example"}}),
		rule(OutDirect, model.RuleMatch{GeoIP: []string{"cn"}}),
	}
	want := []string{
		"HOST-SUFFIX,mine.example direct", "HOST,two.example direct", "user-builtin-lan.quanx-host direct", "HOST-KEYWORD,mid 节点选择",
		"user-builtin-ads.quanx-host reject", "user-own.quanx-host reject", "HOST,last.example direct",
		"HOST-KEYWORD,. 节点选择",
		"IP-CIDR,203.0.113.0/24 direct", "user-builtin-lan.quanx-ip direct", "user-own.quanx-ip reject", "IP-CIDR,198.51.100.0/24 节点选择", "GEOIP,CN direct",
		"final 节点选择",
	}
	p.GeoIPNoResolve = true
	if got := quanxFlat(t, p); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\n\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	p.GeoIPNoResolve = false
	want = append(want[:7:7], want[8:]...)
	if got := quanxFlat(t, p); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("off: got\n%s", strings.Join(got, "\n"))
	}
	// the name is of the lines: other lines, other name
	old := quanxItem{lines: []string{"HOST-KEYWORD,mid"}}.name()
	if _, ok := QuanXList(p, old); !ok {
		t.Fatal("not served")
	}
	p.Rules[3].Match.DomainKeyword = []string{"other"}
	if _, ok := QuanXList(p, old); ok {
		t.Fatal("a changed rule must not be served under the old name")
	}
}

func TestQuanXBlockEverythingElse(t *testing.T) {
	p := testProfile()
	p.External, p.Rules, p.Final, p.GeoIPNoResolve = nil, nil, OutBlock, true
	if got := strings.Join(quanxFlat(t, p), "|"); got != "HOST-KEYWORD,. reject|final reject" {
		t.Fatal(got)
	}
}

func TestQuanXHalves(t *testing.T) {
	src := RuleSetSource{Rules: []HeadlessRule{{Domain: []string{"a.example"}, DomainSuffix: []string{"b.example"}, DomainRegex: []string{"^x"}, IPCIDR: []string{"1.2.3.4", "2001:db8::/32"}}}}
	for format, want := range map[string]string{
		quanxHost: "HOST,a.example,proxy\nHOST-SUFFIX,b.example,proxy\n",
		// the regex is a name: only the domain half says it is left out
		quanxIP: "IP-CIDR,1.2.3.4/32,proxy\nIP6-CIDR,2001:db8::/32,proxy\n",
	} {
		if b, _, err := RuleSetList(src, format, true); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", format, b, err)
		}
	}
	// never an empty file
	if b, _, _ := RuleSetList(RuleSetSource{Rules: []HeadlessRule{{Domain: []string{"a.example"}}}}, quanxIP, false); string(b) != quanxEmpty {
		t.Errorf("%q", b)
	}
}

func TestQuanXReorderWarning(t *testing.T) {
	for _, c := range []struct {
		first, second model.RuleMatch
		target        string
		want          bool
	}{
		{model.RuleMatch{DomainKeyword: []string{"qq"}}, model.RuleMatch{DomainSuffix: []string{"qq.com"}}, OutBlock, true},
		{model.RuleMatch{DomainSuffix: []string{"a.example"}}, model.RuleMatch{Domain: []string{"x.a.example"}}, OutBlock, true},
		{model.RuleMatch{DomainSuffix: []string{"a.example"}}, model.RuleMatch{Domain: []string{"xa.example"}}, OutBlock, false},
		{model.RuleMatch{DomainKeyword: []string{"qq"}}, model.RuleMatch{DomainSuffix: []string{"qq.com"}}, OutDirect, false},
		{model.RuleMatch{DomainSuffix: []string{"qq.com"}}, model.RuleMatch{DomainKeyword: []string{"qq"}}, OutBlock, false},
	} {
		p := testProfile()
		p.External = nil
		p.Rules = []Rule{{Layer: LayerProfile, Match: c.first, Target: OutDirect}, {Layer: LayerProfile, Match: c.second, Target: c.target}}
		_, _, warns, err := Render(p, TargetQuanX)
		if err != nil || hasWarn(warns, "分流匹配优化") != c.want {
			t.Errorf("%+v: %v %+v", c, err, warns)
		}
	}
}

// TestQuanXGeneral pins the [general] block: Quantumult X rejected
// "server_check_url = https://…" ("malformed server check URL"); its sample
// writes the URL keys right after "=" and every config checks over http.
func TestQuanXGeneral(t *testing.T) {
	for _, c := range []struct{ test, want string }{
		{"", "http://www.gstatic.com/generate_204"},
		{"https://cp.cloudflare.com/generate_204", "http://cp.cloudflare.com/generate_204"},
		{"http://www.qualcomm.cn/generate_204", "http://www.qualcomm.cn/generate_204"},
		{"https://", "http://www.gstatic.com/generate_204"},
		{"https://a.example/x, y", "http://www.gstatic.com/generate_204"},
		{"ftp://a.example/", "http://www.gstatic.com/generate_204"},
	} {
		p := testProfile()
		p.TestURL = c.test
		body, _, _, err := Render(p, TargetQuanX)
		if err != nil {
			t.Fatal(err)
		}
		_, s, ok := strings.Cut(string(body), "[general]\n")
		if !ok {
			t.Fatalf("no [general]:\n%s", body)
		}
		gen, _, _ := strings.Cut(s, "\n[")
		if want := "server_check_url=" + c.want + "\n"; gen != want {
			t.Fatalf("test URL %q: [general] = %q, want %q", c.test, gen, want)
		}
	}
}

// TestQuanXShape checks every line of a whole config against the forms of the
// app's sample.conf: comments, section headers, "key=value" in [general]
// (no spaces around "=", no empty values), "key = value" directives in [dns]
// and [policy], and only url-latency-benchmark carries check-interval.
func TestQuanXShape(t *testing.T) {
	body, _, _, err := Render(groupsProfile(), TargetQuanX)
	if err != nil {
		t.Fatal(err)
	}
	general := regexp.MustCompile(`^[a-z_]+=\S`)
	section := regexp.MustCompile(`^\[[a-z_]+\]$`)
	directive := regexp.MustCompile(`^[a-z0-9-]+ = \S`)
	policy := regexp.MustCompile(`^(static|available|round-robin|url-latency-benchmark) = [^,]+, \S`)
	sections := []string{}
	cur := ""
	for i, l := range strings.Split(string(body), "\n") {
		switch {
		case l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";"):
			continue
		case section.MatchString(l):
			cur = l
			sections = append(sections, l)
			continue
		}
		bad := false
		switch cur {
		case "":
			bad = true
		case "[general]":
			bad = !general.MatchString(l)
		case "[dns]":
			bad = !directive.MatchString(l)
		case "[policy]":
			bad = !policy.MatchString(l) ||
				strings.Contains(l, "check-interval") != strings.HasPrefix(l, "url-latency-benchmark")
		case "[server_local]":
			bad = !regexp.MustCompile(`^(shadowsocks|vmess|vless|trojan|http|socks5)=\S+, .*, tag=\S`).MatchString(l)
		case "[filter_remote]":
			bad = !regexp.MustCompile(`^https?://\S+, tag=[^,]+, force-policy=[^,]+, `).MatchString(l) || !strings.HasSuffix(l, "enabled=true")
		case "[filter_local]":
			bad = !regexp.MustCompile(`^[A-Za-z0-9-]+,`).MatchString(l)
		default:
			bad = true // the other sections stay empty
		}
		if bad {
			t.Errorf("line %d in %s: %q", i+1, cur, l)
		}
	}
	want := "[general] [dns] [policy] [server_remote] [filter_remote] [filter_local] [server_local] [rewrite_remote] [rewrite_local] [mitm]"
	if got := strings.Join(sections, " "); got != want {
		t.Fatalf("sections %s, want %s", got, want)
	}
	if t.Failed() {
		t.Logf("%s", body)
	}
}

// v0.31.1: the node list of Quantumult X (节点 → 引用/订阅) is the
// [server_local] lines of the config, one per line, without a section, a
// comment or a blank line: the app reads a node resource line by line and
// answers a whole config there with "response invalid".
func TestQuanXNodes(t *testing.T) {
	p := groupsProfile()
	conf, _, _, err := Render(p, TargetQuanX)
	if err != nil {
		t.Fatal(err)
	}
	body, ct, _, err := Render(p, TargetQuanXNodes)
	if err != nil || ct != "text/plain; charset=utf-8" {
		t.Fatal(ct, err)
	}
	_, local, _ := strings.Cut(string(conf), "[server_local]\n")
	local, _, _ = strings.Cut(local, "\n[")
	if string(body) != local || len(body) == 0 {
		t.Fatalf("nodes:\n%s\nwant the [server_local] lines:\n%s", body, local)
	}
	if !strings.HasSuffix(string(body), "\n") || strings.Contains(string(body), "\n\n") {
		t.Fatalf("%q", body)
	}
	line := regexp.MustCompile(`^(shadowsocks|vmess|vless|trojan|http|socks5)=\S+, .*, tag=\S`)
	for _, l := range strings.Split(strings.TrimSuffix(string(body), "\n"), "\n") {
		if strings.HasPrefix(l, "[") || strings.HasPrefix(l, "#") || !line.MatchString(l) {
			t.Errorf("not a node line: %q", l)
		}
	}
	writeGolden(t, "quanx-nodes.txt", body)

	// nothing to give: says so (in the file and the preview) instead of an empty answer
	p.Proxies, p.External = nil, nil
	body, _, warns, _ := Render(p, TargetQuanXNodes)
	if string(body) != quanxNoNodes || !hasWarn(warns, "没有 Quantumult X 能用的节点") {
		t.Errorf("%q %+v", body, warns)
	}
}

// Every list of Quantumult X has a rule, also the plain quanx one: an empty
// resource is "response invalid" there.
func TestQuanXListNeverEmpty(t *testing.T) {
	ports := RuleSetSource{Rules: []HeadlessRule{{Port: []int{25}}}}
	for _, f := range []string{"quanx", quanxHost, quanxIP} {
		b, _, err := RuleSetList(ports, f, false)
		if err != nil || !strings.HasSuffix(string(b), quanxEmpty) {
			t.Errorf("%s: %q %v", f, b, err)
		}
		b, _, _ = RuleSetList(RuleSetSource{}, f, false)
		if string(b) != quanxEmpty {
			t.Errorf("%s, no rules: %q", f, b)
		}
	}
}
