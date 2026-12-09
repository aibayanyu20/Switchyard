package relay

// Deploy of a self-hosted server (v0.9): exit inbounds, optionally plus the
// relay inbound. The relay-only deploy (Deploy without Inbounds) is
// unchanged except for the two skipped steps material / nodes.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

// Error codes of server deploys.
const (
	CodeChainUnreachable    = "chain_unreachable"
	CodeSecretsLost         = "secrets_lost"
	CodeRealityUnreachable  = "reality_target_unreachable"
	CodeInboundPortConflict = "port_conflict"
)

// ServerHooks are the control-plane parts of a server deploy.
type ServerHooks struct {
	// SaveSecrets persists sec (material step; prune after the service runs).
	SaveSecrets func(ctx context.Context, sec model.ServerSecrets) error
	// Deployed runs right after the service started: persist res.Spec
	// (re-picked ports), res.ConfigHash and the deploy state.
	Deployed func(ctx context.Context, res DeployResult) error
	// Nodes upserts the generated nodes of res.Spec and applies the config;
	// it returns inbound key → node id and a step message.
	Nodes func(ctx context.Context, res DeployResult, sec model.ServerSecrets) (map[string]int64, string, error)
	// Delays tests each generated node (and the relay when RoleRelay):
	// key → ms (-1 failed), key → error text, relay ms (-1 = failed or n/a),
	// and skipped=true when sing-box is not running (no delay possible).
	Delays func(ctx context.Context, res DeployResult, nodes map[string]int64) (ms map[string]int, errs map[string]string, relayMs int, skipped bool)
}

// RealityResult is one handshake-target reachability check from the server.
type RealityResult struct {
	Host   string `json:"host"`
	OK     bool   `json:"ok"`
	Ms     int    `json:"ms"`
	Detail string `json:"detail"`
}

// RealityProbe checks from the server that each host answers TLS 1.3 on 443.
func RealityProbe(ctx context.Context, ex Executor, hosts []string) ([]RealityResult, error) {
	var list []string
	for _, h := range hosts {
		if ValidSiteHost(h) && len(list) < 8 {
			list = append(list, h)
		}
	}
	out := []RealityResult{}
	if len(list) == 0 {
		return out, nil
	}
	stdout, _, _, err := runRoot(ctx, ex, realityProbeScript, strings.NewReader(strings.Join(list, "\n")+"\n"), time.Minute)
	if err != nil {
		return nil, err
	}
	kv := parseKV(stdout)
	for i, h := range list {
		n := strconv.Itoa(i)
		ms, _ := strconv.Atoi(kv["reality_ms_"+n])
		r := RealityResult{Host: h, Ms: ms}
		switch kv["reality_"+n] {
		case "ok":
			r.OK = true
			r.Detail = fmt.Sprintf("服务器可以访问 %s（TLS 1.3，%dms）", h, ms)
		case "notool":
			r.OK = true
			r.Detail = "服务器上没有 openssl/curl，无法检测，默认可用"
		default:
			r.Detail = "服务器访问不到该网站，请换一个"
		}
		out = append(out, r)
	}
	return out, nil
}

// ProbeServerTarget connects and probes for a server: the relay port (0 =
// none), the extra inbound ports and the Reality / ShadowTLS targets.
func ProbeServerTarget(ctx context.Context, d Dialer, t Target, c Credentials, wantFP string, port int, extra []PortL4,
	targets []string, owner string, now time.Time) (ProbeResult, []RealityResult, string, error) {
	ex, fp, err := d.Dial(ctx, t, c, wantFP)
	if err != nil {
		return ProbeResult{}, nil, fp, err
	}
	defer ex.Close()
	pr, err := ProbePorts(ctx, ex, port, extra, owner, now)
	pr.Fingerprint = fp
	pr.Trusted = wantFP != "" && fp == wantFP
	if err != nil {
		return pr, nil, fp, err
	}
	rr, err := RealityProbe(ctx, ex, targets)
	return pr, rr, fp, err
}

