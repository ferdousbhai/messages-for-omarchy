#!/usr/bin/env bash
# Builds libsignal_ffi.a, the static library sigcli links (cgo), from the
# libsignal commit pinned in PINS, once, into a cache directory outside git:
#
#   ${SIGCLI_LIBSIGNAL_DIR:-${XDG_CACHE_HOME:-~/.cache}/sigcli}/libsignal-<commit>/
#     src/                          the libsignal checkout (backup.proto, test vectors)
#     <arch>/libsignal_ffi.a
#
# Needs: git, cargo/rustc >= 1.93.1, cmake, clang (libclang, for bindgen),
# protoc, gcc/g++, make. Installs nothing. About 2.5 minutes and 2 GB of
# intermediate files (removed afterwards unless KEEP_TARGET=1).
#
#   build-libsignal.sh            build if missing, print the library's directory
#   build-libsignal.sh --dir      only print the library's directory
#   build-libsignal.sh --src      only fetch the checkout, print its directory
#   build-libsignal.sh --fetch    fetch everything a build downloads (the checkout and
#                                 its crates) unless the library is there, and build
#                                 nothing: a package build then runs with
#                                 CARGO_NET_OFFLINE=true (packaging/PKGBUILD)
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
. "$here/PINS"
cache=${SIGCLI_LIBSIGNAL_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/sigcli}/libsignal-$LIBSIGNAL_COMMIT
arch=$(uname -m)
lib=$cache/$arch/libsignal_ffi.a
src=$cache/src

if [[ ${1:-} == --dir ]]; then
  echo "$cache/$arch"
  exit 0
fi

fetch() {
  if [[ $(git -C "$src" rev-parse HEAD 2>/dev/null) == "$LIBSIGNAL_COMMIT" ]]; then
    return
  fi
  mkdir -p "$src"
  [[ -d $src/.git ]] || git init -q "$src"
  git -C "$src" remote get-url origin >/dev/null 2>&1 ||
    git -C "$src" remote add origin https://github.com/signalapp/libsignal.git
  git -C "$src" fetch -q --depth 1 origin "$LIBSIGNAL_COMMIT"
  git -C "$src" checkout -q FETCH_HEAD
}

if [[ ${1:-} == --src ]]; then
  fetch >&2
  echo "$src"
  exit 0
fi

# rustup's cargo is often not on PATH. RUSTUP_TOOLCHAIN only matters under
# rustup, where libsignal's rust-toolchain file would otherwise download
# that exact version; pacman's rust ignores the file.
PATH=$HOME/.cargo/bin:$PATH
export RUSTUP_TOOLCHAIN=${RUSTUP_TOOLCHAIN:-stable} RUSTC_WRAPPER=""

if [[ ${1:-} == --fetch ]]; then
  if [[ ! -f $lib ]]; then
    fetch >&2
    (cd "$src" && cargo fetch --locked) >&2
  fi
  exit 0
fi

if [[ ! -f $lib ]]; then
  fetch >&2
  export CARGO_TARGET_DIR=$cache/target
  (cd "$src" && cargo build --locked -p libsignal-ffi --profile=release) >&2
  mkdir -p "$cache/$arch"
  cp "$CARGO_TARGET_DIR/release/libsignal_ffi.a" "$lib.tmp"
  mv "$lib.tmp" "$lib"
  [[ ${KEEP_TARGET:-} == 1 ]] || rm -rf "$CARGO_TARGET_DIR"
  echo "built $lib" >&2
fi
echo "$cache/$arch"
