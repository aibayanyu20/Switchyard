#!/usr/bin/env bash
# End-to-end test of 中转机 (relay) mode (v0.7) in Docker.
#
#   scripts/e2e-relay.sh            # from the repo root; needs docker + go
#
# Topology (all networks --internal except the panel's publish bridge):
#
#   sy-relay-e2e-home    10.232.1.0/24   CTRL .30 (switchyard)   RELAY .20
#   sy-relay-e2e-abroad  10.232.2.0/24   RELAY .20   UPSTREAM .10 ("upstream")   WEB .40 ("web")
#   sy-relay-e2e-pub     (bridge)        CTRL only, for -p 127.0.0.1:56890:8880
#
# CTRL cannot resolve or reach "upstream" (a socks5 node with user u/p), so a
# device using that node fails until the node goes through the relay. The
# relay is a systemd Debian container reachable over SSH (root/rootpw); the
# panel deploys sing-box on it with the API exactly as the UI does, and the
# test checks:
#   - probe (fingerprint, os, systemd, no blockers), create, deploy job
#   - remote layout: unit active, config 0640 root:sy-relay, runs as sy-relay
#   - suggest job finishes with an item for the node
#   - batch setRelay → the device reaches WEB; UPSTREAM sees the relay's IP
#   - idempotent redeploy keeps the relay config (key) byte-identical
#   - no SSH password / relay key in the panel log or any job JSON
#   - DELETE refused while nodes use it; uninstall removes unit, user and
#     port; the chain breaks (no silent direct fallback); DELETE ?detach=1
#
# Everything it creates (containers, networks, temp dir) is removed on exit;
# images are kept (E2E_RMI=1 removes the ones this script built).
# Environment:
#   SING_BOX_CACHE   directory with sing-box-<ver>-linux-<arch>.tar.gz
#                    (default: download from GitHub; always sha256-checked
#                    against the Makefile pin)
#   GITHUB_MIRROR    prefix for the GitHub download (e.g. https://ghfast.top/)
#   E2E_KEEP=1       keep containers / networks for debugging
#   E2E_RMI=1        also remove the test images built by this script
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NAME="sy-relay-e2e"
NET_HOME="${NAME}-home"
NET_ABROAD="${NAME}-abroad"
NET_PUB="${NAME}-pub"
CTRL_IP="10.232.1.30"
RELAY_HOME_IP="10.232.1.20"
RELAY_ABROAD_IP="10.232.2.20"
UP_IP="10.232.2.10"
WEB_IP="10.232.2.40"
PANEL_HOST_PORT=56890
CTRL_IMAGE="switchyard-e2e-gw:1"
RELAY_IMAGE="sy-relay-target-systemd:1"
TOOL_IMAGE="sy5proto:latest" # sing-box + python3 (UPSTREAM, WEB)
ADMIN_PW="e2e-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
SSH_PW="rootpw"
SING_BOX_VERSION="$(sed -n 's/^SING_BOX_VERSION ?= //p' "$ROOT/Makefile")"
BUILT_IMAGES=()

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
		docker rm -f "${NAME}-ctrl" "${NAME}-relay" "${NAME}-up" "${NAME}-web" >/dev/null 2>&1 || true
		for n in "$NET_HOME" "$NET_ABROAD" "$NET_PUB"; do docker network rm "$n" >/dev/null 2>&1 || true; done
		if [ "${E2E_RMI:-0}" = 1 ]; then
			for i in "${BUILT_IMAGES[@]:-}"; do if [ -n "$i" ]; then docker rmi "$i" >/dev/null 2>&1 || true; fi; done
		fi
		[ -n "$WORK" ] && rm -rf -- "$WORK"
	else
		echo "E2E_KEEP=1: containers / networks kept; work dir ${WORK}"
	fi
	exit "$rc"
}
trap cleanup EXIT

