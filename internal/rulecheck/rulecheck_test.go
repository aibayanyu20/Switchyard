package rulecheck

import (
	"testing"

	"switchyard/internal/model"
)

func e(i int, out string, m model.RuleMatch) Entry {
	return Entry{Ref: Ref{Effective: i, Layer: "device", Index: i, Label: "r", Out: out}, Match: m}
}

func TestCheck(t *testing.T) {
	sets := []model.UserRuleSet{
		{Name: "ai", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"openai.com", "claude.ai"}}}},
		{Name: "ports", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{Port: []int{443}}}},
		{Name: "remote", Kind: model.RuleSetRemote, URL: "https://x/y.srs"},
	}
	entries := []Entry{
		/*0*/ e(0, "node:1", model.RuleMatch{RuleSet: []string{"ai"}}),
		/*1*/ e(1, "direct", model.RuleMatch{DomainSuffix: []string{"chat.openai.com"}}), // shadowed, other outbound
		/*2*/ e(2, "node:1", model.RuleMatch{Domain: []string{"api.openai.com"}, DomainSuffix: []string{"x.com"}}), // partial
		/*3*/ e(3, "node:1", model.RuleMatch{RuleSet: []string{"ai"}}), // duplicate
		/*4*/ e(4, "block", model.RuleMatch{DomainKeyword: []string{"google"}}),
		/*5*/ e(5, "direct", model.RuleMatch{DomainSuffix: []string{"googleapis.com"}, Port: []int{443}}), // shadowed despite port (coverer unconditional)
		/*6*/ e(6, "direct", model.RuleMatch{DomainKeyword: []string{"google-cn"}}), // keyword ⊃ keyword
		/*7*/ e(7, "direct", model.RuleMatch{IPCIDR: []string{"10.0.0.0/8"}}),
		/*8*/ e(8, "block", model.RuleMatch{IPCIDR: []string{"10.1.0.0/16", "11.0.0.0/8"}}), // partial ip
		/*9*/ e(9, "direct", model.RuleMatch{DomainSuffix: []string{"youtube.com"}, Port: []int{80}}), // not a coverer (port)
		/*10*/ e(10, "block", model.RuleMatch{Domain: []string{"www.youtube.com"}}), // not covered
		/*11*/ e(11, "direct", model.RuleMatch{RuleSet: []string{"remote"}}), // unknown
		/*12*/ e(12, "direct", model.RuleMatch{Domain: []string{"a.example"}, Geosite: []string{"cn"}}), // geosite part: at most partial
		/*13*/ e(13, "direct", model.RuleMatch{Domain: []string{"a.example"}}), // v0.19: 12 (a.example OR geosite cn) takes it
		/*14*/ e(14, "direct", model.RuleMatch{RuleSet: []string{"ports"}}),
		/*15*/ e(15, "direct", model.RuleMatch{Invert: true, Domain: []string{"x.openai.com"}}), // inverted: v0.19 invert_broad only
	}
	got := map[int]Finding{}
	for _, f := range Check(entries, sets) {
		got[f.Rule.Effective] = f
	}
	want := map[int]string{1: "shadowed", 2: "partial", 3: "duplicate", 5: "shadowed", 6: "shadowed", 8: "partial", 13: "shadowed", 15: "invert_broad"}
	for i, k := range want {
		if got[i].Kind != k {
			t.Errorf("entry %d: %+v, want %s", i, got[i], k)
		}
	}
	for i := range got {
		if _, ok := want[i]; !ok {
			t.Errorf("unexpected finding for %d: %+v", i, got[i])
		}
	}
	if f := got[1]; f.SameOutcome || len(f.By) != 1 || f.By[0].Effective != 0 || f.Items[0] != "chat.openai.com" {
		t.Errorf("1: %+v", f)
	}
	if f := got[2]; f.Covered != 1 || f.Total != 2 || !f.SameOutcome {
		t.Errorf("2: %+v", f)
	}
	if f := got[3]; !f.SameOutcome {
		t.Errorf("3: %+v", f)
	}
	if f := got[8]; f.Covered != 1 || f.Total != 2 || f.SameOutcome {
		t.Errorf("8: %+v", f)
	}
}

