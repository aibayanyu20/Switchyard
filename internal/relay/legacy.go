package relay

// Adoption of old Trojan-script installs (plan §4.2 / §5.4). The same
// detect_legacy.sh ships with the standalone script (Trojan repo).

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

//go:embed assets/detect_legacy.sh
var detectLegacyScript string

// StepLegacy is the deploy step that finds and backs up the old install
// (adoption). The old service keeps running until ours starts.
const StepLegacy = "legacy"

// CodeACMEFailed: the adopted inbound got no valid certificate.
const CodeACMEFailed = "acme_failed"

// AdoptCertWait is how long a takeover waits for the certificate of the
// adopted inbound (a var for tests).
var AdoptCertWait = 90 * time.Second

// adoptCertMin is the remaining validity an old certificate needs to be
// reused: sing-box renews it while it still works.
const adoptCertMin = 72 * time.Hour

// LegacyInfo asks a deploy to take over an old install: it is stopped right
// before our service starts, restored on failure and retired on success.
type LegacyInfo struct{}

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
	// DownloadDir is the public directory of the old script with the client
	// packages (their config holds the password), "" = none.
	DownloadDir string `json:"downloadDir"`

	certPath, keyPath string
}

// Adoptable reports whether a deploy can take this install over.
func (l Legacy) Adoptable() bool {
	switch l.Kind {
	case "A1", "A2", "A3", "A4", "S":
		return true
	}
	return false
}

var (
	reSvcName  = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)
	reWebroot  = regexp.MustCompile(`^(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+$`)
	reDownload = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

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
	if l.Domain = strings.ToLower(l.Domain); !ValidSiteHost(l.Domain) {
		l.Domain = ""
	}
	if r, d := kv["webroot"], kv["download_dir"]; reWebroot.MatchString(r) && reDownload.MatchString(d) {
		l.DownloadDir = r + "/" + d
	}
	if c, k := kv["cert_path"], kv["key_path"]; strings.HasPrefix(c, "/") && strings.HasPrefix(k, "/") {
		l.certPath, l.keyPath = c, k
	}
	return l
}

