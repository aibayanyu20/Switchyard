package api

// 连接 page 长期保存 (v0.32, docs/API.md "Connections"): every row the
// 已结束 / 请求日志 rings record is also appended to day files under
// <data>/logs/connections (internal/connlog). The poller and the /logs
// reader only copy the row and do a non-blocking send (histSink); names
// are filled on connlog's writer goroutine (prepareHistRows). Past days are
// read back with GET /api/connections/closed?date= and
// GET /api/requests/log?date=.
//
// Hosts are never logged; the log files are not part of backups.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"switchyard/internal/connlog"
	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	histAlertKind  = "connlog_paused"
	histAlertRef   = "connlog"
	histAlertAfter = 30 * time.Second // a shorter pause never alerts
	histAlertEvery = 30 * time.Second
	histCloseTime  = 3 * time.Second
	histNameMax    = 128
	defDayRows     = 200
	maxDayRows     = 1000
	maxDayFacets   = 200
)

// histAlert is the state of the connlog_paused alert.
type histAlert struct {
	mu    sync.Mutex
	init  bool   // the first sync cleared what an earlier run left
	msg   string // the raised message ("" = not raised)
	timer *time.Timer
}

// histSink hands the recorded rows to the log files.
type histSink struct{ s *Server }

func (h histSink) closed(c closedEntry) {
	h.s.hist.Add(connlog.Closed, connlog.Row{ID: c.id, Start: c.start, End: c.end, Path: c.path, Up: c.up, Down: c.down,
		DevID: c.devID, DevName: cutStr(c.devName, histNameMax), Src: c.src, Net: c.network, Host: c.host, IP: c.ip, Port: c.port,
		Rule: c.rule, Route: connlog.Route{Ref: routeRef(c.tag), Tag: c.tag, Chains: c.chains}})
}

func (h histSink) request(l logEntry) {
	h.s.hist.Add(connlog.Requests, connlog.Row{At: l.at, Result: l.result, Err: l.err, DevID: l.devID,
		DevName: cutStr(l.devName, histNameMax), Src: l.src, Net: l.network, Host: l.host, IP: l.ip, Port: l.port, Rule: l.rule,
		Route: connlog.Route{Ref: routeRef(l.tag), Tag: l.tag}})
}

// newConnHistory makes the log of the data dir ("" = none).
func (s *Server) newConnHistory(dir string) *connlog.Log {
	return connlog.New(connlog.Options{Dir: dir, Now: func() time.Time { return s.now() }, Logger: s.log,
		Prepare: s.prepareHistRows, OnState: s.histStateChanged})
}

// prepareHistRows fills in the names a row keeps (connlog's writer
// goroutine): the device's, the route's and the rule's words as they are
// when the row is written. When the names cannot be read (no cache yet and
// a store error), they are left out: the day view then shows the names of
// the time it is read, never a wrong 「已删除的节点」 kept for good.
func (s *Server) prepareHistRows(_ connlog.Kind, rows []*connlog.Row) {
	names, ok := s.connNamesOK(context.Background())
	for _, r := range rows {
		if !ok {
			r.Route.Ref = routeRef(r.Route.Tag)
			continue
		}
		if r.DevID > 0 {
			r.DevName = cutStr(names.deviceName(r.DevID, r.DevName), histNameMax)
		}
		rt := names.route(r.Route.Tag, nil)
		r.Route.Kind, r.Route.Ref, r.Route.Name = rt.Kind, rt.Ref, cutStr(rt.Name, histNameMax)
		if rt.ViaID != nil {
			r.Route.ViaID, r.Route.ViaName = *rt.ViaID, cutStr(rt.ViaName, histNameMax)
		}
		r.Label = ruleLabel(r.Rule, names.st)
	}
}

func histLimits(c store.ConnLogSettings) connlog.Limits {
	return connlog.Limits{Enabled: c.History, KeepDays: c.HistoryDays, MaxBytes: int64(c.HistoryMaxMB) << 20}
}

