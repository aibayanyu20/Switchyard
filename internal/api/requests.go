package api

// 待处理请求 (v0.25): which sites had no rule, were blocked by one or could not
// be reached. internal/reqlog reads them from the log stream of the running
// sing-box (proxy port and 旁路由 alike); only devices the user switched it on
// for are recorded.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/reqlog"
	"switchyard/internal/store"
	"switchyard/internal/subscribe"
)

const (
	requestFlushEvery = 30 * time.Second
	requestPruneEvery = time.Hour
	requestRetryMin   = 2 * time.Second
	requestRetryMax   = 30 * time.Second
	maxPendingRows    = 2000
	maxPendingIPs     = 500 // of them: peers of a download must not crowd out the names
	maxRequestLine    = 1 << 20
	// minFailures: one failed connection is usually the network, not the rules
	minFailures      = 2
	maxRequestSites  = 500
	maxRequestIPs    = 200
	maxHostsPerSite  = 20
	neighbourRefresh = 30 * time.Second
	neighbourRetry   = 2 * time.Second
	// dnsFailGap: one lookup asks for A, AAAA and HTTPS and is sent again
	dnsFailGap  = 10 * time.Second
	maxDNSFails = 2000
)

// requestCollector holds what was read since the last flush.
type requestCollector struct {
	// store is held while rows are written or dropped and while the settings
	// change: a write on its way must not bring back what was just deleted
	store sync.Mutex

	mu        sync.Mutex
	cfg       store.RequestLogSettings
	ignored   map[string]bool
	pending   map[store.RequestKey]*store.RequestRow
	ips       int // of pending, the bare addresses
	connected bool

	kick chan struct{} // the settings changed: (re)start the reader
	// wake (v0.32) starts an idle reader and never restarts a running one
	// (the 连接 page opening, background recording switched on)
	wake chan struct{}

	// only used by the goroutine that reads the stream
	neigh    *neighbours
	neighAt  time.Time
	dnsFails map[store.RequestKey]time.Time // last counted

	catMu  sync.Mutex
	cat    *categoryIndex
	catKey string
}

func newRequestCollector() *requestCollector {
	return &requestCollector{ignored: map[string]bool{}, pending: map[store.RequestKey]*store.RequestRow{},
		dnsFails: map[store.RequestKey]time.Time{}, kick: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
}

// siteOf groups the subdomains of a name: its registrable domain. A name that
// is a public suffix itself, and an IP address, stay as they are.
func siteOf(host string) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	if s, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return s
	}
	return host
}

// loadRequestLog reads the settings into the collector.
func (s *Server) loadRequestLog(ctx context.Context) error {
	cfg, err := s.st.GetRequestLog(ctx)
	if err != nil {
		return err
	}
	ign, err := s.st.IgnoredSites(ctx)
	if err != nil {
		return err
	}
	c := s.reqs
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg, c.ignored = cfg, map[string]bool{}
	for _, x := range ign {
		c.ignored[x] = true
	}
	for k, r := range c.pending {
		if !cfg.Covers(k.DeviceID) || c.ignored[r.Site] {
			delete(c.pending, k)
			if r.IsIP {
				c.ips--
			}
		}
	}
	return nil
}

// RunRequestLog collects requests until ctx is cancelled. While nobody wants
// them (待处理请求 off, and v0.32 请求日志 neither recorded in the background
// nor asked for by an open 连接 page) nothing is read.
func (s *Server) RunRequestLog(ctx context.Context) {
	if err := s.loadRequestLog(ctx); err != nil {
		s.log.Error("request log settings", "err", err)
	}
	go s.flushRequestsLoop(ctx)
	wait := requestRetryMin
	for ctx.Err() == nil {
		if !s.requestStreamWanted() || s.clash == "" {
			select {
			case <-ctx.Done():
				return
			case <-s.reqs.kick:
			case <-s.reqs.wake:
			}
			continue
		}
		sctx, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			t := time.NewTicker(s.connWantEvery)
			defer t.Stop()
			for {
				select {
				case <-sctx.Done():
					return
				case <-s.reqs.kick:
					cancel()
					return
				case <-t.C:
					if !s.requestStreamWanted() {
						cancel()
						return
					}
				}
			}
		}()
		err := s.readRequestStream(sctx)
		kicked := sctx.Err() != nil
		cancel()
		<-stopped
		was := s.setRequestStream(false)
		if ctx.Err() != nil {
			break
		}
		if kicked {
			wait = requestRetryMin
			continue
		}
		s.log.Debug("request log stream ended", "err", err)
		if was { // a restart for a new config takes a moment only
			wait = requestRetryMin
		}
		select {
		case <-ctx.Done():
		case <-s.reqs.kick:
			wait = requestRetryMin
		case <-s.reqs.wake:
			wait = requestRetryMin
		case <-time.After(wait):
			wait = min(wait*2, requestRetryMax)
		}
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = s.flushRequests(fctx)
}

