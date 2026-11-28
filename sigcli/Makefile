# sigcli is its own Go module (and its own license: AGPL, see README.md).
# It links libsignal through cgo: a Rust-built static library,
# libsignal_ffi.a, that `make libsignal` builds once, from the commit pinned
# in PINS, into a cache directory outside git. The root `make check` never
# comes here and needs no Rust.
#
# On a machine where `go` is not the one to use: make GO="mise x go@1.27.1 -- go"
GO ?= go
export GO
LIBSIGNAL_DIR := $(shell ./build-libsignal.sh --dir)
export LIBRARY_PATH := $(LIBSIGNAL_DIR)$(if $(LIBRARY_PATH),:$(LIBRARY_PATH))
export CGO_ENABLED := 1
# GCC 15+ rejects go-sqlite3's C without this.
export CGO_CFLAGS := $(CGO_CFLAGS) -Wno-error=missing-braces

.PHONY: libsignal proto build test lint check bench bump env

## libsignal: build the pinned libsignal_ffi.a if the cache does not have it
libsignal:
	./build-libsignal.sh >/dev/null

## proto: regenerate internal/backuppb from the pinned libsignal's backup.proto
proto:
	./gen-proto.sh

## build: compile dist/sigcli
build: libsignal
	$(GO) build -o dist/sigcli ./cmd/sigcli

## test: unit tests with the race detector; all offline
test: libsignal
	$(GO) test -race ./...

## bench: the fold at 100,000 items
bench: libsignal
	$(GO) test -run '^$$' -bench Fold -benchtime 20x ./internal/sigexport

## lint: formatting, vet, tidy, and that the committed proto is the pinned one
lint: libsignal
	@fmt="$$($(GO) env GOROOT)/bin/gofmt"; test -z "$$($$fmt -l .)" || { $$fmt -l .; exit 1; }
	$(GO) vet ./...
	$(GO) mod tidy -diff
	./gen-proto.sh --check

## check: everything
check: lint test build

## bump: move to another mautrix/signal commit and the libsignal it pins:
##   make bump MAUTRIX=<commit>     then: make check
bump:
	@test -n "$(MAUTRIX)" || { echo "usage: make bump MAUTRIX=<mautrix/signal commit>"; exit 1; }
	./bump.sh "$(MAUTRIX)"

## env: print the environment a bare `go` needs here: eval "$$(make -s env)"
env:
	@echo "export LIBRARY_PATH='$(LIBRARY_PATH)' CGO_ENABLED=1 CGO_CFLAGS='$(CGO_CFLAGS)'"
