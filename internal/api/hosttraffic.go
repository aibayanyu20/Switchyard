package api

// v0.16 本机流量: this Switchyard host's own NIC counters (/proc/net/dev),
// sampled every 10 s while someone watches the "host" live topic, else
// every 60 s. Deltas go into the same hourly buckets and flush as the
// gateway traffic; counter resets (reboot, wrap) and interface changes are
// handled so a period total never double-counts or goes negative.
//
// On a one-armed 旁路由 LAN client traffic enters and leaves through the
// same NIC, so rx and tx both include proxied traffic: the figure is the NIC
// total, i.e. what a cloud provider meters.

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/store"
)

const (
	hostSampleFast = 10 * time.Second
	hostSampleSlow = 60 * time.Second
)

// netDevAll parses /proc/net/dev into iface -> {rx bytes, tx bytes}.
func (h *hostEnv) netDevAll() (map[string][2]uint64, bool) {
	b, err := h.readFile("/proc/net/dev")
	if err != nil {
		return nil, false
	}
	return parseNetDev(b), true
}

func parseNetDev(b []byte) map[string][2]uint64 {
	out := map[string][2]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[strings.TrimSpace(name)] = [2]uint64{rx, tx}
	}
	return out
}

// netDev returns the rx/tx byte counters of iface.
func (h *hostEnv) netDev(iface string) (rx, tx uint64, ok bool) {
	m, ok := h.netDevAll()
	if !ok {
		return 0, 0, false
	}
	v, ok := m[iface]
	return v[0], v[1], ok
}

// bootID identifies the current boot ("" when unknown).
func (h *hostEnv) bootID() string { return readTrim(h.readFile, "/proc/sys/kernel/random/boot_id") }

// countableIface reports whether iface may be metered (never the tun,
// loopback or container bridges).
func countableIface(name string) bool {
	return name != "" && name != "lo" && name != model.GatewayTunInterface &&
		!strings.HasPrefix(name, "docker") && !strings.HasPrefix(name, "veth") && !strings.HasPrefix(name, "br-")
}

// hostCounters is the sampler state (guarded by trafficAcc.mu).
type hostCounters struct {
	started   bool
	iface     string
	boot      string
	prev      [2]uint64
	prevOK    bool
	prevAt    time.Time
	available bool
	sampled   bool
	reason    string
	ifaceAuto bool
	ifaces    []string
	rate      [2]int64
	settings  store.HostTrafficSettings
}

// fillState copies the host counters into a flush's state.
func (h *hostCounters) fillState(st *store.TrafficState, saved store.TrafficState, savedOK bool) {
	if h.prevOK {
		st.HostIface, st.HostBootID, st.HostRx, st.HostTx, st.HostOK = h.iface, h.boot, int64(h.prev[0]), int64(h.prev[1]), true
		return
	}
	if savedOK {
		st.HostIface, st.HostBootID, st.HostRx, st.HostTx, st.HostOK = saved.HostIface, saved.HostBootID, saved.HostRx, saved.HostTx, saved.HostOK
	}
}

// pickHostIface chooses the metered interface: the configured one, else the
// default-route interface, else the LAN interface.
// err is a failed settings read: the caller must not guess an interface
// then (a guess that differs from the real one re-baselines the counters
// twice and loses the traffic in between).
func (s *Server) pickHostIface(ctx context.Context, set store.HostTrafficSettings, have map[string][2]uint64) (iface string, auto bool, err error) {
	if set.Iface != "" {
		return set.Iface, false, nil
	}
	if n := s.host.defaultRouteIface(); countableIface(n) {
		if _, ok := have[n]; ok {
			return n, true, nil
		}
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return "", true, err
	}
	if n := s.host.detectLAN(st.Gateway).iface; countableIface(n) {
		if _, ok := have[n]; ok {
			return n, true, nil
		}
	}
	return "", true, nil
}

// counterDelta is cur-prev per direction, or cur when the counter went
// backwards (wrap / reset).
func counterDelta(cur, prev [2]uint64) [2]int64 {
	var d [2]int64
	for i := range 2 {
		if cur[i] >= prev[i] {
			d[i] = int64(cur[i] - prev[i])
		} else {
			d[i] = int64(cur[i])
		}
	}
	return d
}

