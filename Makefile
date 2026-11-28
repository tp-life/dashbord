.PHONY: dev dev-api dev-web build install-launchd uninstall-launchd test

dev-api:
	go run ./cmd/dashbord

dev-web:
	cd web && pnpm dev

build:
	cd web && pnpm build
	rm -rf internal/webui/dist
	cp -R web/dist internal/webui/dist
	go build -o bin/dashbord ./cmd/dashbord

test:
	go test ./...

install-launchd: build
	./scripts/install_launchd.sh

uninstall-launchd:
	./scripts/uninstall_launchd.sh
