#!/usr/bin/env bash
# End-to-end test of 我的服务器 (self-hosted exit servers, v0.9) in Docker.
#
#   scripts/e2e-server.sh           # from the repo root; needs docker + go
#
# Topology (all networks --internal except the panel's publish bridge):
#
#   sy-server-e2e-home    10.233.1.0/24  CTRL .30   RELAY .21
#   sy-server-e2e-abroad  10.233.2.0/24  CTRL .30 (mode 1 only)  EXIT .20  RELAY .21
#                                        WEB .40 ("web")  REALITY .41 ("reality.e2e.test")
#   sy-server-e2e-pub     (bridge)       CTRL only, for -p 127.0.0.1:56891:8880
#
# EXIT and RELAY are systemd Debian containers reachable over SSH
# (root/rootpw). The panel turns EXIT into an exit server with one inbound
# per catalog protocol, exactly as the UI does, and checks:
#   1-2. probe (ports + Reality target) / create / deploy: material, nodes
#        and verify steps; one generated node per inbound
#   3.   a proxy device reaches WEB through every node and WEB sees EXIT's
#        address; UDP (SOCKS5 UDP ASSOCIATE echo) for ss2022, hysteria2,
#        tuic and vless-reality
#   4.   unit has CAP_NET_BIND_SERVICE (ports 443), runs as sy-relay,
#        config 640 root:sy-relay
#   5.   redeploy: config.json byte-identical, node ids unchanged
#   6.   PUT removes tuic and adds a second ss2022: tuic node gone, port closed
#   7.   coexistence: roleRelay on EXIT too: ss-in first, nodes still work
#   8.   中转 + 出口: CTRL leaves the abroad network, RELAY is deployed in the
#        same run, EXIT gets viaRelayId=RELAY: nodes detour relay-N and still
#        reach WEB from EXIT; the topology shows the chain
#   8b.  连接方式: FAR (10.233.2.22, abroad only, name only known there) is
#        probed, deployed, used and uninstalled through RELAY (sshViaId)
#   8c.  订阅中转: PHONE (home network only, so it reaches RELAY and nothing
#        abroad) uses the sing-box subscription, and with MIHOMO_BIN (a linux
#        binary) the Clash one; the key of the relay reaches nothing else.
#        转发端口: RELAY gets a forward per node; the nodes of the links
#        subscription (what Shadowrocket / Quantumult X get) dial RELAY and
#        reach EXIT from PHONE, as a sing-box client
#   9.   no secret (uuids, passwords, reality private key, cert key, ss keys)
#        in the panel log or any job JSON
#   10.  uninstall + removeRecord refused while a device uses a node; after
#        detaching: unit, user, files and generated nodes are gone
# Also: EXIT runs ufw (default deny incoming) when the derived image
# sy-server-e2e-ufw:1 can be built, so the firewall step must really open
# every port and remove the ones of deleted protocols; every generated node
# passes the panel's delay test; rules v0.9 (domain_suffix → node, 拦截,
# 静默丢弃, invert, logical, inline 我的规则集 in the global layer) are
# exercised through two proxy devices, and a rule with every condition type
# compiles and passes `sing-box check` inside the panel container.
# ShadowTLS is deployed and checked only (its client verifies the real
# site's certificate; there is no internet). ACME is not tested.
#
# Environment: MIHOMO_BIN (see 8c), SING_BOX_CACHE, GITHUB_MIRROR, E2E_KEEP=1 (as e2e-relay.sh);
# E2E_NAME / E2E_PANEL_PORT override the container prefix / published port.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NAME="${E2E_NAME:-sy-server-e2e}"
NET_HOME="${NAME}-home"
NET_ABROAD="${NAME}-abroad"
NET_PUB="${NAME}-pub"
CTRL_IP="10.233.1.30"
CTRL_ABROAD_IP="10.233.2.30"
EXIT_IP="10.233.2.20"
RELAY_HOME_IP="10.233.1.21"
RELAY_ABROAD_IP="10.233.2.21"
FAR_IP="10.233.2.22"
WEB_IP="10.233.2.40"
REALITY_IP="10.233.2.41"
PANEL_HOST_PORT="${E2E_PANEL_PORT:-56891}"
CTRL_IMAGE="switchyard-e2e-gw:1"
TARGET_IMAGE="sy-relay-target-systemd:1"
TOOL_IMAGE="sy5proto:latest"
UFW_IMAGE="sy-server-e2e-ufw:1"
ADMIN_PW="e2e-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
SSH_PW="rootpw"
SING_BOX_VERSION="$(sed -n 's/^SING_BOX_VERSION ?= //p' "$ROOT/Makefile")"

PASS=0 FAIL=0
pass() { PASS=$((PASS + 1)); printf '  \033[32mPASS\033[0m %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
info() { printf '\033[34m==>\033[0m %s\n' "$*"; }
die() { printf '\033[31merror\033[0m %s\n' "$*" >&2; exit 1; }
check() {
	local d="$1"
	shift
	if "$@"; then pass "$d"; else fail "$d"; fi
}

WORK=""
cleanup() {
	local rc=$?
	if [ "${E2E_KEEP:-0}" != 1 ]; then
		docker rm -f "${NAME}-phone" "${NAME}-ctrl" "${NAME}-far" "${NAME}-exit" "${NAME}-relay" "${NAME}-web" "${NAME}-reality" >/dev/null 2>&1 || true
		for n in "$NET_HOME" "$NET_ABROAD" "$NET_PUB"; do docker network rm "$n" >/dev/null 2>&1 || true; done
		[ -n "$WORK" ] && rm -rf -- "$WORK"
	else
		echo "E2E_KEEP=1: containers / networks kept; work dir ${WORK}"
	fi
	exit "$rc"
}
trap cleanup EXIT

command -v docker >/dev/null || die "docker not found"
command -v go >/dev/null || die "go not found"
for img in "$CTRL_IMAGE" "$TARGET_IMAGE" "$TOOL_IMAGE"; do
	docker image inspect "$img" >/dev/null 2>&1 || die "image $img missing (run scripts/e2e-relay.sh once to build it)"
done
WORK="$(mktemp -d "${TMPDIR:-/tmp}/sy-server-e2e.XXXXXX")"
chmod 0755 "$WORK"

# EXIT gets ufw when the derived image exists or can be built (needs apt).
EXIT_IMAGE="$TARGET_IMAGE"
UFW=0
if docker image inspect "$UFW_IMAGE" >/dev/null 2>&1; then
	UFW=1
else
	info "building ${UFW_IMAGE} (systemd target + ufw)"
	if printf 'FROM %s\nRUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends ufw && rm -rf /var/lib/apt/lists/*\n' "$TARGET_IMAGE" |
		docker build -q -t "$UFW_IMAGE" - >/dev/null 2>&1; then
		UFW=1
	else
		info "could not build ${UFW_IMAGE}; the firewall path is checked via the record file only"
	fi
fi
[ "$UFW" = 1 ] && EXIT_IMAGE="$UFW_IMAGE"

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
# libcronet.so next to the panel's sing-box makes naive available (as install.sh does).
[ -f "$WORK/sing-box-${SING_BOX_VERSION}-linux-${ARCH}/libcronet.so" ] && cp "$WORK/sing-box-${SING_BOX_VERSION}-linux-${ARCH}/libcronet.so" "$WORK/libcronet.so"
chmod 0644 "$WORK/$tarball"

# WEB: TCP :80 answers with the peer address; UDP :9999 echoes "peer=<addr>".
cat >"$WORK/web.py" <<'EOF'
import socket, threading
def handle(c, addr):
    try:
        req = b""
        while b"\r\n\r\n" not in req and len(req) < 65536:
            d = c.recv(4096)
            if not d:
                break
            req += d
        body = addr[0].encode()
        c.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nConnection: close\r\nContent-Length: "
                  + str(len(body)).encode() + b"\r\n\r\n" + body)
        # Linger until the client closes: an origin that closes at once makes
        # QUIC-based proxies (hysteria*, tuic) reset the stream and drop the
        # response of the panel's HEAD delay test.
        c.settimeout(5)
        while c.recv(4096):
            pass
    except OSError:
        pass
    finally:
        c.close()
