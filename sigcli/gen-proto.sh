#!/usr/bin/env bash
# Regenerates internal/backuppb from libsignal's own backup.proto at the
# commit pinned in PINS (not signalmeow's older copy). The one change made
# to the file is its proto package name, signal.backup -> sigcli.backup:
# signalmeow links its own copy of these messages into the same binary, and
# Go's protobuf runtime refuses two registrations of one name. The package
# name is in neither the binary encoding nor the JSON lines.
#
#   gen-proto.sh           regenerate (needs protoc)
#   gen-proto.sh --check   fail if the committed backup.proto is not the pinned one
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
GO=${GO:-go}
src=$("$here/build-libsignal.sh" --src)
out=$here/internal/backuppb
upstream=$src/rust/message-backup/src/proto/backup.proto
renamed() { sed 's/^package signal\.backup;$/package sigcli.backup;/' "$upstream"; }
[[ $(renamed | grep -c "^package sigcli\.backup;\$") == 1 ]]
if [[ ${1:-} == --check ]]; then
  renamed | cmp - "$out/backup.proto"
  exit 0
fi
# protoc names the generated file's source by its path, which is registered
# too: sigcli/backup.proto.
work=$out/.gen
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/sigcli"
renamed >"$work/sigcli/backup.proto"
(cd "$here" && $GO build -o "$work/protoc-gen-go" google.golang.org/protobuf/cmd/protoc-gen-go)
protoc --plugin="protoc-gen-go=$work/protoc-gen-go" -I "$work" \
  --go_out="$work" --go_opt=paths=source_relative \
  --go_opt=Msigcli/backup.proto=github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb \
  sigcli/backup.proto
mv "$work/sigcli/backup.proto" "$out/backup.proto"
mv "$work/sigcli/backup.pb.go" "$out/backup.pb.go"
rm -r "$work"
