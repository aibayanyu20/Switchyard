package api

// Subscriber changes on their way to the servers: every server that may not
// have the newest ones is remembered (also over a restart) until a deploy
// that read them ended well. A deploy that was running when the change came
// is followed by another one; a failed one is tried again with growing pauses.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/store"
)

const (
	pushTickInterval = time.Minute
	pushRetryFirst   = 2 * time.Minute // doubled after every failure
	pushRetryMax     = 6 * time.Hour
	pushAlertAfter   = 3 // failures in a row
	alertPushFailed  = "push_failed"
)

// serverPush is one server that waits for subscriber changes (Server.push).
type serverPush struct {
	dirty bool // a change came after the last deploy job read the subscribers
	// unsure: a deploy started and has not ended well, so DeployedHash may
	// not be what runs there and a match with it proves nothing.
	unsure bool
	// hold: an uninstall started and has not ended well. The server is not
	// deployed again by itself, only with 「立即部署」, and stays in s.push.
	hold  bool
	job   string    // the newest job, until jobDone has handled its end
	tries int       // failures in a row
	next  time.Time // not before
}

// pushMarks returns s.push, reading it from the database the first time.
// Like everything here except the entry points it is called with s.mu held.
func (s *Server) pushMarks(ctx context.Context) (map[int64]*serverPush, error) {
	if s.push != nil {
		return s.push, nil
	}
	saved, held, err := s.st.PushServers(ctx)
	if err != nil {
		return nil, err
	}
	s.push = map[int64]*serverPush{}
	for id, unsure := range saved {
		s.push[id] = &serverPush{dirty: true, unsure: unsure, hold: slices.Contains(held, id)}
	}
	return s.push, nil
}

func (s *Server) savePush(ctx context.Context) {
	m := make(map[int64]bool, len(s.push))
	var held []int64
	for id, p := range s.push {
		m[id] = p.unsure
		if p.hold {
			held = append(held, id)
		}
	}
	if err := s.st.SetPushServers(ctx, m, held); err != nil {
		s.log.Warn("subscribers: save waiting servers", "err", err)
	}
}

func pushRef(id int64) string { return fmt.Sprintf("server:%d", id) }

func (s *Server) clearPush(ctx context.Context, id int64) {
	delete(s.push, id)
	s.savePush(ctx)
	_ = s.st.ClearAlert(ctx, alertPushFailed, pushRef(id))
}

// pushServers is called after every subscriber change: it remembers each
// deployed exit server whose config no longer matches (or that is being
// deployed right now, with the subscribers from before) and redeploys those
// that can be deployed unattended (saved credentials, trusted host key,
// enabled, no job running). The others wait for that, or for 「立即部署」.
func (s *Server) pushServers(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushTo(context.Background(), reason, func(model.Relay) bool { return true })
}

// hopPending: the 订阅中转 of rl is not (yet) on the server as it should be.
func (s *Server) hopPending(ctx context.Context, rl model.Relay) bool {
	if !rl.RoleRelay || rl.DeployedAt == nil {
		return false
	}
	hop, err := s.hopUsers(ctx, rl, false)
	if err != nil {
		return false
	}
	fwd, err := s.hopForwards(ctx, rl)
	return err == nil && relay.HopHash(rl, hop, fwd) != rl.SubHash
}

// hopNoPort: rl was deployed without the 订阅中转 its exits need, because it is
// a NAT machine with no port left (or its 放行的端口区间 is full). Another
// deploy does not help.
func (s *Server) hopNoPort(ctx context.Context, rl model.Relay) bool {
	return (rl.IsNAT() || relay.HasPortRange(rl)) && rl.RoleRelay && rl.DeployedAt != nil && rl.SubHash != "" && !relay.HopReady(rl) && !s.hopPending(ctx, rl)
}

// pushHops redeploys the relays whose 订阅中转 has changed with the exit
// servers behind them, except server skip. Those that already wait for
// another try are left to it. Caller holds s.mu.
func (s *Server) pushHops(ctx context.Context, reason string, skip int64) {
	if _, err := s.pushMarks(ctx); err != nil {
		return
	}
	s.pushTo(ctx, reason, func(r model.Relay) bool {
		p := s.push[r.ID]
		return r.ID != skip && (p == nil || p.job != "") && s.hopPending(ctx, r)
	})
}

