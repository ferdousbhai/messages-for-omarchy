# gmsgcli and imsgcli share a Go module of their own (and its own license: AGPL, see README.md), in
# pure Go. The root `make check` never comes here.
GO ?= go
export CGO_ENABLED := 0
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0
DEADCODE := golang.org/x/tools/cmd/deadcode@v0.52.0

.PHONY: build test lint check

## build: compile dist/gmsgcli and dist/imsgcli
build:
	$(GO) build -o dist/ ./cmd/gmsgcli ./cmd/imsgcli

## test: unit tests with the race detector (which needs cgo); all offline
test:
	CGO_ENABLED=1 $(GO) test -race ./...

## lint: formatting, tidy, vet, unreachable code, known vulnerabilities
lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	$(GO) mod tidy -diff
	@set -u; tmp=$$(mktemp -d); p1=""; p2=""; p3=""; \
		trap 'kill $$p1 $$p2 $$p3 2>/dev/null || true; rm -rf "$$tmp"' EXIT; \
		$(GO) vet ./... >"$$tmp/1.out" 2>&1 & p1=$$!; \
		$(GO) run $(DEADCODE) -test ./... >"$$tmp/2.out" 2>"$$tmp/2.err" & p2=$$!; \
		$(GO) run $(GOVULNCHECK) ./... >"$$tmp/3.out" 2>&1 & p3=$$!; \
		rc=0; \
		wait "$$p1" || rc=1; p1=""; \
		wait "$$p2" || rc=1; p2=""; \
		wait "$$p3" || rc=1; p3=""; \
		cat "$$tmp/1.out" "$$tmp/2.err" "$$tmp/2.out" "$$tmp/3.out"; \
		if [ -s "$$tmp/2.out" ]; then rc=1; fi; \
		exit "$$rc"

## check: everything
check: lint test build