def udp():
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    u.bind(("0.0.0.0", 9999))
    while True:
        d, a = u.recvfrom(2048)
        u.sendto(b"peer=" + a[0].encode(), a)
threading.Thread(target=udp, daemon=True).start()
def tls():
    import ssl
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain("/e2e/web.crt", "/e2e/web.key")
    t = socket.socket()
    t.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    t.bind(("0.0.0.0", 443))
    t.listen(64)
    while True:
        conn, peer = t.accept()
        def h(conn=conn, peer=peer):
            try:
                c = ctx.wrap_socket(conn, server_side=True)
            except (OSError, ssl.SSLError):
                conn.close()
                return
            handle(c, peer)
        threading.Thread(target=h, daemon=True).start()
threading.Thread(target=tls, daemon=True).start()
srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", 80))
srv.listen(64)
while True:
    conn, peer = srv.accept()
    threading.Thread(target=handle, args=(conn, peer), daemon=True).start()
EOF

# REALITY target: a TLS 1.3 server for reality.e2e.test (sing-box: Go TLS
# negotiates the X25519MLKEM768 key share uTLS-chrome clients offer, like
# real sites; an OpenSSL 3.0 python server makes Reality fail).
cat >"$WORK/tls.json" <<'EOF'
{"log":{"level":"warn"},"inbounds":[{"type":"http","listen":"0.0.0.0","listen_port":443,
 "tls":{"enabled":true,"certificate_path":"/e2e/rt.crt","key_path":"/e2e/rt.key"}}],"outbounds":[{"type":"direct"}]}
EOF
docker run --rm -v "$WORK:/w" "$TOOL_IMAGE" sh -c 'openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 30 \
	-subj /CN=reality.e2e.test -addext subjectAltName=DNS:reality.e2e.test -keyout /w/rt.key -out /w/rt.crt >/dev/null 2>&1 &&
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 30 \
	-subj /CN=web -addext subjectAltName=DNS:web -keyout /w/web.key -out /w/web.crt >/dev/null 2>&1 &&
	chmod 0644 /w/rt.key /w/rt.crt /w/web.key /w/web.crt'

# SOCKS5 UDP ASSOCIATE client: prints the echo payload ("peer=…") or "".
cat >"$WORK/udp.py" <<'EOF'
import socket, struct, sys
u, p, host, port = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4])
try:
    t = socket.create_connection(("127.0.0.1", 1080), timeout=10)
    t.sendall(b"\x05\x01\x02")
    if t.recv(2) != b"\x05\x02":
        sys.exit(0)
    t.sendall(b"\x01" + bytes([len(u)]) + u.encode() + bytes([len(p)]) + p.encode())
    if t.recv(2)[1] != 0:
        sys.exit(0)
    t.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")
    r = t.recv(262)
    if r[1] != 0 or r[3] != 1:
        sys.exit(0)
    bh, bp = socket.inet_ntoa(r[4:8]), struct.unpack(">H", r[8:10])[0]
    if bh == "0.0.0.0":
        bh = "127.0.0.1"
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.settimeout(4)
    hdr = b"\x00\x00\x00\x03" + bytes([len(host)]) + host.encode() + struct.pack(">H", port)
    for _ in range(3):
        s.sendto(hdr + b"ping", (bh, bp))
        try:
            d, _ = s.recvfrom(4096)
        except socket.timeout:
            continue
        atyp = d[3]
        off = 10 if atyp == 1 else (7 + d[4] if atyp == 3 else 22)
        print(d[off:].decode(errors="replace"))
        break
except Exception:
    pass
EOF

# ---- networks + containers ------------------------------------------------------
docker network create --internal --subnet 10.233.1.0/24 "$NET_HOME" >/dev/null
docker network create --internal --subnet 10.233.2.0/24 "$NET_ABROAD" >/dev/null
docker network create "$NET_PUB" >/dev/null

info "starting web, reality target, exit, relay, panel"
docker run -d --name "${NAME}-web" --network "$NET_ABROAD" --ip "$WEB_IP" --network-alias web \
	--network-alias site.e2e.test --network-alias ads.e2e.test --network-alias quiet.e2e.test --network-alias set.e2e.test \
	-v "$WORK:/e2e:ro" "$TOOL_IMAGE" python3 /e2e/web.py >/dev/null
docker run -d --name "${NAME}-reality" --network "$NET_ABROAD" --ip "$REALITY_IP" --network-alias reality.e2e.test \
	-v "$WORK:/e2e:ro" "$TOOL_IMAGE" sing-box run -c /e2e/tls.json >/dev/null
docker run -d --name "${NAME}-exit" --network "$NET_ABROAD" --ip "$EXIT_IP" \
	--privileged --cgroupns=host --tmpfs /run --tmpfs /run/lock "$EXIT_IMAGE" >/dev/null
docker run -d --name "${NAME}-far" --network "$NET_ABROAD" --ip "$FAR_IP" --network-alias far.e2e.test \
	--privileged --cgroupns=host --tmpfs /run --tmpfs /run/lock "$TARGET_IMAGE" >/dev/null
docker create --name "${NAME}-relay" --network "$NET_HOME" --ip "$RELAY_HOME_IP" \
	--privileged --cgroupns=host --tmpfs /run --tmpfs /run/lock "$TARGET_IMAGE" >/dev/null
docker network connect --ip "$RELAY_ABROAD_IP" "$NET_ABROAD" "${NAME}-relay"
docker start "${NAME}-relay" >/dev/null
docker create --name "${NAME}-ctrl" --network "$NET_PUB" -p "127.0.0.1:${PANEL_HOST_PORT}:8880" \
	-v "$WORK:/e2e:ro" "$CTRL_IMAGE" sh -c "
	mkdir -p /data/relay-bin /opt/sb && cp /e2e/${tarball} /data/relay-bin/ && cp /e2e/sing-box /opt/sb/ &&
	{ [ ! -f /e2e/libcronet.so ] || cp /e2e/libcronet.so /opt/sb/; } &&
	mkdir -p /etc/ssl/certs && cat /e2e/web.crt >>/etc/ssl/certs/ca-certificates.crt &&
	exec /e2e/switchyard -listen 0.0.0.0:8880 -data /data -sing-box /opt/sb/sing-box" >/dev/null
docker network connect --ip "$CTRL_IP" "$NET_HOME" "${NAME}-ctrl"
docker network connect --ip "$CTRL_ABROAD_IP" "$NET_ABROAD" "${NAME}-ctrl"
docker start "${NAME}-ctrl" >/dev/null

