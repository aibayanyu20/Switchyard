package api

import (
	"strings"
	"testing"
)

func TestImportPreviewAndSave(t *testing.T) {
	e := newAuthedEnv(t)
	type preview struct {
		Group    string           `json:"group"`
		Prefix   string           `json:"prefix"`
		Sets     []map[string]any `json:"sets"`
		Skipped  []map[string]any `json:"skipped"`
		Problems []string         `json:"problems"`
		Warnings []string         `json:"warnings"`
	}
	text := "rules:\n  - DOMAIN-SUFFIX,openai.com,专线\n  - GEOSITE,google,小小\n  - DOMAIN-SUFFIX,qq.com,DIRECT\n  - MATCH,小小\n"
	var p preview
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": text, "group": "我的 Clash"}), 200).json(t, &p)
	if p.Prefix != "c1" || len(p.Sets) != 2 || len(p.Skipped) != 2 || len(p.Problems) != 0 || len(p.Warnings) != 0 {
		t.Fatalf("%+v", p)
	}
	// save through the settings API like the UI does
	var sr struct {
		Settings map[string]any `json:"settings"`
	}
	e.mustStatus(e.do("GET", "/api/settings", nil), 200).json(t, &sr)
	sets, _ := sr.Settings["ruleSets"].([]any)
	for _, s := range p.Sets {
		sets = append(sets, s)
	}
	sr.Settings["ruleSets"] = sets
	e.mustStatus(e.do("PUT", "/api/settings", sr.Settings), 200).json(t, &sr)
	saved := sr.Settings["ruleSets"].([]any)
	last := saved[len(saved)-1].(map[string]any)
	if last["group"] != "我的 Clash" || last["origin"] != "DIRECT" || last["suggest"] != "direct" || last["order"].(float64) != 2 {
		t.Fatalf("saved %+v", last)
	}
	// the same group name again is blocked; another name gets a new prefix
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": text, "group": "我的 Clash"}), 200).json(t, &p)
	if len(p.Problems) != 1 {
		t.Fatalf("same group: %+v", p)
	}
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": text, "group": "另一组"}), 200).json(t, &p)
	if p.Prefix != "c2" || len(p.Problems) != 0 {
		t.Fatalf("second: %+v", p)
	}
	// an import that would push the settings past the save limit is blocked
	var big strings.Builder
	for i := 0; i < 20000; i++ {
		big.WriteString("DOMAIN-SUFFIX,a-very-long-domain-name-to-fill-the-settings-" + strings.Repeat("x", 10) + itoa(int64(i)) + ".example.com,PROXY\n")
	}
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": big.String()[:maxImportText-100], "group": "大"}), 200).json(t, &p)
	if len(p.Problems) == 0 || !strings.Contains(strings.Join(p.Problems, ""), "KB") {
		t.Fatalf("size: %v", p.Problems)
	}
	// errors
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": "", "group": "x"}), 400)
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": text, "group": ""}), 400)
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": "hello world", "group": "x"}), 400)
	e.mustStatus(e.do("POST", "/api/rule-sets/import/preview", map[string]any{"text": text, "group": strings.Repeat("长", 33)}), 400)
}
