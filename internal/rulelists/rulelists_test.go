package rulelists

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"switchyard/internal/model"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "lists"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Every own entry belongs to one category, is not already in a community
// list of it, and is reached: no earlier category takes it. Only plain
// entries are allowed (the phone list formats drop anything else).
func TestCatalogEntries(t *testing.T) {
	s := open(t)
	ms := &matchers{s: s, cache: map[string]*matcher{}}
	owner := map[string]string{}
	names := map[string]bool{}
	for i, c := range model.Catalog {
		if names[c.Name] || !strings.HasPrefix(c.Name, model.CatalogPrefix) || len(c.Name) > 32 || c.Label == "" || c.Desc == "" || len(c.Geosite) == 0 {
			t.Errorf("%s: incomplete", c.Name)
		}
		names[c.Name] = true
		plain := c.Own
		plain.Domain, plain.DomainSuffix, plain.DomainKeyword = nil, nil, nil
		if !plain.IsEmpty() {
			t.Errorf("%s: only domain, domainSuffix and domainKeyword are allowed", c.Name)
		}
		for _, d := range append(append([]string{}, c.Own.Domain...), c.Own.DomainSuffix...) {
			if o := owner[d]; o != "" {
				t.Errorf("%s is in %s and %s", d, o, c.Name)
			}
			owner[d] = c.Name
			if slices.Contains(c.Own.DomainSuffix, d) {
				d = "sub." + d
			}
			for _, e := range model.Catalog[:i] {
				if ms.tag(CategoryTag(e.Name)).hit(d) {
					t.Errorf("%s: %s is already taken by %s", c.Name, d, e.Name)
				}
			}
		}
	}
	if ms.err != nil {
		t.Fatal(ms.err)
	}
}

func TestOpenKeepsNewerCopies(t *testing.T) {
	s := open(t)
	p := s.Path("geosite-github")
	newer := `{"version":3,"rules":[{"domain_suffix":["a.test","b.test"]}]}`
	if err := os.WriteFile(p, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	// refreshed after the build: kept, and the category follows it
	if _, err := Open(s.Dir()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != newer {
		t.Fatal("a refreshed copy was overwritten")
	}
	if l, n, err := s.Entries("builtin-dev", "a.test", 10); err != nil || n != 1 || l[0] != "a.test" {
		t.Fatalf("category not rebuilt: %v %d %v", l, n, err)
	}
	// older than the bundle, or broken: replaced
	old := BundleDate().Add(-time.Hour)
	_ = os.Chtimes(p, old, old)
	if _, err := Open(s.Dir()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); Count(b) < 10 {
		t.Fatal("an outdated copy was kept")
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(s.Dir()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); Count(b) < 10 {
		t.Fatal("a broken copy was kept")
	}
}

func TestReplace(t *testing.T) {
	s := open(t)
	b, _ := os.ReadFile(s.Path("geosite-github"))
	r, _ := parse(b)
	for _, bad := range []string{`not json`, `{"version":3,"rules":[]}`, `{"version":3,"rules":[{"domain_suffix":["only.test"]}]}`,
		`{"version":3,"rules":[{"domain_suffix":["x.test"],"port":443}]}`} {
		if err := s.Replace("geosite-github", []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if err := s.Replace("geosite-unknown", b); err == nil {
		t.Error("accepted an unknown list")
	}
	r.DomainSuffix = append(r.DomainSuffix, "new-github.test")
	if err := s.Replace("geosite-github", encode(r)); err != nil {
		t.Fatal(err)
	}
	if _, n, _ := s.Entries("builtin-dev", "new-github.test", 10); n != 1 {
		t.Fatal("category not rebuilt")
	}
}

func set(target string, names ...string) Item {
	return Item{Enabled: true, Match: model.RuleMatch{RuleSet: names}, Target: target}
}

func TestConvert(t *testing.T) {
	old := []Item{
		{Enabled: true, Match: model.RuleMatch{Domain: []string{"mine.test"}}, Target: "node:9"},
		set("proxy", "lib-apple-proxy", "lib-proxy-key", "lib-proxy", "lib-telegram", "lib-google-cn"),
		set("group:1", "lib-ai", "my-ai"),
		set("direct", "lib-lan", "lib-direct-custom", "lib-apple-direct", "lib-cn-direct", "lib-cn-tld"),
		set("block", "lib-ads"),
		{Enabled: true, Match: model.RuleMatch{Invert: true, RuleSet: []string{"lib-ai"}}, Target: "x"},
		{Enabled: true, Match: model.RuleMatch{Domain: []string{"last.test"}}, Target: "direct"},
	}
	got, skipped, ok := Convert(old)
	if !ok || len(skipped) != 1 || skipped[0] != 5 {
		t.Fatalf("%v %v", ok, skipped)
	}
	var lines []string
	for _, r := range got {
		n := strings.Join(append(append([]string{}, r.Match.RuleSet...), r.Match.Domain...), "+")
		if len(r.Match.GeoIP) > 0 {
			n = "geoip:" + r.Match.GeoIP[0]
		}
		if r.Match.Invert {
			n = "!" + n
		}
		lines = append(lines, n+">"+r.Target)
	}
	want := "mine.test>node:9 my-ai>group:1 lib-direct-custom>direct " +
		"builtin-lan>direct builtin-ai>group:1 builtin-ai-support>group:1 builtin-ads>block builtin-streaming>proxy builtin-google>group:1 " +
		"builtin-cn>direct builtin-finance>proxy builtin-social>proxy builtin-dev>proxy builtin-microsoft>proxy builtin-apple>direct builtin-games>proxy " +
		"!lib-ai>x last.test>direct geoip:cn>direct"
	if g := strings.Join(lines, " "); g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}

	if _, _, ok := Convert(old[:1]); ok {
		t.Error("converted a list without old sets")
	}
	// only AI was used: nothing else is added
	got, _, _ = Convert([]Item{set("node:1", "lib-ai")})
	if len(got) != 2 || got[0].Category != "builtin-ai" || got[1].Category != "builtin-ai-support" {
		t.Errorf("%+v", got)
	}
}

func TestCompare(t *testing.T) {
	s := open(t)
	sets := []model.UserRuleSet{
		{Name: "lib-proxy-key", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainKeyword: []string{"google"}}}},
		{Name: "lib-ai", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"openai.com", "bing.com"}}}},
		{Name: "lib-proxy", Kind: model.RuleSetInline, Rules: []model.RuleMatch{{DomainSuffix: []string{"github.com"}}}},
	}
	old := []Item{set("proxy", "lib-proxy-key"), set("ai", "lib-ai"), set("proxy", "lib-proxy")}
	conv, _, _ := Convert(old)
	changes, checked, err := s.Compare(old, conv, "proxy", sets)
	if err != nil || checked < 5000 {
		t.Fatalf("%d %v", checked, err)
	}
	by := map[string]Change{}
	for _, c := range changes {
		by[c.Host] = c
	}
	if c := by["gemini.google.com"]; c.From != "proxy" || c.To != "ai" || c.Category != "builtin-ai" || c.Listed {
		t.Errorf("gemini: %+v", c)
	}
	if c := by["bing.com"]; c.From != "ai" || c.To != "proxy" || c.Category != "builtin-microsoft" || !c.Listed {
		t.Errorf("bing: %+v", c)
	}
	for _, h := range []string{"openai.com", "github.com"} {
		if c, ok := by[h]; ok {
			t.Errorf("%s did not change: %+v", h, c)
		}
	}
}
