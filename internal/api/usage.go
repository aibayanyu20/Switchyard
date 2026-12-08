package api

// v0.10 用量 (plan §6): pulling sy-agent buckets over SSH, quotas / expiry
// pauses, alerts, and the usage workbench endpoints.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	usagePullInterval = 15 * time.Minute
	usagePullTimeout  = 90 * time.Second
	sharingIPs        = 4 // concurrent source IPs in one hour
	sharingFetchIPs   = 6 // distinct fetch IPs in 24h
	certWarnDays      = 14
)

// usageTarget lists the servers whose usage can be pulled unattended.
func (s *Server) usageTargets(ctx context.Context) ([]model.Relay, map[int64]store.ServerExtras, error) {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return nil, nil, err
	}
	ex, err := s.st.GetServerExtras(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []model.Relay
	for _, r := range rls {
		e, ok := ex[r.ID]
		if ok && !e.StatsEnabled {
			continue
		}
		if !r.IsExit() || r.DeployedAt == nil || r.HostKeyFingerprint == "" {
			continue
		}
		out = append(out, r)
	}
	return out, ex, nil
}

// pullResult is one server's pull outcome.
type pullResult struct {
	ServerID int64  `json:"serverId"`
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Hours    int    `json:"hours"`
	Error    string `json:"error,omitempty"`
}

// pullUsage pulls every server once and evaluates quotas and alerts.
func (s *Server) pullUsage(ctx context.Context) []pullResult {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	targets, _, err := s.usageTargets(ctx)
	if err != nil {
		return nil
	}
	cursors, _ := s.st.UsageCursors(ctx)
	var out []pullResult
	for _, r := range targets {
		res := pullResult{ServerID: r.ID, Name: r.Name}
		if len(r.Credentials) == 0 {
			res.Error = "没有保存 SSH 凭据，无法自动同步用量"
			_ = s.st.SetUsageError(ctx, r.ID, res.Error)
			out = append(out, res)
			continue
		}
		creds, err := s.sealer.Open(r.Credentials)
		if err != nil {
			res.Error = err.Error()
			_ = s.st.SetUsageError(ctx, r.ID, res.Error)
			out = append(out, res)
			continue
		}
		since := s.now().Add(-35 * 24 * time.Hour).Unix()
		if c, ok := cursors[r.ID]; ok && c.Cursor > 0 {
			since = c.Cursor - 2*3600 // re-read the last hours: they were still growing
		}
		pctx, cancel := context.WithTimeout(ctx, usagePullTimeout)
		lines, err := relay.PullUsage(pctx, s.dialerFor(ctx, r), r, creds, since)
		cancel()
		if err != nil {
			var re *relay.Error
			res.Error = err.Error()
			if errors.As(err, &re) {
				res.Error = re.Msg
			}
			_ = s.st.SetUsageError(ctx, r.ID, res.Error)
			out = append(out, res)
			continue
		}
		var users []store.UsageHour
		var traffic []store.TrafficHour
		cur := int64(0)
		if c, ok := cursors[r.ID]; ok {
			cur = c.Cursor
		}
		for _, l := range lines {
			for name, u := range l.Users {
				id, ok := relay.ParseUserName(name)
				if !ok {
					continue
				}
				users = append(users, store.UsageHour{SubscriberID: id, Hour: l.Hour, Up: u.Up, Down: u.Down, Conns: u.Conns, IPs: u.IPs})
			}
			traffic = append(traffic, store.TrafficHour{Hour: l.Hour, RX: l.RX, TX: l.TX})
			cur = max(cur, l.Hour)
		}
		if err := s.st.UpsertUsage(ctx, r.ID, users, traffic, cur); err != nil {
			res.Error = err.Error()
			out = append(out, res)
			continue
		}
		res.OK, res.Hours = true, len(lines)
		out = append(out, res)
	}
	s.evaluateUsage(ctx)
	return out
}