// RunConnHistory starts the log files (recovery, writer, compression) with
// the stored settings and keeps the connlog_paused alert in step until ctx
// ends; then it closes the files (CloseConnHistory waits for that too).
func (s *Server) RunConnHistory(ctx context.Context) {
	if s.hist == nil {
		return
	}
	// the stored limits first: the defaults in their place would delete the
	// files of a user who keeps more (and turn writing back on). Nothing is
	// written or deleted until they are read (or saved again).
	for wait, warned := time.Second, false; ; wait = min(wait*2, 30*time.Second) {
		cfg, ok := s.connLogStored()
		if ok {
			s.hist.SetLimits(histLimits(cfg))
			break
		}
		if !warned {
			s.log.Warn("connection history: settings not readable; not starting until they are")
			warned = true
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			cctx, cancel := context.WithTimeout(context.Background(), histCloseTime)
			s.CloseConnHistory(cctx)
			cancel()
			return
		case <-t.C:
		case <-s.histKick:
			t.Stop()
		}
	}
	if err := s.hist.Start(ctx); err != nil {
		s.log.Warn("connection history", "err", err)
		return
	}
	s.syncHistAlert(ctx)
	t := time.NewTicker(s.histAlertEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.histAlert.mu.Lock()
			if s.histAlert.timer != nil {
				s.histAlert.timer.Stop()
			}
			s.histAlert.mu.Unlock()
			cctx, cancel := context.WithTimeout(context.Background(), histCloseTime)
			s.CloseConnHistory(cctx)
			cancel()
			return
		case <-t.C:
			s.syncHistAlert(ctx)
		case <-s.histKick:
			s.syncHistAlert(ctx)
		}
	}
}

// CloseConnHistory writes what is queued, flushes and closes the log
// files (idempotent; waits at most until ctx ends).
func (s *Server) CloseConnHistory(ctx context.Context) {
	if s.hist == nil {
		return
	}
	if err := s.hist.Close(ctx); err != nil {
		s.log.Warn("connection history: close", "err", err)
	}
}

// histStateChanged is connlog's OnState: wake the alert sync.
func (s *Server) histStateChanged() {
	select {
	case s.histKick <- struct{}{}:
	default:
	}
}

// applyHistoryLimits runs after new settings were handed to the log:
// retention runs at once (Flush), the alert follows.
func (s *Server) applyHistoryLimits(ctx context.Context) {
	if s.hist == nil {
		return
	}
	fctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = s.hist.Flush(fctx)
	s.syncHistAlert(ctx)
	s.histStateChanged() // a RunConnHistory waiting for readable settings starts
}

// histAlertText is the alert's message for a pause.
func histAlertText(st connlog.Status) string {
	if st.Paused == connlog.PauseWriteError {
		return fmt.Sprintf("连接记录写不进硬盘（%s），已暂停保存，稍后自动重试。", st.Err)
	}
	free, total := "未知", "未知"
	if st.DiskKnown {
		free, total = humanBytes(int64(st.Disk.Free)), humanBytes(int64(st.Disk.Total))
	}
	return fmt.Sprintf("硬盘剩余空间不足（剩余 %s，共 %s；少于 %d GB 或不到 %d%% 时暂停），连接记录暂停保存到硬盘。空出空间后会自动继续。",
		free, total, connlog.DefMinFree>>30, connlog.DefMinFreePct)
}

