package relay

// Camouflage site (trojan fallback) and the usage agent (sy-agent) of
// self-hosted servers, plus the SSH pull of its hourly usage.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

// Extra deploy steps.
const (
	StepCamouflage = "camouflage"
	StepAgent      = "agent"
)

// DeployStepsFor lists the deploy steps of r: DeploySteps plus the
// camouflage step (trojan fallback) and the agent step (usage statistics).
// It is the pre-v0.33 list (no 状态上报 step on relay-only servers); deploys
// with ServerOptions.Report use DeployStepsOpts.
func DeployStepsFor(r model.Relay, agent, legacy bool) []Step {
	title := ""
	if agent && r.IsExit() {
		title = AgentStepTitle(false, true)
	}
	return deploySteps(r, title, legacy)
}

// DeployStepsOpts lists the deploy steps of r for opts: with opts.Report
// the agent step (状态上报, plus 和用量采集 when statistics are on) is on
// every server, relay-only ones too.
func DeployStepsOpts(r model.Relay, opts ServerOptions, legacy bool) []Step {
	stats := opts.StatsSecret != "" && r.IsExit()
	if !opts.Report {
		return DeployStepsFor(r, stats, legacy)
	}
	return deploySteps(r, AgentStepTitle(true, stats), legacy)
}

// AgentStepTitle is the title of the agent step.
func AgentStepTitle(report, stats bool) string {
	switch {
	case report && stats:
		return "状态上报和用量采集"
	case report:
		return "状态上报"
	}
	return "用量采集"
}

// deploySteps is DeploySteps plus the optional steps; agentTitle "" = no
// agent step.
func deploySteps(r model.Relay, agentTitle string, legacy bool) []Step {
	var out []Step
	for _, s := range DeploySteps() {
		if s.ID == StepSystem && legacy {
			out = append(out, Step{ID: StepLegacy, Title: "接管旧安装"})
		}
		if s.ID == StepConfig && HasFallback(r) {
			out = append(out, Step{ID: StepCamouflage, Title: "伪装站"})
		}
		out = append(out, s)
		if s.ID == StepFirewall && agentTitle != "" {
			out = append(out, Step{ID: StepAgent, Title: agentTitle})
		}
	}
	return out
}

//go:embed agentbin
var agentFS embed.FS

// agentBinary is AgentBinary (tests replace it).
var agentBinary = AgentBinary

// AgentBinary returns the sy-agent binary for arch and its sha256 (hex);
// ok=false when this build has none ("make agent" was not run).
func AgentBinary(arch string) ([]byte, string, bool) {
	gz, err := agentFS.ReadFile("agentbin/sy-agent-linux-" + arch + ".gz")
	if err != nil {
		return nil, "", false
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, "", false
	}
	b, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return nil, "", false
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:]), true
}