command -v docker >/dev/null || die "docker not found"
command -v go >/dev/null || die "go not found"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/sy-relay-e2e.XXXXXX")"
chmod 0755 "$WORK"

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
chmod 0644 "$WORK/$tarball"

# WEB: answers with the TCP peer address (who connected to it).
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
    except OSError:
        pass
    finally:
        c.close()
srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("0.0.0.0", 80))
srv.listen(64)
while True:
    conn, peer = srv.accept()
    threading.Thread(target=handle, args=(conn, peer), daemon=True).start()
EOF

# UPSTREAM: the socks5 node (user u/p) that only the relay can reach.
cat >"$WORK/up.json" <<'EOF'
{"log":{"level":"info","timestamp":true},
 "inbounds":[{"type":"socks","tag":"socks-in","listen":"::","listen_port":1080,"users":[{"username":"u","password":"p"}]}],
 "outbounds":[{"type":"direct","tag":"direct"}]}
EOF

# ---- images -------------------------------------------------------------------
if ! docker image inspect "$CTRL_IMAGE" >/dev/null 2>&1; then
	info "building ${CTRL_IMAGE}"
	docker build -q -t "$CTRL_IMAGE" - >/dev/null <<'EOF'
FROM debian:12-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      ca-certificates curl iproute2 iptables nftables dnsmasq python3-minimal dnsutils jq procps \
 && rm -rf /var/lib/apt/lists/*
EOF
	BUILT_IMAGES+=("$CTRL_IMAGE")
fi
if ! docker image inspect "$RELAY_IMAGE" >/dev/null 2>&1; then
	info "building ${RELAY_IMAGE} (Debian 12 + systemd + sshd)"
	docker build -q -t "$RELAY_IMAGE" - >/dev/null <<'EOF'
FROM debian:12
ENV DEBIAN_FRONTEND=noninteractive container=docker
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends systemd systemd-sysv dbus openssh-server sudo iproute2 procps ca-certificates curl && rm -rf /var/lib/apt/lists/* && systemctl enable ssh && systemctl mask systemd-logind.service getty.target console-getty.service systemd-udevd.service && useradd -m -s /bin/bash deploy && echo 'deploy:deploypw' | chpasswd && usermod -aG sudo deploy && echo 'root:rootpw' | chpasswd && sed -i 's/^#\?PermitRootLogin.*/PermitRootLogin yes/; s/^#\?PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
EOF
	BUILT_IMAGES+=("$RELAY_IMAGE")
