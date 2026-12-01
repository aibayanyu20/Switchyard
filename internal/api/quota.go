package api

// v0.16 流量额度: one calculator for the monthly traffic quota of a managed
// server (sy-agent NIC counters) and of this host (its own NIC). A quota
// counts rx+tx ("both"), only tx ("out": providers such as Google Cloud
// bill egress only) or only rx ("in"), and warns at configurable
// thresholds (default 80 / 95 %; the highest one is critical).

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	alertServerQuota = "server_quota"
	alertHostQuota   = "host_quota"
	hostAlertRef     = "host"
	maxWarnPercents  = 4
)

type quotaSettings struct {
	QuotaGB      int
	Mode         string
	WarnPercents []int
	ResetDay     int
}

type quotaStatus struct {
	Mode        string    `json:"mode"`
	QuotaBytes  int64     `json:"quotaBytes"` // 0 = no quota
	PeriodStart time.Time `json:"periodStart"`
	PeriodEnd   time.Time `json:"periodEnd"`
	Rx          int64     `json:"rx"`
	Tx          int64     `json:"tx"`
	Used        int64     `json:"used"`      // by mode
	Pct         float64   `json:"pct"`       // used / quota * 100 (0 without quota)
	Projected   int64     `json:"projected"` // linear, once more than 24 h of the period passed (0 = not yet known)
	Crossed     int       `json:"crossed"`   // highest warn percent reached (0 = none)
	Level       string    `json:"level"`     // ok | warn | crit
	DaysLeft    int       `json:"daysLeft"`
	WarnPcts    []int     `json:"warnPercents"`
}

// usedByMode picks the billed bytes.
func usedByMode(mode string, rx, tx int64) int64 {
	switch mode {
	case store.TrafficModeOut:
		return tx
	case store.TrafficModeIn:
		return rx
	}
	return rx + tx
}

// periodFor returns the quota period containing now for reset day d.
func periodFor(now time.Time, d int) (start, end time.Time) {
	if d < 1 || d > 28 {
		d = 1
	}
	start = periodStartFor(now, d)
	return start, start.AddDate(0, 1, 0)
}

func computeQuota(now time.Time, s quotaSettings, rx, tx int64) quotaStatus {
	now = now.UTC()
	mode := s.Mode
	if !store.ValidTrafficMode(mode) {
		mode = store.TrafficModeBoth
	}
	start, end := periodFor(now, s.ResetDay)
	pcts := slices.Clone(s.WarnPercents)
	if pcts == nil {
		pcts = []int{}
	}
	slices.Sort(pcts)
	st := quotaStatus{Mode: mode, PeriodStart: start, PeriodEnd: end, Rx: max(rx, 0), Tx: max(tx, 0), Level: "ok", WarnPcts: pcts}
	st.Used = usedByMode(mode, st.Rx, st.Tx)
	st.DaysLeft = max(0, int(math.Ceil(end.Sub(now).Hours()/24)))
	if el := now.Sub(start).Hours(); el > 24 {
		st.Projected = int64(float64(st.Used) / el * end.Sub(start).Hours())
	}
	if s.QuotaGB <= 0 {
		return st
	}
	st.QuotaBytes = int64(s.QuotaGB) << 30
	st.Pct = float64(st.Used) / float64(st.QuotaBytes) * 100
	for _, p := range pcts {
		if st.Pct >= float64(p) {
			st.Crossed = p
		}
	}
	switch {
	case st.Used >= st.QuotaBytes:
		st.Level = model.AlertCrit
	case len(pcts) > 0 && st.Crossed == pcts[len(pcts)-1]:
		st.Level = model.AlertCrit
	case st.Crossed > 0:
		st.Level = model.AlertWarn
	case st.Projected > st.QuotaBytes:
		st.Level = model.AlertWarn
	}
	return st
}

func modeSuffix(mode string) string {
	switch mode {
	case store.TrafficModeOut:
		return "（只计出站）"
	case store.TrafficModeIn:
		return "（只计入站）"
	}
	return ""
}

