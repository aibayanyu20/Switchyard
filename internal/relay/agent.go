package relay

// Camouflage site (trojan fallback) and the usage agent (sy-agent) of
// self-hosted servers, plus the SSH pull of its hourly usage.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
func DeployStepsFor(r model.Relay, agent, legacy bool) []Step {
	base := DeploySteps()
	var out []Step
	for _, s := range base {
		if s.ID == StepSystem && legacy {
			out = append(out, Step{ID: StepLegacy, Title: "接管旧安装"})
		}
		if s.ID == StepConfig && HasFallback(r) {
			out = append(out, Step{ID: StepCamouflage, Title: "伪装站"})
		}
		out = append(out, s)
		if s.ID == StepFirewall && agent && r.IsExit() {
			out = append(out, Step{ID: StepAgent, Title: "用量采集"})
		}
	}
	return out
}

//go:embed agentbin
var agentFS embed.FS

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

// camouflageScript installs nginx when missing and serves the page from
// stdin on 127.0.0.1:CamouflagePort. Exit 8 = no package manager / nginx
// could not be installed, 9 = nginx failed.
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
mkdir -p /usr/share/switchyard-relay/www
cat > /usr/share/switchyard-relay/www/index.html.new
mv -f /usr/share/switchyard-relay/www/index.html.new /usr/share/switchyard-relay/www/index.html
chmod 0755 /usr/share/switchyard-relay /usr/share/switchyard-relay/www; chmod 0644 /usr/share/switchyard-relay/www/index.html
cd=/etc/nginx/conf.d; [ -d /etc/nginx/http.d ] && cd=/etc/nginx/http.d
mkdir -p "$cd"
cat > "$cd/switchyard-camouflage.conf" <<'EOF'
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
if ! nginx -t >/dev/null 2>&1; then nginx -t >&2 || true; exit 9; fi
systemctl enable nginx >/dev/null 2>&1 || true
if ! systemctl reload-or-restart nginx >/dev/null 2>&1; then
  # a fresh install may fail on :80 held by another program: drop the distro default site
  if [ $fresh = 1 ] && [ -e /etc/nginx/sites-enabled/default ]; then rm -f /etc/nginx/sites-enabled/default; fi
  systemctl restart nginx >/dev/null 2>&1 || { journalctl -u nginx -n 10 --no-pager >&2 2>&1 || true; exit 9; }
fi
i=0; ok=0
while [ $i -lt 10 ]; do
  if command -v curl >/dev/null 2>&1; then curl -fsS -o /dev/null --max-time 2 http://127.0.0.1:@PORT@/ && { ok=1; break; }
  elif command -v wget >/dev/null 2>&1; then wget -q -O /dev/null -T 2 http://127.0.0.1:@PORT@/ && { ok=1; break; }
  else ok=1; break; fi
  i=$((i+1)); sleep 1
done
[ $ok = 1 ] || { echo "camouflage site not answering" >&2; exit 9; }
echo ok`, "@PORT@", strconv.Itoa(CamouflagePort))

// agentUnit is the systemd unit of sy-agent.
const agentUnit = `[Unit]
Description=Switchyard usage agent
After=network.target switchyard-relay.service

[Service]
Type=simple
User=sy-relay
Group=sy-relay
ExecStart=/opt/switchyard-relay/agent/sy-agent run -api ` + StatsAPIAddr + ` -secret-file /etc/switchyard-relay/agent.secret -dir /var/lib/switchyard-relay/usage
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
ReadWritePaths=/var/lib/switchyard-relay/usage
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
CapabilityBoundingSet=
AmbientCapabilities=
LockPersonality=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`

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

// agentInstallScript installs the binary from stdin (sha256 checked) unless
// the installed one already matches, then writes and (re)starts the unit.
func agentInstallScript(sha string) string {
	if len(sha) != 64 || strings.Trim(sha, "0123456789abcdef") != "" {
		panic("relay: invalid sha")
	}
	return strings.ReplaceAll(`set -e; umask 022
mkdir -p /opt/switchyard-relay/agent
cur=$(sha256sum /opt/switchyard-relay/agent/sy-agent 2>/dev/null | cut -d' ' -f1 || true)
if [ "$cur" = "@SHA@" ]; then cat >/dev/null; else
  cat > /opt/switchyard-relay/agent/sy-agent.new
  got=$(sha256sum /opt/switchyard-relay/agent/sy-agent.new | cut -d' ' -f1)
  [ "$got" = "@SHA@" ] || { rm -f /opt/switchyard-relay/agent/sy-agent.new; echo "sha256 mismatch" >&2; exit 3; }
  chmod 0755 /opt/switchyard-relay/agent/sy-agent.new
  mv -f /opt/switchyard-relay/agent/sy-agent.new /opt/switchyard-relay/agent/sy-agent
fi
cat > /etc/systemd/system/switchyard-agent.service <<'EOF'
`+agentUnit+`EOF
systemctl daemon-reload
systemctl enable switchyard-agent >/dev/null 2>&1 || true
systemctl restart switchyard-agent
sleep 1
systemctl is-active --quiet switchyard-agent || { journalctl -u switchyard-agent -n 10 --no-pager 2>&1 || true; exit 7; }
echo ok`, "@SHA@", sha)
}

// agentRemoveScript stops and removes the agent (statistics turned off).
const agentRemoveScript = `systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
rm -f /etc/systemd/system/switchyard-agent.service /etc/switchyard-relay/agent.secret
rm -rf /opt/switchyard-relay/agent
systemctl daemon-reload >/dev/null 2>&1 || true
echo ok`

// extraCleanup is prepended to the uninstall cleanup: agent and camouflage.
const extraCleanup = `systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
rm -f /etc/systemd/system/switchyard-agent.service
for f in /etc/nginx/conf.d/switchyard-camouflage.conf /etc/nginx/http.d/switchyard-camouflage.conf; do
  if [ -f "$f" ]; then rm -f "$f"; nginx -t >/dev/null 2>&1 && systemctl reload nginx >/dev/null 2>&1 || true; fi
done
rm -rf /usr/share/switchyard-relay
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
		e := &Error{Code: CodeInternal, Msg: "伪装站启动失败", Hint: "查看日志；也可以关闭这个入站的「伪装站」后重新部署"}
		e.Log = strings.TrimSpace(errOut)
		return e
	}
}

// deployAgent runs the agent step (never fatal: usage is a convenience).
func deployAgent(ctx context.Context, run *Run, ex Executor, arch, secret string) {
	run.Begin(StepAgent, "正在部署用量采集程序")
	bin, sha, ok := AgentBinary(arch)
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
