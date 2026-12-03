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
				continue
			}
		}
		b, err := bundled(tag)
		if err != nil {
			return nil, fmt.Errorf("内置名单 %s: %w", tag, err)
		}
		if err := write(p, b); err != nil {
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
	all := rule{Domain: slices.Clone(c.Own.Domain), DomainSuffix: slices.Clone(c.Own.DomainSuffix), DomainKeyword: slices.Clone(c.Own.DomainKeyword)}
	for _, g := range c.Geosite {
		r, err := s.read("geosite-" + g)
		if err != nil {
			return fmt.Errorf("geosite-%s: %w", g, err)
		}
		all.add(r)
	}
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
	if !model.BundledList(tag) {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeChanged(s.Path(tag), b); err != nil {
		return err
	}
	now := time.Now()
	_ = os.Chtimes(s.Path(tag), now, now) // checked today, even when unchanged
	for _, c := range model.Catalog {
		if slices.Contains(c.Geosite, strings.TrimPrefix(tag, "geosite-")) && strings.HasPrefix(tag, "geosite-") {
			if err := s.build(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// Updated is when the oldest community list was last confirmed current.
func (s *Store) Updated() time.Time {
	var old time.Time
	for _, tag := range model.BundledLists() {
		if fi, err := os.Stat(s.Path(tag)); err == nil && (old.IsZero() || fi.ModTime().Before(old)) {
			old = fi.ModTime()
		}
	}
	return old
}

func writeChanged(p string, b []byte) error {
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return write(p, b)
}

func write(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
