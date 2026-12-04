#!/usr/bin/env bash
# Switchyard one-click installer.
#
#   curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash
#   curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --port 8880
#
# Run with --help for all options. Every option also has an environment
# variable (SWITCHYARD_*), see usage() below. Note that sudo drops the caller's
# environment: use "curl … | sudo -E bash" or "curl … | sudo SWITCHYARD_PORT=9000 bash".
set -euo pipefail

REPO_HOST="https://git.lingyu.org.cn"
REPO_PATH="yanyu/proxy-router"
SERVICE_NAME="switchyard"
SERVICE_USER="switchyard"
UNIT_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
# "sudo switchyard setup-link / admin-password" (only created when the path
# is free or already our symlink).
BIN_LINK="/usr/local/bin/switchyard"
# 旁路由 (gateway mode, --gateway): kernel forwarding + FORWARD accept rules
# for the sing-box tun interface (fixed name, see internal/model).
SYSCTL_FILE="/etc/sysctl.d/99-switchyard.conf"
TUN_IFACE="sy-tun0"
FORWARD_HELPER_NAME="gateway-forward.sh"
# Non-secret settings of the last install, used by --upgrade / re-runs
# (also when installed with --no-service, where there is no unit to read).
CONF_FILE="/etc/switchyard/install.conf"
# 面板一键升级: the service (unprivileged, ProtectSystem=strict) writes
# ${DATA_DIR}/upgrade/request; the .path unit then runs
# "install.sh --upgrade-from-panel" as root (systemd installs only).
UPGRADE_UNIT="${SERVICE_NAME}-upgrade"
UPGRADE_PATH_FILE="/etc/systemd/system/${UPGRADE_UNIT}.path"
UPGRADE_SERVICE_FILE="/etc/systemd/system/${UPGRADE_UNIT}.service"
UPGRADE_LOCK="/run/${UPGRADE_UNIT}.lock"
PANEL_TAG_RE='^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.]+)?$'
RELEASES_API="${SWITCHYARD_RELEASES_API:-https://git.lingyu.org.cn/api/v1/repos/yanyu/proxy-router/releases}"
SING_BOX_VERSION="${SING_BOX_VERSION:-1.14.6}"
DEFAULT_PROXY_PORT=1080
# sha256 of the official sing-box ${SING_BOX_VERSION} release assets (GitHub
# release digests), checked when sing-box is fetched from GitHub / a mirror.
# Overriding SING_BOX_VERSION requires SING_BOX_SHA256 for this machine's arch.
SING_BOX_SHA256_amd64="273e16c1c7881bee94d71e2e38f5bbb5e14971995fd8dd4e145394bf6d23311b"
SING_BOX_SHA256_arm64="7c38264607307de3d2d715f231833b329d84720da4cfd820400ff7ec7ca0d5ea"
SING_BOX_SHA256="${SING_BOX_SHA256:-}"

# ---- options (flag > env > default) ----------------------------------------
VERSION="${SWITCHYARD_VERSION:-}"
PORT="${SWITCHYARD_PORT:-}"
SUB_PORT="${SWITCHYARD_SUB_PORT:-}"
INSTALL_DIR="${SWITCHYARD_DIR:-}"
DATA_DIR="${SWITCHYARD_DATA:-}"
PASSWORD="${SWITCHYARD_PASSWORD:-}"
USERNAME="${SWITCHYARD_USERNAME:-}"
PASSWORD_FILE="${SWITCHYARD_PASSWORD_FILE:-}"
LISTEN="${SWITCHYARD_LISTEN:-}"
BASE_URL="${SWITCHYARD_BASE_URL:-${REPO_HOST}/${REPO_PATH}/releases/download}"
GITHUB_MIRROR="${SWITCHYARD_GITHUB_MIRROR:-}"
NO_SERVICE="${SWITCHYARD_NO_SERVICE:-}" # empty = reuse install.conf, else 0
FORCE_DATA="${SWITCHYARD_FORCE_DATA:-0}"
ACTION="install" # install | upgrade | uninstall | panel-upgrade
PURGE=0
ASSUME_YES="${SWITCHYARD_YES:-0}"
GATEWAY="${SWITCHYARD_GATEWAY:-}" # empty = reuse install.conf, else 0

# ---- logging -----------------------------------------------------------------
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
	C_RESET=$'\033[0m'
	C_BOLD=$'\033[1m'
	C_RED=$'\033[31m'
	C_GREEN=$'\033[32m'
	C_YELLOW=$'\033[33m'
	C_BLUE=$'\033[34m'
else
	C_RESET="" C_BOLD="" C_RED="" C_GREEN="" C_YELLOW="" C_BLUE=""
fi

info() { printf '%s==>%s %s\n' "$C_BLUE" "$C_RESET" "$*"; }
ok() { printf '%s ok%s %s\n' "$C_GREEN" "$C_RESET" "$*"; }
warn() { printf '%s警告%s %s\n' "$C_YELLOW" "$C_RESET" "$*" >&2; }
die() {
	printf '%s错误%s %s\n' "$C_RED" "$C_RESET" "$*" >&2
	if [ -n "$PANEL_ERR_FILE" ]; then
		printf '%s' "$*" >"$PANEL_ERR_FILE" || true
	fi
	# in a $(…) subshell the main shell reports it (cleanup reads PANEL_ERR_FILE)
	if [ "${BASH_SUBSHELL:-0}" = 0 ]; then
		panel_finish failed "$*"
	fi
	exit 1
}

# ---- 面板一键升级 status (--upgrade-from-panel) ---------------------------------
# Set by panel_upgrade(); empty for every other run. PANEL_ERR_FILE (root-only
# mktemp) keeps the last die message.
PANEL_DIR="" PANEL_FROM="" PANEL_TO="" PANEL_FINAL=0 PANEL_TEE_PID="" PANEL_ERR_FILE=""

json_esc() {
	local v="$1"
	v="${v//\\/\\\\}"
	v="${v//\"/\\\"}"
	v="${v//$'\n'/ }"
	v="${v//$'\r'/}"
	v="${v//$'\t'/ }"
	printf '%s' "$v"
}

# panel_status STATE [ERROR] — write ${DATA_DIR}/upgrade/status.json. Written
# as the service user (tmp + rename): root never writes into the directory
# the service controls.
panel_status() {
	[ -n "$PANEL_DIR" ] || return 0
	# shellcheck disable=SC2016 # $1 is expanded by the inner sh
	printf '{"state":"%s","from":"%s","to":"%s","error":"%s","at":"%s"}\n' "$1" \
		"$(json_esc "$PANEL_FROM")" "$(json_esc "$PANEL_TO")" "$(json_esc "${2:-}")" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" |
		run_as_service_user sh -c 'cat >"$1.tmp" && mv -f "$1.tmp" "$1"' _ "${PANEL_DIR}/status.json" ||
		printf '警告 无法写入 %s/status.json\n' "$PANEL_DIR" >&2
}

# panel_finish STATE [ERROR] — the final status of a panel upgrade (once):
# flush upgrade.log first so the panel sees the whole log with it.
panel_finish() {
	if [ -z "$PANEL_DIR" ] || [ "$PANEL_FINAL" != 0 ]; then
		return 0
	fi
	PANEL_FINAL=1
	if [ -n "$PANEL_TEE_PID" ]; then
		exec 1>&8 2>&8
		# after a handoff the tee is not a job of this shell: wait polls
		if ! wait "$PANEL_TEE_PID" 2>/dev/null; then
			local i=0
			while kill -0 "$PANEL_TEE_PID" 2>/dev/null && [ "$i" -lt 50 ]; do
				sleep 0.1
				i=$((i + 1))
			done
		fi
		PANEL_TEE_PID=""
	fi
	panel_status "$@"
}

usage() {
	cat <<EOF
Switchyard 一键安装脚本

用法:
  curl -fsSL ${REPO_HOST}/${REPO_PATH}/raw/branch/main/install.sh | sudo bash
  curl -fsSL ${REPO_HOST}/${REPO_PATH}/raw/branch/main/install.sh | sudo bash -s -- [选项]

选项（括号内为等价环境变量）:
  --version vX.Y.Z     安装指定版本，默认最新正式版        (SWITCHYARD_VERSION)
  --port N             管理面板端口，默认 8880              (SWITCHYARD_PORT)
  --listen ADDR        管理面板监听地址，默认 0.0.0.0       (SWITCHYARD_LISTEN)
  --sub-port N         订阅端口（只提供 /sub/），默认 8881，0 = 关闭 (SWITCHYARD_SUB_PORT)
  --dir DIR            程序目录，默认 /opt/switchyard       (SWITCHYARD_DIR)
  --data DIR           数据目录，默认 /var/lib/switchyard   (SWITCHYARD_DATA)
  --password PW        无人值守安装：直接设置管理员密码      (SWITCHYARD_PASSWORD)
                       不加时：装完终端里显示一个设置链接，用浏览器打开自己设置
                       已有数据时仅在显式指定时才会重置；命令行参数在 ps 中可见，
                       用 --password - 在终端里输入（不回显），或用 --password-file
  --password-file FILE 从文件第一行读取管理员密码           (SWITCHYARD_PASSWORD_FILE)
  --username NAME      和 --password 一起用：管理员用户名，默认 admin (SWITCHYARD_USERNAME)
  --base-url URL       发布包下载地址前缀（镜像 / 测试用）  (SWITCHYARD_BASE_URL)
                       实际下载 <URL>/<版本>/<文件名>
  --github-mirror URL  从 GitHub 兜底下载 sing-box 时的前缀 (SWITCHYARD_GITHUB_MIRROR)
                       例如 https://ghfast.top/
  --no-service         不安装 systemd 服务（容器 / 无 systemd 环境）(SWITCHYARD_NO_SERVICE=1)
                       会记住；之后要改回装服务用 --service
  --service            安装 systemd 服务（覆盖上次的 --no-service）(SWITCHYARD_NO_SERVICE=0)
  --gateway            准备旁路由模式（局域网设备只改网关/DNS 即可分流）(SWITCHYARD_GATEWAY=1)
                       开启 IP 转发（${SYSCTL_FILE}）、加载 tun 模块、放行 ${TUN_IFACE} 的
                       FORWARD 转发，并让服务可以使用 /dev/net/tun。会记住；撤销用 --no-gateway
                       装好后在面板「旁路由」里打开开关
  --no-gateway         撤销 --gateway 的系统改动                (SWITCHYARD_GATEWAY=0)
  --force-data         数据目录非空且没有 switchyard.db 时仍然使用它 (SWITCHYARD_FORCE_DATA=1)
  --upgrade            升级：保留数据和账号，沿用现有端口 / 目录
                       新版本没能启动时自动回滚到旧版本
  --upgrade-from-panel 面板「检查版本 → 立即升级」用的（由 ${SERVICE_NAME}-upgrade 服务调用，不用手动运行）
  --uninstall          卸载程序和服务，默认保留数据
  --purge              与 --uninstall 一起使用：同时删除数据目录和 switchyard 用户
  -y, --yes            不询问，直接执行                    (SWITCHYARD_YES=1)
  -h, --help           显示本帮助

注意: sudo 默认不传递环境变量，用环境变量时请写成
  curl … | sudo -E bash      或      curl … | sudo SWITCHYARD_PORT=9000 bash

代理端口（默认 ${DEFAULT_PROXY_PORT}）在管理面板「设置」中修改，安装脚本不改它。
EOF
}

