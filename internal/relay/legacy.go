package relay

// Adoption of old Trojan-script installs (plan §4.2 / §5.4). The same
// detect_legacy.sh ships with the standalone script (Trojan repo).

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

//go:embed assets/detect_legacy.sh
var detectLegacyScript string

// StepLegacy is the deploy step that stops the old install (adoption).
const StepLegacy = "legacy"

// LegacyInfo asks a deploy to take over an old install (stop it first,
// restore it on failure, retire it on success).
type LegacyInfo struct {
	service string // set by the deploy from detection
}

// Legacy is the parsed detect_legacy.sh output.
type Legacy struct {
	Kind         string   `json:"kind"` // A1 A2 A3 A4 S M none unknown
	Domain       string   `json:"domain"`
	Port         int      `json:"port"`
	Passwords    []string `json:"-"`
	PasswordN    int      `json:"passwordCount"`
	CertNotAfter int64    `json:"certNotAfter"`
	Service      string   `json:"service"`
	Owner        string   `json:"owner"`
	Details      string   `json:"details"`
}

// Adoptable reports whether a deploy can take this install over.
func (l Legacy) Adoptable() bool {
	switch l.Kind {
	case "A1", "A2", "A3", "A4", "S":
		return true
	}
	return false
}

var reSvcName = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

// ParseLegacy parses detect_legacy.sh output.
func ParseLegacy(out string) Legacy {
	kv := parseKV(out)
	l := Legacy{Kind: kv["legacy"], Domain: kv["domain"], Service: kv["service"], Owner: kv["owner"], Details: kv["details"]}
	l.Port, _ = strconv.Atoi(kv["port"])
	l.CertNotAfter, _ = strconv.ParseInt(kv["cert_not_after"], 10, 64)
	if b, err := base64.StdEncoding.DecodeString(kv["passwords_b64"]); err == nil {
		for _, p := range strings.Split(string(b), "\n") {
			if p != "" {
				l.Passwords = append(l.Passwords, p)
			}
		}
	}
	l.PasswordN = len(l.Passwords)
	if !reSvcName.MatchString(l.Service) {
		l.Service = ""
	}
	if !ValidSiteHost(l.Domain) {
		l.Domain = ""
	}
	return l
}

// DetectLegacy connects and runs detect_legacy.sh.
func DetectLegacy(ctx context.Context, d Dialer, r model.Relay, c Credentials) (Legacy, error) {
	ex, _, err := d.Dial(ctx, target(r), c, r.HostKeyFingerprint)
	if err != nil {
		return Legacy{}, err
	}
	defer ex.Close()
	return detectOn(ctx, ex)
}

