.PHONY: dev dev-api dev-web build install-launchd uninstall-launchd test test-race

dev-api:
	go run ./cmd/dashbord

dev-web:
	cd web && pnpm dev

build:
	cd web && pnpm build
	rm -rf internal/webui/dist
	cp -R web/dist internal/webui/dist
	touch internal/webui/dist/.gitkeep
	go build -o bin/dashbord ./cmd/dashbord

test:
	go test ./...

test-race:
	go test -race ./...

install-launchd: build
	./scripts/install_launchd.sh

uninstall-launchd:
	./scripts/uninstall_launchd.sh
