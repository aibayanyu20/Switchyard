package api

// Relay jobs (v0.7): deploy / uninstall / suggest, test, health checks,
// job polling and the sing-box tarball cache.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"switchyard/internal/compiler"
	"switchyard/internal/model"
	"switchyard/internal/relay"
	"switchyard/internal/runtime"
	"switchyard/internal/store"
)

const (
	relayHealthInterval = 5 * time.Minute
	relayHealthFirst    = time.Minute
	relayTCPTimeout     = 5 * time.Second
	relayDelayTimeout   = 8 * time.Second
	maxSuggestNodes     = 200
	suggestChunk        = 16
)

func (s *Server) busyRelay(w http.ResponseWriter, id int64) bool {
	if jid := s.jobs.Active(id); jid != "" {
		writeCode(w, http.StatusConflict, "relay_busy", msgRelayBusy, map[string]any{"jobId": jid})
		return true
	}
	return false
}

func (s *Server) writeJobStart(w http.ResponseWriter, j *relay.Job, err error, relayID int64) {
	if errors.Is(err, relay.ErrBusy) {
		s.busyRelay(w, relayID)
		return
	}
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": j})
}

// saveCredsIfAsked stores c (sealed) when the request asked for it.
func (s *Server) saveCredsIfAsked(ctx context.Context, rl model.Relay, save *bool, c *relay.Credentials) {
	if save == nil || !*save || c == nil || c.IsZero() {
		return
	}
	blob, err := s.sealer.Seal(*c)
	if err != nil {
		return
	}
	rl.Credentials = blob
	if _, err := s.st.UpdateRelay(ctx, rl); err != nil {
		s.log.Warn("relay: save credentials", "relay", rl.ID, "err", err)
	}
}

func tcpCheck(addr string) error {
	c, err := net.DialTimeout("tcp", addr, relayTCPTimeout)
	if err == nil {
		c.Close()
	}
	return err
}

func strPtr(s string) *string { return &s }

// ---------------------------------------------------------------------------
// POST /api/relays/{id}/deploy
// ---------------------------------------------------------------------------

type deployBody struct {
	Credentials     *relay.Credentials `json:"credentials"`
	ListenPort      json.RawMessage    `json:"listenPort"`
	BinarySource    string             `json:"binarySource"`
	SaveCredentials *bool              `json:"saveCredentials"`
	// Regenerate (v0.9 servers): new keys/certs for every inbound (after
	// secrets_lost); the generated nodes are updated in place.
	Regenerate bool `json:"regenerate"`
	// AdoptLegacy (v0.10): stop and replace an old Trojan-script install
	// found by POST /api/servers/{id}/adopt (rolled back on failure).
	AdoptLegacy bool `json:"adoptLegacy"`
}

func legacyOf(b bool) *relay.LegacyInfo {
	if !b {
		return nil
	}
	return &relay.LegacyInfo{}
}

func (s *Server) handleDeployRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b deployBody
	if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	switch b.BinarySource {
	case "":
		b.BinarySource = relay.SourceAuto
	case relay.SourceAuto, relay.SourceLocal, relay.SourceRemote:
	default:
		writeProblems(w, "binarySource 只能是 auto、local 或 remote", nil)
		return
	}
	if p := validateCreds(b.Credentials, ""); p != nil {
		writeProblems(w, "凭据无效", p)
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if s.busyRelay(w, id) {
		return
	}
	if rl.HostKeyFingerprint == "" {
		writeCode(w, http.StatusConflict, "untrusted", msgUntrusted, nil)
		return
	}
	rl.AuthType = credsAuthType(rl.AuthType, b.Credentials)
	if p := validateCreds(b.Credentials, rl.AuthType); p != nil {
		writeProblems(w, "凭据无效", p)
		return
	}
	port, explicit := rl.ListenPort, rl.DeployedAt != nil
	if b.ListenPort != nil && string(b.ListenPort) != "null" {
		n, err := strconv.Atoi(string(b.ListenPort))
		if err != nil || !validListenPort(n) {
			writeProblems(w, "中转端口必须在 1024-65535 之间", nil)
			return
		}
		if n == 0 && rl.IsNAT() && !rl.RoleRelay {
			// no relay inbound: nothing to pick
		} else if n == 0 {
			if port, explicit = relay.PickListenPort(rl), false; port == 0 && relay.HasPortRange(rl) {
				writeProblems(w, relay.RangeShortMsg(rl, "中转", 1, 0), nil)
				return
			} else if port == 0 {
				writeProblems(w, "没有别的可用端口了：请在「NAT 端口」里多填几个 1024 以上的内网端口", nil)
				return
			}
		} else if rl.IsNAT() && !relay.NATHas(rl, n) {
			writeProblems(w, fmt.Sprintf("内网端口 %d 不在这台 NAT 机器的可用端口里", n), nil)
			return
		} else {
			port, explicit = n, true
		}
	}
	creds, ok := s.credsFor(w, rl, b.Credentials)
	if !ok {
		return
	}
	s.saveCredsIfAsked(ctx, rl, b.SaveCredentials, b.Credentials)
	j, err := s.launchDeploy(ctx, rl, creds, port, explicit, b.BinarySource, b.Regenerate, legacyOf(b.AdoptLegacy))
	var lost *secretsLostError
	if errors.As(err, &lost) {
		writeCode(w, http.StatusConflict, relay.CodeSecretsLost, "服务器密钥丢失（本机密钥文件被更换？）",
			map[string]any{"hint": "服务器密钥丢失，需要重新生成，已生成的节点会自动更新"})
		return
	}
	var se *storeErr
	if errors.As(err, &se) {
		s.writeStoreErr(w, se.err)
		return
	}
	s.writeJobStart(w, j, err, id)
}