need_arg() {
	if [ "$#" -lt 2 ] || [ -z "$2" ]; then
		die "选项 $1 需要一个参数"
	fi
}

# the arguments as given: an upgrade hands them on to the new package's
# installer (handoff_to_package)
ORIG_ARGS=("$@")

while [ "$#" -gt 0 ]; do
	case "$1" in
	--version) need_arg "$@"; VERSION="$2"; shift 2 ;;
	--version=*) VERSION="${1#*=}"; shift ;;
	--port) need_arg "$@"; PORT="$2"; shift 2 ;;
	--port=*) PORT="${1#*=}"; shift ;;
	--sub-port) need_arg "$@"; SUB_PORT="$2"; shift 2 ;;
	--sub-port=*) SUB_PORT="${1#*=}"; shift ;;
	--listen) need_arg "$@"; LISTEN="$2"; shift 2 ;;
	--listen=*) LISTEN="${1#*=}"; shift ;;
	--dir) need_arg "$@"; INSTALL_DIR="$2"; shift 2 ;;
	--dir=*) INSTALL_DIR="${1#*=}"; shift ;;
	--data) need_arg "$@"; DATA_DIR="$2"; shift 2 ;;
	--data=*) DATA_DIR="${1#*=}"; shift ;;
	--password) need_arg "$@"; PASSWORD="$2"; shift 2 ;;
	--password=*) PASSWORD="${1#*=}"; shift ;;
	--username) need_arg "$@"; USERNAME="$2"; shift 2 ;;
	--username=*) USERNAME="${1#*=}"; shift ;;
	--password-file) need_arg "$@"; PASSWORD_FILE="$2"; shift 2 ;;
	--password-file=*) PASSWORD_FILE="${1#*=}"; shift ;;
	--base-url) need_arg "$@"; BASE_URL="$2"; shift 2 ;;
	--base-url=*) BASE_URL="${1#*=}"; shift ;;
	--github-mirror) need_arg "$@"; GITHUB_MIRROR="$2"; shift 2 ;;
	--github-mirror=*) GITHUB_MIRROR="${1#*=}"; shift ;;
	--no-service) NO_SERVICE=1; shift ;;
	--service) NO_SERVICE=0; shift ;;
	--force-data) FORCE_DATA=1; shift ;;
	--gateway) GATEWAY=1; shift ;;
	--no-gateway) GATEWAY=0; shift ;;
	--upgrade) ACTION="upgrade"; shift ;;
	--upgrade-from-panel) ACTION="panel-upgrade"; shift ;;
	--uninstall) ACTION="uninstall"; shift ;;
	--purge) PURGE=1; shift ;;
	-y | --yes) ASSUME_YES=1; shift ;;
	-h | --help) usage; exit 0 ;;
	--proxy-port | --proxy-port=*)
		die "安装脚本不设置代理端口：请在管理面板「设置」中修改（默认 ${DEFAULT_PROXY_PORT}）" ;;
	*) usage >&2; die "未知选项: $1" ;;
	esac
done

if [ "$PURGE" = 1 ] && [ "$ACTION" != "uninstall" ]; then
	die "--purge 只能和 --uninstall 一起使用"
fi
case "$NO_SERVICE" in '') ;; 1 | true | yes) NO_SERVICE=1 ;; *) NO_SERVICE=0 ;; esac
case "$ASSUME_YES" in 1 | true | yes) ASSUME_YES=1 ;; *) ASSUME_YES=0 ;; esac
case "$FORCE_DATA" in 1 | true | yes) FORCE_DATA=1 ;; *) FORCE_DATA=0 ;; esac
case "$GATEWAY" in '') ;; 1 | true | yes) GATEWAY=1 ;; *) GATEWAY=0 ;; esac
GATEWAY_ARG="$GATEWAY" # as given (--gateway / --no-gateway / env); "" = not given
if [ -n "$PASSWORD" ] && [ -n "$PASSWORD_FILE" ]; then
	die "--password 和 --password-file 只能用一个"
fi
if [ -n "$USERNAME" ]; then
	if [ -z "$PASSWORD" ] && [ -z "$PASSWORD_FILE" ]; then
		warn "--username 需要和 --password 一起用，已忽略；打开设置链接时可以自己填用户名"
		USERNAME=""
	elif ! [[ "$USERNAME" =~ ^[A-Za-z0-9_-]{3,32}$ ]]; then
		die "用户名需要 3–32 位，只能用字母、数字、- 或 _"
	fi
fi

# Remember which values came from the user so --upgrade / re-runs can fall
# back to the values of the existing installation.
USER_SUB_PORT="$SUB_PORT" USER_PORT="$PORT" USER_LISTEN="$LISTEN" USER_DIR="$INSTALL_DIR" USER_DATA="$DATA_DIR"

# An upgrade started by an older installer continues here (handoff_to_package):
# the package is already downloaded and verified, a panel upgrade keeps its
# status / log channel (fds 1, 2, 8 and the lock on fd 9 are inherited).
HANDOFF_PKG="${SWITCHYARD_HANDOFF_PKG:-}"
HANDOFF_TMP="${SWITCHYARD_HANDOFF_TMP:-}"
HANDOFF_PANEL="${SWITCHYARD_HANDOFF_PANEL:-}"
HANDOFF_PANEL_FROM="${SWITCHYARD_HANDOFF_PANEL_FROM:-}"
HANDOFF_PANEL_ERR="${SWITCHYARD_HANDOFF_PANEL_ERR:-}"
HANDOFF_PANEL_TEE="${SWITCHYARD_HANDOFF_PANEL_TEE:-}"
unset SWITCHYARD_HANDOFF_PKG SWITCHYARD_HANDOFF_TMP SWITCHYARD_HANDOFF_PANEL \
	SWITCHYARD_HANDOFF_PANEL_FROM SWITCHYARD_HANDOFF_PANEL_ERR SWITCHYARD_HANDOFF_PANEL_TEE

# ---- helpers -----------------------------------------------------------------
TMP_DIR=""
cleanup() {
	local rc=$?
	if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
		rm -rf "$TMP_DIR"
	fi
	# a panel upgrade that stopped without die (set -e, or die in a subshell)
	if [ -n "$PANEL_ERR_FILE" ]; then
		local msg=""
		if [ "$rc" != 0 ]; then
			msg="$(cat "$PANEL_ERR_FILE" 2>/dev/null || true)"
			panel_finish failed "${msg:-升级意外中断（退出码 ${rc}），详见升级日志}"
		fi
		rm -f -- "$PANEL_ERR_FILE"
	fi
}
trap cleanup EXIT
# only an upgrade can be handed over
[ "$ACTION" = "upgrade" ] || HANDOFF_PKG=""
if [ -n "$HANDOFF_PKG" ]; then
	# take over cleanup and the panel status first, so even the check below
	# reports to the panel and removes the package
	TMP_DIR="$HANDOFF_TMP"
	if [ -n "$HANDOFF_PANEL" ]; then
		PANEL_DIR="$HANDOFF_PANEL" PANEL_FROM="$HANDOFF_PANEL_FROM"
		PANEL_ERR_FILE="$HANDOFF_PANEL_ERR" PANEL_TEE_PID="$HANDOFF_PANEL_TEE"
	fi
	[ -f "${HANDOFF_PKG}/switchyard" ] || die "交接的安装包不完整: ${HANDOFF_PKG}"
fi

have() { command -v "$1" >/dev/null 2>&1; }

# confirm "question" -> 0 for yes. Reads from /dev/tty because stdin is the
# script itself when run as "curl … | bash".
confirm() {
	[ "$ASSUME_YES" = 1 ] && return 0
	local answer=""
	if [ -r /dev/tty ] && { exec 3</dev/tty; } 2>/dev/null; then
		printf '%s [y/N] ' "$1" >/dev/tty
		read -r answer <&3 || answer=""
		exec 3<&-
	else
		die "需要确认但没有可用的终端：请加 -y"
	fi
	case "$answer" in y | Y | yes | YES) return 0 ;; *) return 1 ;; esac
}

# download URL DEST
download() {
	if have curl; then
		curl -fL --retry 3 --connect-timeout 20 -sS -o "$2" "$1"
	else
		wget -q --tries=3 --timeout=20 -O "$2" "$1"
	fi
}

# fetch URL -> stdout
fetch() {
	if have curl; then
		curl -fsSL --retry 2 --connect-timeout 15 "$1"
	else
		wget -qO- --tries=2 --timeout=15 "$1"
	fi
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) die "不支持的架构: $(uname -m)（仅支持 amd64 / arm64）" ;;
	esac
}

has_systemd() {
	have systemctl && [ -d /run/systemd/system ]
}

# conf_get KEY — value from $CONF_FILE (KEY=value lines, never sourced).
conf_get() {
	[ -f "$CONF_FILE" ] || return 0
	sed -n "s/^$1=//p" "$CONF_FILE" | tail -n 1
}

write_conf() {
	install -d -m 0755 "$(dirname "$CONF_FILE")"
	cat >"${CONF_FILE}.tmp" <<EOF
# Written by Switchyard install.sh (no secrets here).
INSTALL_DIR=${INSTALL_DIR}
DATA_DIR=${DATA_DIR}
LISTEN=${LISTEN}
PORT=${PORT}
SUB_PORT=${SUB_PORT}
NO_SERVICE=${NO_SERVICE}
GATEWAY=${GATEWAY}
VERSION=${VERSION}
EOF
	mv -f "${CONF_FILE}.tmp" "$CONF_FILE"
}

# Read "-flag value" or "-flag=value" from the ExecStart line of an existing unit.
unit_arg() {
	[ -f "$UNIT_FILE" ] || return 0
	sed -n -e "s/^ExecStart=.* $1=\([^ ]*\).*/\1/p" \
		-e "s/^ExecStart=.* $1 \([^ -][^ ]*\).*/\1/p" "$UNIT_FILE" | head -n 1
}

# unit_has_flag -flag: the existing unit's ExecStart passes -flag (either form).
unit_has_flag() {
	[ -f "$UNIT_FILE" ] || return 1
	grep -q -e "^ExecStart=.* $1[= ]" -e "^ExecStart=.* $1\$" "$UNIT_FILE"
}

unit_bin_dir() {
	[ -f "$UNIT_FILE" ] || return 0
	local bin
	bin="$(sed -n 's/^ExecStart=\([^ ]*\).*/\1/p' "$UNIT_FILE" | head -n 1)"
	[ -n "$bin" ] && dirname "$bin"
	return 0
}

# split_listen "host:port" -> sets L_HOST L_PORT ("[::]:8880" style for IPv6)
split_listen() {
	local v="$1"
	L_PORT="${v##*:}"
	L_HOST="${v%:*}"
	L_HOST="${L_HOST#[}"
	L_HOST="${L_HOST%]}"
}