// sampleHost takes one sample and records its delta. Samples are
// serialized (the poller and FlushTraffic at shutdown may both sample):
// reading the counters and storing them as prev must be one step, or an
// older reading stored after a newer one looks like a counter reset and
// credits the whole since-boot counter again. A sample whose settings
// cannot be read is skipped (state unchanged): the next one covers its
// interval, while a guessed interface would re-baseline and lose it.
func (s *Server) sampleHost(ctx context.Context) {
	a := s.traffic
	a.hostSampleMu.Lock()
	defer a.hostSampleMu.Unlock()
	a.loadState(ctx)
	now := s.now()
	a.ensureToday(ctx, now)
	set, err := s.st.HostTrafficSettings(ctx)
	if err != nil {
		s.log.Debug("host traffic: read settings; sample skipped", "err", err)
		return
	}
	all, ok := s.host.netDevAll()
	var names []string
	for n := range all {
		if countableIface(n) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var iface string
	auto := true
	if ok {
		if iface, auto, err = s.pickHostIface(ctx, set, all); err != nil {
			s.log.Debug("host traffic: read settings; sample skipped", "err", err)
			return
		}
	}
	boot := s.host.bootID()

	a.mu.Lock()
	defer a.mu.Unlock()
	h := &a.host
	h.settings, h.ifaces, h.ifaceAuto, h.sampled = set, names, auto, true
	h.rate = [2]int64{}
	if !ok {
		h.available, h.reason = false, "本机流量统计只支持 Linux"
		return
	}
	cur, found := all[iface]
	if iface == "" || !found {
		h.available = false
		h.reason = "找不到网卡 " + iface
		if iface == "" {
			h.reason = "找不到可统计的网卡"
		}
		h.prevOK = false
		h.iface = iface
		return
	}
	h.available, h.reason = true, ""
	var d [2]int64
	switch {
	case !h.started:
		// First sample of this process: bridge from the last flush.
		sv := a.saved
		if a.savedOK && sv.HostOK {
			switch {
			case sv.HostBootID != "" && boot != "" && sv.HostBootID != boot:
				d = [2]int64{int64(cur[0]), int64(cur[1])} // rebooted after our last save
			case sv.HostIface == iface:
				d = counterDelta(cur, [2]uint64{uint64(max(sv.HostRx, 0)), uint64(max(sv.HostTx, 0))})
			}
		}
	case !h.prevOK || h.iface != iface:
		// interface changed (or came back): new baseline
	case h.boot != "" && boot != "" && h.boot != boot:
		d = [2]int64{int64(cur[0]), int64(cur[1])}
	default:
		d = counterDelta(cur, h.prev)
		if el := now.Sub(h.prevAt).Seconds(); el > 0 {
			h.rate = [2]int64{int64(float64(d[0]) / el), int64(float64(d[1]) / el)}
		}
	}
	h.started = true
	h.iface, h.boot, h.prev, h.prevOK, h.prevAt = iface, boot, cur, true, now
	if d[0] == 0 && d[1] == 0 {
		return
	}
	hr := hourOf(now)
	x := a.pHost[hr]
	x.Iface = iface
	x.RX += d[0]
	x.TX += d[1]
	a.pHost[hr] = x
	a.todayHost[0] += d[0]
	a.todayHost[1] += d[1]
}

// RunHostTraffic samples this host's NIC until ctx is done: every 10 s
// while the "host" topic has subscribers, else every 60 s.
func (s *Server) RunHostTraffic(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.hostKick:
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
		}
		s.sampleHost(ctx)
		s.live.publish(topicHost, func() any { return s.hostStatus(ctx) })
		d := s.hostSlow
		if s.live.subscribed(topicHost) {
			d = s.hostFast
		}
		t.Reset(d)
	}
}

type hostTrafficStatus struct {
	Available  bool                      `json:"available"`
	Reason     string                    `json:"reason,omitempty"`
	Iface      string                    `json:"iface"`
	IfaceAuto  bool                      `json:"ifaceAuto"`
	Interfaces []string                  `json:"interfaces"`
	RxRate     int64                     `json:"rxRate"`
	TxRate     int64                     `json:"txRate"`
	Today      rxTx                      `json:"today"`
	Settings   store.HostTrafficSettings `json:"settings"`
	Quota      quotaStatus               `json:"quota"`
}

type rxTx struct {
	Rx int64 `json:"rx"`
	Tx int64 `json:"tx"`
}

// hostQuotaNow computes this host's quota status (persisted + pending).
func (s *Server) hostQuotaNow(ctx context.Context, set store.HostTrafficSettings) quotaStatus {
	now := s.now()
	start, _ := periodFor(now, set.ResetDay)
	rx, tx, _ := s.st.HostTrafficSince(ctx, start)
	for h, b := range s.traffic.pendingCopy().Host {
		if h >= hourOf(start) {
			rx += b.RX
			tx += b.TX
		}
	}
	return computeQuota(now, quotaSettings{QuotaGB: set.QuotaGB, Mode: set.TrafficMode, WarnPercents: set.WarnPercents, ResetDay: set.ResetDay}, rx, tx)
}

