.PHONY: dev dev-api dev-web web build release package checksums clean version install-launchd uninstall-launchd test test-race

# Version: from the current git tag (v1.2.3), else a describe string; override with `make release VERSION=v1.2.3`.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist
# Release targets (pure-Go SQLite, so CGO is off and cross-compiling just works).
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

dev-api:
	go run ./cmd/dashbord

dev-web:
	cd web && pnpm dev

# Build the frontend and copy it where the Go binary embeds it.
web:
	cd web && pnpm install --frozen-lockfile && pnpm build
	rm -rf internal/webui/dist
	cp -R web/dist internal/webui/dist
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