# System locations that must never be taken over (chown -R / rm -rf) as the
# program or data directory.
is_system_path() {
	case "${1%/}" in
	"" | /bin | /boot | /dev | /etc | /home | /lib | /lib32 | /lib64 | /libx32 | /media | /mnt | \
		/opt | /proc | /root | /run | /sbin | /snap | /srv | /sys | /tmp | /usr | /var | \
		/usr/bin | /usr/sbin | /usr/lib | /usr/lib64 | /usr/libexec | /usr/local | /usr/local/bin | \
		/usr/local/lib | /usr/local/sbin | /usr/share | /usr/include | /usr/src | \
		/var/lib | /var/log | /var/cache | /var/tmp | /var/run | /var/spool | /var/mail | /var/opt | \
		/var/backups | /var/local | /var/lib/docker | /etc/systemd | /etc/systemd/system)
		return 0 ;;
	esac
	return 1
}

check_path() {
	case "$2" in
	/*) ;;
	*) die "$1 必须是绝对路径: $2" ;;
	esac
	case "$2" in
	*[[:space:]]* | *\"* | *\'* | *\\*) die "$1 不能包含空白或引号: $2" ;;
	esac
	case "$2/" in
	*/./* | */../* | *//*) die "$1 不能包含 . / .. 或连续的 /: $2" ;;
	esac
	is_system_path "$2" && die "$1 不能是系统目录: $2（请用专用子目录，如 /opt/switchyard、/var/lib/switchyard）"
	# Also check where a symlink really points.
	if [ -e "$2" ] && have readlink; then
		local real
		real="$(readlink -f "$2" 2>/dev/null || true)"
		if [ -n "$real" ] && is_system_path "$real"; then
			die "$1 指向系统目录: $2 -> $real"
		fi
	fi
	return 0
}

dir_empty() { [ -z "$(find "$1" -mindepth 1 -maxdepth 1 2>/dev/null | head -n 1)" ]; }
list_dir() { find "$1" -mindepth 1 -maxdepth 1 2>/dev/null | head -n 20 | sed 's/^/    /' >&2; }

# check_data_dir — before anything is chowned: the data directory must be
# missing, empty, or an existing Switchyard data directory (has switchyard.db).
check_data_dir() {
	[ -e "$DATA_DIR" ] || return 0
	[ -d "$DATA_DIR" ] || die "数据目录不是目录: ${DATA_DIR}"
	[ -f "${DATA_DIR}/switchyard.db" ] && return 0
	if dir_empty "$DATA_DIR"; then
		return 0
	fi
	if [ "$FORCE_DATA" = 1 ]; then
		warn "数据目录 ${DATA_DIR} 非空且没有 switchyard.db，按 --force-data 继续（属主会改为 ${SERVICE_USER}）"
		return 0
	fi
	warn "数据目录 ${DATA_DIR} 非空，且不是 Switchyard 数据目录（没有 switchyard.db）。现有内容:"
	list_dir "$DATA_DIR"
	die "安装会把该目录整体改为 ${SERVICE_USER} 所有（0700）。请换一个专用目录；确认要用它请加 --force-data"
}

# read_password — resolve --password-file / --password - into PASSWORD.
read_password() {
	if [ -n "$PASSWORD_FILE" ]; then
		[ -r "$PASSWORD_FILE" ] || die "无法读取密码文件: ${PASSWORD_FILE}"
		IFS= read -r PASSWORD <"$PASSWORD_FILE" || [ -n "$PASSWORD" ] || die "密码文件为空: ${PASSWORD_FILE}"
		PASSWORD="${PASSWORD%$'\r'}"
		[ -n "$PASSWORD" ] || die "密码文件为空: ${PASSWORD_FILE}"
	elif [ "$PASSWORD" = "-" ]; then
		if ! [ -r /dev/tty ] || ! { exec 3</dev/tty; } 2>/dev/null; then
			die "--password - 需要终端输入；可改用 --password-file"
		fi
		local again=""
		printf '设置管理员密码（至少 8 位，不回显）: ' >/dev/tty
		IFS= read -rs PASSWORD <&3 || PASSWORD=""
		printf '\n再输入一次: ' >/dev/tty
		IFS= read -rs again <&3 || again=""
		printf '\n' >/dev/tty
		exec 3<&-
		[ "$PASSWORD" = "$again" ] || die "两次输入的密码不一致"
		[ -n "$PASSWORD" ] || die "密码不能为空"
	fi
	if [ -n "$PASSWORD" ] && [ "${#PASSWORD}" -lt 8 ]; then
		die "管理员密码至少 8 位"
	fi
	return 0
}

run_as_service_user() {
	if have runuser; then
		runuser -u "$SERVICE_USER" -- "$@"
	elif have setpriv; then
		setpriv --reuid="$SERVICE_USER" --regid="$SERVICE_USER" --init-groups -- "$@"
	elif have sudo; then
		sudo -u "$SERVICE_USER" -- "$@"
	else
		die "找不到 runuser / setpriv / sudo，无法以 ${SERVICE_USER} 用户运行"
	fi
}

local_ips() {
	local ips=""
	if have ip; then
		ips="$(ip -o -4 addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1)"
	fi
	if [ -z "$ips" ] && have hostname; then
		ips="$(hostname -I 2>/dev/null | tr ' ' '\n' | grep -v ':' || true)"
	fi
	printf '%s\n' "$ips" | grep -v '^127\.' | grep -v '^$' || true
}

# ---- preflight ---------------------------------------------------------------
preflight() {
	[ "$(uname -s)" = "Linux" ] || die "仅支持 Linux（当前: $(uname -s)）"
	[ "$(id -u)" -eq 0 ] || die "请用 root 运行（curl … | sudo bash）"
	if [ "$ACTION" = "uninstall" ]; then
		return 0
	fi
	# Not given: reuse the choice of the last install.
	if [ -z "$NO_SERVICE" ]; then
		case "$(conf_get NO_SERVICE)" in 1) NO_SERVICE=1 ;; *) NO_SERVICE=0 ;; esac
	fi
	if [ -z "$GATEWAY" ]; then
		case "$(conf_get GATEWAY)" in 1) GATEWAY=1 ;; *) GATEWAY=0 ;; esac
	fi
	if [ "$NO_SERVICE" = 0 ] && ! has_systemd; then
		die "未检测到 systemd；在容器或无 systemd 的系统上请加 --no-service"
	fi
	have curl || have wget || die "需要 curl 或 wget"
	have tar || die "需要 tar"
	have sha256sum || die "需要 sha256sum（coreutils）"
	have useradd || have adduser || die "需要 useradd 或 adduser"
}

resolve_settings() {
	local old_listen old_data old_dir
	old_listen="$(unit_arg -listen)"
	old_data="$(unit_arg -data)"
	old_dir="$(unit_bin_dir)"
	old_listen="${old_listen:-$(conf_get LISTEN):$(conf_get PORT)}"
	[ "$old_listen" != ":" ] || old_listen=""
	old_data="${old_data:-$(conf_get DATA_DIR)}"
	old_dir="${old_dir:-$(conf_get INSTALL_DIR)}"

	INSTALL_DIR="${USER_DIR:-${old_dir:-/opt/switchyard}}"
	DATA_DIR="${USER_DATA:-${old_data:-/var/lib/switchyard}}"
	INSTALL_DIR="${INSTALL_DIR%/}"
	DATA_DIR="${DATA_DIR%/}"
	check_path "--dir" "$INSTALL_DIR"
	check_path "--data" "$DATA_DIR"
	[ "$INSTALL_DIR" != "$DATA_DIR" ] || die "--dir 和 --data 不能是同一个目录"
	check_data_dir

	L_HOST="" L_PORT=""
	if [ -n "$old_listen" ]; then
		split_listen "$old_listen"
	fi
	LISTEN="${USER_LISTEN:-${L_HOST:-0.0.0.0}}"
	PORT="${USER_PORT:-${L_PORT:-8880}}"
	LISTEN="${LISTEN#[}"
	LISTEN="${LISTEN%]}"
	case "$PORT" in
	'' | *[!0-9]*) die "端口必须是数字: $PORT" ;;
	esac
	if [ "$PORT" -lt 1 ] || [ "$PORT" -gt 65535 ]; then
		die "端口超出范围: $PORT"
	fi
	case "$LISTEN" in
	*[[:space:]]* | */*) die "监听地址无效: $LISTEN" ;;
	esac
	if [ "$PORT" = "$DEFAULT_PROXY_PORT" ]; then
		warn "面板端口与默认代理端口 ${DEFAULT_PROXY_PORT} 相同，请在「设置」中改掉代理端口"
	fi
	case "$LISTEN" in
	*:*) LISTEN_ADDR="[${LISTEN}]:${PORT}" ;;
	*) LISTEN_ADDR="${LISTEN}:${PORT}" ;;
	esac
	# subscription port (v0.10): flag > previous unit > previous conf > 8881
	# ("-sub-listen=" with an empty value means subscriptions were off -> 0)
	old_sub_port=""
	if unit_has_flag -sub-listen; then
		old_sub="$(unit_arg -sub-listen 2>/dev/null || true)"
		if [ -n "$old_sub" ]; then old_sub_port="${old_sub##*:}"; else old_sub_port=0; fi
	fi
	[ -n "$old_sub_port" ] || old_sub_port="$(conf_get SUB_PORT 2>/dev/null || true)"
	SUB_PORT="${USER_SUB_PORT:-${old_sub_port:-}}"
	if [ -z "$SUB_PORT" ]; then
		# default only: never fatal when the panel already sits on 8881 (v0.8 upgrades)
		SUB_PORT=8881
		if [ "$PORT" = 8881 ]; then
			SUB_PORT=8882
			warn "面板端口占用 8881，订阅端口改用 8882（可用 --sub-port 指定）"
		fi
	fi
	case "$SUB_PORT" in
	'' | *[!0-9]*) die "订阅端口必须是数字: $SUB_PORT" ;;
	esac
	if [ "$SUB_PORT" -gt 65535 ]; then
		die "订阅端口超出范围: $SUB_PORT"
	fi
	if [ "$SUB_PORT" = "$PORT" ]; then
		die "订阅端口不能和面板端口相同: $SUB_PORT"
	fi
	if [ "$SUB_PORT" = 0 ]; then
		SUB_ADDR=""
	else
		case "$LISTEN" in
		*:*) SUB_ADDR="[${LISTEN}]:${SUB_PORT}" ;;
		*) SUB_ADDR="${LISTEN}:${SUB_PORT}" ;;
		esac
	fi
	case "$LISTEN" in
	0.0.0.0 | :: | "") HEALTH_HOST="127.0.0.1" ;;
	*:*) HEALTH_HOST="[${LISTEN}]" ;;
	*) HEALTH_HOST="$LISTEN" ;;
	esac
}

resolve_version() {
	if [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; then
		info "查询最新版本…"
		local api="${RELEASES_API%/}/latest" body
		body="$(fetch "$api")" || die "无法访问 ${api}；可用 --version 指定版本"
		VERSION="$(printf '%s' "$body" | tr ',' '\n' | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
		[ -n "$VERSION" ] || die "无法从 ${api} 解析版本号；可用 --version 指定版本"
	fi
	case "$VERSION" in
	v*) ;;
	[0-9]*) VERSION="v${VERSION}" ;;
	esac
	case "$VERSION" in
	*[!A-Za-z0-9._-]*) die "版本号无效: $VERSION" ;;
	esac
}

