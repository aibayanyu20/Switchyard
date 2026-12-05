package relay

// Remote scripts of self-hosted servers (v0.9). Same rule as scripts.go:
// only validated ints / enums / constant paths are interpolated; hostnames
// travel over stdin and are re-checked in sh.

import (
	"fmt"
	"sort"
	"strings"
)

// probeScriptPorts is probeScript plus per-port busy lines for extra
// (port_busy_tcp_<p>, port_busy_udp_<p>, port_ours_tcp_<p>,
// port_ours_udp_<p>). port 0 omits the relay-port lines. With no extra the
// output equals probeScript(port).
func probeScriptPorts(port int, extra []PortL4) string {
	if len(extra) == 0 && port > 0 {
		return probeScript(port)
	}
	var b strings.Builder
	b.WriteString(probeHead)
	if port > 0 {
		checkPort(port)
		b.WriteString(strings.ReplaceAll(probePortLines, "@PORT@", fmt.Sprint(port)))
	}
	b.WriteString(svcLines)
	for _, p := range extra {
		checkPort(p.Port)
		b.WriteString(oursLines(p.Port))
		fmt.Fprintf(&b, `echo port_ours_tcp_%[1]d=$ot; echo port_ours_udp_%[1]d=$ou
if command -v ss >/dev/null 2>&1; then
  if ss -ltn "sport = :%[1]d" 2>/dev/null | tail -n +2 | grep -q .; then echo port_busy_tcp_%[1]d=1; else echo port_busy_tcp_%[1]d=0; fi
  if ss -lun "sport = :%[1]d" 2>/dev/null | tail -n +2 | grep -q .; then echo port_busy_udp_%[1]d=1; else echo port_busy_udp_%[1]d=0; fi
fi
`, p.Port)
	}
	b.WriteString(probeTail)
	return b.String()
}

// svcLines sets svc=1 when our unit is active and mp to its main PID.
const svcLines = `svc=0; mp=
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet switchyard-relay 2>/dev/null; then
  svc=1; mp=$(systemctl show -p MainPID switchyard-relay 2>/dev/null | cut -d= -f2)
fi
`

// oursLines sets ot / ou (0|1): whether TCP / UDP port p is held by our
// running unit, judged per transport from the socket owner (ss -p, pid =
// the unit's MainPID). When ss shows no process info (or the PID is
// unknown) it falls back to "p is a listen_port of our config" for both.
func oursLines(p int) string {
	checkPort(p)
	return fmt.Sprintf(`ot=0; ou=0
if [ $svc = 1 ]; then
  lt=; lu=
  if command -v ss >/dev/null 2>&1; then lt=$(ss -ltnp "sport = :%[1]d" 2>/dev/null); lu=$(ss -lunp "sport = :%[1]d" 2>/dev/null); fi
  case "$mp:$lt$lu" in
  :*|0:*) of=1;;
  *users:*) of=0
    case "$lt" in *"pid=$mp,"*) ot=1;; esac
    case "$lu" in *"pid=$mp,"*) ou=1;; esac;;
  *) of=1;;
  esac
  if [ $of = 1 ] && grep -Eq '"listen_port": *%[1]d([^0-9]|$)' /etc/switchyard-relay/config.json 2>/dev/null; then ot=1; ou=1; fi
fi
`, p)
}

// portsBusyScript prints busy_tcp_<p>/busy_udp_<p> for each candidate port
// (transports held by our running unit count as free).
func portsBusyScript(ports []int) string {
	var b strings.Builder
	b.WriteString(svcLines)
	for _, p := range ports {
		checkPort(p)
		b.WriteString(oursLines(p))
		fmt.Fprintf(&b, `if command -v ss >/dev/null 2>&1; then
  if [ $ot = 0 ] && ss -ltn "sport = :%[1]d" 2>/dev/null | tail -n +2 | grep -q .; then echo busy_tcp_%[1]d=1; else echo busy_tcp_%[1]d=0; fi
  if [ $ou = 0 ] && ss -lun "sport = :%[1]d" 2>/dev/null | tail -n +2 | grep -q .; then echo busy_udp_%[1]d=1; else echo busy_udp_%[1]d=0; fi
fi
`, p)
	}
	b.WriteString("true")
	return b.String()
}

// realityProbeScript checks, for each hostname on stdin (one per line, at
// most 8), that the server reaches it over TLS 1.3 on port 443. Output:
// reality_<i>=ok|fail|notool and reality_ms_<i>=<n>.
const realityProbeScript = `i=0
while IFS= read -r h && [ $i -lt 8 ]; do
  case "$h" in ''|*[!a-z0-9.-]*|-*|.*) echo "reality_$i=fail"; i=$((i+1)); continue;; esac
  t0=$(date +%s%N 2>/dev/null || echo 0)
  r=notool
  if command -v openssl >/dev/null 2>&1; then
    if timeout 6 openssl s_client -connect "$h:443" -servername "$h" -tls1_3 </dev/null 2>&1 | grep -q 'TLSv1.3'; then r=ok; else r=fail; fi
  elif command -v curl >/dev/null 2>&1; then
    if curl -sI --tlsv1.3 --max-time 5 -o /dev/null "https://$h"; then r=ok; else r=fail; fi
  fi
  t1=$(date +%s%N 2>/dev/null || echo 0)
  echo "reality_$i=$r"
  case "$t0$t1" in *N*) echo "reality_ms_$i=0";; *) echo "reality_ms_$i=$(( (t1 - t0) / 1000000 ))";; esac
  i=$((i+1))
done
true`