// RealityCheck connects and runs only the Reality target check.
func RealityCheck(ctx context.Context, d Dialer, t Target, c Credentials, wantFP string, targets []string) ([]RealityResult, error) {
	ex, _, err := d.Dial(ctx, t, c, wantFP)
	if err != nil {
		return nil, err
	}
	defer ex.Close()
	return RealityProbe(ctx, ex, targets)
}

// exitPorts is the per-port L4 set of the exit inbounds (relay port
// excluded), merged per port.
func exitPorts(r model.Relay) []PortL4 {
	c := r
	c.RoleRelay = false // also leaves out the 订阅中转
	return ServerPorts(c)
}

// probePorts is the set the system step probes: exitPorts plus each
// ShadowTLS inner port (TCP, loopback only). The inner ports are not in
// ServerPorts, so the firewall / security-group set is unchanged.
func probePorts(r model.Relay) []PortL4 {
	out := exitPorts(r)
	idx := map[int]int{}
	for i, p := range out {
		idx[p.Port] = i
	}
	for _, sp := range r.Inbounds {
		if sp.Protocol != "shadowtls" || sp.InnerPort <= 0 {
			continue
		}
		if i, ok := idx[sp.InnerPort]; ok {
			out[i].TCP = true
			continue
		}
		idx[sp.InnerPort] = len(out)
		out = append(out, PortL4{Port: sp.InnerPort, TCP: true})
	}
	return out
}

