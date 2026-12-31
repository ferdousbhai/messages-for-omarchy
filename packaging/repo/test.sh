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

pkgver=$(sed -n 's/^pkgver=//p' ../PKGBUILD)
pkgver_tagged=0
if git rev-parse -q --verify "refs/tags/v$pkgver" >/dev/null 2>&1; then
  pkgver_tagged=1
fi

# The install commands in the README and the docs run the installer only after
# checking it, as root and on bytes no one else can touch: root downloads a
# release's install.sh by its version into a file of its own, checks the
# SHA-256 it must have, and runs that same file. Nothing there pipes a download
# into a shell, and nothing has root open a path its user can change after the
# check (`sudo bash install.sh`). A tagged release's URL must pin that tag's
# exact install.sh SHA-256 (never breaking live installs when install.sh changes
# on main between releases); once pkgver is bumped for an upcoming release, if
# install.sh changed since the pinned tag, every page must move to v$pkgver and
# this tree's SHA-256 (bin/release enforces the same at publish time).
tree_sum=$(sha256sum install.sh | cut -d' ' -f1)
pinned=0
pinned_version=''
readme_sum=''
for page in ../../README.md ../../docs/*.md; do
  ! grep -nE '\|[[:space:]]+(sudo[[:space:]]+)?(ba|z)?sh([[:space:]]|$)' "$page" \
    || { echo "$page pipes into a shell: download install.sh, check its SHA-256, then run it" >&2; exit 1; }
  ! grep -nE 'sudo[[:space:]]+(ba|z)?sh[[:space:]]+[^-[:space:]]' "$page" \
    || { echo "$page has root run a file its user can change after it was checked: check and run one copy only root can write" >&2; exit 1; }
  ! grep -nE 'curl.*install\.sh' "$page" | grep -vE '^[0-9]+:  curl -fsSLo "\$f" https://github\.com/ferdousbhai/messages-for-omarchy/releases/download/v[0-9.]+/install\.sh &&$' \
    || { echo "$page downloads install.sh some other way than root's own checked file" >&2; exit 1; }
  while read -r version; do
    if [[ -z $pinned_version ]]; then
      pinned_version=$version
    elif [[ $pinned_version != "$version" ]]; then
      echo "$page pins v$version's install.sh, but another page pins v$pinned_version" >&2
      exit 1
    fi
    if git rev-parse -q --verify "refs/tags/v$version" >/dev/null 2>&1; then
      expected_sum=$(git show "v$version:packaging/repo/install.sh" | sha256sum | cut -d' ' -f1)
      if (( ! pkgver_tagged )) && [[ $expected_sum != "$tree_sum" ]]; then
        echo "$page still pins v$version's install.sh, which differs from this tree's; update it to v$pkgver and $tree_sum for the release" >&2
        exit 1
      fi
    elif (( ! pkgver_tagged )) && [[ $version == "$pkgver" ]]; then
      expected_sum=$tree_sum
    else
      echo "$page downloads v$version's install.sh, which is neither a tagged release in git nor the upcoming pkgver ($pkgver)" >&2
      exit 1
    fi
    before="sudo bash -c 'f=\$(mktemp) && trap \"rm -f \$f\" EXIT &&" check="  echo \"$expected_sum  \$f\" | sha256sum -c && bash \"\$f\"" \
      awk '
        wanted { if (index($0, ENVIRON["check"]) != 1 || $0 !~ /\x27$/) bad = 1; wanted = 0 }
        /^  curl -fsSLo "\$f" https:\/\/github\.com\/ferdousbhai\/messages-for-omarchy\/releases\/download\/v[0-9.]+\/install\.sh &&$/ { wanted = 1; if (last != ENVIRON["before"]) bad = 1 }
        { last = $0 }
        END { exit bad || wanted }' "$page" \
      || { echo "$page downloads v$version's install.sh without root checking v$version's SHA-256 ($expected_sum) and running that same file" >&2; exit 1; }
    [[ $page != ../../README.md ]] || readme_sum=$expected_sum
    pinned=$((pinned + 1))
  done < <(sed -n 's|^  curl -fsSLo "\$f" https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v\([0-9.]*\)/install.sh &&$|\1|p' "$page")
done
(( pinned >= 1 )) && [[ -n $readme_sum ]] || { echo "The README has no checked install command" >&2; exit 1; }

# The README's command, run with a stand-in curl and `sudo` a function:
# what runs is the temp file that was checked, with the names given to it;
# the temp file is gone afterwards; and a download that is not the one
# pinned runs nothing.
try=$(mktemp -d)
mkdir "$try/tmp" "$try/work" "$try/bin"
printf '#!/bin/bash\nprintf "%%s\\n" "$0" "$@" > %q\n' "$try/ran" > "$try/work/install.sh"
cat > "$try/bin/curl" <<CURL
#!/bin/bash
cp $(printf '%q' "$try/work/install.sh") "\$2"
CURL
chmod +x "$try/bin/curl"
block=$(sed -n '/^sudo bash -c '\''f=\$(mktemp) && trap "rm -f \$f" EXIT &&$/,+2p' ../../README.md | head -n 3)
block=${block//$readme_sum/$(sha256sum "$try/work/install.sh" | cut -d' ' -f1)}
block=${block/%\'/ tgcli\'}
install_as_root() { (export PATH="$try/bin:$PATH"; sudo() { "$@"; } && TMPDIR=$try/tmp eval "$block") >/dev/null 2>&1; }
install_as_root && [[ -f $try/ran ]] && [[ $(sed -n 1p "$try/ran") == "$try/tmp/"* && $(sed -n 2p "$try/ran") == tgcli ]] \
  || { echo "the README's install command must run the file it checked, with the names given" >&2; rm -rf "$try"; exit 1; }
[[ -z $(ls -A "$try/tmp") ]] || { echo "the README's install command leaves its temp file behind" >&2; rm -rf "$try"; exit 1; }
rm "$try/ran"
echo 'echo changed' >> "$try/work/install.sh"
! install_as_root && [[ ! -e $try/ran && -z $(ls -A "$try/tmp") ]] \
  || { echo "the README's install command ran an install.sh that is not the one pinned" >&2; rm -rf "$try"; exit 1; }
rm -rf "$try"

! grep -n 'getent passwd' install.sh | grep -v "|| home=''" \
  || { echo "install.sh has an unguarded getent passwd lookup under set -e" >&2; exit 1; }

[[ $(grep -nE '^[[:space:]]*(remove_old_repo|add_signed_repo)[[:space:]]+' install.sh | head -n 1) == *remove_old_repo* ]] \
  || { echo "install.sh must run remove_old_repo before add_signed_repo so pacman -Sy does not sync a stale repo" >&2; exit 1; }

grep -q '^SIGNING_KEY_FINGERPRINT=[0-9A-F]\{40\}$' install.sh \
  || { echo "install.sh has no signing key fingerprint pinned" >&2; exit 1; }

grep -cx 'DEFAULT_PACKAGES=(.*)' install.sh | grep -qx 1 \
  || { echo "install.sh needs exactly one DEFAULT_PACKAGES=(...) line: bin/release rewrites it for the per-tool installers" >&2; exit 1; }

# The recipe's packages are the installer's, and every one is a command with
# the recipe's version and a build and a package function; a tool also has a
# unit, and an app (the recipe's _apps) a launcher entry and an icon instead.
recipe_list() { bash -c 'source ../PKGBUILD; declare -n list=$1; echo "${list[*]}"' _ "$1"; }
packages=$(recipe_list pkgname)
apps=$(recipe_list _apps)
[[ "APPS=($apps)" == "$(grep '^APPS=' install.sh)" ]] \
  || { echo "install.sh's APPS differ from the PKGBUILD's _apps ($apps)" >&2; exit 1; }
# bin/auto-release reads both lists without running the recipe: one line each.
[[ $(grep -c '^pkgname=(.*)$' ../PKGBUILD) == 1 && $(grep -c '^_apps=(.*)$' ../PKGBUILD) == 1 ]] \
  || { echo "The PKGBUILD needs pkgname=(...) and _apps=(...) each on one line" >&2; exit 1; }
[[ -n $packages && "PACKAGES=($packages)" == "$(grep '^PACKAGES=' install.sh)" ]] \
  || { echo "install.sh's PACKAGES differ from the PKGBUILD's pkgname ($packages)" >&2; exit 1; }
for package in $packages; do
  for function in "_build_$package" "package_$package"; do
    grep -q "^$function() {\$" ../PKGBUILD || { echo "The PKGBUILD has no $function" >&2; exit 1; }
  done
  if [[ " $apps " == *" $package "* ]]; then
    # The app is the crate in app/, named after its package; its version is
    # the manifest's and the lock file's, which cargo --frozen holds to it.
    grep -qx "name = \"$package\"" ../../app/Cargo.toml \
      || { echo "app/Cargo.toml is not the crate of $package" >&2; exit 1; }
    source_version=$(sed -n 's/^version = "\(.*\)"$/\1/p' ../../app/Cargo.toml | head -n 1)
    [[ -n $source_version && $pkgver == "$source_version" ]] \
      || { echo "PKGBUILD pkgver ($pkgver) differs from app/Cargo.toml's version ($source_version)" >&2; exit 1; }
    grep -A1 -x "name = \"$package\"" ../../app/Cargo.lock | grep -qx "version = \"$pkgver\"" \
      || { echo "app/Cargo.lock's entry for $package is not version $pkgver" >&2; exit 1; }
    grep -qx "Exec=$package" "../../app/data/$package.desktop" && [[ -s ../../app/data/$package.svg ]] \
      || { echo "app/data needs $package.desktop (Exec=$package) and $package.svg" >&2; exit 1; }
    continue
  fi
  # A tool is in the root module, in a module of its own (sigcli/), or in texts/.
  for home in ../.. "../../$package" ../../texts; do
    [[ ! -f $home/cmd/$package/main.go ]] || break
  done
  source_version=$(sed -n 's/^const version = "\(.*\)"$/\1/p' "$home/cmd/$package/main.go")
  [[ -n $source_version && $pkgver == "$source_version" ]] \
    || { echo "PKGBUILD pkgver ($pkgver) differs from $package's cmd/$package/main.go version ($source_version)" >&2; exit 1; }
  [[ -f $home/contrib/systemd/$package-sync.service ]] \
    || { echo "$package's contrib/systemd/$package-sync.service is missing" >&2; exit 1; }
done

# makepkg's extract_function_variable evaluates the whole line matching a
# package override; a second override assignment on the same line leaks into
# pkgbase and onto every sibling split package.
awk '
  /^package_[a-z0-9_-]+\(\)[[:space:]]*\{/ { in_pkg = 1; next }
  in_pkg && /^\}/ { in_pkg = 0; next }
  in_pkg && /^[[:space:]]*(pkgdesc|arch|url|license|groups|depends|optdepends|provides|conflicts|replaces|backup|options|install|changelog)\+?=/ {
    line = $0
    sub(/^[[:space:]]*[a-z]+\+?=/, "", line)
    if (line ~ /[[:space:]](pkgdesc|arch|url|license|groups|depends|optdepends|provides|conflicts|replaces|backup|options|install|changelog)\+?=/) {
      print FILENAME ":" NR ": " $0 > "/dev/stderr"
      bad = 1
    }
  }
  END { exit bad }
' ../PKGBUILD || { echo "PKGBUILD puts more than one package variable on one line (leaks across split packages in makepkg)" >&2; exit 1; }
if (( EUID != 0 )) && command -v makepkg >/dev/null 2>&1; then
  (cd .. && makepkg --printsrcinfo) | awk '
    /^pkgbase = / { pkg = "pkgbase"; next }
    /^pkgname = / { pkg = $3; next }
    /^\tprovides = / { p = $3; sub(/=.*/, "", p); prov[p] = pkg; next }
    /^\tconflicts = / { c = $3; sub(/[<=>].*/, "", c); conf[pkg, c] = 1; next }
    END {
      for (k in conf) {
        split(k, a, SUBSEP)
        if (a[1] == "pkgbase" || (a[2] in prov && prov[a[2]] != a[1])) {
          print "PKGBUILD split-package conflict: " a[1] " conflicts with " a[2] > "/dev/stderr"
          bad = 1
        }
      }
      exit bad
    }
  ' || exit 1
