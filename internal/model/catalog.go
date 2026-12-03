package model

import (
	"slices"
	"strings"
)

// RuleSetBuiltin is the Kind of a Catalog category seen as a rule set. Such
// sets exist in every installation, are read-only and are never stored in
// Settings.RuleSets.
const RuleSetBuiltin = "builtin"

// CatalogPrefix starts every category name; user rule sets cannot use it.
const CatalogPrefix = "builtin-"

// CatalogIPSuffix marks the IP half of a category (see CatalogSet.IPCIDR).
const CatalogIPSuffix = "-ip"

// CatalogSet is one category of Catalog.
type CatalogSet struct {
	Name    string   // "builtin-ai"
	Label   string   // "AI 服务"
	Desc    string   // one sentence for beginners
	Suggest string   // direct | proxy | block | ai (= proxy, better a fixed exit)
	Geosite []string // bundled geosite lists
	Lists   []string // bundled lists from elsewhere (keys of ListSources)
	Own     RuleMatch
	// Except (geosite lists) and Drop (domains, with their subdomains) are
	// taken out of Geosite and Lists, never out of Own.
	Except []string
	Drop   []string
	// Optional categories are for people who need them: adding the whole
	// library leaves their rule switched off.
	Optional bool
	// Large categories are left out of the Shadowrocket and Quantumult X
	// output: iOS gives those apps little memory.
	Large bool
	// IPCIDR are the category's IP ranges. They are compiled as a rule set
	// of their own that DNS rules never reference: a destination IP in a DNS
	// rule makes sing-box ask that rule's DNS server for every domain first.
	IPCIDR []string
}

// CatalogByName returns the category with that name.
func CatalogByName(name string) (CatalogSet, bool) {
	if strings.HasPrefix(name, CatalogPrefix) {
		for _, c := range Catalog {
			if c.Name == name {
				return c, true
			}
		}
	}
	return CatalogSet{}, false
}

// RuleSet is the category as a (read-only) rule set.
func (c CatalogSet) RuleSet() UserRuleSet {
	s := c.Suggest
	if s == "ai" {
		s = "proxy"
	}
	return UserRuleSet{Name: c.Name, Label: c.Label, Kind: RuleSetBuiltin, Note: c.Desc, Suggest: s}
}

// CatalogGeoIP are the bundled geoip lists.
var CatalogGeoIP = []string{"cn"}

// ListSource is a bundled list that is not a SagerNet .srs file.
type ListSource struct {
	URL    string
	Format string // "dnsmasq": server=/example.com/1.2.3.4
	Credit string // shown as the list's name
}

// Tags are the bundled lists category c is made of; filters those it only
// subtracts.
func (c CatalogSet) Tags() (from, filters []string) {
	for _, g := range c.Geosite {
		from = append(from, "geosite-"+g)
	}
	from = append(from, c.Lists...)
	for _, g := range c.Except {
		filters = append(filters, "geosite-"+g)
	}
	return from, filters
}

// Uses reports whether the content of c depends on the bundled list tag.
func (c CatalogSet) Uses(tag string) bool {
	from, filters := c.Tags()
	return slices.Contains(from, tag) || slices.Contains(filters, tag)
}

// bundledLists: true = rules may reference the list itself, false = it only
// feeds the categories.
var bundledLists = func() map[string]bool {
	out := map[string]bool{}
	for _, c := range Catalog {
		_, filters := c.Tags()
		for _, t := range append(filters, c.Lists...) {
			out[t] = false
		}
	}
	for _, c := range Catalog {
		for _, g := range c.Geosite {
			out["geosite-"+g] = true
		}
	}
	for _, g := range CatalogGeoIP {
		out["geoip-"+g] = true
	}
	return out
}()

// BundledList reports whether the list ("geosite-cn", "geoip-cn") ships with
// the program and rules can use the copy on this machine.
func BundledList(tag string) bool { return bundledLists[tag] }

// StoredList reports whether the list ships with the program at all.
func StoredList(tag string) bool {
	_, ok := bundledLists[tag]
	return ok
}

// BundledLists returns every list tag that ships with the program (unordered).
func BundledLists() []string {
	out := make([]string, 0, len(bundledLists))
	for t := range bundledLists {
		out = append(out, t)
	}
	return out
}