# ---- install steps -----------------------------------------------------------
ensure_user() {
	if id -u "$SERVICE_USER" >/dev/null 2>&1; then
		return 0
	fi
	local nologin=/usr/sbin/nologin
	[ -x "$nologin" ] || nologin=/sbin/nologin
	[ -x "$nologin" ] || nologin=/bin/false
	if have useradd; then
		useradd --system --user-group --no-create-home --home-dir "$DATA_DIR" --shell "$nologin" "$SERVICE_USER"
	else
		addgroup -S "$SERVICE_USER" 2>/dev/null || true
		adduser -S -D -H -h "$DATA_DIR" -s "$nologin" -G "$SERVICE_USER" "$SERVICE_USER"
	fi
	ok "已创建系统用户 ${SERVICE_USER}"
}

fetch_release() {
	local arch="$1" name url_base
	name="switchyard_${VERSION}_linux_${arch}"
	url_base="${BASE_URL%/}/${VERSION}"
	TMP_DIR="$(mktemp -d)"

	info "下载 ${name}.tar.gz"
	download "${url_base}/${name}.tar.gz" "${TMP_DIR}/${name}.tar.gz" ||
		die "下载失败: ${url_base}/${name}.tar.gz"
	download "${url_base}/checksums.txt" "${TMP_DIR}/checksums.txt" ||
		die "下载失败: ${url_base}/checksums.txt"

	local line
	line="$(grep " \*\{0,1\}${name}\.tar\.gz\$" "${TMP_DIR}/checksums.txt" || true)"
	[ -n "$line" ] || die "checksums.txt 中没有 ${name}.tar.gz"
	(cd "$TMP_DIR" && printf '%s\n' "$line" | sha256sum -c --status) ||
		die "sha256 校验失败: ${name}.tar.gz"
	ok "sha256 校验通过"

	mkdir -p "${TMP_DIR}/pkg"
	tar -xzf "${TMP_DIR}/${name}.tar.gz" -C "${TMP_DIR}/pkg"
	PKG_DIR="${TMP_DIR}/pkg/${name}"
	[ -d "$PKG_DIR" ] || PKG_DIR="${TMP_DIR}/pkg"
	[ -f "${PKG_DIR}/switchyard" ] || die "安装包里没有 switchyard"
}

# handoff_to_package — an upgrade continues with the installer shipped in the
# new package (it knows that version's unit, helpers and migrations; the
# installed one is the old version's). Only when that installer supports
# the handoff, never twice; older packages keep using this script.
handoff_to_package() {
	local next="${PKG_DIR}/install.sh" args
	[ "$ACTION" = "upgrade" ] && [ -z "$HANDOFF_PKG" ] && [ -f "$next" ] || return 0
	grep -qF SWITCHYARD_HANDOFF_PKG "$next" 2>/dev/null || return 0
	if [ -f "${BASH_SOURCE[0]:-}" ] && cmp -s "${BASH_SOURCE[0]}" "$next"; then
		return 0
	fi
	if [ -n "$PANEL_DIR" ]; then
		args=(--upgrade --version "$VERSION" --yes)
	else
		args=("${ORIG_ARGS[@]}" --version "$VERSION")
	fi
	info "交给新版本的安装程序继续升级"
	export SWITCHYARD_HANDOFF_PKG="$PKG_DIR" SWITCHYARD_HANDOFF_TMP="$TMP_DIR"
	if [ -n "$PANEL_DIR" ]; then
		export SWITCHYARD_HANDOFF_PANEL="$PANEL_DIR" SWITCHYARD_HANDOFF_PANEL_FROM="$PANEL_FROM" \
			SWITCHYARD_HANDOFF_PANEL_ERR="$PANEL_ERR_FILE" SWITCHYARD_HANDOFF_PANEL_TEE="$PANEL_TEE_PID"
	fi
	# the new installer cleans up TMP_DIR and reports the panel status
	trap - EXIT
	exec bash "$next" "${args[@]}"
}

fetch_sing_box() {
	local arch="$1" name url
	name="sing-box-${SING_BOX_VERSION}-linux-${arch}"
	url="${GITHUB_MIRROR}https://github.com/SagerNet/sing-box/releases/download/v${SING_BOX_VERSION}/${name}.tar.gz"
	info "安装包内没有 sing-box，从 GitHub 下载 ${name}"
	download "$url" "${TMP_DIR}/${name}.tar.gz" || die "下载 sing-box 失败: ${url}（可用 --github-mirror 指定镜像）"
	local want="$SING_BOX_SHA256" got
	if [ -z "$want" ] && [ "$SING_BOX_VERSION" = "1.14.6" ]; then
		case "$arch" in
		amd64) want="$SING_BOX_SHA256_amd64" ;;
		arm64) want="$SING_BOX_SHA256_arm64" ;;
		esac
	fi
	[ -n "$want" ] || die "没有 sing-box ${SING_BOX_VERSION} linux-${arch} 的 sha256：请设置 SING_BOX_SHA256"
	got="$(sha256sum "${TMP_DIR}/${name}.tar.gz" | cut -d' ' -f1)"
	[ "$got" = "$want" ] || die "sing-box sha256 校验失败: 实际 ${got}，期望 ${want}（镜像可能被篡改）"
	ok "sing-box sha256 校验通过"
	tar -xzf "${TMP_DIR}/${name}.tar.gz" -C "$TMP_DIR"
	cp "${TMP_DIR}/${name}/sing-box" "${PKG_DIR}/sing-box"
	# Naive outbounds (v0.9) load libcronet.so next to the binary.
	if [ -f "${TMP_DIR}/${name}/libcronet.so" ]; then
		cp "${TMP_DIR}/${name}/libcronet.so" "${PKG_DIR}/libcronet.so"
	fi
}

# install_bin SRC DEST — atomic replace, works while the old binary runs.
install_bin() {
	install -m 0755 "$1" "$2.new"
	mv -f "$2.new" "$2"
}

# install_if_changed MODE SRC DEST — like install_bin, but an identical DEST
# is left alone: a running sing-box whose binary file was replaced cannot be
# adopted by the new switchyard (it would be restarted once).
install_if_changed() {
	if [ -f "$3" ] && cmp -s "$2" "$3"; then
		chmod "$1" "$3"
		return 0
	fi
	install -m "$1" "$2" "$3.new"
	mv -f "$3.new" "$3"
}

# request_handover — the next stop of the service is for an install /
# upgrade: switchyard leaves sing-box running (LAN clients keep their
# connections) and the new process adopts it. Written as the service user;
# switchyard only honours a marker younger than 5 minutes, and versions
# without the feature ignore it (they restart sing-box once).
request_handover() {
	[ -d "${DATA_DIR}/sing-box" ] || return 0
	systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null || return 0
	# shellcheck disable=SC2016 # $1 is expanded by the inner sh
	(run_as_service_user sh -c 'date +%s >"$1/handover.tmp" && mv -f "$1/handover.tmp" "$1/handover"' _ "${DATA_DIR}/sing-box") >/dev/null 2>&1 || true
}

# stop_leftover_sing_box — a sing-box still running from our data dir after
# the service stopped (a handover nobody picked up, or a switchyard killed by
# systemd: the unit has KillMode=process). Uninstall only.
stop_leftover_sing_box() {
	local pidf="${DATA_DIR}/sing-box/sing-box.pid" pid
	[ -f "$pidf" ] || return 0
	pid="$(head -n 1 "$pidf" 2>/dev/null || true)"
	case "$pid" in '' | *[!0-9]*) return 0 ;; esac
	[ -r "/proc/${pid}/cmdline" ] || return 0
	tr '\0' ' ' <"/proc/${pid}/cmdline" | grep -qF "${DATA_DIR}/sing-box/config.json" || return 0
	kill -TERM "$pid" 2>/dev/null || return 0
	for _ in $(seq 1 25); do
		kill -0 "$pid" 2>/dev/null || break
		sleep 0.2
	done
	if kill -0 "$pid" 2>/dev/null; then
		kill -KILL "$pid" 2>/dev/null || true
		sleep 0.2
	fi
	# a killed sing-box leaves its auto_redirect table behind
	remove_singbox_table
}

# remove_singbox_table — delete sing-box's auto_redirect nftables table (left
# by a sing-box that was killed; it blackholes LAN clients). Uninstall only:
# never on upgrade / restart, where a handed-over sing-box still uses it.
# Best effort: nft may be missing.
remove_singbox_table() {
	command -v nft >/dev/null 2>&1 || return 0
	nft delete table inet sing-box >/dev/null 2>&1 || true
}

# keep_prev — before an upgrade: keep the running binaries as *.prev for
# rollback_upgrade (and for a manual rollback).
keep_prev() {
	local f
	for f in switchyard sing-box libcronet.so; do
		rm -f -- "${INSTALL_DIR}/${f}.prev"
		if [ -f "${INSTALL_DIR}/${f}" ]; then
			cp -p "${INSTALL_DIR}/${f}" "${INSTALL_DIR}/${f}.prev"
		fi
	done
}

# restore_prev — put the *.prev binaries back (atomic like install_bin).
restore_prev() {
	local f
	for f in switchyard sing-box libcronet.so; do
		if [ -f "${INSTALL_DIR}/${f}.prev" ]; then
			# identical (e.g. sing-box unchanged by the upgrade): keep the
			# file a running sing-box was started from
			cmp -s "${INSTALL_DIR}/${f}.prev" "${INSTALL_DIR}/${f}" && continue
			cp -p "${INSTALL_DIR}/${f}.prev" "${INSTALL_DIR}/${f}.new"
			mv -f "${INSTALL_DIR}/${f}.new" "${INSTALL_DIR}/${f}"
		elif [ "$f" = libcronet.so ]; then
			# the old version had none
			rm -f -- "${INSTALL_DIR:?}/${f}"
		fi
	done
}

# keep_prev_db / restore_prev_db — the new version migrates switchyard.db on
# its first start and the old binary refuses a newer schema, so a rollback
# needs the database as it was. Only while the service is stopped; done as
# the service user (root never writes into the directory the service owns).
DB_FILES="switchyard.db switchyard.db-wal switchyard.db-shm"
keep_prev_db() {
	# shellcheck disable=SC2016 # $1 / $2 are expanded by the inner sh
	run_as_service_user sh -c 'cd "$1" || exit 1
for f in $2; do
	rm -f -- "$f.prev"
	if [ -f "$f" ]; then cp -p -- "$f" "$f.prev" || exit 1; fi
done' _ "$DATA_DIR" "$DB_FILES"
}
restore_prev_db() {
	# shellcheck disable=SC2016 # $1 / $2 are expanded by the inner sh
	run_as_service_user sh -c 'cd "$1" || exit 1
[ -f switchyard.db.prev ] || exit 1
for f in $2; do
	rm -f -- "$f"
	if [ -f "$f.prev" ]; then cp -p -- "$f.prev" "$f" || exit 1; fi
done' _ "$DATA_DIR" "$DB_FILES"
}

