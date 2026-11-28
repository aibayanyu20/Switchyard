#!/usr/bin/env bash
# Create (or reuse) a Gitea release for TAG and upload every file in DIR as an
# asset, replacing assets with the same name. Idempotent: safe to re-run.
#
#   GITEA_API=https://git.lingyu.org.cn/api/v1 GITEA_REPO=yanyu/proxy-router \
#   GITEA_TOKEN=… scripts/gitea-release.sh v1.2.3 dist [notes.md]
#
# Needs curl and node (for JSON handling). A tag containing "-" (v1.2.3-rc.1)
# is published as a prerelease.
set -euo pipefail

TAG="${1:?usage: gitea-release.sh TAG DIR [NOTES_FILE]}"
DIR="${2:?usage: gitea-release.sh TAG DIR [NOTES_FILE]}"
NOTES_FILE="${3:-}"
: "${GITEA_API:?GITEA_API is required}"
: "${GITEA_REPO:?GITEA_REPO is required (owner/repo)}"
: "${GITEA_TOKEN:?GITEA_TOKEN is required}"

API="${GITEA_API%/}/repos/${GITEA_REPO}"
AUTH=(-H "Authorization: token ${GITEA_TOKEN}")
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# json_get FILE EXPR — evaluate a JS expression against the parsed JSON (as "d").
json_get() {
	node -e 'const d=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const v=(new Function("d","return "+process.argv[2]))(d);if(v!==undefined&&v!==null)process.stdout.write(String(v))' "$1" "$2"
}

# api METHOD PATH [curl args…] — prints HTTP status, body goes to $TMP/body.
api() {
	local method="$1" path="$2"
	shift 2
	curl -sS -o "$TMP/body" -w '%{http_code}' -X "$method" "${AUTH[@]}" "$@" "${API}${path}"
}

prerelease=false
case "$TAG" in *-*) prerelease=true ;; esac

status="$(api GET "/releases/tags/${TAG}")"
if [ "$status" = "200" ]; then
	id="$(json_get "$TMP/body" 'd.id')"
	echo "release ${TAG} exists (id ${id})"
elif [ "$status" = "404" ]; then
	notes=""
	if [ -n "$NOTES_FILE" ] && [ -f "$NOTES_FILE" ]; then
		notes="$(cat "$NOTES_FILE")"
	fi
	TAG="$TAG" NOTES="$notes" PRE="$prerelease" node -e '
		process.stdout.write(JSON.stringify({
			tag_name: process.env.TAG, name: process.env.TAG, body: process.env.NOTES,
			draft: false, prerelease: process.env.PRE === "true",
		}))' >"$TMP/create.json"
	status="$(api POST "/releases" -H "Content-Type: application/json" --data-binary "@$TMP/create.json")"
	if [ "$status" != "201" ]; then
		echo "create release failed: HTTP ${status}: $(cat "$TMP/body")" >&2
		exit 1
	fi
	id="$(json_get "$TMP/body" 'd.id')"
	echo "created release ${TAG} (id ${id}, prerelease=${prerelease})"
else
	echo "look up release failed: HTTP ${status}: $(cat "$TMP/body")" >&2
	exit 1
fi

status="$(api GET "/releases/${id}/assets")"
[ "$status" = "200" ] || { echo "list assets failed: HTTP ${status}" >&2; exit 1; }
cp "$TMP/body" "$TMP/assets.json"

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

# upload_one FILE — skip when an asset with the same name and content exists,
# otherwise replace it.
upload_one() {
	local f="$1" name q old size url encoded
	name="$(basename "$f")"
	q="$(node -e 'process.stdout.write(JSON.stringify(process.argv[1]))' "$name")"
	old="$(json_get "$TMP/assets.json" "(d.find(a => a.name === ${q}) || {}).id")"
	if [ -n "$old" ]; then
		size="$(json_get "$TMP/assets.json" "(d.find(a => a.name === ${q}) || {}).size")"
		url="$(json_get "$TMP/assets.json" "(d.find(a => a.name === ${q}) || {}).browser_download_url")"
		if [ "$size" = "$(wc -c <"$f" | tr -d ' ')" ] && [ -n "$url" ] &&
			curl -fsSL "${AUTH[@]}" -o "$TMP/existing" "$url" &&
			[ "$(sha256_of "$TMP/existing")" = "$(sha256_of "$f")" ]; then
			echo "unchanged ${name}, skipped"
			return 0
		fi
		status="$(api DELETE "/releases/${id}/assets/${old}")"
		echo "replacing old asset ${name} (HTTP ${status})"
	fi
	encoded="$(node -e 'process.stdout.write(encodeURIComponent(process.argv[1]))' "$name")"
	status="$(api POST "/releases/${id}/assets?name=${encoded}" -F "attachment=@${f}")"
	if [ "$status" != "201" ]; then
		echo "upload ${name} failed: HTTP ${status}: $(cat "$TMP/body")" >&2
		exit 1
	fi
	echo "uploaded ${name}"
}

# checksums.txt goes last, so installers never see new sums next to old
# tarballs while a re-run is replacing assets.
for f in "$DIR"/*; do
	[ -f "$f" ] || continue
	[ "$(basename "$f")" = "checksums.txt" ] && continue
	upload_one "$f"
done
if [ -f "$DIR/checksums.txt" ]; then
	upload_one "$DIR/checksums.txt"
fi
