package relay

// Remote shell scripts. ONLY validated values are interpolated: port ints,
// the pinned version / hex sha, arch from archMap, the hex instance id and
// relay id, and the constant paths below. User strings (mirror URL, config
// with the key) travel over stdin.

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	unitName   = "switchyard-relay"
	unitPath   = "/etc/systemd/system/switchyard-relay.service"
	installDir = "/opt/switchyard-relay"
	confDir    = "/etc/switchyard-relay"
	stateDir   = "/var/lib/switchyard-relay"
	configPath = confDir + "/config.json"
	svcUser    = "sy-relay"
)

var (
	reVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	reHex     = regexp.MustCompile(`^[0-9a-f]+$`)
)

var archMap = map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}

func checkPort(p int) {
	if p < 1 || p > 65535 {
		panic(fmt.Sprintf("relay: invalid port %d in script", p))
	}
}

func checkHex(s string) {
	if !reHex.MatchString(s) {
		panic("relay: non-hex value in script")
	}
}

// probeScript gathers facts in one round trip (run as root).
func probeScript(port int) string {
	checkPort(port)
	return probeHead + strings.ReplaceAll(probePortLines, "@PORT@", fmt.Sprint(port)) + probeTail
}

const probeHead = `echo kernel=$(uname -s)
echo arch=$(uname -m)
if [ -r /etc/os-release ]; then . /etc/os-release; echo "os_id=$ID"; echo "os_ver=$VERSION_ID"; echo "os_pretty=$PRETTY_NAME"; fi
if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then echo systemd=1; else echo systemd=0; fi
echo freekb=$( (df -Pk /opt 2>/dev/null || df -Pk / 2>/dev/null) | awk 'NR==2{print $4}')
for t in sha256sum tar gzip useradd ss curl wget systemctl; do command -v $t >/dev/null 2>&1 && echo "tool_$t=1"; done
`

const probePortLines = `ours=0
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet switchyard-relay 2>/dev/null && grep -Eq '"listen_port": *@PORT@([^0-9]|$)' /etc/switchyard-relay/config.json 2>/dev/null; then ours=1; fi
echo port_ours=$ours
if command -v ss >/dev/null 2>&1; then if ss -ltnu "sport = :@PORT@" 2>/dev/null | tail -n +2 | grep -q .; then echo port_busy=1; else echo port_busy=0; fi; fi
`

const probeTail = `if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q 'Status: active'; then echo fw=ufw
elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state 2>/dev/null | grep -q running; then echo fw=firewalld
elif command -v iptables >/dev/null 2>&1 && iptables -S INPUT 2>/dev/null | grep -q '^-P INPUT DROP'; then echo fw=iptables-drop; fi
[ -f /etc/switchyard-relay/installed.sha256 ] && echo "installed=$(head -c 128 /etc/switchyard-relay/installed.sha256)"
[ -f /etc/switchyard-relay/owner ] && echo "owner=$(head -c 128 /etc/switchyard-relay/owner)"
echo now=$(date +%s)
[ -f /proc/net/if_inet6 ] && echo ipv6=1
true`

// portBusyScript prints busy=1 when something other than our running unit
// listens on port.
func portBusyScript(port int) string {
	checkPort(port)
	return strings.ReplaceAll(`if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet switchyard-relay 2>/dev/null && grep -Eq '"listen_port": *@PORT@([^0-9]|$)' /etc/switchyard-relay/config.json 2>/dev/null; then echo busy=0; exit 0; fi
if command -v ss >/dev/null 2>&1 && ss -ltnu "sport = :@PORT@" 2>/dev/null | tail -n +2 | grep -q .; then echo busy=1; else echo busy=0; fi`, "@PORT@", fmt.Sprint(port))
}

// installTail verifies "$d/sb.tgz" against sha and installs the binary into
// the versioned dir, flips the current symlink, records installed.sha256 and
// prunes old versions (keeps current + previous). Exit 3 = checksum.
func installTail(sha, ver, arch string) string {
	checkHex(sha)
	if !reVersion.MatchString(ver) || (arch != "amd64" && arch != "arm64") {
		panic("relay: invalid version/arch in script")
	}
	r := strings.NewReplacer("@SHA@", sha, "@VER@", ver, "@ARCH@", arch)
	return r.Replace(`echo "@SHA@  $d/sb.tgz" | sha256sum -c --status || { echo "sha256 mismatch" >&2; exit 3; }
bindir=/opt/switchyard-relay/sing-box-@VER@
mkdir -p "$bindir" /etc/switchyard-relay
chmod 0755 /opt/switchyard-relay "$bindir"
tar -xzf "$d/sb.tgz" -C "$d"
install -m 0755 "$d/sing-box-@VER@-linux-@ARCH@/sing-box" "$bindir/sing-box.new"
mv -f "$bindir/sing-box.new" "$bindir/sing-box"
prev=$(readlink /opt/switchyard-relay/current 2>/dev/null || true)
ln -sfn "$bindir" /opt/switchyard-relay/current
for x in /opt/switchyard-relay/sing-box-*; do
  [ -d "$x" ] || continue
  [ "$x" = "$bindir" ] || [ "$x" = "$prev" ] || rm -rf "$x"
done
echo @SHA@ > /etc/switchyard-relay/installed.sha256
"$bindir/sing-box" version | head -1`)
}