# rollback_upgrade — the upgraded service did not come up: restore the
# previous binaries and database, restart, and exit 3 (status rolled_back
# for the panel; failed when even the old version does not come back).
rollback_upgrade() {
	local prev msg
	[ -f "${INSTALL_DIR}/switchyard.prev" ] ||
		die "新版本 ${VERSION} 没有正常启动，也没有旧版本可以回滚；查看日志: journalctl -u ${SERVICE_NAME} -e"
	prev="$("${INSTALL_DIR}/switchyard.prev" -version 2>/dev/null | head -n 1 || true)"
	prev="${prev:-旧版本}"
	warn "新版本 ${VERSION} 没有正常启动，回滚到 ${prev}"
	if have journalctl; then
		journalctl -u "$SERVICE_NAME" -n 20 --no-pager 2>/dev/null || true
	fi
	request_handover
	systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
	restore_prev
	# The restored version may not know 断网保护 (it would never remove the
	# table and LAN clients would stay blocked); one that does installs it
	# again on its boot apply before it starts sing-box.
	remove_lan_guard
	# An older binary has no reap-sing-box: rewrite the unit without it.
	if ! grep -qF reap-sing-box "${INSTALL_DIR}/switchyard" 2>/dev/null && [ -f "$UNIT_FILE" ] &&
		grep -qF reap-sing-box "$UNIT_FILE"; then
		write_unit
	fi
	if [ "$PREV_DB" = 1 ] && ! restore_prev_db; then
		warn "数据库没能恢复到升级前的样子（${DATA_DIR}/switchyard.db.prev 还在）"
	fi
	request_handover
	if systemctl restart "$SERVICE_NAME" && wait_ready 60; then
		ok "已回滚到 ${prev}"
		msg="新版本 ${VERSION} 没有正常启动，已自动回滚到 ${prev}"
		printf '%s错误%s %s\n' "$C_RED" "$C_RESET" "$msg" >&2
		panel_finish rolled_back "$msg"
		exit 3
	fi
	msg="新版本 ${VERSION} 没有正常启动，回滚到 ${prev} 后服务也没有启动；请在服务器上查看日志: journalctl -u ${SERVICE_NAME} -e"
	printf '%s错误%s %s\n' "$C_RED" "$C_RESET" "$msg" >&2
	panel_finish failed "$msg"
	exit 3
}

# write_if_changed TMP DEST — move TMP over DEST unless they are identical.
write_if_changed() {
	if [ -f "$2" ] && cmp -s "$1" "$2"; then
		rm -f "$1"
	else
		mv -f "$1" "$2"
		ok "已写入 $2"
	fi
}

# write_upgrade_units — the root helper for 面板一键升级: the .path unit
# watches ${DATA_DIR}/upgrade/request and starts the oneshot service, which
# runs this script (installed as ${INSTALL_DIR}/install.sh).
write_upgrade_units() {
	cat >"${UPGRADE_PATH_FILE}.tmp" <<EOF
# Managed by Switchyard install.sh — re-run the installer to change it.
[Unit]
Description=Switchyard upgrade requests from the web panel
Documentation=${REPO_HOST}/${REPO_PATH}

[Path]
PathChanged=${DATA_DIR}/upgrade/request
Unit=${UPGRADE_UNIT}.service

[Install]
WantedBy=multi-user.target
EOF
	write_if_changed "${UPGRADE_PATH_FILE}.tmp" "$UPGRADE_PATH_FILE"
	cat >"${UPGRADE_SERVICE_FILE}.tmp" <<EOF
# Managed by Switchyard install.sh — re-run the installer to change it.
# Runs as root: replaces ${INSTALL_DIR}/switchyard and restarts ${SERVICE_NAME}.
[Unit]
Description=Switchyard upgrade from the web panel
Documentation=${REPO_HOST}/${REPO_PATH}
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=${INSTALL_DIR}/install.sh --upgrade-from-panel
TimeoutStartSec=15min
EOF
	write_if_changed "${UPGRADE_SERVICE_FILE}.tmp" "$UPGRADE_SERVICE_FILE"
}

# setup_upgrade_dir — ${DATA_DIR}/upgrade, owned by the service user.
setup_upgrade_dir() {
	local d="${DATA_DIR}/upgrade"
	if [ -L "$d" ] || { [ -e "$d" ] && [ ! -d "$d" ]; }; then
		rm -f -- "$d"
	fi
	install -d -m 0700 -o "$SERVICE_USER" -g "$SERVICE_USER" "$d"
}

# remove_upgrade_units — undo write_upgrade_units (uninstall, --no-service).
remove_upgrade_units() {
	[ -f "$UPGRADE_PATH_FILE" ] || [ -f "$UPGRADE_SERVICE_FILE" ] || return 0
	if has_systemd; then
		systemctl disable --now "${UPGRADE_UNIT}.path" >/dev/null 2>&1 || true
	fi
	rm -f "$UPGRADE_PATH_FILE" "$UPGRADE_SERVICE_FILE"
	if has_systemd; then
		systemctl daemon-reload
		systemctl reset-failed "${UPGRADE_UNIT}.service" "${UPGRADE_UNIT}.path" >/dev/null 2>&1 || true
	fi
	ok "已移除面板升级服务（${UPGRADE_UNIT}）"
}

# unit_reaper — the unit's ExecStopPost that stops a sing-box switchyard left
# behind (crash, OOM, SIGKILL after TimeoutStopSec: the unit has
# KillMode=process); after a handover it leaves it running. Runs as the
# service user and must come before the gateway cleanup hook. Only when the
# installed binary has the subcommand: an older one (rollback_upgrade)
# would treat "reap-sing-box" as a plain start.
unit_reaper() {
	grep -qF reap-sing-box "${INSTALL_DIR}/switchyard" 2>/dev/null || return 0
	printf 'ExecStopPost=-%s/switchyard reap-sing-box -data %s\n' "$INSTALL_DIR" "$DATA_DIR"
}

write_unit() {
	local tmp="${UNIT_FILE}.tmp" devices tunables gw_hooks="" reaper
	reaper="$(unit_reaper)"
	# 旁路由 needs /dev/net/tun (PrivateDevices hides it) and sing-box's
	# auto_route may tune per-interface sysctls (ProtectKernelTunables makes
	# /proc/sys read-only). The FORWARD accept rules are (re)added before
	# every start with full privileges ("+"); after a stop a leftover
	# "table inet sing-box" (only left by a crash) is removed — unless
	# sing-box still runs (handover to the next switchyard, see below). The
	# reaper (unit_reaper) runs before it, so a sing-box it stopped counts
	# as gone.
	if [ "$GATEWAY" = 1 ]; then
		devices="DevicePolicy=closed
DeviceAllow=/dev/net/tun rw"
		tunables="# ProtectKernelTunables is off for 旁路由 (--gateway)"
		gw_hooks="ExecStartPre=+${INSTALL_DIR}/${FORWARD_HELPER_NAME} add
ExecStopPost=+${INSTALL_DIR}/${FORWARD_HELPER_NAME} cleanup ${DATA_DIR}"
	else
		devices="PrivateDevices=true"
		tunables="ProtectKernelTunables=true"
	fi
	cat >"$tmp" <<EOF
# Managed by Switchyard install.sh — re-run the installer to change it.
[Unit]
Description=Switchyard per-device proxy router
Documentation=${REPO_HOST}/${REPO_PATH}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
ExecStart=${INSTALL_DIR}/switchyard -listen ${LISTEN_ADDR} -sub-listen=${SUB_ADDR} -data ${DATA_DIR} -sing-box ${INSTALL_DIR}/sing-box
${reaper}
${gw_hooks}
Restart=on-failure
RestartSec=3
# exit 75 = restart on purpose (restoring a backup): not a failure
SuccessExitStatus=75
RestartForceExitStatus=75
# switchyard stops its sing-box child itself on a normal stop; on an install
# / upgrade (handover marker written by this script) it leaves it running
# and the next switchyard adopts it, so LAN traffic is not interrupted.
# systemd therefore only signals the main process; when switchyard could not
# stop sing-box (crash, OOM, killed) "reap-sing-box" above stops it.
KillMode=process
# out of memory: a killed sing-box is started again by switchyard, a killed
# conversion of a rule set is only a failed download. The default "stop"
# would end the whole service for either.
OOMPolicy=continue
TimeoutStopSec=30
LimitNOFILE=1048576
# Bind privileged ports and manage networking (旁路由 tun + nftables);
# ambient, so the sing-box child process inherits them.
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=${DATA_DIR}
ProtectHome=true
PrivateTmp=true
${devices}
${tunables}
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true

[Install]
WantedBy=multi-user.target
EOF
	write_if_changed "$tmp" "$UNIT_FILE"
	# 面板一键升级 runs this script from the program directory (release
	# packages ship it, see do_install).
	if [ -x "${INSTALL_DIR}/install.sh" ]; then
		setup_upgrade_dir
		write_upgrade_units
	fi
	systemctl daemon-reload
}

# ---- 旁路由 (gateway mode) ----------------------------------------------------
# write_forward_helper — the script the unit runs before start ("add") and
# after stop ("cleanup"); also run directly at install time. It accepts
# forwarded traffic of the tun interface in FORWARD (and DOCKER-USER on Docker
# hosts, whose FORWARD policy is DROP). Idempotent.
write_forward_helper() {
	local helper="${INSTALL_DIR}/${FORWARD_HELPER_NAME}"
	cat >"${helper}.new" <<'EOF'
#!/bin/sh
# Managed by Switchyard install.sh (--gateway). Usage: gateway-forward.sh add|remove|cleanup [DATA_DIR]
IFACE=sy-tun0
TAG=switchyard
ipt_rule() { # ipt_rule add|remove CHAIN RULE...
	op=$1 chain=$2
	shift 2
	if [ "$op" = add ]; then
		iptables -C "$chain" "$@" 2>/dev/null || iptables -I "$chain" "$@"
	else
		while iptables -C "$chain" "$@" 2>/dev/null; do
			iptables -D "$chain" "$@" || break
		done
	fi
}
# nft_chains prints "family table chain hook policy" for every filter base
# chain on the input / forward hooks.
nft_chains() {
	nft list chains 2>/dev/null | awk '
		$1 == "table" { fam = $2; tbl = $3 }
		$1 == "chain" { ch = $2 }
		/type filter hook (input|forward) / {
			hook = ""; pol = "accept"
			for (i = 1; i <= NF; i++) {
				if ($i == "hook") hook = $(i + 1)
				if ($i == "policy") { pol = $(i + 1); sub(/;.*/, "", pol) }
			}
			print fam, tbl, ch, hook, pol
		}'
}
nft_add() { # nft_add FAMILY TABLE CHAIN "LISTED FORM" RULE...
	f=$1 t=$2 c=$3 shown=$4
	shift 4
	nft list chain "$f" "$t" "$c" 2>/dev/null | grep -qF "$shown comment \"$TAG\"" ||
		nft insert rule "$f" "$t" "$c" "$@" comment "\"$TAG\""
}
nft_remove() { # nft_remove FAMILY TABLE CHAIN (also removes pre-comment rules of older helpers)
	nft -a list chain "$1" "$2" "$3" 2>/dev/null |
		sed -n -e "s/.* comment \"$TAG\" # handle \([0-9]*\)\$/\1/p" \
			-e "s/.*[io]ifname \"$IFACE\" accept # handle \([0-9]*\)\$/\1/p" |
		while read -r h; do nft delete rule "$1" "$2" "$3" handle "$h"; done
}
forward() {
	ipt=0
	if command -v iptables >/dev/null 2>&1 && iptables -S FORWARD >/dev/null 2>&1; then
		ipt=1
		for chain in FORWARD DOCKER-USER; do
			iptables -S "$chain" >/dev/null 2>&1 || continue
			ipt_rule "$1" "$chain" -i "$IFACE" -j ACCEPT
			ipt_rule "$1" "$chain" -o "$IFACE" -j ACCEPT
		done
		# auto_redirect DNATs captured TCP to a local port: those packets
		# take INPUT, not FORWARD (ufw / INPUT policy DROP would drop them).
		ipt_rule "$1" INPUT -m conntrack --ctstate DNAT -j ACCEPT
	fi
	# Native nftables base chains are checked as well (not instead): a
	# packet is dropped if any base chain on its hook drops it.
	command -v nft >/dev/null 2>&1 || return 0
	nft_chains | while read -r fam tbl ch hook pol; do
		case "$fam" in ip6 | arp | bridge | netdev) continue ;; esac
		# sing-box's own table and Switchyard's kill switch are never touched.
		case "$tbl" in sing-box | switchyard_guard) continue ;; esac
		if [ "$ipt" = 1 ] && [ "$fam" = ip ]; then
			# xtables-managed chain (iptables-nft): handled above.
			case "$ch" in *[a-z]*) ;; *) continue ;; esac
		fi
		if [ "$1" != add ]; then
			nft_remove "$fam" "$tbl" "$ch"
			continue
		fi
		[ "$pol" = drop ] || continue
		if [ "$hook" = forward ]; then
			nft_add "$fam" "$tbl" "$ch" "iifname \"$IFACE\" accept" iifname "\"$IFACE\"" accept
			nft_add "$fam" "$tbl" "$ch" "oifname \"$IFACE\" accept" oifname "\"$IFACE\"" accept
		else
			nft_add "$fam" "$tbl" "$ch" "ct status dnat accept" ct status dnat accept
		fi
	done
	return 0
}
# singbox_running DATA_DIR — the sing-box named by the pidfile is alive and
# runs DATA_DIR/sing-box/config.json.
singbox_running() {
	pid=$(head -n 1 "$1/sing-box/sing-box.pid" 2>/dev/null) || return 1
	case "$pid" in '' | *[!0-9]*) return 1 ;; esac
	[ -r "/proc/$pid/cmdline" ] || return 1
	grep -q '^State:[[:space:]]*[ZX]' "/proc/$pid/status" 2>/dev/null && return 1
	tr '\0' ' ' <"/proc/$pid/cmdline" | grep -qF "$1/sing-box/config.json"
}
case "${1:-add}" in
add) forward add ;;
remove) forward remove ;;
cleanup)
	# Only a crashed sing-box leaves its nftables table behind (LAN clients
	# are then blackholed); after a clean stop this is a no-op. While our
	# sing-box still runs (handed over to the next switchyard, or switchyard
	# was killed) the table is in use and stays. "table inet
	# switchyard_guard" (kill switch) is never deleted here.
	if [ -n "${2:-}" ] && singbox_running "$2"; then exit 0; fi
	if command -v nft >/dev/null 2>&1; then nft delete table inet sing-box 2>/dev/null; fi
	;;