func realityTargets(r model.Relay) []string {
	seen := map[string]bool{}
	var out []string
	for _, sp := range r.Inbounds {
		h := sp.RealityTarget
		if sp.Protocol == "shadowtls" {
			h = sp.HandshakeSite
		}
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// repickPorts replaces busy auto ports of spec (and the relay port when
// !portExplicit) with free random ports. It returns the messages of the
// changes, or an error for a busy explicit port.
func repickPorts(ctx context.Context, ex Executor, spec *model.Relay, pr ProbeResult, portExplicit bool) ([]string, error) {
	busy := map[int]bool{}
	for _, ps := range pr.Ports {
		if ps.Busy() {
			busy[ps.Port] = true
		}
	}
	var msgs []string
	taken := map[int]bool{spec.SSHPort: true}
	for _, m := range spec.NATPorts {
		taken[m.Local] = true // on a NAT machine pick() is for inner ports only
	}
	if spec.RoleRelay {
		taken[spec.ListenPort] = true
	}
	for _, sp := range spec.Inbounds {
		taken[sp.Port] = true
		if sp.InnerPort > 0 {
			taken[sp.InnerPort] = true
		}
	}
	pick := func() (int, error) {
		for range 5 {
			// the range is for ports clients dial: inner ports stay outside it while they can
			cands := innerPortCands(*spec, 4, func(c int) bool { return !taken[c] })
			if len(cands) == 0 {
				break
			}
			for _, c := range cands {
				taken[c] = true
			}
			out, _, _, err := runRoot(ctx, ex, portsBusyScript(cands), nil, stepTimeout)
			if err != nil {
				return 0, err
			}
			kv := parseKV(out)
			for _, c := range cands {
				n := strconv.Itoa(c)
				if kv["busy_tcp_"+n] != "1" && kv["busy_udp_"+n] != "1" {
					return c, nil
				}
			}
		}
		return 0, &Error{Code: CodePortBusy, Msg: "找不到空闲端口", Hint: "请手动指定端口后重新部署"}
	}
	// pickPublic picks a port clients reach: any free one, or on a NAT
	// machine a free forwarded one >= lo, one of the 订阅中转 or a 转发端口
	// only when no other is left (nothing may listen there yet).
	tried := map[int]bool{}
	pickPublic := func(lo int) (int, error) {
		if !spec.IsNAT() && HasPortRange(*spec) {
			return pickInRange(ctx, ex, *spec, taken)
		}
		if !spec.IsNAT() {
			return pick()
		}
		if spec.RoleRelay {
			tried[spec.ListenPort] = true
		}
		for _, sp := range spec.Inbounds {
			tried[sp.Port], tried[sp.InnerPort] = true, true
		}
		for pass := 0; ; {
			var cands []int
			for _, m := range spec.NATPorts {
				if len(cands) < 16 && m.Local >= lo && !tried[m.Local] && natUsable(*spec, m) && (pass > 0 || !spec.RoleRelay || !subUses(*spec, m.Local)) {
					cands = append(cands, m.Local)
				}
			}
			if len(cands) == 0 && pass == 0 {
				pass++
				continue
			}
			if len(cands) == 0 {
				return 0, &Error{Code: CodePortBusy, Msg: "可用端口都被占用了",
					Hint: "请停掉服务器上占用端口的程序，或者在「NAT 端口」里多填几个端口后重新部署"}
			}
			out, _, _, err := runRoot(ctx, ex, portsBusyScript(cands), nil, stepTimeout)
			if err != nil {
				return 0, err
			}
			kv := parseKV(out)
			for _, c := range cands {
				n := strconv.Itoa(c)
				if kv["busy_tcp_"+n] != "1" && kv["busy_udp_"+n] != "1" {
					return c, nil
				}
				tried[c] = true
			}
		}
	}
	if spec.RoleRelay && pr.PortBusy {
		if portExplicit {
			return nil, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("中转端口 %d 已被其他程序占用", spec.ListenPort), Hint: otherPortHint(*spec)}
		}
		c, err := pickPublic(minRelayPort)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, fmt.Sprintf("中转端口 %d 已被占用，已自动换用端口 %d", spec.ListenPort, c))
		spec.ListenPort = c
	}
	for i := range spec.Inbounds {
		sp := &spec.Inbounds[i]
		// The inner port is loopback only and never in a node: always
		// safe to repick.
		if sp.Protocol == "shadowtls" && sp.InnerPort > 0 && busy[sp.InnerPort] && sp.InnerPort != sp.Port {
			c, err := pick()
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, fmt.Sprintf("%s 的内部端口 %d 已被占用，已自动换用端口 %d", InboundLabel(*sp), sp.InnerPort, c))
			sp.InnerPort = c
		}
		if !busy[sp.Port] {
			continue
		}
		if sp.TLSMode == "acme" && sp.Security == "tls" {
			return nil, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("%s 的端口 %d 已被服务器上其他程序占用", InboundLabel(*sp), sp.Port),
				Hint: "自动申请证书必须使用 TCP 443 端口，请停掉占用这个端口的程序"}
		}
		if !sp.PortAuto {
			return nil, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("%s 的端口 %d 已被服务器上其他程序占用", InboundLabel(*sp), sp.Port),
				Hint: "请在「出口协议」里换一个端口，或者停掉占用这个端口的程序"}
		}
		c, err := pickPublic(1)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, fmt.Sprintf("%s 的端口 %d 已被占用，已自动换用端口 %d", InboundLabel(*sp), sp.Port, c))
		sp.Port = c
	}
	return msgs, nil
}

