# wacli needs cgo: the WhatsApp session store is SQLite (go-sqlite3). tgcli is
# pure Go and is built without it. sigcli is a module of its own (sigcli/) that
# needs Rust: `make build` and `make check` leave it alone; `make sigcli` and
# `make release-check` go there.
GO ?= go
export CGO_ENABLED := 1
# GCC 15+ rejects go-sqlite3's C without this.
export CGO_CFLAGS := $(CGO_CFLAGS) -Wno-error=missing-braces

GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
DEADCODE := golang.org/x/tools/cmd/deadcode@v0.52.0

.PHONY: build test lint packaging widget check sigcli sigcli-check release-check

## build: compile dist/wacli and dist/tgcli
build:
	$(GO) build -o dist/wacli ./cmd/wacli
	CGO_ENABLED=0 $(GO) build -o dist/tgcli ./cmd/tgcli

## test: unit tests (race detector), the readable error for a wacli built
## without cgo, and tgcli built without cgo, with and without a built-in app key
test:
	$(GO) test -race ./...
	CGO_ENABLED=0 $(GO) build -o /dev/null ./cmd/wacli 2>&1 | grep -q wacli_requires_cgo_enabled_1_for_go_sqlite3
	GO='$(GO)' bash packaging/repo/test_builtin_key.sh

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

## packaging: installer, release, automatic-release, package-build and link-check script tests (no system changes; needs cc and readelf)
packaging:
	bash packaging/repo/test.sh
	bash packaging/repo/test_links.sh
	python3 packaging/repo/test_arch.py
	python3 packaging/repo/test_auto_release.py
	bash -n bin/build-package bin/arch-run bin/release bin/verify-release bin/tgcli-builtin-key bin/tgcli-key-source bin/auto-release bin/verify-bootstrap bin/check-links plugin/setup.sh \
		packaging/PKGBUILD packaging/repo/test_builtin_key.sh packaging/repo/test_links.sh

## check: everything CI's Go-only job runs (no Rust needed)
check: lint test packaging build

## sigcli: compile sigcli/dist/sigcli (builds the pinned libsignal first: Rust, cmake, clang, protoc)
sigcli:
	$(MAKE) -C sigcli build

## sigcli-check: sigcli's own lint, tests and build (CI's sigcli job)
sigcli-check:
	$(MAKE) -C sigcli check

## release-check: what must pass before a version is tagged: check, sigcli's
## check, and the bar widget's where its tools are installed
release-check: check sigcli-check
	@if command -v quickshell >/dev/null && command -v jq >/dev/null; then $(MAKE) widget; \
		else echo "release-check: skipped the bar widget (quickshell and jq are not both installed): run make widget where they are"; fi
