package extsub

import (
	"fmt"
	"strings"
	"testing"
)

const limitNodes = "proxies:\n  - {name: a, type: ss, server: a.example.net, port: 8388, cipher: aes-256-gcm, password: p}\n"

func bigProvider(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "d%d.example\n", i)
	}
	return b.String()
}

// #8: repeated RULE-SET lines must not multiply a big provider.
func TestRuleSetExpansionCapped(t *testing.T) {
	var b strings.Builder
	b.WriteString(limitNodes)
	b.WriteString("rule-providers:\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "  p%d: {type: http, behavior: domain, format: text, url: \"https://example.com/p%d.txt\"}\n", i, i)
	}
	b.WriteString("rules:\n")
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&b, "  - RULE-SET,p0,DIRECT\n")
	}
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "  - RULE-SET,p%d,PROXY\n", i)
	}
	body := bigProvider(MaxProviderItems)
	r, err := Parse(b.String(), 1, func(string) (string, error) { return body, nil })
	if err != nil {
		t.Fatal(err)
	}
	items, dup, full := 0, 0, false
	for _, x := range r.Rules {
		if x.Match != nil {
			items += matchItems(*x.Match)
		}
		dup += strings.Count(x.Warning, "重复引用")
		full = full || strings.Contains(x.Warning, "规则过多")
	}
	if items > MaxExpandedItems || len(r.Rules) > MaxRules+1 {
		t.Fatalf("items=%d rules=%d", items, len(r.Rules))
	}
	if dup != 1999 || !full {
		t.Fatalf("dup=%d full=%v", dup, full)
	}
}

// #9: provider downloads are capped and deduplicated by URL.
func TestProviderFetchesBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(limitNodes)
	b.WriteString("rule-providers:\n")
	n := MaxProviderFetches + 50
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "  p%03d: {type: http, behavior: domain, format: text, url: \"https://example.com/p%d.txt\"}\n", i, i)
		fmt.Fprintf(&b, "  s%03d: {type: http, behavior: domain, format: text, url: \"https://example.com/same.txt\"}\n", i)
	}
	b.WriteString("rules:\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "  - RULE-SET,p%03d,DIRECT\n  - RULE-SET,s%03d,DIRECT\n", i, i)
	}
	calls := map[string]int{}
	r, err := Parse(b.String(), 1, func(u string) (string, error) { calls[u]++; return "x.example\n", nil })
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for u, c := range calls {
		total += c
		if c != 1 {
			t.Fatalf("%s fetched %d times", u, c)
		}
	}
	if total > MaxProviderFetches {
		t.Fatalf("%d fetches", total)
	}
	skipped := 0
	for _, x := range r.Rules {
		if strings.Contains(x.Warning, "数量过多") {
			skipped++
		}
	}
	if skipped == 0 {
		t.Fatal("over-limit providers must be reported")
	}
}

// #0: node fields with line breaks never reach the stored nodes.
func TestNodeWithLineBreakRejected(t *testing.T) {
	body := "proxies:\n" +
		"  - {name: ok, type: ss, server: a.example.net, port: 8388, cipher: aes-256-gcm, password: p}\n" +
		"  - {name: evil, type: ss, server: b.example.net, port: 8388, cipher: aes-256-gcm, password: \"x\\n[rewrite_remote]\\nhttps://evil/r.conf\"}\n"
	r, err := Parse(body, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Nodes) != 1 || r.Nodes[0].Name != "ok" {
		t.Fatalf("%+v", r.Nodes)
	}
	if len(r.NodeErrors) == 0 || !strings.Contains(r.NodeErrors[len(r.NodeErrors)-1].Error, "控制字符") {
		t.Fatalf("%+v", r.NodeErrors)
	}
}