// ".example.com" matches subdomains only (sing-box): it does not hide a later
// rule for example.com itself, but does hide a.example.com and ".a.example.com".
func TestSubdomainOnlySuffix(t *testing.T) {
	entries := []Entry{
		e(0, "block", model.RuleMatch{DomainSuffix: []string{".example.com"}}),
		e(1, "direct", model.RuleMatch{Domain: []string{"example.com"}}),
		e(2, "direct", model.RuleMatch{DomainSuffix: []string{"example.com"}}),
		e(3, "direct", model.RuleMatch{Domain: []string{"a.example.com"}}),
		e(4, "direct", model.RuleMatch{DomainSuffix: []string{".a.example.com"}}),
		e(5, "direct", model.RuleMatch{DomainSuffix: []string{".example.com", "x.org"}}),
	}
	got := map[int]string{}
	for _, f := range Check(entries, nil) {
		got[f.Rule.Effective] = f.Kind
	}
	if got[1] != "" || got[2] != "" || got[3] != "shadowed" || got[4] != "shadowed" || got[5] != "partial" {
		t.Fatalf("%v", got)
	}
}

// After a protocol rule the device sniffs: earlier domain coverage stops.
func TestSniffAware(t *testing.T) {
	entries := []Entry{
		e(0, "block", model.RuleMatch{DomainSuffix: []string{"a.com"}}),
		e(1, "node:1", model.RuleMatch{Protocol: []string{"bittorrent"}}),
		e(2, "direct", model.RuleMatch{Domain: []string{"x.a.com"}}),
	}
	if f := Check(entries, nil); len(f) != 1 {
		t.Fatalf("plain: %+v", f)
	}
	if f := Check(entries, nil, Options{SniffAware: true}); len(f) != 0 {
		t.Fatalf("sniff aware: %+v", f)
	}
}

func kinds(fs []Finding) map[int][]string {
	out := map[int][]string{}
	for _, f := range fs {
		out[f.Rule.Effective] = append(out[f.Rule.Effective], f.Kind)
	}
	return out
}

// v0.19 A3: geosite / geoip / online rule sets cover by exact name.
func TestSetNames(t *testing.T) {
	sets := []model.UserRuleSet{{Name: "remote", Kind: model.RuleSetRemote, URL: "https://x/y.srs"}}
	entries := []Entry{
		e(0, "direct", model.RuleMatch{Geosite: []string{"cn"}}),
		e(1, "node:1", model.RuleMatch{Geosite: []string{"cn", "google"}}), // partial, different outcome
		e(2, "direct", model.RuleMatch{GeoIP: []string{"cn"}}),
		e(3, "node:1", model.RuleMatch{GeoIP: []string{"cn"}, Domain: []string{"x.cn"}}), // partial
		e(4, "direct", model.RuleMatch{RuleSet: []string{"remote"}}),                     // first: fine
		e(5, "direct", model.RuleMatch{RuleSet: []string{"remote"}}),                     // duplicate
		e(6, "direct", model.RuleMatch{Geosite: []string{"geolocation-cn"}}),             // other name: fine
		e(7, "block", model.RuleMatch{IPIsPrivate: true}),
		e(8, "direct", model.RuleMatch{IPIsPrivate: true, Port: []int{80}}), // shadowed (coverer unconditional)
	}
	got := map[int]Finding{}
	for _, f := range Check(entries, sets) {
		got[f.Rule.Effective] = f
	}
	if got[1].Kind != "partial" || got[1].SameOutcome || got[1].Items[0] != "geosite:cn" {
		t.Errorf("1: %+v", got[1])
	}
	if got[3].Kind != "partial" || got[3].SameOutcome || got[3].Covered != 1 {
		t.Errorf("3: %+v", got[3])
	}
	if got[5].Kind != "duplicate" || !got[5].SameOutcome {
		t.Errorf("5: %+v", got[5])
	}
	if got[8].Kind != "shadowed" {
		t.Errorf("8: %+v", got[8])
	}
	for _, i := range []int{0, 2, 4, 6, 7} {
		if f, ok := got[i]; ok {
			t.Errorf("%d: unexpected %+v", i, f)
		}
	}
}

