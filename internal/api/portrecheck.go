package api

// Closed 订阅中转 / 转发端口 (alerts sub_relay_blocked, sub_fwd_blocked) are
// dialled again in the background, so that the reminder goes away by itself
// once the port is opened in the security group (or the NAT mapping is
// added): adding an exit behind a relay must not need another 重新部署.
// Only the ports the last deploy put on the relay are dialled, the same way
// the deploy dials them; the other cases (no free port, not deployed, moved,
// a deploy running) are left to the deploy, and their reminder says so
// (relay.RedeployNote).

import (
	"context"
	"errors"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	portRecheckEvery    = time.Minute      // RunPortRecheck tick
	portRecheckSlowAt   = time.Hour        // a reminder this old is checked …
	portRecheckSlow     = 10 * time.Minute // … this often only
	portRecheckParallel = 8                // connects at a time
)

// portRecheck is the state of RunPortRecheck (its own lock: the deploy job
// resets it without s.mu).
type portRecheck struct {
	mu    sync.Mutex
	last  map[string]time.Time // alert kind+ref → last dial
	since map[int64]time.Time  // relay → last deploy that judged its ports
}

func newPortRecheck() *portRecheck {
	return &portRecheck{last: map[string]time.Time{}, since: map[int64]time.Time{}}
}

func recheckKey(kind string, id int64) string { return kind + " " + pushRef(id) }

// deployed: a deploy of relay id has just judged its ports (and raised or
// cleared the alerts): the backoff starts again.
func (p *portRecheck) deployed(id int64, at time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.since[id] = at
	delete(p.last, recheckKey(alertSubBlocked, id))
	delete(p.last, recheckKey(alertFwdBlocked, id))
}

// due reports whether alert a of relay id should be dialled at now, and
// whether it is in the slow phase (open for an hour since it was raised or
// a deploy judged it). deployedAt is the last deploy of the relay: after a
// restart it stands in for the deploy that re-raised a (the alert keeps its
// created_at then). The first tick of the slow phase dials, so that the
// text says 十分钟内 from then on.
func (p *portRecheck) due(a model.Alert, id int64, deployedAt *time.Time, now time.Time, every time.Duration) (due, slow bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	since := a.CreatedAt
	if deployedAt != nil && deployedAt.After(since) {
		since = *deployedAt
	}
	if d, ok := p.since[id]; ok && d.After(since) {
		since = d
	}
	slow = now.Sub(since) >= portRecheckSlowAt
	last, ok := p.last[recheckKey(a.Kind, id)]
	if !ok || !slow || last.Sub(since) < portRecheckSlowAt {
		return true, slow
	}
	// half a tick of slack: the ticker does not fire to the nanosecond
	return now.Sub(last) >= portRecheckSlow-every/2, slow
}

func (p *portRecheck) mark(kind string, id int64, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last[recheckKey(kind, id)] = at
}

// prune forgets the alerts that are no longer open.
func (p *portRecheck) prune(open map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.last {
		if !open[k] {
			delete(p.last, k)
		}
	}
}

// RunPortRecheck dials the closed 订阅中转 / 转发端口 again every
// s.recheckEvery until ctx ends.
func (s *Server) RunPortRecheck(ctx context.Context) {
	t := time.NewTicker(s.recheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.recheckPorts(ctx)
	}
}

func isPortAlert(kind string) bool { return kind == alertSubBlocked || kind == alertFwdBlocked }

// portAlertRelay is the relay id of a port alert ("server:<id>").
func portAlertRelay(a model.Alert) (int64, bool) {
	v, ok := strings.CutPrefix(a.Ref, "server:")
	if !ok || !isPortAlert(a.Kind) {
		return 0, false
	}
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil
}

// recheckable: rl runs what its last deploy put there (not moved, not
// uninstalled, the deploy did not fail).
func recheckable(rl model.Relay) bool {
	return rl.RoleRelay && rl.DeployedAt != nil && rl.DeployedHash != "" &&
		(rl.Status == model.RelayReady || rl.Status == model.RelayUnreachable)
}

// recheckProbes are the ports behind alert kind of rl as the last deploy
// dialled them; nil = not a closed port (none was free, nothing deployed):
// the deploy decides about that alert.
func recheckProbes(kind string, rl model.Relay) []relay.PortProbe {
	switch kind {
	case alertSubBlocked:
		if rl.SubHash == "" {
			return nil
		}
		if p, ok := relay.SubProbe(rl); ok {
			return []relay.PortProbe{p}
		}
	case alertFwdBlocked:
		if len(rl.SubFwd) == 0 || slices.ContainsFunc(rl.SubFwd, func(f model.HopFwd) bool { return f.Port == 0 }) {
			return nil
		}
		return relay.FwdProbes(rl)
	}
	return nil
}

