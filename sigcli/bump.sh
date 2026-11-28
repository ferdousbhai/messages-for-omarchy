#!/usr/bin/env bash
# Moves sigcli to another commit of mautrix/signal (signalmeow) and to the
# libsignal commit that commit pins as its submodule: PINS, go.mod, the
# static library and internal/backuppb together. Run `make check` after.
#
#   bump.sh <mautrix/signal commit>
#   bump.sh --no-build <mautrix/signal commit>
#
# --no-build is for bin/auto-release, which must run nothing of the new
# versions on the machine that holds the signing key: the library is not built
# (CI builds and tests it), and internal/backuppb is generated before go.mod
# moves, so by the protobuf generator already pinned here, from the new
# backup.proto, which is only read.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
GO=${GO:-go}
build=1
[[ ${1:-} != --no-build ]] || { build=0; shift; }
commit=${1:?usage: bump.sh [--no-build] <mautrix/signal commit>}
work=$(mktemp -d)
git init -q "$work"
git -C "$work" fetch -q --depth 1 https://github.com/mautrix/signal.git "$commit"
full=$(git -C "$work" rev-parse FETCH_HEAD)
libsignal=$(git -C "$work" ls-tree FETCH_HEAD pkg/libsignalgo/libsignal | awk '{print $3}')
version=$(git -C "$work" show FETCH_HEAD:pkg/libsignalgo/signalversion/version.go | sed -n 's/.*Version = "\(.*\)".*/\1/p')
[[ -n $libsignal && -n $version ]] || {
  echo "could not read the libsignal pin of $full (left in $work)" >&2
  exit 1
}
sed -i -e "s/^MAUTRIX_SIGNAL_COMMIT=.*/MAUTRIX_SIGNAL_COMMIT=$full/" \
  -e "s/^LIBSIGNAL_COMMIT=.*/LIBSIGNAL_COMMIT=$libsignal/" \
  -e "s/^LIBSIGNAL_VERSION=.*/LIBSIGNAL_VERSION=$version/" "$here/PINS"
if (( ! build )); then
  GO="$GO" "$here/gen-proto.sh"
  (cd "$here" && $GO get "go.mau.fi/mautrix-signal@$full" && $GO mod tidy)
  rm -rf "$work"
  echo "now at mautrix/signal $full, libsignal $version ($libsignal); nothing was built"
  exit 0
fi
(cd "$here" && $GO get "go.mau.fi/mautrix-signal@$full" && $GO mod tidy)
"$here/build-libsignal.sh" >/dev/null
GO="$GO" "$here/gen-proto.sh"
echo "now at mautrix/signal $full, libsignal $version ($libsignal); run: make check"
echo "(the scratch clone in $work can be deleted)"