// v0.19 A5: an OR of plain children is the union of their entries.
func TestLogicalOr(t *testing.T) {
	or := func(ms ...model.RuleMatch) model.RuleMatch {
		return model.RuleMatch{Logical: &model.LogicalMatch{Mode: model.LogicalOr, Rules: ms}}
	}
	and := model.RuleMatch{Logical: &model.LogicalMatch{Mode: model.LogicalAnd, Rules: []model.RuleMatch{
		{DomainSuffix: []string{"a.com"}}, {Port: []int{443}}}}}
	entries := []Entry{
		e(0, "node:1", or(model.RuleMatch{DomainSuffix: []string{"a.com"}}, model.RuleMatch{Domain: []string{"b.com"}})),
		e(1, "direct", model.RuleMatch{Domain: []string{"x.a.com"}}),                                               // shadowed by the OR
		e(2, "direct", or(model.RuleMatch{Domain: []string{"b.com"}}, model.RuleMatch{Domain: []string{"c.com"}})), // partial
		e(3, "block", and),
		e(4, "direct", model.RuleMatch{Domain: []string{"q.a.com"}}), // AND never covers... but 0 does
		e(5, "direct", model.RuleMatch{Domain: []string{"zz.org"}}),
	}
	k := kinds(Check(entries, nil))
	if k[1][0] != "shadowed" || k[2][0] != "partial" || k[4][0] != "shadowed" || k[3] != nil || k[5] != nil || k[0] != nil {
		t.Fatalf("%v", k)
	}
	// an AND rule never covers
	k = kinds(Check([]Entry{e(0, "block", and), e(1, "direct", model.RuleMatch{Domain: []string{"q.a.com"}})}, nil))
	if len(k) != 0 {
		t.Fatalf("and: %v", k)
	}
}

func TestCatchall(t *testing.T) {
	later := e(1, "direct", model.RuleMatch{Domain: []string{"a.com"}})
	cases := []struct {
		name string
		m    model.RuleMatch
		o    Options
		want string // Items[0] of the catchall finding, "" = none
	}{
		{"all ports", model.RuleMatch{PortRange: []string{"1:65535"}}, Options{}, "all"},
		{"split ports", model.RuleMatch{PortRange: []string{":1000", "1001:"}}, Options{}, "all"},
		{"ports with a hole", model.RuleMatch{PortRange: []string{":1000", "1002:"}}, Options{}, ""},
		{"tcp", model.RuleMatch{Network: "tcp"}, Options{}, "tcp"},
		{"udp all ports", model.RuleMatch{Network: "udp", PortRange: []string{"1:65535"}}, Options{}, "udp"},
		{"icmp", model.RuleMatch{Network: "icmp"}, Options{}, ""},
		{"udp 443", model.RuleMatch{Network: "udp", Port: []int{443}}, Options{}, ""},
		{"regex .*", model.RuleMatch{DomainRegex: []string{".*"}}, Options{}, "all"},
		{"regex anchored", model.RuleMatch{DomainRegex: []string{`^ads\.`}}, Options{}, ""},
		{"regex empty alt", model.RuleMatch{DomainRegex: []string{`^$`}}, Options{}, ""},
		{"0/0 gateway", model.RuleMatch{IPCIDR: []string{"0.0.0.0/0", "::/0"}}, Options{Gateway: true}, "all"},
		{"0/0 v4 only", model.RuleMatch{IPCIDR: []string{"0.0.0.0/0"}}, Options{Gateway: true}, ""},
		{"0/0 proxy", model.RuleMatch{IPCIDR: []string{"0.0.0.0/0", "::/0"}}, Options{Proxy: true, Gateway: true}, ""},
		{"inverted", model.RuleMatch{Network: "tcp", Invert: true}, Options{}, ""},
		{"source", model.RuleMatch{PortRange: []string{"1:65535"}, SourceIPCIDR: []string{"10.0.0.0/8"}}, Options{}, ""},
		{"plain domain", model.RuleMatch{DomainSuffix: []string{"x.com"}}, Options{}, ""},
	}
	for _, c := range cases {
		fs := Check([]Entry{e(0, "node:1", c.m), later}, nil, c.o)
		got := ""
		for _, f := range fs {
			if f.Kind == KindCatchall {
				got = f.Items[0]
				if f.Covered != 1 || len(f.Later) != 1 {
					t.Errorf("%s: %+v", c.name, f)
				}
			}
		}
		if got != c.want {
			t.Errorf("%s: got %q want %q (%+v)", c.name, got, c.want, fs)
		}
	}
	// a full catch-all ends the check: the duplicate after it is not reported
	fs := Check([]Entry{e(0, "node:1", model.RuleMatch{PortRange: []string{"1:65535"}}), later, later}, nil)
	if len(fs) != 1 || fs[0].Kind != KindCatchall || fs[0].Covered != 2 {
		t.Fatalf("%+v", fs)
	}
	// last rule, same exit as the default: harmless
	fs = Check([]Entry{later, e(1, "node:1", model.RuleMatch{PortRange: []string{"1:65535"}})}, nil, Options{Default: "node:1"})
	if len(fs) != 1 || !fs[0].SameOutcome || fs[0].Covered != 0 {
		t.Fatalf("last: %+v", fs)
	}
}