type secretsLostError struct{}

func (*secretsLostError) Error() string { return "secrets lost" }

type storeErr struct{ err error }

func (e *storeErr) Error() string { return e.err.Error() }

// launchDeploy starts the deploy job of rl (caller holds s.mu and checked
// busy / trust / credentials). Used by POST deploy and by the automatic
// redeploys after subscriber changes (v0.10).
func (s *Server) launchDeploy(ctx context.Context, rl model.Relay, creds relay.Credentials, port int, explicit bool,
	source string, regenerate bool, legacy *relay.LegacyInfo) (*relay.Job, error) {
	id := rl.ID
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, &storeErr{err}
	}
	owner, err := s.owner(ctx, id)
	if err != nil {
		return nil, &storeErr{err}
	}
	if rl.IsExit() && !rl.RoleRelay {
		port, explicit = 0, false
	}
	var sec *model.ServerSecrets
	if rl.IsExit() {
		opened, err := s.sealer.OpenSecrets(id, rl.InboundSecrets)
		if err != nil && !regenerate {
			return nil, &secretsLostError{}
		}
		if regenerate {
			opened = model.ServerSecrets{}
		}
		if miss := relay.MissingSecrets(rl, opened); len(miss) > 0 && len(rl.InboundSecrets) > 0 && !regenerate {
			// keys added without material (should not happen): generated in the material step
			s.log.Info("server deploy: generating missing secrets", "server", id, "keys", len(miss))
		}
		sec = &opened
	}
	req := relay.DeployRequest{Relay: rl, Credentials: creds, ListenPort: port, PortExplicit: explicit,
		BinarySource: source, Mirror: st.GithubMirror, Owner: owner,
		Cache: s.bin, Dialer: s.dialerFor(ctx, rl), Now: s.now, Secrets: sec, Legacy: legacy}
	if rl.ViaRelayID != nil {
		if via, err := s.st.GetRelay(ctx, *rl.ViaRelayID); err == nil {
			req.ViaRelayHost = via.DialAddress()
		}
	}
	for _, x := range rl.ViaExtraIDs {
		if via, err := s.st.GetRelay(ctx, x); err == nil {
			req.ExtraViaHosts = append(req.ExtraViaHosts, via.DialAddress())
		}
	}
	if req.Options, err = s.serverOptions(ctx, rl); err != nil {
		return nil, &storeErr{err}
	}
	s.reportOptions(&req, st)
	if len(req.Options.Hop) == 0 {
		req.Relay.SubPort = 0 // this deploy has no 订阅中转; the record keeps the port
	} else {
		if rl.SubKey == "" {
			rl.SubKey = relay.NewSS2022Key(model.RelaySS2022Method)
			if err := s.st.SetRelaySub(ctx, id, rl.SubPort, rl.SubKey); err != nil {
				return nil, &storeErr{err}
			}
		}
		next := rl
		next.ListenPort = port
		req.Relay.SubKey, req.Relay.SubPort = rl.SubKey, relay.PickSubPort(next)
	}
	if len(req.Options.Fwd) > 0 {
		next := rl
		next.ListenPort, next.SubPort = port, req.Relay.SubPort
		req.Options.Fwd = relay.PickFwdPorts(next, req.Options.Fwd)
	}
	secrets := append(creds.Secrets(), rl.Key, rl.SubKey)
	if sec != nil {
		secrets = append(secrets, relay.SecretValues(*sec)...)
	}
	secrets = append(secrets, req.Options.Secrets()...)
	// Mark deploying before the job starts (it may finish at once).
	if err := s.st.SetRelayDeploy(ctx, id, store.RelayDeployState{Status: model.RelayDeploying}); err != nil {
		return nil, &storeErr{err}
	}
	j, err := s.jobs.Start(id, relay.KindDeploy, relay.DeployStepsOpts(rl, req.Options, legacy != nil), secrets, func(jctx context.Context, run *relay.Run) error {
		// a job that ended between Configured and Started / Failed
		// (cancelled, lost connection) leaves no extra token accepted
		defer s.stat.clearPending(id, "")
		if req.Relay.IsExit() {
			return s.runServerDeploy(jctx, run, req)
		}
		return s.runDeploy(jctx, run, req)
	})
	if err != nil {
		_ = s.st.SetRelayDeploy(ctx, id, store.RelayDeployState{Status: rl.Status, Message: rl.StatusMessage})
		return nil, err
	}
	s.pushStarted(ctx, j)
	return j, nil
}

