package subscribe

import (
	"sort"

	"switchyard/internal/model"
)

type modelRuleMatch = model.RuleMatch

func sortStrings(s []string) { sort.Strings(s) }

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