// RemoveLegacyDownload moves the public download directory of the old script
// to /var/backups, where only root can read it.
func RemoveLegacyDownload(ctx context.Context, d Dialer, r model.Relay, c Credentials, l Legacy) error {
	if l.DownloadDir == "" {
		return nil
	}
	ex, _, err := d.Dial(ctx, target(r), c, r.HostKeyFingerprint)
	if err != nil {
		return err
	}
	defer ex.Close()
	_, errOut, code, err := runRoot(ctx, ex, strings.ReplaceAll(`set -e
b=/var/backups/trojan-download-$(date +%Y%m%d%H%M%S)
mkdir -p /var/backups; mkdir -m 0700 "$b"
mv -- @DIR@ "$b/"
echo moved`, "@DIR@", l.DownloadDir), nil, time.Minute)
	if err == nil && code != 0 {
		err = newErr(CodeInternal, "移走旧的下载目录失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	return err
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

// adoptDir keeps what a takeover needs to go back: a copy of our own files
// when the server had some (kind S, or a managed server with an old service
// next to it) and restore.sh. "switched" exists from the moment the old
// service is stopped, "committed" once the new one is known to work.
const adoptDir = "/var/backups/switchyard-adopt"

// The restore script also runs on the server by itself when the panel is
// gone (adoptWatchdog after the switch or after a reboot, unless committed).
const (
	adoptTimer    = "switchyard-adopt-restore"
	adoptWatchdog = 180 // s; more than starting the service + AdoptCertWait

	// not the .service: restore.sh may be running in it
	adoptTimerOff = `systemctl disable --now ` + adoptTimer + `.timer >/dev/null 2>&1 || true
rm -f /etc/systemd/system/` + adoptTimer + `.timer /etc/systemd/system/` + adoptTimer + `.service
`
	// adoptRestoreWait lets a restore the timer has started come to its end.
	adoptRestoreWait = `i=0
while [ $i -lt 30 ] && systemctl is-active ` + adoptTimer + `.service 2>/dev/null | grep -qE '^(active|activating)$'; do i=$((i+1)); sleep 1; done
`
)

// legacyResumeScript ends a takeover that was cut off after the backup: our
// files from before come back and, after the switch, the old service runs
// again (resumed=1). A directory left by a restore that failed is kept.
const legacyResumeScript = `b=` + adoptDir + `
if [ ! -d "$b" ]; then exit 0; fi
` + adoptTimerOff + adoptRestoreWait + `if { [ -f "$b/open" ] || [ -f "$b/switched" ]; } && [ ! -f "$b/committed" ]; then
  r=0; if [ -f "$b/switched" ]; then r=1; fi
  sh "$b/restore.sh"
  echo resumed=$r
fi
true`

// settleTakeover is the first thing every job does: left alone, the timer of
// a takeover that was cut off would undo the job later. resumed = the old
// service was brought back just now.
func settleTakeover(ctx context.Context, ex Executor) (resumed bool, err error) {
	out, _, _, err := runRoot(ctx, ex, legacyResumeScript, nil, 2*time.Minute)
	return parseKV(out)["resumed"] == "1", err
}

// settleForDeploy is settleTakeover for a deploy that is no takeover.
func settleForDeploy(ctx context.Context, ex Executor) error {
	resumed, err := settleTakeover(ctx, ex)
	if err == nil && resumed {
		err = &Error{Code: CodeInternal, Msg: "上次接管没有完成，旧服务已恢复运行", Hint: "请重新点「接管旧安装」，这次没有部署"}
	}
	return err
}

// legacyHolds443 replaces the hint of a deploy that found TCP 443 taken, when
// an old install that can be taken over has it.
func legacyHolds443(ctx context.Context, ex Executor, spec model.Relay, err error) error {
	var re *Error
	if _, ok := adoptedInbound(spec); !ok || !errors.As(err, &re) || re.Code != CodePortBusy {
		return err
	}
	if l, derr := detectOn(ctx, ex); derr != nil || !l.Adoptable() || l.Port != 443 {
		return err
	}
	return &Error{Code: CodePortBusy, Msg: "443 端口还由旧的 Trojan 服务使用，请先完成「接管旧安装」",
		Hint: "请点「接管旧安装」。不想接管的话，到「出口协议」里把「Trojan · 自己的域名」换成别的协议（不要用 443 端口）再部署。不要自己停掉旧服务，旧客户端还在用它"}
}

// legacyBackupScript backs up the old install and our own files; stdin is
// the restore script. Nothing is stopped. @SVC@ ("" = none) is validated.
// Prints held=1 when the old service is what listens on TCP 443. Exit 5 = no
// tool to check the certificate with later.
const legacyBackupScript = `set -e
command -v openssl >/dev/null 2>&1 || command -v curl >/dev/null 2>&1 || exit 5
b=` + adoptDir + `; svc='@SVC@'
ts=$(date +%Y%m%d%H%M%S)
mkdir -p /var/backups
rm -rf "$b"
mkdir -m 0700 "$b"
cat > "$b/restore.sh"
if [ -f /etc/switchyard-relay/owner ]; then
  cp -a /etc/switchyard-relay "$b/etc"
  if [ -f /etc/systemd/system/switchyard-relay.service ]; then cp -p /etc/systemd/system/switchyard-relay.service "$b/unit"; fi
  readlink /opt/switchyard-relay/current > "$b/current" 2>/dev/null || true
  if systemctl is-enabled --quiet switchyard-relay 2>/dev/null; then touch "$b/enabled"; fi
  if systemctl is-active --quiet switchyard-relay 2>/dev/null; then touch "$b/active"; fi
  if [ -f /etc/systemd/system/switchyard-agent.service ]; then
    touch "$b/agent"; cp -p /etc/systemd/system/switchyard-agent.service "$b/agent-unit"
  fi
fi
if [ -f /etc/nginx/conf.d/switchyard-camouflage.conf ] || [ -f /etc/nginx/http.d/switchyard-camouflage.conf ]; then touch "$b/camouflage"; fi
paths="$b"
if [ -n "$svc" ]; then
  if systemctl is-enabled --quiet "$svc" 2>/dev/null; then touch "$b/svc-enabled"; fi
  for p in /usr/src/trojan /usr/src/trojan-cert /usr/local/etc/trojan /usr/local/etc/xray /etc/nginx /root/.acme.sh \
    "/etc/systemd/system/$svc.service" "/usr/lib/systemd/system/$svc.service" "/lib/systemd/system/$svc.service" \
    /etc/trojan-cert-renew.conf; do
    if [ -e "$p" ]; then paths="$paths $p"; fi
  done
  crontab -l > /var/backups/trojan-adopt-$ts.crontab 2>/dev/null || true
  for p in $(ss -ltnp "sport = :443" 2>/dev/null | grep -o 'pid=[0-9]*' | cut -d= -f2); do
    if grep -qF "/$svc.service" "/proc/$p/cgroup" 2>/dev/null; then echo held=1; fi
  done
fi
# shellcheck disable=SC2086
(umask 077; tar -czf /var/backups/trojan-adopt-$ts.tgz $paths 2>/dev/null) || true
echo "backup=/var/backups/trojan-adopt-$ts.tgz"
touch "$b/open"
echo saved`

// legacySwitchScript (see serverServiceScript) stops the old service right
// before ours starts. From here on restore.sh runs by itself unless the
// takeover is committed in time.
const legacySwitchScript = `b=` + adoptDir + `; svc='@SVC@'
date '+%Y-%m-%d %H:%M:%S' > "$b/switched"
systemctl reset-failed ` + adoptTimer + `.service >/dev/null 2>&1 || true
printf '[Unit]\nDescription=Switchyard: undo an unfinished takeover\n[Service]\nType=oneshot\nExecStart=/bin/sh %s/restore.sh\n' "$b" > /etc/systemd/system/` + adoptTimer + `.service
printf '[Unit]\nDescription=Switchyard: undo an unfinished takeover\n[Timer]\nOnActiveSec=@WAIT@\nAccuracySec=1s\n[Install]\nWantedBy=timers.target\n' > /etc/systemd/system/` + adoptTimer + `.timer
systemctl daemon-reload >/dev/null 2>&1 || true
systemctl enable --now ` + adoptTimer + `.timer >/dev/null 2>&1 || true
if [ -n "$svc" ]; then
  systemctl stop "$svc" >/dev/null 2>&1 || true
  i=0
  while [ $i -lt 50 ] && ss -ltn "sport = :443" 2>/dev/null | tail -n +2 | grep -q .; do i=$((i+1)); sleep 0.2; done
fi
[ -f "$b/switched" ] || exit 7
`

// legacyCommitScript: the adopted inbound works, so ours is the service that
// starts after a reboot. The old one can still be restored.
const legacyCommitScript = `set -e
b=` + adoptDir + `; svc='@SVC@'
` + adoptTimerOff + adoptRestoreWait + `[ -f "$b/switched" ]
touch "$b/committed"
systemctl enable switchyard-relay >/dev/null 2>&1
if [ -n "$svc" ]; then systemctl disable "$svc" >/dev/null 2>&1 || true; fi
echo committed`

// legacyRestoreScript undoes a failed takeover: our files from before come
// back (or, when there were none, our service and owner marker go, so the
// install is detected as adoptable again), then the old service starts.
// Before the switch nothing is restarted.
const legacyRestoreScript = `b=` + adoptDir + `; svc='@SVC@'
` + adoptTimerOff + `if [ ! -d "$b" ]; then
  # restored by the timer already (that removes the directory)?
  u="$svc"; if [ -z "$u" ]; then u=switchyard-relay; fi
  if systemctl is-active --quiet "$u" 2>/dev/null; then echo restored; else echo notrestored; fi
  exit 0
fi
sw=0; if [ -f "$b/switched" ]; then sw=1; systemctl stop switchyard-relay >/dev/null 2>&1 || true; fi
rm -f "$b/open" "$b/switched" "$b/committed"
if [ ! -f "$b/agent" ]; then
  systemctl disable --now switchyard-agent >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/switchyard-agent.service
elif [ -f "$b/agent-unit" ]; then
  # the unit from before (the new one may name a report.json the restored
  # /etc/switchyard-relay does not have); restarted below
  cp -p "$b/agent-unit" /etc/systemd/system/switchyard-agent.service
fi
if [ -d "$b/etc" ]; then
  rm -rf /etc/switchyard-relay.adopt-new
  if cp -a "$b/etc" /etc/switchyard-relay.adopt-new; then
    rm -rf /etc/switchyard-relay && mv /etc/switchyard-relay.adopt-new /etc/switchyard-relay
  fi
  if [ -f "$b/unit" ]; then cp -p "$b/unit" /etc/systemd/system/switchyard-relay.service; else rm -f /etc/systemd/system/switchyard-relay.service; fi
  c=$(head -1 "$b/current" 2>/dev/null || true)
  case "$c" in /opt/switchyard-relay/sing-box-*) if [ -x "$c/sing-box" ]; then ln -sfn "$c" /opt/switchyard-relay/current; fi ;; esac
  systemctl daemon-reload >/dev/null 2>&1 || true
  if [ $sw = 1 ]; then
    if [ -f "$b/enabled" ]; then systemctl enable switchyard-relay >/dev/null 2>&1 || true; else systemctl disable switchyard-relay >/dev/null 2>&1 || true; fi
    if [ -f "$b/active" ]; then systemctl reset-failed switchyard-relay >/dev/null 2>&1 || true; systemctl restart switchyard-relay >/dev/null 2>&1 || true; fi
  fi
else
  systemctl disable --now switchyard-relay >/dev/null 2>&1 || true
  rm -f /etc/switchyard-relay/owner /etc/systemd/system/switchyard-relay.service
  systemctl daemon-reload >/dev/null 2>&1 || true
fi
if [ -f "$b/agent-unit" ]; then
  systemctl daemon-reload >/dev/null 2>&1 || true
  systemctl try-restart switchyard-agent >/dev/null 2>&1 || true
fi
if [ ! -f "$b/camouflage" ]; then
` + camouflageRemove + `fi
ok=1
if [ -n "$svc" ]; then
  if [ -f "$b/svc-enabled" ]; then systemctl enable "$svc" >/dev/null 2>&1 || true; fi
  systemctl start "$svc" >/dev/null 2>&1 || true
  sleep 2 # a service that cannot read its certificate dies right after the start
  systemctl is-active --quiet "$svc" || ok=0
fi
if [ -f "$b/active" ]; then systemctl is-active --quiet switchyard-relay || ok=0; fi
# the copy of our files is not needed any more (it holds secrets)
if [ $ok = 1 ]; then rm -rf "$b"; echo restored; else echo notrestored; fi`

// readCertScript prints the certificate and key named on stdin (two lines).
const readCertScript = `IFS= read -r c; IFS= read -r k
cat -- "$c" && echo && cat -- "$k"`

// seedCertScript puts the old certificate where sing-box keeps the ones it
// got from Let's Encrypt, unless a newer one is there. stdin: domain,
// certificate, key (one per line).
const seedCertScript = `set -e; umask 077
IFS= read -r h; IFS= read -r c; IFS= read -r k
a=` + stateDir + `/acme
d="$a/certificates/acme-v02.api.letsencrypt.org-directory/$h"
mkdir -p "$d"
if [ "$c" != "$d/$h.crt" ] && ! { [ -s "$d/$h.crt" ] && [ "$d/$h.crt" -nt "$c" ]; }; then
  cp -- "$c" "$d/$h.crt"; cp -- "$k" "$d/$h.key"
  printf '{"sans":["%s"],"issuer_data":{}}\n' "$h" > "$d/$h.json"
fi
chown -R sy-relay:sy-relay "$a"
echo ok`

// checkCertScript prints the certificate our service presents for the domain
// on stdin, or verified=1 (curl checks it itself).
const checkCertScript = `IFS= read -r h
if command -v openssl >/dev/null 2>&1; then
  timeout 10 openssl s_client -connect 127.0.0.1:443 -servername "$h" </dev/null 2>/dev/null | sed -n '/-----BEGIN CERTIFICATE-----/,/-----END CERTIFICATE-----/p'
else
  curl -s -o /dev/null --max-time 10 --resolve "$h:443:127.0.0.1" "https://$h/"
  case $? in 0|52|56) echo verified=1;; esac
fi
true`

// reachACMEScript: can the server connect to Let's Encrypt at all? (curl 6, 7,
// 28 = no name, refused, timeout; everything else is left to sing-box)
const reachACMEScript = `command -v curl >/dev/null 2>&1 || exit 0
rc=0; curl -sS -o /dev/null --max-time 15 https://acme-v02.api.letsencrypt.org/directory 2>/dev/null || rc=$?
case $rc in 6|7|28) echo unreachable ;; esac`

// certWhyScript gathers why no certificate came. stdin: domain, the host
// names or IPs the panel and the clients use.
const certWhyScript = `IFS= read -r h; IFS= read -r me; IFS= read -r pub
ips() { getent ahosts "$1" 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' '; }
echo "dom=$(ips "$h")"
echo "me=$(ips "$me")$(ips "$pub")$(hostname -I 2>/dev/null)"
echo "log=$(journalctl -u switchyard-relay --since "$(cat ` + adoptDir + `/switched 2>/dev/null || echo -10min)" --no-pager -o cat 2>/dev/null | grep -iE 'acme|certificate|obtain' | grep -vE 'TLS handshake|context canceled' | tail -n 6 | cut -c1-600 | tr '\n' ' ')"`

// legacyRetireScript disables the old service and its renewal jobs after a
// successful takeover (programs and certificates stay for a manual rollback).
// acme.sh renewal is handled by legacyAcmeRetire (only the adopted domain).
const legacyRetireScript = `systemctl disable @SVC@ >/dev/null 2>&1 || true
if [ -x /usr/local/bin/trojan-cert-renew ]; then /usr/local/bin/trojan-cert-renew uninstall >/dev/null 2>&1 || true; fi
systemctl disable --now trojan-cert-renew.timer >/dev/null 2>&1 || true
@ACME@echo retired`

// legacyAcmeRetire stops acme.sh renewing the adopted domain (sing-box
// renews it now; the files stay). Its cron job stays: it may renew other
// domains, and without any it does nothing. --home: acme.sh goes by $HOME,
// which sudo may leave at the login user's. @DOM@ is validated.
const legacyAcmeRetire = `if [ -x /root/.acme.sh/acme.sh ]; then
  /root/.acme.sh/acme.sh --home /root/.acme.sh --remove -d @DOM@ >/dev/null 2>&1 || true
  /root/.acme.sh/acme.sh --home /root/.acme.sh --remove -d @DOM@ --ecc >/dev/null 2>&1 || true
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

func legacyScript(tpl, svc string) string {
	if svc != "" && !reSvcName.MatchString(svc) {
		panic("relay: invalid service name")
	}
	return strings.NewReplacer("@SVC@", svc, "@WAIT@", fmt.Sprint(adoptWatchdog)).Replace(tpl)
}

// takeover is a running adoption.
type takeover struct {
	run    *Run
	ex     Executor
	l      Legacy
	svc    string // old service to replace, "" = none (kind S)
	domain string // of the adopted inbound
	held   bool   // the old service is what listens on TCP 443
	reuse  bool   // its certificate is good for our service
	backup string
	// switching: the script that stops the old service was sent
	switching bool
	// committing: the commit was sent; without an answer it may have worked
	committing bool
}

// adoptedInbound is the inbound that replaces the old service (see
// POST /api/servers/{id}/adopt).
func adoptedInbound(r model.Relay) (model.InboundSpec, bool) {
	for _, sp := range r.Inbounds {
		if sp.Protocol == "trojan" && sp.TLSMode == "acme" && sp.Port == 443 {
			return sp, true
		}
	}
	return model.InboundSpec{}, false
}

// legacyTakeover runs the legacy step: detect and back up. The old service
// keeps running.
func legacyTakeover(ctx context.Context, run *Run, ex Executor, spec model.Relay, now time.Time) (*takeover, error) {
	run.Begin(StepLegacy, "正在识别并备份旧版安装")
	sp, ok := adoptedInbound(spec)
	if !ok {
		return nil, &Error{Code: CodeInternal, Msg: "还没有准备接管：缺少「Trojan · 自己的域名」", Hint: "请先点「接管旧安装」→「准备接管」"}
	}
	if _, err := settleTakeover(ctx, ex); err != nil {
		return nil, err
	}
	l, err := detectOn(ctx, ex)
	if err != nil {
		return nil, err
	}
	if !l.Adoptable() {
		return nil, &Error{Code: CodeInternal, Msg: "没有识别到可以接管的旧版安装（" + l.Kind + "）", Hint: l.Details}
	}
	t := &takeover{run: run, ex: ex, l: l, svc: l.Service, domain: sp.Domain}
	if t.svc == "switchyard-relay" {
		t.svc = ""
	}
	why := "没有找到旧证书"
	if l.certPath != "" {
		out, _, code, err := runRoot(ctx, ex, readCertScript, strings.NewReader(l.certPath+"\n"+l.keyPath+"\n"), time.Minute)
		if err != nil {
			return nil, err
		}
		if code == 0 {
			var end time.Time
			if end, why = reusableCert([]byte(out), t.domain, now); why == "" {
				t.reuse = true
				why = fmt.Sprintf("旧证书到 %s 才过期，直接沿用", end.Format("2006-01-02"))
			}
		}
	}
	if !t.reuse {
		// known to fail: do not even stop the old service
		out, _, _, err := runRoot(ctx, ex, reachACMEScript, nil, time.Minute)
		if err != nil {
			return nil, err
		}
		if strings.Contains(out, "unreachable") {
			msg, hint := certReason(t.domain, nil, nil, "dial tcp")
			return nil, &Error{Code: CodeACMEFailed, Msg: why + "，要重新申请，但" + msg, Hint: hint + "。旧服务没有动过"}
		}
		why += "，切换时会重新申请"
	}
	out, errOut, code, err := runRoot(ctx, ex, legacyScript(legacyBackupScript, t.svc), strings.NewReader(legacyScript(legacyRestoreScript, t.svc)), 3*time.Minute)
	if err != nil {
		return nil, err
	}
	if code == 5 {
		return nil, &Error{Code: CodeMissingTools, Msg: "服务器上没有 openssl 和 curl，没法确认证书是否正常", Hint: "请先在服务器上安装 openssl，旧服务没有受影响"}
	}
	if code != 0 || !strings.Contains(out, "saved") {
		return nil, newErr(CodeInternal, "备份旧安装失败，已取消接管：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	kv := parseKV(out)
	t.backup, t.held = kv["backup"], kv["held"] == "1"

	what := "旧服务 " + t.svc
	if t.svc == "" {
		what = "独立脚本的安装"
	}
	run.End(StepLegacy, StepDone, fmt.Sprintf("已找到%s（%s）并备份到 %s，切换前它会一直运行；%s", what, l.Kind, t.backup, why))
	return t, nil
}

// reusableCert checks a certificate (chain) plus key in PEM: why is empty
// when sing-box can go on with it for domain.
func reusableCert(b []byte, domain string, now time.Time) (end time.Time, why string) {
	pair, err := tls.X509KeyPair(b, b)
	if err != nil {
		return end, "旧证书和私钥不匹配或读不出来"
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return end, "旧证书读不出来"
	}
	named := false
	for _, n := range leaf.DNSNames {
		named = named || strings.EqualFold(n, domain)
	}
	switch {
	case !named:
		return end, "旧证书不是 " + domain + " 的"
	case bytes.Equal(leaf.RawIssuer, leaf.RawSubject):
		return end, "旧证书是自签名的"
	case now.Before(leaf.NotBefore) || now.After(leaf.NotAfter):
		return end, "旧证书已经过期"
	case leaf.NotAfter.Sub(now) < adoptCertMin:
		return end, "旧证书快过期了"
	}
	return leaf.NotAfter, ""
}

// acceptPort lets the probe count TCP 443 as ours when the old service holds
// it: it is stopped right before our service starts.
func (t *takeover) acceptPort(pr *ProbeResult) {
	for i := range pr.Ports {
		if p := &pr.Ports[i]; t.held && p.Port == 443 {
			p.Ours, p.OursTCP = true, true
		}
	}
}

// seed puts the old certificate into sing-box's storage (after the config
// step created the service user).
func (t *takeover) seed(ctx context.Context) error {
	if !t.reuse {
		return nil
	}
	_, errOut, code, err := runRoot(ctx, t.ex, seedCertScript, strings.NewReader(t.domain+"\n"+t.l.certPath+"\n"+t.l.keyPath+"\n"), time.Minute)
	if err == nil && code != 0 {
		err = newErr(CodeInternal, "沿用旧证书失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	return err
}

// confirm waits until our service presents a valid certificate for the
// domain (checked on the server itself, so closed ports on the way from the
// panel do not matter), then makes the switch permanent.
func (t *takeover) confirm(ctx context.Context, spec model.Relay, now func() time.Time) error {
	start := time.Now()
	for {
		out, _, _, err := runRoot(ctx, t.ex, checkCertScript, strings.NewReader(t.domain+"\n"), time.Minute)
		if err != nil {
			return err
		}
		if parseKV(out)["verified"] == "1" || presentsCert([]byte(out), t.domain, now()) {
			break
		}
		if time.Since(start) >= AdoptCertWait {
			return t.certErr(ctx, spec)
		}
		t.run.Message(StepService, fmt.Sprintf("服务已启动，正在等 %s 的证书（%d 秒）", t.domain, int(time.Since(start).Seconds())))
		select {
		case <-ctx.Done():
			return checkCtx(ctx)
		case <-time.After(min(2*time.Second, AdoptCertWait)):
		}
	}
	t.committing = true
	out, errOut, code, err := runRoot(ctx, t.ex, legacyScript(legacyCommitScript, t.svc), nil, time.Minute)
	if err != nil {
		return err
	}
	if code != 0 || !strings.Contains(out, "committed") {
		return newErr(CodeInternal, "切换到新服务失败：%s", truncate(strings.TrimSpace(errOut), 300))
	}
	return nil
}

// presentsCert: b (PEM) starts with a currently valid certificate for domain.
func presentsCert(b []byte, domain string, now time.Time) bool {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return false
	}
	leaf, err := x509.ParseCertificate(blk.Bytes)
	return err == nil && leaf.VerifyHostname(domain) == nil && !now.Before(leaf.NotBefore) && now.Before(leaf.NotAfter)
}

// certErr explains why no certificate came.
func (t *takeover) certErr(ctx context.Context, spec model.Relay) error {
	out, _, _, err := runRoot(ctx, t.ex, certWhyScript, strings.NewReader(t.domain+"\n"+spec.Host+"\n"+spec.DialAddress()+"\n"), time.Minute)
	if err != nil {
		return err
	}
	kv := parseKV(out)
	msg, hint := certReason(t.domain, strings.Fields(kv["dom"]), strings.Fields(kv["me"]), kv["log"])
	return &Error{Code: CodeACMEFailed, Msg: "没有申请到 " + t.domain + " 的证书：" + msg, Hint: hint, Log: kv["log"]}
}

// certReason turns the addresses of the domain and of the server plus the
// last ACME messages of sing-box into a cause and what to do.
func certReason(domain string, dom, me []string, log string) (msg, hint string) {
	const again = "，然后重新点「接管旧安装」"
	low := strings.ToLower(log)
	has := func(xs ...string) bool {
		for _, x := range xs {
			if strings.Contains(low, x) {
				return true
			}
		}
		return false
	}
	var pub []string // loopback: the server's own hosts file
	for _, a := range dom {
		if ip := net.ParseIP(a); ip != nil && !ip.IsLoopback() {
			pub = append(pub, a)
		}
	}
	// behind the provider's NAT the server does not know its public address
	here := len(pub) == 0 || !slices.ContainsFunc(me, isPublicIP)
	for _, a := range pub {
		for _, b := range me {
			here = here || a == b
		}
	}
	switch {
	case has("invalidcontact", "invalid contact"):
		return "Let's Encrypt 不接受这个邮箱", "请换一个真实的邮箱" + again
	case has("ratelimited", "too many"):
		return "Let's Encrypt 说这个域名最近申请得太多", "请过几个小时再试。旧证书过期前不用着急"
	case !here:
		return fmt.Sprintf("域名解析到 %s，不是这台服务器", strings.Join(pub, "、")), "请到域名服务商那里把 " + domain + " 的解析改成这台服务器的 IP（用了 CDN 的话先关掉）" + again
	case has("nxdomain", "dns problem", "no valid ip", "no valid a records"):
		return "域名没有解析", "请到域名服务商那里给 " + domain + " 添加一条指向这台服务器的解析" + again
	case has("lookup acme-", "letsencrypt.org/directory", "dial tcp"):
		return "这台服务器连不上 Let's Encrypt", "请检查服务器能不能访问外网（DNS、防火墙出站）" + again
	case has("error:connection", "timeout during connect", "firewall", "connection refused"):
		return "Let's Encrypt 连不上这台服务器的 443 端口", "请在云服务商的「安全组/防火墙」放行 TCP 443" + again
	}
	return "原因看日志", "请确认域名指向这台服务器、TCP 443 已放行" + again
}

func isPublicIP(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	v4 := ip.To4()
	return v4 == nil || v4[0] != 100 || v4[1]&0xc0 != 64 // 100.64.0.0/10
}

// finish ends the takeover: with ok the old service and its renewal jobs are
// retired, else everything goes back to how it was.
func (t *takeover) finish(ctx context.Context, ok bool) {
	ctx = context.WithoutCancel(ctx)
	if ok {
		script := "rm -rf " + adoptDir + "\n"
		if t.svc != "" {
			script = legacyRetire(t.svc, t.l.Domain) + "\n" + script
		}
		_, _, _, _ = runRoot(ctx, t.ex, script, nil, time.Minute)
		return
	}
	what := "旧服务 " + t.svc
	if t.svc == "" {
		what = "独立脚本安装的配置和服务"
	}
	out, _, _, err := runRoot(ctx, t.ex, adoptRestoreWait+legacyScript(legacyRestoreScript, t.svc), nil, 2*time.Minute)
	msg := "接管没有成功，" + what
	switch {
	case err != nil && t.committing:
		msg = "连接在切换的最后一步断了，新服务可能已经在运行。请过 3 分钟点「部署」；如果提示旧服务还在，再重新点「接管旧安装」"
	case err != nil && !t.switching:
		msg = "和服务器的连接断了，旧服务一直在运行，没有停过。连上后重新点「接管旧安装」即可（改过的文件会先自动还原）"
	case err != nil:
		msg += fmt.Sprintf("会在 %d 分钟内自动恢复（和服务器的连接断了）", adoptWatchdog/60)
	case strings.Contains(out, "restored") && !strings.Contains(out, "notrestored") && !t.switching && t.svc != "":
		msg += "一直在运行，没有停过，改过的文件已还原"
	case strings.Contains(out, "restored") && !strings.Contains(out, "notrestored"):
		msg += "已恢复运行"
	default:
		msg += "未能自动恢复，备份在 " + t.backup
	}
	t.run.Message(StepLegacy, msg)
	t.run.Log(StepLegacy, msg)
}