# ---- helpers --------------------------------------------------------------------
api() {
	local m="$1" p="$2" body="${3:-}"
	if [ -n "$body" ]; then
		docker exec "${NAME}-ctrl" curl -sS -m 90 -b /tmp/c -c /tmp/c -X "$m" -H 'Content-Type: application/json' \
			--data-binary "$body" "http://127.0.0.1:8880/api$p"
	else
		docker exec "${NAME}-ctrl" curl -sS -m 90 -b /tmp/c -c /tmp/c -X "$m" "http://127.0.0.1:8880/api$p"
	fi
}
api_code() {
	local m="$1" p="$2" body="${3:-}"
	if [ -n "$body" ]; then
		docker exec "${NAME}-ctrl" curl -sS -m 90 -o /dev/null -w '%{http_code}' -b /tmp/c -c /tmp/c -X "$m" \
			-H 'Content-Type: application/json' --data-binary "$body" "http://127.0.0.1:8880/api$p"
	else
		docker exec "${NAME}-ctrl" curl -sS -m 90 -o /dev/null -w '%{http_code}' -b /tmp/c -c /tmp/c -X "$m" "http://127.0.0.1:8880/api$p"
	fi
}
jqr() { docker exec -i "${NAME}-ctrl" jq -r "$@"; }
on() { docker exec "${NAME}-$1" sh -c "$2"; }
through() { docker exec "${NAME}-ctrl" curl -sS -m 12 -x "socks5h://${DEV_USER}:${DEV_PASS}@127.0.0.1:1080" "$1" 2>/dev/null || true; }
udp_through() { docker exec "${NAME}-ctrl" python3 /e2e/udp.py "$DEV_USER" "$DEV_PASS" web 9999 2>/dev/null || true; }
wait_job() {
	local id="$1" t="${2:-300}" j st _
	for _ in $(seq 1 $((t * 2))); do
		j="$(api GET "/servers/jobs/$id")"
		st="$(printf '%s' "$j" | jqr .job.status)"
		if [ "$st" != running ]; then
			printf '%s' "$j" >"$WORK/job-$id.json"
			printf '%s' "$j"
			return 0
		fi
		sleep 0.5
	done
	printf '%s' "$j"
	return 1
}
show_job() { printf '%s' "$1" | jqr '.job | "status=\(.status) code=\(.code) error=\(.error) hint=\(.hint)", (.steps[] | "  \(.id): \(.status) \(.message)")'; }
set_device() { # set_device REF
	api PUT "/devices/${DEV_ID}" "{\"name\":\"vm\",\"access\":\"socks5\",\"username\":\"${DEV_USER}\",\"password\":\"${DEV_PASS}\",\"defaultOutbound\":\"$1\"}" >/dev/null
}
deploy() { # deploy SERVER_ID [extra json fields] → job JSON
	local dj jid
	dj="$(api POST "/servers/$1/deploy" "{\"credentials\":{\"password\":\"${SSH_PW}\"},\"binarySource\":\"local\"${2:-}}")"
	jid="$(printf '%s' "$dj" | jqr .job.id)"
	if [ -z "$jid" ] || [ "$jid" = null ]; then
		printf '%s' "$dj" >&2
		return 1
	fi
	wait_job "$jid" 400
}

for _ in $(seq 1 60); do
	docker exec "${NAME}-ctrl" curl -fsS -m 2 "http://127.0.0.1:8880/api/auth/state" >/dev/null 2>&1 && break
	sleep 0.5
done
docker exec "${NAME}-ctrl" curl -fsS -m 2 "http://127.0.0.1:8880/api/auth/state" >/dev/null 2>&1 ||
	{ docker logs "${NAME}-ctrl" | tail -20; die "panel did not come up"; }
for c in exit relay far; do
	for _ in $(seq 1 60); do
		on "$c" 'systemctl is-active --quiet ssh' 2>/dev/null && break
		sleep 0.5
	done
done
if [ "$UFW" = 1 ]; then
	on exit 'ufw allow 22/tcp >/dev/null && ufw --force enable >/dev/null' || die "ufw enable failed on EXIT"
fi
SETUP_TOKEN="$(docker exec "${NAME}-ctrl" /e2e/switchyard setup-link -data /data -token-only)" || die "setup-link failed"
api POST /auth/setup "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\",\"token\":\"${SETUP_TOKEN}\"}" >/dev/null
api POST /auth/login "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\"}" >/dev/null
check "logged in" [ "$(api GET /auth/state | jqr .loggedIn)" = true ]
NAIVE="$(api GET /servers/catalog | jqr '.naiveAvailable')"
info "naive available on the panel: ${NAIVE}"
# Delay tests (deploy verify + POST /nodes/latency) need an https URL that
# exists here: WEB serves TLS on 443 with a cert the panel trusts. Direct
# DNS is Docker's resolver so direct rules can resolve the e2e names. Also the
# inline rule set used by the rules phase.
stj="$(api GET /settings | jqr '.settings | .latencyTestUrl = "https://web/" | .dnsDirect = "127.0.0.11" | .ruleSets = [{"name":"lab","label":"实验室","kind":"inline","rules":[{"domain":["set.e2e.test"]}]}] | tojson')"
check "settings: latency URL, DNS, inline rule set saved" [ "$(api PUT /settings "$stj" | jqr '[.settings.latencyTestUrl, .settings.dnsDirect, .settings.ruleSets[0].name] | join(",")')" = "https://web/,127.0.0.11,lab" ]