// RunUsagePuller pulls usage every usageEvery and prunes old rows daily.
func (s *Server) RunUsagePuller(ctx context.Context) {
	first := time.NewTimer(30 * time.Second)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	s.pullUsage(ctx)
	t := time.NewTicker(s.usageEvery)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.pullUsage(ctx)
		if time.Since(lastPrune) > 24*time.Hour {
			_ = s.st.PruneUsage(ctx)
			lastPrune = time.Now()
		}
	}
}

// periodStartFor is the start of the current quota period for reset day d
// (UTC midnight of day d of this or last month).
func periodStartFor(now time.Time, d int) time.Time {
	now = now.UTC()
	t := time.Date(now.Year(), now.Month(), d, 0, 0, 0, 0, time.UTC)
	if t.After(now) {
		t = t.AddDate(0, -1, 0)
	}
	return t
}

// evaluateUsage applies quota resets / pauses and refreshes the alerts.
func (s *Server) evaluateUsage(ctx context.Context) {
	now := s.now().UTC()
	peaks, _ := s.st.PeakIPs(ctx, now.Add(-24*time.Hour))
	fetchIPs, _ := s.st.FetchIPsSince(ctx, now.Add(-24*time.Hour))
	changed := false
	// Read the subscribers under s.mu (the lock handleUpdateSubscriber holds)
	// so pause / reset decisions never act on a copy an admin edit outdated.
	s.mu.Lock()
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		s.mu.Unlock()
		return
	}
	for _, x := range subs {
		ref := subRef(x.ID)
		if x.QuotaResetDay > 0 {
			if ps := periodStartFor(now, x.QuotaResetDay); x.PeriodStart.Before(ps) {
				reason := x.PausedReason
				if reason == model.PauseQuota {
					reason = ""
					changed = true
				}
				_ = s.st.SetSubscriberPause(ctx, x.ID, reason, &ps)
				x.PeriodStart, x.PausedReason = ps, reason
				_ = s.st.ClearAlert(ctx, "quota_used", ref)
				_ = s.st.ClearAlert(ctx, "quota_near", ref)
			}
		}
		if !x.Enabled {
			continue
		}
		if x.QuotaBytes > 0 {
			up, down, _ := s.st.SubscriberPeriodUsage(ctx, x.ID, x.PeriodStart)
			used := up + down
			switch {
			case used >= x.QuotaBytes:
				if x.PausedReason == "" {
					_ = s.st.SetSubscriberPause(ctx, x.ID, model.PauseQuota, nil)
					changed = true
				}
				_ = s.st.ClearAlert(ctx, "quota_near", ref)
				_ = s.st.RaiseAlert(ctx, "quota_used", ref, model.AlertCrit, fmt.Sprintf("「%s」本期流量已用完（%s / %s），已暂停", x.Name, humanBytes(used), humanBytes(x.QuotaBytes)))
			case float64(used) >= 0.8*float64(x.QuotaBytes):
				_ = s.st.RaiseAlert(ctx, "quota_near", ref, model.AlertWarn, fmt.Sprintf("「%s」本期流量已用 %.0f%%（%s / %s）", x.Name, 100*float64(used)/float64(x.QuotaBytes), humanBytes(used), humanBytes(x.QuotaBytes)))
				_ = s.st.ClearAlert(ctx, "quota_used", ref)
			default:
				_ = s.st.ClearAlert(ctx, "quota_near", ref)
				_ = s.st.ClearAlert(ctx, "quota_used", ref)
			}
		} else {
			_ = s.st.ClearAlert(ctx, "quota_near", ref)
			_ = s.st.ClearAlert(ctx, "quota_used", ref)
		}
		if x.ExpiresAt != nil {
			left := x.ExpiresAt.Sub(now)
			switch {
			case left <= 0:
				if x.PausedReason == "" {
					_ = s.st.SetSubscriberPause(ctx, x.ID, model.PauseExpired, nil)
					changed = true
				}
				_ = s.st.ClearAlert(ctx, "expire_near", ref)
				_ = s.st.RaiseAlert(ctx, "expired", ref, model.AlertCrit, fmt.Sprintf("「%s」已于 %s 到期，已暂停", x.Name, x.ExpiresAt.Local().Format("2006-01-02")))
			case left < 7*24*time.Hour:
				_ = s.st.RaiseAlert(ctx, "expire_near", ref, model.AlertWarn, fmt.Sprintf("「%s」将于 %s 到期", x.Name, x.ExpiresAt.Local().Format("2006-01-02 15:04")))
			default:
				_ = s.st.ClearAlert(ctx, "expire_near", ref)
				_ = s.st.ClearAlert(ctx, "expired", ref)
			}
		} else {
			_ = s.st.ClearAlert(ctx, "expire_near", ref)
			_ = s.st.ClearAlert(ctx, "expired", ref)
		}
		if peaks[x.ID] >= sharingIPs || fetchIPs[x.ID] >= sharingFetchIPs {
			_ = s.st.RaiseAlert(ctx, "sharing", ref, model.AlertWarn, fmt.Sprintf("「%s」疑似共享订阅：24 小时内最多 %d 个 IP 同时在线，%d 个 IP 拉取过订阅", x.Name, peaks[x.ID], fetchIPs[x.ID]))
		} else {
			_ = s.st.ClearAlert(ctx, "sharing", ref)
		}
	}
	s.mu.Unlock()
	if changed {
		s.pushServers("用量检查（配额 / 到期）")
	}
	s.evaluateServers(ctx, now)
	s.evaluateServerExpiry(ctx, now)
	s.evaluateQuotas(ctx) // v0.16: server + host traffic quotas, then push alerts
}

