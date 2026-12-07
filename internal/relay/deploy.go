package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

const (
	stepTimeout   = 5 * time.Minute
	uploadTimeout = 10 * time.Minute
	minFreeMB     = 200
	maxClockSkew  = 30
	tcpVerifyWait = 5 * time.Second
	// RandomPortMin / RandomPortMax bound automatically chosen listen ports.
	RandomPortMin = 20000
	RandomPortMax = 60000
)

// Issue is one blocker or warning of a probe.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ProbeResult is what the system probe found on a relay. The JSON form is
// the "system" object of POST /api/relays/probe.
type ProbeResult struct {
	Fingerprint      string      `json:"-"`
	Trusted          bool        `json:"-"` // wantFP matched (false on TOFU)
	OS               string      `json:"os"`
	OSPretty         string      `json:"osPretty"`
	OSVersion        string      `json:"-"`
	Arch             string      `json:"arch"`
	RawArch          string      `json:"rawArch"`
	Systemd          bool        `json:"systemd"`
	Privilege        string      `json:"privilege"` // root | sudo-nopasswd | sudo-password
	FreeMB           int         `json:"freeMb"`
	Firewall         string      `json:"firewall"` // ufw | firewalld | iptables-drop | ""
	ClockSkewSec     int         `json:"clockSkewSec"`
	IPv6             bool        `json:"ipv6"`
	InstalledVersion string      `json:"installedVersion"` // "" none, pinned version, "unknown"
	InstalledSHA     string      `json:"-"`
	OtherOwner       bool        `json:"otherOwner"`
	PortBusy         bool        `json:"portBusy"`
	Port             int         `json:"port"`
	Tools            []string    `json:"-"`
	Ports            []PortState `json:"-"`
	Blockers         []Issue     `json:"-"`
	Warnings         []Issue     `json:"-"`
}

func (p ProbeResult) hasTool(t string) bool {
	for _, x := range p.Tools {
		if x == t {
			return true
		}
	}
	return false
}

// RandomPort returns a random port in [RandomPortMin, RandomPortMax].
func RandomPort() int {
	n, err := rand.Int(rand.Reader, big.NewInt(RandomPortMax-RandomPortMin+1))
	if err != nil {
		return RandomPortMin + int(time.Now().UnixNano()%int64(RandomPortMax-RandomPortMin+1))
	}
	return RandomPortMin + int(n.Int64())
}

// privilegeOf reports how ex obtains root ("root" when unknown).
func privilegeOf(ex Executor) string {
	if p, ok := ex.(Privileged); ok && p.Privilege() != "" {
		return p.Privilege()
	}
	return PrivRoot
}

// runRoot runs cmd as root with a timeout and maps transport / sudo
// failures to *Error. A non-zero exit is returned in code with err == nil.
func runRoot(ctx context.Context, ex Executor, cmd string, stdin io.Reader, timeout time.Duration) (string, string, int, error) {
	c, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, errOut, code, err := ex.Run(c, cmd, stdin, true)
	if err != nil {
		if ctx.Err() != nil {
			return out, errOut, code, newErr(CodeCanceled, "已取消")
		}
		return out, errOut, code, transportErr(c, err)
	}
	if code != 0 && privilegeOf(ex) == PrivSudoPassword {
		low := strings.ToLower(errOut)
		if strings.Contains(low, "must have a tty") || strings.Contains(low, "incorrect password") {
			return out, errOut, code, sudoErr(errOut, "")
		}
	}
	return out, errOut, code, nil
}

func parseKV(out string) map[string]string {
	kv := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k != "" {
			kv[k] = strings.TrimSpace(v)
		}
	}
	return kv
}

// Probe gathers the relay's system facts (one round trip, as root) and
// classifies blockers / warnings for deploying on port. owner is
// "<instanceId>:<relayId>" (relayId 0 before the record exists).
func Probe(ctx context.Context, ex Executor, port int, owner string, now time.Time) (ProbeResult, error) {
	return ProbePorts(ctx, ex, port, nil, owner, now)
}

