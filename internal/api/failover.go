package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/runtime"
)

// 备用节点 failover controller (v0.16). The compiled config holds one
// sing-box selector per distinct [primary, backups...] list (compiler
// FailoverGroups). This controller probes every member through the Clash
// API delay test, keeps a small health state per member, and points each
// selector at its highest-priority healthy member with PUT /proxies/{tag}
// (no restart). When every member is down the selector stays on the
// primary: traffic fails, it never goes direct.

const (
	failoverInterval  = 20 * time.Second
	failoverFirst     = 5 * time.Second // first tick after start
	failoverTimeout   = 5 * time.Second // per delay test
	failoverDownAfter = 2               // consecutive failures → down
	failoverUpAfter   = 2               // consecutive successes → up
	failoverWorkers   = 8
	// A 自动测速 selector (v0.20) leaves a working member only for one that
	// was clearly faster several rounds in a row: every switch cuts the
	// connections of the old member.
	fastestMinGainMs = 50
	fastestRounds    = 3
	latencyExcluded  = -2 // a disabled backup: never chosen, left at once
	// failoverSettle delays the tick a kick (apply) asks for, so a burst
	// of applies is probed once and the new sing-box has its API up.
	failoverSettle = time.Second
)

// Member health states.
const (
	healthUnknown = "unknown"
	healthUp      = "up"
	healthDown    = "down"
)

// memberHealth is the in-memory health of one member tag ("node-3").
type memberHealth struct {
	state     string
	okRun     int
	failRun   int
	latencyMs int // last success; -1 after a failure / never
	lastError string
	checkedAt time.Time
}

// groupRuntime is what the controller last observed for one selector.
type groupRuntime struct {
	active      string // member tag the selector was on after the last tick; "" = unknown
	since       time.Time
	allDown     bool
	lastSwitch  string
	fasterTag   string // fastest selectors: the better member seen last …
	fasterRun   int    // … and for how many rounds in a row
	allDownSeen bool   // the all-down warning was logged for this episode
}

type failoverState struct {
	mu     sync.Mutex
	groups []compiler.FailoverGroup
	health map[string]*memberHealth // by member tag
	status map[string]*groupRuntime // by group tag
	kickc  chan struct{}

	interval time.Duration
	first    time.Duration
	settle   time.Duration
	now      func() time.Time
}

func newFailoverState() *failoverState {
	return &failoverState{
		health:   map[string]*memberHealth{},
		status:   map[string]*groupRuntime{},
		kickc:    make(chan struct{}, 1),
		interval: failoverInterval,
		first:    failoverFirst,
		settle:   failoverSettle,
		now:      time.Now,
	}
}

// setGroups records the selectors of the config that is now running. Health
// of members still in use is kept; group status survives for unchanged tags.
func (f *failoverState) setGroups(groups []compiler.FailoverGroup) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups = slices.Clone(groups)
	usedM := map[string]bool{}
	usedG := map[string]bool{}
	for _, g := range groups {
		usedG[g.Tag] = true
		for _, m := range g.Members {
			usedM[compiler.OutboundTag(m)] = true
		}
	}
	for tag := range f.health {
		if !usedM[tag] {
			delete(f.health, tag)
		}
	}
	for tag := range f.status {
		if !usedG[tag] {
			delete(f.status, tag)
		}
	}
}

// FailoverFromRunningConfig points the controller at the selectors of the
// config.json on disk (the one sing-box runs, or is started with, after a
// failed apply). No config.json: no groups. main calls it when the boot
// apply fails, whatever the reason ("invalid" included), after starting
// the previous config.
func (s *Server) FailoverFromRunningConfig() {
	cfg, err := s.rt.CurrentConfig()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("failover: read running config", "err", err)
		}
		s.fo.setGroups(nil)
		return
	}
	s.fo.setGroups(compiler.GroupsFromConfig(cfg))
	s.fo.kick()
}

// kick asks for a tick soon (non-blocking; coalesces).
func (f *failoverState) kick() {
	select {
	case f.kickc <- struct{}{}:
	default:
	}
}

func (f *failoverState) snapshotGroups() []compiler.FailoverGroup {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.groups)
}

