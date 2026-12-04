#!/usr/bin/env bash
# End-to-end test of 旁路由 (gateway / side-router) mode in Docker.
#
#   scripts/e2e-gateway.sh            # from the repo root; needs docker + go
#
# Builds the linux switchyard binary for the Docker host's architecture, runs
# it with the pinned sing-box in a container on a private bridge network and
# checks, from client containers that only point their default gateway + DNS
# at it:
#   - gateway mode applies (sing-box check passes, tun starts, status active)
#   - per-device routing by source IP via API-configured layered rules
#     (device rule → node, device default → direct)
#   - the unknown client follows the unknown policy (allow: global rules then
#     direct; block: rejected, DNS still answered)
#   - GET /api/gateway/clients lists the unknown client; activity and the
#     gateway device check attribute the known one
#   - proxy mode (mixed inbound) keeps working side by side
#   - a tun start failure (preflight passes, but /dev/net/tun is not a tun
#     device) falls back to proxy mode and is reported in apply.gateway
#   - FORWARD policy DROP (iptables, and a native nftables forward chain
#     next to iptables-nft) and INPUT policy DROP (ufw-style: auto_redirect
#     sends captured TCP through INPUT) are detected by preflight and fixed
#     by the install.sh --gateway forward helper
#   - while the tun cannot run, a DNS fallback listener on the server IP
#     keeps answering LAN clients
#
# Everything it creates (containers, network, temp dir) is removed on exit;
# the test image (switchyard-e2e-gw:1) is kept for reruns (E2E_RMI=1 removes
# it). Environment:
#   SING_BOX_CACHE   directory with sing-box-<ver>-linux-<arch>.tar.gz
#                    (default: download from GitHub; always sha256-checked
#                    against the Makefile pin)
#   GITHUB_MIRROR    prefix for the GitHub download (e.g. https://ghfast.top/)
#   E2E_KEEP=1       keep containers / network for debugging
#   E2E_RMI=1        also remove the test image
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NAME="sy-e2e-gw"
NET="${NAME}-lan"
SUBNET="172.31.60.0/24"
GW_IP="172.31.60.2"
UP_IP="172.31.60.3"
ECHO_IP="172.31.60.4"
GW2_IP="172.31.60.5"
CLIENT_A_IP="172.31.60.10" # registered device (by IP)
CLIENT_B_IP="172.31.60.11" # unknown client
REMOTE_IP="10.99.0.4"      # "internet" address of the echo + DNS server (not on-link)
PANEL_PORT=58880
IMAGE="switchyard-e2e-gw:1"
ADMIN_PW="e2e-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
SING_BOX_VERSION="$(sed -n 's/^SING_BOX_VERSION ?= //p' "$ROOT/Makefile")"

PASS=0 FAIL=0
pass() { PASS=$((PASS + 1)); printf '  \033[32mPASS\033[0m %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
info() { printf '\033[34m==>\033[0m %s\n' "$*"; }
die() { printf '\033[31merror\033[0m %s\n' "$*" >&2; exit 1; }
check() { # check "description" command...
	local d="$1"
	shift
	if "$@"; then pass "$d"; else fail "$d"; fi
}

WORK=""
cleanup() {
	local rc=$?
	if [ "${E2E_KEEP:-0}" != 1 ]; then
		docker rm -f "${NAME}-gw" "${NAME}-gw2" "${NAME}-up" "${NAME}-echo" "${NAME}-a" "${NAME}-b" >/dev/null 2>&1 || true
		docker network rm "$NET" >/dev/null 2>&1 || true
		[ "${E2E_RMI:-0}" = 1 ] && docker rmi "$IMAGE" >/dev/null 2>&1
		[ -n "$WORK" ] && rm -rf -- "$WORK"
	else
		echo "E2E_KEEP=1: containers / network ${NET} kept; work dir ${WORK}"
	fi
	exit "$rc"
}
trap cleanup EXIT

command -v docker >/dev/null || die "docker not found"
command -v go >/dev/null || die "go not found"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/sy-e2e-gw.XXXXXX")"

# ---- binaries -----------------------------------------------------------------
case "$(docker version -f '{{.Server.Arch}}')" in
amd64 | x86_64) ARCH=amd64 ;;
arm64 | aarch64) ARCH=arm64 ;;
*) die "unsupported docker arch" ;;
esac
info "building switchyard (linux/${ARCH})"
(cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -trimpath -o "$WORK/switchyard" ./cmd/switchyard)

