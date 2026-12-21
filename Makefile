.PHONY: plugin-sdk plugin-example e2e-plugins plan-check plan-check-e2e dev dev-api dev-web web build build-next run-next release package checksums clean version tag tag-patch tag-minor tag-major install-launchd uninstall-launchd test test-race desktop-backend dev-desktop build-desktop build-desktop-macos-universal test-desktop

# Version: from the current git tag (v1.2.3), else a describe string; override with `make release VERSION=v1.2.3`.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist
# Release targets (pure-Go SQLite, so CGO is off and cross-compiling just works).
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

# Side-by-side preview build ("dashbord-next"): uses a separate binary name, UI title, data dir,
# SQLite database file, lock file, session cookie, and listen port so it never touches ~/.dashbord/dashbord.db
# and can run simultaneously alongside an existing `dashbord` process for visual/functional comparison.
NEXT_BIN_NAME     ?= dashbord-next
NEXT_APP_ID       ?= dashbord-next
NEXT_APP_NAME     ?= Dashbord Next
NEXT_DATA_DIR     ?= .dashbord-next
NEXT_DB_FILE      ?= dashbord-next.db
NEXT_ADDR         ?= 127.0.0.1:9537
NEXT_CONSOLE_PORT ?= 9538
NEXT_LDFLAGS      := $(LDFLAGS) \
	-X 'dashbord/internal/config.AppID=$(NEXT_APP_ID)' \
	-X 'dashbord/internal/config.AppName=$(NEXT_APP_NAME)' \
	-X 'dashbord/internal/config.DefaultDataDirName=$(NEXT_DATA_DIR)' \
	-X 'dashbord/internal/config.DefaultDBFileName=$(NEXT_DB_FILE)' \
	-X 'dashbord/internal/config.DefaultListenAddr=$(NEXT_ADDR)' \
	-X 'dashbord/internal/config.DefaultConsolePort=$(NEXT_CONSOLE_PORT)' \
	-X 'dashbord/internal/datadir.DefaultLockFile=$(NEXT_APP_ID).lock'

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

# Local binary for this machine (classic `bin/dashbord`, uses ~/.dashbord/dashbord.db on 127.0.0.1:9527).
build: web
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/dashbord ./cmd/dashbord

# Isolated next-gen architecture preview binary (`bin/dashbord-next`, uses ~/.dashbord-next/dashbord-next.db on 127.0.0.1:9537).
build-next: web
	@mkdir -p bin
	go build -trimpath -ldflags "$(NEXT_LDFLAGS)" -o bin/$(NEXT_BIN_NAME) ./cmd/dashbord
	@echo "==> 已构建独立预览版: bin/$(NEXT_BIN_NAME)"
	@echo "    应用名称: $(NEXT_APP_NAME)"
	@echo "    默认监听: http://$(NEXT_ADDR)"
	@echo "    独立数据目录与数据库: ~/$(NEXT_DATA_DIR)/$(NEXT_DB_FILE)"

# Build (if needed) and immediately launch the isolated preview binary.
run-next: build-next
	./bin/$(NEXT_BIN_NAME)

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
# Workbench Host Kernel, Standalone Starter App & 1:1 Module Pilot Verification
# ---------------------------------------------------------------------------
.PHONY: build-workbench-web build-workbench-packages build-host build-starter build-pilot run-pilot test-kernel check-kernel-boundary build-desktop-brand export-starter-template

build-workbench-web:
	node scripts/build-workbench-web.mjs

build-workbench-packages:
	node scripts/build-workbench-packages.mjs

build-host:
	@mkdir -p bin
	cd pkg/workbench && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/workbench-host ./cmd/workbench-host

build-starter:
	@mkdir -p bin
	cd examples/starter-app && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/starter-app .

build-pilot: build-workbench-web
	@mkdir -p bin
	cd examples/schedule-workbench && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/schedule-workbench .
	@echo "==> 已构建候选 1（日程模块 1:1 纯新底座验证版）: bin/schedule-workbench"
	@echo "    默认监听: http://127.0.0.1:9547"
	@echo "    独立数据目录与数据库: ~/.schedule-workbench/schedule-workbench.db"

run-pilot: build-pilot
	./bin/schedule-workbench

test-kernel:
	cd pkg/workbench && go test ./...
	cd modules/schedule && go test ./...
	cd modules/notes && go test ./...
	cd modules/projects && go test ./...
	cd modules/devtools && go test ./...
	cd modules/github && go test ./...
	cd modules/hot && go test ./...
	cd modules/market && go test ./...
	cd modules/collect && go test ./...
	cd modules/assets && go test ./...
	cd modules/practice && go test ./...
	cd modules/codelab && go test ./...
	cd modules/books && go test ./...
	cd modules/rss && go test ./...
	cd modules/push && go test ./...
	cd modules/warnings && go test ./...
	cd modules/hostkit && go test ./...
	cd modules/localsvc && go test ./...
	cd modules/frp && go test ./...
	cd modules/deploy && go test ./...
	cd examples/starter-app && go test ./...

check-kernel-boundary:
	node scripts/check-kernel-boundary.mjs

build-desktop-brand:
	node scripts/build-desktop-brand.mjs $(BRAND_ARGS)

export-starter-template:
	node scripts/export-starter-template.mjs --out $(DIST)/workbench-starter-template