func (s *Server) evaluateServers(ctx context.Context, now time.Time) {
	targets, _, err := s.usageTargets(ctx)
	if err != nil {
		return
	}
	cursors, _ := s.st.UsageCursors(ctx)
	for _, r := range targets {
		ref := "server:" + strconv.FormatInt(r.ID, 10)
		c := cursors[r.ID]
		if c.LastOKAt == nil || now.Sub(*c.LastOKAt) > time.Hour {
			if c.LastTryAt != nil && r.DeployedAt != nil && now.Sub(*r.DeployedAt) > time.Hour {
				msg := c.LastError
				if msg == "" {
					msg = "超过 1 小时没有新数据"
				}
				_ = s.st.RaiseAlert(ctx, "agent_stale", ref, model.AlertWarn, fmt.Sprintf("服务器「%s」用量采集中断：%s", r.Name, msg))
			}
		} else {
			_ = s.st.ClearAlert(ctx, "agent_stale", ref)
		}
		// v0.16: the traffic quota (server_quota) is evaluateServerQuotas'.
		for _, sp := range r.Inbounds {
			if sp.TLSMode != "acme" || sp.Domain == "" || sp.Security != "tls" {
				continue
			}
			na, err := certNotAfter(sp.Domain, sp.Port)
			cref := ref + "/" + sp.Key
			if err != nil {
				continue
			}
			if left := na.Sub(now); left < certWarnDays*24*time.Hour {
				_ = s.st.RaiseAlert(ctx, "cert_expiring", cref, model.AlertWarn, fmt.Sprintf("服务器「%s」的证书（%s）%d 天后过期，自动续期可能有问题", r.Name, sp.Domain, int(left.Hours()/24)))
			} else {
				_ = s.st.ClearAlert(ctx, "cert_expiring", cref)
			}
		}
	}
}

// certNotAfter dials domain:port and returns the served certificate's expiry.
func certNotAfter(domain string, port int) (time.Time, error) {
	d := &net.Dialer{Timeout: 5 * time.Second}
	c, err := tls.DialWithDialer(d, "tcp", net.JoinHostPort(domain, strconv.Itoa(port)), &tls.Config{ServerName: domain, NextProtos: []string{"http/1.1"}})
	if err != nil {
		return time.Time{}, err
	}
	defer c.Close()
	certs := c.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return time.Time{}, errors.New("no certificate")
	}
	return certs[0].NotAfter, nil
}

// ---------------------------------------------------------------------------
// workbench endpoints
// ---------------------------------------------------------------------------

type usageRange struct {
	From, To time.Time
	Step     int64
	Name     string
}

