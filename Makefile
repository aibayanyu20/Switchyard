# Switchyard build helpers.
#
#   make web      build the Vue UI (pnpm) and copy it into internal/webui/dist
#   make build    build bin/switchyard (embeds whatever is in internal/webui/dist)
#   make all      web + build
#   make test     go test ./...
#   make release  cross-build linux/amd64 + linux/arm64 tarballs into dist/
#                 (run "make web" first; downloads sing-box from GitHub)
#
# Development (two terminals):
#   1) go run ./cmd/switchyard -data ./data        # API on :8880
#   2) cd web && pnpm dev                          # Vite on :5173, proxies /api to :8880
# Set SWITCHYARD_ADMIN_PASSWORD=... for the first run, or use the setup page.
#
# Release variables:
#   VERSION=v1.2.3            default: git describe --tags --always --dirty (or "dev")
#   SING_BOX_VERSION=1.14.6   sing-box bundled into the tarballs
#   SING_BOX_SHA256_amd64=…   expected sha256 of sing-box-<ver>-linux-amd64.tar.gz
#   SING_BOX_SHA256_arm64=…   (pinned for the default version; set both when
#                             changing SING_BOX_VERSION, the build fails otherwise)
#   GITHUB_MIRROR=https://ghfast.top/   optional prefix for the GitHub download URL
#   SING_BOX_CACHE=/some/dir  keeps the sing-box tarballs: a copy there is used only
#                             if it matches the pinned sha256 (otherwise downloaded
#                             again and replaced); a verified download is stored there
#   RELEASE_ARCHES="amd64 arm64"

GO       ?= go
PNPM     ?= pnpm
BIN      ?= bin/switchyard
WEBUI    := internal/webui/dist
DIST     ?= dist

VERSION          ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
SING_BOX_VERSION ?= 1.14.6
GITHUB_MIRROR    ?=
RELEASE_ARCHES   ?= amd64 arm64
# sha256 of the official GitHub release assets of sing-box 1.14.6 (GitHub
# release asset digests). A mirror download must match these; a SING_BOX_CACHE
# copy that does not is downloaded again.
SING_BOX_SHA256_amd64 ?= 273e16c1c7881bee94d71e2e38f5bbb5e14971995fd8dd4e145394bf6d23311b
SING_BOX_SHA256_arm64 ?= 7c38264607307de3d2d715f231833b329d84720da4cfd820400ff7ec7ca0d5ea

# Reproducible tarballs: fixed mtime (commit time), owner and order, gzip -n.
# Needs GNU tar (Linux; on macOS: brew install gnu-tar, picked up as gtar).
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 0)
TAR      ?= $(shell command -v gtar >/dev/null 2>&1 && echo gtar || echo tar)
TAR_REPRO := $(shell $(TAR) --version 2>/dev/null | grep -q 'GNU tar' && echo 1)
ifeq ($(TAR_REPRO),1)
TAR_FLAGS := --sort=name --mtime=@$(SOURCE_DATE_EPOCH) --owner=0 --group=0 --numeric-owner --format=gnu
else
TAR_FLAGS :=
endif
LDFLAGS          := -s -w -X main.version=$(VERSION)

# sha256 tool: sha256sum on Linux, shasum -a 256 on macOS (same output format).
SHA256   := $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo "shasum -a 256")

# macOS tar: no AppleDouble files / xattr headers in the tarballs.
export COPYFILE_DISABLE := 1

.PHONY: all web agent build test vet run clean docker release version

all: web build

version:
	@echo $(VERSION)

web:
	cd web && $(PNPM) install --frozen-lockfile && $(PNPM) build
	find $(WEBUI) -mindepth 1 ! -name .keep -exec rm -rf {} +
	cp -R web/dist/. $(WEBUI)/
	touch $(WEBUI)/.keep

# agent: the usage collector (cmd/sy-agent) for both server arches, embedded
# into switchyard (internal/relay/agentbin) and uploaded on server deploys.
agent:
	@set -e; for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags "-s -w" -o internal/relay/agentbin/sy-agent-linux-$$arch ./cmd/sy-agent; \
		gzip -n -9 -f internal/relay/agentbin/sy-agent-linux-$$arch; \
	done

build: agent
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/switchyard

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

run: build
	./$(BIN) -data ./data

docker:
	docker build --build-arg VERSION=$(VERSION) -t switchyard:latest .