// reportOptions sets up the 状态上报 step of req (v0.33): every deploy runs
// it. When the servers can reach the panel (agentReportURL) it carries a
// fresh token. Once report.json with that token is on the server its hash
// is accepted next to the stored one (the restarted agent's first report
// must not be refused); it replaces the stored one only once the agent
// was restarted with it. A step that fails before that keeps the old hash
// (an agent still running there has the old token). Otherwise the step
// takes the report off the server, clears the hash and warns why.
func (s *Server) reportOptions(req *relay.DeployRequest, st model.Settings) {
	id := req.Relay.ID
	req.Options.Report = true
	hash := ""
	if u, ok, why := s.agentReportURL(st); ok {
		req.Options.ReportURL = u
		req.Options.ReportToken, hash = newAgentToken()
	} else {
		req.Options.ReportURL, req.Options.ReportWhy = "", why
	}
	h := relay.ReportHooks{Removed: func(ctx context.Context) {
		if err := s.st.SetRelayReportHash(ctx, id, ""); err != nil {
			s.log.Warn("deploy: clear report token", "server", id, "err", err)
		}
	}}
	if hash != "" {
		// since is on the status monitor's clock (it stamps the reports);
		// the hooks run on the deploy job's goroutine, one after the other.
		var since time.Time
		h.Configured = func(context.Context) error {
			s.stat.setPending(id, hash)
			since = s.stat.now()
			return nil
		}
		h.Started = func(ctx context.Context) error {
			defer s.stat.clearPending(id, hash)
			if err := s.st.SetRelayReportHash(ctx, id, hash); err != nil {
				s.log.Warn("deploy: save report token", "server", id, "err", err)
				return err
			}
			return nil
		}
		h.Failed = func(context.Context) { s.stat.clearPending(id, hash) }
		h.Arrived = func(ctx context.Context, _ time.Time, d time.Duration) bool {
			if s.reportWait > 0 {
				d = s.reportWait
			}
			if since.IsZero() {
				since = s.stat.now()
			}
			return s.waitAgentReport(ctx, id, since, d)
		}
	}
	req.Report = h
}

// runDeploy is the deploy job: remote steps, then the deploy state, apply
// and delay test (verify), then the final relay status.
func (s *Server) runDeploy(jctx context.Context, run *relay.Run, req relay.DeployRequest) error {
	id := req.Relay.ID
	bg := context.WithoutCancel(jctx)
	record := func(status model.RelayStatus, msg string, res relay.DeployResult) error {
		now := s.now().UTC()
		dp := &now
		port, ver := res.ListenPort, res.SingBoxVersion
		if err := s.st.SetRelayDeploy(bg, id, store.RelayDeployState{Status: status, Message: msg,
			Arch: strPtr(res.Arch), OS: strPtr(res.OS), SingBoxVersion: &ver, ListenPort: &port, DeployedAt: &dp}); err != nil {
			return err
		}
		if err := s.st.SetDeployedHash(bg, id, res.ConfigHash); err != nil {
			return err
		}
		if err := s.subDeployed(bg, req, res); err != nil {
			return err
		}
		s.pruneGeneratedNodes(bg, id)
		return nil
	}
	req.Verify = func(ctx context.Context, res relay.DeployResult) (int, relay.StepStatus, string) {
		s.mu.Lock()
		if err := record(model.RelayReady, "", res); err != nil {
			s.mu.Unlock()
			return -1, relay.StepWarn, "保存部署状态失败：" + err.Error()
		}
		apply := s.applyLocked(bg, "部署中转机 "+req.Relay.Name)
		s.mu.Unlock()
		run.SetApplyResult(apply)
		rl, err := s.st.GetRelay(bg, id)
		if err != nil {
			return -1, relay.StepWarn, err.Error()
		}
		if !s.rt.Status().Running {
			return -1, relay.StepSkipped, "端口可连接；sing-box 未运行，跳过经中转机测速"
		}
		if !rl.Enabled {
			return -1, relay.StepSkipped, "端口可连接；中转机未启用，跳过测速"
		}
		ms, derr := s.relayDelay(ctx, rl)
		if derr != nil {
			_ = s.st.SetRelayCheck(bg, id, -1, s.now().UTC(), model.RelayReady, "")
			return -1, relay.StepWarn, "端口可连接，但经中转机访问测速地址失败：" + derr.Error() + "（中转机本身可能无法访问外网，或服务器时间不准）"
		}
		_ = s.st.SetRelayCheck(bg, id, ms, s.now().UTC(), model.RelayReady, "")
		return ms, relay.StepDone, fmt.Sprintf("端口可连接，经中转机访问测速地址 %d ms", ms)
	}
	res, err := relay.Deploy(jctx, run, req)
	if err == nil {
		s.subReachable(bg, req, res)
		return nil
	}
	var re *relay.Error
	if errors.As(err, &re) && re.Code == relay.CodeUnreachablePort {
		s.mu.Lock()
		if rerr := record(model.RelayUnreachable, re.Msg, res); rerr != nil {
			s.log.Warn("relay: record deploy", "relay", id, "err", rerr)
		}
		apply := s.applyLocked(bg, "部署中转机 "+req.Relay.Name+"（端口未放行）")
		s.mu.Unlock()
		run.SetApplyResult(apply)
		_ = s.st.SetRelayCheck(bg, id, -1, s.now().UTC(), model.RelayUnreachable, re.Msg)
		s.subReachable(bg, req, res)
		return err
	}
	msg := err.Error()
	if re != nil {
		msg = re.Msg
		if re.Code == relay.CodeCanceled {
			msg = "部署已取消"
		}
	}
	msg = relay.Redact(msg, append(req.Credentials.Secrets(), req.Relay.Key)...)
	if derr := s.st.SetRelayDeploy(bg, id, store.RelayDeployState{Status: model.RelayFailed, Message: msg}); derr != nil {
		s.log.Warn("relay: record failure", "relay", id, "err", derr)
	}
	s.log.Info("relay deploy failed", "relay", id, "code", codeOf(err))
	return err
}