func parseRange(s string, now time.Time) usageRange {
	now = now.UTC()
	end := now.Truncate(time.Hour).Add(time.Hour)
	switch s {
	case "7d":
		return usageRange{end.Add(-7 * 24 * time.Hour), end, 3600, "7d"}
	case "30d":
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
		return usageRange{day.AddDate(0, 0, -30), day, 86400, "30d"}
	case "90d":
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
		return usageRange{day.AddDate(0, 0, -90), day, 86400, "90d"}
	}
	return usageRange{end.Add(-24 * time.Hour), end, 3600, "24h"}
}

type seriesOut struct {
	Key    int64              `json:"key"`
	Name   string             `json:"name"`
	Total  int64              `json:"total"`
	Points []model.UsagePoint `json:"points"`
}

func (s *Server) nameMaps(ctx context.Context) (map[int64]string, map[int64]string) {
	subs, _ := s.st.ListSubscribers(ctx)
	rls, _ := s.st.ListRelays(ctx)
	sn := map[int64]string{0: "本机（Switchyard）"}
	for _, x := range subs {
		sn[x.ID] = x.Name
	}
	rn := map[int64]string{}
	for _, r := range rls {
		rn[r.ID] = r.Name
	}
	return sn, rn
}

func groupSeries(points []model.UsagePoint, names map[int64]string) []seriesOut {
	by := map[int64]*seriesOut{}
	var keys []int64
	for _, p := range points {
		x, ok := by[p.Key]
		if !ok {
			n := names[p.Key]
			if n == "" {
				n = "#" + strconv.FormatInt(p.Key, 10) + "（已删除）"
			}
			x = &seriesOut{Key: p.Key, Name: n, Points: []model.UsagePoint{}}
			by[p.Key] = x
			keys = append(keys, p.Key)
		}
		x.Points = append(x.Points, p)
		x.Total += p.Up + p.Down
	}
	out := make([]seriesOut, 0, len(keys))
	for _, k := range keys {
		out = append(out, *by[k])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}

func (s *Server) handleUsageSummary(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	rg := parseRange(r.URL.Query().Get("range"), now)
	by := r.URL.Query().Get("by")
	if by != "server" {
		by = "subscriber"
	}
	pts, err := s.st.UsageSeries(ctx, rg.From, rg.To, rg.Step, by)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	sn, rn := s.nameMaps(ctx)
	names := sn
	if by == "server" {
		names = rn
	}
	loc := time.Local
	lt := now.In(loc)
	today := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	month := time.Date(lt.Year(), lt.Month(), 1, 0, 0, 0, 0, loc)
	sum := func(t time.Time) int64 {
		m, _ := s.st.UsageTotals(ctx, t, "subscriber")
		var n int64
		for _, v := range m {
			n += v[0] + v[1]
		}
		return n
	}
	last, _ := s.st.LastActive(ctx)
	active := 0
	for id, t := range last {
		if id != 0 && now.Sub(t) < 24*time.Hour {
			active++
		}
	}
	alerts, _ := s.st.ListAlerts(ctx, false)
	var rangeTotal int64
	for _, p := range pts {
		rangeTotal += p.Up + p.Down
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"range": rg.Name, "from": rg.From, "to": rg.To, "step": rg.Step, "by": by,
		"kpi":    map[string]any{"today": sum(today), "month": sum(month), "rangeTotal": rangeTotal, "activeSubscribers": active, "openAlerts": len(alerts)},
		"series": groupSeries(pts, names),
	})
}

type usageSubRow struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Enabled      bool       `json:"enabled"`
	Active       bool       `json:"active"`
	PausedReason string     `json:"pausedReason"`
	QuotaBytes   int64      `json:"quotaBytes"`
	PeriodStart  time.Time  `json:"periodStart"`
	PeriodUsed   int64      `json:"periodUsed"`
	RangeUp      int64      `json:"rangeUp"`
	RangeDown    int64      `json:"rangeDown"`
	ExpiresAt    *time.Time `json:"expiresAt"`
	LastActive   *time.Time `json:"lastActive"`
	PeakIPs24h   int        `json:"peakIps24h"`
	FetchIPs24h  int        `json:"fetchIps24h"`
	LastFetchAt  *time.Time `json:"lastFetchAt"`
	LastFetchUA  string     `json:"lastFetchUa"`
}

