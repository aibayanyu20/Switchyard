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
		if names[c.Name] || !strings.HasPrefix(c.Name, model.CatalogPrefix) || len(c.Name) > 32 || c.Label == "" || c.Desc == "" || len(c.Geosite)+len(c.Lists) == 0 && c.Own.IsEmpty() {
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
	// (what a power cut can leave: the files are not synced)
	for _, broken := range []string{"{", "", string(make([]byte, 4096))} {
		for _, f := range []string{p, s.Path(CategoryTag("builtin-dev"))} {
			if err := os.WriteFile(f, []byte(broken), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Open(s.Dir()); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{p, s.Path(CategoryTag("builtin-dev"))} {
			if b, _ := os.ReadFile(f); Count(b) < 10 {
				t.Fatalf("a broken copy of %s was kept", f)
			}
		}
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

func TestFromDnsmasq(t *testing.T) {
	b, err := FromDnsmasq([]byte("# x\nserver=/top/114.114.114.114\nserver=/xn--fiqs8s/1.1.1.1\r\nserver=/A.Example.com/1.1.1.1\n\nserver=/bad name.com/1\naddress=/no.com/1\nserver=/cut.com\n"))
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := parse(b); len(r.DomainSuffix) != 1 || r.DomainSuffix[0] != "a.example.com" || r.count() != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := FromDnsmasq([]byte("<html>")); err == nil {
		t.Fatal("accepted a page")
	}
}

// Left-out sites are gone from the category, whatever form the list has them in.
func TestCatalogLeftOut(t *testing.T) {
	s := open(t)
	ms := &matchers{s: s, cache: map[string]*matcher{}}
	for _, c := range model.Catalog {
		for _, d := range c.Drop {
			if ms.tag(CategoryTag(c.Name)).hit(d) {
				t.Errorf("%s still has %s", c.Name, d)
			}
		}
	}
	// iCloud sync is in the developer list too, which comes first
	if !ms.tag(CategoryTag("builtin-apple")).hit("api.apple-cloudkit.com") {
		t.Error("builtin-apple lost iCloud sync")
	}
	more := ms.tag(CategoryTag("builtin-cn-more"))
	foreign, err := s.read("geosite-geolocation-!cn")
	if err != nil || ms.err != nil {
		t.Fatal(err, ms.err)
	}
	for _, d := range append(foreign.Domain, foreign.DomainSuffix...) {
		if d = strings.TrimPrefix(d, "."); strings.Contains(d, ".") && more.suffix[d] {
			t.Errorf("foreign site %s", d)
		}
	}
	for d := range more.suffix {
		if !strings.Contains(strings.Trim(d, "."), ".") {
			t.Errorf("a whole top-level domain: %s", d)
		}
	}
	if len(more.suffix) < 100000 || !more.hit("www.processon.com") || more.hit("anything.top") {
		t.Errorf("%d sites", len(more.suffix))
	}
	// a filter that changes rebuilds the category
	foreign.DomainSuffix = append(foreign.DomainSuffix, "processon.com")
	if err := s.Replace("geosite-geolocation-!cn", encode(foreign)); err != nil {
		t.Fatal(err)
	}
	if _, n, _ := s.Entries("builtin-cn-more", "processon.com", 1); n != 0 {
		t.Error("not rebuilt")
	}
}

// The extra ranges are in the copy that ships, in one refreshed by an older
// version and in every new download.
func TestGeoIPExtra(t *testing.T) {
	s := open(t)
	has := func(when string) {
		t.Helper()
		if r, err := s.read("geoip-cn"); err != nil || !slices.Contains(r.IPCIDR, "8.136.0.0/13") {
			t.Fatalf("%s: missing (%v)", when, err)
		}
	}
	has("bundled")
	plain, err := bundled("geoip-cn")
	if err != nil {
		t.Fatal(err)
	}
	at := BundleDate().Add(time.Minute)
	if err := os.WriteFile(s.Path("geoip-cn"), plain, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(s.Path("geoip-cn"), at, at)
	if s, err = Open(s.Dir()); err != nil {
		t.Fatal(err)
	}
	has("kept copy")
	if fi, _ := os.Stat(s.Path("geoip-cn")); !fi.ModTime().Equal(at) {
		t.Error("the copy looks refreshed")
	}
	if err := s.Replace("geoip-cn", plain); err != nil {
		t.Fatal(err)
	}
	has("refreshed")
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
		"builtin-cn>direct builtin-finance>proxy builtin-social>proxy builtin-dev>proxy builtin-games>proxy builtin-microsoft>proxy builtin-apple>direct " +
		"!lib-ai>x last.test>direct builtin-cn-more>direct geoip:cn>direct"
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
	// an own rule behind the old sets: kept ahead of the big China list, and
	// checked when a category takes its site
	old = []Item{set("direct", "lib-cn-direct"),
		{Enabled: true, Match: model.RuleMatch{DomainSuffix: []string{"processon.com", "baidu.com"}}, Target: "node:5"},
		{Enabled: true, Match: model.RuleMatch{GeoIP: []string{"cn"}}, Target: "direct"}}
	conv, _, _ = Convert(old)
	if len(conv) != 4 || conv[1].Target != "node:5" || conv[2].Category != "builtin-cn-more" || conv[3].Match.GeoIP == nil {
		t.Errorf("%+v", conv)
	}
	own, _, err := s.Compare(old, conv, "node:1", nil)
	moved := map[string]string{}
	for _, c := range own {
		moved[c.Host] = c.From + ">" + c.To
	}
	if err != nil || moved["baidu.com"] != "node:5>direct" || moved["processon.com"] != "" {
		t.Errorf("own rule: %q %q %v", moved["baidu.com"], moved["processon.com"], err)
	}
	for _, h := range []string{"openai.com", "github.com"} {
		if c, ok := by[h]; ok {
			t.Errorf("%s did not change: %+v", h, c)
		}
	}
}