*)
	echo "usage: $0 add|remove|cleanup" >&2
	exit 2
	;;
esac
exit 0
EOF
	chmod 0755 "${helper}.new"
	mv -f "${helper}.new" "$helper"
}

ufw_active() { have ufw && ufw status 2>/dev/null | grep -q "Status: active"; }

setup_gateway() {
	info "准备旁路由模式（--gateway）"
	cat >"${SYSCTL_FILE}.tmp" <<EOF
# Written by Switchyard install.sh --gateway (旁路由): forward LAN traffic.
# IPv4 only: 旁路由 captures IPv4, and IPv6 forwarding would make the kernel
# ignore router advertisements (this host's SLAAC IPv6 would expire).
net.ipv4.ip_forward=1
EOF
	mv -f "${SYSCTL_FILE}.tmp" "$SYSCTL_FILE"
	if have sysctl; then
		sysctl -q -p "$SYSCTL_FILE" >/dev/null 2>&1 || sysctl --system >/dev/null 2>&1 ||
			warn "sysctl 执行失败；请手动执行 sysctl --system"
	fi
	if [ "$(cat /proc/sys/net/ipv4/ip_forward 2>/dev/null || echo 0)" = 1 ]; then
		ok "已开启 IP 转发（${SYSCTL_FILE}）"
	else
		warn "IP 转发仍未开启（容器里需要在宿主机上设置 net.ipv4.ip_forward=1）"
	fi
	if have modprobe; then
		modprobe tun 2>/dev/null || true
		modprobe nf_tables 2>/dev/null || true
		modprobe nfnetlink_queue 2>/dev/null || true
	fi
	if [ -c /dev/net/tun ]; then
		ok "/dev/net/tun 可用"
	else
		warn "/dev/net/tun 不存在（内核没有 tun 模块？容器需 --device /dev/net/tun）"
	fi
	# 断网保护 (on by default) installs its nftables table through the nft
	# command; sing-box itself does not need it.
	if have nft || [ -x /usr/sbin/nft ] || [ -x /sbin/nft ]; then
		ok "nft 命令可用（断网保护）"
	else
		warn "没有找到 nft 命令：断网保护无法生效（sing-box 停止时局域网设备会直连）。请安装：sudo apt install nftables（Alpine：apk add nftables；Fedora/CentOS：dnf install nftables），然后在旁路由页点断网保护旁的「重试」"
	fi
	write_forward_helper
	if "${INSTALL_DIR}/${FORWARD_HELPER_NAME}" add; then
		ok "已放行 ${TUN_IFACE} 的转发（FORWARD）和被重定向的入站连接（INPUT，ctstate DNAT）"
	else
		warn "添加 FORWARD 放行规则失败；见 README「旁路由」"
	fi
	if ufw_active; then
		ufw route allow in on "$TUN_IFACE" >/dev/null 2>&1 || true
		ufw route allow out on "$TUN_IFACE" >/dev/null 2>&1 || true
		ok "ufw: 已放行 ${TUN_IFACE} 的转发"
	fi
}

# remove_lan_guard — delete the 断网保护 nftables table the service keeps
# installed while 旁路由 is enabled (it is never removed on stop, on purpose).
# Best effort: nft may be missing.
remove_lan_guard() {
	command -v nft >/dev/null 2>&1 || return 0
	if nft list table inet switchyard_guard >/dev/null 2>&1; then
		nft delete table inet switchyard_guard 2>/dev/null || true
		info "已删除断网保护（nftables 表 inet switchyard_guard）"
	fi
	return 0
}

# undo_gateway — revert --gateway (on --no-gateway and on uninstall).
undo_gateway() {
	local changed=0
	if [ -x "${INSTALL_DIR}/${FORWARD_HELPER_NAME}" ]; then
		"${INSTALL_DIR}/${FORWARD_HELPER_NAME}" remove || true
		rm -f -- "${INSTALL_DIR}/${FORWARD_HELPER_NAME}"
		changed=1
	fi
	if [ -f "$SYSCTL_FILE" ]; then
		rm -f -- "$SYSCTL_FILE"
		changed=1
		info "已删除 ${SYSCTL_FILE}；IP 转发保持当前值直到重启（立即关闭: sysctl -w net.ipv4.ip_forward=0）"
	fi
	if [ "$changed" = 1 ] && ufw_active; then
		ufw route delete allow in on "$TUN_IFACE" >/dev/null 2>&1 || true
		ufw route delete allow out on "$TUN_IFACE" >/dev/null 2>&1 || true
	fi
	# Only on an explicit --no-gateway or when there was a --gateway setup
	# to undo: a plain upgrade of an install without --gateway also runs
	# undo_gateway and must not open a direct-forwarding window while the
	# service restarts. (If 旁路由 is still enabled in the panel the service
	# installs it again when it starts.)
	if [ "$changed" = 1 ] || [ "$GATEWAY_ARG" = 0 ]; then
		remove_lan_guard
	fi
	if [ "$changed" = 1 ]; then
		ok "已撤销旁路由（--gateway）的系统改动"
	fi
	return 0
}

# wait_ready [SECONDS] — the panel answers within SECONDS (default 20);
# polled 5 times a second so an upgrade finishes as soon as it is up.
wait_ready() {
	local url="http://${HEALTH_HOST}:${PORT}/api/auth/state" limit="${1:-20}" start=$SECONDS
	while :; do
		if fetch "$url" >/dev/null 2>&1; then
			ok "服务已就绪（$((SECONDS - start))s）"
			return 0
		fi
		[ $((SECONDS - start)) -lt "$limit" ] || break
		sleep 0.2 2>/dev/null || sleep 1
	done
	warn "${limit} 秒内 ${url} 无响应；查看日志: journalctl -u ${SERVICE_NAME} -e"
	return 1
}

set_password() {
	[ "${#PASSWORD}" -ge 8 ] || die "管理员密码至少 8 位"
	# printf is a shell builtin: the password never appears in ps or any file.
	local out init=() user=()
	# --force-data: the directory is not empty, let admin-password create the db.
	if [ "$FORCE_DATA" = 1 ] && [ ! -f "${DATA_DIR}/switchyard.db" ]; then
		init=(-init)
	fi
	[ -z "$USERNAME" ] || user=(-username "$USERNAME")
	if ! out="$(printf '%s\n' "$PASSWORD" | run_as_service_user "${INSTALL_DIR}/switchyard" admin-password -data "$DATA_DIR" "${init[@]}" "${user[@]}" 2>&1)"; then
		printf '%s\n' "$out" >&2
		die "设置管理员账号失败（switchyard admin-password）"
	fi
	# admin-password keeps the stored username when -username is not given
	# (it may have been renamed): take the real name from its success line
	# "已重置。用户名：NAME，用新密码登录即可。".
	ADMIN_NAME="$USERNAME"
	local line
	line="$(printf '%s\n' "$out" | grep -F '已重置。用户名：' | head -n 1 || true)"
	if [ -n "$line" ]; then
		line="${line#*已重置。用户名：}"
		ADMIN_NAME="${line%%，*}"
	fi
	if [ -n "$ADMIN_NAME" ]; then
		ok "已设置管理员账号：${ADMIN_NAME}"
	else
		ok "已重置管理员密码（用户名保持不变）"
	fi
}

# fetch_setup_token — SETUP_TOKEN = the first-run setup token, or "" when
# the instance already has an admin account (ACCOUNT_LINE says so).
fetch_setup_token() {
	SETUP_TOKEN=""
	local out rc=0
	out="$(run_as_service_user "${INSTALL_DIR}/switchyard" setup-link -data "$DATA_DIR" -init -token-only 2>&1)" || rc=$?
	case "$rc" in
	0) SETUP_TOKEN="$(printf '%s\n' "$out" | tail -n 1)" ;;
	3) ACCOUNT_LINE="管理员账号：保持不变" ;;
	*)
		printf '%s\n' "$out" >&2
		warn "生成设置链接失败；稍后可运行: sudo ${INSTALL_DIR}/switchyard setup-link -data ${DATA_DIR}"
		;;
	esac
	return 0
}