func (s *Server) handleUsageSubscribers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	rg := parseRange(r.URL.Query().Get("range"), now)
	subs, err := s.st.ListSubscribers(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	totals, _ := s.st.UsageTotals(ctx, rg.From, "subscriber")
	last, _ := s.st.LastActive(ctx)
	peaks, _ := s.st.PeakIPs(ctx, now.Add(-24*time.Hour))
	fetchIPs, _ := s.st.FetchIPsSince(ctx, now.Add(-24*time.Hour))
	out := []usageSubRow{}
	for _, x := range subs {
		up, down, _ := s.st.SubscriberPeriodUsage(ctx, x.ID, x.PeriodStart)
		row := usageSubRow{ID: x.ID, Name: x.Name, Enabled: x.Enabled, Active: x.Active(now), PausedReason: x.PausedReason,
			QuotaBytes: x.QuotaBytes, PeriodStart: x.PeriodStart, PeriodUsed: up + down, RangeUp: totals[x.ID][0], RangeDown: totals[x.ID][1],
			ExpiresAt: x.ExpiresAt, PeakIPs24h: peaks[x.ID], FetchIPs24h: fetchIPs[x.ID], LastFetchAt: x.LastFetchAt, LastFetchUA: x.LastFetchUA}
		if t, ok := last[x.ID]; ok {
			row.LastActive = &t
		}
		out = append(out, row)
	}
	own := totals[0]
	writeJSON(w, http.StatusOK, map[string]any{"rows": out, "owner": map[string]int64{"up": own[0], "down": own[1]}})
}

func (s *Server) handleUsageSubscriber(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rg := parseRange(r.URL.Query().Get("range"), s.now())
	if rg.Step < 86400 && rg.Name != "24h" {
		rg.Step = 86400
	}
	x, err := s.st.GetSubscriber(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	pts := s.subscriberServerSeries(ctx, id, rg)
	_, rn := s.nameMaps(ctx)
	log, _ := s.st.ListFetchLog(ctx, id, 50)
	writeJSON(w, http.StatusOK, map[string]any{"subscriber": x.Name, "step": rg.Step, "series": groupSeries(pts, rn), "fetchLog": log})
}

func (s *Server) subscriberServerSeries(ctx context.Context, id int64, rg usageRange) []model.UsagePoint {
	pts, err := s.st.SubscriberSeries(ctx, id, rg.From, rg.To, rg.Step)
	if err != nil {
		return []model.UsagePoint{}
	}
	return pts
}

type usageServerRow struct {
	ID              int64     `json:"id"`
	Name            string    `json:"name"`
	StatsEnabled    bool      `json:"statsEnabled"`
	TrafficQuotaGB  int       `json:"trafficQuotaGb"`
	TrafficResetDay int       `json:"trafficResetDay"`
	TrafficMode     string    `json:"trafficMode"`
	WarnPercents    []int     `json:"warnPercents"`
	PeriodStart     time.Time `json:"periodStart"`
	PeriodEnd       time.Time `json:"periodEnd"`
	PeriodRx        int64     `json:"periodRx"`
	PeriodTx        int64     `json:"periodTx"`
	PeriodUsed      int64     `json:"periodUsed"` // by trafficMode
	Pct             float64   `json:"pct"`
	Level           string    `json:"level"`
	// PeriodTraffic equals PeriodUsed (v0.16: counted by trafficMode).
	PeriodTraffic int64      `json:"periodTraffic"`
	Projected     int64      `json:"projected"`
	RangeUsers    int64      `json:"rangeUsers"` // subscriber + owner traffic in the range
	LastOKAt      *time.Time `json:"lastOkAt"`
	LastError     string     `json:"lastError"`
	CertNotAfter  *time.Time `json:"certNotAfter"`
}

func (s *Server) handleUsageServers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now().UTC()
	rg := parseRange(r.URL.Query().Get("range"), now)
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	extras, _ := s.st.GetServerExtras(ctx)
	cursors, _ := s.st.UsageCursors(ctx)
	byServer, _ := s.st.UsageTotals(ctx, rg.From, "server")
	sc := splitCache{s: s}
	out := []usageServerRow{}
	for _, x := range rls {
		if !x.IsExit() {
			continue
		}
		e, ok := extras[x.ID]
		if !ok {
			e = store.DefaultServerExtras()
		}
		qs := serverQuotaSettings(e)
		start, _ := periodFor(now, qs.ResetDay)
		v := sc.get(ctx, start)[x.ID]
		q := computeQuota(now, qs, v[0], v[1])
		row := usageServerRow{ID: x.ID, Name: x.Name, StatsEnabled: e.StatsEnabled, TrafficQuotaGB: e.TrafficQuotaGB,
			TrafficResetDay: max(e.TrafficResetDay, 1), TrafficMode: q.Mode, WarnPercents: q.WarnPcts,
			PeriodStart: q.PeriodStart, PeriodEnd: q.PeriodEnd, PeriodRx: q.Rx, PeriodTx: q.Tx, PeriodUsed: q.Used,
			Pct: q.Pct, Level: q.Level, PeriodTraffic: q.Used, Projected: q.Projected,
			RangeUsers: byServer[x.ID][0] + byServer[x.ID][1]}
		if c, ok := cursors[x.ID]; ok {
			row.LastOKAt, row.LastError = c.LastOKAt, c.LastError
		}
		out = append(out, row)
	}
	traffic, _ := s.st.ServerTraffic(ctx, rg.From, rg.To, rg.Step)
	writeJSON(w, http.StatusOK, map[string]any{"rows": out, "traffic": traffic, "step": rg.Step})
}

