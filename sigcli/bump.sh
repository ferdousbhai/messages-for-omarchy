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
# A commit id or a branch name, and never something git would take for an option.
[[ $commit =~ ^[0-9A-Za-z][0-9A-Za-z._/-]*$ ]] || { echo 'bump.sh: that is not a commit or a branch name.' >&2; exit 1; }
# Where the commit is read from (the tests put a local repository here).
upstream=${SIGCLI_BUMP_UPSTREAM:-https://github.com/mautrix/signal.git}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT # the scratch clone, however this ends
git init -q "$work"
git -C "$work" fetch -q --depth 1 "$upstream" "$commit"
full=$(git -C "$work" rev-parse FETCH_HEAD)
libsignal=$(git -C "$work" ls-tree FETCH_HEAD pkg/libsignalgo/libsignal | awk '{print $3}')
version=$(git -C "$work" show FETCH_HEAD:pkg/libsignalgo/signalversion/version.go | sed -n 's/.*Version = "\(.*\)".*/\1/p')
# Everything above is upstream's text. It goes into PINS, a sed program and
# command lines only in these exact forms; anything else is refused before it
# is written anywhere, and never shown back raw.
refuse() {
  echo "bump.sh: mautrix/signal at $commit gives $1 that is not $2: refused, nothing was changed." >&2
  exit 1
}
[[ $full =~ ^[0-9a-f]{40}$ ]] || refuse 'a commit id' '40 hexadecimal characters'
[[ $libsignal =~ ^[0-9a-f]{40}$ ]] || refuse 'a libsignal submodule commit' '40 hexadecimal characters'
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || refuse 'a libsignal version' 'of the form vX.Y.Z'
sed -i -e "s/^MAUTRIX_SIGNAL_COMMIT=.*/MAUTRIX_SIGNAL_COMMIT=$full/" \
  -e "s/^LIBSIGNAL_COMMIT=.*/LIBSIGNAL_COMMIT=$libsignal/" \
  -e "s/^LIBSIGNAL_VERSION=.*/LIBSIGNAL_VERSION=$version/" "$here/PINS"
sed -i -E "s/(checkout -q --force --detach )[0-9a-f]{40}/\1$libsignal/g" "$here/build-libsignal.sh"
"$here/build-libsignal.sh" --check-pins
if (( ! build )); then
  GO="$GO" "$here/gen-proto.sh"
  (cd "$here" && $GO get "go.mau.fi/mautrix-signal@$full" && $GO mod tidy)
  echo "now at mautrix/signal $full, libsignal $version ($libsignal); nothing was built"
  exit 0
fi
(cd "$here" && $GO get "go.mau.fi/mautrix-signal@$full" && $GO mod tidy)
"$here/build-libsignal.sh" >/dev/null
GO="$GO" "$here/gen-proto.sh"
echo "now at mautrix/signal $full, libsignal $version ($libsignal); run: make check"