func TestIPOnlyProxy(t *testing.T) {
	entries := []Entry{
		e(0, "direct", model.RuleMatch{GeoIP: []string{"cn"}}),
		e(1, "direct", model.RuleMatch{IPIsPrivate: true}),
		e(2, "node:1", model.RuleMatch{IPCIDR: []string{"91.108.0.0/16"}, Port: []int{443}}),
		e(3, "direct", model.RuleMatch{Geosite: []string{"cn"}, GeoIP: []string{"cn"}}), // has a domain part: fine
		e(4, "direct", model.RuleMatch{Invert: true, GeoIP: []string{"cn"}}),            // inverted: not this kind
	}
	fs := Check(entries, nil, Options{Proxy: true, Default: "node:1"})
	got := map[int]Finding{}
	for _, f := range fs {
		if f.Kind == KindIPOnlyProxy {
			got[f.Rule.Effective] = f
		}
	}
	if len(got) != 3 || got[0].SameOutcome || got[0].Next != "node:1" || !got[2].SameOutcome {
		t.Fatalf("%+v", got)
	}
	// gateway only: nothing of this kind
	for _, f := range Check(entries, nil, Options{Gateway: true, Default: "node:1"}) {
		if f.Kind == KindIPOnlyProxy {
			t.Fatalf("gateway: %+v", f)
		}
	}
}

func TestIPBeforeDomain(t *testing.T) {
	entries := []Entry{
		e(0, "direct", model.RuleMatch{IPIsPrivate: true}),                    // private: not wide
		e(1, "direct", model.RuleMatch{GeoIP: []string{"cn"}}),                // wide
		e(2, "node:1", model.RuleMatch{DomainSuffix: []string{"openai.com"}}), // affected
		e(3, "direct", model.RuleMatch{Geosite: []string{"cn"}}),              // same exit: not affected
		e(4, "node:1", model.RuleMatch{IPCIDR: []string{"1.1.1.1/32"}}),       // narrow
		e(5, "block", model.RuleMatch{Domain: []string{"ads.x.com"}}),
	}
	var fs []Finding
	for _, f := range Check(entries, nil, Options{Gateway: true}) {
		if f.Kind == KindIPBeforeDomain {
			fs = append(fs, f)
		}
	}
	if len(fs) != 1 || fs[0].Rule.Effective != 1 || fs[0].Covered != 1 || fs[0].Later[0].Effective != 2 { // the block rule (5) is left out
		t.Fatalf("%+v", fs)
	}
	for _, f := range Check(entries, nil, Options{Proxy: true}) {
		if f.Kind == KindIPBeforeDomain {
			t.Fatalf("proxy: %+v", f)
		}
	}
}

// A plain, typical list produces no v0.19 findings at all.
func TestNoFalsePositives(t *testing.T) {
	entries := []Entry{
		e(0, "block", model.RuleMatch{Geosite: []string{"category-ads-all"}}),
		e(1, "direct", model.RuleMatch{Geosite: []string{"cn"}}),
		e(2, "node:1", model.RuleMatch{DomainSuffix: []string{"openai.com", "anthropic.com"}}),
		e(3, "block", model.RuleMatch{Network: "udp", Port: []int{443}}),
		e(4, "direct", model.RuleMatch{Domain: []string{"example.com"}, Port: []int{80, 443}}),
	}
	if fs := Check(entries, nil, Options{Proxy: true, Gateway: true, Default: "node:1"}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
}

func TestCovers(t *testing.T) {
	got := Covers(model.RuleMatch{DomainSuffix: []string{"google.com"}, Geosite: []string{"cn"}},
		model.RuleMatch{Domain: []string{"www.google.com"}, Geosite: []string{"cn", "x"}, DomainSuffix: []string{"y.org"}}, nil)
	if len(got) != 2 || got[0] != "www.google.com" || got[1] != "geosite:cn" {
		t.Fatalf("%v", got)
	}
	if got := Covers(model.RuleMatch{DomainSuffix: []string{"google.com"}, Port: []int{443}}, model.RuleMatch{Domain: []string{"google.com"}}, nil); got != nil {
		t.Fatalf("not pure: %v", got)
	}
}
