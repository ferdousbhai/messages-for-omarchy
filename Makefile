# wacli needs cgo: the WhatsApp session store is SQLite (go-sqlite3). tgcli is
# pure Go and is built without it. sigcli is a module of its own (sigcli/) that
# needs Rust: `make build` and `make check` leave it alone; `make sigcli` and
# `make release-check` go there. The app (app/, the window over the three
# tools) is a Rust crate that needs GTK 4: `make app` and `make app-check`.
GO ?= go
# rustup's cargo is often not on PATH.
CARGO ?= $(shell command -v cargo || echo $(HOME)/.cargo/bin/cargo)
export CGO_ENABLED := 1
# GCC 15+ rejects go-sqlite3's C without this.
export CGO_CFLAGS := $(CGO_CFLAGS) -Wno-error=missing-braces

GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
DEADCODE := golang.org/x/tools/cmd/deadcode@v0.52.0

.PHONY: build test lint packaging widget check sigcli sigcli-check app app-check release-check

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
		packaging/PKGBUILD packaging/repo/test_builtin_key.sh packaging/repo/test_links.sh app/dev/qa.sh

## check: everything CI's Go-only job runs (no Rust needed)
check: lint test packaging build

## sigcli: compile sigcli/dist/sigcli (builds the pinned libsignal first: Rust, cmake, clang, protoc)
sigcli:
	$(MAKE) -C sigcli build

## sigcli-check: sigcli's own lint, tests and build (CI's sigcli job)
sigcli-check:
	$(MAKE) -C sigcli check

## app: compile app/target/release/messages (Rust and GTK 4)
app:
	cd app && $(CARGO) build --locked --release

## app-check: the app's formatting, clippy and tests, then the window itself
## driven by its QA scripts on a hidden display against stand-in tools
## (CI's app job; needs gtk4, which has gtk4-broadwayd, python3, and
## gst-plugins-base and gst-plugins-good, which play a script's recording)
app-check:
	cd app && $(CARGO) fmt --check
	cd app && $(CARGO) clippy --locked --all-targets --all-features -- -D warnings
	cd app && $(CARGO) test --locked
	cd app && $(CARGO) build --locked --features qa
	cd app && dev/qa.sh target/debug/messages dev/qa/*.jsonl

## release-check: what must pass before a version is tagged: check, sigcli's
## check, the app's, and the bar widget's where its tools are installed
release-check: check sigcli-check app-check
	@if command -v quickshell >/dev/null && command -v jq >/dev/null; then $(MAKE) widget; \
		else echo "release-check: skipped the bar widget (quickshell and jq are not both installed): run make widget where they are"; fi