dev="$(api POST /devices '{"name":"vm","access":"socks5","defaultOutbound":"direct"}')"
DEV_ID="$(printf '%s' "$dev" | jqr .device.id)"
DEV_USER="$(printf '%s' "$dev" | jqr .device.username)"
DEV_PASS="$(printf '%s' "$dev" | jqr .device.password)"
check "device direct reaches WEB from CTRL's own address" [ "$(through "http://${WEB_IP}/")" = "$CTRL_ABROAD_IP" ]

# ---- 1. probe + create ----------------------------------------------------------
info "1. probe (ports + Reality target) and create EXIT with every protocol"
pr="$(api POST /servers/probe "{\"host\":\"${EXIT_IP}\",\"credentials\":{\"password\":\"${SSH_PW}\"},\"roleRelay\":false,\"ports\":[{\"port\":443,\"tcp\":true,\"udp\":true}],\"realityTargets\":[\"reality.e2e.test\"]}")"
FP="$(printf '%s' "$pr" | jqr .fingerprint)"
check "probe ok, no blockers" [ "$(printf '%s' "$pr" | jqr '[.ok, (.blockers|length)] | join(",")')" = "true,0" ]
check "probe: port 443 free (tcp+udp)" [ "$(printf '%s' "$pr" | jqr '.ports[0] | [.busyTcp, .busyUdp] | join(",")')" = "false,false" ]
check "probe: Reality target reachable from EXIT over TLS 1.3" [ "$(printf '%s' "$pr" | jqr '.reality[0].ok')" = true ]
[ "$(printf '%s' "$pr" | jqr .ok)" = true ] || printf '%s\n' "$pr"
INB='[
 {"catalogId":"vless-reality","port":443,"realityTarget":"reality.e2e.test"},
 {"catalogId":"hysteria2","port":443},
 {"catalogId":"ss2022"},
 {"catalogId":"tuic"},
 {"catalogId":"anytls"},
 {"catalogId":"anytls","security":"reality","realityTarget":"reality.e2e.test","name":"anytls-reality"},
 {"catalogId":"vless","security":"tls","transport":"ws"},
 {"catalogId":"vless","security":"tls","transport":"grpc"},
 {"catalogId":"vless","security":"tls","transport":"httpupgrade"},
 {"catalogId":"vless","security":"tls","transport":"http"},
 {"catalogId":"vless","security":"tls","transport":"tcp","flow":"xtls-rprx-vision"},
 {"catalogId":"vless","security":"none","transport":"tcp"},
 {"catalogId":"vmess","security":"none","transport":"tcp"},
 {"catalogId":"vmess","security":"tls","transport":"ws"},
 {"catalogId":"vmess","security":"tls","transport":"grpc"},
 {"catalogId":"trojan"},
 {"catalogId":"trojan","transport":"ws"},
 {"catalogId":"shadowsocks","method":"aes-256-gcm"},
 {"catalogId":"hysteria"},
 {"catalogId":"snell"},
 {"catalogId":"socks"},
 {"catalogId":"http"},
 {"catalogId":"https"},
 {"catalogId":"mixed"},
 {"catalogId":"shadowtls","handshakeSite":"reality.e2e.test"}'
if [ "$NAIVE" = true ]; then INB="${INB},{\"catalogId\":\"naive\"}"; fi
INB="${INB}]"
cr="$(api POST /servers "{\"name\":\"东京VPS\",\"host\":\"${EXIT_IP}\",\"hostKeyFingerprint\":\"${FP}\",\"roleRelay\":false,\"exitAllowPrivate\":true,\"inbounds\":${INB}}")"
EXIT_ID="$(printf '%s' "$cr" | jqr .server.id)"
if [ -z "$EXIT_ID" ] || [ "$EXIT_ID" = null ]; then printf '%s\n' "$cr"; die "server create failed"; fi
NIN="$(printf '%s' "$cr" | jqr '.server.inbounds | length')"
check "create: ${NIN} inbounds, pendingDeploy, no relay role" [ "$(printf '%s' "$cr" | jqr '[.server.pendingDeploy, .server.roleRelay] | join(",")')" = "true,false" ]
dup="$(api POST /servers "{\"host\":\"${EXIT_IP}\",\"hostKeyFingerprint\":\"${FP}\"}" | jqr .code)"
check "create: same host again → 409 server_exists (${dup})" [ "$dup" = server_exists ]

# ---- 2. deploy ------------------------------------------------------------------
info "2. deploy EXIT"
job="$(deploy "$EXIT_ID")" || true
check "deploy job succeeded" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
check "steps material + nodes done, verify done/warn" sh -c "printf '%s' '$(printf '%s' "$job" | jqr '[.job.steps[] | select(.id|IN("material","nodes","verify")) | .status] | join(",")')' | grep -Eq '^done,done,(done|warn)$'"
[ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ] || { show_job "$job"; docker logs "${NAME}-ctrl" 2>&1 | tail -30; }
sv="$(api GET "/servers/${EXIT_ID}")"
check "server ready, deployed (no pendingDeploy)" [ "$(printf '%s' "$sv" | jqr '[.server.status, .server.pendingDeploy] | join(",")')" = "ready,false" ]
check "one generated node per inbound (${NIN})" [ "$(printf '%s' "$sv" | jqr '[.server.inbounds[] | select(.nodeId != null)] | length')" = "$NIN" ]
printf '%s' "$sv" | jqr '.server.inbounds[] | "\(.key)\t\(.nodeId)\t\(.protocol)\t\(.port)"' >"$WORK/nodes.tsv"
node_of() { awk -F'\t' -v k="$1" '$1==k{print $2}' "$WORK/nodes.tsv"; }
# firewall: the ports Switchyard opened in ufw / recorded (port/proto lines)
ufw_ours() { on exit "ufw show added 2>/dev/null | grep switchyard-relay | awk '{print \$3}' | sort -u | tr '\n' ' '"; }
fw_record() { on exit 'cut -d" " -f2 /etc/switchyard-relay/firewall 2>/dev/null | sort -u | tr "\n" " "'; }
# shellcheck disable=SC2016 # jq variables
want_fw() { printf '%s' "$1" | jqr '[.server.inbounds[] | .port as $p | .l4[] | "\($p)/\(.)"] + (if .server.roleRelay then [.server.listenPort|tostring|(.+"/tcp", .+"/udp")] else [] end) | unique | sort | join(" ") + " "'; }
if [ "$UFW" = 1 ]; then
	check "firewall step: ufw opened the ports ($(printf '%s' "$job" | jqr '.job.steps[] | select(.id=="firewall") | .status'))" \
		[ "$(printf '%s' "$job" | jqr '.job.steps[] | select(.id=="firewall") | .status')" = "done" ]
	WANT_FW="$(want_fw "$sv")"
	check "ufw has exactly the inbound ports (tcp/udp per protocol)" [ "$(ufw_ours)" = "$WANT_FW" ]
	[ "$(ufw_ours)" = "$WANT_FW" ] || printf '    want: %s\n    got:  %s\n' "$WANT_FW" "$(ufw_ours)"
	check "firewall record matches ufw" [ "$(fw_record)" = "$WANT_FW" ]
fi

# ---- 3. traffic through every node --------------------------------------------------
info "3. a device through every generated node"
while IFS=$'\t' read -r key nid proto port; do
	[ "$proto" = shadowtls ] && continue
	set_device "node:${nid}"
	got="$(through http://web/)"
	check "TCP via ${key} (${proto}:${port}) exits at EXIT (WEB saw ${got:-nothing})" [ "$got" = "$EXIT_IP" ]
done <"$WORK/nodes.tsv"
for key in ss2022 hysteria2 tuic vless-reality; do
	set_device "node:$(node_of "$key")"
	got="$(udp_through)"
	check "UDP via ${key} exits at EXIT (${got:-no reply})" [ "$got" = "peer=${EXIT_IP}" ]
done
NIDS="$(awk -F'\t' '$3!="shadowtls"{print $2}' "$WORK/nodes.tsv" | paste -sd, -)"
lat="$(api POST /nodes/latency "{\"ids\":[${NIDS}]}")"
bad="$(printf '%s' "$lat" | jqr '[.results[] | select(.latencyMs <= 0) | .id] | join(",")')"
check "delay test passes for every generated node except shadowtls (failed: ${bad:-none})" [ -z "$bad" ]
[ -z "$bad" ] || printf '%s' "$lat" | jqr '.results[] | select(.latencyMs <= 0) | "    node \(.id): \(.error)"'
check "shadowtls inbound listening on EXIT" sh -c "docker exec ${NAME}-exit ss -Hltn 'sport = :$(awk -F'\t' '$1=="shadowtls"{print $4}' "$WORK/nodes.tsv")' | grep -q ."

# ---- 3b. rules v0.9 through proxy devices ----------------------------------------------
info "3b. rules: simple domain_suffix, 拦截, 静默丢弃, invert, logical, 我的规则集"
set_device direct
VR="$(node_of vless-reality)"
SS="$(node_of ss2022)"
# A third device carries one rule per condition type (never used for
# traffic): the compiled config must pass `sing-box check` and turn the
# sniff prelude on (protocol/client) while the other checks below still
# match by the requested domain.
d3="$(api POST /devices '{"name":"allfields","access":"socks5","defaultOutbound":"direct"}')"
D3_ID="$(printf '%s' "$d3" | jqr .device.id)"
ALL='{"rules":[
 {"match":{"domain":["a.example"],"domainSuffix":["example.org"],"domainKeyword":["kw"],"domainRegex":["^re\\.x$"],"ipCidr":["198.51.100.0/24"],
  "port":[443],"portRange":["8000:9000"],"sourceIpCidr":["10.9.0.0/16"],"sourcePort":[12345],"sourcePortRange":["1000:2000"],
  "network":"tcp","ipVersion":4,"protocol":["tls","quic","bittorrent"],"client":["chromium"]},"outbound":"block"},
 {"match":{"ipIsPrivate":true,"sourceIpIsPrivate":true},"outbound":"direct"},
 {"match":{"ruleSet":["lab"]},"outbound":"node:'"$SS"'"},
 {"match":{"invert":true,"logical":{"mode":"or","rules":[{"domainSuffix":["x.test"]},{"logical":{"mode":"and","rules":[{"port":[22]},{"network":"udp"},{"logical":{"mode":"or","rules":[{"ipVersion":6},{"sourcePort":[53]}]}}]}}]}},"outbound":"drop"},
 {"match":{"domainSuffix":["relay.test"]},"outbound":"relay:'"$EXIT_ID"'"}]}'
