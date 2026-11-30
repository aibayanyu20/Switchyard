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
		/*13*/ e(13, "direct", model.RuleMatch{Domain: []string{"a.example"}}), // not covered (12 is not pure)
		/*14*/ e(14, "direct", model.RuleMatch{RuleSet: []string{"ports"}}),
		/*15*/ e(15, "direct", model.RuleMatch{Invert: true, Domain: []string{"x.openai.com"}}), // inverted: skipped
	}
	got := map[int]Finding{}
	for _, f := range Check(entries, sets) {
		got[f.Rule.Effective] = f
	}
	want := map[int]string{1: "shadowed", 2: "partial", 3: "duplicate", 5: "shadowed", 6: "shadowed", 8: "partial"}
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