// pickInRange picks a free port of the 放行的端口区间 of r that is not in
// taken (and takes it). The 订阅中转 and 转发端口 give theirs only when no
// other is left: they move by themselves.
func pickInRange(ctx context.Context, ex Executor, r model.Relay, taken map[int]bool) (int, error) {
	for pass := range 2 {
		var cands []int
		for _, c := range portCands(r, 0) {
			if !taken[c] && (pass > 0 || !subUses(r, c)) {
				cands = append(cands, c)
			}
		}
		for k := 0; len(cands) > 0 && k < 8; k++ { // 128 tries are enough: the others are no likelier free
			batch := cands[:min(16, len(cands))]
			cands = cands[len(batch):]
			out, _, _, err := runRoot(ctx, ex, portsBusyScript(batch), nil, stepTimeout)
			if err != nil {
				return 0, err
			}
			kv := parseKV(out)
			for _, c := range batch {
				taken[c] = true
				if n := strconv.Itoa(c); kv["busy_tcp_"+n] != "1" && kv["busy_udp_"+n] != "1" {
					return c, nil
				}
			}
		}
	}
	return 0, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("放行的端口区间 %s 里的端口都被占用了", r.PortRange),
		Hint: "请停掉服务器上占用这些端口的程序，或者在安全组里放行更大的区间、改好「放行的端口区间」后重新部署"}
}

