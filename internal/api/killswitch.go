package api

// 断网保护 (gateway kill switch) lifecycle: see internal/guard. The guard
// table is (re)installed on every apply while gateway mode is enabled with
// the switch on — including at boot and while gateway is requested but not
// active — and kept up to date by RunGatewayWatch between applies. It is
// removed only when the user turns gateway mode or the switch off. Nothing
// here runs on shutdown: the table must outlive the process.

import (
	"context"
	"slices"
	"sync"

	"switchyard/internal/guard"
	"switchyard/internal/model"
)

type ksTable int

const (
	ksUnknown ksTable = iota // not touched since this process started
	ksPresent                // installed by this process
	ksAbsent                 // removed (or never installable: no nft)
)

// killSwitchRuntime is the in-memory guard state (s.ks).
type killSwitchRuntime struct {
	mu    sync.Mutex
	table ksTable
	err   string   // last install/remove error (Chinese); "" = ok
	lan   []string // LAN prefixes of the installed table
}

func (k *killSwitchRuntime) snapshot() (table ksTable, errMsg string, lan []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.table, k.err, slices.Clone(k.lan)
}

func (k *killSwitchRuntime) set(table ksTable, errMsg string, lan []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.table, k.err = table, errMsg
	if lan != nil || table != ksPresent {
		k.lan = slices.Clone(lan)
	}
}

// killSwitchSources is the guard's client source set: the resolved LAN
// CIDRs plus every registered device's IPv4 source prefixes (enabled or
// not). A device may sit outside the LAN CIDRs (another VLAN / subnet
// routed to this host, a second NIC) and is still proxied through the tun,
// so it would forward directly while sing-box is down. Deliberately not
// "all RFC 1918": Docker / host-routed sources outside these are meant to
// stay direct. guard.Collapse dedups and skips IPv6.
func killSwitchSources(lan []string, devices []model.Device) []string {
	out := slices.Clone(lan)
	for _, d := range devices {
		for _, sip := range d.SourceIPs {
			if p, err := model.SourcePrefix(sip); err == nil {
				out = append(out, p.String())
			}
		}
	}
	return out
}

// syncKillSwitch installs or removes the guard table for the stored
// gateway settings g; sources are the client prefixes to protect
// (killSwitchSources). It never fails the apply: problems are logged and
// reported in the status.
func (s *Server) syncKillSwitch(ctx context.Context, g model.GatewaySettings, sources []string) {
	table, prevErr, _ := s.ks.snapshot()
	ctx = context.WithoutCancel(ctx)
	switch guard.Decide(g) {
	case guard.ActionInstall:
		if s.host.goos != "linux" {
			s.ks.set(table, "断网保护只能在 Linux 上使用", nil)
			return
		}
		got, err := s.guard.Install(ctx, sources)
		if err != nil {
			if err.Error() != prevErr { // RunGatewayWatch keeps trying
				s.log.Warn("kill switch: install failed", "err", err)
			}
			s.ks.set(table, err.Error(), nil)
			return
		}
		if table != ksPresent || prevErr != "" {
			s.log.Info("kill switch: installed", "lan", got)
		}
		s.ks.set(ksPresent, "", got)
	default:
		if table == ksAbsent || s.host.goos != "linux" {
			s.ks.set(table, "", nil)
			return
		}
		if err := s.guard.Remove(ctx); err != nil {
			if table == ksUnknown {
				// Boot-time cleanup on a host where this process cannot
				// run nft (e.g. no CAP_NET_ADMIN): it never installed the
				// table either. Don't retry / warn on every apply.
				s.log.Info("kill switch: cleanup skipped", "err", err)
				s.ks.set(ksAbsent, "", nil)
				return
			}
			s.log.Warn("kill switch: remove failed", "err", err)
			s.ks.set(table, "关闭断网保护失败："+err.Error(), nil)
			return
		}
		if table == ksPresent {
			s.log.Info("kill switch: removed")
		}
		s.ks.set(ksAbsent, "", nil)
	}
}

// killSwitchState is GatewayState.killSwitch for the stored settings g.
func (s *Server) killSwitchState(g model.GatewaySettings) model.KillSwitchState {
	table, errMsg, lan := s.ks.snapshot()
	st := model.KillSwitchState{Wanted: guard.Decide(g) == guard.ActionInstall, Active: table == ksPresent,
		Error: errMsg, LANCIDRs: lan}
	if st.LANCIDRs == nil {
		st.LANCIDRs = []string{}
	}
	if st.Wanted && !st.Active && st.Error == "" {
		st.Error = "断网保护尚未生效（等待下一次应用配置）"
	}
	return st
}

// killSwitchProtecting reports whether the guard currently blocks direct
// forwarding for g (wanted, installed and the last install succeeded).
func (s *Server) killSwitchProtecting(g model.GatewaySettings) bool {
	st := s.killSwitchState(g)
	return st.Wanted && st.Active && st.Error == ""
}