// sameDeploy: nothing a deploy writes changed between a and b.
func sameDeploy(a, b model.Relay) bool {
	return a.DeployedAt != nil && b.DeployedAt != nil && a.DeployedAt.Equal(*b.DeployedAt) &&
		a.DeployedHash == b.DeployedHash && a.SubHash == b.SubHash && a.SubPort == b.SubPort &&
		slices.Equal(a.SubFwd, b.SubFwd) && a.DialAddress() == b.DialAddress() && recheckable(b)
}

type recheckItem struct {
	kind   string
	id     int64
	slow   bool
	rl     model.Relay
	probes []relay.PortProbe
	bad    []bool
}

func (s *Server) portDialer() func(string, time.Duration) error {
	if s.portDial != nil {
		return s.portDial
	}
	return func(addr string, t time.Duration) error {
		c, err := net.DialTimeout("tcp", addr, t)
		if err == nil {
			c.Close()
		}
		return err
	}
}

// openPortAlerts are the open port alerts by kind+ref.
func (s *Server) openPortAlerts(ctx context.Context) (map[string]model.Alert, error) {
	al, err := s.st.ListAlerts(ctx, false)
	if err != nil {
		return nil, err
	}
	out := map[string]model.Alert{}
	for _, a := range al {
		if id, ok := portAlertRelay(a); ok {
			out[recheckKey(a.Kind, id)] = a
		}
	}
	return out, nil
}

// recheckPorts is one round of RunPortRecheck: pick the due alerts (s.mu),
// dial (no lock), then clear or update the alerts whose relay is still as
// it was (s.mu).
func (s *Server) recheckPorts(ctx context.Context) {
	open, err := s.openPortAlerts(ctx)
	if err != nil {
		return
	}
	openKeys := map[string]bool{}
	for k := range open {
		openKeys[k] = true
	}
	s.recheck.prune(openKeys)
	if len(open) == 0 {
		return
	}
	now := s.now()
	keys := slices.Sorted(maps.Keys(open))
	var work []*recheckItem
	s.mu.Lock()
	relays := map[int64]*model.Relay{}
	for _, k := range keys {
		a := open[k]
		id, _ := portAlertRelay(a)
		if s.jobs.Active(id) != "" {
			continue // the deploy judges the ports itself
		}
		rl, ok := relays[id]
		if !ok {
			r, err := s.st.GetRelay(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				// deleted: nothing of it is in a subscription any more
				_ = s.st.ClearAlert(ctx, a.Kind, a.Ref)
				continue
			}
			if err != nil {
				continue
			}
			rl = &r
			relays[id] = rl
		}
		var probes []relay.PortProbe
		if recheckable(*rl) {
			probes = recheckProbes(a.Kind, *rl)
		}
		if len(probes) == 0 {
			// not dialled (the deploy failed or was cancelled, the address
			// changed, no free port): the text must not promise that it
			// clears by itself.
			if msg, ok := relay.WithRedeployNote(a.Message, *rl); ok {
				_ = s.st.RaiseAlert(ctx, a.Kind, a.Ref, a.Level, msg)
			}
			continue
		}
		due, slow := s.recheck.due(a, id, rl.DeployedAt, now, s.recheckEvery)
		if !due {
			continue
		}
		s.recheck.mark(a.Kind, id, now)
		work = append(work, &recheckItem{kind: a.Kind, id: id, slow: slow, rl: *rl, probes: probes})
	}
	s.mu.Unlock()
	if len(work) == 0 {
		return
	}

	var all []relay.PortProbe
	for _, w := range work {
		all = append(all, w.probes...)
	}
	bad := relay.ProbeAll(all, s.portDialer(), portRecheckParallel)
	for _, w := range work {
		w.bad, bad = bad[:len(w.probes)], bad[len(w.probes):]
	}
	if ctx.Err() != nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	open, err = s.openPortAlerts(ctx)
	if err != nil {
		return
	}
	for _, w := range work {
		a, ok := open[recheckKey(w.kind, w.id)]
		if !ok || s.jobs.Active(w.id) != "" {
			continue // resolved meanwhile, or a deploy judges it now
		}
		cur, err := s.st.GetRelay(ctx, w.id)
		if err != nil || !sameDeploy(w.rl, cur) {
			continue
		}
		var blocked []int
		for i, b := range w.bad {
			if b {
				blocked = append(blocked, w.probes[i].Port)
			}
		}
		if len(blocked) == 0 {
			s.log.Info("relay: closed port now reachable", "relay", w.id, "alert", w.kind)
			_ = s.st.ClearAlert(ctx, w.kind, a.Ref)
			continue
		}
		msg := subBlockedMsg(cur.Name, cur, w.slow)
		if w.kind == alertFwdBlocked {
			msg = fwdBlockedMsg(cur.Name, cur, blocked, w.slow)
		}
		if msg != a.Message || a.Level != model.AlertWarn {
			_ = s.st.RaiseAlert(ctx, w.kind, a.Ref, model.AlertWarn, msg)
		}
	}
}
