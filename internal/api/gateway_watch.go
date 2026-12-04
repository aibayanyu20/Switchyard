package api

// Keeps 旁路由 and 断网保护 in step with the host between applies. The LAN
// address may arrive after switchyard started (after a power cut the router,
// the DHCP server, boots slower than this host), or change later.

import (
	"context"
	"slices"
	"time"

	"switchyard/internal/guard"
	"switchyard/internal/model"
)

const gatewayWatchEvery = 20 * time.Second

// gatewayWatch is what RunGatewayWatch remembers between rounds.
type gatewayWatch struct {
	seen  []string // changed LAN networks seen once, waiting to be seen again
	tried []string // changed LAN networks already applied (perhaps in vain)
}

// RunGatewayWatch checks the host every gatewayWatchEvery until ctx ends:
//
//   - enabled but not active because the preflight failed: applies once it
//     passes (a tun that failed to start is left alone);
//   - active and the LAN networks changed: applies with the new ones. Networks
//     that are just gone change nothing;
//   - 断网保护 wanted but missing or out of date: installs it, without
//     touching sing-box.
//
// It does nothing while gateway mode is off or sing-box was stopped.
func (s *Server) RunGatewayWatch(ctx context.Context) {
	t := time.NewTicker(gatewayWatchEvery)
	defer t.Stop()
	var w gatewayWatch
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.gatewayTick(ctx, &w)
	}
}

// gatewayTick is one round of RunGatewayWatch.
func (s *Server) gatewayTick(ctx context.Context, w *gatewayWatch) {
	if s.host.goos != "linux" {
		return
	}
	// The preflight runs commands: not under the mutation lock.
	ready := false
	if s.gw.isWaiting() {
		st, err := s.st.GetSettings(ctx)
		if err != nil || !st.Gateway.Enabled {
			return
		}
		pf := s.runPreflight(ctx, st.Gateway)
		ready = pf.OK && s.host.lanSettled(st.Gateway, pf.LANInterface, pf.LANCIDRs)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Read again: the user may have changed or applied something meanwhile.
	// This also fails once ctx has ended, and so does rt.Apply: nothing is
	// started during shutdown.
	st, err := s.st.GetSettings(ctx)
	if err != nil || !st.Gateway.Enabled || s.rt.Status().Stopped {
		return
	}
	g := st.Gateway
	lan := s.host.detectLAN(g)
	active, _, running := s.gw.get()
	switch {
	case ready && s.gw.isWaiting():
		s.watchApply(ctx, "主机检查已通过，自动开启旁路由")
		return
	case active && w.changed(running, lan.cidrs, s.host.lanSettled(g, lan.iface, lan.cidrs)):
		s.watchApply(ctx, "局域网网段变化")
		return
	case w.seen != nil:
		return
	}

	if guard.Decide(g) != guard.ActionInstall {
		return
	}
	devs, err := s.st.ListDevices(ctx)
	if err != nil {
		return
	}
	sources := killSwitchSources(s.guardLAN(ctx, g, lan.iface, lan.cidrs), devs)
	if table, errMsg, _ := s.ks.snapshot(); table == ksPresent && errMsg == "" && s.guard.Current(sources) {
		return
	}
	s.syncKillSwitch(ctx, g, sources)
	s.refreshGatewayErr(g)
}

func (s *Server) watchApply(ctx context.Context, reason string) {
	res := s.applyLocked(ctx, reason)
	active, errMsg, _ := s.gw.get()
	s.log.Info("gateway watch: applied", "reason", reason, "status", res.Status, "active", active, "error", errMsg)
}

// changed reports whether the LAN networks now differ from the running
// config's and should be applied: only when they were the same on two rounds
// in a row (an interface being reconfigured shows partial states), and once
// per change.
func (w *gatewayWatch) changed(running, now []string, settled bool) bool {
	switch {
	case !settled:
		w.seen = nil
		return false
	case sameCIDRs(running, now):
		w.seen, w.tried = nil, nil
		return false
	case sameCIDRs(now, w.tried):
		w.seen = nil
		return false
	case !sameCIDRs(now, w.seen):
		w.seen = now
		return false
	}
	w.seen, w.tried = nil, now
	return true
}

func sameCIDRs(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// refreshGatewayErr rewrites the reason an inactive gateway gives after
// 断网保护 changed: it says whether LAN clients are forwarded directly.
func (s *Server) refreshGatewayErr(g model.GatewaySettings) {
	s.gw.mu.Lock()
	active, why, dns := s.gw.active, s.gw.why, s.gw.dnsFallback
	s.gw.mu.Unlock()
	if active || dns == "" {
		return
	}
	s.gw.set(false, s.gatewayErrText(g, why, dns), nil)
}

// guardLAN returns the LAN networks 断网保护 covers, given the detected ones
// (detectLAN). While those are missing or doubtful the last ones detected on
// this host are covered as well, so at boot the guard does not have to wait
// for a DHCP lease. Nothing but the guard uses the stored networks: they can
// only block more.
func (s *Server) guardLAN(ctx context.Context, g model.GatewaySettings, iface string, cidrs []string) []string {
	last, err := s.st.LastLANCIDRs(ctx)
	if err != nil {
		s.log.Warn("kill switch: read the last LAN networks", "err", err)
		return cidrs
	}
	if !s.host.lanSettled(g, iface, cidrs) {
		return append(slices.Clone(cidrs), last...)
	}
	if len(g.LANCIDRs) == 0 && !slices.Equal(cidrs, last) { // detected, not typed in
		if err := s.st.SetLastLANCIDRs(ctx, cidrs); err != nil {
			s.log.Warn("kill switch: save the LAN networks", "err", err)
		}
	}
	return cidrs
}

// holdLAN keeps a running gateway on its networks when an apply (a device
// edit, a subscription refresh) happens while the LAN address is gone for a
// moment: pf then passes with the networks of the running config. It reports
// whether it did. Any other failed check, or another 局域网网卡 in the
// settings, counts as usual.
func (s *Server) holdLAN(g model.GatewaySettings, pf *model.GatewayPreflight) bool {
	active, _, lan := s.gw.get()
	s.gw.mu.Lock()
	same := s.gw.lanSettled && s.gw.lanIface == g.LANInterface
	s.gw.mu.Unlock()
	if !active || !same || len(lan) == 0 || !s.rt.Status().Running {
		return false
	}
	for _, c := range pf.Checks {
		if c.Status == model.PreflightFail && c.ID != model.CheckLAN {
			return false
		}
	}
	pf.OK, pf.LANCIDRs = true, lan
	return true
}
