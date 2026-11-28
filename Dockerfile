# syntax=docker/dockerfile:1

# ---- web UI ----
FROM node:22-alpine AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

# ---- Go binary ----
FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN find internal/webui/dist -mindepth 1 ! -name .keep -exec rm -rf {} +
COPY --from=web /src/web/dist/ internal/webui/dist/
RUN go build -trimpath -ldflags "-s -w" -o /out/switchyard ./cmd/switchyard

# ---- sing-box ----
FROM ghcr.io/sagernet/sing-box:v1.14.6 AS singbox

# ---- runtime ----
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
COPY --from=singbox /usr/local/bin/sing-box /usr/local/bin/sing-box
COPY --from=build /out/switchyard /usr/local/bin/switchyard
VOLUME ["/data"]
EXPOSE 8880 1080
ENTRYPOINT ["/usr/local/bin/switchyard"]
CMD ["-data", "/data", "-sing-box", "/usr/local/bin/sing-box"]