// RunFailover runs the failover controller until ctx is done: a tick every
// failoverInterval, plus one shortly after every apply.
func (s *Server) RunFailover(ctx context.Context) {
	f := s.fo
	t := time.NewTimer(f.first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-f.kickc:
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
			if f.settle > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(f.settle):
				}
			}
		}
		s.failoverTick(ctx)
		s.publishFailoverIfChanged() // v0.16 live push (only when it changed)
		t.Reset(f.interval)
	}
}

type failoverProbe struct {
	tag       string
	ms        int
	err       error
	failed    bool // ErrDelayFailed: the member is unusable
	transport bool // could not ask (API down / restarting)
}

// failoverTick runs one round: probe, update health, switch selectors.
func (s *Server) failoverTick(ctx context.Context) {
	f := s.fo
	groups := f.snapshotGroups()
	if len(groups) == 0 {
		return
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.log.Warn("failover: read settings", "err", err)
		return
	}
	enabled := map[string]bool{} // member tag → enabled
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.log.Warn("failover: list nodes", "err", err)
		return
	}
	for _, n := range nodes {
		enabled[compiler.OutboundTag(model.NodeRef(n.ID))] = n.Enabled
	}
	relays, err := s.st.ListRelays(ctx)
	if err != nil {
		s.log.Warn("failover: list relays", "err", err)
		return
	}
	for _, r := range relays {
		enabled[compiler.OutboundTag(model.RelayRef(r.ID))] = r.Enabled
	}

	// Probe each distinct member once.
	var tags []string
	seen := map[string]bool{}
	for _, g := range groups {
		for _, m := range g.Members {
			tag := compiler.OutboundTag(m)
			if !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	results := make([]failoverProbe, len(tags))
	sem := make(chan struct{}, failoverWorkers)
	var wg sync.WaitGroup
	for i, tag := range tags {
		wg.Add(1)
		go func(i int, tag string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ms, err := s.rt.Delay(ctx, tag, st.LatencyTestURL, failoverTimeout)
			o := failoverProbe{tag: tag, ms: ms, err: err}
			if err != nil {
				o.failed = errors.Is(err, runtime.ErrDelayFailed)
				o.transport = !o.failed
			}
			results[i] = o
		}(i, tag)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	now := f.now()
	skipSelect := false
	f.mu.Lock()
	for _, o := range results {
		if o.transport {
			// Cannot ask (sing-box restarting, API down, member not in
			// the running config yet): leave this member alone and do not
			// switch anything this round.
			skipSelect = true
			continue
		}
		h := f.health[o.tag]
		if h == nil {
			h = &memberHealth{state: healthUnknown, latencyMs: -1}
			f.health[o.tag] = h
		}
		h.checkedAt = now
		if o.err == nil {
			h.okRun++
			h.failRun = 0
			h.latencyMs = o.ms
			h.lastError = ""
		} else {
			h.failRun++
			h.okRun = 0
			h.latencyMs = -1
			h.lastError = o.err.Error()
		}
		switch h.state {
		case healthUnknown:
			// A new member (fresh process, adopted sing-box, newly added
			// backup) needs the same consecutive results as any other
			// change: one blip must not cut every connection.
			if h.failRun >= failoverDownAfter {
				h.state = healthDown
			} else if h.okRun >= failoverUpAfter {
				h.state = healthUp
			}
		case healthUp:
			if h.failRun >= failoverDownAfter {
				h.state = healthDown
			}
		case healthDown:
			if h.okRun >= failoverUpAfter {
				h.state = healthUp
			}
		}
	}
	// Desired member per group.
	type plan struct {
		g       compiler.FailoverGroup
		tags    []string
		states  []string
		desired int
		allDown bool
		latency []int // fastest selectors only; -1 = not healthy / unknown, or latencyExcluded
	}
	plans := make([]plan, 0, len(groups))
	for _, g := range groups {
		p := plan{g: g, desired: -1, allDown: true}
		for i, m := range g.Members {
			tag := compiler.OutboundTag(m)
			p.tags = append(p.tags, tag)
			h := f.health[tag]
			state := healthUnknown
			if h != nil {
				state = h.state
			}
			p.states = append(p.states, state)
			if state != healthDown {
				p.allDown = false
			}
			// A disabled backup is never chosen; the primary keeps its
			// meaning even when disabled (it still carries the traffic).
			// An unknown member is not proven bad: it can be chosen (a
			// primary that failed once stays put), but failoverSelect
			// never switches away from a member that is not down just to
			// reach an unknown one.
			eligible := i == 0 || enabled[tag]
			if p.desired < 0 && state != healthDown && eligible {
				p.desired = i
			}
		}
		if g.Fastest {
			// the healthy member with the lowest latency; none measured yet:
			// the first that is not down (p.desired above)
			best := -1
			for i, tag := range p.tags {
				ms := -1
				if h := f.health[tag]; h != nil && h.state == healthUp {
					ms = h.latencyMs
				}
				if i > 0 && !enabled[tag] {
					ms = latencyExcluded
				}
				p.latency = append(p.latency, ms)
				if ms >= 0 && (best < 0 || ms < p.latency[best]) {
					best = i
				}
			}
			if best >= 0 {
				p.desired = best
			}
		}
		if p.desired < 0 {
			p.desired = 0 // nothing healthy: stay on the primary
		}
		plans = append(plans, p)
	}
	f.mu.Unlock()
	if skipSelect {
		return
	}

	for _, p := range plans {
		s.failoverSelect(ctx, p.g, p.tags, p.states, p.latency, p.desired, p.allDown)
	}
}

// failoverSelect reads one selector and switches it to tags[desired] when
// it is elsewhere, recording what it observed.
func (s *Server) failoverSelect(ctx context.Context, g compiler.FailoverGroup, tags, states []string, latency []int, desired int, allDown bool) {
	f := s.fo
	cur, _, err := s.rt.Proxy(ctx, g.Tag)
	if err != nil {
		if !errors.Is(err, runtime.ErrNoSuchProxy) {
			s.log.Debug("failover: read selector", "group", g.Tag, "err", err)
		}
		return // not in the running config (yet / any more), or cannot ask
	}
	want := tags[desired]
	f.mu.Lock()
	gs := f.status[g.Tag]
	if gs == nil {
		gs = &groupRuntime{}
		f.status[g.Tag] = gs
	}
	prev := gs.active
	f.mu.Unlock()

	active := cur
	curIdx := slices.Index(tags, cur)
	if cur != want && states[desired] == healthUnknown && curIdx >= 0 && states[curIdx] != healthDown {
		// Not enough evidence yet (e.g. right after a restart the cache
		// file restored a backup): keep the member in use until the
		// health of the one we would switch to is known.
		want = cur
	}
	if g.Fastest {
		f.mu.Lock()
		if cur != want && curIdx >= 0 && states[curIdx] != healthDown && latency[curIdx] != latencyExcluded &&
			!gs.faster(want, latency[curIdx], latency[desired]) {
			want = cur
		} else {
			gs.fasterTag, gs.fasterRun = "", 0
		}
		f.mu.Unlock()
	}
	if cur != want {
		reason := "同步运行状态"
		switch {
		case g.Fastest && !allDown && curIdx >= 0:
			reason = "换到延迟更低的节点"
			if states[curIdx] == healthDown {
				reason = "正在用的节点不可用"
			}
		case prev == "" || prev != cur || curIdx < 0:
			// sing-box restarted / restored its cache file / was replaced:
			// reassert the member we want.
		case allDown:
			reason = "所有节点都不可用，回到主节点"
		case desired > curIdx && curIdx == 0:
			reason = "主节点不可用"
		case desired > curIdx:
			reason = "备用节点不可用"
		default:
			reason = "已恢复，切回更高优先级"
		}
		if err := s.rt.SelectProxy(ctx, g.Tag, want); err != nil {
			s.log.Warn("failover: switch failed", "group", g.Tag, "to", refOfTag(want), "err", err)
		} else {
			active = want
			s.log.Info("failover: switched", "group", g.Tag, "from", refOfTag(cur), "to", refOfTag(want), "reason", reason)
			f.mu.Lock()
			gs.lastSwitch = refOfTag(cur) + " → " + refOfTag(want) + "（" + reason + "）"
			f.mu.Unlock()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if active != gs.active {
		gs.active = active
		gs.since = f.now()
	}
	gs.allDown = allDown
	if allDown && !gs.allDownSeen {
		gs.allDownSeen = true
		s.log.Warn("failover: all members down, staying on primary", "group", g.Tag, "members", strings.Join(tags, ","))
	} else if !allDown {
		gs.allDownSeen = false
	}
}

// faster records that tag beat the member in use this round and reports
// whether it did so clearly and for long enough to switch.
func (gs *groupRuntime) faster(tag string, curMs, bestMs int) bool {
	if curMs < 0 || bestMs < 0 || curMs-bestMs < max(fastestMinGainMs, curMs*3/10) {
		gs.fasterTag, gs.fasterRun = "", 0
		return false
	}
	if gs.fasterTag != tag {
		gs.fasterTag, gs.fasterRun = tag, 0
	}
	gs.fasterRun++
	return gs.fasterRun >= fastestRounds
}

// refOfTag maps a member tag back to its ref ("node-3" → "node:3"); the tag
// itself when it is not a node / relay tag.
func refOfTag(tag string) string {
	if r, ok := compiler.RefFromTag(tag); ok {
		return string(r)
	}
	return tag
}

// --- GET /api/failover ---

type failoverMemberStatus struct {
	Ref       model.OutboundRef `json:"ref"`
	State     string            `json:"state"`
	LatencyMs int               `json:"latencyMs"`
	Error     string            `json:"error"`
	CheckedAt *time.Time        `json:"checkedAt"`
}

type failoverGroupStatus struct {
	Tag         string                 `json:"tag"`
	Members     []model.OutboundRef    `json:"members"`
	Key         string                 `json:"key"`     // members joined by ","; "fast:" in front when Fastest
	Fastest     bool                   `json:"fastest"` // v0.20: 自动测速 (lowest latency), else first healthy
	Active      model.OutboundRef      `json:"active"`
	ActiveIndex int                    `json:"activeIndex"`
	AllDown     bool                   `json:"allDown"`
	Since       *time.Time             `json:"since"`
	Health      []failoverMemberStatus `json:"health"`
}

// snapshot reports every group of the last applied config (never nil).
func (f *failoverState) snapshot() []failoverGroupStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]failoverGroupStatus, 0, len(f.groups))
	for _, g := range f.groups {
		gs := failoverGroupStatus{Tag: g.Tag, Fastest: g.Fastest, Members: slices.Clone(g.Members), ActiveIndex: -1,
			Health: make([]failoverMemberStatus, 0, len(g.Members))}
		keys := make([]string, len(g.Members))
		tags := make([]string, len(g.Members))
		for i, m := range g.Members {
			keys[i] = string(m)
			tags[i] = compiler.OutboundTag(m)
			ms := failoverMemberStatus{Ref: m, State: healthUnknown, LatencyMs: -1}
			if h := f.health[tags[i]]; h != nil {
				ms.State, ms.LatencyMs, ms.Error = h.state, h.latencyMs, h.lastError
				if !h.checkedAt.IsZero() {
					t := h.checkedAt.UTC()
					ms.CheckedAt = &t
				}
			}
			gs.Health = append(gs.Health, ms)
		}
		gs.Key = strings.Join(keys, ",")
		if g.Fastest {
			gs.Key = "fast:" + gs.Key
		}
		if rt := f.status[g.Tag]; rt != nil {
			if i := slices.Index(tags, rt.active); i >= 0 {
				gs.Active, gs.ActiveIndex = g.Members[i], i
				if !rt.since.IsZero() {
					t := rt.since.UTC()
					gs.Since = &t
				}
			}
			gs.AllDown = rt.allDown
		}
		out = append(out, gs)
	}
	return out
}

// failoverStatusPayload is GET /api/failover and the "failover" live topic.
type failoverStatusPayload struct {
	IntervalSec int                   `json:"intervalSec"`
	Groups      []failoverGroupStatus `json:"groups"`
}

func (s *Server) failoverPayload() failoverStatusPayload {
	return failoverStatusPayload{IntervalSec: int(s.fo.interval / time.Second), Groups: s.fo.snapshot()}
}

func (s *Server) handleFailoverStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.failoverPayload())
}