// subDeployed records what a deploy has put on the server for subscribers.
func (s *Server) subDeployed(ctx context.Context, req relay.DeployRequest, res relay.DeployResult) error {
	if len(req.Options.Hop) > 0 {
		if err := s.st.SetRelaySub(ctx, req.Relay.ID, res.Spec.SubPort, req.Relay.SubKey); err != nil {
			return err
		}
	}
	if err := s.st.SetRelayFwd(ctx, req.Relay.ID, res.Spec.SubFwd, relay.KeptFwd(req.Relay, res.Spec)); err != nil {
		return err
	}
	return s.st.SetRelaySubState(ctx, req.Relay.ID, relay.HopHash(res.Spec, req.Options.Hop, res.Spec.SubFwd), relay.KeptDests(req.Relay.SubDests, res.Spec))
}

const alertSubBlocked = "sub_relay_blocked"

// subReachable reminds of a closed 订阅中转 port: it is new on the server, so
// the security group of the provider often does not let it through, and
// nothing but the phones would notice. The same goes for a NAT machine that
// has no port for it.
func (s *Server) subReachable(ctx context.Context, req relay.DeployRequest, res relay.DeployResult) {
	s.recheck.deployed(req.Relay.ID, s.now())
	s.fwdReachable(ctx, req, res)
	if len(req.Options.Hop) > 0 && res.Spec.SubPort == 0 {
		msg := relay.NoSubPortMsg
		if relay.HasPortRange(res.Spec) {
			msg = relay.RangeShortMsg(res.Spec, "订阅中转", 1, 0) + relay.SubDirectNote
		}
		_ = s.st.RaiseAlert(ctx, alertSubBlocked, pushRef(req.Relay.ID), model.AlertWarn, fmt.Sprintf("「%s」%s。", req.Relay.Name, msg))
		return
	}
	if !res.SubBlocked {
		_ = s.st.ClearAlert(ctx, alertSubBlocked, pushRef(req.Relay.ID))
		return
	}
	_ = s.st.RaiseAlert(ctx, alertSubBlocked, pushRef(req.Relay.ID), model.AlertWarn, subBlockedMsg(req.Relay.Name, res.Spec, false))
}

// subBlockedMsg is the alert of a closed 订阅中转 port of spec (deploy and
// RunPortRecheck).
func subBlockedMsg(name string, spec model.Relay, slow bool) string {
	return fmt.Sprintf("「%s」的%s。在此之前，订阅里经由它的节点用不了。%s", name, relay.SubBlockedHint(spec), relay.AutoRecheckNote(spec, slow))
}

// fwdBlockedMsg is the alert of the closed 转发端口 (local) of spec.
func fwdBlockedMsg(name string, spec model.Relay, ports []int, slow bool) string {
	return fmt.Sprintf("「%s」的%s。在此之前，Quantumult X、Shadowrocket 和分享链接里经由它的节点用不了。%s", name, relay.FwdBlockedHint(spec, ports), relay.AutoRecheckNote(spec, slow))
}

const alertFwdBlocked = "sub_fwd_blocked"

// fwdReachable is subReachable for the 转发端口.
func (s *Server) fwdReachable(ctx context.Context, req relay.DeployRequest, res relay.DeployResult) {
	missing := 0
	for _, f := range res.Spec.SubFwd {
		if f.Port == 0 {
			missing++
		}
	}
	switch {
	case missing > 0:
		msg := relay.NoFwdPortMsg(missing)
		if relay.HasPortRange(res.Spec) {
			n := len(res.Spec.SubFwd)
			msg = relay.RangeShortMsg(res.Spec, "转发端口", n, n-missing) + relay.FwdDirectNote
		}
		_ = s.st.RaiseAlert(ctx, alertFwdBlocked, pushRef(req.Relay.ID), model.AlertWarn, fmt.Sprintf("「%s」%s。", req.Relay.Name, msg))
	case len(res.FwdBlocked) > 0:
		_ = s.st.RaiseAlert(ctx, alertFwdBlocked, pushRef(req.Relay.ID), model.AlertWarn, fwdBlockedMsg(req.Relay.Name, res.Spec, res.FwdBlocked, false))
	default:
		_ = s.st.ClearAlert(ctx, alertFwdBlocked, pushRef(req.Relay.ID))
	}
}

