package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"switchyard/internal/clashimport"
	"switchyard/internal/compiler"
)

// 我的规则库 (v0.11): POST /api/rule-sets/import/preview turns a pasted
// Clash config or rule list into an ordered group of inline rule sets. It
// saves nothing: the UI appends the sets with PUT /api/settings (ruleSets),
// so they are validated and stored like any other user set.

const (
	maxImportRuleSets = 128 // compiler maxUserRuleSets
	// maxSettingsAfterImport leaves headroom under maxBodyBytes (the
	// PUT /api/settings body limit) for the other settings and JSON escaping.
	maxSettingsAfterImport = maxBodyBytes * 3 / 4
)

type importPreviewBody struct {
	Text  string `json:"text"`
	Group string `json:"group"`
}

func (s *Server) handleImportPreview(w http.ResponseWriter, r *http.Request) {
	var b importPreviewBody
	if !decodeJSON(w, r, maxImportBytes, &b) {
		return
	}
	group := strings.TrimSpace(b.Group)
	var problems []string
	switch {
	case strings.TrimSpace(b.Text) == "":
		problems = append(problems, "请粘贴 Clash 配置或规则列表")
	case len(b.Text) > maxImportText:
		problems = append(problems, "内容太长（最多 1 MB）")
	}
	if group == "" || utf8.RuneCountInString(group) > 32 || strings.ContainsAny(group, "\r\n\t") {
		problems = append(problems, "规则组名称不能为空，最多 32 个字符")
	}
	if len(problems) > 0 {
		writeProblems(w, "参数不对", problems)
		return
	}
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	taken := map[string]bool{}
	groupTaken := false
	for _, rs := range st.RuleSets {
		taken[rs.Name] = true
		if rs.Group == group {
			groupTaken = true
		}
	}
	// prefix cN not used by any existing set name
	prefix := ""
	for n := 1; n < 10000 && prefix == ""; n++ {
		p := fmt.Sprintf("c%d", n)
		used := false
		for name := range taken {
			if strings.HasPrefix(name, p+"-") {
				used = true
				break
			}
		}
		if !used {
			prefix = p
		}
	}
	rules := clashimport.Rules(b.Text)
	if len(rules) == 0 {
		writeProblems(w, "没有找到规则", []string{"没有认出任何规则：请粘贴 Clash 配置（含 rules:）或一行一条的规则，例如 DOMAIN-SUFFIX,openai.com,专线"})
		return
	}
	res := clashimport.Split(rules, group, prefix)
	var warnings []string
	if groupTaken {
		// sections and 删除整组 work by group name: two imports must not share one
		problems = append(problems, fmt.Sprintf("已经有一个叫「%s」的规则组：换个名字，或者先删除原来那组", group))
	}
	if total := len(st.RuleSets) + len(res.Sets); total > maxImportRuleSets {
		problems = append(problems, fmt.Sprintf("导入后共有 %d 个规则集，超过上限 %d：先删掉一些不用的规则集，或者分几次导入", total, maxImportRuleSets))
	}
	if p := compiler.ValidateRuleSets(res.Sets); len(p) > 0 {
		problems = append(problems, p...)
	}
	// every settings screen PUTs the whole settings (maxBodyBytes): keep
	// room so an import never makes other settings unsavable
	next := st
	next.RuleSets = append(append(next.RuleSets[:0:0], st.RuleSets...), res.Sets...)
	if b, err := json.Marshal(next); err == nil && len(b) > maxSettingsAfterImport {
		problems = append(problems, fmt.Sprintf("导入后全部设置约 %d KB，超过上限 %d KB：规则太多了，删掉一部分再导入（例如只导入需要的分组）", len(b)/1024, maxSettingsAfterImport/1024))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group":    group,
		"prefix":   prefix,
		"sets":     res.Sets,
		"skipped":  res.Skipped,
		"stats":    res.Stats,
		"problems": problems,
		"warnings": warnings,
	})
}