const scriptHead = `set -e; umask 022
d=$(mktemp -d /tmp/sy-relay.XXXXXX); trap 'rm -rf "$d"' EXIT
`

// uploadScript reads the tarball from stdin.
func uploadScript(sha, ver, arch string) string {
	return scriptHead + `cat > "$d/sb.tgz"
` + installTail(sha, ver, arch)
}

// remoteDownloadScript reads the URL as the first stdin line and downloads
// with curl or wget. Exit 4 = download failed, 5 = no downloader.
func remoteDownloadScript(sha, ver, arch string) string {
	return scriptHead + `IFS= read -r url
if command -v curl >/dev/null 2>&1; then curl -fsSL --max-time 600 -o "$d/sb.tgz" "$url" || { echo "curl failed" >&2; exit 4; }
elif command -v wget >/dev/null 2>&1; then wget -q -T 600 -O "$d/sb.tgz" "$url" || { echo "wget failed" >&2; exit 4; }
else echo "no curl/wget" >&2; exit 5; fi
` + installTail(sha, ver, arch)
}

// configScript creates the service user, fixes the directories (every
// deploy: an earlier umask must never leave them unreadable), writes the
// config from stdin, checks it and moves it into place, then writes the
// owner marker. Exit 6 = sing-box check failed.
func configScript(owner string) string {
	if !regexp.MustCompile(`^[0-9a-f]+:[0-9]+$`).MatchString(owner) {
		panic("relay: invalid owner marker")
	}
	return strings.ReplaceAll(`set -e; umask 022
if ! id sy-relay >/dev/null 2>&1; then
  useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin sy-relay 2>/dev/null ||
  useradd --system --no-create-home --home-dir /nonexistent --shell /sbin/nologin sy-relay
fi
mkdir -p /opt/switchyard-relay /etc/switchyard-relay /var/lib/switchyard-relay
chown root:root /opt/switchyard-relay; chmod 0755 /opt/switchyard-relay
chown root:sy-relay /etc/switchyard-relay; chmod 0750 /etc/switchyard-relay
chown sy-relay:sy-relay /var/lib/switchyard-relay; chmod 0750 /var/lib/switchyard-relay
umask 027
cat > /etc/switchyard-relay/config.json.new
chown root:sy-relay /etc/switchyard-relay/config.json.new; chmod 0640 /etc/switchyard-relay/config.json.new
if ! /opt/switchyard-relay/current/sing-box check -c /etc/switchyard-relay/config.json.new >&2; then rm -f /etc/switchyard-relay/config.json.new; exit 6; fi
mv -f /etc/switchyard-relay/config.json.new /etc/switchyard-relay/config.json
umask 022
echo @OWNER@ > /etc/switchyard-relay/owner
chmod 0644 /etc/switchyard-relay/owner
echo ok`, "@OWNER@", owner)
}

// unitFile is the systemd unit (contract: verified hardening; ports < 1024
// are not allowed, so no capabilities).
const unitFile = `[Unit]
Description=Switchyard relay (sing-box)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=sy-relay
Group=sy-relay
ExecStart=/opt/switchyard-relay/current/sing-box run -c /etc/switchyard-relay/config.json -D /var/lib/switchyard-relay
Restart=always
RestartSec=3
LimitNOFILE=1048576
CapabilityBoundingSet=
AmbientCapabilities=
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
RestrictNamespaces=yes
LockPersonality=yes
ProtectKernelLogs=yes
ProtectClock=yes
ProtectHostname=yes
RestrictSUIDSGID=yes
RestrictRealtime=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
UMask=0077
ReadWritePaths=/var/lib/switchyard-relay

[Install]
WantedBy=multi-user.target
`

// unitFix drops what systemd before 239 does not know: there the group
// @system-service is ignored, and the empty allow-list that is left kills
// sing-box at its first system call.
const unitFix = `v=$(systemctl --version 2>/dev/null | awk 'NR==1{print $2}')
case "$v" in ''|*[!0-9]*) ;; *) if [ "$v" -lt 239 ]; then sed -i '/^SystemCallFilter=/d' /etc/systemd/system/switchyard-relay.service.new; fi;; esac
`

// serviceScript installs the unit from stdin, (re)starts it and waits ≤10s
// for active + listening. Exit 7 = unhealthy (journal on stdout).
func serviceScript(port int) string {
	checkPort(port)
	return strings.ReplaceAll(`set -e; umask 022
cat > /etc/systemd/system/switchyard-relay.service.new
`+unitFix+`mv -f /etc/systemd/system/switchyard-relay.service.new /etc/systemd/system/switchyard-relay.service
systemctl daemon-reload
systemctl enable switchyard-relay >/dev/null 2>&1 || true
systemctl restart switchyard-relay || true
i=0
while [ $i -lt 10 ]; do
  if systemctl is-active --quiet switchyard-relay; then
    if ! command -v ss >/dev/null 2>&1 || ss -ltn "sport = :@PORT@" | tail -n +2 | grep -q .; then echo ok; exit 0; fi
  fi
  i=$((i+1)); sleep 1
done
journalctl -u switchyard-relay -n 20 --no-pager 2>&1 || systemctl status switchyard-relay --no-pager 2>&1 || true
exit 7`, "@PORT@", fmt.Sprint(port))
}