// pruneGeneratedNodes removes the generated nodes left on a server that is
// now deployed relay-only (every exit protocol was removed while 「中转机」
// stayed on): the relay-only deploy has no node step, and generated nodes
// cannot be deleted by hand. Referenced nodes are kept (the reference check
// of UpsertServerNodes); the user is told on the next deploy / node list.
// Caller holds s.mu.
func (s *Server) pruneGeneratedNodes(ctx context.Context, id int64) {
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return
	}
	has := false
	for _, n := range nodes {
		has = has || (n.ServerID != nil && *n.ServerID == id)
	}
	if !has {
		return
	}
	if _, _, removed, err := s.st.UpsertServerNodes(ctx, id, nil); err != nil {
		s.log.Warn("relay deploy: generated nodes kept", "relay", id, "err", err)
	} else {
		s.log.Info("relay deploy: removed generated nodes", "relay", id, "count", len(removed))
	}
}

func codeOf(err error) string {
	var re *relay.Error
	if errors.As(err, &re) {
		return re.Code
	}
	return relay.CodeInternal
}

// relayDelay runs a Clash API delay test on relay-<id>.
func (s *Server) relayDelay(ctx context.Context, rl model.Relay) (int, error) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return -1, err
	}
	return s.rt.Delay(ctx, compiler.OutboundTag(model.RelayRef(rl.ID)), st.LatencyTestURL, relayDelayTimeout)
}

// ---------------------------------------------------------------------------
// POST /api/relays/{id}/uninstall
// ---------------------------------------------------------------------------

type uninstallBody struct {
	Credentials     *relay.Credentials `json:"credentials"`
	RemoveRecord    bool               `json:"removeRecord"`
	Detach          bool               `json:"detach"`
	SaveCredentials *bool              `json:"saveCredentials"`
}

func (s *Server) handleUninstallRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b uninstallBody
	if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if s.busyRelay(w, id) {
		return
	}
	if rl.HostKeyFingerprint == "" {
		writeCode(w, http.StatusConflict, "untrusted", msgUntrusted, nil)
		return
	}
	rl.AuthType = credsAuthType(rl.AuthType, b.Credentials)
	if p := validateCreds(b.Credentials, rl.AuthType); p != nil {
		writeProblems(w, "凭据无效", p)
		return
	}
	if b.RemoveRecord {
		snap, err := s.refSnapshot(ctx)
		if err != nil {
			s.writeStoreErr(w, err)
			return
		}
		if relayDeleteConflict(w, snap, id, b.Detach) {
			return
		}
	}
	creds, ok := s.credsFor(w, rl, b.Credentials)
	if !ok {
		return
	}
	if !b.RemoveRecord {
		s.saveCredsIfAsked(ctx, rl, b.SaveCredentials, b.Credentials)
	}
	prevStatus := rl.Status
	owner, err := s.owner(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	req := relay.UninstallRequest{Relay: rl, Credentials: creds, Dialer: s.dialerFor(ctx, rl), Owner: owner}
	if err := s.st.SetRelayDeploy(ctx, id, store.RelayDeployState{Status: model.RelayDeploying}); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	usecrets := append(creds.Secrets(), rl.Key)
	if sec, err := s.sealer.OpenSecrets(id, rl.InboundSecrets); err == nil {
		usecrets = append(usecrets, relay.SecretValues(sec)...)
	}
	j, err := s.jobs.Start(id, relay.KindUninstall, relay.UninstallSteps(), usecrets,
		func(jctx context.Context, run *relay.Run) error {
			bg := context.WithoutCancel(jctx)
			if err := relay.Uninstall(jctx, run, req); err != nil {
				msg := relay.Redact(err.Error(), append(creds.Secrets(), rl.Key)...)
				if derr := s.st.SetRelayDeploy(bg, id, store.RelayDeployState{Status: prevStatus, Message: "卸载失败：" + msg}); derr != nil {
					s.log.Warn("relay: restore status", "relay", id, "err", derr)
				}
				return err
			}
			if b.RemoveRecord {
				s.mu.Lock()
				defer s.mu.Unlock()
				nodes, _ := s.st.ListNodes(bg)
				detached := []int64{}
				for _, n := range nodesViaRelay(nodes, id) {
					detached = append(detached, n.ID)
				}
				if err := s.st.DeleteRelay(bg, id, b.Detach); err != nil {
					_ = s.st.SetRelayDeploy(bg, id, store.RelayDeployState{Status: model.RelayNew, Message: "已从服务器卸载",
						SingBoxVersion: strPtr(""), DeployedAt: new(*time.Time)})
					return &relay.Error{Code: relay.CodeInternal, Msg: "已从服务器卸载，但删除记录失败：" + trimSentinel(err, store.ErrConflict)}
				}
				apply := s.applyLocked(bg, "卸载并删除中转机 "+rl.Name)
				run.SetApplyResult(apply)
				run.SetResult(map[string]any{"removed": true, "detached": detached})
				return nil
			}
			if err := s.st.SetRelayDeploy(bg, id, store.RelayDeployState{Status: model.RelayNew, Message: "已从服务器卸载",
				SingBoxVersion: strPtr(""), DeployedAt: new(*time.Time)}); err != nil {
				s.log.Warn("relay: record uninstall", "relay", id, "err", err)
			}
			_ = s.st.SetDeployedHash(bg, id, "")
			_ = s.st.SetRelayReportHash(bg, id, "") // sy-agent and report.json are gone
			_ = s.st.SetRelaySubState(bg, id, "", nil)
			_ = s.st.SetRelayFwd(bg, id, nil, nil)
			_ = s.st.ClearAlert(bg, alertSubBlocked, pushRef(id))
			_ = s.st.ClearAlert(bg, alertFwdBlocked, pushRef(id))
			run.SetResult(map[string]any{"removed": false, "detached": []int64{}})
			return nil
		})
	if err != nil {
		_ = s.st.SetRelayDeploy(ctx, id, store.RelayDeployState{Status: rl.Status, Message: rl.StatusMessage})
	} else {
		s.pushStarted(ctx, j)
	}
	s.writeJobStart(w, j, err, id)
}