// ProbePorts is Probe plus busy checks of extra ports (port 0 = no relay
// port; v0.9 servers).
func ProbePorts(ctx context.Context, ex Executor, port int, extra []PortL4, owner string, now time.Time) (ProbeResult, error) {
	out, errOut, code, err := runRoot(ctx, ex, probeScriptPorts(port, extra), nil, stepTimeout)
	if err != nil {
		return ProbeResult{}, err
	}
	if code != 0 && strings.TrimSpace(out) == "" {
		return ProbeResult{}, newErr(CodeInternal, "系统检查失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	kv := parseKV(out)
	pr := parseProbe(kv, port, owner, privilegeOf(ex), now)
	pr.Ports = parsePortLines(kv, extra)
	return pr, nil
}

// PortState is the probe result of one extra port.
type PortState struct {
	Port    int  `json:"port"`
	TCP     bool `json:"tcp"`
	UDP     bool `json:"udp"`
	BusyTCP bool `json:"busyTcp"`
	BusyUDP bool `json:"busyUdp"`
	// Ours: some transport of the port is held by our running unit
	// (compat; OursTCP / OursUDP are per transport).
	Ours    bool `json:"ours"`
	OursTCP bool `json:"oursTcp"`
	OursUDP bool `json:"oursUdp"`
}

// Busy reports whether a needed transport is taken by another program.
// Ownership only excuses the transport our unit actually holds.
func (p PortState) Busy() bool {
	return (p.TCP && p.BusyTCP && !p.OursTCP) || (p.UDP && p.BusyUDP && !p.OursUDP)
}

func parsePortLines(kv map[string]string, extra []PortL4) []PortState {
	out := []PortState{}
	for _, p := range extra {
		n := strconv.Itoa(p.Port)
		out = append(out, PortState{Port: p.Port, TCP: p.TCP, UDP: p.UDP, BusyTCP: kv["port_busy_tcp_"+n] == "1",
			BusyUDP: kv["port_busy_udp_"+n] == "1", OursTCP: kv["port_ours_tcp_"+n] == "1", OursUDP: kv["port_ours_udp_"+n] == "1"})
		s := &out[len(out)-1]
		s.Ours = s.OursTCP || s.OursUDP
	}
	return out
}

func parseProbe(kv map[string]string, port int, owner, priv string, now time.Time) ProbeResult {
	p := ProbeResult{Port: port, Privilege: priv, RawArch: kv["arch"], OS: kv["os_id"],
		OSVersion: kv["os_ver"], OSPretty: kv["os_pretty"], Systemd: kv["systemd"] == "1",
		Firewall: kv["fw"], IPv6: kv["ipv6"] == "1", InstalledSHA: kv["installed"]}
	if p.OSPretty == "" {
		p.OSPretty = strings.TrimSpace(p.OS + " " + p.OSVersion)
	}
	p.Arch = archMap[p.RawArch]
	if kb, err := strconv.ParseInt(kv["freekb"], 10, 64); err == nil {
		p.FreeMB = int(kb / 1024)
	} else {
		p.FreeMB = -1
	}
	for _, t := range []string{"sha256sum", "tar", "gzip", "useradd", "ss", "curl", "wget", "systemctl"} {
		if kv["tool_"+t] == "1" {
			p.Tools = append(p.Tools, t)
		}
	}
	if ts, err := strconv.ParseInt(kv["now"], 10, 64); err == nil {
		p.ClockSkewSec = int(ts - now.Unix())
	}
	p.InstalledVersion = VersionForSHA(p.InstalledSHA)
	if o, ok := kv["owner"]; ok && o != "" && o != owner {
		p.OtherOwner = true
	}
	p.PortBusy = port > 0 && kv["port_busy"] == "1" && kv["port_ours"] != "1"

	block := func(code, format string, args ...any) {
		p.Blockers = append(p.Blockers, Issue{Code: code, Message: fmt.Sprintf(format, args...)})
	}
	warn := func(code, format string, args ...any) {
		p.Warnings = append(p.Warnings, Issue{Code: code, Message: fmt.Sprintf(format, args...)})
	}
	if k := kv["kernel"]; k != "" && k != "Linux" {
		block(CodeUnsupportedOS, "只支持 Linux，检测到 %s", k)
	}
	if !p.Systemd {
		block(CodeNoSystemd, "目标机没有运行 systemd，暂不支持自动部署（OpenVZ/LXC 等容器类 VPS）")
	}
	if p.Arch == "" {
		block(CodeUnsupportedArch, "不支持的 CPU 架构 %s（只支持 x86_64 / arm64）", p.RawArch)
	}
	var missing []string
	for _, t := range []string{"sha256sum", "tar", "gzip", "useradd", "systemctl"} {
		if !p.hasTool(t) && !(t == "systemctl" && !p.Systemd) {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		block(CodeMissingTools, "服务器缺少命令：%s（请先安装，例如 apt install coreutils tar）", strings.Join(missing, ", "))
	}
	if p.FreeMB >= 0 && p.FreeMB < minFreeMB {
		block(CodeDiskFull, "/opt 剩余空间不足 200 MB")
	}
	if priv == "" {
		block(CodeNoRoot, "账号没有 root 权限，也不能使用 sudo")
	}
	if p.ClockSkewSec > maxClockSkew || p.ClockSkewSec < -maxClockSkew {
		warn("clock_skew", "服务器时间与本机相差 %d 秒；ss2022 要求两边误差 30 秒以内，请在服务器上开启时间同步：timedatectl set-ntp true", abs(p.ClockSkewSec))
	}
	if p.OtherOwner {
		warn("other_owner", "这台服务器已被另一个 Switchyard 或另一条中转机记录部署过，继续部署会覆盖原有中转服务")
	}
	if p.PortBusy {
		warn(CodePortBusy, "端口 %d 已被占用，部署时会自动换一个随机端口", port)
	}
	if p.Firewall == "iptables-drop" && port > 0 {
		warn("firewall_iptables", "检测到 iptables 默认拒绝入站，部署后请手动放行 TCP+UDP 端口 %d", port)
	}
	if !p.hasTool("ss") {
		warn("no_ss", "缺少 ss 命令，跳过端口占用检查")
	}
	if !p.hasTool("curl") && !p.hasTool("wget") {
		warn("no_downloader", "缺少 curl/wget：只能由面板上传 sing-box")
	}
	if p.Blockers == nil {
		p.Blockers = []Issue{}
	}
	if p.Warnings == nil {
		p.Warnings = []Issue{}
	}
	return p
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ---------------------------------------------------------------------------
// Deploy
// ---------------------------------------------------------------------------

// Deploy step ids.
const (
	StepConnect  = "connect"
	StepSystem   = "system"
	StepBinary   = "binary"
	StepUpload   = "upload"
	StepMaterial = "material"
	StepConfig   = "config"
	StepService  = "service"
	StepFirewall = "firewall"
	StepNodes    = "nodes"
	StepVerify   = "verify"
	StepStop     = "stop"
	StepCleanup  = "cleanup"
)

// DeploySteps lists the deploy steps in order.
func DeploySteps() []Step {
	return []Step{{ID: StepConnect, Title: "连接"}, {ID: StepSystem, Title: "检查系统"},
		{ID: StepBinary, Title: "准备 sing-box"}, {ID: StepUpload, Title: "上传"},
		{ID: StepMaterial, Title: "准备密钥和证书"},
		{ID: StepConfig, Title: "写入配置"}, {ID: StepService, Title: "启动服务"},
		{ID: StepFirewall, Title: "放行防火墙"}, {ID: StepNodes, Title: "生成节点"},
		{ID: StepVerify, Title: "连通性测试"}}
}

// UninstallSteps lists the uninstall steps in order.
func UninstallSteps() []Step {
	return []Step{{ID: StepConnect, Title: "连接"}, {ID: StepStop, Title: "停止服务"},
		{ID: StepFirewall, Title: "移除防火墙规则"}, {ID: StepCleanup, Title: "删除文件"}}
}

// Binary sources.
const (
	SourceAuto   = "auto"
	SourceLocal  = "local"
	SourceRemote = "remote"
)

// DeployResult is the job result of a deploy.
type DeployResult struct {
	ListenPort     int    `json:"listenPort"`
	SingBoxVersion string `json:"singBoxVersion"`
	Arch           string `json:"arch"`
	OS             string `json:"os"`
	TCPOk          bool   `json:"tcpOk"`
	DelayMs        int    `json:"delayMs"`
	// SubBlocked: the 订阅中转 port cannot be reached from here.
	SubBlocked bool `json:"subBlocked"`
	// FwdBlocked are the 转发端口 (local) that cannot be reached from here.
	FwdBlocked []int `json:"fwdBlocked,omitempty"`
	// v0.9 servers: one entry per exit inbound (empty for relay-only).
	Inbounds []InboundResult `json:"inbounds"`
	// Spec is what was deployed (ports after re-picking); not in JSON.
	Spec model.Relay `json:"-"`
	// ConfigHash is SpecHash(Spec) of the deployed config.
	ConfigHash string `json:"-"`
	// ReportState is the outcome of the 状态上报 step (ReportState*; ""
	// when the deploy did not get that far or ServerOptions.Report is off).
	ReportState string `json:"-"`
}

// InboundResult is the verify outcome of one exit inbound.
type InboundResult struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Port    int    `json:"port"` // the port clients dial (NAT machines: the public one)
	NodeID  int64  `json:"nodeId"`
	TCPOk   *bool  `json:"tcpOk"` // nil = UDP-only (not TCP-checkable)
	DelayMs int    `json:"delayMs"`
	Error   string `json:"error"`
}

// VerifyFunc is the control-plane part of the verify step, run after the
// TCP check passed: persist the deployment, apply the config and run a
// delay test through the relay. It returns the delay (-1 = failed) and the
// step status (done / warn / skipped) with its message.
type VerifyFunc func(ctx context.Context, res DeployResult) (delayMs int, status StepStatus, msg string)

// DeployRequest describes one deploy (fresh, redeploy or upgrade).
type DeployRequest struct {
	Relay        model.Relay // Host/SSH/fingerprint/key/ID/DialAddress
	Credentials  Credentials
	ListenPort   int  // port to deploy (1024–65535)
	PortExplicit bool // the user asked for ListenPort: never repick it
	BinarySource string
	Mirror       string
	Owner        string // "<instanceId>:<relayId>"
	Cache        *Cache
	Dialer       Dialer
	Verify       VerifyFunc
	Now          func() time.Time
	// DialTCP is the verify (a) dialer (nil = net.DialTimeout).
	DialTCP func(addr string, timeout time.Duration) error

	// v0.9 servers (Relay.Inbounds non-empty); see deployServer.
	Secrets *model.ServerSecrets // opened ServerSecrets (material step fills / renews them)
	Hooks   ServerHooks
	// ViaRelayHost is the dial address of Relay.ViaRelayID (error hints).
	ViaRelayHost string
	// ExtraViaHosts are the dial addresses of Relay.ViaExtraIDs (额外中转,
	// error hints).
	ExtraViaHosts []string
	// Options: subscriber users, the usage agent (plan §5.2 / §6.2) and
	// the status report (v0.33, Options.Report*).
	Options ServerOptions
	// Report connects the 状态上报 step to the panel (Options.Report).
	Report ReportHooks
	// Legacy (adoption): stop the old install before the system step,
	// restore it when the deploy fails, retire it when it succeeds.
	Legacy *LegacyInfo
}

// RelayConfig returns the relay's sing-box server config (a relay-only
// BuildServerConfig; byte-identical to the v0.7 output).
func RelayConfig(port int, key string, ipv6 bool) []byte {
	b, _ := BuildServerConfig(model.Relay{RoleRelay: true, ListenPort: port, Key: key}, model.ServerSecrets{}, ipv6)
	return b
}

func target(r model.Relay) Target {
	return Target{Host: r.Host, Port: r.SSHPort, User: r.SSHUser, AuthType: r.AuthType}
}

// Connect dials the relay and reports the step.
func connect(ctx context.Context, run *Run, d Dialer, r model.Relay, c Credentials) (Executor, error) {
	t := target(r)
	through := ""
	if v, ok := d.(interface{ Through() string }); ok {
		through = "经由「" + v.Through() + "」"
	}
	run.Begin(StepConnect, fmt.Sprintf("正在%s连接 %s@%s", through, t.User, hostPort(t)))
	ex, _, err := d.Dial(ctx, t, c, r.HostKeyFingerprint)
	if err != nil {
		return nil, err
	}
	msg := fmt.Sprintf("已%s登录 %s@%s", through, t.User, hostPort(t))
	switch privilegeOf(ex) {
	case PrivSudoNoPasswd:
		msg += "（sudo 免密）"
	case PrivSudoPassword:
		msg += "（sudo）"
	}
	run.End(StepConnect, StepDone, msg)
	return ex, nil
}

func checkCtx(ctx context.Context) error {
	if ctx.Err() != nil {
		return newErr(CodeCanceled, "已取消")
	}
	return nil
}

// Deploy runs the deploy steps on run. On success and on unreachable_port
// the returned DeployResult describes what is now running on the relay.
func Deploy(ctx context.Context, run *Run, req DeployRequest) (DeployResult, error) {
	now := req.Now
	if now == nil {
		now = time.Now
	}
	if req.Relay.IsExit() {
		return deployServer(ctx, run, req)
	}
	res := DeployResult{DelayMs: -1, Inbounds: []InboundResult{}}
	r := req.Relay
	r.RoleRelay = true // a record without exit inbounds is a relay
	r.SubFwd = req.Options.Fwd
	run.AddSecrets(append(req.Credentials.Secrets(), r.Key, r.SubKey)...)
	run.AddSecrets(req.Options.Secrets()...)
	if req.ListenPort < 1024 || req.ListenPort > 65535 {
		return res, newErr(CodeInternal, "内部错误：端口 %d 无效", req.ListenPort)
	}

	ex, err := connect(ctx, run, req.Dialer, r, req.Credentials)
	if err != nil {
		return res, err
	}
	defer ex.Close()
	if err := settleForDeploy(ctx, ex); err != nil {
		return res, err
	}

	// --- system
	run.Begin(StepSystem, "正在检查系统")
	port := req.ListenPort
	pr, err := ProbePorts(ctx, ex, port, subPorts(r), req.Owner, now())
	if err != nil {
		return res, err
	}
	if len(pr.Blockers) > 0 {
		msgs := make([]string, len(pr.Blockers))
		for i, b := range pr.Blockers {
			msgs[i] = b.Message
		}
		return res, &Error{Code: pr.Blockers[0].Code, Msg: strings.Join(msgs, "；")}
	}
	var warns []string
	repicked := false
	if pr.PortBusy {
		if req.PortExplicit {
			return res, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("端口 %d 已被其他程序占用", port), Hint: otherPortHint(r)}
		}
		found := false
		cur := r
		cur.ListenPort = port
		ranged := !r.IsNAT() && HasPortRange(r)
		var inRange []int // 放行的端口区间: free ones of it
		if ranged {
			used := usedPorts(cur)
			for _, c := range portCands(r, 0) {
				if !used[c] && !subUses(r, c) {
					inRange = append(inRange, c)
				}
			}
		}
		for range 5 {
			cand := RandomPort()
			if ranged {
				if len(inRange) == 0 {
					break
				}
				cand, inRange = inRange[0], inRange[1:]
			}
			if r.IsNAT() {
				if cand = nextNATPort(cur); cand == 0 {
					break
				}
				cur.ListenPort = cand
			}
			if cand == 22 {
				continue
			}
			out, _, _, err := runRoot(ctx, ex, portBusyScript(cand), nil, stepTimeout)
			if err != nil {
				return res, err
			}
			if parseKV(out)["busy"] != "1" {
				port, found = cand, true
				break
			}
		}
		if !found {
			return res, &Error{Code: CodePortBusy, Msg: fmt.Sprintf("端口 %d 已被其他程序占用", req.ListenPort), Hint: otherPortHint(r)}
		}
		repicked = true
	}
	r.ListenPort = port
	subMsgs, err := repickSubPort(ctx, ex, &r, pr, req.Options.Hop)
	if err != nil {
		return res, err
	}
	fwdMsgs, err := repickFwdPorts(ctx, ex, &r, pr)
	if err != nil {
		return res, err
	}
	subMsgs = append(subMsgs, fwdMsgs...)
	opts := req.Options
	opts.Fwd = r.SubFwd
	ports := strconv.Itoa(port) // what to open
	for _, p := range subPorts(r) {
		ports += "、" + strconv.Itoa(p.Port)
	}
	for _, w := range pr.Warnings {
		if w.Code == CodePortBusy {
			continue
		}
		if w.Code == "firewall_iptables" {
			w.Message = fmt.Sprintf("检测到 iptables 默认拒绝入站，部署后请手动放行 TCP+UDP 端口 %s", ports)
		}
		warns = append(warns, w.Message)
	}
	warns = append(warns, subMsgs...)
	if repicked {
		warns = append(warns, fmt.Sprintf("端口 %d 已被占用，已自动换用端口 %d", req.ListenPort, port))
	}
	sysMsg := strings.Join(nonEmpty(pr.OSPretty, pr.Arch, "systemd"), " · ")
	res.Arch, res.OS, res.ListenPort = pr.Arch, pr.OSPretty, port
	if len(warns) > 0 {
		run.End(StepSystem, StepWarn, sysMsg+"；"+strings.Join(warns, "；"))
	} else {
		run.End(StepSystem, StepDone, sysMsg)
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
	} else {
		if err := deployBinary(ctx, run, req, ex, pr); err != nil {
			return res, err
		}
	}
	res.SingBoxVersion = SingBoxVersion
	if err := checkCtx(ctx); err != nil {
		return res, err
	}
	run.Begin(StepMaterial, "")
	run.End(StepMaterial, StepSkipped, "只做中转，无需额外密钥")

	// --- config
	run.Begin(StepConfig, "正在写入配置")
	cfg, err := BuildServerConfigOpts(model.Relay{RoleRelay: true, ListenPort: port, Key: r.Key, SubPort: r.SubPort, SubKey: r.SubKey},
		model.ServerSecrets{}, pr.IPv6, opts)
	if err != nil {
		return res, newErr(CodeInternal, "生成配置失败：%s", err.Error())
	}
	_, errOut, code, err := runRoot(ctx, ex, configScript(req.Owner), bytes.NewReader(cfg), stepTimeout)
	if err != nil {
		return res, err
	}
	switch code {
	case 0:
	case 6:
		return res, &Error{Code: CodeConfigCheckFailed, Msg: "中转机配置校验失败：" + truncate(strings.TrimSpace(errOut), 500)}
	default:
		return res, newErr(CodeInternal, "写入配置失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	run.End(StepConfig, StepDone, fmt.Sprintf("shadowsocks-2022 · 端口 %d", port))

	// --- service
	run.Begin(StepService, "正在启动服务")
	out, errOut, code, err := runRoot(ctx, ex, serviceScript(port), strings.NewReader(unitFile), stepTimeout)
	if err != nil {
		return res, err
	}
	if code != 0 {
		e := &Error{Code: CodeServiceFailed, Msg: "服务启动失败", Hint: "查看日志了解原因"}
		e.Log = strings.TrimSpace(out + "\n" + errOut)
		return res, e
	}
	run.End(StepService, StepDone, "switchyard-relay 服务运行中")

	// --- firewall (never fatal: the service runs already)
	run.Begin(StepFirewall, "")
	switch {
	case !r.FirewallAuto:
		// Close what we opened earlier for ports no longer used (as
		// deployServer does); everything else is left to the user.
		closed := ""
		if out, _, code, err := runRoot(ctx, ex, firewallCloseScript(append([]PortL4{{Port: port, TCP: true, UDP: true}}, subPorts(r)...)), nil, stepTimeout); err == nil && code == 0 &&
			strings.Contains(out, "removed=") && !strings.Contains(out, "removed=0") {
			closed = "；已关闭不再使用的端口"
		} else if err != nil && ctx.Err() != nil {
			return res, err
		}
		run.End(StepFirewall, StepSkipped, fmt.Sprintf("已跳过：你选择自己处理防火墙，请放行 TCP+UDP 端口 %s", ports)+closed)
	case pr.Firewall == "ufw" || pr.Firewall == "firewalld":
		script := firewallScript(pr.Firewall, port)
		if len(subPorts(r)) > 0 {
			script = firewallSetScript(pr.Firewall, append([]PortL4{{Port: port, TCP: true, UDP: true}}, subPorts(r)...))
		}
		_, errOut, code, err := runRoot(ctx, ex, script, nil, stepTimeout)
		if err != nil && ctx.Err() != nil {
			return res, err
		}
		if err != nil || code != 0 {
			msg := strings.TrimSpace(errOut)
			if err != nil {
				msg = err.Error()
			}
			run.Log(StepFirewall, msg)
			run.End(StepFirewall, StepWarn, fmt.Sprintf("自动放行 %s 失败，请手动放行 TCP+UDP 端口 %s", pr.Firewall, ports))
		} else {
			run.End(StepFirewall, StepDone, fmt.Sprintf("已在 %s 放行 TCP+UDP 端口 %s", pr.Firewall, ports))
		}
	case pr.Firewall == "iptables-drop":
		run.End(StepFirewall, StepWarn, fmt.Sprintf("检测到 iptables 默认拒绝入站，请手动放行 TCP+UDP 端口 %s", ports))
	default:
		run.End(StepFirewall, StepSkipped, "未检测到系统防火墙")
	}
	// --- status report (never fatal)
	res.ReportState = deployAgentStep(ctx, run, ex, pr.Arch, r, opts, req.Report, now)
	run.Begin(StepNodes, "")
	run.End(StepNodes, StepSkipped, "只做中转，不生成节点")
	res.Spec = r
	res.Spec.ListenPort = port
	res.ConfigHash = FullHash(res.Spec, opts)

	// --- verify (a): TCP from the control plane
	run.Begin(StepVerify, "正在从本机连接中转端口")
	addr := net.JoinHostPort(r.DialAddress(), strconv.Itoa(r.PublicPort(port)))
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
	// the 订阅中转 port is checked even when the main one is closed, so that
	// its alert is right in both cases
	if sp, ok := SubProbe(r); ok {
		res.SubBlocked = dialTCP(sp.Addr, tcpVerifyWait) != nil
	}
	res.FwdBlocked = fwdBlocked(r, dialTCP)
	if err := dialTCP(addr, tcpVerifyWait); err != nil {
		run.SetResult(res)
		if r.IsNAT() || r.SSHViaID != nil {
			return res, &Error{Code: CodeUnreachablePort, Msg: "服务已在中转机上运行，但本机连不上 " + addr + "。" + OpenPortsHint(res.Spec),
				Hint: OpenPortsHint(res.Spec)}
		}
		open := strconv.Itoa(port)
		if res.SubBlocked || len(res.FwdBlocked) > 0 {
			open = ports
		}
		return res, &Error{Code: CodeUnreachablePort,
			Msg:  fmt.Sprintf("服务已在中转机上运行，但本机连不上 %s。多半是云服务商「安全组/防火墙」没有放行：请在云控制台放行 TCP 和 UDP 端口 %s", addr, open),
			Hint: fmt.Sprintf("请在云服务商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 %s", open)}
	}
	res.TCPOk = true
	// --- verify (b): apply + delay through the relay (API)
	st, msg := StepDone, "端口可连接"
	if req.Verify != nil {
		res.DelayMs, st, msg = req.Verify(ctx, res)
	}
	if res.SubBlocked {
		st, msg = StepWarn, msg+"；"+SubBlockedHint(res.Spec)
	}
	if len(res.FwdBlocked) > 0 {
		st, msg = StepWarn, msg+"；"+FwdBlockedHint(res.Spec, res.FwdBlocked)
	}
	if res.SubBlocked || len(res.FwdBlocked) > 0 {
		msg += "。" + AutoRecheckStepNote(res.Spec)
	}
	run.End(StepVerify, st, msg)
	run.SetResult(res)
	return res, nil
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// deployBinary runs the binary and upload steps.
func deployBinary(ctx context.Context, run *Run, req DeployRequest, ex Executor, pr ProbeResult) error {
	arch := pr.Arch
	pin := SingBoxSHA256[arch]
	src := req.BinarySource
	if src == "" {
		src = SourceAuto
	}
	canRemote := pr.hasTool("curl") || pr.hasTool("wget")
	local := ""
	run.Begin(StepBinary, fmt.Sprintf("正在准备 sing-box %s (%s)", SingBoxVersion, arch))
	switch src {
	case SourceRemote:
		if !canRemote {
			return newErr(CodeDownloadFailed, "下载 sing-box 失败：中转机缺少 curl/wget，只能由面板上传")
		}
		run.End(StepBinary, StepSkipped, "由中转机自己下载")
	default:
		if req.Cache == nil {
			return newErr(CodeDownloadFailed, "下载 sing-box 失败：没有安装包缓存")
		}
		if st := req.Cache.Status(arch); !st.Cached {
			run.Message(StepBinary, fmt.Sprintf("正在下载 sing-box %s (%s)", SingBoxVersion, arch))
		}
		p, err := req.Cache.Ensure(ctx, arch, req.Mirror, func(done, total int64) { run.Progress(StepBinary, done, total) })
		switch {
		case err == nil:
			local = p
			run.End(StepBinary, StepDone, fmt.Sprintf("sing-box %s (%s) 已就绪，校验通过", SingBoxVersion, arch))
		case ctx.Err() != nil:
			return newErr(CodeCanceled, "已取消")
		case src == SourceAuto && canRemote:
			run.Log(StepBinary, err.Error())
			run.End(StepBinary, StepWarn, "面板下载失败，改由中转机自己下载")
		default:
			var re *Error
			if errors.As(err, &re) {
				if re.Hint == "" && re.Code == CodeDownloadFailed {
					re.Hint = "可以在「设置」里填写 GitHub 加速前缀，或让中转机自己下载，或在「系统」页上传安装包"
				}
				return re
			}
			return newErr(CodeDownloadFailed, "下载 sing-box 失败：%s", err.Error())
		}
	}
	if err := checkCtx(ctx); err != nil {
		return err
	}

	if local != "" {
		run.Begin(StepUpload, "正在上传 sing-box 到中转机")
		f, err := os.Open(local)
		if err != nil {
			return newErr(CodeInternal, "内部错误：%s", err.Error())
		}
		defer f.Close()
		_, errOut, code, err := runRoot(ctx, ex, uploadScript(pin, SingBoxVersion, arch), f, uploadTimeout)
		if err != nil {
			return err
		}
		switch code {
		case 0:
		case 3:
			return newErr(CodeChecksumMismatch, "sing-box 安装包校验失败（文件被篡改或下载不完整）")
		default:
			return newErr(CodeInternal, "安装 sing-box 失败：%s", truncate(strings.TrimSpace(errOut), 300))
		}
		run.End(StepUpload, StepDone, "已上传并校验")
		return nil
	}
	run.Begin(StepUpload, "中转机正在下载 sing-box")
	_, errOut, code, err := runRoot(ctx, ex, remoteDownloadScript(pin, SingBoxVersion, arch),
		strings.NewReader(DownloadURL(req.Mirror, arch)+"\n"), uploadTimeout)
	if err != nil {
		return err
	}
	switch code {
	case 0:
	case 3:
		return newErr(CodeChecksumMismatch, "sing-box 安装包校验失败（文件被篡改或下载不完整）")
	case 4:
		return &Error{Code: CodeDownloadFailed, Msg: "下载 sing-box 失败：中转机无法下载（" + truncate(strings.TrimSpace(errOut), 200) + "）",
			Hint: "可以在「设置」里填写 GitHub 加速前缀后重试"}
	case 5:
		return newErr(CodeDownloadFailed, "下载 sing-box 失败：中转机缺少 curl/wget")
	default:
		return newErr(CodeInternal, "安装 sing-box 失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	run.End(StepUpload, StepDone, "中转机已下载并校验")
	return nil
}

// ---------------------------------------------------------------------------
// Uninstall
// ---------------------------------------------------------------------------

// UninstallRequest describes an uninstall.
type UninstallRequest struct {
	Relay       model.Relay
	Credentials Credentials
	Dialer      Dialer
	// Owner is "<instanceId>:<relayId>" of this record. When the server's
	// owner marker names someone else (the host was deployed later by
	// another record or Switchyard), nothing is removed: that install is
	// not ours to wipe. "" skips the check.
	Owner string
}

// ownerScript prints the server's owner marker (owner=... or nothing).
const ownerScript = `[ -f /etc/switchyard-relay/owner ] && echo "owner=$(head -c 128 /etc/switchyard-relay/owner)"; true`

// Uninstall stops and removes the relay service and files (idempotent).
func Uninstall(ctx context.Context, run *Run, req UninstallRequest) error {
	run.AddSecrets(append(req.Credentials.Secrets(), req.Relay.Key)...)
	ex, err := connect(ctx, run, req.Dialer, req.Relay, req.Credentials)
	if err != nil {
		return err
	}
	defer ex.Close()
	resumed, err := settleTakeover(ctx, ex)
	if err != nil {
		return err
	}

	if req.Owner != "" {
		out, _, code, err := runRoot(ctx, ex, ownerScript, nil, stepTimeout)
		if err != nil {
			return err
		}
		if o := parseKV(out)["owner"]; code == 0 && o != "" && o != req.Owner {
			msg := "已跳过：这台服务器上的服务已被另一条记录或另一个 Switchyard 重新部署，为避免影响它，没有卸载"
			if resumed {
				msg = "上次接管没有完成，已恢复接管前的旧安装，它没有被卸载"
			}
			for _, st := range []string{StepStop, StepFirewall, StepCleanup} {
				run.Begin(st, "")
				run.End(st, StepSkipped, msg)
			}
			return nil
		}
	}

	run.Begin(StepStop, "正在停止服务")
	if _, errOut, code, err := runRoot(ctx, ex, stopScript, nil, stepTimeout); err != nil {
		return err
	} else if code != 0 {
		return newErr(CodeInternal, "停止服务失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	run.End(StepStop, StepDone, "已停止并移除 switchyard-relay 服务")

	run.Begin(StepFirewall, "")
	{
		out, errOut, code, err := runRoot(ctx, ex, uninstallFirewallScript, nil, stepTimeout)
		if err != nil {
			return err
		}
		fw := parseKV(out)["fw"]
		switch {
		case code != 0:
			run.Log(StepFirewall, errOut)
			run.End(StepFirewall, StepWarn, "移除防火墙规则失败，请手动删除 Switchyard 添加的中转端口规则")
		case fw == "":
			run.End(StepFirewall, StepSkipped, "没有由 Switchyard 添加的防火墙规则")
		default:
			run.End(StepFirewall, StepDone, fmt.Sprintf("已移除 Switchyard 在 %s 中添加的规则", fw))
		}
	}

	run.Begin(StepCleanup, "正在删除文件")
	if _, errOut, code, err := runRoot(ctx, ex, cleanupScript, nil, stepTimeout); err != nil {
		return err
	} else if code != 0 {
		return newErr(CodeInternal, "删除文件失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	run.End(StepCleanup, StepDone, "已删除 /opt/switchyard-relay、/etc/switchyard-relay、/var/lib/switchyard-relay 和 sy-relay 用户")
	return nil
}

// ProbeTarget connects and probes (POST /api/relays/probe). The executor is
// closed before returning. fingerprint is reported even on most failures.
func ProbeTarget(ctx context.Context, d Dialer, t Target, c Credentials, wantFP string, port int, owner string, now time.Time) (ProbeResult, string, error) {
	ex, fp, err := d.Dial(ctx, t, c, wantFP)
	if err != nil {
		return ProbeResult{}, fp, err
	}
	defer ex.Close()
	pr, err := Probe(ctx, ex, port, owner, now)
	pr.Fingerprint = fp
	pr.Trusted = wantFP != "" && fp == wantFP
	return pr, fp, err
}