// takesSubs: subscriber changes concern rl.
func (s *Server) takesSubs(ctx context.Context, rl model.Relay) bool {
	if rl.IsExit() {
		return true
	}
	hop, err := s.hopUsers(ctx, rl, false)
	return err != nil || len(hop) > 0 || s.pendingDeployOf(ctx, rl)
}

// pushTo is pushServers for the servers want picks. Caller holds s.mu.
func (s *Server) pushTo(ctx context.Context, reason string, want func(model.Relay) bool) {
	rls, err := s.st.ListRelays(ctx)
	if err == nil {
		_, err = s.pushMarks(ctx)
	}
	if err != nil {
		s.log.Warn("subscribers: auto redeploy", "reason", reason, "err", err)
		return
	}
	for _, rl := range rls {
		job := s.jobs.Active(rl.ID)
		if !want(rl) || (rl.DeployedAt == nil && job == "") || !s.takesSubs(ctx, rl) {
			continue
		}
		p := s.push[rl.ID]
		if p == nil {
			if job == "" && !s.pendingDeployOf(ctx, rl) {
				continue
			}
			j, _ := s.jobs.Get(job)
			p = &serverPush{job: job, unsure: j.Kind == relay.KindDeploy, hold: j.Kind == relay.KindUninstall}
			s.push[rl.ID] = p
		}
		p.dirty, p.next = true, time.Time{}
	}
	s.savePush(ctx)
	for _, rl := range rls {
		s.pushServer(ctx, rl, reason)
	}
}

// pushServer redeploys rl when it waits for subscriber changes and can be
// deployed now.
func (s *Server) pushServer(ctx context.Context, rl model.Relay, reason string) {
	p := s.push[rl.ID]
	if p == nil || p.job != "" || s.jobs.Active(rl.ID) != "" || s.now().Before(p.next) {
		return
	}
	if rl.DeployedAt == nil || (!p.unsure && !s.pendingDeployOf(ctx, rl)) {
		if p.hold && rl.DeployedAt != nil { // nothing to send, but later changes are held, too
			_ = s.st.ClearAlert(ctx, alertPushFailed, pushRef(rl.ID))
			return
		}
		s.clearPush(ctx, rl.ID)
		return
	}
	if p.hold {
		p.next = s.now().Add(pushRetryMax) // only the reminder comes again
		_ = s.st.RaiseAlert(ctx, alertPushFailed, pushRef(rl.ID), model.AlertWarn,
			fmt.Sprintf("服务器「%s」的卸载没有完成，订阅用户的改动也还没送到，停用或删除的用户可能还能用。为了不把它重新装回去，已停止自动部署。不用这台了请重新卸载，还要用请点「立即部署」。", rl.Name))
		return
	}
	if rl.HostKeyFingerprint == "" || len(rl.Credentials) == 0 {
		return
	}
	// 停用 does not take a relay out of subscriptions (relay.HopReady): the
	// keys of its subscribers still go there. A 停用 exit only waits.
	if !rl.Enabled && !(rl.RoleRelay && (p.unsure || s.hopPending(ctx, rl))) {
		return
	}
	creds, err := s.sealer.Open(rl.Credentials)
	if err == nil {
		_, err = s.launchDeploy(ctx, rl, creds, rl.ListenPort, true, relay.SourceRemote, false, nil)
	}
	if err != nil {
		msg := err.Error()
		var lost *secretsLostError
		if errors.As(err, &lost) {
			msg = "服务器密钥丢失，需要重新生成"
		}
		s.pushFailed(ctx, rl, p, msg)
		return
	}
	s.log.Info("subscribers: auto redeploy", "server", rl.ID, "reason", reason)
}

