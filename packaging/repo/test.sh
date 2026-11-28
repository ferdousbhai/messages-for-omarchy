#!/bin/bash
# Checks for the signed-repository installer and the package recipe.
# add_signed_repo is shared verbatim with the installers of the owner's other
# products (cloud-calendar, iCloud for Omarchy, ...), and each repository pins
# its hash: change it in all of them together.
set -euo pipefail
cd "$(dirname "$0")"

bash -n install.sh

hash_of() { sed -n '/^# --- add_signed_repo (shared) ---$/,/^# --- end add_signed_repo ---$/p' "$1" | sed '1d;$d' | sha256sum | cut -d' ' -f1; }
[[ "$(hash_of install.sh)" == "$(cat add_signed_repo.sha256)" ]] \
  || { echo "add_signed_repo in install.sh differs from the pinned shared copy" >&2; exit 1; }

grep -q '^SIGNING_KEY_FINGERPRINT=[0-9A-F]\{40\}$' install.sh \
  || { echo "install.sh has no signing key fingerprint pinned" >&2; exit 1; }

grep -cx 'DEFAULT_PACKAGES=(.*)' install.sh | grep -qx 1 \
  || { echo "install.sh needs exactly one DEFAULT_PACKAGES=(...) line: bin/release rewrites it for the per-tool installers" >&2; exit 1; }

# The recipe's packages are the installer's, and every one is a command with
# the recipe's version, a unit, and a build and a package function.
pkgver=$(sed -n 's/^pkgver=//p' ../PKGBUILD)
packages=$(bash -c 'source ../PKGBUILD; echo "${pkgname[*]}"')
[[ -n $packages && "PACKAGES=($packages)" == "$(grep '^PACKAGES=' install.sh)" ]] \
  || { echo "install.sh's PACKAGES differ from the PKGBUILD's pkgname ($packages)" >&2; exit 1; }
for package in $packages; do
  # A tool is in the root module, or is a module of its own in <tool>/ (sigcli).
  home=../..
  [[ -f $home/cmd/$package/main.go ]] || home=../../$package
  source_version=$(sed -n 's/^const version = "\(.*\)"$/\1/p' "$home/cmd/$package/main.go")
  [[ -n $source_version && $pkgver == "$source_version" ]] \
    || { echo "PKGBUILD pkgver ($pkgver) differs from $package's cmd/$package/main.go version ($source_version)" >&2; exit 1; }
  [[ -f $home/contrib/systemd/$package-sync.service ]] \
    || { echo "$package's contrib/systemd/$package-sync.service is missing" >&2; exit 1; }
  for function in "_build_$package" "package_$package"; do
    grep -q "^$function() {\$" ../PKGBUILD || { echo "The PKGBUILD has no $function" >&2; exit 1; }
  done
done

# The app key reaches the build as environment only: no workflow or script
# puts a secret on a command line, and the generated source cannot be committed.
workflow=../../.github/workflows/packages.yml
[[ $(grep -c 'secrets\.' "$workflow") == 2 ]] \
  && grep -qx ' *TGCLI_API_ID: \${{ secrets.TGCLI_API_ID }}' "$workflow" \
  && grep -qx ' *TGCLI_API_HASH: \${{ secrets.TGCLI_API_HASH }}' "$workflow" \
  && grep -q '^ *run: sudo --preserve-env=TGCLI_API_ID,TGCLI_API_HASH bin/arch-run bin/build-package ' "$workflow" \
  || { echo "packages.yml must give the app key to the package build step alone, as environment" >&2; exit 1; }
! grep -rn 'secrets\.' ../../.github/workflows --include='*.yml' | grep -v "^$workflow:" \
  || { echo "only packages.yml may read a secret" >&2; exit 1; }
! grep -nE '(^|[^a-z])set -[a-z]*x|xtrace|-ldflags[^=]*-X|TGCLI_API_(ID|HASH)=' ../PKGBUILD ../../bin/* \
  || { echo "a packaging script would show the app key (tracing, a linker flag or an assignment on a command line)" >&2; exit 1; }
grep -qx 'zz_builtin_key.go' ../../.gitignore \
  || { echo ".gitignore no longer ignores the generated app key source" >&2; exit 1; }

echo "ok - installer syntax, shared add_signed_repo hash, pinned key, packages and versions, app key handling"
