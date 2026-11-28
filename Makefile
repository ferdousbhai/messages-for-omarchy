# wacli needs cgo: the WhatsApp session store is SQLite (go-sqlite3).
GO ?= go
export CGO_ENABLED := 1
# GCC 15+ rejects go-sqlite3's C without this.
export CGO_CFLAGS := $(CGO_CFLAGS) -Wno-error=missing-braces

GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
DEADCODE := golang.org/x/tools/cmd/deadcode@v0.52.0

.PHONY: build test lint packaging widget check

## build: compile dist/wacli
build:
	$(GO) build -o dist/wacli ./cmd/wacli

## test: unit tests (race detector) and the readable error for builds
## without cgo
test:
	$(GO) test -race ./...
	CGO_ENABLED=0 $(GO) build -o /dev/null ./cmd/wacli 2>&1 | grep -q wacli_requires_cgo_enabled_1_for_go_sqlite3

## lint: formatting, vet, unreachable code, known vulnerabilities
lint:
	@test -z "$$(gofmt -l cmd internal skills)" || { gofmt -l cmd internal skills; exit 1; }
	$(GO) vet ./...
	$(GO) mod tidy -diff
	@out=$$($(GO) run $(DEADCODE) ./... && $(GO) run $(DEADCODE) -test ./...); \
		if [ -n "$$out" ]; then echo "$$out"; exit 1; fi
	$(GO) run $(GOVULNCHECK) ./...

## widget: lint the Omarchy bar widget and run it headless (needs quickshell, qmllint, jq)
widget:
	scripts/bar-widget.sh

## packaging: installer, release and package-build script tests (no system changes)
packaging:
	bash packaging/repo/test.sh
	python3 packaging/repo/test_arch.py
	bash -n bin/build-package bin/arch-run bin/release bin/verify-release packaging/PKGBUILD

## check: everything CI runs
check: lint test packaging build
