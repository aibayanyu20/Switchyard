// Package rulelists keeps the community lists of the built-in categories
// (model.Catalog) as files sing-box can read.
//
// The lists ship inside the binary, so a new category works without reaching
// GitHub: sing-box refuses to start when a remote rule set it never cached
// cannot be downloaded. At boot they are written to a directory under the
// data dir; Replace swaps in a newer copy later (sing-box reloads a changed
// local rule set by itself).
//
// Files, all in sing-box "source" format:
//
//	geosite-<n>.json, geoip-<n>.json     one community list
//	list-<n>.json                        a list from elsewhere (model.ListSources)
//	user-<category>.json                 a category: its lists + own entries
//	user-<category>-ip.json              its IP ranges, when it has any
package rulelists

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"switchyard/internal/model"
)

//go:embed data
var bundle embed.FS

const tagPrefix = "user-"

// CategoryTag is the rule-set tag (and file name) of a category.
func CategoryTag(name string) string { return tagPrefix + name }

type rule struct {
	Domain        listable `json:"domain,omitempty"`
	DomainSuffix  listable `json:"domain_suffix,omitempty"`
	DomainKeyword listable `json:"domain_keyword,omitempty"`
	DomainRegex   listable `json:"domain_regex,omitempty"`
	IPCIDR        listable `json:"ip_cidr,omitempty"`
}

func (r *rule) count() int {
	// a list often has both "x.com" and ".x.com": that is one entry
	seen := map[string]bool{}
	for _, d := range r.Domain {
		seen[d] = true
	}
	for _, d := range r.DomainSuffix {
		seen[strings.TrimPrefix(d, ".")] = true
	}
	return len(seen) + len(r.DomainKeyword) + len(r.DomainRegex) + len(r.IPCIDR)
}

func (r *rule) add(o rule) {
	r.Domain = append(r.Domain, o.Domain...)
	r.DomainSuffix = append(r.DomainSuffix, o.DomainSuffix...)
	r.DomainKeyword = append(r.DomainKeyword, o.DomainKeyword...)
	r.DomainRegex = append(r.DomainRegex, o.DomainRegex...)
	r.IPCIDR = append(r.IPCIDR, o.IPCIDR...)
}

func (r *rule) normalize() {
	for _, l := range []*listable{&r.Domain, &r.DomainSuffix, &r.DomainKeyword, &r.DomainRegex, &r.IPCIDR} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
}

// listable accepts one string or a list (sing-box prints a one-element list
// as a scalar).
type listable []string

func (l *listable) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*l = listable{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(l))
}

type source struct {
	Version int    `json:"version"`
	Rules   []rule `json:"rules"`
}

// parse reads a rule-set source into one rule. Anything but plain domain /
// IP entries is an error: silently dropping a condition would widen a list.
func parse(b []byte) (rule, error) {
	var s source
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return rule{}, fmt.Errorf("规则集内容无法解析：%w", err)
	}
	var out rule
	for _, r := range s.Rules {
		out.add(r)
	}
	out.normalize()
	return out, nil
}

func encode(r rule) []byte {
	r.normalize()
	b, _ := json.Marshal(source{Version: 3, Rules: []rule{r}})
	return b
}

// Compact normalises a rule-set source (the bundled form).
func Compact(b []byte) ([]byte, error) {
	r, err := parse(b)
	if err != nil {
		return nil, err
	}
	if r.count() == 0 {
		return nil, fmt.Errorf("规则集是空的")
	}
	return encode(r), nil
}

// FromDnsmasq converts a dnsmasq list ("server=/example.com/1.2.3.4") to a
// rule-set source. Names without a dot are left out: such a line covers a
// whole top-level domain (.top, .wang), which no list of sites may do.
func FromDnsmasq(b []byte) ([]byte, error) {
	var r rule
	for line := range strings.Lines(string(b)) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "server=/")
		if !ok {
			continue
		}
		d, _, ok := strings.Cut(rest, "/")
		d = strings.ToLower(d)
		if ok && strings.Contains(strings.Trim(d, "."), ".") && reDomain.MatchString(d) {
			r.DomainSuffix = append(r.DomainSuffix, d)
		}
	}
	if len(r.DomainSuffix) == 0 {
		return nil, fmt.Errorf("名单里没有域名")
	}
	return encode(r), nil
}

