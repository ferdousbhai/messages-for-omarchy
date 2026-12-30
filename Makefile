# wacli needs cgo: the WhatsApp session store is SQLite (go-sqlite3). tgcli is
# pure Go and is built without it. sigcli is a module of its own (sigcli/) that
# needs Rust: `make build` and `make check` leave it alone; `make sigcli` and
# `make release-check` go there. gmsgcli and imsgcli share one too (texts/), pure Go. The app (app/, the window over the three
# tools) is a Rust crate that needs GTK 4: `make app` and `make app-check`.
GO ?= go
# rustup's cargo is often not on PATH.
CARGO ?= $(shell command -v cargo || echo $(HOME)/.cargo/bin/cargo)
export CGO_ENABLED := 1
# GCC 15+ rejects go-sqlite3's C without this.
export CGO_CFLAGS := $(CGO_CFLAGS) -Wno-error=missing-braces

GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
DEADCODE := golang.org/x/tools/cmd/deadcode@v0.52.0

.PHONY: build test lint deps packaging widget check sigcli sigcli-check texts texts-check app app-check release-check

## build: compile dist/wacli and dist/tgcli
build:
	@mkdir -p dist; p1=""; p2=""; \
		trap 'kill $$p1 $$p2 2>/dev/null || true' EXIT; \
		$(GO) build -o dist/wacli ./cmd/wacli & p1=$$!; \
		CGO_ENABLED=0 $(GO) build -o dist/tgcli ./cmd/tgcli & p2=$$!; \
		rc=0; \
		wait "$$p1" || rc=1; p1=""; \
		wait "$$p2" || rc=1; p2=""; \
		exit "$$rc"

## test: unit tests (race detector), the readable error for a wacli built
## without cgo, and tgcli built without cgo, with and without a built-in app key
test:
	@set -u; tmp=$$(mktemp -d); p2=""; p3=""; \
		trap 'kill $$p2 $$p3 2>/dev/null || true; rm -rf "$$tmp"' EXIT; \
		(CGO_ENABLED=0 $(GO) build -o /dev/null ./cmd/wacli 2>&1 | grep -q wacli_requires_cgo_enabled_1_for_go_sqlite3) >"$$tmp/2.out" 2>&1 & p2=$$!; \
		GO='$(GO)' bash packaging/repo/test_builtin_key.sh >"$$tmp/3.out" 2>&1 & p3=$$!; \
		rc=0; \
		$(GO) test -race ./... || rc=1; \
		wait "$$p2" || { echo "test: wacli built without cgo did not report wacli_requires_cgo_enabled_1_for_go_sqlite3" >&2; rc=1; }; p2=""; \
		wait "$$p3" || rc=1; p3=""; \
		cat "$$tmp/2.out" "$$tmp/3.out"; \
		exit "$$rc"

## deps: enforce minimal-dependency budgets across go.mod, {sigcli,texts}/go.mod, and app/Cargo.{toml,lock}
deps:
	bin/check-deps

## lint: formatting, vet, unreachable code, known vulnerabilities, dependency budget
lint: deps
	@test -z "$$(gofmt -l cmd internal skills)" || { gofmt -l cmd internal skills; exit 1; }
	$(GO) mod tidy -diff
	@set -u; tmp=$$(mktemp -d); p1=""; p2=""; p3=""; p4=""; \
		trap 'kill $$p1 $$p2 $$p3 $$p4 2>/dev/null || true; rm -rf "$$tmp"' EXIT; \
		$(GO) vet ./... >"$$tmp/1.out" 2>&1 & p1=$$!; \
		$(GO) run $(DEADCODE) ./... >"$$tmp/2.out" 2>"$$tmp/2.err" & p2=$$!; \
		$(GO) run $(DEADCODE) -test ./... >"$$tmp/3.out" 2>"$$tmp/3.err" & p3=$$!; \
		$(GO) run $(GOVULNCHECK) ./... >"$$tmp/4.out" 2>&1 & p4=$$!; \
		rc=0; \
		wait "$$p1" || rc=1; p1=""; \
		wait "$$p2" || rc=1; p2=""; \
		wait "$$p3" || rc=1; p3=""; \
		wait "$$p4" || rc=1; p4=""; \
		cat "$$tmp/1.out"; \
		cat "$$tmp/2.err" >&2; cat "$$tmp/2.out"; \
		cat "$$tmp/3.err" >&2; cat "$$tmp/3.out"; \
		cat "$$tmp/4.out"; \
		if [ -s "$$tmp/2.out" ] || [ -s "$$tmp/3.out" ]; then rc=1; fi; \
		exit "$$rc"

## widget: lint the Omarchy bar widget and run it headless (needs quickshell, qmllint, jq)
widget:
	scripts/bar-widget.sh

## packaging: installer, release, automatic-release, package-build and link-check script tests (no system changes; needs cc and readelf)
packaging:
	@set -u; tmp=$$(mktemp -d); p1=""; p2=""; p3=""; p4=""; \
		trap 'kill $$p1 $$p2 $$p3 $$p4 2>/dev/null || true; rm -rf "$$tmp"' EXIT; \
		bash packaging/repo/test.sh >"$$tmp/1.out" 2>&1 & p1=$$!; \
		bash packaging/repo/test_links.sh >"$$tmp/2.out" 2>&1 & p2=$$!; \
		python3 packaging/repo/test_arch.py >"$$tmp/3.out" 2>&1 & p3=$$!; \
		(for f in bin/* plugin/*.sh packaging/PKGBUILD packaging/repo/*.sh packaging/macos/*.sh scripts/*.sh app/dev/qa.sh; do bash -n "$$f" || exit 1; done) >"$$tmp/4.out" 2>&1 & p4=$$!; \
		rc=0; \
		wait "$$p1" || rc=1; p1=""; \
		wait "$$p2" || rc=1; p2=""; \
		wait "$$p3" || rc=1; p3=""; \
		wait "$$p4" || rc=1; p4=""; \
		cat "$$tmp/1.out" "$$tmp/2.out" "$$tmp/3.out"; \
		python3 packaging/repo/test_auto_release.py || rc=1; \
		cat "$$tmp/4.out"; \
		exit "$$rc"

## check: everything CI's Go-only job runs (no Rust needed)
check: lint test packaging build

## sigcli: compile sigcli/dist/sigcli (builds the pinned libsignal first: Rust, cmake, clang, protoc)
sigcli:
	$(MAKE) -C sigcli build

## sigcli-check: sigcli's own lint, tests and build (CI's sigcli job)
sigcli-check:
	$(MAKE) -C sigcli check

## texts: compile texts/dist/gmsgcli and imsgcli
texts:
	$(MAKE) -C texts build

## texts-check: the text tools' own lint, tests and build (CI's texts job)
texts-check:
	$(MAKE) -C texts check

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
	cd app && $(CARGO) test --locked --features qa
	cd app && $(CARGO) check --locked --bins
	cd app && $(CARGO) build --locked --features qa
	cd app && dev/qa.sh "$${CARGO_TARGET_DIR:-target}/debug/messages" dev/qa/*.jsonl

## release-check: what must pass before a version is tagged: check, sigcli's
## and the text tools' checks, the app's, and the bar widget's where its tools are installed
release-check: check sigcli-check texts-check app-check
	@if command -v quickshell >/dev/null && command -v jq >/dev/null; then $(MAKE) widget; \
		else echo "release-check: skipped the bar widget (quickshell and jq are not both installed): run make widget where they are"; fi
