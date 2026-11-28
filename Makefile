# Switchyard build helpers.
#
#   make web    build the Vue UI (pnpm) and copy it into internal/webui/dist
#   make build  build bin/switchyard (embeds whatever is in internal/webui/dist)
#   make all    web + build
#   make test   go test ./...
#
# Development (two terminals):
#   1) go run ./cmd/switchyard -data ./data        # API on :8880
#   2) cd web && pnpm dev                          # Vite on :5173, proxies /api to :8880
# Set SWITCHYARD_ADMIN_PASSWORD=... for the first run, or use the setup page.

GO       ?= go
PNPM     ?= pnpm
BIN      ?= bin/switchyard
WEBUI    := internal/webui/dist

.PHONY: all web build test vet run clean docker

all: web build

web:
	cd web && $(PNPM) install --frozen-lockfile && $(PNPM) build
	find $(WEBUI) -mindepth 1 ! -name .keep -exec rm -rf {} +
	cp -R web/dist/. $(WEBUI)/
	touch $(WEBUI)/.keep

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/switchyard

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

run: build
	./$(BIN) -data ./data

docker:
	docker build -t switchyard:latest .

clean:
	rm -rf bin web/dist
	find $(WEBUI) -mindepth 1 ! -name .keep -exec rm -rf {} +
