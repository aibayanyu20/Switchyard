#!/bin/sh
# Container entrypoint: fix ownership of the data volume, then drop to the
# unprivileged "switchyard" user (uid/gid 10001) and run the given command.
# Set SWITCHYARD_RUN_AS_ROOT=1 to skip the privilege drop (e.g. to bind ports
# below 1024 with network_mode: host). SWITCHYARD_GATEWAY=1 (旁路由 mode) also
# keeps root: su-exec drops capabilities, and the sing-box child needs
# CAP_NET_ADMIN for the tun interface and nftables.
set -eu

DATA_DIR="${SWITCHYARD_DATA_DIR:-/data}"

if [ "$(id -u)" = "0" ] && [ "${SWITCHYARD_RUN_AS_ROOT:-0}" != "1" ] && [ "${SWITCHYARD_GATEWAY:-0}" != "1" ]; then
	mkdir -p "$DATA_DIR"
	# Only touch files that are not ours yet (cheap on every restart).
	find "$DATA_DIR" \( ! -user switchyard -o ! -group switchyard \) -exec chown switchyard:switchyard {} + 2>/dev/null || true
	chmod 0700 "$DATA_DIR" 2>/dev/null || true
	exec su-exec switchyard:switchyard "$@"
fi
exec "$@"
