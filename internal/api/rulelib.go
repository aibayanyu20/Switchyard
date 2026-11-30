package api

import (
	"net/http"

	"switchyard/internal/model"
)

// libraryEntry is a RuleLibrary set plus whether Settings.RuleSets has a
// set of that name (installed; it may have been edited since).
type libraryEntry struct {
	model.LibraryRuleSet
	Installed bool `json:"installed"`
}

// handleRuleLibrary (v0.11 规则库): GET /api/rule-library → {sets, version}.
// Adding a set back is an ordinary PUT /api/settings ruleSets change.
func (s *Server) handleRuleLibrary(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := make([]libraryEntry, 0, len(model.RuleLibrary))
	for _, ls := range model.RuleLibrary {
		_, ok := st.RuleSetByName(ls.Name)
		out = append(out, libraryEntry{LibraryRuleSet: ls, Installed: ok})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sets": out, "version": model.RuleLibraryVersion()})
}
