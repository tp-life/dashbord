.PHONY: plugin-sdk plugin-example e2e-plugins plan-check plan-check-e2e dev dev-api dev-web web build release package checksums clean version tag tag-patch tag-minor tag-major install-launchd uninstall-launchd test test-race desktop-backend dev-desktop build-desktop build-desktop-macos-universal test-desktop

# Version: from the current git tag (v1.2.3), else a describe string; override with `make release VERSION=v1.2.3`.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist
# Release targets (pure-Go SQLite, so CGO is off and cross-compiling just works).
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

dev-api:
	go run ./cmd/dashbord

# Desktop shell (docs/plans/desktop-app.md). The Go backend is bundled as a Tauri externalBin named
# after the Rust target triple; DESKTOP_GOOS/DESKTOP_GOARCH cross-compile it for another target.
DESKTOP_TRIPLE ?= $(shell rustc -vV 2>/dev/null | sed -n 's/^host: //p')
DESKTOP_BACKEND = desktop/src-tauri/binaries/dashbord-backend-$(DESKTOP_TRIPLE)

desktop-backend: web
	@test -n "$(DESKTOP_TRIPLE)" || { echo "rustc not found: install Rust or set DESKTOP_TRIPLE"; exit 1; }
	CGO_ENABLED=0 GOOS=$(DESKTOP_GOOS) GOARCH=$(DESKTOP_GOARCH) go build -trimpath -ldflags "$(LDFLAGS)" -o $(DESKTOP_BACKEND) ./cmd/dashbord

dev-desktop: desktop-backend
	cd desktop && pnpm install --frozen-lockfile && pnpm tauri dev

# Bundle version from the git tag (v1.2.3 → 1.2.3); untagged builds keep tauri.conf.json's version.
DESKTOP_VERSION = $(patsubst v%,%,$(filter v%,$(VERSION)))
DESKTOP_CONFIG = $(if $(DESKTOP_VERSION),--config '{"version":"$(DESKTOP_VERSION)"}')

build-desktop: desktop-backend
	cd desktop && pnpm install --frozen-lockfile && pnpm tauri build $(DESKTOP_CONFIG) $(DESKTOP_BUNDLES)

# macOS universal app: lipo the two Go builds into the externalBin Tauri expects for
# --target universal-apple-darwin (both Rust targets must be installed).
build-desktop-macos-universal: web
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o desktop/src-tauri/binaries/dashbord-backend-aarch64-apple-darwin ./cmd/dashbord
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o desktop/src-tauri/binaries/dashbord-backend-x86_64-apple-darwin ./cmd/dashbord
	lipo -create -output desktop/src-tauri/binaries/dashbord-backend-universal-apple-darwin \
		desktop/src-tauri/binaries/dashbord-backend-aarch64-apple-darwin desktop/src-tauri/binaries/dashbord-backend-x86_64-apple-darwin
	cd desktop && pnpm install --frozen-lockfile && pnpm tauri build --target universal-apple-darwin $(DESKTOP_CONFIG)

test-desktop:
	cd desktop/src-tauri && cargo test

dev-web:
	cd web && pnpm dev

# Build the frontend and copy it where the Go binary embeds it. Scripts, styles and pdf.js data are embedded
# gzipped only (internal/webui serves them as they are); fonts and images are already compressed.
web:
	cd web && pnpm install --frozen-lockfile && pnpm build
	rm -rf internal/webui/dist
	cp -R web/dist internal/webui/dist
	find internal/webui/dist/assets internal/webui/dist/pdfjs -type f ! -name '*.woff2' ! -name '*.png' -exec gzip -9nf {} +
	touch internal/webui/dist/.gitkeep

# Local binary for this machine.
build: web
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/dashbord ./cmd/dashbord

# Cross-compile every platform into dist/ (frontend built once).
release: web
	@rm -rf $(DIST) && mkdir -p $(DIST)
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		name=dashbord_$(VERSION)_$${os}_$${arch}; \
		echo "==> $$name"; \
		mkdir -p $(DIST)/$$name; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$$name/dashbord ./cmd/dashbord; \
		cp README.md $(DIST)/$$name/; \
	done
	@$(MAKE) --no-print-directory package checksums

# Archive each platform directory as .tar.gz.
package:
	@cd $(DIST) && for d in dashbord_*/; do \
		d=$${d%/}; tar -czf $$d.tar.gz $$d && rm -rf $$d; \
	done

checksums:
	@cd $(DIST) && (command -v sha256sum >/dev/null && sha256sum *.tar.gz || shasum -a 256 *.tar.gz) > checksums.txt
	@cat $(DIST)/checksums.txt

version:
	@echo $(VERSION)

# Cut a release tag and push it; the push triggers the GitHub release workflow.
#   make tag                 bump patch from the latest v* tag (first release: v0.1.0)
#   make tag TAG=v1.2.3      explicit tag
#   make tag BUMP=minor PRE=rc.1   -> v1.3.0-rc.1 (pre-release)
#   YES=1 skips the prompt; ALLOW_ANY_BRANCH=1 allows tagging outside main.
tag:
	@./scripts/release_tag.sh

tag-patch:
	@BUMP=patch ./scripts/release_tag.sh

tag-minor:
	@BUMP=minor ./scripts/release_tag.sh

tag-major:
	@BUMP=major ./scripts/release_tag.sh

clean:
	rm -rf bin $(DIST) web/dist
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete 2>/dev/null || true

test:
	go test ./...

test-race:
	go test -race ./...

install-launchd: build
	./scripts/install_launchd.sh

uninstall-launchd:
	./scripts/uninstall_launchd.sh

# Frontend plugin SDK type declarations (sdk/dashbord-plugin-sdk.d.ts) from web/src/plugins/types.ts.
plugin-sdk:
	scripts/gen-plugin-sdk.sh

# Zip the demo plugins (install them from 扩展中心 · 前端插件 · 本地 zip).
plugin-example:
	@mkdir -p $(DIST)
	cd examples/plugins && for p in pomodoro-player activity-heatmap dev-toolbox; do rm -f ../../$(DIST)/$$p.zip && zip -qr ../../$(DIST)/$$p.zip $$p && echo "wrote $(DIST)/$$p.zip"; done

# Browser end-to-end check of the plugin system (two synced instances + headless Chrome).
e2e-plugins: build plugin-example
	node scripts/e2e-plugins.mjs --bin bin/dashbord --zip $(DIST)/pomodoro-player.zip

# Plan traceability: every §1–§8 section of the plugin plan mapped to passing tests
# (docs/plans/plugin-plan-coverage.json). plan-check-e2e also runs the browser suite.
plan-check:
	node scripts/plan-check.mjs

plan-check-e2e: build plugin-example
	node scripts/plan-check.mjs --e2e
# ---------------------------------------------------------------------------
# Workbench Host Kernel & Standalone Starter App (Phase 0 White-Label Kernel)
# ---------------------------------------------------------------------------
.PHONY: build-workbench-web build-host build-starter test-kernel check-kernel-boundary

build-workbench-web:
	node scripts/build-workbench-web.mjs

build-host:
	@mkdir -p bin
	cd pkg/workbench && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/workbench-host ./cmd/workbench-host

build-starter:
	@mkdir -p bin
	cd examples/starter-app && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/starter-app .

test-kernel:
	cd pkg/workbench && go test ./...
	cd examples/starter-app && go test ./...

check-kernel-boundary:
	node scripts/check-kernel-boundary.mjs