// hostStatus is the "host" topic payload (the sampler's last state plus the
// period quota).
func (s *Server) hostStatus(ctx context.Context) hostTrafficStatus {
	a := s.traffic
	a.mu.Lock()
	h := a.host
	today := a.todayHost
	a.mu.Unlock()
	// Settings are read fresh (one kv read): a PUT shows at once.
	set := h.settings
	if v, err := s.st.HostTrafficSettings(ctx); err == nil {
		set = v
	} else if !h.sampled {
		set = store.DefaultHostTrafficSettings()
	}
	out := hostTrafficStatus{Available: h.available, Reason: h.reason, Iface: h.iface, IfaceAuto: h.ifaceAuto,
		Interfaces: slices.Clone(h.ifaces), RxRate: h.rate[0], TxRate: h.rate[1],
		Today: rxTx{today[0], today[1]}, Settings: set}
	if out.Interfaces == nil {
		out.Interfaces = []string{}
	}
	if !h.sampled {
		out.Reason = "正在读取网卡流量"
	}
	out.Quota = s.hostQuotaNow(ctx, set)
	return out
}

// evaluateHostQuota refreshes the host_quota alert. Callers hold quotaMu.
func (s *Server) evaluateHostQuota(ctx context.Context) {
	set, err := s.st.HostTrafficSettings(ctx)
	if err != nil {
		return
	}
	s.traffic.mu.Lock()
	avail := s.traffic.host.available
	s.traffic.mu.Unlock()
	if set.QuotaGB <= 0 || !avail {
		_ = s.st.ClearAlert(ctx, alertHostQuota, hostAlertRef)
		return
	}
	st := s.hostQuotaNow(ctx, set)
	s.applyQuotaAlert(ctx, alertHostQuota, hostAlertRef, "本机", set.QuotaGB, st, true)
}

func (s *Server) handleTrafficHost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rg := parseRange(r.URL.Query().Get("range"), s.now())
	pts, err := s.st.HostTraffic(ctx, rg.From, rg.To, rg.Step)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	by := map[int64]int{}
	for i, p := range pts {
		by[p.At.Unix()] = i
	}
	for hr, b := range s.traffic.pendingCopy().Host {
		if hr < rg.From.Unix() || hr >= rg.To.Unix() {
			continue
		}
		k := hr / rg.Step * rg.Step
		i, ok := by[k]
		if !ok {
			pts = append(pts, store.HostTrafficPoint{At: time.Unix(k, 0).UTC()})
			i = len(pts) - 1
			by[k] = i
		}
		pts[i].RX += b.RX
		pts[i].TX += b.TX
	}
	slices.SortFunc(pts, func(a, b store.HostTrafficPoint) int { return a.At.Compare(b.At) })
	st := s.hostStatus(ctx)
	writeJSON(w, http.StatusOK, struct {
		hostTrafficStatus
		Step   int64                    `json:"step"`
		Points []store.HostTrafficPoint `json:"points"`
	}{st, rg.Step, pts})
}

func (s *Server) handleGetHostTrafficSettings(w http.ResponseWriter, r *http.Request) {
	set, err := s.st.HostTrafficSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) handlePutHostTrafficSettings(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Iface        *string `json:"iface"`
		QuotaGB      *int    `json:"quotaGb"`
		TrafficMode  *string `json:"trafficMode"`
		WarnPercents *[]int  `json:"warnPercents"`
		ResetDay     *int    `json:"resetDay"`
	}
	if !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	set, err := s.st.HostTrafficSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if b.Iface != nil {
		name := strings.TrimSpace(*b.Iface)
		if name != "" {
			ok := false
			if ifs, err := s.host.interfaces(); err == nil {
				for _, i := range ifs {
					ok = ok || i.Name == name
				}
			}
			if !ok {
				writeProblems(w, "找不到网卡", nil)
				return
			}
		}
		set.Iface = name
	}
	if b.QuotaGB != nil {
		if *b.QuotaGB < 0 || *b.QuotaGB > 1<<20 {
			writeProblems(w, "流量额度无效", nil)
			return
		}
		set.QuotaGB = *b.QuotaGB
	}
	if b.ResetDay != nil {
		if *b.ResetDay < 1 || *b.ResetDay > 28 {
			writeProblems(w, "重置日只能是 1-28", nil)
			return
		}
		set.ResetDay = *b.ResetDay
	}
	mode, pcts := set.TrafficMode, set.WarnPercents
	if b.TrafficMode != nil {
		mode = *b.TrafficMode
	}
	if b.WarnPercents != nil {
		pcts = *b.WarnPercents
	}
	sorted, problem := validateQuotaFields(mode, pcts)
	if problem != "" {
		writeProblems(w, problem, nil)
		return
	}
	set.TrafficMode, set.WarnPercents = mode, sorted
	if err := s.st.SetHostTrafficSettings(ctx, set); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
	select {
	case s.hostKick <- struct{}{}: // pick up a new interface now
	default:
	}
	go s.evaluateQuotas(context.WithoutCancel(ctx))
}
