package model

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeLocalDNSCanonical(t *testing.T) {
	cases := []struct {
		in   LocalDNSRecord
		want LocalDNSRecord
	}{
		{LocalDNSRecord{Domain: " Git.Lingyu.org.CN. ", IPs: []string{"10.10.10.107", " 10.10.10.107", ""}, Note: "  Gitea "},
			LocalDNSRecord{Domain: "git.lingyu.org.cn", IPs: []string{"10.10.10.107"}, Note: "Gitea"}},
		{LocalDNSRecord{Domain: "例子.中国", IPs: []string{"::ffff:10.0.0.1"}},
			LocalDNSRecord{Domain: "xn--fsqu00a.xn--fiqs8s", IPs: []string{"10.0.0.1"}}},
		{LocalDNSRecord{Domain: "*.Home.Example.com", IPs: []string{"192.168.1.20", "192.168.1.21", "192.168.1.20"}},
			LocalDNSRecord{Domain: "*.home.example.com", IPs: []string{"192.168.1.20", "192.168.1.21"}}},
		{LocalDNSRecord{Domain: ".a.example.com", IPs: []string{"100.64.0.1"}},
			LocalDNSRecord{Domain: "*.a.example.com", IPs: []string{"100.64.0.1"}}},
		{LocalDNSRecord{Domain: "+.b.example.com", IPs: []string{"8.8.8.8"}},
			LocalDNSRecord{Domain: "*.b.example.com", IPs: []string{"8.8.8.8"}}},
		{LocalDNSRecord{Domain: "nas.home", IPs: []string{"192.168.1.2", "192.168.1.3", "192.168.1.4", "192.168.1.5"}},
			LocalDNSRecord{Domain: "nas.home", IPs: []string{"192.168.1.2", "192.168.1.3", "192.168.1.4", "192.168.1.5"}}},
		{LocalDNSRecord{Domain: "a-b.x1.lan", IPs: []string{"10.0.0.1"}, Note: strings.Repeat("字", MaxLocalDNSNote)},
			LocalDNSRecord{Domain: "a-b.x1.lan", IPs: []string{"10.0.0.1"}, Note: strings.Repeat("字", MaxLocalDNSNote)}},
	}
	for _, c := range cases {
		got, p := NormalizeLocalDNS([]LocalDNSRecord{c.in})
		if len(p) > 0 || len(got) != 1 || !reflect.DeepEqual(got[0], c.want) {
			t.Errorf("%+v: got %+v %v, want %+v", c.in, got, p, c.want)
		}
	}
	// exact + wildcard of the same base are different records; blank rows
	// are dropped without a problem.
	got, p := NormalizeLocalDNS([]LocalDNSRecord{
		{Domain: "example.com", IPs: []string{"10.0.0.1"}},
		{Domain: " ", IPs: []string{" "}},
		{Domain: "*.example.com", IPs: []string{"10.0.0.2"}},
	})
	if len(p) > 0 || len(got) != 2 || got[0].Domain != "example.com" || got[1].Domain != "*.example.com" || !got[1].Wildcard() || got[1].Base() != "example.com" {
		t.Fatalf("got %+v %v", got, p)
	}
	if got, p := NormalizeLocalDNS(nil); got == nil || len(got) != 0 || len(p) != 0 {
		t.Fatalf("nil → %#v %v", got, p)
	}
}

