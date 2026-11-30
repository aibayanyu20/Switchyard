package model

// LibraryRuleSet is one entry of RuleLibrary (v0.11 规则库).
type LibraryRuleSet struct {
	// Since is the library version that added the set; the store seeds
	// every set with Since above the version it last seeded.
	Since int `json:"since"`
	// Order is the recommended position among the library sets (1 = first
	// in a rule list), Suggest the outbound kind it is meant for.
	Order   int    `json:"order"`
	Suggest string `json:"suggest"` // direct | proxy | block
	UserRuleSet
}

// RuleLibraryVersion is the highest Since in RuleLibrary.
func RuleLibraryVersion() int {
	v := 0
	for _, s := range RuleLibrary {
		v = max(v, s.Since)
	}
	return v
}

// LibraryRuleSetByName returns the library entry with that name.
func LibraryRuleSetByName(name string) (LibraryRuleSet, bool) {
	for _, s := range RuleLibrary {
		if s.Name == name {
			return s, true
		}
	}
	return LibraryRuleSet{}, false
}