code="$(api_code PUT "/devices/${D3_ID}/rules" "$ALL")"
# relay:EXIT is invalid while EXIT has no relay role → 400 with the plain message
check "rule to a server without the relay role is refused (${code})" [ "$code" = 400 ]
ALL="$(printf '%s' "$ALL" | jqr 'del(.rules[4]) | tojson')"
ar="$(api PUT "/devices/${D3_ID}/rules" "$ALL")"
check "every condition type accepted and applied ($(printf '%s' "$ar" | jqr '.apply.status // .error'))" [ "$(printf '%s' "$ar" | jqr '.apply.status')" = applied ]
api GET /config/current | jqr .config >"$WORK/all-rules.json"
docker cp "$WORK/all-rules.json" "${NAME}-ctrl:/tmp/all-rules.json"
ck="$(docker exec "${NAME}-ctrl" /opt/sb/sing-box check -c /tmp/all-rules.json 2>&1)" && ckrc=0 || ckrc=$?
check "compiled config with every rule field passes sing-box check, no deprecation warning" sh -c "[ $ckrc = 0 ] && ! printf '%s' \"\$1\" | grep -qi deprecated" _ "$ck"
[ "$ckrc" = 0 ] || printf '%s\n' "$ck" | head -5
check "compiled: sniff without the IP-only condition, logical+invert wrapper, inline user-lab set, reject(drop)" [ "$(jqr '[
  ([.route.rules[] | select(.action=="sniff" and (has("ip_cidr")|not))] | length > 0),
  ([.route.rules[] | select(.type=="logical" and .mode=="and" and (.rules[1].invert==true) and (.rules[1].type=="logical"))] | length > 0),
  ([.route.rule_set[]? | select(.tag=="user-lab" and .type=="inline")] | length == 1),
  ([.route.rules[] | select(.action=="reject" and .method=="drop")] | length > 0)] | all' <"$WORK/all-rules.json")" = true ]
pc="$(api PUT "/devices/${D3_ID}/rules" '{"rules":[{"match":{"processName":["chrome"]},"outbound":"block"}]}')"
check "client-only condition (processName) → 400 with the explanation" sh -c "printf '%s' \"\$1\" | grep -q '进程名'" _ "$pc"

DR='{"rules":[
 {"match":{"domain":["ads.e2e.test"]},"outbound":"block"},
 {"match":{"domainKeyword":["quiet"]},"outbound":"drop"},
 {"match":{"logical":{"mode":"and","rules":[{"domainSuffix":["site.e2e.test"]},{"port":[80]}]}},"outbound":"node:'"$VR"'"},
 {"match":{"domainSuffix":["e2e.test","web"],"invert":true},"outbound":"block"}]}'