// ---------------------------------------------------------------------------
// POST /api/relays/{id}/test, health checks
// ---------------------------------------------------------------------------

type checkOutcome struct {
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"latencyMs,omitempty"`
	Error     string `json:"error"`
}

// checkRelay runs TCP + (when sing-box runs) delay and records the result.
// The status flips only between ready and unreachable.
func (s *Server) checkRelay(ctx context.Context, rl model.Relay) (tcp checkOutcome, delay checkOutcome) {
	if rl.IsExit() {
		tcp, delay, _ = s.checkServer(ctx, rl)
		return tcp, delay
	}
	return s.checkRelayOnly(ctx, rl)
}

// checkRelayOnly checks the relay inbound (TCP + delay) and records it.
func (s *Server) checkRelayOnly(ctx context.Context, rl model.Relay) (tcp checkOutcome, delay checkOutcome) {
	addr := net.JoinHostPort(rl.DialAddress(), strconv.Itoa(rl.PublicPort(rl.ListenPort)))
	ms := -1
	delay = checkOutcome{LatencyMs: -1}
	if err := tcpCheck(addr); err != nil {
		tcp.Error = "连不上 " + addr + "：" + cleanErr(err)
		delay.Error = "端口不通，跳过测速"
	} else {
		tcp.OK = true
		if !s.rt.Status().Running {
			delay.Error = "sing-box 未运行"
		} else if d, err := s.relayDelay(ctx, rl); err != nil {
			delay.Error = err.Error()
		} else {
			delay = checkOutcome{OK: true, LatencyMs: d}
			ms = d
		}
	}
	status, msg := rl.Status, rl.StatusMessage
	switch rl.Status {
	case model.RelayReady, model.RelayUnreachable:
		if tcp.OK {
			status, msg = model.RelayReady, ""
		} else {
			status = model.RelayUnreachable
			msg = fmt.Sprintf("本机连不上 %s。请确认中转机在运行，并在云服务商「安全组/防火墙」放行 TCP 和 UDP 端口 %d", addr, rl.ListenPort)
			if rl.IsNAT() {
				msg = fmt.Sprintf("本机连不上 %s。请确认中转机在运行。%s", addr, relay.OpenPortsHint(rl))
			}
		}
	}
	if s.jobs.Active(rl.ID) != "" {
		// A deploy/uninstall started while we were measuring: its result wins.
		return tcp, delay
	}
	if err := s.st.SetRelayCheck(context.WithoutCancel(ctx), rl.ID, ms, s.now().UTC(), status, msg); err != nil {
		s.log.Warn("relay check: store", "relay", rl.ID, "err", err)
	}
	return tcp, delay
}

func (s *Server) handleTestRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if jid := s.jobs.Active(id); jid != "" {
		writeCode(w, http.StatusConflict, "relay_busy", msgRelayBusy, map[string]any{"jobId": jid})
		return
	}
	var tcp, delay checkOutcome
	items := []map[string]any{}
	if rl.IsExit() {
		tcp, delay, items = s.checkServer(ctx, rl)
	} else {
		tcp, delay = s.checkRelay(ctx, rl)
	}
	v, err := s.relayViewByID(ctxNoCancel(r), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"relay": v, "server": v, "tcp": tcp, "delay": delay, "inbounds": items})
}

// RunRelayHealth resets relays left "deploying" by a restart, then checks
// every enabled, deployed relay without a running job every 5 minutes.
// It returns when ctx is done.
func (s *Server) RunRelayHealth(ctx context.Context) {
	if err := s.st.ResetInterruptedRelays(ctx); err != nil {
		s.log.Warn("relay: reset interrupted", "err", err)
	}
	every := s.relayHealth
	if every <= 0 {
		every = relayHealthInterval
	}
	first := min(relayHealthFirst, every)
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		relays, err := s.st.ListRelays(ctx)
		if err == nil {
			for _, rl := range relays {
				if !rl.Enabled || rl.DeployedAt == nil || s.jobs.Active(rl.ID) != "" || ctx.Err() != nil {
					continue
				}
				s.checkRelay(ctx, rl)
			}
		}
		t.Reset(every)
	}
}

// ---------------------------------------------------------------------------
// POST /api/relays/{id}/suggest
// ---------------------------------------------------------------------------

type suggestProbe struct {
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"latencyMs"`
	Error     string `json:"error"`
}

type suggestItem struct {
	NodeID         int64        `json:"nodeId"`
	Name           string       `json:"name"`
	Protocol       string       `json:"protocol"`
	CurrentRelayID *int64       `json:"currentRelayId"`
	Direct         suggestProbe `json:"direct"`
	ViaRelay       suggestProbe `json:"viaRelay"`
	Recommend      string       `json:"recommend"` // relay | direct | either | unreachable
	Faster         string       `json:"faster"`    // direct | relay | ""
	UDP            bool         `json:"udp"`
}

