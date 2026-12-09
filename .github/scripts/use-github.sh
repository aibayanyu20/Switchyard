#!/usr/bin/env bash
# Point a CI checkout at the GitHub mirror (aibayanyu20/Switchyard) instead of
# the Gitea home (git.lingyu.org.cn/yanyu/proxy-router), so GitHub builds look
# for releases, install.sh and upgrades on GitHub.
#
# Only the GitHub workflows run this, on their own throwaway checkout; the
# tracked files keep the Gitea URLs, so the Gitea releases are unaffected.
#
#   .github/scripts/use-github.sh [owner/repo]   (default: $GITHUB_REPOSITORY)
set -euo pipefail

REPO="${1:-${GITHUB_REPOSITORY:-aibayanyu20/Switchyard}}"
GITEA_HOST="https://git.lingyu.org.cn"
GITEA_REPO="yanyu/proxy-router"

GH_INSTALL="https://github.com/${REPO}/releases/latest/download/install.sh"
GH_API="https://api.github.com/repos/${REPO}/releases"

FILES=(install.sh internal/upgrade/upgrade.go web/src/utils/upgrade.ts Dockerfile)

for f in "${FILES[@]}"; do
	[ -f "$f" ] || { echo "missing $f" >&2; exit 1; }
	sed -i.bak \
		-e "s|${GITEA_HOST}/${GITEA_REPO}/raw/branch/main/install.sh|${GH_INSTALL}|g" \
		-e "s|${GITEA_HOST}/api/v1/repos/${GITEA_REPO}/releases|${GH_API}|g" \
		-e "s|${GITEA_HOST}/${GITEA_REPO}|https://github.com/${REPO}|g" \
		"$f"
	rm -f "$f.bak"
done

# install.sh builds its URLs from REPO_HOST / REPO_PATH.
sed -i.bak \
	-e "s|^REPO_HOST=\"${GITEA_HOST}\"|REPO_HOST=\"https://github.com\"|" \
	-e "s|^REPO_PATH=\"${GITEA_REPO}\"|REPO_PATH=\"${REPO}\"|" \
	-e 's|/raw/branch/main/install\.sh|/releases/latest/download/install.sh|g' \
	install.sh
rm -f install.sh.bak

# Fail loudly if a Gitea URL survived (the files changed upstream).
if grep -n "git\.lingyu\.org\.cn\|${GITEA_REPO}\|raw/branch/main" "${FILES[@]}"; then
	echo "use-github.sh: Gitea URLs left in the files above" >&2
	exit 1
fi
grep -q "^REPO_HOST=\"https://github.com\"" install.sh
grep -q "^REPO_PATH=\"${REPO}\"" install.sh
echo "Pointed install.sh, upgrade check and Dockerfile at github.com/${REPO}"