fi
docker image inspect "$TOOL_IMAGE" >/dev/null 2>&1 || {
	info "building ${TOOL_IMAGE} substitute (debian:12 + python3 + pinned sing-box)"
	docker build -q -t "$TOOL_IMAGE" -f - "$WORK" >/dev/null <<'EOF'
FROM debian:12
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends python3 curl ca-certificates && rm -rf /var/lib/apt/lists/*
COPY sing-box /usr/local/bin/sing-box
EOF
	BUILT_IMAGES+=("$TOOL_IMAGE")
}

# ---- networks + containers ------------------------------------------------------
docker network create --internal --subnet 10.232.1.0/24 "$NET_HOME" >/dev/null
docker network create --internal --subnet 10.232.2.0/24 "$NET_ABROAD" >/dev/null
docker network create "$NET_PUB" >/dev/null

info "starting web, upstream node, relay target, panel"
docker run -d --name "${NAME}-web" --network "$NET_ABROAD" --ip "$WEB_IP" --network-alias web \
	-v "$WORK:/e2e:ro" "$TOOL_IMAGE" python3 /e2e/web.py >/dev/null
docker run -d --name "${NAME}-up" --network "$NET_ABROAD" --ip "$UP_IP" --network-alias upstream \
	-v "$WORK:/e2e:ro" "$TOOL_IMAGE" sing-box run -c /e2e/up.json >/dev/null
docker create --name "${NAME}-relay" --network "$NET_HOME" --ip "$RELAY_HOME_IP" \
	--privileged --cgroupns=host --tmpfs /run --tmpfs /run/lock "$RELAY_IMAGE" >/dev/null
docker network connect --ip "$RELAY_ABROAD_IP" "$NET_ABROAD" "${NAME}-relay"
docker start "${NAME}-relay" >/dev/null
# The panel: published port needs a non-internal bridge; created on it, then
# joined to the internal home network.
docker create --name "${NAME}-ctrl" --network "$NET_PUB" -p "127.0.0.1:${PANEL_HOST_PORT}:8880" \
	-v "$WORK:/e2e:ro" "$CTRL_IMAGE" sh -c "
	mkdir -p /data/relay-bin && cp /e2e/${tarball} /data/relay-bin/ &&
	exec /e2e/switchyard -listen 0.0.0.0:8880 -data /data -sing-box /e2e/sing-box" >/dev/null
docker network connect --ip "$CTRL_IP" "$NET_HOME" "${NAME}-ctrl"
docker start "${NAME}-ctrl" >/dev/null

# ---- helpers --------------------------------------------------------------------
api() { # api METHOD PATH [JSON]
	local m="$1" p="$2" body="${3:-}"
	if [ -n "$body" ]; then
		docker exec "${NAME}-ctrl" curl -sS -m 60 -b /tmp/c -c /tmp/c -X "$m" -H 'Content-Type: application/json' \
			--data-binary "$body" "http://127.0.0.1:8880/api$p"
	else
		docker exec "${NAME}-ctrl" curl -sS -m 60 -b /tmp/c -c /tmp/c -X "$m" "http://127.0.0.1:8880/api$p"
	fi
}
api_code() { # api_code METHOD PATH → HTTP status
	docker exec "${NAME}-ctrl" curl -sS -m 60 -o /dev/null -w '%{http_code}' -b /tmp/c -c /tmp/c -X "$1" "http://127.0.0.1:8880/api$2"
}
jqr() { docker exec -i "${NAME}-ctrl" jq -r "$@"; }
relay_exec() { docker exec "${NAME}-relay" sh -c "$1"; }
# through_device URL → body ("" on failure)
through_device() {
	docker exec "${NAME}-ctrl" curl -sS -m 10 -x "socks5h://${DEV_USER}:${DEV_PASS}@127.0.0.1:1080" "$1" 2>/dev/null || true
}
wait_job() { # wait_job JOB_ID [timeout_s] → prints the final job JSON
	local id="$1" t="${2:-240}" j st _
	for _ in $(seq 1 $((t * 2))); do
		j="$(api GET "/relays/jobs/$id")"
		st="$(printf '%s' "$j" | jqr .job.status)"
		if [ "$st" != running ]; then
			printf '%s' "$j" >"$WORK/job-$id.json" # scanned for secrets in step 8
			printf '%s' "$j"
			return 0
		fi
		sleep 0.5
	done
	printf '%s' "$j"
	return 1
}
show_job() { printf '%s' "$1" | jqr '.job | "status=\(.status) code=\(.code) error=\(.error)", (.steps[] | "  \(.id): \(.status) \(.message)")'; }

for _ in $(seq 1 60); do
	docker exec "${NAME}-ctrl" curl -fsS -m 2 "http://127.0.0.1:8880/api/auth/state" >/dev/null 2>&1 && break
	sleep 0.5
done
docker exec "${NAME}-ctrl" curl -fsS -m 2 "http://127.0.0.1:8880/api/auth/state" >/dev/null 2>&1 ||
	{ docker logs "${NAME}-ctrl" | tail -20; die "panel did not come up"; }
for _ in $(seq 1 60); do
	relay_exec 'systemctl is-active --quiet ssh' 2>/dev/null && break
	sleep 0.5
done
check "published panel answers on 127.0.0.1:${PANEL_HOST_PORT}" sh -c "curl -fsS -m 5 http://127.0.0.1:${PANEL_HOST_PORT}/api/auth/state >/dev/null"
# First-run setup always needs the setup-link token (even from loopback).
check "non-local state says needsToken" sh -c "curl -fsS -m 5 http://127.0.0.1:${PANEL_HOST_PORT}/api/auth/state | grep -q '\"needsToken\":true'"
check "non-local setup without a token: 403 token_invalid" sh -c "curl -sS -m 5 -o - -w ' %{http_code}' -X POST -H 'Content-Type: application/json' -d '{\"username\":\"x-admin\",\"password\":\"${ADMIN_PW}\"}' http://127.0.0.1:${PANEL_HOST_PORT}/api/auth/setup | tr -d '\n' | grep -q 'token_invalid.* 403$'"
check "loopback setup without a token: 403" sh -c "docker exec '${NAME}-ctrl' curl -sS -m 5 -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{\"password\":\"${ADMIN_PW}\"}' http://127.0.0.1:8880/api/auth/setup | grep -qx 403"
SETUP_TOKEN="$(docker exec "${NAME}-ctrl" /e2e/switchyard setup-link -data /data -token-only)" || die "setup-link failed"
api POST /auth/setup "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\",\"token\":\"${SETUP_TOKEN}\"}" >/dev/null
api POST /auth/login "{\"username\":\"e2e-admin\",\"password\":\"${ADMIN_PW}\"}" >/dev/null
check "logged in as e2e-admin" [ "$(api GET /auth/state | jqr '[.loggedIn, .username] | join(",")')" = "true,e2e-admin" ]

# ---- 1. node + device, no relay: unreachable --------------------------------------
info "1. socks5 node behind the relay, device using it (no relay yet)"
node_id="$(api POST /nodes '{"name":"HK-socks","source":"e2e","outbound":{"type":"socks","server":"upstream","server_port":1080,"version":"5","username":"u","password":"p"}}' | jqr .node.id)"
if [ -z "$node_id" ] || [ "$node_id" = null ]; then die "node create failed"; fi
dev="$(api POST /devices "{\"name\":\"vm\",\"access\":\"socks5\",\"defaultOutbound\":\"node:${node_id}\"}")"
DEV_USER="$(printf '%s' "$dev" | jqr .device.username)"
DEV_PASS="$(printf '%s' "$dev" | jqr .device.password)"
check "CTRL itself cannot reach UPSTREAM" sh -c "! docker exec ${NAME}-ctrl curl -s -m 3 -o /dev/null http://${UP_IP}:1080/"
check "device → node without relay fails" [ -z "$(through_device http://web/)" ]

# ---- 2. probe ---------------------------------------------------------------------
info "2. connection check (probe)"
pr="$(api POST /relays/probe "{\"host\":\"${RELAY_HOME_IP}\",\"sshPort\":22,\"sshUser\":\"root\",\"authType\":\"password\",\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
FP="$(printf '%s' "$pr" | jqr .fingerprint)"
check "probe ok" [ "$(printf '%s' "$pr" | jqr .ok)" = true ]
check "probe fingerprint SHA256:…" sh -c "printf '%s' '$FP' | grep -Eq '^SHA256:[A-Za-z0-9+/]{43}$'"
check "probe os debian, systemd, root" [ "$(printf '%s' "$pr" | jqr '[.system.os, .system.systemd, .system.privilege] | join(",")')" = "debian,true,root" ]
check "probe: no blockers" [ "$(printf '%s' "$pr" | jqr '.blockers | length')" = 0 ]
check "probe: untrusted on first contact" [ "$(printf '%s' "$pr" | jqr .trusted)" = false ]
[ "$(printf '%s' "$pr" | jqr .ok)" = true ] || printf '%s\n' "$pr"
sp="$(api POST /relays/probe "{\"host\":\"${RELAY_HOME_IP}\",\"sshUser\":\"deploy\",\"credentials\":{\"password\":\"deploypw\"}}")"
check "probe as a sudo user (password reused for sudo)" [ "$(printf '%s' "$sp" | jqr '[.ok, .system.privilege] | join(",")')" = "true,sudo-password" ]
sw="$(api POST /relays/probe "{\"host\":\"${RELAY_HOME_IP}\",\"sshUser\":\"deploy\",\"credentials\":{\"password\":\"deploypw\",\"sudoPassword\":\"not-it\"}}")"
check "probe with a wrong sudo password: sudo_wrong" [ "$(printf '%s' "$sw" | jqr .code)" = sudo_wrong ]
bad="$(api POST /relays/probe "{\"host\":\"${RELAY_HOME_IP}\",\"credentials\":{\"password\":\"wrong-pw\"}}")"
check "probe with a wrong password: ssh_auth" [ "$(printf '%s' "$bad" | jqr .code)" = ssh_auth ]
mm="$(api POST /relays/probe "{\"host\":\"${RELAY_HOME_IP}\",\"hostKeyFingerprint\":\"SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\",\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
check "probe with a wrong fingerprint: host_key_mismatch" [ "$(printf '%s' "$mm" | jqr '[.code, .fingerprint == "'"$FP"'"] | join(",")')" = "host_key_mismatch,true" ]

# ---- 3. create + deploy -------------------------------------------------------------
info "3. create relay + deploy (binarySource local, cached tarball)"
cr="$(api POST /relays "{\"name\":\"e2e-relay\",\"host\":\"${RELAY_HOME_IP}\",\"hostKeyFingerprint\":\"${FP}\",\"listenPort\":0}")"
relay_id="$(printf '%s' "$cr" | jqr .relay.id)"
if [ -z "$relay_id" ] || [ "$relay_id" = null ]; then printf '%s\n' "$cr"; die "relay create failed"; fi
port="$(printf '%s' "$cr" | jqr .relay.listenPort)"
check "create: random port 20000-60000 (${port})" sh -c "[ '$port' -ge 20000 ] && [ '$port' -le 60000 ]"
check "create: response has no key/credentials" sh -c "! printf '%s' '$cr' | grep -Eq '\"(key|psk|credentials)\"'"
dj="$(api POST "/relays/${relay_id}/deploy" "{\"credentials\":{\"password\":\"${SSH_PW}\"},\"binarySource\":\"local\"}")"
job_id="$(printf '%s' "$dj" | jqr .job.id)"
if [ -z "$job_id" ] || [ "$job_id" = null ]; then printf '%s\n' "$dj"; die "deploy did not start"; fi
busy="$(api POST "/relays/${relay_id}/deploy" "{\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
check "second deploy while running: relay_busy" [ "$(printf '%s' "$busy" | jqr .code)" = relay_busy ]
job="$(wait_job "$job_id" 300)" || true
check "deploy job succeeded" [ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ]
check "deploy steps connect..service done" [ "$(printf '%s' "$job" | jqr '[.job.steps[] | select(.id|IN("connect","binary","upload","config","service")) | .status] | join(",")')" = "done,done,done,done,done" ]
check "deploy verify step done or warn (relay has no internet)" sh -c "printf '%s' '$(printf '%s' "$job" | jqr '.job.steps[] | select(.id=="verify") | .status')' | grep -Eq '^(done|warn)$'"
check "deploy result tcpOk" [ "$(printf '%s' "$job" | jqr .job.result.tcpOk)" = true ]
[ "$(printf '%s' "$job" | jqr .job.status)" = succeeded ] || { show_job "$job"; docker logs "${NAME}-ctrl" 2>&1 | tail -20; }
rv="$(api GET "/relays/${relay_id}")"
check "relay status ready, version ${SING_BOX_VERSION}" [ "$(printf '%s' "$rv" | jqr '[.relay.status, .relay.singBoxVersion] | join(",")')" = "ready,${SING_BOX_VERSION}" ]
port="$(printf '%s' "$rv" | jqr .relay.listenPort)"

# ---- 4. remote layout ---------------------------------------------------------------
info "4. remote checks"
check "switchyard-relay active" [ "$(relay_exec 'systemctl is-active switchyard-relay' 2>/dev/null)" = active ]
check "config.json 640 root:sy-relay" [ "$(relay_exec 'stat -c "%a %U:%G" /etc/switchyard-relay/config.json')" = "640 root:sy-relay" ]
check "sing-box runs as sy-relay" [ "$(relay_exec 'ps -o user= -C sing-box' | tr -d ' ' | sort -u)" = sy-relay ]
check "listening on ${port}" sh -c "docker exec ${NAME}-relay ss -Hltn 'sport = :${port}' | grep -q ."
check "owner marker written" sh -c "docker exec ${NAME}-relay grep -Eq '^[0-9a-f]+:${relay_id}$' /etc/switchyard-relay/owner"
PSK="$(relay_exec 'cat /etc/switchyard-relay/config.json' | jqr '.inbounds[0].password')"
check "relay key is 16 bytes base64" [ "$(printf '%s' "$PSK" | base64 -d 2>/dev/null | wc -c | tr -d ' ')" = 16 ]
cfg_sha="$(relay_exec 'sha256sum /etc/switchyard-relay/config.json' | cut -d' ' -f1)"

# ---- 5. suggest -------------------------------------------------------------------
info "5. suggest (which nodes need the relay)"
sj="$(api POST "/relays/${relay_id}/suggest" "{\"nodeIds\":[${node_id}]}")"
sjob="$(wait_job "$(printf '%s' "$sj" | jqr .job.id)" 120)" || true
check "suggest job succeeded" [ "$(printf '%s' "$sjob" | jqr .job.status)" = succeeded ]
check "suggest has an item for the node" [ "$(printf '%s' "$sjob" | jqr ".job.result.items[] | select(.nodeId==${node_id}) | .name")" = HK-socks ]
check "suggest: direct fails (CTRL cannot reach upstream)" [ "$(printf '%s' "$sjob" | jqr ".job.result.items[0].direct.ok")" = false ]

# ---- 6. chain through the relay -------------------------------------------------------
info "6. batch setRelay → device traffic goes CTRL → relay → upstream → web"
br="$(api POST /nodes/batch "{\"ids\":[${node_id}],\"action\":\"setRelay\",\"relayId\":${relay_id}}")"
check "batch setRelay done + applied" [ "$(printf '%s' "$br" | jqr '[(.done|length), .apply.status] | join(",")')" = "1,applied" ]
got="$(through_device http://web/)"
check "device reaches WEB through the chain (WEB saw ${got:-nothing})" [ "$got" = "$UP_IP" ]
check "UPSTREAM saw the relay's address ${RELAY_ABROAD_IP}" sh -c "docker logs ${NAME}-up 2>&1 | grep -q 'connection from ${RELAY_ABROAD_IP}'"
cur="$(api GET /config/current | jqr .config)"
check "compiled node has detour relay-${relay_id} and no domain_resolver" [ "$(printf '%s' "$cur" | jqr "[.outbounds[] | select(.tag==\"node-${node_id}\") | (.detour == \"relay-${relay_id}\" and (has(\"domain_resolver\")|not))] | .[0]")" = true ]
check "config/current redacts the relay key" [ "$(printf '%s' "$cur" | jqr ".outbounds[] | select(.tag==\"relay-${relay_id}\") | .password")" = '***' ]
topo="$(api GET /topology)"
check "topology lists the relay with the chained node" [ "$(printf '%s' "$topo" | jqr ".relays[0].nodeIds | index(${node_id}) != null")" = true ]

# ---- 7. redeploy -----------------------------------------------------------------------
info "7. idempotent redeploy"
rj="$(api POST "/relays/${relay_id}/deploy" "{\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
rjob="$(wait_job "$(printf '%s' "$rj" | jqr .job.id)" 300)" || true
check "redeploy succeeded" [ "$(printf '%s' "$rjob" | jqr .job.status)" = succeeded ]
check "redeploy skipped the binary (installed.sha256 matches)" [ "$(printf '%s' "$rjob" | jqr '.job.steps[] | select(.id=="binary") | .status')" = skipped ]
[ "$(printf '%s' "$rjob" | jqr .job.status)" = succeeded ] || show_job "$rjob"
check "relay config byte-identical after redeploy (same key + port)" [ "$(relay_exec 'sha256sum /etc/switchyard-relay/config.json' | cut -d' ' -f1)" = "$cfg_sha" ]
check "chain still works after redeploy" [ "$(through_device http://web/)" = "$UP_IP" ]

# ---- 8. no secrets leaked ----------------------------------------------------------------
info "8. secrets never in logs or job JSON"
docker logs "${NAME}-ctrl" >"$WORK/ctrl.log" 2>&1
check "panel log has no SSH password" sh -c "! grep -q '${SSH_PW}' '$WORK/ctrl.log'"
check "panel log has no relay key" sh -c "! grep -qF -- '${PSK}' '$WORK/ctrl.log'"
leak=0 njobs=0
for f in "$WORK"/job-*.json; do
	[ -f "$f" ] || continue
	njobs=$((njobs + 1))
	if grep -q "$SSH_PW" "$f" || grep -qF -- "$PSK" "$f"; then leak=1; fi
done
check "no job JSON contains the SSH password or relay key (${njobs} jobs)" sh -c "[ $leak = 0 ] && [ $njobs -ge 3 ]"
check "GET /relays has no key" sh -c "! docker exec ${NAME}-ctrl curl -s -b /tmp/c http://127.0.0.1:8880/api/relays | grep -qF -- '${PSK}'"

# ---- 9. delete / uninstall -------------------------------------------------------------------
info "9. delete refused, uninstall, detach"
del="$(api DELETE "/relays/${relay_id}")"
check "DELETE while a node uses it → relay_in_use" [ "$(printf '%s' "$del" | jqr .code)" = relay_in_use ]
check "DELETE status 409" [ "$(api_code DELETE "/relays/${relay_id}")" = 409 ]
uj="$(api POST "/relays/${relay_id}/uninstall" "{\"credentials\":{\"password\":\"${SSH_PW}\"}}")"
ujob="$(wait_job "$(printf '%s' "$uj" | jqr .job.id)" 120)" || true
check "uninstall succeeded" [ "$(printf '%s' "$ujob" | jqr .job.status)" = succeeded ]
[ "$(printf '%s' "$ujob" | jqr .job.status)" = succeeded ] || show_job "$ujob"
check "unit gone" sh -c "! docker exec ${NAME}-relay test -e /etc/systemd/system/switchyard-relay.service"
check "user sy-relay gone" sh -c "! docker exec ${NAME}-relay id sy-relay >/dev/null 2>&1"
check "files gone" sh -c "! docker exec ${NAME}-relay test -e /opt/switchyard-relay -o -e /etc/switchyard-relay"
check "port ${port} free" sh -c "! docker exec ${NAME}-relay ss -Hltn 'sport = :${port}' | grep -q ."
check "relay status new after uninstall" [ "$(api GET "/relays/${relay_id}" | jqr .relay.status)" = new ]
check "chain broken, no silent direct fallback" [ -z "$(through_device http://web/)" ]
dd="$(api DELETE "/relays/${relay_id}?detach=1")"
check "DELETE ?detach=1 → detached the node" [ "$(printf '%s' "$dd" | jqr '.detached | join(",")')" = "$node_id" ]
check "node relayId is null" [ "$(api GET /nodes | jqr ".nodes[] | select(.id==${node_id}) | .relayId")" = null ]
check "relay record gone (404)" [ "$(api_code GET "/relays/${relay_id}")" = 404 ]

echo
printf 'relay e2e: \033[32m%d passed\033[0m, \033[31m%d failed\033[0m\n' "$PASS" "$FAIL"
[ "$FAIL" = 0 ]