var reDomain = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)+$`)

// withExtra adds the ranges a geoip list misses (model.GeoIPExtra).
func withExtra(tag string, b []byte) ([]byte, error) {
	n, _ := strings.CutPrefix(tag, "geoip-")
	extra := model.GeoIPExtra[n]
	if n == tag || len(extra) == 0 {
		return b, nil
	}
	r, err := parse(b)
	if err != nil {
		return nil, err
	}
	r.IPCIDR = append(r.IPCIDR, extra...)
	return encode(r), nil
}

// without removes the sites of filters and drop (with their subdomains).
// Keywords and regexes stay, and those of filters are not looked at.
func (r *rule) without(filters []rule, drop []string) {
	var f rule
	for _, x := range filters {
		f.Domain = append(f.Domain, x.Domain...)
		f.DomainSuffix = append(f.DomainSuffix, x.DomainSuffix...)
	}
	f.DomainSuffix = append(f.DomainSuffix, drop...)
	m := newMatcher(f)
	hit := func(d string) bool { return m.hit(strings.ToLower(strings.TrimPrefix(d, "."))) }
	r.Domain = slices.DeleteFunc(r.Domain, hit)
	r.DomainSuffix = slices.DeleteFunc(r.DomainSuffix, hit)
}

// Count is the number of entries of a rule-set source (0 = invalid).
func Count(b []byte) int {
	r, err := parse(b)
	if err != nil {
		return 0
	}
	return r.count()
}

func bundled(tag string) ([]byte, error) {
	f, err := bundle.Open("data/" + tag + ".json.gz")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

// BundleDate is when the bundled lists were fetched.
func BundleDate() time.Time {
	b, _ := bundle.ReadFile("data/DATE")
	t, _ := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return t
}

// Store is the directory with the list files.
type Store struct {
	dir string
	mu  sync.Mutex // serialises writers; files are replaced atomically
}

// Open writes the bundled lists into dir (keeping copies refreshed after the
// program was built) and (re)builds the category files.
func Open(dir string) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: abs}
	date := BundleDate()
	for _, tag := range model.BundledLists() {
		p := s.Path(tag)
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(date) {
			if b, err := os.ReadFile(p); err == nil && Count(b) > 0 {
				// refreshed by a version that did not know the extra ranges
				if more, err := withExtra(tag, b); err == nil && !bytes.Equal(more, b) {
					if err := write(p, more, false); err != nil {
						return nil, err
					}
					_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
				}
				continue
			}
		}
		b, err := bundled(tag)
		if err == nil {
			b, err = withExtra(tag, b)
		}
		if err != nil {
			return nil, fmt.Errorf("内置名单 %s: %w", tag, err)
		}
		if err := write(p, b, false); err != nil {
			return nil, err
		}
		_ = os.Chtimes(p, date, date)
	}
	for _, c := range model.Catalog {
		if err := s.build(c); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Dir is the absolute directory of the files.
func (s *Store) Dir() string { return s.dir }

// Path is the file of a list or category tag.
func (s *Store) Path(tag string) string { return filepath.Join(s.dir, tag+".json") }

// Has reports whether tag is one of the files kept here.
func (s *Store) Has(tag string) bool {
	if model.BundledList(tag) {
		return true
	}
	n, ok := strings.CutPrefix(tag, tagPrefix)
	if !ok {
		return false
	}
	if c, ok := model.CatalogByName(strings.TrimSuffix(n, model.CatalogIPSuffix)); ok {
		return c.Name == n || len(c.IPCIDR) > 0
	}
	return false
}

func (s *Store) read(tag string) (rule, error) {
	b, err := os.ReadFile(s.Path(tag))
	if err != nil {
		return rule{}, err
	}
	return parse(b)
}

// build writes the files of category c, touching only changed ones.
func (s *Store) build(c model.CatalogSet) error {
	from, filters := c.Tags()
	load := func(tags []string) (out []rule, err error) {
		for _, t := range tags {
			r, err := s.read(t)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", t, err)
			}
			out = append(out, r)
		}
		return out, nil
	}
	lists, err := load(from)
	if err != nil {
		return err
	}
	var all rule
	for _, r := range lists {
		all.add(r)
	}
	if len(filters)+len(c.Drop) > 0 {
		fs, err := load(filters)
		if err != nil {
			return err
		}
		all.without(fs, c.Drop)
	}
	all.add(ownRule(c.Own))
	if err := writeChanged(s.Path(CategoryTag(c.Name)), encode(all)); err != nil {
		return err
	}
	if len(c.IPCIDR) == 0 {
		return nil
	}
	return writeChanged(s.Path(CategoryTag(c.Name)+model.CatalogIPSuffix), encode(rule{IPCIDR: slices.Clone(c.IPCIDR)}))
}

// Replace swaps in a newer copy of a community list (a rule-set source) and
// rebuilds the categories made from it. A copy with under half the entries
// of the bundled one is refused: a broken or wrong download must not empty a
// category.
func (s *Store) Replace(tag string, src []byte) error {
	if !model.StoredList(tag) {
		return fmt.Errorf("未知的名单 %s", tag)
	}
	b, err := Compact(src)
	if err != nil {
		return err
	}
	base, err := bundled(tag)
	if err != nil {
		return err
	}
	if n, want := Count(b), Count(base); n*2 < want {
		return fmt.Errorf("名单只有 %d 条（自带的有 %d 条），看起来不完整，没有采用", n, want)
	}
	if b, err = withExtra(tag, b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeChanged(s.Path(tag), b); err != nil {
		return err
	}
	now := time.Now()
	_ = os.Chtimes(s.Path(tag), now, now) // checked today, even when unchanged
	for _, c := range model.Catalog {
		if c.Uses(tag) {
			if err := s.build(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// Updated is when the oldest community list was last confirmed current. Lists
// with a fixed address (model.ListSources) do not count: where only they
// cannot be reached, the others would be downloaded again and again.
func (s *Store) Updated() time.Time {
	var old time.Time
	for _, tag := range model.BundledLists() {
		if _, fixed := model.ListSources[tag]; fixed {
			continue
		}
		if fi, err := os.Stat(s.Path(tag)); err == nil && (old.IsZero() || fi.ModTime().Before(old)) {
			old = fi.ModTime()
		}
	}
	return old
}

// writeChanged replaces the file p by b, unless it is that already. A file a
// power cut damaged is written again by Open.
func writeChanged(p string, b []byte) error {
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return write(p, b, false)
}

// WriteSynced is writeChanged for a file that cannot be made again without a
// download: after a power cut p is either the old or the new one.
func WriteSynced(p string, b []byte) error {
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return write(p, b, true)
}

func write(p string, b []byte, synced bool) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil && synced {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if !synced {
		return nil
	}
	if d, derr := os.Open(filepath.Dir(p)); derr == nil { // not every system can sync a directory
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