// quotaAlert returns the alert level and message for st ("" = clear).
func quotaAlert(name string, quotaGB int, st quotaStatus) (level, msg string) {
	if st.QuotaBytes <= 0 {
		return "", ""
	}
	suffix := modeSuffix(st.Mode)
	switch {
	case st.Used >= st.QuotaBytes:
		return model.AlertCrit, fmt.Sprintf("「%s」本期流量已用完：已用 %s / 额度 %d GB%s", name, humanBytes(st.Used), quotaGB, suffix)
	case st.Crossed > 0:
		return st.Level, fmt.Sprintf("「%s」本期流量已用 %.0f%%（%s / %d GB），还剩 %d 天%s", name, math.Floor(st.Pct), humanBytes(st.Used), quotaGB, st.DaysLeft, suffix)
	case st.Projected > st.QuotaBytes:
		return model.AlertWarn, fmt.Sprintf("「%s」按目前速度本期约用 %s，会超过额度 %d GB%s", name, humanBytes(st.Projected), quotaGB, suffix)
	}
	return "", ""
}

// applyQuotaAlert raises or clears the alert kind+ref for st. active=false
// (no quota, statistics off, not a pull target) always clears.
func (s *Server) applyQuotaAlert(ctx context.Context, kind, ref, name string, quotaGB int, st quotaStatus, active bool) {
	level, msg := "", ""
	if active {
		level, msg = quotaAlert(name, quotaGB, st)
	}
	if level == "" {
		_ = s.st.ClearAlert(ctx, kind, ref)
		return
	}
	_ = s.st.RaiseAlert(ctx, kind, ref, level, msg)
}

// validateQuotaFields checks a counting mode and warn thresholds and returns
// the thresholds sorted ("" problem = ok).
func validateQuotaFields(mode string, pcts []int) ([]int, string) {
	if !store.ValidTrafficMode(mode) {
		return nil, "计费方式无效"
	}
	if len(pcts) > maxWarnPercents {
		return nil, "提醒阈值只能是 1-99 的整数，最多 4 个"
	}
	out := slices.Clone(pcts)
	if out == nil {
		out = []int{}
	}
	slices.Sort(out)
	for i, p := range out {
		if p < 1 || p > 99 || (i > 0 && out[i-1] == p) {
			return nil, "提醒阈值只能是 1-99 的整数，最多 4 个"
		}
	}
	return out, ""
}

// serverQuotaSettings maps server extras to quota settings.
func serverQuotaSettings(e store.ServerExtras) quotaSettings {
	return quotaSettings{QuotaGB: e.TrafficQuotaGB, Mode: e.TrafficMode, WarnPercents: e.WarnPercents, ResetDay: e.TrafficResetDay}
}

// splitCache reads ServerTrafficSplitSince once per distinct period start.
type splitCache struct {
	s *Server
	m map[int64]map[int64][2]int64
}

func (c *splitCache) get(ctx context.Context, start time.Time) map[int64][2]int64 {
	if c.m == nil {
		c.m = map[int64]map[int64][2]int64{}
	}
	if v, ok := c.m[start.Unix()]; ok {
		return v
	}
	v, err := c.s.st.ServerTrafficSplitSince(ctx, start)
	if err != nil {
		v = map[int64][2]int64{}
	}
	c.m[start.Unix()] = v
	return v
}

// evaluateQuotas refreshes every server_quota alert and the host_quota one.
// Runs are serialized (PUT handlers, the usage puller and the traffic flush
// all call it): each run reads the quota settings and then raises or clears,
// so an older run finishing after a newer one would undo it.
func (s *Server) evaluateQuotas(ctx context.Context) {
	s.quotaMu.Lock()
	s.evaluateServerQuotas(ctx, s.now().UTC())
	s.evaluateHostQuota(ctx)
	s.quotaMu.Unlock()
	s.publishAlertsIfChanged(ctx)
}

func (s *Server) evaluateServerQuotas(ctx context.Context, now time.Time) {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	targets, extras, err := s.usageTargets(ctx)
	if err != nil {
		return
	}
	if s.hookQuotaRead != nil {
		s.hookQuotaRead()
	}
	isTarget := map[int64]bool{}
	for _, r := range targets {
		isTarget[r.ID] = true
	}
	sc := splitCache{s: s}
	for _, r := range rls {
		ref := "server:" + strconv.FormatInt(r.ID, 10)
		e, ok := extras[r.ID]
		if !ok {
			e = store.DefaultServerExtras()
		}
		active := isTarget[r.ID] && e.StatsEnabled && e.TrafficQuotaGB > 0
		if !active {
			_ = s.st.ClearAlert(ctx, alertServerQuota, ref)
			continue
		}
		qs := serverQuotaSettings(e)
		start, _ := periodFor(now, qs.ResetDay)
		v := sc.get(ctx, start)[r.ID]
		st := computeQuota(now, qs, v[0], v[1])
		s.applyQuotaAlert(ctx, alertServerQuota, ref, r.Name, e.TrafficQuotaGB, st, true)
	}
}