# install_bin_link — /usr/local/bin/switchyard -> $INSTALL_DIR/switchyard,
# only when the path is free or already our symlink (to this INSTALL_DIR, or
# to the previous one recorded in install.conf / the systemd unit).
install_bin_link() {
	local target="${INSTALL_DIR}/switchyard" cur prev_conf prev_unit
	if [ -L "$BIN_LINK" ]; then
		cur="$(readlink "$BIN_LINK" || true)"
		prev_conf="$(conf_get INSTALL_DIR)"
		prev_unit="$(unit_bin_dir)"
		if [ "$cur" != "$target" ] &&
			{ [ -z "$prev_conf" ] || [ "$cur" != "${prev_conf}/switchyard" ]; } &&
			{ [ -z "$prev_unit" ] || [ "$cur" != "${prev_unit}/switchyard" ]; }; then
			warn "${BIN_LINK} 已存在且不是 Switchyard 的链接，未覆盖；命令请用 ${target}"
			return 0
		fi
	elif [ -e "$BIN_LINK" ]; then
		warn "${BIN_LINK} 已存在，未覆盖；命令请用 ${target}"
		return 0
	fi
	install -d -m 0755 "$(dirname "$BIN_LINK")"
	ln -sfn "$target" "$BIN_LINK"
}

# remove_bin_link — remove /usr/local/bin/switchyard if it is our symlink.
remove_bin_link() {
	if [ -L "$BIN_LINK" ] && [ "$(readlink "$BIN_LINK" || true)" = "${INSTALL_DIR}/switchyard" ]; then
		rm -f "$BIN_LINK"
	fi
	return 0
}

# sy_cmd SUBCOMMAND — how to run a switchyard subcommand as root.
sy_cmd() {
	local bin="switchyard"
	if ! [ -L "$BIN_LINK" ] || [ "$(readlink "$BIN_LINK" || true)" != "${INSTALL_DIR}/switchyard" ]; then
		bin="${INSTALL_DIR}/switchyard"
	fi
	if [ "$DATA_DIR" = "/var/lib/switchyard" ]; then
		printf 'sudo %s %s' "$bin" "$1"
	else
		printf 'sudo %s %s -data %s' "$bin" "$1" "$DATA_DIR"
	fi
}

# panel_hosts — host part of the panel URLs (private IPv4 first, at most 3).
panel_hosts() {
	case "$LISTEN" in
	0.0.0.0 | ::)
		local ips
		ips="$(local_ips)"
		if [ -z "$ips" ]; then
			printf '%s\n' "<服务器IP>"
			return 0
		fi
		{
			printf '%s\n' "$ips" | grep -E '^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)' || true
			printf '%s\n' "$ips" | grep -v -E '^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.)' || true
		} | head -n 3
		;;
	*:*) printf '[%s]\n' "$LISTEN" ;;
	*) printf '%s\n' "$LISTEN" ;;
	esac
}

# print_setup_box TOKEN — the first-run box (same text as the server's).
# With --no-service nothing is running yet: say to start it first.
print_setup_box() {
	local tok="$1" bar urls=() h u loopback=1
	while IFS= read -r h; do
		[ -n "$h" ] || continue
		urls+=("http://${h}:${PORT}/setup?token=${tok}")
		case "$h" in
		127.* | localhost | '[::1]') ;;
		*) loopback=0 ;;
		esac
	done < <(panel_hosts)
	[ "${#urls[@]}" -gt 0 ] || loopback=0
	bar="$(printf '%*s' 64 '' | tr ' ' '=')"
	printf '%s\n' "$bar"
	if [ "$NO_SERVICE" = 1 ]; then
		printf '  Switchyard 已安装，还差最后一步\n'
		if [ "${#urls[@]}" -gt 1 ]; then
			printf '  按上面的命令手动启动后，用浏览器打开下面任意一个链接，\n  创建你的管理员账号和密码：\n\n'
		else
			printf '  按上面的命令手动启动后，用浏览器打开下面的链接，\n  创建你的管理员账号和密码：\n\n'
		fi
	else
		printf '  Switchyard 已启动，还差最后一步\n'
		if [ "${#urls[@]}" -gt 1 ]; then
			printf '  用浏览器打开下面任意一个链接，创建你的管理员账号和密码：\n\n'
		else
			printf '  用浏览器打开下面的链接，创建你的管理员账号和密码：\n\n'
		fi
	fi
	for u in "${urls[@]}"; do
		printf '    %s%s%s\n' "$C_BOLD" "$u" "$C_RESET"
	done
	if [ "$loopback" = 1 ]; then
		printf '\n  （24 小时内有效，只能用一次；这个地址只能在服务器本机打开（或用 SSH 端口转发））\n'
	else
		printf '\n  （24 小时内有效，只能用一次；电脑和服务器要在同一个局域网）\n'
	fi
	printf '  链接丢了？在服务器上运行：%s\n' "$(sy_cmd setup-link)"
	printf '%s\n\n' "$bar"
}

# firewall_hint — only when a host firewall is actually active.
firewall_hint() {
	if ufw_active; then
		printf -- '%s\n' "$(printf '%*s' 64 '' | tr ' ' '-')"
		printf '  防火墙（ufw 已启用），放行面板、代理和订阅端口:\n'
		printf '    ufw allow %s/tcp && ufw allow %s\n' "$PORT" "$DEFAULT_PROXY_PORT"
		[ "${SUB_PORT:-0}" = 0 ] || printf '    ufw allow %s/tcp\n' "$SUB_PORT"
	elif have firewall-cmd && firewall-cmd --state >/dev/null 2>&1; then
		printf -- '%s\n' "$(printf '%*s' 64 '' | tr ' ' '-')"
		local sub_arg=''
		[ "${SUB_PORT:-0}" = 0 ] || sub_arg=" --add-port=${SUB_PORT}/tcp"
		printf '  防火墙（firewalld 已启用），放行面板、代理和订阅端口:\n'
		printf '    firewall-cmd --permanent --add-port=%s/tcp --add-port=%s/tcp --add-port=%s/udp%s && firewall-cmd --reload\n' \
			"$PORT" "$DEFAULT_PROXY_PORT" "$DEFAULT_PROXY_PORT" "$sub_arg"
	fi
	return 0
}

print_summary() {
	local proxy_note="代理端口: ${DEFAULT_PROXY_PORT}（默认值，在面板「设置」中修改）" urls=() h line width=64
	while IFS= read -r h; do
		[ -n "$h" ] && urls+=("http://${h}:${PORT}")
	done < <(panel_hosts)

	local bar
	bar="$(printf '%*s' "$width" '' | tr ' ' '=')"
	printf '\n%s%s%s\n' "$C_GREEN" "$bar" "$C_RESET"
	if [ "$ACTION" = "upgrade" ]; then
		printf '  %sSwitchyard %s 升级完成%s\n' "$C_BOLD" "$VERSION" "$C_RESET"
	else
		printf '  %sSwitchyard %s 安装完成%s\n' "$C_BOLD" "$VERSION" "$C_RESET"
	fi
	printf '%s%s%s\n' "$C_GREEN" "$bar" "$C_RESET"
	printf '  管理面板:\n'
	for line in "${urls[@]}"; do
		printf '    %s%s%s\n' "$C_BOLD" "$line" "$C_RESET"
	done
	if [ -n "$ACCOUNT_LINE" ]; then
		printf '  %s\n' "$ACCOUNT_LINE"
	fi
	printf '  %s\n' "$proxy_note"
	printf '  程序目录: %s    数据目录: %s\n' "$INSTALL_DIR" "$DATA_DIR"
	firewall_hint
	printf -- '%s\n' "$(printf '%*s' "$width" '' | tr ' ' '-')"
	if [ "$NO_SERVICE" = 1 ]; then
		printf '  未安装 systemd 服务，手动启动:\n'
		printf '    runuser -u %s -- %s/switchyard -listen %s -sub-listen=%s -data %s -sing-box %s/sing-box\n' \
			"$SERVICE_USER" "$INSTALL_DIR" "$LISTEN_ADDR" "$SUB_ADDR" "$DATA_DIR" "$INSTALL_DIR"
	else
		printf '  状态 / 日志:  systemctl status %s   journalctl -u %s -f\n' "$SERVICE_NAME" "$SERVICE_NAME"
	fi
	if [ "$GATEWAY" = 1 ]; then
		printf -- '%s\n' "$(printf '%*s' "$width" '' | tr ' ' '-')"
		printf '  旁路由: 主机已准备好，下一步:\n'
		printf '    1. 打开管理面板 →「旁路由」→ 打开开关，确认主机检查都通过\n'
		printf '    2. 在要分流的设备上把「网关」和「DNS」都改成本机局域网 IP，\n'
		printf '       或在主路由的 DHCP 设置里把网关 + DNS 下发成本机 IP（整个局域网生效）\n'
		printf '    3. 建议在主路由上给这些设备做 DHCP 固定 IP（静态分配）\n'
		printf '    回滚: 把设备 / 主路由 DHCP 的网关和 DNS 改回主路由即可\n'
		if [ "$NO_SERVICE" = 1 ]; then
			printf '    注意: 没有 systemd 服务时需以 root（或带 CAP_NET_ADMIN）运行，\n'
			printf '          重启后重新执行 %s add\n' "${INSTALL_DIR}/${FORWARD_HELPER_NAME}"
		fi
	fi
	local extra=""
	[ "$NO_SERVICE" = 1 ] && extra=" --no-service"
	[ "$GATEWAY" = 1 ] && extra="${extra} --gateway"
	printf '  升级:  curl -fsSL %s/%s/raw/branch/main/install.sh | sudo bash -s -- --upgrade%s\n' "$REPO_HOST" "$REPO_PATH" "$extra"
	printf '  卸载:  sudo bash %s/install.sh --uninstall   （加 --purge 同时删除数据）\n' "$INSTALL_DIR"
	printf '  忘记密码:  %s   （按提示输入新密码）\n' "$(sy_cmd admin-password)"
	printf '%s%s%s\n\n' "$C_GREEN" "$bar" "$C_RESET"
	# Last block: the first-run setup link (unclaimed instance only).
	if [ -n "$SETUP_TOKEN" ]; then
		print_setup_box "$SETUP_TOKEN"
	fi
}

