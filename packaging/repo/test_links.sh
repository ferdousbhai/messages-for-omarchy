#!/bin/bash
# bin/check-links, on programs compiled here: it passes one that links what it
# is allowed and needs no newer version than it is allowed, and refuses, by
# name, a library that is not listed and a glibc or C++ runtime above the
# ceiling. The libraries are made up and built here (one named libstdc++.so.6
# whose only symbol has a version), so the test needs only cc and readelf.
# Run by `make packaging`.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail() { echo "test_links: $*" >&2; exit 1; }
check=$PWD/bin/check-links

# refused <words the refusal must hold> <check-links arguments>...
refused() {
  local words=$1
  shift
  ! "$check" "$@" > "$work/refusal" 2>&1 || fail "accepted: $*"
  grep -qE -- "$words" "$work/refusal" || { cat "$work/refusal" >&2; fail "the refusal of '$*' does not say: $words"; }
}

echo 'int main(void) { return 0; }' > "$work/main.c"
echo 'int unlisted(void) { return 0; }' > "$work/unlisted.c"
echo 'int runtime(void) { return 0; }' > "$work/runtime.c"
echo 'int unlisted(void); int main(void) { return unlisted(); }' > "$work/uses-unlisted.c"
echo 'int runtime(void); int main(void) { return runtime(); }' > "$work/uses-runtime.c"
echo 'GLIBCXX_3.4.99 { global: runtime; };' > "$work/runtime.map"
(
  cd "$work"
  cc -o plain main.c
  cc -shared -fPIC -Wl,-soname,libunlisted.so.1 -o libunlisted.so unlisted.c
  cc -shared -fPIC -Wl,-soname,libstdc++.so.6 -Wl,--version-script=runtime.map -o libruntime.so runtime.c
  cc -o links-unlisted uses-unlisted.c -L. -lunlisted
  cc -o links-runtime uses-runtime.c -L. -lruntime
  cc -Wl,-z,pack-relative-relocs -o packed main.c 2>/dev/null || true
)

# What a C program needs of glibc here, whatever this machine's compiler makes of it.
"$check" "$work/plain" GLIBC=9 libc.so.6 || fail 'refused a program that links glibc alone'
refused 'needs GLIBC [0-9.]+, above the 2\.1 ' "$work/plain" GLIBC=2.1 libc.so.6
refused 'needs GLIBC [0-9.]+, and its package allows it none' "$work/plain" libc.so.6
refused 'links libc\.so\.6, which' "$work/plain" GLIBC=9

refused 'links libunlisted\.so\.1, which' "$work/links-unlisted" GLIBC=9 libc.so.6
"$check" "$work/links-unlisted" GLIBC=9 libc.so.6 libunlisted.so.1 || fail 'refused a library that is listed'
# A name is allowed whole: one that only begins or ends like a listed one is not.
refused 'links libunlisted\.so\.1, which' "$work/links-unlisted" GLIBC=9 libc.so.6 libunlisted.so.10 unlisted.so.1

"$check" "$work/links-runtime" GLIBC=9 GLIBCXX=3.4.99 libc.so.6 libstdc++.so.6 || fail 'refused a C++ runtime at its ceiling'
"$check" "$work/links-runtime" GLIBC=9 GLIBCXX=3.4.100 libc.so.6 libstdc++.so.6 || fail 'compared versions as text: 3.4.99 is below 3.4.100'
refused 'needs GLIBCXX 3\.4\.99, above the 3\.4\.30 ' "$work/links-runtime" GLIBC=9 GLIBCXX=3.4.30 libc.so.6 libstdc++.so.6
refused 'needs GLIBCXX 3\.4\.99, and its package allows it none' "$work/links-runtime" GLIBC=9 libc.so.6 libstdc++.so.6

# Packed relative relocations load only from glibc 2.36, though no symbol says so.
if [[ -e $work/packed ]] && readelf -VW "$work/packed" | grep -q GLIBC_ABI_DT_RELR; then
  refused 'needs GLIBC [0-9.]+, above the 2\.35 ' "$work/packed" GLIBC=2.35 libc.so.6
fi

# What is not a program is refused, not passed over.
echo 'echo hello' > "$work/script"
refused 'is not a program readelf can read' "$work/script" GLIBC=9 libc.so.6
! "$check" "$work/plain" OPENSSL=3 libc.so.6 2> "$work/refusal" || fail 'accepted a ceiling it does not check'

echo 'check-links: ok'