func deployServer(ctx context.Context, run *Run, req DeployRequest) (_ DeployResult, retErr error) {
	now := req.Now
	if now == nil {
		now = time.Now
	}
	res := DeployResult{DelayMs: -1, Inbounds: []InboundResult{}}
	spec := req.Relay
	spec.Inbounds = append([]model.InboundSpec(nil), req.Relay.Inbounds...)
	if spec.RoleRelay {
		spec.ListenPort = req.ListenPort
	}
	spec.SubFwd = req.Options.Fwd
	sec := model.ServerSecrets{Inbounds: map[string]model.InboundSecret{}}
	if req.Secrets != nil {
		sec = *req.Secrets
		if sec.Inbounds == nil {
			sec.Inbounds = map[string]model.InboundSecret{}
		}
	}
	run.AddSecrets(append(req.Credentials.Secrets(), spec.Key)...)
	run.AddSecrets(SecretValues(sec)...)
	run.AddSecrets(spec.SubKey)
	run.AddSecrets(req.Options.Secrets()...)
	if spec.RoleRelay && (spec.ListenPort < 1024 || spec.ListenPort > 65535) {
		return res, newErr(CodeInternal, "内部错误：端口 %d 无效", spec.ListenPort)
	}

	ex, err := connect(ctx, run, req.Dialer, spec, req.Credentials)
	if err != nil {
		return res, err
	}
	defer ex.Close()

	// --- legacy takeover (adoption): the old service runs until ours starts
	var adopt *takeover
	if req.Legacy != nil {
		if adopt, err = legacyTakeover(ctx, run, ex, spec, now()); err != nil {
			return res, err
		}
		defer func() { adopt.finish(ctx, retErr == nil) }()
	} else if err := settleForDeploy(ctx, ex); err != nil {
		return res, err
	}

	// --- system
	run.Begin(StepSystem, "正在检查系统和端口")
	relayPort := 0
	if spec.RoleRelay {
		relayPort = spec.ListenPort
	}
	pr, err := ProbePorts(ctx, ex, relayPort, append(probePorts(spec), subPorts(spec)...), req.Owner, now())
	if err != nil {
		return res, err
	}
	if adopt != nil {
		adopt.acceptPort(&pr)
	}
	if len(pr.Blockers) > 0 {
		msgs := make([]string, len(pr.Blockers))
		for i, b := range pr.Blockers {
			msgs[i] = b.Message
		}
		return res, &Error{Code: pr.Blockers[0].Code, Msg: strings.Join(msgs, "；")}
	}
	changes, err := repickPorts(ctx, ex, &spec, pr, req.PortExplicit)
	if err != nil {
		if adopt == nil {
			err = legacyHolds443(ctx, ex, spec, err)
		}
		return res, err
	}
	subMsgs, err := repickSubPort(ctx, ex, &spec, pr, req.Options.Hop)
	if err != nil {
		return res, err
	}
	changes = append(changes, subMsgs...)
	if subMsgs, err = repickFwdPorts(ctx, ex, &spec, pr); err != nil {
		return res, err
	}
	changes = append(changes, subMsgs...)
	opts := req.Options
	opts.Fwd = spec.SubFwd
	var warns []string
	for _, w := range pr.Warnings {
		switch w.Code {
		case CodePortBusy, "firewall_iptables":
			continue
		case "clock_skew":
			if !spec.RoleRelay && !hasSS2022(spec) {
				continue
			}
		}
		warns = append(warns, w.Message)
	}
	warns = append(warns, changes...)
	if pr.Firewall == "iptables-drop" {
		warns = append(warns, "检测到 iptables 默认拒绝入站，部署后请手动放行："+fmtPorts(ServerPorts(spec)))
	}
	if targets := realityTargets(spec); len(targets) > 0 {
		rr, err := RealityProbe(ctx, ex, targets)
		if err != nil {
			return res, err
		}
		for _, x := range rr {
			if !x.OK {
				warns = append(warns, fmt.Sprintf("服务器访问不到 %s，Reality/ShadowTLS 会连不上，请换一个伪装网站（%s）", x.Host, CodeRealityUnreachable))
			}
		}
	}
	sysMsg := strings.Join(nonEmpty(pr.OSPretty, pr.Arch, "systemd"), " · ")
	res.Arch, res.OS, res.ListenPort = pr.Arch, pr.OSPretty, spec.ListenPort
	if len(warns) > 0 {
		run.End(StepSystem, StepWarn, sysMsg+"；"+strings.Join(warns, "；"))
	} else {
		run.End(StepSystem, StepDone, sysMsg+" · 端口可用")
	}
	if err := checkCtx(ctx); err != nil {
		return res, err
	}

	// --- binary + upload
	pin := SingBoxSHA256[pr.Arch]
	if pr.InstalledSHA == pin {
		run.Begin(StepBinary, "")
		run.End(StepBinary, StepSkipped, fmt.Sprintf("已安装 sing-box %s，无需下载", SingBoxVersion))
		run.Begin(StepUpload, "")
		run.End(StepUpload, StepSkipped, "已是当前版本，跳过上传")
	} else if err := deployBinary(ctx, run, req, ex, pr); err != nil {
		return res, err
	}
	res.SingBoxVersion = SingBoxVersion
	if err := checkCtx(ctx); err != nil {
		return res, err
	}

	// --- material
	run.Begin(StepMaterial, "正在准备密钥和证书")
	hadNaive := sec.NaiveCert
	changed, err := EnsureMaterial(spec, &sec, now(), false)
	if err != nil {
		return res, newErr(CodeInternal, "生成密钥失败：%s", err.Error())
	}
	run.AddSecrets(SecretValues(sec)...)
	if changed && req.Hooks.SaveSecrets != nil {
		if err := req.Hooks.SaveSecrets(context.WithoutCancel(ctx), sec); err != nil {
			return res, newErr(CodeInternal, "保存密钥失败：%s", err.Error())
		}
	}
	matMsg := fmt.Sprintf("已准备 %d 个协议的密钥", len(spec.Inbounds))
	if sec.Cert != nil {
		matMsg += "和自签名证书"
	}
	if sec.NaiveCert != nil && hadNaive != nil && sec.NaiveCert.NotAfter != hadNaive.NotAfter {
		matMsg += "；Naive 证书已续期至 " + sec.NaiveCert.NotAfter.Format("2006-01-02")
	}
	run.End(StepMaterial, StepDone, matMsg)

	// --- camouflage (trojan fallback)
	if HasFallback(spec) {
		if err := deployCamouflage(ctx, run, ex); err != nil {
			return res, err
		}
	}

	// --- config
	run.Begin(StepConfig, "正在写入配置")
	cfg, err := BuildServerConfigOpts(spec, sec, pr.IPv6, opts)
	if err != nil {
		return res, &Error{Code: CodeSecretsLost, Msg: "生成配置失败：" + err.Error(), Hint: "服务器密钥丢失，需要重新生成，已生成的节点会自动更新"}
	}
	_, errOut, code, err := runRoot(ctx, ex, configScript(req.Owner), bytes.NewReader(cfg), stepTimeout)
	if err != nil {
		return res, err
	}
	switch code {
	case 0:
	case 6:
		return res, &Error{Code: CodeConfigCheckFailed, Msg: "服务器配置校验失败：" + truncate(strings.TrimSpace(errOut), 500)}
	default:
		return res, newErr(CodeInternal, "写入配置失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	var labels []string
	if spec.RoleRelay {
		labels = append(labels, fmt.Sprintf("中转 %d", spec.ListenPort))
	}
	if spec.SubPort > 0 {
		labels = append(labels, fmt.Sprintf("订阅中转 %d", spec.SubPort))
	}
	if fp := fwdPorts(spec); len(fp) > 0 {
		var ps []string
		for _, p := range fp {
			ps = append(ps, strconv.Itoa(p.Port))
		}
		labels = append(labels, "转发端口 "+strings.Join(ps, "、"))
	}
	for _, sp := range SortedInbounds(spec) {
		labels = append(labels, fmt.Sprintf("%s %d", InboundLabel(sp), sp.Port))
	}
	takeoverScript := ""
	if adopt != nil {
		if err := adopt.seed(ctx); err != nil {
			return res, err
		}
		if err := checkCtx(ctx); err != nil {
			return res, err
		}
		takeoverScript = legacyScript(legacySwitchScript, adopt.svc)
	}
	run.End(StepConfig, StepDone, strings.Join(labels, " · "))

	// --- service
	run.Begin(StepService, "正在启动服务")
	var tcpWait, udpWait []int
	if spec.RoleRelay {
		tcpWait = append(tcpWait, spec.ListenPort)
	}
	for _, sp := range spec.Inbounds {
		l := listenWaitL4(sp)
		if l.TCP {
			tcpWait = append(tcpWait, sp.Port)
		}
		if l.UDP {
			udpWait = append(udpWait, sp.Port)
		}
	}
	if adopt != nil {
		adopt.switching = true
	}
	out, errOut, code, err := runRoot(ctx, ex, serverServiceScript(tcpWait, udpWait, takeoverScript), strings.NewReader(unitFileFor(lowPorts(spec))), stepTimeout)
	if err != nil {
		return res, err
	}
	if code != 0 {
		e := &Error{Code: CodeServiceFailed, Msg: "服务启动失败", Hint: "查看日志了解原因"}
		e.Log = strings.TrimSpace(out + "\n" + errOut)
		return res, e
	}
	svcMsg := "switchyard-relay 服务运行中"
	if adopt != nil {
		if err := adopt.confirm(ctx, spec, now); err != nil {
			return res, err
		}
		svcMsg += "，已接替旧服务，" + adopt.domain + " 的证书有效"
	}
	run.End(StepService, StepDone, svcMsg)
	res.Spec = spec
	res.ConfigHash = FullHash(spec, opts)
	bg := context.WithoutCancel(ctx)
	if req.Hooks.Deployed != nil {
		if err := req.Hooks.Deployed(bg, res); err != nil {
			return res, newErr(CodeInternal, "保存部署状态失败：%s", err.Error())
		}
	}
	if pruned, _ := EnsureMaterial(spec, &sec, now(), true); pruned && req.Hooks.SaveSecrets != nil {
		_ = req.Hooks.SaveSecrets(bg, sec)
	}

	// --- firewall (never fatal)
	set := ServerPorts(spec)
	sg := fmtPorts(set) // the host firewall filters local ports
	run.Begin(StepFirewall, "")
	switch {
	case !spec.FirewallAuto:
		// Close what we opened earlier for ports no longer used (never
		// fatal); everything else is left to the user.
		closed := ""
		if out, _, code, err := runRoot(ctx, ex, firewallCloseScript(set), nil, stepTimeout); err == nil && code == 0 &&
			!strings.Contains(out, "removed=0") && strings.Contains(out, "removed=") {
			closed = "；已关闭不再使用的端口"
		} else if err != nil && ctx.Err() != nil {
			return res, err
		}
		run.End(StepFirewall, StepSkipped, "已跳过：你选择自己处理防火墙，请放行："+sg+closed)
	case pr.Firewall == "ufw" || pr.Firewall == "firewalld":
		_, errOut, code, err := runRoot(ctx, ex, firewallSetScript(pr.Firewall, set), nil, stepTimeout)
		if err != nil && ctx.Err() != nil {
			return res, err
		}
		if err != nil || code != 0 {
			msg := strings.TrimSpace(errOut)
			if err != nil {
				msg = err.Error()
			}
			run.Log(StepFirewall, msg)
			run.End(StepFirewall, StepWarn, fmt.Sprintf("自动放行 %s 失败，请手动放行：%s", pr.Firewall, sg))
		} else {
			run.End(StepFirewall, StepDone, fmt.Sprintf("已在 %s 放行：%s", pr.Firewall, sg))
		}
	case pr.Firewall == "iptables-drop":
		run.End(StepFirewall, StepWarn, "检测到 iptables 默认拒绝入站，请手动放行："+sg)
	default:
		run.End(StepFirewall, StepSkipped, "未检测到系统防火墙")
	}

	// --- status report / usage agent (never fatal)
	res.ReportState = deployAgentStep(ctx, run, ex, pr.Arch, spec, opts, req.Report, now)

	// --- nodes
	run.Begin(StepNodes, "正在生成节点")
	nodeIDs := map[string]int64{}
	if req.Hooks.Nodes != nil {
		ids, msg, err := req.Hooks.Nodes(bg, res, sec)
		if err != nil {
			return res, err
		}
		nodeIDs = ids
		run.End(StepNodes, StepDone, msg)
	} else {
		run.End(StepNodes, StepSkipped, "")
	}

	// --- verify
	run.Begin(StepVerify, "正在从本机测试每个协议")
	dialTCP := req.DialTCP
	if dialTCP == nil {
		dialTCP = func(a string, t time.Duration) error {
			c, err := net.DialTimeout("tcp", a, t)
			if err == nil {
				c.Close()
			}
			return err
		}
	}
	host := spec.DialAddress()
	anyTCP := false
	// Logged in to through another server and its nodes go through a relay:
	// nothing connects to it from here.
	chained := spec.SSHViaID != nil && spec.ViaRelayID != nil
	tcpRes := map[int]bool{}
	tcpCheck := func(port int) bool {
		if v, ok := tcpRes[port]; ok {
			return v
		}
		ok := dialTCP(net.JoinHostPort(host, strconv.Itoa(spec.PublicPort(port))), tcpVerifyWait) == nil
		tcpRes[port] = ok
		anyTCP = anyTCP || ok
		return ok
	}
	if spec.RoleRelay {
		res.TCPOk = tcpCheck(spec.ListenPort)
	}
	if sp, ok := SubProbe(spec); ok {
		res.SubBlocked = dialTCP(sp.Addr, tcpVerifyWait) != nil
	}
	res.FwdBlocked = fwdBlocked(spec, dialTCP)
	for _, sp := range SortedInbounds(spec) {
		ir := InboundResult{Key: sp.Key, Label: InboundLabel(sp), Port: spec.PublicPort(sp.Port), NodeID: nodeIDs[sp.Key], DelayMs: -1}
		if L4Of(sp).TCP && !chained {
			v := tcpCheck(sp.Port)
			ir.TCPOk = &v
		}
		res.Inbounds = append(res.Inbounds, ir)
	}
	if !spec.RoleRelay {
		res.TCPOk = anyTCP
	}
	var delays map[string]int
	var derrs map[string]string
	skipped := true
	if req.Hooks.Delays != nil {
		delays, derrs, res.DelayMs, skipped = req.Hooks.Delays(bg, res, nodeIDs)
	}
	okCount, best := 0, -1
	for i := range res.Inbounds {
		ir := &res.Inbounds[i]
		if ms, ok := delays[ir.Key]; ok {
			ir.DelayMs = ms
		}
		ir.Error = derrs[ir.Key]
		if ir.DelayMs >= 0 {
			okCount++
			if best < 0 || ir.DelayMs < best {
				best = ir.DelayMs
			}
		}
	}
	if !spec.RoleRelay {
		res.DelayMs = best
		if chained {
			res.TCPOk = okCount > 0 || skipped
		}
	}
	total := len(res.Inbounds)
	run.SetResult(res)
	switch {
	case adopt != nil && okCount == 0 && (!anyTCP && !chained || !skipped && spec.ViaRelayID != nil):
		// The service was checked on the server itself: old clients reach it
		// as before, so this is no reason to go back.
		run.End(StepVerify, StepWarn, "接管已完成，服务在服务器上工作正常，但从面板这里连不上："+OpenPortsHint(spec))
	case skipped:
		if chained {
			run.End(StepVerify, StepWarn, "sing-box 未运行，跳过测速")
			break
		}
		if !anyTCP && hasTCPInbound(spec) {
			return res, unreachableErr(spec)
		}
		run.End(StepVerify, StepWarn, "端口可连接；sing-box 未运行，跳过测速")
	case okCount == total:
		run.End(StepVerify, StepDone, fmt.Sprintf("%d/%d 个协议可用，最快 %d ms", okCount, total, best))
	case okCount > 0:
		msg := fmt.Sprintf("%d/%d 个协议可用（不可用的请看下方说明）", okCount, total)
		failed := map[string]string{}
		for _, ir := range res.Inbounds {
			if ir.DelayMs < 0 {
				failed[ir.Key] = ir.Error
			}
		}
		if h := UDPBlockedHint(spec, failed); h != "" {
			msg += "。" + h
		}
		run.End(StepVerify, StepWarn, msg)
	case spec.ViaRelayID != nil && (anyTCP || chained):
		msg := "本机可以直连这台出口服务器，但经过中转机就连不上"
		if chained {
			msg = "服务已在服务器上运行，但经过中转机连不上"
		}
		extra := ""
		if len(req.ExtraViaHosts) > 0 {
			extra = fmt.Sprintf("；还加了额外中转的话，也要允许它们的 IP（%s）", strings.Join(req.ExtraViaHosts, "、"))
		}
		return res, &Error{Code: CodeChainUnreachable, Msg: msg,
			Hint: fmt.Sprintf("中转机连不上这台出口服务器，请检查出口服务器的安全组是否允许中转机 IP（%s）访问%s：%s", req.ViaRelayHost, extra, SecurityGroupText(spec))}
	case !anyTCP:
		return res, unreachableErr(spec)
	default:
		run.End(StepVerify, StepWarn, fmt.Sprintf("端口可以连接，但 %d 个协议测速都失败了：服务器可能无法访问外网，或时间不准", total))
	}
	return res, nil
}

func unreachableErr(spec model.Relay) *Error {
	return &Error{Code: CodeUnreachablePort,
		Msg:  "服务已在服务器上运行，但从这里连不上",
		Hint: "服务已在服务器上运行，但从这里连不上。" + OpenPortsHint(spec)}
}

func hasTCPInbound(r model.Relay) bool {
	for _, sp := range r.Inbounds {
		if L4Of(sp).TCP {
			return true
		}
	}
	return r.RoleRelay
}

func hasSS2022(r model.Relay) bool {
	for _, sp := range r.Inbounds {
		if sp.Protocol == "shadowtls" || (sp.Protocol == "shadowsocks" && strings.HasPrefix(sp.Method, "2022-")) {
			return true
		}
	}
	return false
}