func TestNormalizeLocalDNSProblems(t *testing.T) {
	r := func(d string, ips ...string) LocalDNSRecord { return LocalDNSRecord{Domain: d, IPs: ips} }
	cases := []struct {
		in   []LocalDNSRecord
		want string
	}{
		{[]LocalDNSRecord{r("bad_name.com", "10.0.0.1")}, "本地解析第 1 条：域名「bad_name.com」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r("ok.lan", "10.0.0.1"), r("-a.com", "10.0.0.1")}, "本地解析第 2 条：域名「-a.com」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r("a-.com", "10.0.0.1")}, "本地解析第 1 条：域名「a-.com」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r("a.123", "10.0.0.1")}, "本地解析第 1 条：域名「a.123」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r("a.99999999999999999999", "10.0.0.1")}, "本地解析第 1 条：域名「a.99999999999999999999」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r(strings.Repeat("a.", 126)+"com", "10.0.0.1")}, "本地解析第 1 条：域名「" + strings.Repeat("a.", 126) + "com」无效（例如 nas.home 或 git.example.com）"},
		{[]LocalDNSRecord{r("10.10.10.107", "10.10.10.107")}, "本地解析第 1 条：左边填域名，IP 填右边"},
		{[]LocalDNSRecord{r("nas", "10.0.0.1")}, "本地解析第 1 条：域名「nas」至少要有两段（例如 nas.home），通配只能写成 *.example.com"},
		{[]LocalDNSRecord{r("*.com", "10.0.0.1")}, "本地解析第 1 条：域名「*.com」至少要有两段（例如 nas.home），通配只能写成 *.example.com"},
		{[]LocalDNSRecord{r("a.*.com", "10.0.0.1")}, "本地解析第 1 条：通配只能写在最前面，例如 *.example.com"},
		{[]LocalDNSRecord{r("*example.com", "10.0.0.1")}, "本地解析第 1 条：通配只能写在最前面，例如 *.example.com"},
		{[]LocalDNSRecord{r("", "10.0.0.1")}, "本地解析第 1 条：还没填域名"},
		{[]LocalDNSRecord{r("Nas.Home")}, "本地解析「Nas.Home」至少要填一个 IP"},
		{[]LocalDNSRecord{r("nas.home", "10.0.0.x")}, "本地解析「nas.home」：IP「10.0.0.x」无效（例如 192.168.1.10）"},
		{[]LocalDNSRecord{r("nas.home", "10.0.0.0/24")}, "本地解析「nas.home」：「10.0.0.0/24」是网段，这里只能填一个 IP"},
		{[]LocalDNSRecord{r("nas.home", "fd00::20")}, "本地解析「nas.home」：暂时只支持 IPv4 地址（例如 192.168.1.10）"},
		{[]LocalDNSRecord{r("nas.home", "127.0.0.1")}, "本地解析「nas.home」：127.0.0.1 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "0.0.0.0")}, "本地解析「nas.home」：0.0.0.0 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "224.0.0.1")}, "本地解析「nas.home」：224.0.0.1 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "169.254.1.1")}, "本地解析「nas.home」：169.254.1.1 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "255.255.255.255")}, "本地解析「nas.home」：255.255.255.255 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "240.0.0.1")}, "本地解析「nas.home」：240.0.0.1 不能用（填局域网里那台机器的 IP）"},
		{[]LocalDNSRecord{r("nas.home", "10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4", "10.0.0.5")}, "本地解析「nas.home」最多填 4 个 IP"},
		{[]LocalDNSRecord{r("printer.local", "10.0.0.1")}, "本地解析「printer.local」：.local 结尾的域名苹果设备不会来这里查，换成 .home 或 .lan"},
		{[]LocalDNSRecord{r("*.local", "10.0.0.1")}, "本地解析「*.local」：.local 结尾的域名苹果设备不会来这里查，换成 .home 或 .lan"},
		{[]LocalDNSRecord{r("a.example.com", "10.0.0.1"), r("b.example.com", "10.0.0.2"), r("A.Example.com.", "10.0.0.3")}, "本地解析第 1、3 条都是「A.Example.com.」，删掉一条"},
		{[]LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}, Note: strings.Repeat("x", MaxLocalDNSNote+1)}}, "本地解析「nas.home」：备注最多 200 个字"},
		{[]LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}, Note: "a\nb"}}, "本地解析「nas.home」：备注不能换行"},
		{[]LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}, Note: "a\u0085b"}}, "本地解析「nas.home」：备注不能换行"},
		{[]LocalDNSRecord{{Domain: "nas.home", IPs: []string{"10.0.0.1"}, Note: "a\u2028b"}}, "本地解析「nas.home」：备注不能换行"},
	}
	for _, c := range cases {
		_, p := NormalizeLocalDNS(c.in)
		if !slices.Contains(p, c.want) {
			t.Errorf("%+v: problems %q, want %q", c.in, p, c.want)
		}
	}
	// Too many records: one problem, checked before the loop.
	many := make([]LocalDNSRecord, MaxLocalDNS+1)
	for i := range many {
		many[i] = r(fmt.Sprintf("h%d.lan", i), "10.0.0.1")
	}
	if _, p := NormalizeLocalDNS(many); len(p) != 1 || p[0] != "本地解析最多 200 条" {
		t.Fatalf("201 records: %q", p)
	}
	if _, p := NormalizeLocalDNS(many[:MaxLocalDNS]); len(p) != 0 {
		t.Fatalf("200 records: %q", p)
	}
}

func TestNormalizeLocalDNSIdempotent(t *testing.T) {
	in := []LocalDNSRecord{
		{Domain: "GIT.lingyu.org.cn.", IPs: []string{" 10.10.10.107 ", "::ffff:10.10.10.108"}, Note: " Gitea "},
		{Domain: "+.Home.example.com", IPs: []string{"192.168.1.20"}},
		{Domain: "例子.中国", IPs: []string{"192.168.1.30"}, Note: "IDN"},
	}
	once, p := NormalizeLocalDNS(in)
	if len(p) > 0 {
		t.Fatal(p)
	}
	twice, p := NormalizeLocalDNS(once)
	if len(p) > 0 || !reflect.DeepEqual(once, twice) {
		t.Fatalf("not idempotent: %+v → %+v %v", once, twice, p)
	}
	if in[0].Domain != "GIT.lingyu.org.cn." {
		t.Fatal("input mutated")
	}
}

func TestFillGatewayDefaultsLocalDNS(t *testing.T) {
	var g GatewaySettings
	FillGatewayDefaults(&g)
	if g.LocalDNS == nil || len(g.LocalDNS) != 0 {
		t.Fatalf("LocalDNS = %#v", g.LocalDNS)
	}
	shared := []LocalDNSRecord{{Domain: "a.lan", IPs: []string{"10.0.0.1"}}, {Domain: "b.lan"}}
	g = GatewaySettings{LocalDNS: shared}
	FillGatewayDefaults(&g)
	if g.LocalDNS[1].IPs == nil || shared[1].IPs != nil {
		t.Fatalf("fill: %#v, caller's array %#v", g.LocalDNS, shared)
	}
}