do_install() {
	resolve_settings
	local existing=0 arch
	if [ -f "${DATA_DIR}/switchyard.db" ]; then
		existing=1
	fi
	if [ "$ACTION" = "upgrade" ] && [ ! -x "${INSTALL_DIR}/switchyard" ]; then
		die "${INSTALL_DIR}/switchyard 不存在，无法升级；去掉 --upgrade 直接安装"
	fi
	if [ "$ACTION" != "upgrade" ]; then
		read_password
	fi
	resolve_version
	arch="$(detect_arch)"
	if [ -n "$PANEL_DIR" ]; then
		PANEL_TO="$VERSION"
		panel_status running
	fi

	if [ -x "${INSTALL_DIR}/switchyard" ]; then
		local cur
		cur="$("${INSTALL_DIR}/switchyard" -version 2>/dev/null | head -n 1 || true)"
		info "当前版本: ${cur:-未知} → 目标版本: ${VERSION}"
	else
		info "安装 Switchyard ${VERSION}（linux/${arch}）到 ${INSTALL_DIR}"
	fi

	if [ -n "$HANDOFF_PKG" ]; then
		PKG_DIR="$HANDOFF_PKG"
		ok "继续升级（安装包已下载并校验）"
	else
		fetch_release "$arch"
		handoff_to_package
	fi
	if [ ! -f "${PKG_DIR}/sing-box" ]; then
		fetch_sing_box "$arch"
	fi
	chmod 0755 "${PKG_DIR}/switchyard" "${PKG_DIR}/sing-box"
	"${PKG_DIR}/sing-box" version >/dev/null 2>&1 || die "sing-box 无法在本机运行（架构不匹配？）"

	ensure_user
	install -d -m 0755 "$INSTALL_DIR"
	install -d -m 0700 -o "$SERVICE_USER" -g "$SERVICE_USER" "$DATA_DIR"
	# Repair ownership after restores / manual edits (no-op normally).
	chown -R "${SERVICE_USER}:${SERVICE_USER}" "$DATA_DIR"
	chmod 0700 "$DATA_DIR"

	# --upgrade: keep the old binaries; rollback_upgrade restores them when
	# the new version does not come up.
	local rollback=0
	PREV_DB=0
	if [ "$ACTION" = "upgrade" ] && [ "$NO_SERVICE" = 0 ]; then
		keep_prev
		rollback=1
	fi
	install_bin "${PKG_DIR}/switchyard" "${INSTALL_DIR}/switchyard"
	install_if_changed 0755 "${PKG_DIR}/sing-box" "${INSTALL_DIR}/sing-box"
	if [ -f "${PKG_DIR}/libcronet.so" ]; then
		install_if_changed 0644 "${PKG_DIR}/libcronet.so" "${INSTALL_DIR}/libcronet.so"
	fi
	if [ -f "${PKG_DIR}/install.sh" ]; then
		install_bin "${PKG_DIR}/install.sh" "${INSTALL_DIR}/install.sh"
	fi
	ok "已安装 $("${INSTALL_DIR}/sing-box" version 2>/dev/null | head -n 1)"

	install_bin_link

	ACCOUNT_LINE="" SETUP_TOKEN="" ADMIN_NAME=""
	local account_set=0
	if [ "$ACTION" = "upgrade" ]; then
		[ -z "$PASSWORD" ] || warn "--upgrade 不修改密码，已忽略 --password"
	elif [ -n "$PASSWORD" ]; then
		set_password
		account_set=1
		if [ -n "$ADMIN_NAME" ]; then
			ACCOUNT_LINE="管理员账号：${ADMIN_NAME}（密码是你设置的那个）"
		else
			ACCOUNT_LINE="管理员账号：保持原用户名（密码已重置）"
		fi
	elif [ "$existing" = 1 ]; then
		info "检测到已有数据（${DATA_DIR}），保留原管理员账号；要重置请加 --password"
	fi

	if [ "$GATEWAY" = 1 ]; then
		setup_gateway
	else
		undo_gateway
	fi
	write_conf
	if [ "$NO_SERVICE" = 0 ]; then
		write_unit
		systemctl enable "$SERVICE_NAME" >/dev/null || die "systemctl enable ${SERVICE_NAME} 失败"
		if [ -f "$UPGRADE_PATH_FILE" ]; then
			systemctl enable --now "${UPGRADE_UNIT}.path" >/dev/null 2>&1 ||
				warn "systemctl enable ${UPGRADE_UNIT}.path 失败；面板里的一键升级不可用"
		fi
		if [ "$rollback" = 1 ]; then
			# keep the database as the old version knows it (the new one
			# migrates it on start); stopped first so the copy is consistent
			if [ -f "${DATA_DIR}/switchyard.db" ]; then
				request_handover
				systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
				if keep_prev_db; then
					PREV_DB=1
				else
					warn "没能备份数据库；新版本起不来时只回滚程序"
				fi
			fi
			request_handover
			if ! systemctl restart "$SERVICE_NAME" || ! wait_ready 60; then
				rollback_upgrade
			fi
		else
			request_handover
			systemctl restart "$SERVICE_NAME" || die "systemctl restart ${SERVICE_NAME} 失败；查看日志: journalctl -u ${SERVICE_NAME} -e"
			wait_ready || true
		fi
	else
		remove_upgrade_units
	fi
	# No account set by this run: claimed already ("保持不变") or show the
	# first-run setup link (after the service is up, so the server and the
	# installer print the same token).
	if [ "$account_set" = 0 ]; then
		fetch_setup_token
	fi
	print_summary
	panel_finish "done"
}

# panel_upgrade — --upgrade-from-panel (switchyard-upgrade.service, root):
# take the version from ${DATA_DIR}/upgrade/request and run a normal
# non-interactive --upgrade, logging to upgrade.log and reporting through
# status.json for the panel. Files in ${DATA_DIR}/upgrade belong to the
# service user and are only read / written as that user.
panel_upgrade() {
	[ "$(uname -s)" = "Linux" ] || die "仅支持 Linux（当前: $(uname -s)）"
	[ "$(id -u)" -eq 0 ] || die "请用 root 运行"
	DATA_DIR="${USER_DATA:-$(unit_arg -data)}"
	DATA_DIR="${DATA_DIR:-$(conf_get DATA_DIR)}"
	DATA_DIR="${DATA_DIR:-/var/lib/switchyard}"
	DATA_DIR="${DATA_DIR%/}"
	check_path "--data" "$DATA_DIR"
	local dir="${DATA_DIR}/upgrade" req="" cur_dir
	if [ -L "$dir" ] || [ ! -d "$dir" ]; then
		die "${dir} 不存在；重新运行一次安装脚本 --upgrade"
	fi
	if have flock; then
		exec 9>"$UPGRADE_LOCK"
		if ! flock -n 9; then
			info "已有一个升级在进行，忽略这次请求"
			exit 0
		fi
	fi
	req="$(run_as_service_user head -n 1 "${dir}/request" 2>/dev/null || true)"
	req="${req%$'\r'}"
	# the .path unit also fires when the request file is removed
	if [ -z "$req" ]; then
		run_as_service_user rm -f "${dir}/request" || true
		info "没有升级请求"
		exit 0
	fi

	cur_dir="${USER_DIR:-$(unit_bin_dir)}"
	cur_dir="${cur_dir:-$(conf_get INSTALL_DIR)}"
	PANEL_FROM="$("${cur_dir:-/opt/switchyard}/switchyard" -version 2>/dev/null | head -n 1 || true)"
	PANEL_TO="$req"
	PANEL_DIR="$dir"
	PANEL_ERR_FILE="$(mktemp)"
	# "running" before the request disappears: the panel never sees a gap in
	# which a new request could be written (and missed by the .path unit)
	panel_status running
	run_as_service_user rm -f "${dir}/request" || true
	# upgrade.log is written by the service user as well (tee); the journal
	# keeps a copy.
	# shellcheck disable=SC2016 # $1 is expanded by the inner sh
	run_as_service_user sh -c ': >"$1"' _ "${dir}/upgrade.log" || true
	exec 8>&1
	exec > >(run_as_service_user tee -a "${dir}/upgrade.log") 2>&1
	PANEL_TEE_PID=$!
	info "面板请求升级到 ${req}（$(date '+%Y-%m-%d %H:%M:%S')）"
	if [ "$req" != "latest" ] && ! [[ "$req" =~ $PANEL_TAG_RE ]]; then
		die "升级请求里的版本号无效"
	fi
	panel_status running

	ACTION="upgrade"
	ASSUME_YES=1
	VERSION=""
	[ "$req" = "latest" ] || VERSION="$req"
	preflight
	do_install
}

do_uninstall() {
	INSTALL_DIR="${USER_DIR:-$(unit_bin_dir)}"
	INSTALL_DIR="${INSTALL_DIR:-$(conf_get INSTALL_DIR)}"
	# Run as <dir>/install.sh next to the installed binary.
	if [ -z "$INSTALL_DIR" ] && [ -f "${BASH_SOURCE[0]:-}" ]; then
		local self_dir
		self_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
		[ -x "${self_dir}/switchyard" ] && INSTALL_DIR="$self_dir"
	fi
	INSTALL_DIR="${INSTALL_DIR:-/opt/switchyard}"
	DATA_DIR="${USER_DATA:-$(unit_arg -data)}"
	DATA_DIR="${DATA_DIR:-$(conf_get DATA_DIR)}"
	DATA_DIR="${DATA_DIR:-/var/lib/switchyard}"
	check_path "--dir" "$INSTALL_DIR"
	check_path "--data" "$DATA_DIR"

	# --purge only removes a directory that is recognisably ours.
	PURGE_DATA=0
	if [ "$PURGE" = 1 ] && [ -d "$DATA_DIR" ]; then
		if [ -f "${DATA_DIR}/switchyard.db" ] || dir_empty "$DATA_DIR"; then
			PURGE_DATA=1
		else
			warn "${DATA_DIR} 里没有 switchyard.db，不像 Switchyard 数据目录。现有内容:"
			list_dir "$DATA_DIR"
			die "拒绝删除 ${DATA_DIR}；确认无误请手动删除，或去掉 --purge 只卸载程序"
		fi
	fi

	if [ "$PURGE" = 1 ]; then
		confirm "将卸载 Switchyard 并删除数据目录 ${DATA_DIR}（节点、设备、配置全部丢失），确定？" ||
			die "已取消"
	else
		confirm "将卸载 Switchyard（保留数据目录 ${DATA_DIR}），确定？" || die "已取消"
	fi

	if [ -f "$UNIT_FILE" ]; then
		if has_systemd; then
			systemctl disable --now "$SERVICE_NAME" >/dev/null 2>&1 || true
		fi
		stop_leftover_sing_box
		rm -f "$UNIT_FILE"
		if has_systemd; then
			systemctl daemon-reload
			systemctl reset-failed "$SERVICE_NAME" >/dev/null 2>&1 || true
		fi
		ok "已移除 systemd 服务"
	fi
	remove_upgrade_units
	undo_gateway
	remove_lan_guard
	remove_singbox_table
	remove_bin_link
	rm -f "${INSTALL_DIR}/switchyard" "${INSTALL_DIR}/sing-box" "${INSTALL_DIR}/install.sh" \
		"${INSTALL_DIR}/switchyard.new" "${INSTALL_DIR}/sing-box.new" "${INSTALL_DIR}/libcronet.so" "${INSTALL_DIR}/libcronet.so.new" \
		"${INSTALL_DIR}/switchyard.prev" "${INSTALL_DIR}/sing-box.prev" "${INSTALL_DIR}/libcronet.so.prev"
	rmdir "$INSTALL_DIR" 2>/dev/null || true
	ok "已删除程序文件（${INSTALL_DIR}）"

	if [ "$PURGE" = 1 ]; then
		# install.conf only goes with the data: a plain reinstall after a
		# non-purge uninstall must find the old --data / --port again.
		rm -f "$CONF_FILE"
		rmdir "$(dirname "$CONF_FILE")" 2>/dev/null || true
		if [ "$PURGE_DATA" = 1 ]; then
			rm -rf -- "$DATA_DIR"
		fi
		if id -u "$SERVICE_USER" >/dev/null 2>&1; then
			if have userdel; then
				userdel "$SERVICE_USER" 2>/dev/null || true
			elif have deluser; then
				deluser "$SERVICE_USER" 2>/dev/null || true
			fi
		fi
		ok "已删除数据目录和 ${SERVICE_USER} 用户"
	else
		info "数据保留在 ${DATA_DIR}（安装参数保留在 ${CONF_FILE}，重装自动沿用）；彻底删除请加 --purge"
	fi
}

main() {
	if [ "$ACTION" = "panel-upgrade" ]; then
		panel_upgrade
		return
	fi
	preflight
	case "$ACTION" in
	uninstall) do_uninstall ;;
	*) do_install ;;
	esac
}

main