type suggestResult struct {
	RelayID int64         `json:"relayId"`
	TestURL string        `json:"testUrl"`
	Items   []suggestItem `json:"items"`
	// Total is the number of candidate nodes; when the default selection
	// (no nodeIds) has more than maxSuggestNodes, only the first
	// maxSuggestNodes are tested and Truncated is set.
	Total     int  `json:"total"`
	Truncated bool `json:"truncated,omitempty"`
}

func freeLoopbackAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	l.Close()
	return addr, nil
}

func probeOf(r runtime.ProbeResult, ok bool) suggestProbe {
	if !ok {
		return suggestProbe{LatencyMs: -1, Error: "未测试"}
	}
	if r.Ms < 0 || r.Err != "" {
		return suggestProbe{LatencyMs: -1, Error: r.Err}
	}
	return suggestProbe{OK: true, LatencyMs: r.Ms}
}

func recommend(d, v suggestProbe) (rec, faster string) {
	switch {
	case !d.OK && v.OK:
		return "relay", ""
	case d.OK && !v.OK:
		return "direct", ""
	case d.OK && v.OK:
		if v.LatencyMs < d.LatencyMs {
			return "either", "relay"
		}
		return "either", "direct"
	}
	return "unreachable", ""
}

func (s *Server) handleSuggestRelay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var b struct {
		NodeIDs []int64 `json:"nodeIds"`
	}
	if r.ContentLength != 0 && !decodeJSON(w, r, maxBodyBytes, &b) {
		return
	}
	ctx := ctxNoCancel(r)
	rl, err := s.st.GetRelay(ctx, id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	if !rl.HasRelayRole() {
		writeCode(w, http.StatusConflict, "not_relay", "这台服务器没有开启中转功能", nil)
		return
	}
	if rl.DeployedAt == nil {
		writeCode(w, http.StatusConflict, "not_deployed", "请先部署中转机", nil)
		return
	}
	if ok, _ := s.rt.Available(); !ok {
		writeError(w, http.StatusServiceUnavailable, "sing-box 不可用")
		return
	}
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	byID := make(map[int64]model.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var pick []model.Node
	total := 0
	if len(b.NodeIDs) == 0 {
		// Default: every enabled node, those already on this relay first;
		// beyond the cap the rest are skipped (and reported) rather than
		// rejecting the request, so 自动检测 works with big subscriptions.
		var on, other []model.Node
		for _, n := range nodes {
			if !n.Enabled {
				continue
			}
			if n.RelayID != nil && *n.RelayID == id {
				on = append(on, n)
			} else {
				other = append(other, n)
			}
		}
		pick = append(on, other...)
		total = len(pick)
		if len(pick) > maxSuggestNodes {
			pick = pick[:maxSuggestNodes]
		}
	} else {
		seen := map[int64]bool{}
		for _, nid := range b.NodeIDs {
			n, ok := byID[nid]
			if !ok {
				writeError(w, http.StatusNotFound, fmt.Sprintf("未找到：节点 %d", nid))
				return
			}
			if !seen[nid] {
				seen[nid] = true
				pick = append(pick, n)
			}
		}
	}
	if len(pick) > maxSuggestNodes {
		writeProblems(w, "一次最多检测 200 个节点", nil)
		return
	}
	if total == 0 {
		total = len(pick)
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	steps := []relay.Step{{ID: "prepare", Title: "准备检测"}, {ID: "test", Title: "测速"}, {ID: "finish", Title: "汇总"}}
	j, err := s.jobs.Start(id, relay.KindSuggest, steps, []string{rl.Key}, func(jctx context.Context, run *relay.Run) error {
		return s.runSuggest(jctx, run, rl, pick, st, total)
	})
	s.writeJobStart(w, j, err, id)
}

func (s *Server) runSuggest(ctx context.Context, run *relay.Run, rl model.Relay, nodes []model.Node, st model.Settings, total int) error {
	truncated := total > len(nodes)
	note := ""
	if truncated {
		note = fmt.Sprintf("（共 %d 个启用的节点，一次最多检测 %d 个，只检测前 %d 个）", total, maxSuggestNodes, len(nodes))
	}
	run.Begin("prepare", fmt.Sprintf("准备检测 %d 个节点", len(nodes))+note)
	secretB := make([]byte, 16)
	_, _ = rand.Read(secretB)
	secret := hex.EncodeToString(secretB)
	run.AddSecrets(secret)
	// Validate every node once; nodes the compiler rejects are reported
	// per item instead of failing the job.
	tags := map[int64][2]string{}
	bad := map[int64]string{}
	var good []model.Node
	for _, n := range nodes {
		if _, _, err := compiler.ProbeConfig(st, []model.Node{n}, rl, "127.0.0.1:1", secret); err != nil {
			bad[n.ID] = err.Error()
			continue
		}
		good = append(good, n)
	}
	run.End("prepare", relay.StepDone, fmt.Sprintf("%d 个节点待测", len(good))+note)

	run.Begin("test", "正在分别测试直连和经中转机")
	results := map[string]runtime.ProbeResult{}
	run.Progress("test", 0, int64(len(nodes)))
	done := len(bad)
	for i := 0; i < len(good); i += suggestChunk {
		chunk := good[i:min(i+suggestChunk, len(good))]
		addr, err := freeLoopbackAddr()
		if err != nil {
			return &relay.Error{Code: relay.CodeInternal, Msg: "内部错误：" + err.Error()}
		}
		cfg, t, err := compiler.ProbeConfig(st, chunk, rl, addr, secret)
		if err != nil {
			return &relay.Error{Code: relay.CodeInternal, Msg: "内部错误：" + err.Error()}
		}
		var list []string
		for nid, pair := range t {
			tags[nid] = pair
			list = append(list, pair[0], pair[1])
		}
		res, err := s.rt.ProbeDelays(ctx, cfg, addr, secret, list, st.LatencyTestURL, relayDelayTimeout)
		if ctx.Err() != nil {
			return &relay.Error{Code: relay.CodeCanceled, Msg: "已取消"}
		}
		if err != nil {
			return &relay.Error{Code: relay.CodeInternal, Msg: "测速失败：" + err.Error()}
		}
		for k, v := range res {
			results[k] = v
		}
		done += len(chunk)
		run.Progress("test", int64(done), int64(len(nodes)))
	}
	run.End("test", relay.StepDone, fmt.Sprintf("已测试 %d 个节点", len(nodes)))

	run.Begin("finish", "")
	out := suggestResult{RelayID: rl.ID, TestURL: st.LatencyTestURL, Items: []suggestItem{}, Total: total, Truncated: truncated}
	counts := map[string]int{}
	for _, n := range nodes {
		it := suggestItem{NodeID: n.ID, Name: n.Name, Protocol: n.Protocol, CurrentRelayID: n.RelayID,
			UDP: n.Protocol != "http"}
		if msg, isBad := bad[n.ID]; isBad {
			it.Direct = suggestProbe{LatencyMs: -1, Error: msg}
			it.ViaRelay = it.Direct
		} else {
			pair := tags[n.ID]
			d, dok := results[pair[0]]
			v, vok := results[pair[1]]
			it.Direct, it.ViaRelay = probeOf(d, dok), probeOf(v, vok)
		}
		it.Recommend, it.Faster = recommend(it.Direct, it.ViaRelay)
		counts[it.Recommend]++
		out.Items = append(out.Items, it)
	}
	run.SetResult(out)
	run.End("finish", relay.StepDone, fmt.Sprintf("需要中转 %d 个，直连即可 %d 个，都能用 %d 个，都不通 %d 个",
		counts["relay"], counts["direct"], counts["either"], counts["unreachable"])+note)
	return nil
}

// ---------------------------------------------------------------------------
// jobs
// ---------------------------------------------------------------------------

func (s *Server) handleGetRelayJob(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobs.Get(r.PathValue("jobId"))
	if !ok {
		writeError(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": j})
}

func (s *Server) handleCancelRelayJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("jobId")
	if _, ok := s.jobs.Get(id); !ok {
		writeError(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	s.jobs.Cancel(id)
	// Give the job a moment to observe the cancel so the response shows it.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if j, ok := s.jobs.Get(id); !ok || j.Status != relay.JobRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	j, _ := s.jobs.Get(id)
	writeJSON(w, http.StatusOK, map[string]any{"job": j})
}

// ---------------------------------------------------------------------------
// binaries
// ---------------------------------------------------------------------------

func (s *Server) handleRelayBinaries(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.GetSettings(r.Context())
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	items := []relay.BinaryStatus{s.bin.Status("amd64"), s.bin.Status("arm64")}
	writeJSON(w, http.StatusOK, map[string]any{"version": relay.SingBoxVersion, "mirror": st.GithubMirror, "items": items})
}

// handleRelayAction dispatches POST /api/relays/{id}/{action}.
func (s *Server) handleRelayAction(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") == "binaries" {
		s.handleUploadRelayBinary(w, r, r.PathValue("action"))
		return
	}
	switch r.PathValue("action") {
	case "deploy":
		s.handleDeployRelay(w, r)
	case "uninstall":
		s.handleUninstallRelay(w, r)
	case "test":
		s.handleTestRelay(w, r)
	case "suggest":
		s.handleSuggestRelay(w, r)
	case "reality-check":
		s.handleRealityCheck(w, r)
	default:
		writeError(w, http.StatusNotFound, "接口不存在")
	}
}

func (s *Server) handleUploadRelayBinary(w http.ResponseWriter, r *http.Request, arch string) {
	if !relay.ValidArch(arch) {
		writeProblems(w, "架构只能是 amd64 或 arm64", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, relay.MaxTarball)
	if err := s.bin.Put(arch, r.Body); err != nil {
		var mbe *http.MaxBytesError
		var re *relay.Error
		switch {
		case errors.As(err, &mbe):
			writeError(w, http.StatusRequestEntityTooLarge, "文件过大")
		case errors.As(err, &re):
			writeProblems(w, re.Msg, nil)
		default:
			s.writeStoreErr(w, err)
		}
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	writeJSON(w, http.StatusOK, map[string]any{"item": s.bin.Status(arch)})
}