func (s *Server) flushRequestsLoop(ctx context.Context) {
	t := time.NewTicker(requestFlushEvery)
	defer t.Stop()
	var pruned time.Time
	for {
		if time.Since(pruned) >= requestPruneEvery {
			pruned = time.Now()
			if err := s.st.PruneRequests(ctx, s.now().Add(-store.RequestsKept)); err != nil && ctx.Err() == nil {
				s.log.Warn("prune request log", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.flushRequests(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("save request log", "err", err)
			}
		}
	}
}

// setRequestStream returns what it was before.
func (s *Server) setRequestStream(on bool) (was bool) {
	s.reqs.mu.Lock()
	defer s.reqs.mu.Unlock()
	was, s.reqs.connected = s.reqs.connected, on
	return was
}

// readRequestStream reads sing-box's log until it ends. sing-box closes it
// when it restarts for a new config.
func (s *Server) readRequestStream(ctx context.Context) error {
	// sing-box sends the response header with the first line only, which can
	// take a while in a quiet network: connected is when the request is out
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) { s.setRequestStream(i.Err == nil) }})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.clash+"/logs?level=debug", nil)
	if err != nil {
		return err
	}
	if s.secret != "" {
		req.Header.Set("Authorization", "Bearer "+s.secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("clash api /logs: HTTP %d", res.StatusCode)
	}
	p := reqlog.NewParser()
	p.OnRequest = func(e reqlog.Event) { s.logRequest(ctx, e) } // v0.32 请求日志
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 64<<10), maxRequestLine)
	for sc.Scan() {
		var l struct {
			Payload string `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if e, ok := p.Feed(time.Now(), l.Payload); ok {
			s.recordRequest(ctx, e)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("stream closed")
}

// requestDevice is who made the request (0 = a LAN client that is no device).
func (s *Server) requestDevice(ctx context.Context, e reqlog.Event) (int64, bool) {
	devs, _, err := s.cachedCfg(ctx)
	if err != nil {
		return 0, false
	}
	find := func(is func(model.Device) bool) (int64, bool) {
		i := slices.IndexFunc(devs, is)
		if i < 0 || !devs[i].Enabled { // a disabled device is blocked on purpose
			return 0, false
		}
		return devs[i].ID, true
	}
	switch {
	case e.User != "":
		return find(func(d model.Device) bool { return d.Username == e.User })
	case e.RuleMAC != "":
		return find(func(d model.Device) bool { return d.MatchesSourceMAC(e.RuleMAC) })
	case e.RuleNet.IsValid():
		// the rule of a device names exactly one of its addresses, any other
		// is the rule for the rest of the network
		own := func(d model.Device) bool {
			return slices.ContainsFunc(d.SourceIPs, func(x string) bool {
				p, err := model.SourcePrefix(x)
				return err == nil && p.Masked() == e.RuleNet
			})
		}
		if slices.ContainsFunc(devs, own) {
			return find(own)
		}
		return 0, true
	}
	c := s.reqs
	if c.neigh == nil || time.Since(c.neighAt) > neighbourRefresh {
		c.neigh, c.neighAt = s.host.newNeighbours(), time.Now()
	}
	_, _, lan := s.gw.get()
	g := &gatewayAttribution{lan: lanPrefixes(lan), neigh: c.neigh}
	for _, d := range devs {
		if d.GatewayIdentified() {
			g.devices = append(g.devices, d)
		}
	}
	u, ok := g.device(e.Source)
	if !ok && slices.ContainsFunc(g.devices, func(d model.Device) bool { return len(d.SourceMACs) > 0 }) && c.neigh.lookup(e.Source) == "" {
		// not in the table yet: it may well be one of the devices known by MAC
		if time.Since(c.neighAt) < neighbourRetry {
			return 0, false
		}
		c.neigh, c.neighAt = s.host.newNeighbours(), time.Now()
		g.neigh = c.neigh
		if u, ok = g.device(e.Source); !ok && c.neigh.lookup(e.Source) == "" {
			return 0, false
		}
	}
	if ok {
		return find(func(d model.Device) bool { return d.Username == u })
	}
	return 0, g.inLAN(e.Source)
}

// recordRequest adds e to what the next flush writes. It is only called from
// the stream's goroutine.
func (s *Server) recordRequest(ctx context.Context, e reqlog.Event) {
	s.reqs.mu.Lock()
	on := s.reqs.cfg.Enabled
	s.reqs.mu.Unlock()
	if !on { // the stream is read for 请求日志 only
		return
	}
	id, ok := s.requestDevice(ctx, e)
	if !ok {
		return
	}
	if id == 0 && e.Kind == reqlog.Unmatched && e.Outbound == "block" {
		return // 未登记设备 are blocked altogether: no rule changes that
	}
	host := e.Host
	if host == "" {
		host = e.IP.String()
	}
	r := store.RequestRow{RequestKey: store.RequestKey{DeviceID: id, Kind: string(e.Kind), Host: host}, Site: siteOf(host), IsIP: e.Host == "",
		Port: e.Port, Network: e.Network, Rule: cut(e.Rule, 400), Error: cut(e.Error, 300)}
	if e.Source.IsValid() {
		r.Source = e.Source.String()
	}
	if e.IP.IsValid() {
		r.IP = e.IP.String()
	}
	if ref, ok := compiler.RefFromTag(e.Outbound); ok {
		r.Outbound = string(ref)
	}
	now := s.now()
	c := s.reqs
	if strings.HasPrefix(e.Error, "dns: ") {
		if at, ok := c.dnsFails[r.RequestKey]; ok && now.Sub(at) < dnsFailGap {
			return
		}
		if len(c.dnsFails) >= maxDNSFails {
			clear(c.dnsFails)
		}
		c.dnsFails[r.RequestKey] = now
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Covers(id) || c.ignored[r.Site] {
		return
	}
	old := c.pending[r.RequestKey]
	if old == nil {
		if len(c.pending) >= maxPendingRows || r.IsIP && c.ips >= maxPendingIPs {
			return
		}
		if r.IsIP {
			c.ips++
		}
	}
	r.Hits, r.FirstSeen, r.LastSeen = 1, now, now
	if e.Kind == reqlog.Failed && e.Fallback {
		r.NoRule = 1
	}
	if old != nil {
		r.Hits, r.NoRule, r.FirstSeen = old.Hits+1, old.NoRule+r.NoRule, old.FirstSeen
	}
	c.pending[r.RequestKey] = &r
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// flushRequests writes the pending rows. When that fails they are lost: it is
// a log, and holding on to them would only let them pile up.
func (s *Server) flushRequests(ctx context.Context) error {
	s.reqs.store.Lock()
	defer s.reqs.store.Unlock()
	return s.flushRequestsLocked(ctx)
}

func (s *Server) flushRequestsLocked(ctx context.Context) error {
	c := s.reqs
	c.mu.Lock()
	rows := make([]store.RequestRow, 0, len(c.pending))
	for _, r := range c.pending {
		rows = append(rows, *r)
	}
	clear(c.pending)
	c.ips = 0
	c.mu.Unlock()
	return s.st.AddRequests(ctx, rows)
}

// ---------------------------------------------------------------------------
// GET /api/requests
// ---------------------------------------------------------------------------

type requestHost struct {
	Host     string    `json:"host"`
	Port     int       `json:"port,omitempty"`
	Network  string    `json:"network,omitempty"`
	IP       string    `json:"ip,omitempty"`
	Hits     int64     `json:"hits"`
	LastSeen time.Time `json:"lastSeen"`
}

// requestSite is one line of the page: a site, per device and kind.
type requestSite struct {
	DeviceID   int64             `json:"deviceId"` // 0 = 其他设备
	DeviceName string            `json:"deviceName"`
	Kind       string            `json:"kind"`
	Site       string            `json:"site"`
	IsIP       bool              `json:"isIp"`
	Hits       int64             `json:"hits"`
	FirstSeen  time.Time         `json:"firstSeen"`
	LastSeen   time.Time         `json:"lastSeen"`
	Source     string            `json:"source,omitempty"`
	Outbound   model.OutboundRef `json:"outbound"`       // "" = a group with 备用节点
	Rule       string            `json:"rule,omitempty"` // what matched, in words (blocked, failed)
	Error      string            `json:"error,omitempty"`
	Hosts      []requestHost     `json:"hosts"` // latest first, at most 20
	HostCount  int               `json:"hostCount"`
	// Category is the built-in category the site belongs to.
	Category *requestCategory `json:"category,omitempty"`
}

type requestCategory struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Suggest is where the category usually goes: direct | proxy | block | ai.
	Suggest string `json:"suggest"`
}

type requestList struct {
	Settings store.RequestLogSettings `json:"settings"`
	// Reading: connected to sing-box's log right now.
	Reading   bool          `json:"reading"`
	Sites     []requestSite `json:"sites"`
	Truncated bool          `json:"truncated"`
	Ignored   []string      `json:"ignored"`
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.flushRequests(ctxNoCancel(r)); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	out := requestList{Sites: []requestSite{}}
	var err error
	if out.Settings, err = s.st.GetRequestLog(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if out.Ignored, err = s.st.IgnoredSites(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	rows, err := s.st.ListRequests(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	global, err := s.st.GetGlobalRules(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	rows = slices.DeleteFunc(rows, func(r store.RequestRow) bool {
		d, ok := requestDeviceModel(devs, st, r.DeviceID)
		return !ok || r.Kind == string(reqlog.Blocked) && blockedOnPurpose(d, global, r.Host)
	})
	names := map[int64]string{0: otherDevices}
	for _, d := range devs {
		names[d.ID] = d.Name
	}
	s.reqs.mu.Lock()
	// v0.32: the stream may also be read for 请求日志 only
	out.Reading = s.reqs.connected && out.Settings.Enabled
	s.reqs.mu.Unlock()
	out.Sites = groupRequests(rows, names, s.now().Add(-store.RequestsKept), st)
	named, ips := 0, 0
	out.Sites = slices.DeleteFunc(out.Sites, func(x requestSite) bool {
		n, limit := &named, maxRequestSites
		if x.IsIP {
			n, limit = &ips, maxRequestIPs
		}
		*n++
		out.Truncated = out.Truncated || *n > limit
		return *n > limit
	})
	if len(out.Sites) > 0 {
		idx := s.requestCategories()
		for i := range out.Sites {
			x := &out.Sites[i]
			if !x.IsIP {
				x.Category = idx.find(x.Hosts[0].Host)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// groupRequests merges the rows (latest first) of a site.
func groupRequests(rows []store.RequestRow, names map[int64]string, since time.Time, st model.Settings) []requestSite {
	type key struct {
		dev        int64
		kind, site string
	}
	at := map[key]int{}
	out := []requestSite{}
	for _, r := range rows {
		name, ok := names[r.DeviceID]
		if !ok || r.LastSeen.Before(since) {
			continue
		}
		k := key{r.DeviceID, r.Kind, r.Site}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			x := requestSite{DeviceID: r.DeviceID, DeviceName: name, Kind: r.Kind, Site: r.Site, IsIP: r.IsIP,
				FirstSeen: r.FirstSeen, LastSeen: r.LastSeen, Source: r.Source, Outbound: model.OutboundRef(r.Outbound),
				Error: failureText(r.Error), Hosts: []requestHost{}}
			if r.Kind != string(reqlog.Unmatched) {
				x.Rule = ruleText(r.Rule, st)
			}
			out = append(out, x)
		}
		x := &out[i]
		x.Hits += r.Hits
		x.HostCount++
		if r.FirstSeen.Before(x.FirstSeen) {
			x.FirstSeen = r.FirstSeen
		}
		if len(x.Hosts) < maxHostsPerSite {
			x.Hosts = append(x.Hosts, requestHost{Host: r.Host, Port: r.Port, Network: r.Network, IP: r.IP, Hits: r.Hits, LastSeen: r.LastSeen})
		}
	}
	out = slices.DeleteFunc(out, func(x requestSite) bool { return x.Kind == string(reqlog.Failed) && x.Hits < minFailures })
	// A request that no rule matched and that then failed is listed once, as a
	// failure, but only while every request of that site failed. (A failed DNS
	// query never became a request.)
	listed := map[key]bool{}
	for _, x := range out {
		listed[key{x.DeviceID, x.Kind, x.Site}] = true
	}
	failures := map[store.RequestKey]int64{}
	for _, r := range rows {
		if r.Kind == string(reqlog.Failed) && listed[key{r.DeviceID, r.Kind, r.Site}] {
			failures[store.RequestKey{DeviceID: r.DeviceID, Host: r.Host}] = r.NoRule
		}
	}
	works := map[key]bool{}
	for _, r := range rows {
		if r.Kind == string(reqlog.Unmatched) && r.Hits > failures[store.RequestKey{DeviceID: r.DeviceID, Host: r.Host}] {
			works[key{r.DeviceID, r.Kind, r.Site}] = true
		}
	}
	return slices.DeleteFunc(out, func(x requestSite) bool {
		return x.Kind == string(reqlog.Unmatched) && !works[key{x.DeviceID, x.Kind, x.Site}]
	})
}

// failureText says in plain words why a connection failed.
func failureText(e string) string {
	if e == "" {
		return ""
	}
	l := strings.ToLower(e)
	has := func(list ...string) bool {
		return slices.ContainsFunc(list, func(x string) bool { return strings.Contains(l, x) })
	}
	switch {
	case strings.HasPrefix(l, "dns: ") || has("lookup ", "empty result", "no such host"):
		return "域名解析失败"
	case has("timeout", "deadline exceeded", "timed out"):
		return "连接超时"
	case has("connection refused"):
		return "对方拒绝连接"
	case has("connection reset", "broken pipe"):
		return "连接被中断"
	case has("no route to host", "network is unreachable", "host is unreachable"):
		return "网络不通"
	case has("tls", "certificate", "reality"):
		return "加密握手失败"
	}
	return "连接失败"
}

// ruleText names the matched rule the way the panel does: its categories and
// rule sets, else its first condition.
func ruleText(rule string, st model.Settings) string {
	if _, inner, ok := strings.Cut(rule, " && "); ok {
		rule = inner
	}
	var names []string
	first := ""
	for _, tok := range splitRule(rule) {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, "[]")
		switch k {
		case "inbound", "auth_user", "source_ip_cidr", "source_mac_address":
		case "rule_set":
			for _, t := range strings.Fields(v) {
				if n := setLabel(t, st); !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		default:
			if first == "" {
				first = v
			}
		}
	}
	if len(names) > 0 {
		return strings.Join(names, "、")
	}
	return cut(first, 80)
}

// splitRule splits at the spaces outside of [...].
func splitRule(s string) []string {
	depth := 0
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case '[':
			depth++
		case ']':
			depth = max(0, depth-1)
		}
		return r == ' ' && depth == 0
	})
}

func setLabel(tag string, st model.Settings) string {
	n, ok := compiler.UserRuleSetName(tag) // either half of a set
	if !ok {
		return strings.Replace(tag, "-", ":", 1) // geosite-cn
	}
	if rs, ok := st.RuleSetByName(n); ok && rs.Label != "" {
		return rs.Label
	}
	return n
}

// ---------------------------------------------------------------------------
// the category of a site
// ---------------------------------------------------------------------------

// categoryIndex finds the first built-in category that has a name. Regular
// expressions are not looked at.
type categoryIndex struct {
	exact, suffix map[string]int
	keywords      []string
	keywordCat    []int
}

func (x *categoryIndex) find(host string) *requestCategory {
	if x == nil {
		return nil
	}
	best := len(model.Catalog)
	if i, ok := x.exact[host]; ok {
		best = min(best, i)
	}
	for d := host; ; {
		if i, ok := x.suffix[d]; ok {
			best = min(best, i)
		}
		_, rest, ok := strings.Cut(d, ".")
		if !ok {
			break
		}
		d = rest
	}
	for k, w := range x.keywords {
		if x.keywordCat[k] < best && strings.Contains(host, w) {
			best = x.keywordCat[k]
		}
	}
	if best == len(model.Catalog) {
		return nil
	}
	c := model.Catalog[best]
	return &requestCategory{Name: c.Name, Label: c.Label, Suggest: c.Suggest}
}

// requestCategories returns the index, rebuilt when a list changed.
func (s *Server) requestCategories() *categoryIndex {
	if s.lists == nil {
		return nil
	}
	c := s.reqs
	c.catMu.Lock()
	defer c.catMu.Unlock()
	key := ""
	for _, x := range model.Catalog {
		if fi, err := os.Stat(s.lists.Path("user-" + x.Name)); err == nil {
			key += fmt.Sprint(fi.ModTime().UnixNano(), fi.Size(), ",")
		}
	}
	if c.cat != nil && c.catKey == key {
		return c.cat
	}
	idx := &categoryIndex{exact: map[string]int{}, suffix: map[string]int{}}
	put := func(m map[string]int, k string, i int) {
		if _, ok := m[k]; !ok {
			m[k] = i
		}
	}
	for i, x := range model.Catalog {
		b, err := os.ReadFile(s.lists.Path("user-" + x.Name))
		if err != nil {
			continue
		}
		src, err := subscribe.ParseRuleSetSource(b)
		if err != nil {
			continue
		}
		for _, r := range src.Rules {
			for _, d := range r.Domain {
				put(idx.exact, d, i)
			}
			for _, d := range r.DomainSuffix {
				put(idx.suffix, strings.TrimPrefix(d, "."), i)
			}
			for _, w := range r.DomainKeyword {
				idx.keywords, idx.keywordCat = append(idx.keywords, w), append(idx.keywordCat, i)
			}
		}
	}
	c.cat, c.catKey = idx, key
	return idx
}

// ---------------------------------------------------------------------------
// settings, ignoring, clearing
// ---------------------------------------------------------------------------

func (s *Server) handlePutRequestSettings(w http.ResponseWriter, r *http.Request) {
	var b store.RequestLogSettings
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	ids := []int64{}
	for _, d := range devs {
		if slices.Contains(b.DeviceIDs, d.ID) {
			ids = append(ids, d.ID)
		}
	}
	b.DeviceIDs = ids
	if b.Enabled && len(ids) == 0 && !b.Unknown {
		writeProblems(w, "请至少选择一台设备", nil)
		return
	}
	s.reqs.store.Lock()
	defer s.reqs.store.Unlock()
	// What is pending was collected under the old settings: write it first, so
	// that the rows no longer covered are dropped with the others.
	if err := s.flushRequestsLocked(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.st.SetRequestLog(ctx, b); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.loadRequestLog(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	select {
	case s.reqs.kick <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": b})
}

// cleanSite checks a site name from the browser.
func cleanSite(x string) string {
	if a, err := netip.ParseAddr(strings.TrimSpace(x)); err == nil {
		return a.Unmap().String()
	}
	return reqlog.CleanHost(x)
}

func (s *Server) handleIgnoreRequests(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Sites []string `json:"sites"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	var sites []string
	for _, x := range b.Sites {
		if x = cleanSite(x); x == "" {
			writeProblems(w, "网站名称无效", nil)
			return
		}
		sites = append(sites, x)
	}
	if len(sites) == 0 || len(sites) > maxRequestSites {
		writeProblems(w, fmt.Sprintf("请选择 1-%d 个网站", maxRequestSites), nil)
		return
	}
	ctx := ctxNoCancel(r)
	s.reqs.store.Lock()
	defer s.reqs.store.Unlock()
	if err := s.flushRequestsLocked(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.st.IgnoreSites(ctx, sites, s.now()); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.loadRequestLog(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) handleUnignoreRequest(w http.ResponseWriter, r *http.Request) {
	ctx := ctxNoCancel(r)
	s.reqs.store.Lock()
	defer s.reqs.store.Unlock()
	if err := s.st.UnignoreSite(ctx, cleanSite(r.PathValue("site"))); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if err := s.loadRequestLog(ctx); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleClearRequests empties the list, or only one kind of it.
func (s *Server) handleClearRequests(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != "" && !reqlog.Kind(kind).Valid() {
		writeProblems(w, "类型无效", nil)
		return
	}
	s.forgetRequests(w, ctxNoCancel(r), func(x store.RequestRow) bool { return kind == "" || x.Kind == kind })
}

func (s *Server) forgetRequests(w http.ResponseWriter, ctx context.Context, drop func(store.RequestRow) bool) {
	if err := s.dropRequests(ctx, drop); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) dropRequests(ctx context.Context, drop func(store.RequestRow) bool) error {
	s.reqs.store.Lock()
	defer s.reqs.store.Unlock()
	if err := s.flushRequestsLocked(ctx); err != nil {
		return err
	}
	rows, err := s.st.ListRequests(ctx)
	if err != nil {
		return err
	}
	var keys []store.RequestKey
	for _, x := range rows {
		if drop(x) {
			keys = append(keys, x.RequestKey)
		}
	}
	return s.st.DeleteRequests(ctx, keys)
}
