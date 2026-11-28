#!/bin/bash
# tgcli's built-in Telegram app key, end to end with the real compiler and a
# made-up key: the source bin/tgcli-builtin-key writes compiles into a tgcli
# that reports "built in" to bin/tgcli-key-source, a build without it reports
# "none", both build with CGO_ENABLED=0, and nothing along the way prints the
# key. Nothing is written into the working tree (the file is overlaid) and
# nothing connects anywhere. Run by `make test`.
set -euo pipefail
cd "$(dirname "$0")/../.."
read -r -a go <<< "${GO:-go}"
fake_id=7654321 fake_hash=0123456789abcdef0123456789abcdef
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail() { echo "test_builtin_key: $*" >&2; exit 1; }
export CGO_ENABLED=0

TGCLI_API_ID=$fake_id TGCLI_API_HASH=$fake_hash bin/tgcli-builtin-key "$work/key.go" > "$work/log" 2>&1
[[ $(stat -c %a "$work/key.go") == 600 ]] || fail 'the key source is readable by others'
[[ -z $(gofmt -l "$work/key.go") ]] || fail 'the key source is not gofmt-clean'
printf '{"Replace": {"%s": "%s"}}\n' "$PWD/cmd/tgcli/zz_builtin_key.go" "$work/key.go" > "$work/overlay.json"
"${go[@]}" build -overlay "$work/overlay.json" -o "$work/keyed" ./cmd/tgcli >> "$work/log" 2>&1 || { cat "$work/log" >&2; fail 'tgcli does not build with a key'; }
"${go[@]}" build -o "$work/plain" ./cmd/tgcli >> "$work/log" 2>&1 || { cat "$work/log" >&2; fail 'tgcli does not build with CGO_ENABLED=0'; }

{
  echo "keyed: $(bin/tgcli-key-source "$work/keyed")"
  echo "plain: $(bin/tgcli-key-source "$work/plain")"
  # Everything doctor itself says with the key built in, both forms.
  env -i HOME="$work/home" "$work/keyed" doctor --json || true
  env -i HOME="$work/home" "$work/keyed" doctor || true
} >> "$work/log" 2>&1
grep -qx 'keyed: built in' "$work/log" || { cat "$work/log" >&2; fail 'a tgcli built with a key does not report it as built in'; }
grep -qx 'plain: none' "$work/log" || { cat "$work/log" >&2; fail 'a tgcli built without a key does not report none'; }
! grep -qF "$fake_hash" "$work/log" || fail 'the app key hash was printed'
! git ls-files --error-unmatch cmd/tgcli/zz_builtin_key.go >/dev/null 2>&1 || fail 'cmd/tgcli/zz_builtin_key.go is tracked by git'
[[ ! -e cmd/tgcli/zz_builtin_key.go ]] || fail 'cmd/tgcli/zz_builtin_key.go was left in the working tree: delete it'
git check-ignore -q cmd/tgcli/zz_builtin_key.go || fail 'cmd/tgcli/zz_builtin_key.go is not ignored by git'

# Half a key, or one that is not Telegram's shape, is refused without being echoed.
for pair in "$fake_id:" ":$fake_hash" "$fake_id:${fake_hash}\"+os.Args[0]+\"" "1x:$fake_hash"; do
  if TGCLI_API_ID=${pair%%:*} TGCLI_API_HASH=${pair#*:} bin/tgcli-builtin-key "$work/bad.go" > "$work/bad.log" 2>&1; then
    fail 'a malformed key was accepted'
  fi
  [[ ! -e $work/bad.go ]] || fail 'a malformed key was written'
  ! grep -qF "$fake_hash" "$work/bad.log" || fail 'a refused key was printed'
done
env -u TGCLI_API_ID -u TGCLI_API_HASH bin/tgcli-builtin-key "$work/none.go" 2>/dev/null
[[ ! -e $work/none.go ]] || fail 'a key source was written without a key'
echo 'ok - tgcli builds without cgo; a built-in app key is reported as built in and never printed'