tarball="sing-box-${SING_BOX_VERSION}-linux-${ARCH}.tar.gz"
want_sha="$(sed -n "s/^SING_BOX_SHA256_${ARCH} ?= //p" "$ROOT/Makefile")"
[ -n "$want_sha" ] || die "no pinned sha256 for ${tarball} in Makefile"
if [ -n "${SING_BOX_CACHE:-}" ] && [ -f "${SING_BOX_CACHE}/${tarball}" ]; then
	cp "${SING_BOX_CACHE}/${tarball}" "$WORK/$tarball"
else
	info "downloading ${tarball}"
	curl -fsSL --retry 3 -o "$WORK/$tarball" \
		"${GITHUB_MIRROR:-}https://github.com/SagerNet/sing-box/releases/download/v${SING_BOX_VERSION}/${tarball}"
fi
if command -v sha256sum >/dev/null; then got_sha="$(sha256sum "$WORK/$tarball" | cut -d' ' -f1)"; else got_sha="$(shasum -a 256 "$WORK/$tarball" | cut -d' ' -f1)"; fi
[ "$got_sha" = "$want_sha" ] || die "sha256 mismatch for ${tarball}"
tar -xzf "$WORK/$tarball" -C "$WORK"
cp "$WORK/sing-box-${SING_BOX_VERSION}-linux-${ARCH}/sing-box" "$WORK/sing-box"

# The forward helper install.sh --gateway writes (extracted verbatim).
awk "/cat >\"\\\$\\{helper\\}.new\" <<'EOF'/{f=1;next} f&&/^EOF\$/{f=0} f" "$ROOT/install.sh" >"$WORK/gateway-forward.sh"
chmod 0755 "$WORK/gateway-forward.sh"
[ -s "$WORK/gateway-forward.sh" ] || die "could not extract the forward helper from install.sh"

# Echo server: answers with the TCP peer address; /slow keeps the connection
# open (for the activity poller, which only sees open connections).
cat >"$WORK/echo.py" <<'EOF'
# Plain sockets only: python3-minimal has no http.server.
import socket, threading, time
def handle(c, addr):
    try:
        req = b""
        while b"\r\n\r\n" not in req and len(req) < 65536:
            d = c.recv(4096)
            if not d:
                break
            req += d
        parts = req.split(b" ")
        path = parts[1] if len(parts) > 2 else b"/"
        body = addr[0].encode()
        if path.startswith(b"/slow"):
            c.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n" + body + b"\n")
            time.sleep(40)
        else:
            c.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nConnection: close\r\nContent-Length: "
                      + str(len(body)).encode() + b"\r\n\r\n" + body)
    except OSError:
        pass
    finally:
        c.close()
srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", 8080))
srv.listen(64)
while True:
    conn, peer = srv.accept()
    threading.Thread(target=handle, args=(conn, peer), daemon=True).start()
EOF

cat >"$WORK/up.json" <<'EOF'
{"log":{"level":"warn"},
 "dns":{"servers":[{"type":"udp","tag":"d","server":"10.99.0.4"}]},
 "inbounds":[{"type":"socks","tag":"in","listen":"0.0.0.0","listen_port":1080}],
 "outbounds":[{"type":"direct","tag":"direct"}],
 "route":{"default_domain_resolver":"d"}}
EOF

# ---- image + network ------------------------------------------------------------
if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
	info "building test image ${IMAGE}"
	docker build -q -t "$IMAGE" - >/dev/null <<'EOF'