// serverServiceScript installs the unit from stdin, (re)starts it and waits
// ≤15s for active + every tcp port listening (ss -lt) and every udp port
// bound (ss -lu). Exit 7 = unhealthy (journal on stdout). takeover ("" = none)
// runs right before our service starts and stops the old one; the unit is
// then enabled only once the takeover has worked (legacyCommitScript).
func serverServiceScript(tcp, udp []int, takeover string) string {
	enable := "systemctl enable switchyard-relay >/dev/null 2>&1 || true\n"
	if takeover != "" {
		enable = ""
	}
	var cond strings.Builder
	for _, p := range tcp {
		checkPort(p)
		fmt.Fprintf(&cond, ` && ss -ltn "sport = :%d" | tail -n +2 | grep -q .`, p)
	}
	for _, p := range udp {
		checkPort(p)
		fmt.Fprintf(&cond, ` && ss -lun "sport = :%d" | tail -n +2 | grep -q .`, p)
	}
	return strings.ReplaceAll(`set -e; umask 022
cat > /etc/systemd/system/switchyard-relay.service.new
`+unitFix+`mv -f /etc/systemd/system/switchyard-relay.service.new /etc/systemd/system/switchyard-relay.service
systemctl daemon-reload
`+enable+takeover+`systemctl restart switchyard-relay || true
i=0
while [ $i -lt 15 ]; do
  if systemctl is-active --quiet switchyard-relay; then
    if ! command -v ss >/dev/null 2>&1 || { true@COND@; }; then echo ok; exit 0; fi
  fi
  i=$((i+1)); sleep 1
done
journalctl -u switchyard-relay -n 20 --no-pager 2>&1 || systemctl status switchyard-relay --no-pager 2>&1 || true
exit 7`, "@COND@", cond.String())
}

// unitFileFor returns the unit; with lowPorts sing-box may bind ports < 1024
// (CAP_NET_BIND_SERVICE only). Without, it equals unitFile.
func unitFileFor(lowPorts bool) string {
	if !lowPorts {
		return unitFile
	}
	return strings.Replace(strings.Replace(unitFile, "CapabilityBoundingSet=\n", "CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n", 1),
		"AmbientCapabilities=\n", "AmbientCapabilities=CAP_NET_BIND_SERVICE\n", 1)
}

func specsOf(set []PortL4) []string {
	var out []string
	for _, p := range set {
		checkPort(p.Port)
		if p.TCP {
			out = append(out, fmt.Sprintf("%d/tcp", p.Port))
		}
		if p.UDP {
			out = append(out, fmt.Sprintf("%d/udp", p.Port))
		}
	}
	sort.Strings(out)
	return out
}

// firewallSetScript opens every port/proto of set for the detected
// firewall (rules that already exist are left alone and not recorded; added
// ones are recorded in fwRecord) and removes recorded rules that are not in
// set any more. Prints added=<n> removed=<n>. firewalld is changed in both
// the runtime and the permanent configuration (no --reload, which would
// also apply unrelated pending permanent changes).
func firewallSetScript(kind string, set []PortL4) string {
	switch kind {
	case "ufw", "firewalld":
		return fwScript(kind, set, true)
	}
	return "true"
}

// firewallCloseScript only removes the recorded rules that are not in set
// (FirewallAuto turned off: Switchyard no longer opens ports, but must not
// leave the ones it opened for removed protocols). A missing record is a
// no-op.
func firewallCloseScript(set []PortL4) string {
	return `[ -f ` + fwRecord + ` ] || { echo "added=0 removed=0"; exit 0; }
` + fwScript("", set, false)
}

func fwScript(kind string, set []PortL4, open bool) string {
	specs := specsOf(set)
	keep := strings.Join(specs, "|")
	if keep == "" {
		keep = "-"
	}
	add := ""
	switch {
	case !open:
	case kind == "ufw":
		add = `  if ufw show added 2>/dev/null | grep -Eq "^ufw allow $spec( |\$)"; then continue; fi
  ufw allow "$spec" comment switchyard-relay >/dev/null || exit 1
  grep -qxF "ufw $spec" "$f" || echo "ufw $spec" >> "$f"; added=$((added+1))`
	case kind == "firewalld":
		add = `  if firewall-cmd --permanent --query-port="$spec" >/dev/null 2>&1; then continue; fi
  firewall-cmd --permanent --add-port="$spec" >/dev/null || exit 1
  firewall-cmd --add-port="$spec" >/dev/null 2>&1 || true
  grep -qxF "firewalld $spec" "$f" || echo "firewalld $spec" >> "$f"; added=$((added+1))`
	}
	sc := `umask 022
f=` + fwRecord + `
[ -f "$f" ] || : > "$f"
added=0; removed=0
while read -r k spec; do
  case "$k" in ufw|firewalld) ;; *) continue;; esac
  case "$spec" in *[!0-9a-z/]*|'') continue;; [0-9]*/tcp|[0-9]*/udp) ;; *) continue;; esac
  case "$spec" in ` + keep + `) continue;; esac
  if [ "$k" = ufw ]; then ufw delete allow "$spec" >/dev/null 2>&1 || true
  else firewall-cmd --remove-port="$spec" >/dev/null 2>&1 || true
    firewall-cmd --permanent --remove-port="$spec" >/dev/null 2>&1 || true; fi
  grep -vxF "$k $spec" "$f" > "$f.new" || true; mv -f "$f.new" "$f"; removed=$((removed+1))
done < "$f"
`
	if open {
		sc += `for spec in ` + strings.Join(specs, " ") + `; do
` + add + `
done
`
	}
	return sc + `echo "added=$added removed=$removed"`
}
