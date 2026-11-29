package compiler

import (
	"strings"
	"testing"

	"switchyard/internal/model"
)

func TestValidateMatchRejectsControlChars(t *testing.T) {
	for _, m := range []model.RuleMatch{
		{Domain: []string{"a.com\n[dns]"}},
		{DomainSuffix: []string{"a.com\r"}},
		{DomainKeyword: []string{"x\x00y"}},
	} {
		p := ValidateMatch(m, nil)
		if len(p) == 0 || !strings.Contains(p[0], "控制字符") {
			t.Fatalf("%+v: %v", m, p)
		}
	}
	if p := ValidateMatch(model.RuleMatch{DomainSuffix: []string{"ok.example"}}, nil); len(p) > 0 {
		t.Fatal(p)
	}
}

func TestPublicRuleSetHostExported(t *testing.T) {
	for h, want := range map[string]bool{"169.254.169.254": false, "127.0.0.1": false, "localhost": false, "::1": false, "192.168.1.1": true, "example.com": true} {
		if PublicRuleSetHost(h) != want {
			t.Fatalf("%s: want %v", h, want)
		}
	}
}