dr="$(api PUT "/devices/${DEV_ID}/rules" "$DR")"
check "device rules applied" [ "$(printf '%s' "$dr" | jqr '.apply.status')" = applied ]
gr="$(api PUT /rules/global '{"rules":[{"match":{"ruleSet":["lab"]},"outbound":"node:'"$SS"'"}]}')"
check "global rule with 我的规则集 applied" [ "$(printf '%s' "$gr" | jqr '.apply.status')" = applied ]
d2="$(api POST /devices '{"name":"other","access":"socks5","defaultOutbound":"direct"}')"
D2_ID="$(printf '%s' "$d2" | jqr .device.id)"
D2_USER="$(printf '%s' "$d2" | jqr .device.username)"
D2_PASS="$(printf '%s' "$d2" | jqr .device.password)"
through2() { docker exec "${NAME}-ctrl" curl -sS -m 12 -x "socks5h://${D2_USER}:${D2_PASS}@127.0.0.1:1080" "$1" 2>/dev/null || true; }
timed() { # timed URL → "<seconds> <body>"
	local t0 b
	t0="$(date +%s)"
	b="$(docker exec "${NAME}-ctrl" curl -sS -m 5 -x "socks5h://${DEV_USER}:${DEV_PASS}@127.0.0.1:1080" "$1" 2>/dev/null || true)"
	echo "$(($(date +%s) - t0)) ${b}"
}
check "domain_suffix (in a logical and) → node: site.e2e.test exits at EXIT" [ "$(through http://site.e2e.test/)" = "$EXIT_IP" ]
check "https://web/ matches no device rule → direct" [ "$(docker exec "${NAME}-ctrl" curl -sSk -m 12 -x "socks5h://${DEV_USER}:${DEV_PASS}@127.0.0.1:1080" https://web/ 2>/dev/null)" = "$CTRL_ABROAD_IP" ]
ads="$(timed http://ads.e2e.test/)"
# shellcheck disable=SC2016 # expanded by the inner sh
check "拦截: ads.e2e.test refused at once (${ads})" sh -c '[ "$1" = "${1%% *} " ] && [ "${1%% *}" -le 2 ]' _ "$ads"
quiet="$(timed http://quiet.e2e.test/)"
check "静默丢弃: quiet.e2e.test gets no answer (${quiet})" [ "$quiet" = "${quiet%% *} " ]
check "invert: an IP literal (not e2e.test/web) is blocked" [ -z "$(through "http://${WEB_IP}/")" ]
check "invert: web (in the list) falls through to the device default (direct)" [ "$(through http://web/)" = "$CTRL_ABROAD_IP" ]
check "global 我的规则集: set.e2e.test → ss2022 node → EXIT" [ "$(through http://set.e2e.test/)" = "$EXIT_IP" ]
check "other device: global rule set applies to it too" [ "$(through2 http://set.e2e.test/)" = "$EXIT_IP" ]
check "other device: unaffected by device 1's rules (site → direct)" [ "$(through2 http://site.e2e.test/)" = "$CTRL_ABROAD_IP" ]
check "other device: unaffected by device 1's inverted block (IP literal → direct)" [ "$(through2 "http://${WEB_IP}/")" = "$CTRL_ABROAD_IP" ]
check "other device: ads not blocked for it" [ "$(through2 http://ads.e2e.test/)" = "$CTRL_ABROAD_IP" ]
ex="$(api POST "/devices/${DEV_ID}/explain" '{"target":"quiet.e2e.test"}')"
check "rule tester: quiet.e2e.test → drop ($(printf '%s' "$ex" | jqr -c '.effective // .outbound // .' | head -c 120))" sh -c "printf '%s' \"\$1\" | grep -q '\"drop\"'" _ "$ex"
rs="$(api GET /settings | jqr '.settings | .ruleSets = [] | tojson')"
rsr="$(api PUT /settings "$rs")"
check "deleting a rule set still in use → 409 rule_set_in_use" [ "$(printf '%s' "$rsr" | jqr .code)" = rule_set_in_use ]
api PUT "/devices/${DEV_ID}/rules" '{"rules":[]}' >/dev/null
api PUT /rules/global '{"rules":[]}' >/dev/null
api DELETE "/devices/${D2_ID}" >/dev/null
api DELETE "/devices/${D3_ID}" >/dev/null

# ---- 4. remote layout -------------------------------------------------------------------
info "4. remote checks"
check "unit has CAP_NET_BIND_SERVICE (port 443)" sh -c "docker exec ${NAME}-exit grep -q '^AmbientCapabilities=CAP_NET_BIND_SERVICE' /etc/systemd/system/switchyard-relay.service"
check "sing-box runs as sy-relay" [ "$(on exit 'ps -o user= -C sing-box' | tr -d ' ' | sort -u)" = sy-relay ]
check "config.json 640 root:sy-relay" [ "$(on exit 'stat -c "%a %U:%G" /etc/switchyard-relay/config.json')" = "640 root:sy-relay" ]
check "listening on 443/tcp and 443/udp" sh -c "docker exec ${NAME}-exit ss -Hltn 'sport = :443' | grep -q . && docker exec ${NAME}-exit ss -Hlun 'sport = :443' | grep -q ."
cfg_sha="$(on exit 'sha256sum /etc/switchyard-relay/config.json' | cut -d' ' -f1)"
ids_before="$(api GET /nodes | jqr "[.nodes[] | select(.serverId==${EXIT_ID}) | .id] | sort | join(\",\")")"

# ---- 5. redeploy --------------------------------------------------------------------------
info "5. idempotent redeploy"
job="$(deploy "$EXIT_ID")" || true
check "redeploy succeeded, binary skipped" [ "$(printf '%s' "$job" | jqr '[.job.status, (.job.steps[] | select(.id=="binary") | .status)] | join(",")')" = "succeeded,skipped" ]
check "config.json byte-identical" [ "$(on exit 'sha256sum /etc/switchyard-relay/config.json' | cut -d' ' -f1)" = "$cfg_sha" ]
check "generated node ids unchanged" [ "$(api GET /nodes | jqr "[.nodes[] | select(.serverId==${EXIT_ID}) | .id] | sort | join(\",\")")" = "$ids_before" ]

# ---- 6. change protocols ----------------------------------------------------------------------
info "6. remove tuic, add a second ss2022"
TUIC_PORT="$(awk -F'\t' '$1=="tuic"{print $4}' "$WORK/nodes.tsv")"
TUIC_NODE="$(node_of tuic)"
newin="$(printf '%s' "$sv" | jqr '[.server.inbounds[] | select(.key != "tuic") | del(.nodeId, .nodeName, .lastDelayMs, .l4, .label, .realityPublicKey, .certNotAfter)] + [{"catalogId":"ss2022"}] | tojson')"
pu="$(api PUT "/servers/${EXIT_ID}" "{\"inbounds\":${newin}}")"
check "PUT: pendingDeploy" [ "$(printf '%s' "$pu" | jqr .server.pendingDeploy)" = true ]
[ "$(printf '%s' "$pu" | jqr .server.pendingDeploy)" = true ] || printf '%s\n' "$pu" | head -c 600
job="$(deploy "$EXIT_ID")" || true
check "deploy after change succeeded" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
check "tuic node removed" [ "$(api GET /nodes | jqr "[.nodes[] | select(.id==${TUIC_NODE})] | length")" = 0 ]
check "tuic port ${TUIC_PORT}/udp closed on EXIT" sh -c "! docker exec ${NAME}-exit ss -Hlun 'sport = :${TUIC_PORT}' | grep -q ."
if [ "$UFW" = 1 ]; then
	sv6="$(api GET "/servers/${EXIT_ID}")"
	WANT_FW="$(want_fw "$sv6")"
	check "ufw: tuic ${TUIC_PORT}/udp removed, ss2022-2 ports added (exact set)" [ "$(ufw_ours)" = "$WANT_FW" ]
	[ "$(ufw_ours)" = "$WANT_FW" ] || printf '    want: %s\n    got:  %s\n' "$WANT_FW" "$(ufw_ours)"
	check "firewall record no longer lists ${TUIC_PORT}/udp" sh -c "! printf '%s' '$(fw_record)' | grep -q '${TUIC_PORT}/udp'"
fi
check "second ss2022 node generated" [ "$(api GET /nodes | jqr "[.nodes[] | select(.serverId==${EXIT_ID} and .serverInbound==\"ss2022-2\")] | length")" = 1 ]
sv="$(api GET "/servers/${EXIT_ID}")"
printf '%s' "$sv" | jqr '.server.inbounds[] | "\(.key)\t\(.nodeId)\t\(.protocol)\t\(.port)"' >"$WORK/nodes.tsv"

# ---- 7. coexistence ---------------------------------------------------------------------------
info "7. relay role on EXIT as well"
api PUT "/servers/${EXIT_ID}" '{"roleRelay":true}' >/dev/null
job="$(deploy "$EXIT_ID")" || true
check "deploy with relay role succeeded" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
check "ss-in is the first inbound" [ "$(on exit 'cat /etc/switchyard-relay/config.json' | jqr '.inbounds[0].tag')" = ss-in ]
set_device "node:$(node_of vless-reality)"
check "vless-reality node still works" [ "$(through http://web/)" = "$EXIT_IP" ]
if [ "$UFW" = 1 ]; then
	sv7="$(api GET "/servers/${EXIT_ID}")"
	check "ufw: relay port $(printf '%s' "$sv7" | jqr .server.listenPort) opened as well" [ "$(ufw_ours)" = "$(want_fw "$sv7")" ]
fi
set_device "relay:${EXIT_ID}"
check "EXIT used as relay:N exit works" [ "$(through http://web/)" = "$EXIT_IP" ]
set_device direct

# ---- 8. 中转 + 出口 ------------------------------------------------------------------------------
info "8. 中转 + 出口: CTRL → RELAY → EXIT"
pr="$(api POST /servers/probe "{\"host\":\"${RELAY_HOME_IP}\",\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
RFP="$(printf '%s' "$pr" | jqr .fingerprint)"
rc="$(api POST /servers "{\"name\":\"入口\",\"host\":\"${RELAY_HOME_IP}\",\"hostKeyFingerprint\":\"${RFP}\",\"roleRelay\":true,\"listenPort\":0}")"
RELAY_ID="$(printf '%s' "$rc" | jqr .server.id)"
job="$(deploy "$RELAY_ID")" || true
check "relay deploy succeeded" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
[ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ] || show_job "$job"
docker network disconnect "$NET_ABROAD" "${NAME}-ctrl"
set_device "node:$(node_of vless-reality)"
check "without the abroad network CTRL cannot reach EXIT directly" [ -z "$(through http://web/)" ]
pv="$(api PUT "/servers/${EXIT_ID}" "{\"viaRelayId\":${RELAY_ID}}")"
check "PUT viaRelayId: no redeploy needed" [ "$(printf '%s' "$pv" | jqr '[.server.viaRelayId, .apply.status] | join(",")')" = "${RELAY_ID},applied" ]
cur="$(api GET /config/current | jqr .config)"
check "generated nodes detour relay-${RELAY_ID}" [ "$(printf '%s' "$cur" | jqr "[.outbounds[] | select(.tag==\"node-$(node_of vless-reality)\") | .detour] | .[0]")" = "relay-${RELAY_ID}" ]
for key in vless-reality hysteria2 ss2022; do
	set_device "node:$(node_of "$key")"
	got="$(through http://web/)"
	check "via RELAY: ${key} still exits at EXIT (${got:-nothing})" [ "$got" = "$EXIT_IP" ]
done
set_device "node:$(node_of vless-reality)"
on relay 'systemctl stop switchyard-relay'
check "traffic really traverses RELAY: relay stopped → node unreachable" [ -z "$(through http://web/)" ]
on relay 'systemctl start switchyard-relay'
for _ in $(seq 1 30); do [ -n "$(through http://web/)" ] && break; sleep 1; done
check "relay started again → node works (WEB sees EXIT)" [ "$(through http://web/)" = "$EXIT_IP" ]
topo="$(api GET /topology)"
check "topology: relay lists the chained generated node" [ "$(printf '%s' "$topo" | jqr "[.relays[] | select(.id==${RELAY_ID}) | .nodeIds | index($(node_of vless-reality)) != null] | .[0]")" = true ]
[ "$(printf '%s' "$topo" | jqr "[.relays[] | select(.id==${RELAY_ID}) | .nodeIds | index($(node_of vless-reality)) != null] | .[0]")" = true ] ||
	printf '%s' "$topo" | jqr -c '.relays' | head -c 1500

# ---- 8b. 连接方式 ----------------------------------------------------------------------------------
info "8b. 连接方式: FAR only resolves and answers at RELAY"
NATP='[{"public":30443,"local":30443},{"public":30444,"local":30444}]'
far_probe() { api POST /servers/probe "{\"host\":\"far.e2e.test\",\"credentials\":{\"password\":\"${1}\"},\"roleRelay\":false,\"ports\":[{\"port\":30443,\"tcp\":true,\"udp\":true}]${2:-}}"; }
# the containers share the host keys of the image
on far 'rm -f /etc/ssh/ssh_host_*key* && ssh-keygen -A >/dev/null && systemctl restart ssh'
check "FAR directly: ssh_dns" [ "$(far_probe "$SSH_PW" | jqr .code)" = ssh_dns ]
got="$(api POST /servers/probe "{\"host\":\"far.e2e.test\",\"credentials\":{\"password\":\"x\"},\"sshViaId\":${RELAY_ID}}" | jqr '.problems | join(",")')"
check "RELAY without saved credentials is refused (${got})" grep -q '没有保存 SSH 凭据' <<<"$got"
api PUT "/servers/${RELAY_ID}" "{\"saveCredentials\":true,\"credentials\":{\"password\":\"${SSH_PW}\"}}" >/dev/null
VIA=",\"sshViaId\":${RELAY_ID}"
pr="$(far_probe "$SSH_PW" "$VIA")"
FFP="$(printf '%s' "$pr" | jqr .fingerprint)"
check "FAR through RELAY: probe ok" [ "$(printf '%s' "$pr" | jqr .ok)" = true ]
[ "$(printf '%s' "$pr" | jqr .ok)" = true ] || printf '%s\n' "$pr"
# shellcheck disable=SC2016 # $k is expanded on the other machine
fps() { on "$1" 'for k in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$k"; done' | awk '{print $2}'; }
check "the fingerprint is FAR's own" grep -qxF -- "$FFP" <<<"$(fps far)"
check "and none of RELAY's" [ -z "$(fps relay | grep -xF -- "$FFP")" ]
check "wrong password for FAR: ssh_auth" [ "$(far_probe nope "$VIA" | jqr .code)" = ssh_auth ]
for x in "far.e2e.test:2222 ssh_refused" "nowhere.e2e.test:22 ssh_dns" "10.233.2.199:22 ssh_timeout"; do
	hp="${x% *}"
	pj="$(api POST /servers/probe "{\"host\":\"${hp%:*}\",\"sshPort\":${hp#*:},\"credentials\":{\"password\":\"x\"}${VIA}}")"
	check "${hp} through RELAY: ${x#* } ($(printf '%s' "$pj" | jqr .error))" [ "$(printf '%s' "$pj" | jqr .code)" = "${x#* }" ]
done
on relay "echo 'AllowTcpForwarding no' >/etc/ssh/sshd_config.d/00-e2e.conf && systemctl restart ssh"
pj="$(far_probe "$SSH_PW" "$VIA")"
check "RELAY forbids forwarding: ssh_via ($(printf '%s' "$pj" | jqr .error))" [ "$(printf '%s' "$pj" | jqr .code)" = ssh_via ]
on relay "rm /etc/ssh/sshd_config.d/00-e2e.conf && systemctl restart ssh"
cr="$(api POST /servers "{\"name\":\"NAT\",\"host\":\"far.e2e.test\",\"hostKeyFingerprint\":\"${FFP}\",\"roleRelay\":false,\"exitAllowPrivate\":true,\"natPorts\":${NATP},\"viaRelayId\":${RELAY_ID}${VIA},\"inbounds\":[{\"catalogId\":\"vless-reality\",\"realityTarget\":\"reality.e2e.test\"},{\"catalogId\":\"hysteria2\"}]}")"
FAR_ID="$(printf '%s' "$cr" | jqr .server.id)"
[ "$FAR_ID" != null ] || printf '%s\n' "$cr"
job="$(deploy "$FAR_ID")" || true
check "FAR deployed through RELAY" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
[ "$(printf '%s' "$job" | jqr '[.job.status, (.job.steps[] | select(.id=="verify") | .status)] | join(",")')" = succeeded,done ] || show_job "$job"
for id in $(api GET "/servers/${FAR_ID}" | jqr '.server.inbounds[].nodeId'); do
	set_device "node:${id}"
	got="$(through http://web/)"
	check "node ${id} of FAR exits at FAR (${got:-nothing})" [ "$got" = "$FAR_IP" ]
done
set_device direct
code="$(api_code DELETE "/servers/${RELAY_ID}?detach=1")"
check "RELAY cannot be deleted while FAR needs it (${code})" [ "$code" = 409 ]
uj="$(api POST "/servers/${FAR_ID}/uninstall" "{\"credentials\":{\"password\":\"${SSH_PW}\"},\"removeRecord\":true}")"
check "FAR uninstalled through RELAY" [ "$(wait_job "$(printf '%s' "$uj" | jqr .job.id)" 120 | jqr .job.status)" = succeeded ]
for _ in $(seq 1 10); do
	left="$(on relay "ss -Htn state established '( sport = :22 )' | wc -l" | tr -d ' ')"
	[ "$left" = 0 ] && break
	sleep 1
done
check "no SSH connection to RELAY stays open (${left})" [ "$left" = 0 ]
docker network connect --ip "$CTRL_ABROAD_IP" "$NET_ABROAD" "${NAME}-ctrl"

# ---- 8c. 订阅中转 ----------------------------------------------------------------------------------
info "8c. 订阅中转: PHONE → RELAY → EXIT with the subscription"
docker run -d --name "${NAME}-phone" --network "$NET_HOME" -v "$WORK:/e2e:ro" "$TOOL_IMAGE" sleep infinity >/dev/null
api PUT "/servers/${EXIT_ID}" "{\"saveCredentials\":true,\"credentials\":{\"password\":\"${SSH_PW}\"}}" >/dev/null
PROF_ID="$(api POST /rule-profiles '{"name":"e2e","inheritGlobal":false,"finalTarget":"proxy","rules":[],"groups":[]}' | jqr .id)"
sub="$(api POST /subscribers "{\"name\":\"phone\",\"ruleProfileId\":${PROF_ID},\"allServers\":true}")"
SUB_ID="$(printf '%s' "$sub" | jqr .id)"
SUB_TOKEN="$(printf '%s' "$sub" | jqr .token)"
servers_ready() {
	for _ in $(seq 1 90); do
		sleep 2
		[ "$(api GET /servers | jqr '[.servers[] | select(.activeJobId != null or .pendingDeploy)] | length')" = 0 ] && return 0
	done
	return 1
}
check "EXIT and RELAY were redeployed by themselves" servers_ready
check "nothing is missing for the subscription" [ "$(api GET "/subscribers/${SUB_ID}" | jqr '.viaPending | length')" = 0 ]
on web 'mkdir -p /tmp/srv && head -c 5000000 /dev/zero >/tmp/srv/b && cd /tmp/srv && nohup python3 -m http.server 8000 >/dev/null 2>&1 &'
fetch_sub() { on phone "curl -fsS -m 20 http://${CTRL_IP}:8881/sub/${SUB_TOKEN}/$1"; }
via_phone() { on phone "curl -sS -m 25 -x socks5h://127.0.0.1:7890 $*" 2>/dev/null || true; }
phone_check() { # phone_check CLIENT NODE...
	local client="$1" n
	shift
	for n in "$@"; do
		on phone "curl -fsS -X PUT -d '{\"name\":\"${n}\"}' http://127.0.0.1:9090/proxies/%E8%8A%82%E7%82%B9%E9%80%89%E6%8B%A9"
		check "${client}: ${n} exits at EXIT" [ "$(via_phone http://web/)" = "$EXIT_IP" ]
		check "${client}: ${n} carries 5 MB" [ "$(via_phone "-o /dev/null -w '%{size_download}' http://${WEB_IP}:8000/b")" = 5000000 ]
	done
}
# the TUN inbound needs the privileges of a real device
fetch_sub singbox | jqr '.inbounds |= map(select(.type != "tun")) | del(.route.auto_detect_interface)
	| .experimental.clash_api.external_controller = "127.0.0.1:9090" | tojson' >"$WORK/phone.json"
docker exec -d "${NAME}-phone" sh -c 'mkdir -p /tmp/p && cd /tmp/p && exec /e2e/sing-box run -c /e2e/phone.json'
sleep 3
phone_check sing-box "东京VPS · VLESS Reality" "东京VPS · Hysteria2"
on phone 'pkill sing-box' || true
if [ -n "${MIHOMO_BIN:-}" ]; then
	cp "$MIHOMO_BIN" "$WORK/mihomo" && chmod 0755 "$WORK/mihomo"
	{ echo 'external-controller: 127.0.0.1:9090' && fetch_sub clash; } >"$WORK/phone.yaml"
	docker exec -d "${NAME}-phone" sh -c 'mkdir -p /tmp/m && cp /e2e/phone.yaml /tmp/m/config.yaml && exec /e2e/mihomo -d /tmp/m'
	sleep 4
	phone_check mihomo "东京VPS · VLESS Reality" "东京VPS · Hysteria2"
	on phone 'pkill mihomo' || true
else
	info "MIHOMO_BIN not set: no Clash client"
fi
# 转发端口: what Shadowrocket / Quantumult X / links get, run as a sing-box client
nfwd="$(on relay 'cat /etc/switchyard-relay/config.json' | jqr '[.inbounds[] | select(.type == "direct" and (.tag | startswith("fwd-")))] | length')"
check "RELAY has 转发端口 (${nfwd})" [ "${nfwd:-0}" -gt 0 ]
check "Quantumult X dials RELAY" grep -q "${RELAY_HOME_IP}:" <<<"$(fetch_sub quanx)"
check "no node is direct for Quantumult X" [ "$(api GET "/subscribers/${SUB_ID}" | jqr '[(.viaFwdPending | length), (.viaFwdNoPort | length), (.viaFwdReady > 0)] | map(tostring) | join(",")')" = "0,0,true" ]
links="$(fetch_sub links)"
# shellcheck disable=SC2016 # $t is a jq variable
parsed="$(api POST /nodes/parse "$(jqr -n --arg t "$links" '{text: $t} | tojson')")"
# shellcheck disable=SC2016 # $o, $a, $b are jq variables
printf '%s' "$parsed" | jqr --arg a "东京VPS · VLESS Reality" --arg b "东京VPS · Hysteria2" '
	[.nodes[] | select(.name == $a or .name == $b) | .outbound + {tag: .name}] as $o
	| {log: {level: "warn"}, inbounds: [{type: "mixed", listen: "127.0.0.1", listen_port: 7890}],
		outbounds: ([{type: "selector", tag: "节点选择", outbounds: [$o[].tag]}] + $o),
		experimental: {clash_api: {external_controller: "127.0.0.1:9090"}}} | tojson' >"$WORK/fwd.json"
check "the links dial RELAY, not EXIT" [ "$(jqr '[.outbounds[] | select(.server) | .server] | unique | join(",")' <"$WORK/fwd.json")" = "$RELAY_HOME_IP" ]
docker exec -d "${NAME}-phone" sh -c 'mkdir -p /tmp/f && cd /tmp/f && exec /e2e/sing-box run -c /e2e/fwd.json'
sleep 3
phone_check "links via 转发端口" "东京VPS · VLESS Reality" "东京VPS · Hysteria2"
on phone 'pkill sing-box' || true
jqr '{inbounds, outbounds: [.outbounds[] | select(.tag | startswith("中转"))]} | tojson' <"$WORK/phone.json" >"$WORK/hop.json"
docker exec -d "${NAME}-phone" /e2e/sing-box run -c /e2e/hop.json
sleep 2
check "the key of RELAY alone reaches nothing else" [ -z "$(via_phone http://web/)$(via_phone "http://${WEB_IP}/")$(via_phone "http://${CTRL_IP}:8880/")" ]
api PUT "/servers/${EXIT_ID}" '{"viaRelayId":0}' >/dev/null
check "EXIT without RELAY: deployed" servers_ready
check "and the keys are gone from RELAY" [ "$(on relay 'cat /etc/switchyard-relay/config.json' | jqr '[.inbounds[] | select(.tag == "sub-in")] | length')" = 0 ]
api PUT "/servers/${EXIT_ID}" "{\"viaRelayId\":${RELAY_ID}}" >/dev/null
servers_ready || true
api DELETE "/subscribers/${SUB_ID}" >/dev/null
check "subscriber deleted: deployed" servers_ready
jobs_of() { docker logs "${NAME}-ctrl" 2>&1 | grep -c 'subscribers: auto redeploy' || true; }
JOBS="$(jobs_of)"
sleep 15
check "and nothing is deployed again and again" [ "$(jobs_of)" = "$JOBS" ]

# ---- 9. secrets ----------------------------------------------------------------------------------
info "9. secrets never in logs or job JSON"
on exit 'cat /etc/switchyard-relay/config.json' | jqr '[.. | objects | (.password?, .uuid?, .private_key?, .key?, .psk?, .auth_str?) | strings | select(length >= 12)] | unique | .[]' >"$WORK/secrets.txt"
on exit 'cat /etc/switchyard-relay/config.json' | jqr '[.. | objects | .short_id? | arrays | .[]] | .[]' >>"$WORK/secrets.txt"
check "collected secrets ($(wc -l <"$WORK/secrets.txt" | tr -d ' '))" [ "$(wc -l <"$WORK/secrets.txt" | tr -d ' ')" -ge 20 ]
docker logs "${NAME}-ctrl" >"$WORK/ctrl.log" 2>&1
api GET /servers >"$WORK/servers.json"
leak=0
while IFS= read -r sec; do
	[ -n "$sec" ] || continue
	line="$(printf '%s' "$sec" | head -n 1)"
	if grep -qF -- "$line" "$WORK/ctrl.log" "$WORK/servers.json" "$WORK"/job-*.json; then leak=1; echo "    leaked: ${line:0:6}…"; fi
done <"$WORK/secrets.txt"
check "no secret in the panel log, GET /servers or $(find "$WORK" -maxdepth 1 -name 'job-*.json' | wc -l | tr -d ' ') job JSONs" [ "$leak" = 0 ]

# ---- 10. uninstall -----------------------------------------------------------------------------------
info "10. uninstall + remove record"
set_device "node:$(node_of ss2022)"
UNINST="{\"credentials\":{\"password\":\"${SSH_PW}\"},\"removeRecord\":true}"
code="$(api_code POST "/servers/${EXIT_ID}/uninstall" "$UNINST")"
check "uninstall+removeRecord refused while a device uses a node (${code})" [ "$code" = 409 ]
set_device direct
uj="$(api POST "/servers/${EXIT_ID}/uninstall" "{\"credentials\":{\"password\":\"${SSH_PW}\"},\"removeRecord\":true}")"
ujob="$(wait_job "$(printf '%s' "$uj" | jqr .job.id)" 120)" || true
check "uninstall succeeded" [ "$(printf '%s' "$ujob" | jqr .job.status)" = succeeded ]
[ "$(printf '%s' "$ujob" | jqr .job.status)" = succeeded ] || { printf '%s\n' "$uj"; show_job "$ujob"; }
check "unit gone" sh -c "! docker exec ${NAME}-exit test -e /etc/systemd/system/switchyard-relay.service"
check "user sy-relay gone" sh -c "! docker exec ${NAME}-exit id sy-relay >/dev/null 2>&1"
check "files gone" sh -c "! docker exec ${NAME}-exit test -e /opt/switchyard-relay -o -e /etc/switchyard-relay"
if [ "$UFW" = 1 ]; then
	check "ufw: every rule Switchyard added is removed (left: $(ufw_ours))" [ -z "$(ufw_ours | tr -d ' ')" ]
	check "ufw still active and still allows SSH" sh -c "docker exec ${NAME}-exit ufw status | grep -q 'Status: active' && docker exec ${NAME}-exit ufw status | grep -q '^22/tcp'"
fi
check "generated nodes gone" [ "$(api GET /nodes | jqr "[.nodes[] | select(.serverId==${EXIT_ID})] | length")" = 0 ]
check "server record gone (404)" [ "$(api_code GET "/servers/${EXIT_ID}")" = 404 ]

echo
printf 'server e2e: \033[32m%d passed\033[0m, \033[31m%d failed\033[0m\n' "$PASS" "$FAIL"
[ "$FAIL" = 0 ]