func (s *Server) handleFetchLog(w http.ResponseWriter, r *http.Request) {
	sub, _ := strconv.ParseInt(r.URL.Query().Get("subscriber"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	l, err := s.st.ListFetchLog(r.Context(), sub, limit)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) handleUsageRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(ctxNoCancel(r), 3*time.Minute)
	defer cancel()
	res := s.pullUsage(ctx)
	if res == nil {
		res = []pullResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": res})
}

func (s *Server) handleUsageExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rg := parseRange(r.URL.Query().Get("range"), s.now())
	by := r.URL.Query().Get("by")
	if by != "server" {
		by = "subscriber"
	}
	pts, err := s.st.UsageSeries(ctx, rg.From, rg.To, rg.Step, by)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	sn, rn := s.nameMaps(ctx)
	names := sn
	if by == "server" {
		names = rn
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=usage-%s-%s.csv", by, rg.Name))
	_, _ = w.Write([]byte("\xef\xbb\xbf")) // BOM for Excel
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"时间", map[bool]string{true: "服务器", false: "订阅用户"}[by == "server"], "上行字节", "下行字节", "连接数", "峰值 IP 数"})
	for _, p := range pts {
		_ = cw.Write([]string{p.At.Local().Format("2006-01-02 15:04"), names[p.Key], strconv.FormatInt(p.Up, 10), strconv.FormatInt(p.Down, 10),
			strconv.FormatInt(p.Conns, 10), strconv.Itoa(p.IPs)})
	}
	cw.Flush()
}

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	l, err := s.st.ListAlerts(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// POST /api/alerts/{id}/resolve 「标记已处理」: resolves the alert and keeps
// the same reminder quiet for a while (store.ResolveAlert).
func (s *Server) handleResolveAlert(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	// v0.36: optional {"quietHours": n} — how long the checks keep this
	// reminder (kind+ref) quiet; no body = 24 小时.
	var in struct {
		QuietHours int `json:"quietHours"`
	}
	if body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<10)); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	} else if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			writeError(w, http.StatusBadRequest, "JSON 格式错误："+err.Error())
			return
		}
	}
	if in.QuietHours < 0 || time.Duration(in.QuietHours)*time.Hour > store.AlertQuietMax {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("不再提醒的时长要在 1 到 %d 小时之间", int(store.AlertQuietMax.Hours())))
		return
	}
	until, err := s.st.ResolveAlert(r.Context(), id, time.Duration(in.QuietHours)*time.Hour)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"quietUntil": until})
	s.publishAlertsIfChanged(ctxNoCancel(r))
}