func detectOn(ctx context.Context, ex Executor) (Legacy, error) {
	out, errOut, code, err := runRoot(ctx, ex, "bash -s", strings.NewReader(detectLegacyScript), time.Minute)
	if err != nil {
		return Legacy{}, err
	}
	if code != 0 {
		return Legacy{}, newErr(CodeInternal, "识别旧安装失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	return ParseLegacy(out), nil
}

// legacyStopScript backs up the old install and stops its service (the
// unit stays enabled until the takeover succeeded). @SVC@ is validated.
const legacyStopScript = `set -e
ts=$(date +%Y%m%d%H%M%S)
mkdir -p /var/backups
paths=""
for p in /usr/src/trojan /usr/src/trojan-cert /usr/local/etc/trojan /usr/local/etc/xray /etc/nginx /root/.acme.sh \
  /etc/systemd/system/@SVC@.service /usr/lib/systemd/system/@SVC@.service /lib/systemd/system/@SVC@.service \
  /etc/trojan-cert-renew.conf /etc/switchyard-relay; do
  [ -e "$p" ] && paths="$paths $p"
done
crontab -l > /var/backups/trojan-adopt-$ts.crontab 2>/dev/null || true
# shellcheck disable=SC2086
[ -n "$paths" ] && tar -czf /var/backups/trojan-adopt-$ts.tgz $paths 2>/dev/null || true
echo "backup=/var/backups/trojan-adopt-$ts.tgz"
systemctl stop @SVC@ 2>/dev/null || true
i=0
while [ $i -lt 10 ]; do
  if command -v ss >/dev/null 2>&1 && ss -Hltn "sport = :443" | grep -q .; then i=$((i+1)); sleep 1; else break; fi
done
echo stopped`

// legacyRestoreScript restarts the old service after a failed takeover. It
// first undoes what the takeover installed (enabled unit, owner marker), so
// the old service keeps 443 after a reboot and the install is detected as
// adoptable again. Only used for A1-A4, where detection proved there was no
// owner marker before this deploy.
const legacyRestoreScript = `systemctl disable --now switchyard-relay >/dev/null 2>&1 || true
rm -f /etc/switchyard-relay/owner
systemctl start @SVC@ >/dev/null 2>&1 || true
systemctl is-active --quiet @SVC@ && echo restored || echo notrestored`

// legacyRetireScript disables the old service and its renewal jobs after a
// successful takeover (programs and certificates stay for a manual rollback).
// acme.sh renewal is handled by legacyAcmeRetire (only the adopted domain).
const legacyRetireScript = `systemctl disable @SVC@ >/dev/null 2>&1 || true
if [ -x /usr/local/bin/trojan-cert-renew ]; then /usr/local/bin/trojan-cert-renew uninstall >/dev/null 2>&1 || true; fi
systemctl disable --now trojan-cert-renew.timer >/dev/null 2>&1 || true
@ACME@echo retired`

// legacyAcmeRetire stops acme.sh renewing the adopted domain (sing-box
// renews it now; the files stay) and removes acme.sh's host-wide cron job
// only when acme.sh manages no other domain. @DOM@ is validated.
const legacyAcmeRetire = `if [ -x /root/.acme.sh/acme.sh ]; then
  /root/.acme.sh/acme.sh --remove -d @DOM@ >/dev/null 2>&1 || true
  /root/.acme.sh/acme.sh --remove -d @DOM@ --ecc >/dev/null 2>&1 || true
  if lst=$(/root/.acme.sh/acme.sh --list --listraw 2>/dev/null) && printf '%s\n' "$lst" | head -1 | grep -q Main_Domain; then
    if [ -z "$(printf '%s\n' "$lst" | tail -n +2 | grep .)" ]; then /root/.acme.sh/acme.sh --uninstall-cronjob >/dev/null 2>&1 || true; fi
  fi
fi
`

// legacyRetire builds the retire script; the acme.sh step is skipped when
// the domain is unknown (the cron job is left alone).
func legacyRetire(svc, domain string) string {
	acme := ""
	if domain != "" && ValidSiteHost(domain) {
		acme = strings.ReplaceAll(legacyAcmeRetire, "@DOM@", domain)
	}
	return strings.ReplaceAll(legacyScript(legacyRetireScript, svc), "@ACME@", acme)
}

// Standalone (kind S) installs already use switchyard-relay, which the
// deploy overwrites in place: back up its config dir, unit and binary link
// first so a failed takeover can put them back. Fixed paths only.
const standaloneBackupScript = `set -e
b=/var/backups/switchyard-adopt-standalone
ts=$(date +%Y%m%d%H%M%S)
mkdir -p /var/backups
rm -rf "$b"
mkdir -m 0700 "$b"
cp -a /etc/switchyard-relay "$b/etc"
if [ -f /etc/systemd/system/switchyard-relay.service ]; then cp -p /etc/systemd/system/switchyard-relay.service "$b/unit"; fi
readlink /opt/switchyard-relay/current > "$b/current" 2>/dev/null || true
if [ -f /etc/systemd/system/switchyard-agent.service ]; then touch "$b/agent"; fi
tar -czf /var/backups/trojan-adopt-$ts.tgz -C "$b" . 2>/dev/null || true
echo "backup=/var/backups/trojan-adopt-$ts.tgz"
echo saved`

const standaloneRestoreScript = `b=/var/backups/switchyard-adopt-standalone
if [ ! -d "$b/etc" ]; then echo notrestored; exit 0; fi
systemctl stop switchyard-relay >/dev/null 2>&1 || true
if [ ! -f "$b/agent" ]; then
  systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/switchyard-agent.service
fi
rm -rf /etc/switchyard-relay.adopt-new
if cp -a "$b/etc" /etc/switchyard-relay.adopt-new; then
  rm -rf /etc/switchyard-relay && mv /etc/switchyard-relay.adopt-new /etc/switchyard-relay
fi
if [ -f "$b/unit" ]; then cp -p "$b/unit" /etc/systemd/system/switchyard-relay.service; else rm -f /etc/systemd/system/switchyard-relay.service; fi
c=$(head -1 "$b/current" 2>/dev/null || true)
case "$c" in /opt/switchyard-relay/sing-box-*) if [ -x "$c/sing-box" ]; then ln -sfn "$c" /opt/switchyard-relay/current; fi ;; esac
systemctl daemon-reload >/dev/null 2>&1 || true
systemctl enable switchyard-relay >/dev/null 2>&1 || true
systemctl restart switchyard-relay >/dev/null 2>&1 || true
systemctl is-active --quiet switchyard-relay && echo restored || echo notrestored`

const standaloneRetireScript = `rm -rf /var/backups/switchyard-adopt-standalone
echo retired`

func legacyScript(tpl, svc string) string {
	if !reSvcName.MatchString(svc) {
		panic("relay: invalid service name")
	}
	return strings.ReplaceAll(tpl, "@SVC@", svc)
}

// legacyTakeover runs the legacy step: detect, back up, stop. It returns a
// restore func for failures and a retire func for success.
func legacyTakeover(ctx context.Context, run *Run, ex Executor, info *LegacyInfo) (restore, retire func(), err error) {
	run.Begin(StepLegacy, "正在识别并停止旧版安装")
	l, err := detectOn(ctx, ex)
	if err != nil {
		return nil, nil, err
	}
	if !l.Adoptable() {
		return nil, nil, &Error{Code: CodeInternal, Msg: "没有识别到可以接管的旧版安装（" + l.Kind + "）", Hint: l.Details}
	}
	bg := context.WithoutCancel(ctx)
	if l.Kind == "S" {
		return standaloneTakeover(ctx, bg, run, ex)
	}
	if l.Service == "" || l.Service == "switchyard-relay" {
		noop := func() {}
		run.End(StepLegacy, StepDone, "没有找到旧服务，直接改为由 Switchyard 管理")
		return noop, noop, nil
	}
	info.service = l.Service
	out, errOut, code, err := runRoot(ctx, ex, legacyScript(legacyStopScript, l.Service), nil, 3*time.Minute)
	if err != nil {
		return nil, nil, err
	}
	if code != 0 {
		return nil, nil, newErr(CodeInternal, "停止旧服务失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	backup := parseKV(out)["backup"]
	run.End(StepLegacy, StepDone, fmt.Sprintf("已备份到 %s 并停止旧服务 %s（%s）", backup, l.Service, l.Kind))
	restore = func() {
		out, _, _, _ := runRoot(bg, ex, legacyScript(legacyRestoreScript, l.Service), nil, time.Minute)
		if strings.Contains(out, "restored") && !strings.Contains(out, "notrestored") {
			run.Log(StepLegacy, "接管失败，已恢复旧服务 "+l.Service)
		} else {
			run.Log(StepLegacy, "接管失败，旧服务 "+l.Service+" 未能自动恢复，备份在 "+backup)
		}
	}
	retire = func() {
		_, _, _, _ = runRoot(bg, ex, legacyRetire(l.Service, l.Domain), nil, time.Minute)
	}
	return restore, retire, nil
}

// standaloneTakeover backs up a kind S install (refusing the takeover when
// the backup fails) and returns its restore / retire funcs.
func standaloneTakeover(ctx, bg context.Context, run *Run, ex Executor) (restore, retire func(), err error) {
	out, errOut, code, err := runRoot(ctx, ex, standaloneBackupScript, nil, 3*time.Minute)
	if err != nil {
		return nil, nil, err
	}
	if code != 0 || !strings.Contains(out, "saved") {
		return nil, nil, newErr(CodeInternal, "备份独立脚本安装失败，已取消接管：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	backup := parseKV(out)["backup"]
	run.End(StepLegacy, StepDone, "独立脚本安装的新结构，已备份到 "+backup+"，改为由 Switchyard 管理")
	restore = func() {
		out, _, _, _ := runRoot(bg, ex, standaloneRestoreScript, nil, time.Minute)
		if strings.Contains(out, "restored") && !strings.Contains(out, "notrestored") {
			run.Log(StepLegacy, "接管失败，已恢复独立脚本安装的配置和服务")
		} else {
			run.Log(StepLegacy, "接管失败，独立脚本安装未能自动恢复，备份在 "+backup)
		}
	}
	retire = func() {
		_, _, _, _ = runRoot(bg, ex, standaloneRetireScript, nil, time.Minute)
	}
	return restore, retire, nil
}
