#!/usr/bin/env python3
"""Exercise installer routing, release provenance, the package recipe and the package build without touching system config or keys."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SOURCE_VERSION = 'package main\n\nconst version = "0.4.2"\n'
PACKAGES = ('wacli', 'tgcli')
RECIPE = "pkgname=(wacli tgcli)\npkgver=0.4.2\nmakedepends=('go' 'git')\nsource=(original)\nsha256sums=(SKIP)\n"
# A made-up Telegram app key. Its hash must never reach a log or a command line.
FAKE_ID = '7654321'
FAKE_HASH = 'fedcba9876543210fedcba9876543210'
KEY_SOURCE = 'cmd/tgcli/zz_builtin_key.go'


def executable(path, content):
    path.write_text('#!/bin/bash\nset -eu\n' + content)
    path.chmod(0o755)


def tgcli_stub(key_source):
    """A stand-in tgcli: `doctor --json` names its key source and fails, as an unlinked real one does."""
    return ('#!/bin/sh\ncase "$1" in\n  --version) echo tgcli version 0.4.2 ;;\n'
            f'  doctor) printf \'{{\\n  "api_key": "{key_source}",\\n  "problems": []\\n}}\\n\'; exit 1 ;;\nesac\n')


def copy_script(root, name):
    target = root / name
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text((ROOT / name).read_text())
    target.chmod(0o755)


def source_fixture(root):
    for package in PACKAGES:
        (root / 'cmd' / package).mkdir(parents=True)
        (root / 'cmd' / package / 'main.go').write_text(SOURCE_VERSION)
    (root / 'packaging/repo').mkdir(parents=True)
    (root / 'packaging/PKGBUILD').write_text(RECIPE)
    for script in ('bin/tgcli-builtin-key', 'bin/tgcli-key-source'):
        copy_script(root, script)


def commit_fixture(root, *extra):
    for args in (['init', '-q'], ['add', '.'], ['-c', 'user.name=Test', '-c', 'user.email=test@example.com', 'commit', '-qm', 'fixture'], *extra):
        subprocess.run(['git', *args], cwd=root, check=True)
    return subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=root, text=True).strip()


def without_key(env):
    return {k: v for k, v in env.items() if k not in ('TGCLI_API_ID', 'TGCLI_API_HASH')}


class InstallerTests(unittest.TestCase):
    def run_installer(self, arch, earlier_install=False, args=(), default=None, fails=False):
        wanted = list(args) or list(default or PACKAGES)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / 'bin'
            binary.mkdir()
            etc = root / 'etc'
            (etc / 'pacman.d').mkdir(parents=True)
            (etc / 'pacman.conf').write_text('[other]\n')
            home = root / 'home'
            hook = home / '.config/omarchy/hooks/pre-refresh-pacman.d'
            hook.mkdir(parents=True)
            if earlier_install:
                (home / '.local/bin').mkdir(parents=True)
                (home / '.config/systemd/user').mkdir(parents=True)
                for package in PACKAGES:
                    (home / '.local/bin' / package).write_text('go install build')
                    (home / f'.config/systemd/user/{package}-sync.service').write_text('[Service]\n')
            executable(binary / 'sudo', 'exec "$@"\n')
            executable(binary / 'chown', 'exit 0\n')
            executable(binary / 'install', 'while [[ $# -gt 0 ]]; do case "$1" in -d) shift;; -o|-g) shift 2;; *) mkdir -p "$1"; shift;; esac; done\n')
            executable(binary / 'uname', f'echo {arch}\n')
            executable(binary / 'curl', 'echo "curl $*" >> "$CALL_LOG"; while [[ $1 != -o ]]; do shift; done; echo public-key > "$2"\n')
            executable(binary / 'gpg', "printf 'pub:u:4096:1:A89CA1A6A1E74251:1:::u:::scESC:\\nfpr:::::::::52130299581DAD685226900CA89CA1A6A1E74251:\\n'\n")
            executable(binary / 'getent', f"echo 'root:x:0:0::{home}:/bin/bash'\n")
            for command in ('pacman-key', 'pacman', 'omarchy-pkg-add', 'systemctl'):
                executable(binary / command, 'echo "$0 $*" >> "$CALL_LOG"\n')
            source = (ROOT / 'packaging/repo/install.sh').read_text().replace('/etc/', f'{etc}/')
            if default:
                # As bin/release writes install-<package>.sh.
                line = 'DEFAULT_PACKAGES=("${PACKAGES[@]}")\n'
                self.assertEqual(source.count(line), 1)
                source = source.replace(line, f'DEFAULT_PACKAGES=({" ".join(default)})\n')
            script = root / 'install.sh'
            script.write_text(source)
            log = root / 'calls'
            env = dict(os.environ, PATH=f'{binary}:{os.environ["PATH"]}', CALL_LOG=str(log), USER='root', SUDO_USER='root')
            env.pop('WACLI_RELEASES_URL', None)
            result = subprocess.run(['bash', str(script), *args], env=env, capture_output=True, text=True)
            if fails or arch not in ('x86_64', 'aarch64'):
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(log.exists())
                self.assertEqual(list((etc / 'pacman.d').iterdir()), [])
                return result
            self.assertEqual(result.returncode, 0, result.stderr)
            # The repository keeps the names existing installs have configured.
            repo = 'wacli-aarch64' if arch == 'aarch64' else 'wacli'
            other = 'wacli' if arch == 'aarch64' else 'wacli-aarch64'
            conf = (etc / f'pacman.d/{repo}.conf').read_text()
            self.assertIn(f'[{repo}]\n', conf)
            self.assertIn('Server = https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download\n', conf)
            self.assertIn('SigLevel = Required DatabaseRequired', conf)
            self.assertFalse((etc / f'pacman.d/{other}.conf').exists())
            self.assertEqual((etc / 'pacman.conf').read_text().count(f'Include = {etc}/pacman.d/{repo}.conf'), 1)
            calls = log.read_text()
            self.assertIn(f'releases/latest/download/{repo}-signing-key.asc', calls)
            self.assertIn('pacman-key --lsign-key 52130299581DAD685226900CA89CA1A6A1E74251', calls)
            self.assertIn(f'omarchy-pkg-add {" ".join(wanted)}\n', calls)
            # The services are the user's to enable, after linking.
            self.assertNotIn('systemctl', calls)
            self.assertTrue((hook / repo).exists())
            for package in PACKAGES:
                for line in (f'{package} auth', f'systemctl --user enable --now {package}-sync', f'{package} skill install'):
                    (self.assertIn if package in wanted else self.assertNotIn)(line, result.stdout)
            self.assertIn('loginctl enable-linger "$USER"', result.stdout)
            self.assertIn('omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable', result.stdout)
            return result

    def test_x86(self):
        result = self.run_installer('x86_64')
        self.assertNotIn('Note:', result.stdout)

    def test_arm(self): self.run_installer('aarch64')

    def test_unsupported(self): self.run_installer('riscv64')

    def test_named_packages_only(self):
        self.run_installer('x86_64', args=['tgcli'])
        self.run_installer('aarch64', args=['wacli'])
        self.run_installer('x86_64', args=['tgcli', 'wacli'])

    def test_unknown_package_changes_nothing(self):
        result = self.run_installer('x86_64', args=['wacli', 'sgcli'], fails=True)
        self.assertIn("Unknown package 'sgcli'. Choose from: wacli tgcli", result.stderr)

    def test_per_tool_installer(self):
        self.run_installer('x86_64', default=['wacli'])
        self.run_installer('x86_64', default=['wacli'], args=['tgcli'])

    def test_bar_widget_command_is_the_readme_one(self):
        readme = (ROOT / 'README.md').read_text()
        self.assertIn('omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable', readme)

    def test_points_out_earlier_install_without_removing_it(self):
        result = self.run_installer('aarch64', earlier_install=True)
        for package in PACKAGES:
            self.assertIn(f'rm ~/.local/bin/{package}', result.stdout)
            self.assertIn(f'rm ~/.config/systemd/user/{package}-sync.service', result.stdout)
        result = self.run_installer('aarch64', earlier_install=True, args=['wacli'])
        self.assertNotIn('rm ~/.local/bin/tgcli', result.stdout)


class VerificationTests(unittest.TestCase):
    def test_exact_release_and_native_architecture(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            copy_script(root, 'bin/verify-release')
            copy_script(root, 'packaging/PKGBUILD')
            executable(root / 'uname', 'echo aarch64\n')
            executable(root / 'bin/arch-run', 'printf "%s\\0" "$@" > "$CALL_LOG"\n')
            log = root / 'args'
            env = dict(os.environ, PATH=f'{root}:{os.environ["PATH"]}', CALL_LOG=str(log))
            subprocess.run(['bash', str(root / 'bin/verify-release'), '0.4.2', 'aarch64'], env=env, check=True)
            args = log.read_bytes().decode().split('\0')[:-1]
            self.assertIn('WACLI_RELEASES_URL=https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.4.2', args)
            self.assertIn('EXPECTED_ARCH=aarch64', args)
            self.assertIn('EXPECTED_PACKAGES=wacli tgcli', args)
            self.assertNotIn('releases/latest', '\n'.join(args))
            subprocess.run(['bash', '-n'], input=args[-1], text=True, check=True)
            log.unlink()
            result = subprocess.run(['bash', str(root / 'bin/verify-release'), '0.4.2', 'x86_64'], env=env, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(log.exists())


class RecipeTests(unittest.TestCase):
    """The real PKGBUILD's functions, traced, with a stand-in compiler."""

    def run_recipe(self, key=True, tgcli_fails=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            version = subprocess.check_output(['sed', '-n', 's/^pkgver=//p', str(ROOT / 'packaging/PKGBUILD')], text=True).strip()
            source = root / 'src' / f'messages-for-omarchy-{version}'
            for name in ('LICENSE', 'README.md', 'docs/telegram.md', 'contrib/systemd/wacli-sync.service', 'contrib/systemd/tgcli-sync.service'):
                (source / name).parent.mkdir(parents=True, exist_ok=True)
                (source / name).write_text(name + '\n')
            (source / 'cmd/tgcli').mkdir(parents=True)
            copy_script(source, 'bin/tgcli-builtin-key')
            mocks = root / 'mocks'
            mocks.mkdir()
            log = root / 'go-calls'
            # Arguments, as a verbose build log or `ps` would show them, and what each call could see.
            executable(mocks / 'go', f'''
echo "go $*"
key=no; [[ ! -e {KEY_SOURCE} ]] || key=yes
given=no; [[ -z ${{TGCLI_API_HASH:-}} ]] || given=yes
echo "go $* | cgo=$CGO_ENABLED goflags=$GOFLAGS keyfile=$key keyenv=$given" >> "$CALL_LOG"
if [[ $1 == build ]]; then
  [[ $4 != ./cmd/tgcli || -z ${{FAIL_TGCLI:-}} ]] || exit 1
  mkdir -p "$(dirname "$3")"
  echo "$4 keyfile=$key" > "$3"
fi
''')
            driver = root / 'driver'
            driver.write_text(f'''set -euo pipefail
srcdir={root}/src CPPFLAGS= CFLAGS=-O2 CXXFLAGS= LDFLAGS=
source {ROOT}/packaging/PKGBUILD
prepare
(build)
(check)
for name in "${{pkgname[@]}}"; do
  (pkgname=$name pkgdir={root}/pkg/$name; "package_$name")
done
''')
            env = dict(without_key(os.environ), PATH=f'{mocks}:{os.environ["PATH"]}', CALL_LOG=str(log))
            if key:
                env.update(TGCLI_API_ID=FAKE_ID, TGCLI_API_HASH=FAKE_HASH)
            if tgcli_fails:
                env['FAIL_TGCLI'] = '1'
            result = subprocess.run(['bash', '-x', str(driver)], env=env, capture_output=True, text=True)
            calls = log.read_text()
            # Whatever happened, the key is in no output, trace or argument, and not left on disk.
            self.assertNotIn(FAKE_HASH, result.stdout + result.stderr + calls)
            self.assertFalse((source / KEY_SOURCE).exists())
            if tgcli_fails:
                self.assertNotEqual(result.returncode, 0)
                return
            self.assertEqual(result.returncode, 0, result.stderr)
            built = {line.split(' | ')[0]: line for line in calls.splitlines()}
            wacli = built['go build -o build/wacli ./cmd/wacli']
            self.assertIn('cgo=1 goflags=-buildmode=pie -trimpath -ldflags=-linkmode=external -mod=readonly -modcacherw', wacli)
            self.assertIn('keyfile=no', wacli)
            tgcli = built['go build -o build/tgcli ./cmd/tgcli']
            self.assertIn('cgo=0 goflags=-buildmode=pie -trimpath -mod=readonly -modcacherw', tgcli)
            self.assertIn('keyfile=yes' if key else 'keyfile=no', tgcli)
            # One test run for the repository, with no app key in reach.
            tests = [line for line in calls.splitlines() if line.startswith('go test')]
            self.assertEqual(len(tests), 1)
            self.assertIn('go test ./... | cgo=1', tests[0])
            self.assertIn('keyfile=no keyenv=no', tests[0])
            docs = {'wacli': 'README.md', 'tgcli': 'telegram.md'}
            for package in PACKAGES:
                files = sorted(str(f.relative_to(root / 'pkg' / package)) for f in (root / 'pkg' / package).rglob('*') if f.is_file())
                self.assertEqual(files, sorted([
                    f'usr/bin/{package}', f'usr/lib/systemd/user/{package}-sync.service',
                    f'usr/share/doc/{package}/{docs[package]}', f'usr/share/licenses/{package}/LICENSE']))
                self.assertEqual((root / 'pkg' / package / 'usr/bin' / package).stat().st_mode & 0o777, 0o755)
                self.assertTrue((root / 'pkg' / package / 'usr/bin' / package).read_text().startswith(f'./cmd/{package} '))
                self.assertEqual((root / f'pkg/{package}/usr/lib/systemd/user/{package}-sync.service').read_text(),
                                 f'contrib/systemd/{package}-sync.service\n')
            # No unit is enabled by a package.
            self.assertEqual([f for f in (root / 'pkg').rglob('*') if f.is_symlink()], [])
            self.assertIn('keyfile=yes' if key else 'keyfile=no', (root / 'pkg/tgcli/usr/bin/tgcli').read_text())

    def test_with_key(self): self.run_recipe()
    def test_without_key(self): self.run_recipe(key=False)
    def test_failed_build_leaves_no_key(self): self.run_recipe(tgcli_fails=True)


class PackageBuildTests(unittest.TestCase):
    def build(self, key=True, built_key=None, commit_key=False):
        """Run bin/build-package on a committed fixture; makepkg is a stand-in that builds the way the PKGBUILD does."""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source_fixture(root)
            copy_script(root, 'bin/build-package')
            if commit_key:
                (root / KEY_SOURCE).write_text('package main\n')
            commit = commit_fixture(root)
            recipe = root / 'packaging/PKGBUILD'
            recipe.write_text('uncommitted recipe must not be built\n')
            mocks = root / 'mocks'
            mocks.mkdir()
            executable(mocks / 'uname', 'echo aarch64\n')
            executable(mocks / 'go', 'exit 0\n')
            executable(mocks / 'makepkg', f'''
grep -qx 'source=(source.tar.gz)' PKGBUILD
sum=$(sha256sum source.tar.gz | cut -d" " -f1)
grep -qx "sha256sums=('$sum')" PKGBUILD
tar -tzf source.tar.gz > listing
grep -qx messages-for-omarchy-0.4.2/cmd/wacli/main.go listing
grep -qx messages-for-omarchy-0.4.2/cmd/tgcli/main.go listing
! grep -q zz_builtin_key listing
tar -xzf source.tar.gz
mkdir -p "$GOMODCACHE/cache" "$GOCACHE"
(cd messages-for-omarchy-0.4.2 && bin/tgcli-builtin-key {KEY_SOURCE})
source=none
[[ ! -e messages-for-omarchy-0.4.2/{KEY_SOURCE} ]] || source='built in'
source=${{BUILT_KEY:-$source}}
mkdir -p wacli/usr/bin tgcli/usr/bin
printf '#!/bin/sh\\necho wacli version 0.4.2\\n' > wacli/usr/bin/wacli
sed "s/KEY_SOURCE/$source/" "$TGCLI_STUB" > tgcli/usr/bin/tgcli
for package in wacli tgcli; do
  chmod +x "$package/usr/bin/$package"
  printf 'pkgname = %s\\npkgver = 0.4.2-1\\narch = aarch64\\n' "$package" > "$package/.PKGINFO"
  tar -C "$package" -czf "$PKGDEST/$package-0.4.2-1-aarch64.pkg.tar.zst" .PKGINFO usr
done
''')
            (root / 'tgcli-stub').write_text(tgcli_stub('KEY_SOURCE'))
            executable(mocks / 'bsdtar', 'exec tar "$@"\n')
            modcache = root / 'module cache'
            output = root / 'output'
            env = dict(without_key(os.environ), PATH=f'{mocks}:{os.environ["PATH"]}', GOMODCACHE=str(modcache), TGCLI_STUB=str(root / 'tgcli-stub'))
            env.pop('GOCACHE', None)
            if key:
                env.update(TGCLI_API_ID=FAKE_ID, TGCLI_API_HASH=FAKE_HASH)
            if built_key:
                env['BUILT_KEY'] = built_key
            result = subprocess.run(['bash', str(root / 'bin/build-package'), 'aarch64', str(output)], env=env, capture_output=True, text=True)
            # The log CI would keep never holds the key.
            self.assertNotIn(FAKE_HASH, result.stdout + result.stderr)
            if result.returncode == 0:
                self.assertEqual((output / 'source-commit.txt').read_text().strip(), commit)
                self.assertTrue((modcache / 'cache').is_dir())
                self.assertTrue((root / 'target/package-cache/aarch64/gobuild').is_dir())
                for package in PACKAGES:
                    self.assertTrue((output / f'{package}-0.4.2-1-aarch64.pkg.tar.zst').is_file())
                # Nothing but packages and the two records: the key is in no file beside them.
                self.assertEqual(sorted(f.name for f in output.iterdir()), sorted(
                    [f'{package}-0.4.2-1-aarch64.pkg.tar.zst' for package in PACKAGES] + ['source-commit.txt', 'tgcli-app-key.txt']))
            foreign = subprocess.run(['bash', str(root / 'bin/build-package'), 'x86_64'], env=env, capture_output=True)
            self.assertNotEqual(foreign.returncode, 0)
            return result, (output / 'tgcli-app-key.txt').read_text() if (output / 'tgcli-app-key.txt').exists() else None

    def test_committed_source_cache_and_provenance(self):
        result, record = self.build()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(record, 'built in\n')
        self.assertIn('tgcli app key: built in', result.stdout)

    def test_builds_without_a_key_and_says_so(self):
        result, record = self.build(key=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(record, 'none\n')
        self.assertIn('tgcli app key: none', result.stdout)

    def test_a_key_given_but_not_built_in_fails(self):
        result, record = self.build(built_key='none')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('An app key was given, yet the built tgcli reports none.', result.stderr)
        self.assertIsNone(record)

    def test_a_committed_key_source_is_refused(self):
        result, record = self.build(commit_key=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('zz_builtin_key.go is committed', result.stderr)
        self.assertIsNone(record)


class KeySourceTests(unittest.TestCase):
    def test_asks_the_binary_with_nothing_of_this_machine(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            # Answers "environment" or "files" if the caller's key could reach it.
            executable(root / 'tgcli', '''
[[ "$1 $2" == 'doctor --json' ]]
source='built in'
[[ -z ${TGCLI_API_ID:-}${TGCLI_API_HASH:-} ]] || source=environment
[[ ! -e $HOME/.config/messages-for-omarchy/telegram-api-hash && ! -e $XDG_CONFIG_HOME/messages-for-omarchy/telegram-api-hash ]] || source=files
printf '{\\n  "api_key": "%s"\\n}\\n' "$source"
exit 1
''')
            home = root / 'home'
            (home / '.config/messages-for-omarchy').mkdir(parents=True)
            (home / '.config/messages-for-omarchy/telegram-api-hash').write_text(FAKE_HASH)
            env = dict(os.environ, HOME=str(home), XDG_CONFIG_HOME=str(home / '.config'), TGCLI_API_ID=FAKE_ID, TGCLI_API_HASH=FAKE_HASH)
            result = subprocess.run(['bash', str(ROOT / 'bin/tgcli-key-source'), str(root / 'tgcli')], env=env, capture_output=True, text=True)
            self.assertEqual((result.returncode, result.stdout), (0, 'built in\n'), result.stderr)
            executable(root / 'tgcli', 'echo "{}"\n')
            result = subprocess.run(['bash', str(ROOT / 'bin/tgcli-key-source'), str(root / 'tgcli')], env=env, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout, '')


class ReleaseTests(unittest.TestCase):
    def run_release(self, failure=''):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source_fixture(root)
            copy_script(root, 'bin/release')
            if failure == 'tgcli-version':
                (root / 'cmd/tgcli/main.go').write_text(SOURCE_VERSION.replace('0.4.2', '0.4.1'))
            if failure == 'pkgver':
                (root / 'packaging/PKGBUILD').write_text(RECIPE.replace('pkgver=0.4.2', 'pkgver=0.4.1'))
            installer = 'installer fixture\nDEFAULT_PACKAGES=("${PACKAGES[@]}")\nend\n'
            (root / 'packaging/repo/install.sh').write_text(installer)
            commit = commit_fixture(root, ['tag', 'v0.4.2'])
            binary = root / 'mocks'
            binary.mkdir()
            log = root / 'calls'
            log.touch()
            for source in ('built in', 'none'):
                (root / f'tgcli-{source}').write_text(tgcli_stub(source))
            # The maintainer's machine can run only its own architecture's binaries.
            executable(binary / 'uname', 'echo aarch64\n')
            executable(binary / 'gh', '''
echo "gh $*" >> "$CALL_LOG"
case "$1 $2" in
  'api '*) echo "$COMMIT" ;;
  'run list') echo 123 ;;
  'run watch') [[ $FAILURE != ci ]] ;;
  'run view') printf '%s\\tpush\\tsuccess\\tNative packages\\n' "$COMMIT" ;;
  'run download')
    arch=x86_64
    [[ "$*" != *wacli-aarch64* ]] || arch=aarch64
    dest=${!#}; mkdir -p "$dest"
    provenance=$COMMIT
    [[ $FAILURE != source || $arch != aarch64 ]] || provenance=wrong
    echo "$provenance" > "$dest/source-commit.txt"
    metadata_arch=$arch
    [[ $FAILURE != architecture || $arch != aarch64 ]] || metadata_arch=x86_64
    for package in wacli tgcli; do
      [[ $FAILURE != missing-package || $package != tgcli || $arch != aarch64 ]] || continue
      meta=$dest/meta-$package; mkdir -p "$meta/usr/bin"
      printf 'pkgname = %s\\npkgver = 0.4.2-1\\narch = %s\\n' "$package" "$metadata_arch" > "$meta/.PKGINFO"
      built='built in'
      [[ $FAILURE != keyless-binary ]] || built=none
      cp "$FIXTURES/tgcli-$built" "$meta/usr/bin/$package"
      tar -C "$meta" -czf "$dest/$package-0.4.2-1-$arch.pkg.tar.zst" .PKGINFO usr
    done
    # What each build recorded of its own tgcli. An x86_64 binary cannot be asked on this machine.
    record='built in'
    [[ $FAILURE != keyless-record || $arch != x86_64 ]] || record=none
    [[ $FAILURE == no-key-record ]] || echo "$record" > "$dest/tgcli-app-key.txt" ;;
  'release view') echo true ;;
esac
''')
            executable(binary / 'bsdtar', 'exec tar "$@"\n')
            executable(binary / 'gpg', '''
echo "gpg $*" >> "$CALL_LOG"
if [[ "$*" == *--detach-sign* ]]; then
  [[ $FAILURE != signing ]] || exit 1
  touch "${!#}.sig"
elif [[ "$*" == *--export* ]]; then echo public-key; fi
''')
            executable(binary / 'repo-add', '''
echo "repo-add $*" >> "$CALL_LOG"
while [[ $1 != *.db.tar.gz ]]; do shift; done
repo=${1%.db.tar.gz}
for suffix in db.tar.gz db.tar.gz.sig files.tar.gz files.tar.gz.sig; do echo database > "$repo.$suffix"; done
for suffix in db db.sig files files.sig; do
  target=${suffix/.sig/}.tar.gz
  [[ $suffix != *.sig ]] || target+=.sig
  ln -s "$repo.$target" "$repo.$suffix"
done
''')
            env = dict(os.environ, PATH=f'{binary}:{os.environ["PATH"]}', CALL_LOG=str(log), COMMIT=commit, FAILURE=failure, FIXTURES=str(root))
            result = subprocess.run(['bash', 'bin/release', '0.4.2'], cwd=root, env=env, capture_output=True, text=True)
            calls = log.read_text()
            if failure:
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn('gh release upload', calls)
                if failure != 'signing':
                    self.assertNotIn('--detach-sign', calls)
                if failure.startswith('keyless') or failure == 'no-key-record':
                    self.assertIn('no built-in Telegram app key', result.stderr)
                    self.assertIn('Not publishing', result.stderr)
            else:
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                assets = next(root.glob('target/release-repo-*/assets'))
                expected = {'install.sh'}
                for repo, arch in (('wacli', 'x86_64'), ('wacli-aarch64', 'aarch64')):
                    self.assertTrue((assets / f'{repo}.db').is_file())
                    self.assertFalse((assets / f'{repo}.db').is_symlink())
                    self.assertFalse((assets / f'{repo}.db.tar.gz').exists())
                    self.assertTrue((assets / f'{repo}-signing-key.asc').exists())
                    expected |= {f'{repo}.db', f'{repo}.db.sig', f'{repo}.files', f'{repo}.files.sig', f'{repo}-signing-key.asc'}
                    # One database per architecture holds every package.
                    self.assertIn(f'{repo}.db.tar.gz wacli-0.4.2-1-{arch}.pkg.tar.zst tgcli-0.4.2-1-{arch}.pkg.tar.zst\n', calls)
                    for package in PACKAGES:
                        expected |= {f'{package}-0.4.2-1-{arch}.pkg.tar.zst', f'{package}-0.4.2-1-{arch}.pkg.tar.zst.sig'}
                self.assertIn('gh release upload v0.4.2', calls)
                self.assertIn('gh release edit v0.4.2', calls)
                self.assertEqual((assets / 'install.sh').read_text(), installer)
                for package in PACKAGES:
                    expected.add(f'install-{package}.sh')
                    self.assertEqual((assets / f'install-{package}.sh').read_text(),
                                     f'installer fixture\nDEFAULT_PACKAGES=({package})\nend\n')
                # Exactly these are uploaded: no extracted binary, no build record.
                self.assertEqual({f.name for f in assets.iterdir()}, expected)

    def test_success(self): self.run_release()
    def test_wrong_source(self): self.run_release('source')
    def test_wrong_architecture(self): self.run_release('architecture')
    def test_ci_failure(self): self.run_release('ci')
    def test_signing_failure(self): self.run_release('signing')
    def test_pkgver_mismatch(self): self.run_release('pkgver')
    def test_tgcli_version_mismatch(self): self.run_release('tgcli-version')
    def test_missing_package(self): self.run_release('missing-package')
    def test_tgcli_without_key_per_its_build(self): self.run_release('keyless-record')
    def test_tgcli_without_key_per_its_binary(self): self.run_release('keyless-binary')
    def test_tgcli_without_key_record(self): self.run_release('no-key-record')


if __name__ == '__main__':
    unittest.main()