// camouflageHTML is the default camouflage page.
const camouflageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Welcome</title>
<style>body{font-family:system-ui,-apple-system,Segoe UI,sans-serif;max-width:42rem;margin:12vh auto;padding:0 1.25rem;color:#222;line-height:1.6}
h1{font-weight:600;font-size:1.6rem}p{color:#555}footer{margin-top:4rem;font-size:.85rem;color:#999}</style></head>
<body><h1>Hello there.</h1>
<p>This is a small personal server. There is nothing much to see here yet — notes and projects will show up once they are ready.</p>
<footer>&copy; personal homepage</footer></body></html>
`

// nginxMain sets m to the main nginx configuration file.
const nginxMain = `m=$(nginx -t 2>&1 | sed -n 's/.*configuration file \([^ ]*\) .*/\1/p' | head -1); [ -f "$m" ] || m=/etc/nginx/nginx.conf
`

// camouflageInclude marks the line added to a main nginx configuration that
// does not read conf.d (the old Trojan scripts write such a file).
const camouflageInclude = "# added by Switchyard"

// camouflageScript installs nginx when missing and serves the page from
// stdin on 127.0.0.1:CamouflagePort. Existing sites are only reloaded, and
// every change is taken back when nginx does not accept it. Exit 8 = no
// package manager / nginx could not be installed, 9 = nginx failed.
var camouflageScript = strings.ReplaceAll(`set -e; umask 022
fresh=0
if ! command -v nginx >/dev/null 2>&1; then
  fresh=1
  if command -v apt-get >/dev/null 2>&1; then
    DEBIAN_FRONTEND=noninteractive apt-get update -qq >/dev/null 2>&1 || true
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nginx >/dev/null 2>&1 || { echo "apt-get install nginx failed" >&2; exit 8; }
  elif command -v dnf >/dev/null 2>&1; then dnf install -y -q nginx >/dev/null 2>&1 || { echo "dnf install nginx failed" >&2; exit 8; }
  elif command -v yum >/dev/null 2>&1; then yum install -y -q nginx >/dev/null 2>&1 || { echo "yum install nginx failed" >&2; exit 8; }
  elif command -v apk >/dev/null 2>&1; then apk add -q nginx >/dev/null 2>&1 || { echo "apk add nginx failed" >&2; exit 8; }
  else echo "no package manager" >&2; exit 8; fi
fi
w=/usr/share/switchyard-relay/www
mkdir -p $w
cat > $w/index.html.new
mv -f $w/index.html.new $w/index.html
chmod 0755 /usr/share/switchyard-relay $w; chmod 0644 $w/index.html
cd=/etc/nginx/conf.d; [ -d /etc/nginx/http.d ] && cd=/etc/nginx/http.d
mkdir -p "$cd"
f="$cd/switchyard-camouflage.conf"; had=0; [ -f "$f" ] && had=1
`+nginxMain+`added=0
fail() {
  echo "$1" >&2
  [ $had = 1 ] || rm -f "$f"
  if [ $added = 1 ]; then cat "$m.before-switchyard" > "$m"; rm -f "$m.before-switchyard"; fi
  if nginx -t >/dev/null 2>&1; then systemctl reload nginx >/dev/null 2>&1 || true; fi
  exit 9
}
cat > "$f" <<'EOF'
# managed by Switchyard: camouflage site for the trojan fallback
server {
    listen 127.0.0.1:@PORT@;
    server_name _;
    root /usr/share/switchyard-relay/www;
    index index.html;
    access_log off;
    server_tokens off;
    location / { try_files $uri $uri/ /index.html; }
}
EOF
err=$(nginx -t 2>&1) || fail "$err"
if ! nginx -T 2>/dev/null | grep -q 'listen 127\.0\.0\.1:@PORT@;'; then
  # the main file does not read conf.d: add one line at the start of http {}
  cp -p "$m" "$m.before-switchyard"; added=1
  awk -v inc="    include $cd/switchyard-camouflage*.conf; `+camouflageInclude+`" '
    !done && (h || /^[ \t]*http[ \t]*([{#]|$)/) {
      h = 1
      if (i = index($0, "{")) {
        print substr($0, 1, i); print inc
        r = substr($0, i + 1); if (r ~ /[^ \t\r]/) print r
        done = 1; next
      }
    }
    { print }' "$m.before-switchyard" > "$m.switchyard-new"
  cat "$m.switchyard-new" > "$m"; rm -f "$m.switchyard-new"
  err=$(nginx -t 2>&1) || fail "$err"
  nginx -T 2>/dev/null | grep -q 'listen 127\.0\.0\.1:@PORT@;' || fail "$m does not load $f"
fi
systemctl enable nginx >/dev/null 2>&1 || true
if ! systemctl reload-or-restart nginx >/dev/null 2>&1; then
  # a fresh install may fail on :80 held by another program: drop the distro default site
  if [ $fresh = 1 ] && [ -e /etc/nginx/sites-enabled/default ]; then rm -f /etc/nginx/sites-enabled/default; fi
  systemctl restart nginx >/dev/null 2>&1 || fail "$(journalctl -u nginx -n 10 --no-pager 2>&1 || true)"
fi
i=0; ok=0
while [ $i -lt 10 ]; do
  if command -v curl >/dev/null 2>&1; then curl -fsS --max-time 2 http://127.0.0.1:@PORT@/ 2>/dev/null | grep -q 'Hello there' && { ok=1; break; }
  elif command -v wget >/dev/null 2>&1; then wget -q -O - -T 2 http://127.0.0.1:@PORT@/ 2>/dev/null | grep -q 'Hello there' && { ok=1; break; }
  else ok=1; break; fi
  i=$((i+1)); sleep 1
done
[ $ok = 1 ] || fail "camouflage site not answering on 127.0.0.1:@PORT@"
echo ok`, "@PORT@", strconv.Itoa(CamouflagePort))

// camouflageRemove takes the camouflage site out of nginx again (the other
// sites stay as they are).
const camouflageRemove = `c=0
for f in /etc/nginx/conf.d/switchyard-camouflage.conf /etc/nginx/http.d/switchyard-camouflage.conf; do
  if [ -f "$f" ]; then rm -f "$f"; c=1; fi
done
if command -v nginx >/dev/null 2>&1; then
  ` + nginxMain + `  if grep -q '` + camouflageInclude + `$' "$m" 2>/dev/null; then
    sed '/switchyard-camouflage.*` + camouflageInclude + `$/d' "$m" > "$m.switchyard-new" && cat "$m.switchyard-new" > "$m"
    rm -f "$m.switchyard-new" "$m.before-switchyard"; c=1
  fi
  if [ $c = 1 ] && nginx -t >/dev/null 2>&1; then systemctl reload nginx >/dev/null 2>&1 || true; fi
fi
`

// Paths of the agent on a server.
const (
	agentBin        = "/opt/switchyard-relay/agent/sy-agent"
	agentReportFile = "/etc/switchyard-relay/report.json"
)

// agentUsageArgs are the usage-collection flags of "sy-agent run".
const agentUsageArgs = " -api " + StatsAPIAddr + " -secret-file /etc/switchyard-relay/agent.secret -dir /var/lib/switchyard-relay/usage"

// agentExecStart is the ExecStart of the agent unit: usage collection
// (stats) and/or the status report (report).
func agentExecStart(stats, report bool) string {
	cmd := agentBin + " run"
	if stats {
		cmd += agentUsageArgs
	}
	if report {
		cmd += " -report " + agentReportFile
	}
	return cmd
}

// agentUnitFor is the systemd unit of sy-agent. Only usage collection
// writes (its data directory); the report reads report.json (/etc is
// read-only to the unit) and makes outgoing TCP connections.
func agentUnitFor(stats, report bool) string {
	desc := "Switchyard usage agent"
	if report {
		desc = "Switchyard agent (status report"
		if stats {
			desc += ", usage"
		}
		desc += ")"
	}
	rw := ""
	if stats {
		rw = "ReadWritePaths=/var/lib/switchyard-relay/usage\n"
	}
	return `[Unit]
Description=` + desc + `
After=network.target switchyard-relay.service

[Service]
Type=simple
User=sy-relay
Group=sy-relay
ExecStart=` + agentExecStart(stats, report) + `
Restart=always
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
` + rw + `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
CapabilityBoundingSet=
AmbientCapabilities=
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`
}

// agentUnit is the pre-v0.33 unit (usage collection only).
var agentUnit = agentUnitFor(true, false)

// agentSecretScript writes the Clash API secret (stdin, one line).
const agentSecretScript = `set -e; umask 027
IFS= read -r s
case "$s" in ''|*[!0-9a-f]*) echo "bad secret" >&2; exit 2;; esac
mkdir -p /etc/switchyard-relay /var/lib/switchyard-relay/usage
printf '%s\n' "$s" > /etc/switchyard-relay/agent.secret.new
chown root:sy-relay /etc/switchyard-relay/agent.secret.new; chmod 0640 /etc/switchyard-relay/agent.secret.new
mv -f /etc/switchyard-relay/agent.secret.new /etc/switchyard-relay/agent.secret
chown sy-relay:sy-relay /var/lib/switchyard-relay/usage; chmod 0750 /var/lib/switchyard-relay/usage
echo ok`

// reportConfigScript writes report.json (url + token) from stdin: the
// token never appears on a command line. root:sy-relay 0640 (the agent
// runs as sy-relay).
const reportConfigScript = `set -e; umask 027
f=` + agentReportFile + `
mkdir -p /etc/switchyard-relay
head -c 4096 > "$f.new"
case "$(head -c 1 "$f.new")" in '{') ;; *) rm -f "$f.new"; echo "bad report config" >&2; exit 2;; esac
chown root:sy-relay "$f.new"; chmod 0640 "$f.new"
mv -f "$f.new" "$f"
echo ok`

// agentInstallScript installs the binary from stdin (sha256 checked) unless
// the installed one already matches, then writes and (re)starts the
// pre-v0.33 unit (usage collection only).
func agentInstallScript(sha string) string { return agentInstallScriptFor(sha, true, false) }

// agentInstallScriptFor is agentInstallScript with the unit for stats /
// report. Without report a report.json of an earlier deploy is removed,
// without stats the Clash API secret.
func agentInstallScriptFor(sha string, stats, report bool) string {
	if len(sha) != 64 || strings.Trim(sha, "0123456789abcdef") != "" {
		panic("relay: invalid sha")
	}
	drop := ""
	if !report {
		drop += "rm -f " + agentReportFile + "\n"
	}
	if !stats {
		drop += "rm -f /etc/switchyard-relay/agent.secret\n"
	}
	return strings.ReplaceAll(`set -e; umask 022
mkdir -p /opt/switchyard-relay/agent
cur=$(sha256sum `+agentBin+` 2>/dev/null | cut -d' ' -f1 || true)
if [ "$cur" = "@SHA@" ]; then cat >/dev/null; else
  cat > `+agentBin+`.new
  got=$(sha256sum `+agentBin+`.new | cut -d' ' -f1)
  [ "$got" = "@SHA@" ] || { rm -f `+agentBin+`.new; echo "sha256 mismatch" >&2; exit 3; }
  chmod 0755 `+agentBin+`.new
  mv -f `+agentBin+`.new `+agentBin+`
fi
`+drop+`cat > /etc/systemd/system/switchyard-agent.service <<'EOF'
`+agentUnitFor(stats, report)+`EOF
systemctl daemon-reload
systemctl enable switchyard-agent >/dev/null 2>&1 || true
systemctl restart switchyard-agent
sleep 1
systemctl is-active --quiet switchyard-agent || { journalctl -u switchyard-agent -n 10 --no-pager 2>&1 || true; exit 7; }
echo ok`, "@SHA@", sha)
}

// agentJournalScript prints the agent's last log lines (why no report
// arrived).
const agentJournalScript = `journalctl -u switchyard-agent -n 6 --no-pager -o cat 2>/dev/null | grep -v '^-- ' | tail -n 4; true`

// agentRemoveScript stops and removes the agent (no statistics and no
// status report).
const agentRemoveScript = `systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
rm -f /etc/systemd/system/switchyard-agent.service /etc/switchyard-relay/agent.secret ` + agentReportFile + `
rm -rf /opt/switchyard-relay/agent
systemctl daemon-reload >/dev/null 2>&1 || true
echo ok`

// extraCleanup is prepended to the uninstall cleanup: agent and camouflage.
const extraCleanup = `systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
rm -f /etc/systemd/system/switchyard-agent.service
` + camouflageRemove + `rm -rf /usr/share/switchyard-relay
systemctl daemon-reload >/dev/null 2>&1 || true
`

// deployCamouflage runs the camouflage step.
func deployCamouflage(ctx context.Context, run *Run, ex Executor) error {
	run.Begin(StepCamouflage, "正在部署伪装站（nginx）")
	_, errOut, code, err := runRoot(ctx, ex, camouflageScript, strings.NewReader(camouflageHTML), 5*time.Minute)
	if err != nil {
		return err
	}
	switch code {
	case 0:
		run.End(StepCamouflage, StepDone, fmt.Sprintf("nginx 伪装站运行中（127.0.0.1:%d），非 trojan 访问会看到一个普通网页", CamouflagePort))
		return nil
	case 8:
		return &Error{Code: CodeInternal, Msg: "安装 nginx 失败：" + truncate(strings.TrimSpace(errOut), 300),
			Hint: "请先在服务器上手动安装 nginx，或者关闭这个入站的「伪装站」后重新部署"}
	default:
		e := &Error{Code: CodeInternal, Msg: "伪装站启动失败，nginx 的改动已撤销", Hint: "查看日志；多半是服务器上现有的 nginx 配置有错误"}
		e.Log = strings.TrimSpace(errOut)
		return e
	}
}

// deployAgent runs the pre-v0.33 agent step: usage collection only (never
// fatal: usage is a convenience).
func deployAgent(ctx context.Context, run *Run, ex Executor, arch, secret string) {
	run.Begin(StepAgent, "正在部署用量采集程序")
	bin, sha, ok := agentBinary(arch)
	if !ok {
		run.End(StepAgent, StepWarn, "这个版本的 Switchyard 没有打包用量采集程序（构建时请运行 make agent），用量统计不可用")
		return
	}
	if _, errOut, code, err := runRoot(ctx, ex, agentSecretScript, strings.NewReader(secret+"\n"), stepTimeout); err != nil || code != 0 {
		run.Log(StepAgent, strings.TrimSpace(errOut))
		run.End(StepAgent, StepWarn, "写入采集程序配置失败，用量统计不可用")
		return
	}
	out, errOut, code, err := runRoot(ctx, ex, agentInstallScript(sha), bytes.NewReader(bin), uploadTimeout)
	if err != nil || code != 0 {
		run.Log(StepAgent, strings.TrimSpace(out+"\n"+errOut))
		run.End(StepAgent, StepWarn, "用量采集程序启动失败，用量统计不可用（不影响代理）")
		return
	}
	run.End(StepAgent, StepDone, "switchyard-agent 运行中，每 15 分钟同步一次用量")
}

// removeAgent removes the agent when statistics are off (best effort).
func removeAgent(ctx context.Context, ex Executor) {
	_, _, _, _ = runRoot(ctx, ex, agentRemoveScript, nil, stepTimeout)
}

// Outcomes of the 状态上报 step (DeployResult.ReportState).
const (
	// ReportStateOK: the agent runs and its first report reached the panel.
	ReportStateOK = "ok"
	// ReportStateWaiting: the agent runs with the new token but no report
	// arrived within ReportWait (it cannot reach the URL?).
	ReportStateWaiting = "waiting"
	// ReportStateOff: reporting is impossible (no usable URL); report.json
	// was removed from the server (ReportHooks.Removed ran).
	ReportStateOff = "off"
	// ReportStateFailed: the step failed; the stored hash is the old one.
	// report.json was written (and ReportHooks.Configured, then Failed,
	// ran) only when Configured was called.
	ReportStateFailed = "failed"
)

// ReportWait is how long the 状态上报 step waits for the first report.
var ReportWait = 15 * time.Second

// NoReportURLText is the 状态上报 warning when ServerOptions.ReportWhy is "".
const NoReportURLText = "先在设置里填订阅的公网地址（https）才能用状态上报，现在打开页面时用 SSH 获取"

// ReportHooks connect the 状态上报 step to the panel (v0.33). Each may be nil.
type ReportHooks struct {
	// Configured runs once report.json with ServerOptions.ReportToken is
	// on the server, right before the agent (re)starts: accept
	// ReportTokenHash(token) from now on, next to the stored hash (the
	// restarted agent's first report must not be refused), without
	// replacing the stored one yet. A step that fails before this leaves
	// the old hash. An error makes the step warn.
	Configured func(ctx context.Context) error
	// Started runs once the agent was (re)started with the new token:
	// make its hash the stored one. An error makes the step warn.
	Started func(ctx context.Context) error
	// Failed runs when the agent could not be (re)started after
	// Configured ran: stop accepting the new hash, keep the stored one (an
	// agent still running there has the old token).
	Failed func(ctx context.Context)
	// Removed runs when this deploy took the status report off the server
	// (no usable report URL): clear the hash.
	Removed func(ctx context.Context)
	// Arrived waits at most d for a report of this server received after
	// since; true once one came.
	Arrived func(ctx context.Context, since time.Time, d time.Duration) bool
}

// NewReportToken returns a fresh report token (32 random bytes, hex).
func NewReportToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ReportTokenHash is what the panel stores for token (sha256, hex).
func ReportTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// validReportToken: 64 lowercase hex.
func validReportToken(t string) bool {
	return len(t) == 64 && strings.Trim(t, "0123456789abcdef") == ""
}

// reportCGNAT is the shared address space (RFC 6598), private like LAN.
var reportCGNAT = netip.MustParsePrefix("100.64.0.0/10")

// ReportURLUsable reports whether u may carry a report token: https, or
// plain http only to a private / loopback / link-local / CGNAT IP (the token is
// never sent in clear over the internet). why is the reason when not.
func ReportURLUsable(u string) (ok bool, why string) {
	if u == "" {
		return false, NoReportURLText
	}
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || p.User != nil || len(u) > 512 || strings.ContainsAny(u, " \t\r\n\"\\") {
		return false, "订阅的公网地址格式不对，请在设置里检查（需要 https://…），现在打开页面时用 SSH 获取状态"
	}
	switch p.Scheme {
	case "https":
		return true, ""
	case "http":
		if ip, err := netip.ParseAddr(strings.Trim(p.Hostname(), "[]")); err == nil {
			// same set as the panel's agentReportURL: LAN, loopback,
			// link-local and CGNAT (Tailscale & co.)
			if ip = ip.Unmap(); ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || reportCGNAT.Contains(ip) {
				return true, ""
			}
		}
		return false, "订阅的公网地址是 http，上报凭据会明文经过公网：请在设置里改成 https，现在打开页面时用 SSH 获取状态"
	}
	return false, NoReportURLText
}

// deployAgentStep runs the agent step of a deploy: 状态上报 when
// opts.Report (every server), plus usage collection when statistics are
// on (exits). Without opts.Report it is the pre-v0.33 step. Never fatal.
func deployAgentStep(ctx context.Context, run *Run, ex Executor, arch string, spec model.Relay, opts ServerOptions, hooks ReportHooks, now func() time.Time) string {
	stats := opts.StatsSecret != "" && spec.IsExit()
	if !opts.Report {
		if stats {
			deployAgent(ctx, run, ex, arch, opts.StatsSecret)
		} else if spec.IsExit() {
			removeAgent(ctx, ex)
		}
		return ""
	}
	bg := context.WithoutCancel(ctx)
	report, why := ReportURLUsable(opts.ReportURL)
	if report && !validReportToken(opts.ReportToken) {
		report, why = false, "内部错误：上报凭据无效，现在打开页面时用 SSH 获取状态"
	}
	if !report && opts.ReportWhy != "" {
		why = opts.ReportWhy
	}
	usageOK := "；用量采集运行中，每 15 分钟同步一次用量"
	if !report && !stats {
		run.Begin(StepAgent, "")
		removeAgent(ctx, ex)
		if hooks.Removed != nil {
			hooks.Removed(bg)
		}
		run.End(StepAgent, StepWarn, why)
		return ReportStateOff
	}
	if stats {
		run.Begin(StepAgent, "正在部署状态上报和用量采集程序")
	} else {
		run.Begin(StepAgent, "正在部署状态上报程序")
	}
	run.AddSecrets(opts.ReportToken)
	fail := func(msg, log string) string {
		if log = strings.TrimSpace(log); log != "" {
			run.Log(StepAgent, log)
		}
		run.End(StepAgent, StepWarn, msg)
		return ReportStateFailed
	}
	bin, sha, ok := agentBinary(arch)
	if !ok {
		return fail("这个版本的 Switchyard 没有打包上报程序（构建时请运行 make agent），打开页面时用 SSH 获取状态", "")
	}
	if stats {
		if _, errOut, code, err := runRoot(ctx, ex, agentSecretScript, strings.NewReader(opts.StatsSecret+"\n"), stepTimeout); err != nil || code != 0 {
			return fail("写入采集程序配置失败，用量统计和状态上报不可用", errOut)
		}
	}
	configured := ""
	if report {
		cfg, _ := json.Marshal(map[string]string{"url": opts.ReportURL, "token": opts.ReportToken})
		if _, errOut, code, err := runRoot(ctx, ex, reportConfigScript, bytes.NewReader(cfg), stepTimeout); err != nil || code != 0 {
			return fail("写入上报配置失败，打开页面时用 SSH 获取状态", errOut)
		}
		if hooks.Configured != nil {
			if err := hooks.Configured(bg); err != nil {
				configured = "；面板保存上报凭据失败（" + truncate(err.Error(), 120) + "），请重新部署"
			}
		}
	} else if hooks.Removed != nil {
		hooks.Removed(bg)
	}
	since := now()
	out, errOut, code, err := runRoot(ctx, ex, agentInstallScriptFor(sha, stats, report), bytes.NewReader(bin), uploadTimeout)
	if err != nil || code != 0 {
		if report && hooks.Failed != nil {
			hooks.Failed(bg)
		}
		return fail("上报程序启动失败，打开页面时用 SSH 获取状态（不影响代理）", out+"\n"+errOut)
	}
	if report && configured == "" && hooks.Started != nil {
		if err := hooks.Started(bg); err != nil {
			configured = "；面板保存上报凭据失败（" + truncate(err.Error(), 120) + "），请重新部署"
		}
	}
	if !report {
		run.End(StepAgent, StepWarn, why+usageOK)
		return ReportStateOff
	}
	usage := ""
	if stats {
		usage = usageOK
	}
	if configured != "" {
		run.End(StepAgent, StepWarn, "上报程序已启动"+configured+usage)
		return ReportStateWaiting
	}
	if hooks.Arrived == nil {
		run.End(StepAgent, StepDone, "上报程序已启动"+usage)
		return ReportStateWaiting
	}
	run.Message(StepAgent, "上报程序已启动，正在等服务器发来第一份状态")
	if hooks.Arrived(ctx, since, ReportWait) {
		run.End(StepAgent, StepDone, "服务器会主动把状态发给面板，打开页面不用再等 SSH 登录"+usage)
		return ReportStateOK
	}
	if ctx.Err() != nil {
		run.End(StepAgent, StepWarn, "已取消等待第一份状态"+usage)
		return ReportStateWaiting
	}
	tail := ""
	if jo, _, _, err := runRoot(ctx, ex, agentJournalScript, nil, time.Minute); err == nil {
		var lines []string
		for _, l := range strings.Split(jo, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "-- ") {
				lines = append(lines, l)
			}
		}
		tail = truncate(strings.Join(lines, "；"), 300)
	}
	msg := "服务器上的上报程序连不上 " + opts.ReportURL
	if tail != "" {
		msg += "（" + tail + "）"
	}
	run.End(StepAgent, StepWarn, msg+"，打开页面时会改用 SSH 获取状态"+usage)
	return ReportStateWaiting
}

// UsageLine is one hour pulled from sy-agent.
type UsageLine struct {
	Hour  int64                `json:"hour"`
	Users map[string]UsageUser `json:"users"`
	RX    int64                `json:"rx"`
	TX    int64                `json:"tx"`
}

// UsageUser is one user's hour.
type UsageUser struct {
	Up    int64 `json:"up"`
	Down  int64 `json:"down"`
	Conns int64 `json:"conns"`
	IPs   int   `json:"ips"`
}

// ErrNoAgent is returned by PullUsage when the server has no agent.
var ErrNoAgent = &Error{Code: "no_agent", Msg: "服务器上没有用量采集程序", Hint: "重新部署这台服务器即可安装"}

// PullUsage connects and exports the hours >= since.
func PullUsage(ctx context.Context, d Dialer, r model.Relay, c Credentials, since int64) ([]UsageLine, error) {
	ex, _, err := d.Dial(ctx, target(r), c, r.HostKeyFingerprint)
	if err != nil {
		return nil, err
	}
	defer ex.Close()
	if since < 0 {
		since = 0
	}
	cmd := fmt.Sprintf(`[ -x /opt/switchyard-relay/agent/sy-agent ] || exit 44
/opt/switchyard-relay/agent/sy-agent export -dir /var/lib/switchyard-relay/usage -since %d`, since)
	out, errOut, code, err := runRoot(ctx, ex, cmd, nil, time.Minute)
	if err != nil {
		return nil, err
	}
	if code == 44 {
		return nil, ErrNoAgent
	}
	if code != 0 {
		return nil, newErr(CodeInternal, "读取用量失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	return ParseUsage(out)
}

// ParseUsage parses sy-agent export output.
func ParseUsage(out string) ([]UsageLine, error) {
	var lines []UsageLine
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		t := strings.TrimSpace(sc.Text())
		if t == "" {
			continue
		}
		var l UsageLine
		if err := json.Unmarshal([]byte(t), &l); err != nil {
			return nil, fmt.Errorf("用量数据格式错误：%w", err)
		}
		if l.Hour%3600 != 0 {
			continue
		}
		lines = append(lines, l)
	}
	return lines, sc.Err()
}
