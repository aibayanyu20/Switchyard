# syntax=docker/dockerfile:1
#
# docker build --build-arg VERSION=v0.3.0 -t switchyard .
#
# Build args:
#   VERSION         injected as main.version (default "dev")
#   SING_BOX_IMAGE  image to copy /usr/local/bin/sing-box from; override when
#                   ghcr.io is slow, e.g. a mirror of ghcr.io/sagernet/sing-box
#   GOPROXY         Go module proxy
#   NPM_REGISTRY    npm registry (e.g. https://registry.npmmirror.com/)
#   PNPM_VERSION    pinned pnpm (pnpm 11 enforces minimumReleaseAge on the lockfile)
#   NODE_IMAGE / GO_IMAGE / RUNTIME_IMAGE  base images (for mirrors)
#
# Runtime: the entrypoint chowns /data and drops to uid/gid 10001
# ("switchyard"). Ports 8880 (panel) and 1080 (proxy) need no extra
# capabilities. To bind ports < 1024 with network_mode: host either set
# SWITCHYARD_RUN_AS_ROOT=1 or run with --sysctl net.ipv4.ip_unprivileged_port_start=0
# (bridge networking only).
#
# 旁路由 (gateway mode, v0.5) needs network_mode: host, cap_add: [NET_ADMIN],
# devices: ["/dev/net/tun:/dev/net/tun"], net.ipv4.ip_forward=1 on the HOST,
# and SWITCHYARD_GATEWAY=1 (keeps root so the sing-box child gets
# CAP_NET_ADMIN). See docker-compose.gateway.yml. iptables / nftables are only
# used read-only by the preflight checks and for crash cleanup.

ARG NODE_IMAGE=node:22-alpine
ARG GO_IMAGE=golang:1.26-alpine
ARG RUNTIME_IMAGE=alpine:3.22
ARG SING_BOX_IMAGE=ghcr.io/sagernet/sing-box:v1.14.6

# ---- web UI (built once on the build platform) ----
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ARG PNPM_VERSION=10.34.9
ARG NPM_REGISTRY=https://registry.npmjs.org/
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@${PNPM_VERSION} --activate
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm config set registry ${NPM_REGISTRY} && pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# ---- Go binary (cross-compiled, no QEMU needed) ----
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG GOPROXY=https://proxy.golang.org,direct
ENV CGO_ENABLED=0 GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
# Go module + build caches live in BuildKit cache mounts: a builder that keeps its
# state (the release workflow does) recompiles only what changed.
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN mkdir -p internal/webui/dist \
 && find internal/webui/dist -mindepth 1 ! -name .keep -exec rm -rf {} +
COPY --from=web /src/web/dist/ internal/webui/dist/
# usage agent for self-hosted servers (both server arches, embedded)
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    for a in amd64 arm64; do \
      GOOS=linux GOARCH=$a go build -trimpath -ldflags "-s -w" -o internal/relay/agentbin/sy-agent-linux-$a ./cmd/sy-agent \
      && gzip -n -9 -f internal/relay/agentbin/sy-agent-linux-$a; \
    done
# Declared only here: every declared ARG is part of the cache key of each later
# RUN, so the steps above stay cached across versions and are shared by both
# target platforms.
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" -o /out/switchyard ./cmd/switchyard

# ---- sing-box ----
FROM ${SING_BOX_IMAGE} AS singbox

# ---- runtime ----
FROM ${RUNTIME_IMAGE}
RUN apk add --no-cache ca-certificates tzdata su-exec iptables nftables \
 && addgroup -S -g 10001 switchyard \
 && adduser -S -D -H -u 10001 -G switchyard -h /data -s /sbin/nologin switchyard \
 && mkdir -p /data && chown switchyard:switchyard /data && chmod 0700 /data
# after the RUN above, so a new version does not invalidate it
ARG VERSION=dev
LABEL org.opencontainers.image.title="switchyard" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://git.lingyu.org.cn/yanyu/proxy-router"
COPY --from=singbox /usr/local/bin/sing-box /usr/local/bin/sing-box
COPY --from=build /out/switchyard /usr/local/bin/switchyard
COPY scripts/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
VOLUME ["/data"]
EXPOSE 8880 8881 1080
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s \
  CMD wget -qO- http://127.0.0.1:8880/api/auth/state >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh", "/usr/local/bin/switchyard"]
CMD ["-data", "/data", "-sing-box", "/usr/local/bin/sing-box"]
