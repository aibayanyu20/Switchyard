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
		quanxHost: "# 有 1 条规则无法转换，已跳过\nHOST,a.example,proxy\nHOST-SUFFIX,b.example,proxy\n",
		quanxIP:   "# 有 1 条规则无法转换，已跳过\nIP-CIDR,1.2.3.4/32,proxy\nIP6-CIDR,2001:db8::/32,proxy\n",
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