// pushStarted: j, a deploy (with the subscribers as they are now) or an
// uninstall, has started.
func (s *Server) pushStarted(ctx context.Context, j *relay.Job) {
	m, err := s.pushMarks(ctx)
	if err != nil {
		return
	}
	p := m[j.RelayID]
	if p == nil {
		if j.Kind != relay.KindUninstall {
			return
		}
		p = &serverPush{} // a failed uninstall must be remembered
		m[j.RelayID] = p
	}
	p.job = j.ID
	if j.Kind == relay.KindUninstall {
		p.hold = true
	} else {
		if p.hold { // its alert says that nothing is deployed
			_ = s.st.ClearAlert(ctx, alertPushFailed, pushRef(j.RelayID))
		}
		p.dirty, p.unsure, p.hold = false, true, false
	}
	s.savePush(ctx)
}

// pushFailed plans the next try.
func (s *Server) pushFailed(ctx context.Context, rl model.Relay, p *serverPush, msg string) {
	p.tries++
	wait := min(s.pushRetry<<min(p.tries-1, 10), pushRetryMax)
	p.next = s.now().Add(wait)
	s.log.Warn("subscribers: changes not on the server yet", "server", rl.ID, "tries", p.tries, "retryIn", wait, "err", msg)
	if p.tries >= pushAlertAfter {
		_ = s.st.RaiseAlert(ctx, alertPushFailed, pushRef(rl.ID), model.AlertWarn,
			fmt.Sprintf("服务器「%s」还没有收到订阅用户的改动，已失败 %d 次，会继续自动重试。在此之前新用户可能连不上，停用或删除的用户可能还能用。原因：%s", rl.Name, p.tries, msg))
	}
}

// jobDone runs after every job of a server has ended (JobStore.OnDone).
func (s *Server) jobDone(j relay.Job) {
	ctx := context.Background()
	s.mu.Lock()
	defer s.mu.Unlock()
	// An unreachable port fails the job, but the new config runs.
	blocked := j.Code == relay.CodeUnreachablePort || j.Code == relay.CodeChainUnreachable
	skip := j.RelayID
	if j.Kind == relay.KindDeploy && (j.Status == relay.JobSucceeded || blocked) {
		skip = 0 // 订阅中转 changes from during the deploy; SubHash is exact now
	}
	defer s.pushHops(ctx, "服务器部署或卸载完成", skip)
	m, err := s.pushMarks(ctx)
	if err != nil {
		return
	}
	p := m[j.RelayID]
	if p == nil {
		return
	}
	if p.job != "" && p.job != j.ID {
		return // a newer job started before this one got s.mu: that one counts
	}
	p.job = ""
	rl, err := s.st.GetRelay(ctx, j.RelayID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && rl.DeployedAt == nil) {
		s.clearPush(ctx, j.RelayID)
		return
	}
	if err != nil {
		return
	}
	switch j.Kind {
	case relay.KindUninstall: // failed
		p.next = time.Time{}
	case relay.KindDeploy:
		runs := blocked && !s.pendingDeployOf(ctx, rl)
		if j.Status != relay.JobSucceeded && !runs {
			s.pushFailed(ctx, rl, p, j.Error)
			return
		}
		p.unsure, p.tries, p.next = false, 0, time.Time{}
		if !p.dirty {
			// Anything still pending is the owner's own edit: 「立即部署」.
			s.clearPush(ctx, rl.ID)
			return
		}
	}
	s.pushServer(ctx, rl, "部署期间有订阅用户改动")
}

// RunServerPush retries the servers that still wait for subscriber changes,
// also the ones from before a restart. It returns when ctx is done.
func (s *Server) RunServerPush(ctx context.Context) {
	s.mu.Lock()
	s.pushHops(ctx, "启动", 0) // an upgrade or a restored backup
	s.mu.Unlock()
	t := time.NewTicker(s.pushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.retryPush(ctx)
	}
}

func (s *Server) retryPush(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, err := s.pushMarks(ctx); err != nil || len(m) == 0 {
		return
	}
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	known := map[int64]bool{}
	for _, rl := range rls {
		known[rl.ID] = true
		s.pushServer(ctx, rl, "重试")
	}
	for id := range s.push {
		if !known[id] {
			s.clearPush(ctx, id) // deleted
		}
	}
}