FROM debian:12-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      ca-certificates curl iproute2 iptables nftables dnsmasq python3-minimal dnsutils jq procps \
 && rm -rf /var/lib/apt/lists/*
EOF
fi
docker network create --subnet "$SUBNET" "$NET" >/dev/null

run() { # run NAME IP [docker args...] -- cmd...
	local n="$1" ip="$2"
	shift 2
	docker run -d --name "${NAME}-$n" --network "$NET" --ip "$ip" -v "$WORK:/e2e:ro" "$@" >/dev/null
}

info "starting echo/DNS, upstream node, gateway, clients"
run echo "$ECHO_IP" --cap-add NET_ADMIN "$IMAGE" sh -c "
	ip addr add ${REMOTE_IP}/32 dev lo &&
	dnsmasq --no-resolv --no-hosts --listen-address=${REMOTE_IP} --bind-interfaces --address=/e2e.test/${REMOTE_IP} &&
	exec python3 /e2e/echo.py"
run up "$UP_IP" --cap-add NET_ADMIN "$IMAGE" sh -c "
	ip route add 10.99.0.0/24 via ${ECHO_IP} && exec /e2e/sing-box run -c /e2e/up.json"
# The side router: NET_ADMIN + /dev/net/tun + ip_forward, nothing else.
run gw "$GW_IP" --cap-add NET_ADMIN --device /dev/net/tun --sysctl net.ipv4.ip_forward=1 "$IMAGE" sh -c "
	ip route add 10.99.0.0/24 via ${ECHO_IP} &&
	exec /e2e/switchyard -listen 0.0.0.0:${PANEL_PORT} -data /data -sing-box /e2e/sing-box"
# Same, but /dev/net/tun is /dev/null: preflight passes (char device), the tun
# cannot start (TUNSETIFF fails) → proxy-mode fallback.
run gw2 "$GW2_IP" --cap-add NET_ADMIN --device /dev/null:/dev/net/tun --sysctl net.ipv4.ip_forward=1 "$IMAGE" sh -c "
	ip route add 10.99.0.0/24 via ${ECHO_IP} &&
	exec /e2e/switchyard -listen 0.0.0.0:${PANEL_PORT} -data /data -sing-box /e2e/sing-box"
for c in a:"$CLIENT_A_IP" b:"$CLIENT_B_IP"; do
	# A client only changes its default gateway and DNS — nothing installed.
	run "${c%%:*}" "${c#*:}" --cap-add NET_ADMIN "$IMAGE" sh -c "
		ip route replace default via ${GW_IP} && echo 'nameserver ${GW_IP}' >/etc/resolv.conf && exec sleep infinity"
done

# ---- API helpers (curl inside the gateway container; cookies kept there) -----
api() { # api GW METHOD PATH [JSON]
	local gw="$1" m="$2" p="$3" body="${4:-}"
	if [ -n "$body" ]; then
		docker exec "${NAME}-$gw" curl -sS -m 60 -b /tmp/c -c /tmp/c -X "$m" -H 'Content-Type: application/json' \
			--data-binary "$body" "http://127.0.0.1:${PANEL_PORT}/api$p"
	else
		docker exec "${NAME}-$gw" curl -sS -m 60 -b /tmp/c -c /tmp/c -X "$m" "http://127.0.0.1:${PANEL_PORT}/api$p"
	fi
}
jqr() { docker exec -i "${NAME}-gw" jq -r "$@"; } # jq (the host may not have it)
wait_panel() {
	local _
	for _ in $(seq 1 60); do
		docker exec "${NAME}-$1" curl -fsS -m 2 "http://127.0.0.1:${PANEL_PORT}/api/auth/state" >/dev/null 2>&1 && return 0
		sleep 0.5
	done
	docker logs "${NAME}-$1" | tail -20
	die "panel on $1 did not come up"
}
setup_admin() {
	local tok
	tok="$(docker exec "${NAME}-$1" /e2e/switchyard setup-link -data /data -token-only)" || die "setup-link on $1 failed"
	api "$1" POST /auth/setup "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\",\"token\":\"${tok}\"}" >/dev/null
	api "$1" POST /auth/login "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\"}" >/dev/null
}
# client CLIENT URL [curl args...] -> response body ("" on failure)
client() {
	local c="$1" url="$2"
	shift 2
	docker exec "${NAME}-$c" curl -sS -m 8 "$@" "$url" 2>/dev/null || true
}

wait_panel gw
wait_panel gw2
for _ in $(seq 1 20); do
	[ "$(docker exec "${NAME}-up" curl -s -m 2 "http://${REMOTE_IP}:8080/" 2>/dev/null)" = "$UP_IP" ] && break
	sleep 0.5
done
[ "$(docker exec "${NAME}-up" curl -s -m 2 "http://${REMOTE_IP}:8080/" 2>/dev/null)" = "$UP_IP" ] ||
	{ docker logs "${NAME}-echo" 2>&1 | tail -20; die "echo server ${REMOTE_IP}:8080 not reachable from the node"; }
setup_admin gw
setup_admin gw2

# ---- configure via the API ----------------------------------------------------
info "configuring: DNS, node, global rule, devices, gateway settings"
settings="$(api gw GET /settings | jqr '.settings | .dnsDirect = "'"$REMOTE_IP"'"')"
api gw PUT /settings "$settings" >/dev/null
node_id="$(api gw POST /nodes "{\"name\":\"up\",\"outbound\":{\"type\":\"socks\",\"server\":\"${UP_IP}\",\"server_port\":1080,\"version\":\"5\"}}" | jqr .node.id)"
if [ -z "$node_id" ] || [ "$node_id" = null ]; then die "node create failed"; fi
api gw PUT /rules/global "{\"rules\":[{\"match\":{\"domainSuffix\":[\"g.e2e.test\"]},\"outbound\":\"node:${node_id}\"}]}" >/dev/null
dev_a="$(api gw POST /devices "{\"name\":\"tv\",\"access\":\"gateway\",\"sourceIps\":[\"${CLIENT_A_IP}\"],\"defaultOutbound\":\"direct\",\"rules\":[{\"match\":{\"domainSuffix\":[\"a.e2e.test\"]},\"outbound\":\"node:${node_id}\"}]}")"
dev_a_id="$(printf '%s' "$dev_a" | jqr .device.id)"
dev_p="$(api gw POST /devices "{\"name\":\"laptop\",\"access\":\"socks5\",\"defaultOutbound\":\"node:${node_id}\"}")"
p_user="$(printf '%s' "$dev_p" | jqr .device.username)"
p_pass="$(printf '%s' "$dev_p" | jqr .device.password)"

pf="$(api gw GET /gateway/preflight)"
check "preflight ok on the gateway container" [ "$(printf '%s' "$pf" | jqr .ok)" = true ]
check "LAN auto-detected as ${SUBNET}" [ "$(printf '%s' "$pf" | jqr '.lanCidrs | join(",")')" = "$SUBNET" ]
check "server IP detected as ${GW_IP}" [ "$(printf '%s' "$pf" | jqr .serverIp)" = "$GW_IP" ]
if [ "$(printf '%s' "$pf" | jqr .ok)" != true ]; then printf '%s\n' "$pf" | jqr '.checks[] | select(.status != "ok")'; fi

res="$(api gw PUT /gateway/settings "{\"enabled\":true,\"remoteDns\":\"tcp://${REMOTE_IP}\"}")"
check "enable gateway: apply ok + applied" [ "$(printf '%s' "$res" | jqr '.apply.ok and .apply.status == "applied"')" = true ]
check "enable gateway: apply.gateway active" [ "$(printf '%s' "$res" | jqr '.apply.gateway.active')" = true ]
if [ "$(printf '%s' "$res" | jqr '.apply.gateway.active')" != true ]; then printf '%s\n' "$res" | jqr .apply; docker logs "${NAME}-gw" | tail -30; fi
check "status reports gateway active" [ "$(api gw GET /status | jqr .gateway.active)" = true ]
cfg="$(docker exec "${NAME}-gw" cat /data/sing-box/config.json)"
check "running config has the tun inbound" [ "$(printf '%s' "$cfg" | jqr '[.inbounds[] | select(.type == "tun")] | length')" = 1 ]
check "sing-box check passes on the running config" docker exec "${NAME}-gw" /e2e/sing-box check -c /data/sing-box/config.json -D /data/sing-box

# ---- routing ------------------------------------------------------------------
info "routing checks (echo shows who connected: ${UP_IP} = via node, ${GW_IP} = direct)"
check "client A resolves a.e2e.test through the gateway DNS" [ "$(docker exec "${NAME}-a" dig +short +time=3 +tries=1 a.e2e.test)" = "$REMOTE_IP" ]
check "client A: hardcoded resolver is hijacked too" [ "$(docker exec "${NAME}-a" dig +short +time=3 +tries=1 @9.9.9.9 a.e2e.test)" = "$REMOTE_IP" ]
check "client A: device rule a.e2e.test → node" [ "$(client a http://a.e2e.test:8080/)" = "$UP_IP" ]
check "client A: inherited global rule g.e2e.test → node" [ "$(client a http://g.e2e.test:8080/)" = "$UP_IP" ]
check "client A: other traffic → device default (direct)" [ "$(client a http://x.e2e.test:8080/)" = "$GW_IP" ]
check "client A: IP destination → direct" [ "$(client a "http://${REMOTE_IP}:8080/")" = "$GW_IP" ]
check "client B (unknown): global rule g.e2e.test → node" [ "$(client b http://g.e2e.test:8080/)" = "$UP_IP" ]
check "client B (unknown): a.e2e.test is not its rule → direct" [ "$(client b http://a.e2e.test:8080/)" = "$GW_IP" ]
check "proxy mode side by side (socks5h, device default → node)" \
	[ "$(client b http://p.e2e.test:8080/ -x "socks5h://${p_user}:${p_pass}@${GW_IP}:1080")" = "$UP_IP" ]
check "proxy mode: wrong password rejected" [ -z "$(client b http://p.e2e.test:8080/ -x "socks5h://${p_user}:wrong-pw@${GW_IP}:1080")" ]

# ---- activity, discovery, gateway device check -----------------------------------
info "activity / discovery (holding connections open across a poll)"
docker exec -d "${NAME}-a" curl -sS -m 40 -o /dev/null http://x.e2e.test:8080/slow
docker exec -d "${NAME}-b" curl -sS -m 40 -o /dev/null http://y.e2e.test:8080/slow
seen=""
for _ in $(seq 1 30); do
	sleep 1
	clients="$(api gw GET /gateway/clients)"
	act="$(api gw GET /devices/activity)"
	if [ "$(printf '%s' "$clients" | jqr "[.clients[] | select(.ip == \"${CLIENT_B_IP}\")] | length")" = 1 ] &&
		[ "$(printf '%s' "$act" | jqr ".devices.tv.gatewayConnections // 0")" -ge 1 ]; then
		seen=1
		break
	fi
done
check "discovered clients lists the unknown client ${CLIENT_B_IP}" [ "$seen" = 1 ]
check "discovered clients does not list the registered device" \
	[ "$(printf '%s' "$clients" | jqr "[.clients[] | select(.ip == \"${CLIENT_A_IP}\")] | length")" = 0 ]
check "discovered client has its MAC from the neighbour table" \
	[ -n "$(printf '%s' "$clients" | jqr ".clients[] | select(.ip == \"${CLIENT_B_IP}\") | .mac")" ]
check "activity attributes client A to device tv" [ "$(printf '%s' "$act" | jqr .devices.tv.sourceIp)" = "$CLIENT_A_IP" ]
check "activity: gatewayActive" [ "$(printf '%s' "$act" | jqr .gatewayActive)" = true ]
chk="$(api gw POST "/devices/${dev_a_id}/check" '{}')"
check "gateway device check ok (mode gateway, recent traffic)" [ "$(printf '%s' "$chk" | jqr '.ok and .mode == "gateway"')" = true ]
if [ "$(printf '%s' "$chk" | jqr .ok)" != true ]; then printf '%s\n' "$chk"; fi
add="$(api gw POST /devices "{\"name\":\"client-b\",\"access\":\"gateway\",\"sourceIps\":[\"${CLIENT_B_IP}\"],\"defaultOutbound\":\"node:${node_id}\"}")"
check "one-click add of the discovered client" [ "$(printf '%s' "$add" | jqr '.apply.gateway.active')" = true ]
check "client B now follows its own device default (node)" [ "$(client b http://z.e2e.test:8080/)" = "$UP_IP" ]
dup="$(api gw POST /devices "{\"name\":\"dup\",\"access\":\"gateway\",\"sourceIps\":[\"${CLIENT_B_IP}\"]}")"
check "duplicate identifier → 409" [ "$(printf '%s' "$dup" | jqr '(.error // "") | test("已被设备|重叠")')" = true ]
api gw DELETE "/devices/$(printf '%s' "$add" | jqr .device.id)" >/dev/null

# ---- unknown policy block --------------------------------------------------------
info "unknown policy: block"
res="$(api gw PUT /gateway/settings "{\"enabled\":true,\"remoteDns\":\"tcp://${REMOTE_IP}\",\"unknownPolicy\":\"block\"}")"
check "block policy applied with gateway active" [ "$(printf '%s' "$res" | jqr '.apply.ok and .apply.gateway.active')" = true ]
check "client B (unknown) blocked" [ -z "$(client b http://g.e2e.test:8080/)" ]
check "client B: DNS still answered under block" [ "$(docker exec "${NAME}-b" dig +short +time=3 +tries=1 g.e2e.test)" = "$REMOTE_IP" ]
check "client A (registered) unaffected" [ "$(client a http://a.e2e.test:8080/)" = "$UP_IP" ]
check "proxy mode unaffected by block" \
	[ "$(client b http://p.e2e.test:8080/ -x "socks5h://${p_user}:${p_pass}@${GW_IP}:1080")" = "$UP_IP" ]
api gw PUT /gateway/settings "{\"enabled\":true,\"remoteDns\":\"tcp://${REMOTE_IP}\"}" >/dev/null

# ---- FORWARD DROP + install.sh forward helper ------------------------------------------
info "firewall FORWARD policy DROP (Docker / ufw hosts)"
docker exec "${NAME}-gw" iptables -P FORWARD DROP
check "with FORWARD DROP the client is cut off" [ -z "$(client a http://a.e2e.test:8080/)" ]
check "preflight warns about forward_policy" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "forward_policy") | .status')" = warn ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add # idempotent
check "forward helper adds exactly the two ACCEPT rules" \
	[ "$(docker exec "${NAME}-gw" iptables -S FORWARD | grep -c 'sy-tun0 -j ACCEPT')" = 2 ]
check "preflight forward_policy ok after the helper" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "forward_policy") | .status')" = ok ]
check "client works again after the helper" [ "$(client a http://a.e2e.test:8080/)" = "$UP_IP" ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh remove
check "forward helper remove" [ "$(docker exec "${NAME}-gw" iptables -S FORWARD | grep -c 'sy-tun0' || true)" = 0 ]
docker exec "${NAME}-gw" iptables -P FORWARD ACCEPT

info "native nftables forward chain with policy drop (next to iptables-nft)"
docker exec "${NAME}-gw" sh -c "nft add table inet filter && nft add chain inet filter forward '{ type filter hook forward priority 0; policy drop; }'"
check "with nft forward drop the client is cut off" [ -z "$(client a http://a.e2e.test:8080/)" ]
check "preflight warns about forward_policy (nft chain)" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "forward_policy") | .status')" = warn ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add # idempotent
check "forward helper adds the two accept rules to the nft chain" \
	[ "$(docker exec "${NAME}-gw" nft list chain inet filter forward | grep -c 'sy-tun0" accept comment "switchyard"')" = 2 ]
check "preflight forward_policy ok after the helper (nft chain)" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "forward_policy") | .status')" = ok ]
check "client works again after the helper (nft chain)" [ "$(client a http://a.e2e.test:8080/)" = "$UP_IP" ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh remove
check "forward helper remove (nft chain)" [ "$(docker exec "${NAME}-gw" nft list chain inet filter forward | grep -c 'sy-tun0' || true)" = 0 ]
docker exec "${NAME}-gw" nft delete table inet filter

info "INPUT policy DROP (ufw default 'deny incoming'): auto_redirect uses INPUT"
docker exec "${NAME}-gw" sh -c "iptables -A INPUT -i lo -j ACCEPT && iptables -A INPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT &&
	iptables -A INPUT -p tcp --dport ${PANEL_PORT} -j ACCEPT && iptables -P INPUT DROP"
check "with INPUT DROP captured TCP times out" [ -z "$(client a "http://${REMOTE_IP}:8080/")" ]
check "preflight warns about input_policy" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "input_policy") | .status')" = warn ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add
docker exec "${NAME}-gw" /e2e/gateway-forward.sh add # idempotent
check "forward helper adds one INPUT ctstate DNAT accept" \
	[ "$(docker exec "${NAME}-gw" iptables -S INPUT | grep -c -- '--ctstate DNAT -j ACCEPT')" = 1 ]
check "preflight input_policy ok after the helper" \
	[ "$(api gw GET /gateway/preflight | jqr '.checks[] | select(.id == "input_policy") | .status')" = ok ]
check "client TCP works again after the helper" [ "$(client a http://a.e2e.test:8080/)" = "$UP_IP" ]
docker exec "${NAME}-gw" /e2e/gateway-forward.sh remove
check "forward helper remove (INPUT)" [ "$(docker exec "${NAME}-gw" iptables -S INPUT | grep -c -- '--ctstate DNAT' || true)" = 0 ]
docker exec "${NAME}-gw" sh -c "iptables -P INPUT ACCEPT && iptables -F INPUT"

# ---- disable --------------------------------------------------------------------
res="$(api gw PUT /gateway/settings '{"enabled":false}')"
check "disable gateway: tun removed, apply ok" [ "$(printf '%s' "$res" | jqr '.apply.ok and (.apply.gateway.active | not)')" = true ]
check "disable gateway: nft table removed" [ -z "$(docker exec "${NAME}-gw" nft list tables 2>/dev/null | grep sing-box || true)" ]

# ---- tun start failure → proxy fallback ----------------------------------------------
info "gateway whose tun cannot start (gw2): fallback to proxy mode"
n2="$(api gw2 POST /nodes "{\"name\":\"up\",\"outbound\":{\"type\":\"socks\",\"server\":\"${UP_IP}\",\"server_port\":1080,\"version\":\"5\"}}" | docker exec -i "${NAME}-gw" jq -r .node.id)"
d2="$(api gw2 POST /devices "{\"name\":\"laptop\",\"defaultOutbound\":\"node:${n2}\"}")"
u2="$(printf '%s' "$d2" | jqr .device.username)"
pw2="$(printf '%s' "$d2" | jqr .device.password)"
settings2="$(api gw2 GET /settings | jqr '.settings | .dnsDirect = "'"$REMOTE_IP"'"')"
api gw2 PUT /settings "$settings2" >/dev/null
res="$(api gw2 PUT /gateway/settings '{"enabled":true}')"
check "gw2: enabling is accepted (200) and apply.ok (proxy fallback running)" [ "$(printf '%s' "$res" | jqr '.apply.ok and .apply.status == "applied"')" = true ]
check "gw2: apply.gateway requested but not active" [ "$(printf '%s' "$res" | jqr '.apply.gateway.requested and (.apply.gateway.active | not)')" = true ]
check "gw2: error explains the fallback" [ "$(printf '%s' "$res" | jqr '.apply.gateway.error | startswith("旁路由启动失败，已自动关闭旁路由并恢复代理模式：")')" = true ]
check "gw2: the failed tun config was recorded as a version" \
	[ "$(api gw2 GET /config/versions | jqr '[.versions[] | select(.status == "check_failed" or .status == "start_failed")] | length')" -ge 1 ]
check "gw2: status shows gateway not active with the reason" [ "$(api gw2 GET /status | jqr '(.gateway.active | not) and (.gateway.error != "")')" = true ]
printf '    gw2 apply.gateway.error: %s\n' "$(printf '%s' "$res" | jqr .apply.gateway.error)"
check "gw2: DNS fallback answers LAN clients on ${GW2_IP}:53" \
	[ "$(docker exec "${NAME}-a" dig +short +time=3 +tries=1 "@${GW2_IP}" a.e2e.test)" = "$REMOTE_IP" ]
check "gw2: running config has the DNS fallback inbound, no tun" \
	[ "$(docker exec "${NAME}-gw2" cat /data/sing-box/config.json | jqr '[.inbounds[].tag] | any(. == "in-dns-fallback") and all(. != "in-tun")')" = true ]
check "gw2: the error says 断网保护 holds the devices back" [ "$(printf '%s' "$res" | jqr '.apply.gateway.error | contains("断网保护已开启")')" = true ]
check "gw2: proxy mode still works" \
	[ "$(client a http://p.e2e.test:8080/ -x "socks5h://${u2}:${pw2}@${GW2_IP}:1080")" = "$UP_IP" ]

echo
printf 'e2e-gateway: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" = 0 ]
