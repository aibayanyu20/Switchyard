package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/rulelists"
	"switchyard/internal/subscribe"
)

// 内置规则库 (v0.22): the categories of model.Catalog, their lists on disk
// and the switch from the old lib-* sets.

const (
	ruleListTTL      = 24 * time.Hour
	ruleListFirst    = 2 * time.Minute // after boot: sing-box and the network are up
	ruleListRetry    = time.Hour
	maxLibraryEntry  = 300
	maxConvertRules  = 1000
	maxConvertChange = 2000
)

func (s *Server) ruleListPath() string {
	if s.dataDir == "" {
		return filepath.Join(os.TempDir(), "switchyard-rulelists")
	}
	return filepath.Join(s.dataDir, "rulelists")
}

// ruleListDir is compiler.Input.RuleListDir.
func (s *Server) ruleListDir() string {
	if s.lists == nil {
		return s.ruleListPath() // sing-box check names the missing file
	}
	return s.lists.Dir()
}

// localRulesetSource is a bundled list or category (domains and IP ranges).
func (s *Server) localRulesetSource(name string) (subscribe.RuleSetSource, error) {
	b, err := os.ReadFile(s.lists.Path(name))
	if err != nil {
		return subscribe.RuleSetSource{}, err
	}
	src, err := subscribe.ParseRuleSetSource(b)
	if err != nil {
		return src, err
	}
	if c, ok := model.CatalogByName(strings.TrimPrefix(name, "user-")); ok && len(c.IPCIDR) > 0 {
		src.Rules = append(src.Rules, subscribe.HeadlessRule{IPCIDR: c.IPCIDR})
	}
	return src, nil
}

type libraryEntry struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Desc    string `json:"desc"`
	Suggest string `json:"suggest"` // direct | proxy | block | ai
	Order   int    `json:"order"`
	// Lists are the community lists, Count all entries, Own how many of
	// them we added.
	Lists []string `json:"lists"`
	Count int      `json:"count"`
	Own   int      `json:"own"`
	// Optional: adding the whole library leaves this one switched off.
	Optional bool `json:"optional"`
}

// handleRuleLibrary: GET /api/rule-library → {sets, updatedAt}.
func (s *Server) handleRuleLibrary(w http.ResponseWriter, r *http.Request) {
	if s.lists == nil {
		writeProblems(w, "内置规则库没有写入成功，请检查数据目录的空间和权限", nil)
		return
	}
	out := make([]libraryEntry, 0, len(model.Catalog))
	for i, c := range model.Catalog {
		_, n, err := s.lists.Entries(c.Name, "", 0)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		lists := append([]string{}, c.Geosite...)
		for _, l := range c.Lists {
			lists = append(lists, model.ListSources[l].Credit)
		}
		out = append(out, libraryEntry{Name: c.Name, Label: c.Label, Desc: c.Desc, Suggest: c.Suggest, Order: i + 1, Lists: lists, Optional: c.Optional,
			Count: n, Own: len(c.Own.Domain) + len(c.Own.DomainSuffix) + len(c.Own.DomainKeyword) + len(c.IPCIDR)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sets": out, "updatedAt": s.lists.Updated().UTC()})
}

// handleRuleLibraryEntries: GET /api/rule-library/{name}?q= → {entries, total}.
func (s *Server) handleRuleLibraryEntries(w http.ResponseWriter, r *http.Request) {
	c, ok := model.CatalogByName(r.PathValue("name"))
	if !ok || s.lists == nil {
		http.NotFound(w, r)
		return
	}
	l, n, err := s.lists.Entries(c.Name, r.URL.Query().Get("q"), maxLibraryEntry)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if l == nil {
		l = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": l, "total": n})
}

// handleRuleLibraryConvert: POST /api/rule-library/convert previews the
// switch of one rule list from the old lib-* sets to the categories. It
// changes nothing: the page puts the result into its draft.
func (s *Server) handleRuleLibraryConvert(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Rules []struct {
			Enabled bool     `json:"enabled"`
			Match   apiMatch `json:"match"`
			Target  string   `json:"target"`
		} `json:"rules"`
		Final string `json:"final"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	if len(b.Rules) > maxConvertRules {
		writeProblems(w, fmt.Sprintf("最多 %d 条规则", maxConvertRules), nil)
		return
	}
	if s.lists == nil {
		writeProblems(w, "内置规则库没有写入成功，请检查数据目录的空间和权限", nil)
		return
	}
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	old := make([]rulelists.Item, len(b.Rules))
	for i, x := range b.Rules {
		old[i] = rulelists.Item{Enabled: x.Enabled, Match: model.RuleMatch(x.Match), Target: x.Target}
	}
	conv, skipped, ok := rulelists.Convert(old)
	if !ok {
		writeProblems(w, "这些规则没有用到旧的内置规则集，不需要切换", nil)
		return
	}
	changes, checked, err := s.lists.Compare(old, conv, b.Final, st.RuleSets)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	// sites the old sets name first: those are the ones the user knows
	slices.SortStableFunc(changes, func(a, b rulelists.Change) int {
		if a.Listed != b.Listed {
			if a.Listed {
				return -1
			}
			return 1
		}
		return 0
	})
	total := len(changes)
	if total > maxConvertChange {
		changes = changes[:maxConvertChange]
	}
	if changes == nil {
		changes = []rulelists.Change{}
	}
	if skipped == nil {
		skipped = []int{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": conv, "skipped": skipped, "changes": changes, "changed": total, "checked": checked})
}

// RunRuleListRefresh keeps the community lists current: once a day each list
// is downloaded, checked and swapped in. Without GitHub the copy on disk
// (at worst the bundled one) simply stays.
func (s *Server) RunRuleListRefresh(ctx context.Context) {
	if s.lists == nil || s.sbBin == "" {
		return // .srs files cannot be read without sing-box
	}
	t := time.NewTimer(ruleListFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		next := ruleListTTL - time.Since(s.lists.Updated())
		if next <= 0 {
			next = ruleListTTL
			if n, err := s.refreshRuleLists(ctx); err != nil {
				next = ruleListRetry
				s.log.Info("rule lists: refresh", "updated", n, "err", err)
			} else {
				s.log.Info("rule lists: refreshed", "lists", n)
			}
		}
		t.Reset(max(next, time.Minute))
	}
}

// refreshRuleLists downloads every bundled list. It stops when the source
// cannot be reached (the rest would wait for the same timeout); a single list
// that is missing or unusable is skipped and keeps its copy.
func (s *Server) refreshRuleLists(ctx context.Context) (int, error) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return 0, err
	}
	tmp, err := os.MkdirTemp("", "switchyard-lists-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	tags := model.BundledLists()
	slices.Sort(tags)
	n := 0
	var bad []error
	for _, tag := range tags {
		if fi, err := os.Stat(s.lists.Path(tag)); err == nil && time.Since(fi.ModTime()) < ruleListTTL/2 {
			continue // done by an earlier, interrupted round
		}
		b, err := s.fetchRulesetSource(ctx, st, tag, tmp)
		if ne := net.Error(nil); errors.As(err, &ne) || ctx.Err() != nil {
			return n, errors.Join(append(bad, fmt.Errorf("%s: %w", tag, err))...)
		}
		if err == nil {
			err = s.lists.Replace(tag, b)
		}
		if err != nil {
			bad = append(bad, fmt.Errorf("%s: %w", tag, err))
			continue
		}
		n++
	}
	return n, errors.Join(bad...)
}