# release: one tarball per arch + checksums.txt. Each tarball unpacks into
# switchyard_<version>_linux_<arch>/ with switchyard, sing-box, README.md, install.sh.
release: agent
	@test -f $(WEBUI)/index.html || { echo "internal/webui/dist is empty: run 'make web' first" >&2; exit 1; }
	rm -rf $(DIST)
	mkdir -p $(DIST)/.cache
	@[ "$(TAR_REPRO)" = 1 ] || echo "warning: $(TAR) is not GNU tar; tarballs will not be reproducible (install gnu-tar)" >&2
	@set -e; for arch in $(RELEASE_ARCHES); do \
		name=switchyard_$(VERSION)_linux_$$arch; \
		stage=$(DIST)/.stage/$$name; \
		echo ">> $$name"; \
		mkdir -p $$stage; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$stage/switchyard ./cmd/switchyard; \
		sb=$(DIST)/.cache/sing-box-$(SING_BOX_VERSION)-linux-$$arch.tar.gz; \
		url="$(GITHUB_MIRROR)https://github.com/SagerNet/sing-box/releases/download/v$(SING_BOX_VERSION)/sing-box-$(SING_BOX_VERSION)-linux-$$arch.tar.gz"; \
		cached=$${SING_BOX_CACHE:-}/sing-box-$(SING_BOX_VERSION)-linux-$$arch.tar.gz; \
		case $$arch in amd64) want="$(SING_BOX_SHA256_amd64)";; arm64) want="$(SING_BOX_SHA256_arm64)";; *) want="";; esac; \
		[ -n "$$want" ] || { echo "no pinned sha256 for sing-box linux-$$arch: set SING_BOX_SHA256_$$arch" >&2; exit 1; }; \
		fromcache=0; \
		if [ -n "$${SING_BOX_CACHE:-}" ] && [ -f "$$cached" ]; then \
			if [ "$$($(SHA256) "$$cached" | cut -d' ' -f1)" = "$$want" ]; then fromcache=1; echo "   using $$cached"; cp "$$cached" $$sb; \
			else echo "   ignoring $$cached (sha256 mismatch), downloading again"; fi; \
		fi; \
		if [ $$fromcache = 0 ]; then echo "   downloading $$url"; curl -fL --retry 3 --connect-timeout 20 -o $$sb "$$url"; fi; \
		got=$$($(SHA256) $$sb | cut -d' ' -f1); \
		if [ "$$got" != "$$want" ]; then echo "sha256 mismatch for $$sb: got $$got, want $$want (SING_BOX_SHA256_$$arch)" >&2; exit 1; fi; \
		echo "   sha256 ok $$got"; \
		if [ -n "$${SING_BOX_CACHE:-}" ] && [ $$fromcache = 0 ]; then \
			mkdir -p "$${SING_BOX_CACHE}" && cp $$sb "$$cached.part" && mv -f "$$cached.part" "$$cached" && echo "   saved to $$cached"; fi; \
		tar -xzf $$sb -C $(DIST)/.cache; \
		cp $(DIST)/.cache/sing-box-$(SING_BOX_VERSION)-linux-$$arch/sing-box $$stage/sing-box; \
		if [ -f $(DIST)/.cache/sing-box-$(SING_BOX_VERSION)-linux-$$arch/libcronet.so ]; then \
			cp $(DIST)/.cache/sing-box-$(SING_BOX_VERSION)-linux-$$arch/libcronet.so $$stage/libcronet.so; chmod 0644 $$stage/libcronet.so; fi; \
		chmod 0755 $$stage/switchyard $$stage/sing-box; \
		cp README.md install.sh $$stage/; \
		chmod 0644 $$stage/README.md; chmod 0755 $$stage/install.sh; \
		$(TAR) $(TAR_FLAGS) -C $(DIST)/.stage -cf - $$name | gzip -n -9 > $(DIST)/$$name.tar.gz; \
	done
	cd $(DIST) && $(SHA256) switchyard_$(VERSION)_linux_*.tar.gz > checksums.txt
	rm -rf $(DIST)/.stage $(DIST)/.cache
	@cat $(DIST)/checksums.txt

clean:
	rm -rf bin web/dist $(DIST)
	find $(WEBUI) -mindepth 1 ! -name .keep -exec rm -rf {} +