fi

# The app key reaches the build as environment only: no workflow or script
# puts a secret on a command line, and the generated source cannot be committed.
workflow=../../.github/workflows/packages.yml
# Two steps get it, the Linux and the Mac build, each right before its command.
keyed_steps=$(awk '
  $0 == "          TGCLI_API_ID: ${{ github.ref_type == \x27tag\x27 && secrets.TGCLI_API_ID || \x27\x27 }}" { id = NR }
  $0 == "          TGCLI_API_HASH: ${{ github.ref_type == \x27tag\x27 && secrets.TGCLI_API_HASH || \x27\x27 }}" && id == NR - 1 { hash = NR }
  hash && /^      - / { hash = 0 }
  hash && /^ *run: / { print; hash = 0 }' "$workflow")
[[ $(grep -c 'secrets\.TGCLI_' "$workflow") == 4 && $(wc -l <<< "$keyed_steps") == 2 ]] \
  && grep -qE '^ *run: sudo --preserve-env=TGCLI_API_ID,TGCLI_API_HASH(,[^ ]+)? bin/arch-run bin/build-package ' <<< "$keyed_steps" \
  && grep -qxF '        run: bin/build-macos' <<< "$keyed_steps" \
  || { echo "packages.yml must give the app key to the two package build steps alone, as environment, and only for a tag" >&2; exit 1; }
! grep -rn 'secrets\.TGCLI_' ../../.github/workflows --include='*.yml' | grep -v "^$workflow:" \
  || { echo "only packages.yml may read the Telegram app key secrets" >&2; exit 1; }
! grep -rn 'secrets\.' ../../.github/workflows --include='*.yml' | grep -vE 'secrets\.(TGCLI_API_(ID|HASH)|R2_SCCACHE_(ACCESS_KEY_ID|SECRET_ACCESS_KEY))' \
  || { echo "unexpected secret referenced in workflows" >&2; exit 1; }
! grep -nE '(^|[^a-z])set -[a-z]*x|xtrace|-ldflags[^=]*-X|TGCLI_API_(ID|HASH)=' ../PKGBUILD ../../bin/* \
  || { echo "a packaging script would show the app key (tracing, a linker flag or an assignment on a command line)" >&2; exit 1; }
grep -qx 'zz_builtin_key.go' ../../.gitignore \
  || { echo ".gitignore no longer ignores the generated app key source" >&2; exit 1; }

# The workflows that hold the secrets, build what is signed and verify what
# is published run actions by commit, never by a tag that can be moved.
for pinned in packages.yml verify-release.yml; do
  ! grep -n 'uses:' "../../.github/workflows/$pinned" | grep -vE 'uses: [A-Za-z0-9._/-]+@[0-9a-f]{40} # v[0-9]+\.[0-9]+\.[0-9]+$' \
    || { echo "$pinned: every action must be pinned by full commit SHA, with its version in a comment" >&2; exit 1; }
done

# The keys the build root is verified with: the files, their table and
# bin/arch-run name the same fingerprints, one key per file.
for pair in archlinux-release.asc:3E80CA1A8B89F69CBA57D98A76A5EF9054449A5C archlinuxarm-build.asc:68B3537F39A313B3E574D06777193F152BDBE6A6; do
  key=../keys/${pair%%:*} fingerprint=${pair#*:}
  grep -q "key=packaging/keys/${pair%%:*} fingerprint=$fingerprint " ../../bin/arch-run \
    && grep -qF "| \`${pair%%:*}\` |" ../keys/README.md && grep -qF "\`$fingerprint\`" ../keys/README.md \
    || { echo "bin/arch-run and packaging/keys/README.md must both name $fingerprint for ${pair%%:*}" >&2; exit 1; }
  if command -v gpg >/dev/null; then
    home=$(mktemp -d)
    found=$(gpg --homedir "$home" --batch --show-keys --with-colons "$key" 2>/dev/null | awk -F: '$1 == "pub" { want = 1 } $1 == "fpr" && want { print $10; want = 0 }')
    rm -rf "$home"
    [[ $found == "$fingerprint" ]] || { echo "$key does not hold exactly the key $fingerprint" >&2; exit 1; }
  fi
done
grep -q 'bin/verify-bootstrap "$work/root.tar" "$work/root.tar.sig" "$key" "$fingerprint"' ../../bin/arch-run \
  && [[ $(grep -n 'verify-bootstrap\|tar --extract' ../../bin/arch-run | head -n 1) == *verify-bootstrap* ]] \
  || { echo "bin/arch-run must verify the root tarball before unpacking it" >&2; exit 1; }

# bin/arch-run mounts the source read-only and, over it, the one folder
# bin/build-package keeps every cache under by default, writable and given to
# the user the build runs as: a cache kept anywhere else there fails the build.
arch_run=../../bin/arch-run
grep -qxF 'cache=$PWD/target/package-cache/$architecture' ../../bin/build-package \
  && [[ $(grep -c ':-\$cache/' ../../bin/build-package) == "$(grep -c '^[A-Z_]*=\$(realpath -m "\${[A-Z_]*:-' ../../bin/build-package)" ]] \
  && grep -qxF 'mount --bind "$source/target/package-cache/$architecture" "$root/source/target/package-cache/$architecture"' "$arch_run" \
  && [[ $(grep -n 'remount,bind,ro\|package-cache/\$architecture" "\$root/source' "$arch_run" | head -n 1) == *remount* ]] \
  && grep -qF 'chown -R builder:builder /output "/source/target/package-cache/$(uname -m)"' "$arch_run" \
  && ! grep -qE 'GOMODCACHE|GOCACHE|SIGCLI_LIBSIGNAL_DIR|MESSAGES_CARGO_HOME' "$arch_run" \
  || { echo "bin/arch-run must mount target/package-cache/<arch> writable over the read-only source, after that remount, and give it to the builder; bin/build-package must keep every cache under it" >&2; exit 1; }

# A tag's build, the one whose packages are signed, uses no cache at all: the
# only cache step of packages.yml is skipped for tags (restore and save).
[[ $(grep -c 'uses: actions/cache@' "$workflow") == 1 ]] \
  && grep -B1 'uses: actions/cache@' "$workflow" | grep -qxF "      - if: github.ref_type != 'tag'" \
  || { echo "packages.yml must not restore or save a cache when it builds a tag" >&2; exit 1; }

# sigcli/PINS is rewritten from what upstream publishes, on the machine with
# the signing key: nothing may run it as shell.
! grep -rnE '(^|[;&|[:space:]])(\.|source)[[:space:]]+[^#]*PINS|eval[^#]*PINS' ../../sigcli/*.sh ../../sigcli/Makefile ../../bin ../PKGBUILD ../../Makefile ../../.github/workflows \
  || { echo "sigcli/PINS must be read as data (sigcli/build-libsignal.sh parses it), never sourced or eval'd" >&2; exit 1; }
! grep -nE '^[[:space:]]*(\.|source)[[:space:]]|[^[:alnum:]_]eval[[:space:]]' ../../bin/auto-release \
  || { echo "bin/auto-release must not source or eval anything: its state files are read as data" >&2; exit 1; }

# The sync units. All but wacli retry a lost or missing network inside the
# process, so a unit that keeps failing is broken: ten starts in an hour, then
# stop. wacli exits when it cannot connect at start, so its unit must never
# give up on an outage: no start limit, a growing wait instead. All stop for
# good on exit statuses 3 and 4.
for unit in ../../contrib/systemd/wacli-sync.service ../../contrib/systemd/tgcli-sync.service ../../sigcli/contrib/systemd/sigcli-sync.service ../../texts/contrib/systemd/{gmsgcli,imsgcli}-sync.service; do
  tool=$(basename "$unit" -sync.service)
  limits=$(sed -n '/^\[Unit\]$/,/^\[Service\]$/p' "$unit")
  service=$(sed -n '/^\[Service\]$/,/^\[Install\]$/p' "$unit")
  if [[ $tool == wacli ]]; then
    { grep -qx 'StartLimitIntervalSec=0' <<< "$limits" && ! grep -q '^StartLimitBurst=' "$unit" \
      && grep -qx 'RestartSteps=8' <<< "$service" && grep -qx 'RestartMaxDelaySec=15min' <<< "$service"; } \
      || { echo "$unit must retry for ever with a growing wait (StartLimitIntervalSec=0, RestartSteps, RestartMaxDelaySec)" >&2; exit 1; }
  else
    { grep -qx 'StartLimitIntervalSec=1h' <<< "$limits" && grep -qx 'StartLimitBurst=10' <<< "$limits"; } \
      || { echo "$unit must limit its restarts in [Unit]" >&2; exit 1; }
  fi
  { grep -qx 'RestartPreventExitStatus=3 4' <<< "$service" && grep -qx 'Restart=on-failure' <<< "$service" && grep -qx 'RestartSec=30' <<< "$service"; } \
    || { echo "$unit must restart on failure after 30 seconds, except on exit statuses 3 and 4" >&2; exit 1; }
  grep -rqF "systemctl --user reset-failed $tool-sync" ../../docs \
    || { echo "the docs must say what systemctl --user reset-failed $tool-sync is for" >&2; exit 1; }
done

echo "ok - installer syntax, shared add_signed_repo hash, pinned key, packages and versions, app key handling, pinned actions and build keys, unit limits"
