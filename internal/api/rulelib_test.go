package api

import (
	"testing"

	"switchyard/internal/model"
)

func TestRuleLibraryEndpoint(t *testing.T) {
	e := newAuthedEnv(t)
	var out struct {
		Version int `json:"version"`
		Sets    []struct {
			Name      string `json:"name"`
			Suggest   string `json:"suggest"`
			Order     int    `json:"order"`
			Installed bool   `json:"installed"`
		} `json:"sets"`
	}
	e.mustStatus(e.do("GET", "/api/rule-library", nil), 200).json(t, &out)
	if out.Version != model.RuleLibraryVersion() || len(out.Sets) != len(model.RuleLibrary) {
		t.Fatalf("%+v", out)
	}
	for _, s := range out.Sets {
		if !s.Installed || s.Suggest == "" || s.Order == 0 {
			t.Fatalf("%+v", s)
		}
	}
	// delete one through the settings API: it shows as not installed
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sets := sr.Settings["ruleSets"].([]any)
	sr.Settings["ruleSets"] = sets[1:]
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200)
	e.mustStatus(e.do("GET", "/api/rule-library", nil), 200).json(t, &out)
	if out.Sets[0].Installed || !out.Sets[1].Installed {
		t.Fatalf("installed flags: %+v", out.Sets[:2])
	}
}