// fwRecord lists the firewall rules Switchyard itself added, one
// "<ufw|firewalld> <port>/<tcp|udp>" per line. Rules that already existed
// before a deploy are never recorded, so uninstall / a port change only ever
// remove what we added.
const fwRecord = confDir + "/firewall"

// fwRecordLoop iterates the validated entries of the record as $k $spec,
// running body for each (other ports' entries only when skipPort > 0).
func fwRecordLoop(skipPort int, body string) string {
	skip := ""
	if skipPort > 0 {
		skip = fmt.Sprintf("  case \"$spec\" in %[1]d/tcp|%[1]d/udp) continue;; esac\n", skipPort)
	}
	return `while read -r k spec; do
  case "$k" in ufw|firewalld) ;; *) continue;; esac
  case "$spec" in *[!0-9a-z/]*|'') continue;; [0-9]*/tcp|[0-9]*/udp) ;; *) continue;; esac
` + skip + body + `
done < "$f"
`
}

// firewallScript opens port (tcp+udp) for the detected firewall. Rules that
// already exist are left alone and not recorded; rules it adds are recorded
// in fwRecord. Recorded rules for other ports (an earlier deploy's port) are
// removed.
func firewallScript(kind string, port int) string {
	checkPort(port)
	var add string
	switch kind {
	case "ufw":
		add = `for p in tcp udp; do
  if ufw show added 2>/dev/null | grep -Eq "^ufw allow @PORT@/$p( |\$)"; then continue; fi
  ufw allow @PORT@/$p comment switchyard-relay >/dev/null || exit 1
  grep -qxF "ufw @PORT@/$p" "$f" || echo "ufw @PORT@/$p" >> "$f"
done
echo ok`
	case "firewalld":
		add = `for p in tcp udp; do
  if firewall-cmd --permanent --query-port=@PORT@/$p >/dev/null 2>&1; then continue; fi
  firewall-cmd --permanent --add-port=@PORT@/$p >/dev/null || exit 1
  grep -qxF "firewalld @PORT@/$p" "$f" || echo "firewalld @PORT@/$p" >> "$f"
done
firewall-cmd --reload >/dev/null && echo ok`
	default:
		return "true"
	}
	return strings.ReplaceAll(`umask 022
f=`+fwRecord+`
[ -f "$f" ] || : > "$f"
`+fwRecordLoop(port, `  if [ "$k" = ufw ]; then ufw delete allow "$spec" >/dev/null 2>&1 || true
  else firewall-cmd --permanent --remove-port="$spec" >/dev/null 2>&1 || true; fi
  grep -vxF "$k $spec" "$f" > "$f.new" || true; mv -f "$f.new" "$f"`)+add, "@PORT@", fmt.Sprint(port))
}

const stopScript = `if command -v systemctl >/dev/null 2>&1; then
  systemctl disable --now switchyard-relay >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/switchyard-relay.service /etc/systemd/system/switchyard-relay.service.new
  systemctl daemon-reload >/dev/null 2>&1 || true
  systemctl reset-failed switchyard-relay >/dev/null 2>&1 || true
fi
pkill -u sy-relay >/dev/null 2>&1 || true
echo stopped`

// uninstallFirewallScript removes exactly the rules recorded in fwRecord
// (the ones a deploy added); idempotent. Prints fw=<firewall touched or "">.
const uninstallFirewallScript = `f=` + fwRecord + `
[ -f "$f" ] || { echo fw=; exit 0; }
fw=""; reload=0
` + `while read -r k spec; do
  case "$k" in ufw|firewalld) ;; *) continue;; esac
  case "$spec" in *[!0-9a-z/]*|'') continue;; [0-9]*/tcp|[0-9]*/udp) ;; *) continue;; esac
  if [ "$k" = ufw ] && command -v ufw >/dev/null 2>&1; then ufw delete allow "$spec" >/dev/null 2>&1 || true; fw=ufw; fi
  if [ "$k" = firewalld ] && command -v firewall-cmd >/dev/null 2>&1; then firewall-cmd --permanent --remove-port="$spec" >/dev/null 2>&1 || true; reload=1; fw=firewalld; fi
done < "$f"
if [ $reload = 1 ]; then firewall-cmd --reload >/dev/null 2>&1 || true; fi
rm -f "$f"
echo fw=$fw`

const cleanupScript = extraCleanup + `rm -rf /opt/switchyard-relay /etc/switchyard-relay /var/lib/switchyard-relay ` + adoptDir + `
if id sy-relay >/dev/null 2>&1; then pkill -9 -u sy-relay >/dev/null 2>&1 || true; userdel sy-relay >/dev/null 2>&1 || true; fi
if getent group sy-relay >/dev/null 2>&1; then groupdel sy-relay >/dev/null 2>&1 || true; fi
echo removed`