// syncHistAlert raises connlog_paused when 长期保存 is on and writing has
// been paused for histAlertAfter, and clears it when not paused (or off).
func (s *Server) syncHistAlert(ctx context.Context) {
	if s.hist == nil {
		return
	}
	st := s.hist.Status()
	on := s.connLogCfg().History && st.Paused != ""
	a := &s.histAlert
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	switch {
	case on:
		if wait := s.histAlertAfter - s.now().Sub(st.PausedSince); wait > 0 {
			// not long enough yet: look again then
			if a.timer != nil {
				a.timer.Stop()
			}
			a.timer = time.AfterFunc(wait+50*time.Millisecond, s.histStateChanged)
			break
		}
		if msg := histAlertText(st); msg != a.msg {
			if err := s.st.RaiseAlert(ctx, histAlertKind, histAlertRef, model.AlertWarn, msg); err == nil {
				a.msg, changed = msg, true
			}
		}
	case a.msg != "" || !a.init:
		if err := s.st.ClearAlert(ctx, histAlertKind, histAlertRef); err == nil {
			changed = a.msg != ""
			a.msg = ""
		}
	}
	a.init = true
	if changed {
		go s.publishAlertsIfChanged(context.WithoutCancel(ctx))
	}
}

// recheckHist runs after 清空历史: the files are gone, so the free space
// is read again at once (a disk_low pause may end) and connlog_paused is
// cleared or kept to match.
func (s *Server) recheckHist(ctx context.Context) {
	fctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_ = s.hist.Flush(fctx) // Flush checks the disk
	cancel()
	s.syncHistAlert(ctx)
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

type histUsage struct {
	Bytes  int64   `json:"bytes"`
	Days   int     `json:"days"`
	Files  int     `json:"files"`
	Oldest *string `json:"oldest"`
}

type histDisk struct {
	Known        bool    `json:"known"`
	FreeBytes    uint64  `json:"freeBytes"`
	TotalBytes   uint64  `json:"totalBytes"`
	MinFreeBytes uint64  `json:"minFreeBytes"`
	MinFreePct   float64 `json:"minFreePct"`
}

type histDay struct {
	Date          string `json:"date"`
	Today         bool   `json:"today"`
	ClosedBytes   int64  `json:"closedBytes"`
	RequestsBytes int64  `json:"requestsBytes"`
	Bytes         int64  `json:"bytes"`
	Files         int    `json:"files"`
	Compressed    bool   `json:"compressed"`
}

type histPayload struct {
	Available    bool       `json:"available"`
	Enabled      bool       `json:"enabled"`
	State        string     `json:"state"` // writing | off | paused | unavailable
	PausedReason string     `json:"pausedReason"`
	PausedSince  *time.Time `json:"pausedSince"`
	Error        string     `json:"error"`
	KeepDays     int        `json:"keepDays"`
	MaxMB        int        `json:"maxMB"`
	Today        string     `json:"today"`
	Dir          string     `json:"dir"`
	Dropped      uint64     `json:"dropped"`
	NotSaved     uint64     `json:"notSaved"`
	Usage        histUsage  `json:"usage"`
	Disk         histDisk   `json:"disk"`
	Days         []histDay  `json:"days"`
}

// handleConnHistory is GET /api/connections/history. The 连接 page polls
// it every 15 s, so it renews the page lease too (a saved day's static
// view keeps the page counted as open).
func (s *Server) handleConnHistory(w http.ResponseWriter, r *http.Request) {
	s.renewConnPage(false)
	cfg := s.connLogCfg()
	out := histPayload{Enabled: cfg.History, State: "unavailable", KeepDays: cfg.HistoryDays, MaxMB: cfg.HistoryMaxMB,
		Today: localDate(s.now()), Days: []histDay{},
		Disk: histDisk{MinFreeBytes: connlog.DefMinFree, MinFreePct: connlog.DefMinFreePct}}
	if s.hist == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	st := s.hist.Status()
	out.Available, out.Today, out.Dir = true, st.Today, s.hist.Dir()
	out.Dropped, out.NotSaved = st.Dropped, st.NotSaved
	out.PausedReason, out.Error = st.Paused, st.Err
	out.PausedSince = optTime(st.PausedSince)
	switch {
	case !st.Running:
		out.State = "starting" // reading its settings, or recovering the files
	case !cfg.History:
		out.State = "off"
	case st.Paused != "":
		out.State = "paused"
	default:
		out.State = "writing"
	}
	if d, ok := s.hist.DiskNow(); ok {
		out.Disk.Known, out.Disk.FreeBytes, out.Disk.TotalBytes = true, d.Free, d.Total
	}
	days, u, err := s.hist.Days()
	if err != nil {
		s.log.Warn("connection history: list", "err", err)
	}
	out.Usage = histUsage{Bytes: u.Bytes, Days: u.Days, Files: u.Files}
	if u.Oldest != "" {
		out.Usage.Oldest = &u.Oldest
	}
	for _, d := range days {
		out.Days = append(out.Days, histDay{Date: d.Date, Today: d.Date == st.Today, ClosedBytes: d.ClosedBytes,
			RequestsBytes: d.RequestsBytes, Bytes: d.ClosedBytes + d.RequestsBytes, Files: d.Files, Compressed: d.Compressed})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleClearConnHistory is DELETE /api/connections/history[?date=]:
// without date every file and the memory rings of 已结束 / 请求日志, with
// it that day's files.
func (s *Server) handleClearConnHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	date := q.Get("date")
	if q.Has("date") && !connlog.ValidDate(date) {
		writeError(w, http.StatusBadRequest, "日期无效")
		return
	}
	n, b := 0, int64(0)
	if s.hist != nil {
		ctx, cancel := context.WithTimeout(ctxNoCancel(r), 20*time.Second)
		defer cancel()
		var err error
		if n, b, err = s.hist.Clear(ctx, date); err != nil {
			s.log.Warn("connection history: clear", "err", err)
			writeError(w, http.StatusInternalServerError, "删除失败："+err.Error())
			return
		}
	}
	if date == "" {
		t := s.conns
		t.mu.Lock()
		t.closed.reset()
		t.log.reset()
		t.mu.Unlock()
		if s.hist != nil {
			s.recheckHist(ctxNoCancel(r))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": n, "bytes": b})
}

type dayFacet struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"`
}

type dayFacets struct {
	Devices []dayFacet `json:"devices"`
	Routes  []dayFacet `json:"routes"`
}

type dayPayload[T any] struct {
	Date         string    `json:"date"`
	Rows         []T       `json:"rows"` // newest first
	NextCursor   string    `json:"nextCursor"`
	Stopped      string    `json:"stopped"`
	ScannedBytes int64     `json:"scannedBytes"`
	Damaged      bool      `json:"damaged"`
	Gone         bool      `json:"gone"`
	Facets       dayFacets `json:"facets"`
	// UTCOffsetMin: the server's UTC offset on that day (its noon): the
	// day's times are shown in the time zone that cut the day.
	UTCOffsetMin int `json:"utcOffsetMin"`
}

// histKeys is what the filters look at in a saved row (the names it
// kept).
func histKeys(r *connlog.Row) connKeys {
	return connKeys{devID: r.DevID, devName: r.DevName, route: cmp.Or(r.Route.Ref, routeRef(r.Route.Tag)), src: r.Src,
		host: r.Host, ip: r.IP, network: r.Net, result: r.Result, port: r.Port}
}

// histDevice is a saved row's device with the name it kept; missing when
// it is no longer a device.
func (n *connNames) histDevice(r *connlog.Row) *connDevice {
	if r.DevID <= 0 {
		return nil
	}
	_, known := n.devices[r.DevID]
	return &connDevice{ID: r.DevID, Name: cmp.Or(r.DevName, n.deviceName(r.DevID, "")), Missing: !known}
}

// histRoute is a saved row's 线路 with the names it kept; missing when the
// node / server is gone now.
func (n *connNames) histRoute(rt connlog.Route) connRoute {
	cur := n.route(rt.Tag, rt.Chains)
	out := connRoute{Kind: cmp.Or(rt.Kind, cur.Kind), Ref: cmp.Or(rt.Ref, cur.Ref), Name: rt.Name, ViaName: rt.ViaName,
		Tag: rt.Tag, Chains: rt.Chains}
	ref := model.OutboundRef(out.Ref)
	if id, ok := ref.NodeID(); ok {
		out.NodeID = &id
		_, known := n.nodes[id]
		out.Missing = !known
	} else if id, ok := ref.RelayID(); ok {
		out.RelayID = &id
		_, known := n.relays[id]
		out.Missing = !known
	}
	if out.Name == "" {
		out.Name = cur.Name
	}
	if rt.ViaID > 0 {
		v := rt.ViaID
		out.ViaID = &v
	}
	out.Text = out.Name
	if out.ViaName != "" {
		out.Text += " 经 " + out.ViaName
	}
	return out
}

// dayFacetSet collects the device / 线路 choices of the rows a scan read.
type dayFacetSet struct {
	devices, routes map[string]dayFacet
}

func (f *dayFacetSet) see(r *connlog.Row) {
	if len(f.devices) < maxDayFacets {
		k, l := "none", "未添加的设备"
		if r.DevID > 0 {
			k, l = strconv.FormatInt(r.DevID, 10), cmp.Or(r.DevName, "#"+strconv.FormatInt(r.DevID, 10))
		}
		if _, ok := f.devices[k]; !ok {
			f.devices[k] = dayFacet{Value: k, Label: l}
		}
	}
	if len(f.routes) < maxDayFacets {
		ref := cmp.Or(r.Route.Ref, routeRef(r.Route.Tag))
		if _, ok := f.routes[ref]; !ok {
			l := cmp.Or(r.Route.Name, ref)
			if r.Route.ViaName != "" {
				l += " 经 " + r.Route.ViaName
			}
			f.routes[ref] = dayFacet{Value: ref, Label: l, Kind: r.Route.Kind}
		}
	}
}

func (f *dayFacetSet) list() dayFacets {
	out := dayFacets{Devices: []dayFacet{}, Routes: []dayFacet{}}
	for _, d := range f.devices {
		out.Devices = append(out.Devices, d)
	}
	slices.SortFunc(out.Devices, func(a, b dayFacet) int {
		if (a.Value == "none") != (b.Value == "none") {
			if a.Value == "none" {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	for _, r := range f.routes {
		out.Routes = append(out.Routes, r)
	}
	slices.SortFunc(out.Routes, func(a, b dayFacet) int {
		return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Value, b.Value))
	})
	return out
}

// handleHistoryDay is the ?date= mode of GET /api/connections/closed and
// GET /api/requests/log: one page of a saved day, newest first, filtered
// on the server. It renews the page lease (not the 1 s poll lease).
func (s *Server) handleHistoryDay(w http.ResponseWriter, r *http.Request, f connFilter, kind connlog.Kind) {
	q := r.URL.Query()
	date := q.Get("date")
	if !connlog.ValidDate(date) {
		writeError(w, http.StatusBadRequest, "日期无效")
		return
	}
	limit, ok := queryInt(w, r, "limit", defDayRows, maxDayRows)
	if !ok {
		return
	}
	if limit == 0 {
		limit = defDayRows
	}
	s.renewConnPage(false)
	fs := &dayFacetSet{devices: map[string]dayFacet{}, routes: map[string]dayFacet{}}
	if kind == connlog.Closed {
		out := dayPayload[connRow]{Date: date, Rows: []connRow{}}
		names, pg, ok := s.readHistDay(w, r, f, kind, date, int(limit), fs)
		if !ok {
			return
		}
		for i := range pg.Rows {
			row := &pg.Rows[i]
			end := row.End.UTC()
			out.Rows = append(out.Rows, connRow{Seq: uint64(pg.Keys[i]) + 1, ID: row.ID, Device: names.histDevice(row),
				SourceIP: row.Src, Path: row.Path, Network: row.Net, Host: row.Host, IP: row.IP, Port: row.Port,
				RuleLabel: cmp.Or(row.Label, ruleLabel(row.Rule, names.st)), Rule: row.Rule, Route: names.histRoute(row.Route),
				Start: row.Start.UTC(), End: &end, DurationSec: int64(max(row.End.Sub(row.Start), 0) / time.Second),
				Up: row.Up, Down: row.Down})
		}
		out.fill(pg, fs)
		writeJSON(w, http.StatusOK, out)
		return
	}
	out := dayPayload[reqLogRow]{Date: date, Rows: []reqLogRow{}}
	names, pg, ok := s.readHistDay(w, r, f, kind, date, int(limit), fs)
	if !ok {
		return
	}
	for i := range pg.Rows {
		row := &pg.Rows[i]
		out.Rows = append(out.Rows, reqLogRow{Seq: uint64(pg.Keys[i]) + 1, Time: row.At.UTC(), Device: names.histDevice(row),
			SourceIP: row.Src, Network: row.Net, Host: row.Host, IP: row.IP, Port: row.Port,
			RuleLabel: cmp.Or(row.Label, ruleLabel(row.Rule, names.st)), Rule: row.Rule, Result: row.Result,
			Route: names.histRoute(row.Route), Error: failureText(row.Err), ErrorDetail: row.Err})
	}
	out.fill(pg, fs)
	writeJSON(w, http.StatusOK, out)
}

func (p *dayPayload[T]) fill(pg connlog.Page, fs *dayFacetSet) {
	p.NextCursor, p.Stopped, p.ScannedBytes, p.Damaged, p.Gone = pg.Next, pg.Stopped, pg.Scanned, pg.Damaged, pg.Gone
	p.Facets = fs.list()
	p.UTCOffsetMin = dayOffsetMin(p.Date, time.Local)
}

// dayOffsetMin is loc's UTC offset at noon of date, in minutes.
func dayOffsetMin(date string, loc *time.Location) int {
	t, err := time.ParseInLocation("2006-01-02", date, loc)
	if err != nil {
		return 0
	}
	_, off := t.Add(12 * time.Hour).Zone()
	return off / 60
}

// readHistDay reads one page; it writes the error response itself (ok
// false). No data dir: an empty page.
func (s *Server) readHistDay(w http.ResponseWriter, r *http.Request, f connFilter, kind connlog.Kind, date string, limit int,
	fs *dayFacetSet) (*connNames, connlog.Page, bool) {
	names := s.connNames(r.Context())
	if s.hist == nil {
		return names, connlog.Page{}, true
	}
	if date == s.hist.Status().Today {
		// the rows of the last second are on disk too
		fctx, cancel := context.WithTimeout(r.Context(), time.Second)
		_ = s.hist.Flush(fctx)
		cancel()
	}
	pg, err := s.hist.Read(r.Context(), connlog.Query{Kind: kind, Date: date, Cursor: r.URL.Query().Get("cursor"), Limit: limit,
		Seen:  fs.see,
		Match: func(row *connlog.Row) bool { return f.match(histKeys(row)) }})
	switch {
	case err == nil:
		return names, pg, true
	case errors.Is(err, connlog.ErrBadCursor):
		writeError(w, http.StatusBadRequest, "cursor 无效")
	case errors.Is(err, connlog.ErrBadDate):
		writeError(w, http.StatusBadRequest, "日期无效")
	case errors.Is(err, connlog.ErrBusy):
		writeErrorCode(w, http.StatusServiceUnavailable, "busy", "正在读取别的记录，稍后再试")
	case r.Context().Err() != nil:
		writeErrorCode(w, http.StatusServiceUnavailable, "busy", "读取被取消")
	default:
		s.log.Warn("connection history: read", "date", date, "err", err)
		writeError(w, http.StatusInternalServerError, "读取失败："+err.Error())
	}
	return nil, connlog.Page{}, false
}
