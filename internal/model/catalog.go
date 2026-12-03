package model

import "strings"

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
	Own     RuleMatch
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

var bundledLists = func() map[string]bool {
	out := map[string]bool{}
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
// the program.
func BundledList(tag string) bool { return bundledLists[tag] }

// BundledLists returns every bundled list tag (unordered).
func BundledLists() []string {
	out := make([]string, 0, len(bundledLists))
	for t := range bundledLists {
		out = append(out, t)
	}
	return out
}
