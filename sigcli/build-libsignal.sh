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
# PINS is data and is read as data, never run: bin/auto-release rewrites it
# from what upstream publishes, on the machine that holds the signing key.
# Every line is a comment or one of the three pins in its exact form, each
# once; anything else and the file is refused.
#   build-libsignal.sh --check-pins   only that check
MAUTRIX_SIGNAL_COMMIT='' LIBSIGNAL_COMMIT='' LIBSIGNAL_VERSION=''
number=0
while IFS= read -r line || [[ -n $line ]]; do
  number=$((number + 1))
  [[ -n $line && $line != '#'* ]] || continue
  if [[ $line =~ ^(MAUTRIX_SIGNAL_COMMIT|LIBSIGNAL_COMMIT)=([0-9a-f]{40})$ || $line =~ ^(LIBSIGNAL_VERSION)=(v[0-9]+\.[0-9]+\.[0-9]+)$ ]] \
    && [[ -z ${!BASH_REMATCH[1]} ]]; then
    printf -v "${BASH_REMATCH[1]}" %s "${BASH_REMATCH[2]}"
  else
    echo "PINS line $number is not a pin (a 40-character commit, or LIBSIGNAL_VERSION=vX.Y.Z, each once): refused, nothing was run." >&2
    exit 1
  fi
done < "$here/PINS"
[[ -n $MAUTRIX_SIGNAL_COMMIT && -n $LIBSIGNAL_COMMIT && -n $LIBSIGNAL_VERSION ]] || {
  echo 'PINS must hold MAUTRIX_SIGNAL_COMMIT, LIBSIGNAL_COMMIT and LIBSIGNAL_VERSION: refused.' >&2
  exit 1
}
# The literal commit checked out in the build chain below must match PINS.
[[ ${1:-} != --check-pins ]] || {
  grep -qxE "  git -C \"\\\$src\" -c advice\.detachedHead=false checkout -q --force --detach $LIBSIGNAL_COMMIT &&" "$0" || {
    echo "build-libsignal.sh: checkout pin does not match PINS LIBSIGNAL_COMMIT=$LIBSIGNAL_COMMIT: refused." >&2
    exit 1
  }
  exit 0
}
cache=${SIGCLI_LIBSIGNAL_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/sigcli}/libsignal-$LIBSIGNAL_COMMIT
arch=$(uname -m)
lib=$cache/$arch/libsignal_ffi.a
src=$cache/src

if [[ ${1:-} == --dir ]]; then
  echo "$cache/$arch"
  exit 0
fi

# clean refuses a checkout that is not exactly the pinned commit: the library
# built from it would be called by the pinned version's name and be
# something else.
clean() {
  local head dirty
  head=$(git -C "$src" rev-parse HEAD 2>/dev/null) || head=none
  if [[ $head != "$LIBSIGNAL_COMMIT" ]]; then
    echo "build-libsignal.sh: $src is at $head, not the pinned $LIBSIGNAL_COMMIT; move it away and run again" >&2
    return 1
  fi
  dirty=$(git -C "$src" status --porcelain --untracked-files=no)
  if [[ -n $dirty ]]; then
    echo "build-libsignal.sh: $src has changes that are not libsignal's; move it away and run again:" >&2
    echo "$dirty" >&2
    return 1
  fi
}

fetch() {
  if [[ -d $src/.git && -n $(git -C "$src" rev-parse HEAD 2>/dev/null) ]]; then
    clean # the pinned commit, or another's checkout: never built from, never overwritten
    return
  fi
  mkdir -p "$src"
  [[ -d $src/.git ]] || git init -q "$src"
  git -C "$src" remote get-url origin >/dev/null 2>&1 ||
    git -C "$src" remote add origin https://github.com/signalapp/libsignal.git
  git -C "$src" fetch -q --depth 1 origin "$LIBSIGNAL_COMMIT"
  git -C "$src" -c advice.detachedHead=false checkout -q --force --detach ed4fb2a9f2d5b531db2bc16ecf047533aad185f1
  clean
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
  # The oldest macOS the tools run on, as in bin/build-macos.
  [[ $(uname -s) != Darwin ]] || export MACOSX_DEPLOYMENT_TARGET=${MACOSX_DEPLOYMENT_TARGET:-13.0}
  # One && chain from the detached literal-SHA checkout to cargo build:
  # Omarchy's plugin marketplace baseline requires a literal 40-char commit
  # checkout chained directly into the build sink, and clean() verifies that
  # HEAD matches PINS's LIBSIGNAL_COMMIT so the two cannot drift.
  git -C "$src" -c advice.detachedHead=false checkout -q --force --detach ed4fb2a9f2d5b531db2bc16ecf047533aad185f1 &&
    clean &&
    cargo build --manifest-path "$src/Cargo.toml" --locked -p libsignal-ffi --profile=release >&2
  mkdir -p "$cache/$arch"
  if [[ ${KEEP_TARGET:-} == 1 ]]; then
    cp "$CARGO_TARGET_DIR/release/libsignal_ffi.a" "$lib.tmp"
    mv "$lib.tmp" "$lib"
  else
    mv "$CARGO_TARGET_DIR/release/libsignal_ffi.a" "$lib"
    rm -rf "$CARGO_TARGET_DIR"
  fi
  echo "built $lib" >&2
fi
echo "$cache/$arch"
