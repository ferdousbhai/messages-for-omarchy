#!/usr/bin/env python3
"""Exercise installer routing, release provenance, the package recipe and the package build without touching system config or keys."""
from concurrent.futures import ThreadPoolExecutor
import os
import re
import shutil
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
SOURCE_VERSION = 'package main\n\nconst version = "0.4.2"\n'
PACKAGES = ('wacli', 'tgcli', 'sigcli', 'gmsgcli', 'imsgcli')
# The tools that are a module of their own, in a folder of their name.
MODULES = {'sigcli': 'sigcli', 'gmsgcli': 'texts', 'imsgcli': 'texts'}
# The packages that are not a tool (the recipe's _apps): the window over the four.
APPS = ('messages',)
ALL = PACKAGES + APPS
NAMES = ' '.join(ALL)
APP_MANIFEST = '[package]\nname = "messages"\nversion = "0.4.2"\n\n[dependencies]\nserde = { version = "1" }\n'
RECIPE = "pkgname=(wacli tgcli sigcli gmsgcli imsgcli messages)\n_apps=(messages)\npkgver=0.4.2\nmakedepends=('go' 'git' 'rust')\nsource=(original)\nsha256sums=(SKIP)\n"
# A made-up Telegram app key. Its hash must never reach a log or a command line.
FAKE_ID = '7654321'
FAKE_HASH = 'fedcba9876543210fedcba9876543210'
KEY_SOURCE = 'cmd/tgcli/zz_builtin_key.go'


SANDBOX = subprocess.run(['bwrap', '--unshare-all', '--ro-bind', '/usr', '/usr', '--symlink', 'usr/lib', '/lib', '--symlink', 'usr/lib', '/lib64',
                          '--symlink', 'usr/bin', '/bin', '/usr/bin/true'], capture_output=True).returncode == 0 if shutil.which('bwrap') else False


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


def version_file(package):
    """sigcli is a module of its own, and texts (gmsgcli, imsgcli); the others are commands of the root module. The app is a crate."""
    if package in APPS:
        return 'app/Cargo.toml'
    return (f'{MODULES[package]}/' if package in MODULES else '') + f'cmd/{package}/main.go'


def version_source(package):
    return APP_MANIFEST if package in APPS else SOURCE_VERSION


def source_fixture(root):
    for package in ALL:
        (root / version_file(package)).parent.mkdir(parents=True)
        (root / version_file(package)).write_text(version_source(package))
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
    def run_installer(self, arch, earlier_install=False, args=(), default=None, fails=False, piped=False, old_repo=False, with_skill=False, skill_refused=None, no_passwd=False, pin_release=False, installed_plugin=False, installed_skills=()):
        wanted = list(args) or list(default or ALL)
        cli_args = []
        if with_skill:
            cli_args.append('--with-skill')
        if pin_release:
            cli_args.append('--pin-release')
        cli_args.extend(args)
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
            suffix = '-aarch64' if arch == 'aarch64' else ''
            if old_repo:
                # As an install from before 0.29.1 left it.
                (etc / f'pacman.d/wacli{suffix}.conf').write_text(f'[wacli{suffix}]\nServer = https://github.com/ferdousbhai/wacli/releases/latest/download\n')
                (etc / 'pacman.conf').write_text(f'Include = {etc}/pacman.d/wacli{suffix}.conf\n[other]\n')
                (hook / f'wacli{suffix}').write_text('#!/bin/bash\n')
            if earlier_install:
                (home / '.local/bin').mkdir(parents=True)
                (home / '.config/systemd/user').mkdir(parents=True)
                for package in PACKAGES:
                    (home / '.local/bin' / package).write_text('go install build')
                    (home / f'.config/systemd/user/{package}-sync.service').write_text('[Service]\n')
            if installed_plugin:
                (home / '.config/omarchy/plugins/ferdousbhai.messages').mkdir(parents=True)
            for skill in installed_skills:
                (home / f'.agents/skills/{skill}').mkdir(parents=True, exist_ok=True)
                (home / f'.agents/skills/{skill}/SKILL.md').write_text(f'# {skill} skill\n')
            executable(binary / 'sudo', 'exec "$@"\n')
            executable(binary / 'chown', 'exit 0\n')
            executable(binary / 'install', 'while [[ $# -gt 0 ]]; do case "$1" in -d) shift;; -o|-g) shift 2;; *) mkdir -p "$1"; shift;; esac; done\n')
            executable(binary / 'uname', f'echo {arch}\n')
            executable(binary / 'curl', 'echo "curl $*" >> "$CALL_LOG"; while [[ $1 != -o ]]; do shift; done; echo public-key > "$2"\n')
            executable(binary / 'gpg', "printf 'pub:u:4096:1:A89CA1A6A1E74251:1:::u:::scESC:\\nfpr:::::::::52130299581DAD685226900CA89CA1A6A1E74251:\\n'\n")
            executable(binary / 'getent', 'exit 2\n' if no_passwd else f"echo 'root:x:0:0::{home}:/bin/bash'\n")
            for command in ('pacman-key', 'omarchy-pkg-add', 'systemctl'):
                executable(binary / command, 'echo "$0 $*" >> "$CALL_LOG"\n')
            # When pacman -Sy runs, the earlier [wacli] repository must already be gone so stale config is never synced.
            executable(binary / 'pacman', f'''echo "$0 $*" >> "$CALL_LOG"
if [[ $1 == -Sy ]]; then
  ! grep -q wacli {etc}/pacman.conf
  [[ ! -e {etc}/pacman.d/wacli{suffix}.conf ]]
fi
''')
            # The tools themselves, asked for their skill; one of them may refuse (a skill it did not install).
            for package in PACKAGES:
                executable(binary / package, 'echo "$(basename "$0") $* HOME=$HOME" >> "$CALL_LOG"\n' + ('exit 1\n' if package == skill_refused else ''))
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
            if piped:
                # As the one-line command has it: curl ... | sudo bash -s -- <names>
                result = subprocess.run(['sudo', 'bash', '-s', '--', *cli_args], env=env, input=source, capture_output=True, text=True)
            else:
                result = subprocess.run(['bash', str(script), *cli_args], env=env, capture_output=True, text=True)
            if fails or arch not in ('x86_64', 'aarch64'):
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(log.exists())
                self.assertEqual(list((etc / 'pacman.d').iterdir()), [])
                return result
            self.assertEqual(result.returncode, 0, result.stderr)
            repo = 'messages-for-omarchy' + suffix
            other = 'messages-for-omarchy' + ('' if suffix else '-aarch64')
            # The entry under the repository's earlier name is gone: file, Include and hook.
            self.assertEqual(sorted(f.name for f in (etc / 'pacman.d').iterdir()), [f'{repo}.conf'])
            self.assertNotIn('wacli', (etc / 'pacman.conf').read_text())
            self.assertIn('[other]\n', (etc / 'pacman.conf').read_text())
            self.assertEqual([f.name for f in hook.iterdir()], [] if no_passwd else [repo])
            self.assertEqual('Took out the [wacli' in result.stdout, old_repo)
            release_tag = re.search(r'^RELEASE_TAG=(v[0-9.]+)$', source, re.M).group(1)
            conf = (etc / f'pacman.d/{repo}.conf').read_text()
            self.assertIn(f'[{repo}]\n', conf)
            expected_server = (
                f'https://github.com/ferdousbhai/messages-for-omarchy/releases/download/{release_tag}'
                if pin_release else
                'https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download'
            )
            self.assertIn(f'Server = {expected_server}\n', conf)
            self.assertIn('SigLevel = Required DatabaseRequired', conf)
            self.assertFalse((etc / f'pacman.d/{other}.conf').exists())
            self.assertEqual((etc / 'pacman.conf').read_text().count(f'Include = {etc}/pacman.d/{repo}.conf'), 1)
            calls = log.read_text()
            self.assertIn(f'releases/download/{release_tag}/{repo}-signing-key.asc', calls)
            self.assertIn('pacman-key --lsign-key 52130299581DAD685226900CA89CA1A6A1E74251', calls)
            self.assertIn(f'omarchy-pkg-add {" ".join(wanted)}\n', calls)
            # A tool that was already installed is brought up to date, after the missing ones are added.
            self.assertIn(f'pacman -S --needed --noconfirm {" ".join(wanted)}\n', calls)
            self.assertLess(calls.index('omarchy-pkg-add'), calls.index('pacman -S --needed'))
            # The services are the user's to enable, after linking.
            self.assertNotIn('systemctl', calls)
            self.assertEqual((hook / repo).exists(), not no_passwd)
            for package in PACKAGES:
                for line in (f'{package} auth', f'systemctl --user enable --now {package}-sync'):
                    (self.assertIn if package in wanted else self.assertNotIn)(line, result.stdout)
                # Agent skills are opt-in (--with-skill), installed for the desktop user in their home.
                (self.assertIn if (with_skill and package in wanted and not no_passwd) else self.assertNotIn)(f'{package} skill install HOME={home}\n', calls)
            # The app has no account to link, no sync and no skill: it is only said where to find it.
            for app in APPS:
                (self.assertIn if app in wanted else self.assertNotIn)('Every chat in one window', result.stdout)
                self.assertNotIn(f'{app} skill install', calls)
                self.assertNotIn(f'{app}-sync', result.stdout)
                self.assertNotIn(f'{app} auth', result.stdout)
            cli_wanted = [package for package in wanted if package not in APPS]
            if with_skill:
                have = [package for package in cli_wanted if not no_passwd and package != skill_refused]
                if have:
                    self.assertIn(f'Coding agents have the skill of: {" ".join(have)} ', result.stdout)
                if no_passwd:
                    if cli_wanted:
                        self.assertIn(f'The agent skill was not installed for: {" ".join(cli_wanted)}.', result.stdout)
                else:
                    self.assertEqual(f'The agent skill was not installed for: {skill_refused}. To see why: {skill_refused} skill install\n' in result.stdout,
                                     skill_refused in wanted)
            else:
                self.assertNotIn('Coding agents have the skill of:', result.stdout)
                missing_skills = [p for p in cli_wanted if no_passwd or p not in installed_skills]
                if missing_skills:
                    self.assertIn('Optional coding-agent skills:', result.stdout)
                else:
                    self.assertNotIn('Optional coding-agent skills:', result.stdout)
            # Keeping a sync running after logout is said only where a tool, which has one, is installed.
            (self.assertIn if any(package not in APPS for package in wanted) else self.assertNotIn)(
                'loginctl enable-linger "$USER"', result.stdout)
            (self.assertNotIn if installed_plugin else self.assertIn)(
                'omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable', result.stdout)
            return result

    def test_x86(self):
        result = self.run_installer('x86_64')
        self.assertNotIn('Note:', result.stdout)

    def test_arm(self): self.run_installer('aarch64')

    def test_with_skill_installs_agent_skills(self):
        self.run_installer('x86_64', with_skill=True)
        self.run_installer('aarch64', with_skill=True, args=['tgcli'])

    def test_pin_release_keeps_tagged_server(self):
        self.run_installer('x86_64', pin_release=True)

    def test_a_skill_the_tool_will_not_replace_is_said_and_stops_nothing(self):
        self.run_installer('x86_64', with_skill=True, skill_refused='tgcli')
        self.run_installer('aarch64', with_skill=True, skill_refused='wacli', args=['wacli'])

    def test_an_install_under_the_earlier_repository_name_moves_to_the_new_one(self):
        self.run_installer('x86_64', old_repo=True)
        self.run_installer('aarch64', old_repo=True, args=['tgcli'])

    def test_missing_passwd_entry_does_not_abort(self):
        self.run_installer('x86_64', no_passwd=True)
        self.run_installer('x86_64', with_skill=True, no_passwd=True)
        self.run_installer('aarch64', no_passwd=True, args=['messages'])

    def test_unsupported(self): self.run_installer('riscv64')

    def test_named_packages_only(self):
        self.run_installer('x86_64', args=['tgcli'])
        self.run_installer('aarch64', args=['wacli'])
        self.run_installer('x86_64', args=['tgcli', 'wacli'])
        self.run_installer('aarch64', args=['sigcli'])
        self.run_installer('x86_64', args=['imsgcli'])
        self.run_installer('x86_64', args=['messages'])
        self.run_installer('aarch64', args=['messages', 'tgcli'])

    def test_piped_into_sudo_bash_as_the_one_line_command_does(self):
        # ferdousbhai.com/messages/install.sh | sudo bash [-s -- <names>]
        self.run_installer('x86_64', piped=True)
        self.run_installer('x86_64', args=['tgcli'], piped=True)

    def test_unknown_package_changes_nothing(self):
        result = self.run_installer('x86_64', args=['wacli', 'sgcli'], fails=True)
        self.assertIn("Unknown package 'sgcli'. Choose from: wacli tgcli sigcli gmsgcli imsgcli", result.stderr)

    def test_per_tool_installer(self):
        self.run_installer('x86_64', default=['wacli'])
        self.run_installer('x86_64', default=['wacli'], args=['tgcli'])
        self.run_installer('aarch64', default=['messages'])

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

    def test_skips_installed_plugin_and_skill_hints(self):
        partial = self.run_installer('x86_64', args=['wacli', 'tgcli'], installed_plugin=True, installed_skills=('wacli',))
        self.assertNotIn('Messages in the bar: omarchy plugin add', partial.stdout)
        self.assertIn('Optional coding-agent skills: tgcli skill install', partial.stdout)
        self.assertNotIn('wacli skill install', partial.stdout)

        complete = self.run_installer('x86_64', args=['wacli', 'tgcli'], installed_plugin=True, installed_skills=('wacli', 'tgcli'))
        self.assertNotIn('Messages in the bar: omarchy plugin add', complete.stdout)
        self.assertNotIn('Optional coding-agent skills', complete.stdout)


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
            self.assertIn(f'EXPECTED_PACKAGES={NAMES}', args)
            self.assertIn(f'EXPECTED_APPS={" ".join(APPS)}', args)
            self.assertNotIn('releases/latest', '\n'.join(args))
            subprocess.run(['bash', '-n'], input=args[-1], text=True, check=True)
            log.unlink()
            result = subprocess.run(['bash', str(root / 'bin/verify-release'), '0.4.2', 'x86_64'], env=env, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertFalse(log.exists())

    def test_only_the_installer_here_is_run_and_only_when_the_published_one_is_it(self):
        """A release's installers are downloaded to be compared with the one in the checkout; what then runs is the
        checkout's. Nothing downloaded is ever executed, and a published installer that differs stops the check."""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            copy_script(root, 'bin/verify-release')
            copy_script(root, 'packaging/PKGBUILD')
            executable(root / 'uname', 'echo aarch64\n')
            executable(root / 'bin/arch-run', 'printf "%s\\0" "$@" > "$CALL_LOG"\n')
            env = dict(os.environ, PATH=f'{root}:{os.environ["PATH"]}', CALL_LOG=str(root / 'args'))
            subprocess.run(['bash', str(root / 'bin/verify-release'), '0.4.2', 'aarch64'], env=env, check=True)
            inside = (root / 'args').read_bytes().decode().split('\0')[-2]
            ran = [line.split() for line in inside.splitlines() if line.split()[:1] == ['bash']]
            self.assertEqual([line[:2] for line in ran], [['bash', '/source/packaging/repo/install.sh']] * 2)
            saved = re.findall(r' -o "?(\S+?)"?$', inside, re.M)
            self.assertEqual(len(saved), 2)
            for path in saved:
                # A download is only ever an argument of cmp.
                self.assertTrue(path.startswith('/tmp/published-install'), path)
                self.assertEqual([line[:line.index(path)].split('|')[-1].split()[0] for line in inside.splitlines() if path in line and ' -o ' not in line], ['cmp'], path)
            # The comparison itself, as the Arch root runs it, with this folder for / and files for the release.
            compare = re.sub(r'/(source|tmp)/', lambda found: f'{root}{found.group(0)}', inside[inside.index('curl '):inside.index('first=')])
            here = (ROOT / 'packaging/repo/install.sh').read_text()
            (root / 'source/packaging/repo').mkdir(parents=True)
            (root / 'source/packaging/repo/install.sh').write_text(here)
            (root / 'tmp').mkdir()
            release = root / 'release'
            release.mkdir()
            executable(root / 'curl', 'cp "$RELEASE/${5##*/}" "$7"\n')

            def publish(changed=None):
                (release / 'install.sh').write_text(here)
                for package in ALL:
                    (release / f'install-{package}.sh').write_text(here.replace('DEFAULT_PACKAGES=("${PACKAGES[@]}")', f'DEFAULT_PACKAGES=({package})'))
                if changed:
                    with (release / changed).open('a') as file:
                        file.write('echo not what was tagged\n')
                return subprocess.run(['bash', '-euo', 'pipefail', '-c', compare], capture_output=True, text=True, env=dict(
                    env, RELEASE=str(release), EXPECTED_VERSION='0.4.2', EXPECTED_PACKAGES=NAMES, WACLI_RELEASES_URL='https://example.invalid/v0.4.2'))

            result = publish()
            self.assertEqual(result.returncode, 0, result.stderr)
            result = publish('install.sh')
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('run this from a checkout of v0.4.2', result.stderr)
            self.assertNotEqual(publish(f'install-{ALL[-1]}.sh').returncode, 0)


class RecipeTests(unittest.TestCase):
    """The real PKGBUILD's functions, traced, with a stand-in compiler."""

    def run_recipe(self, key=True, tgcli_fails=False, cached=None):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            version = subprocess.check_output(['sed', '-n', 's/^pkgver=//p', str(ROOT / 'packaging/PKGBUILD')], text=True).strip()
            source = root / 'src' / f'messages-for-omarchy-{version}'
            for name in ('LICENSE', 'sigcli/LICENSE', 'texts/LICENSE', 'texts/contrib/systemd/gmsgcli-sync.service', 'texts/contrib/systemd/imsgcli-sync.service', 'docs/google-messages.md', 'docs/imessage.md', 'README.md', 'docs/whatsapp.md', 'docs/folders.md', 'docs/commands.md',
                         'docs/telegram.md', 'docs/signal.md', 'contrib/systemd/wacli-sync.service',
                         'contrib/systemd/tgcli-sync.service', 'sigcli/contrib/systemd/sigcli-sync.service',
                         'docs/app.md', 'app/Cargo.toml', 'app/data/messages.desktop', 'app/data/messages.svg', 'plugin/setup.sh',
                         'app/THIRD_PARTY_NOTICES.md', 'app/licenses/Lucide-ISC.txt', 'app/licenses/Strata-MIT.txt'):
                (source / name).parent.mkdir(parents=True, exist_ok=True)
                (source / name).write_text(name + '\n')
            (source / 'cmd/tgcli').mkdir(parents=True)
            copy_script(source, 'bin/tgcli-builtin-key')
            # The link check: which program it was given, and what that one may link (the built programs here are stand-ins).
            executable(source / 'bin/check-links', 'echo "check-links ${1#"$PKG_ROOT/"} | ${*:2}" >> "$CALL_LOG"\n')
            # sigcli's library script: what it was asked, where, and whether cargo could reach the network.
            cache = cached or root / 'src/libsignal'
            executable(source / 'sigcli/build-libsignal.sh', '''
[[ $SIGCLI_LIBSIGNAL_DIR == "$EXPECTED_CACHE" ]]
lib=$SIGCLI_LIBSIGNAL_DIR/libsignal-pinned/arch
echo "build-libsignal ${1:-build} | keyenv=$([[ -n ${TGCLI_API_ID:-}${TGCLI_API_HASH:-} ]] && echo yes || echo no) offline=${CARGO_NET_OFFLINE:-no} have=$([[ -f $lib/libsignal_ffi.a ]] && echo yes || echo no)" >> "$CALL_LOG"
case "${1:-}" in
  --fetch) [[ -f $lib/libsignal_ffi.a ]] || mkdir -p "$SIGCLI_LIBSIGNAL_DIR/libsignal-pinned/src" ;;
  --dir) echo "$lib" ;;
  '') [[ -f $lib/libsignal_ffi.a || -d $SIGCLI_LIBSIGNAL_DIR/libsignal-pinned/src ]]   # nothing is fetched while building
      mkdir -p "$lib"; touch "$lib/libsignal_ffi.a"; echo "$lib" ;;
esac
''')
            mocks = root / 'mocks'
            mocks.mkdir()
            log = root / 'go-calls'
            # Arguments, as a verbose build log or `ps` would show them, and what each call could see.
            executable(mocks / 'go', f'''
echo "go $*"
key=no; [[ ! -e {KEY_SOURCE} ]] || key=yes
given=no; [[ -z ${{TGCLI_API_HASH:-}} ]] || given=yes
where=.; [[ $PWD != */sigcli && $PWD != */texts ]] || where=${{PWD##*/}}
echo "go $* | in=$where cgo=$CGO_ENABLED goflags=$GOFLAGS keyfile=$key keyenv=$given library=${{LIBRARY_PATH:-}} gocache=${{GOCACHE:-shared}}" >> "$CALL_LOG"
if [[ $1 == build ]]; then
  [[ $4 != ./cmd/tgcli || -z ${{FAIL_TGCLI:-}} ]] || exit 1
  mkdir -p "$(dirname "$3")"
  echo "$4 keyfile=$key" > "$3"
fi
''')
            # The app's compiler: what it was asked, which crates folder it used, and whether it could see the key.
            executable(mocks / 'cargo', '''
echo "cargo $* | home=${CARGO_HOME:-default} keyenv=$([[ -n ${TGCLI_API_ID:-}${TGCLI_API_HASH:-} ]] && echo yes || echo no)" >> "$CALL_LOG"
if [[ $1 == build ]]; then mkdir -p app/target/release; echo "cargo $*" > app/target/release/messages; fi
''')
            driver = root / 'driver'
            driver.write_text(f'''set -euo pipefail
srcdir={root}/src CPPFLAGS= CFLAGS=-O2 CXXFLAGS= LDFLAGS=
source {ROOT}/packaging/PKGBUILD
# As makepkg runs them: one after the other in one shell, so what a step
# unsets or exports is still so in the next.
prepare
build
check
for name in "${{pkgname[@]}}"; do
  (pkgname=$name pkgdir={root}/pkg/$name; "package_$name")
done
''')
            env = dict(without_key(os.environ), PATH=f'{mocks}:{os.environ["PATH"]}', CALL_LOG=str(log), EXPECTED_CACHE=str(cache),
                       PKG_ROOT=str(root / 'pkg'))
            env.pop('SIGCLI_LIBSIGNAL_DIR', None)
            env.pop('LIBRARY_PATH', None)
            env.pop('GOCACHE', None)
            if cached:
                env['SIGCLI_LIBSIGNAL_DIR'] = str(cached)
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
            # A compile that holds the key has a build cache of its own, gone afterwards; nothing else is given the key.
            if key:
                keyed = tgcli.split('gocache=')[1]
                self.assertTrue(keyed.startswith(f'{root}/src/tgcli-gocache.'), keyed)
                self.assertFalse(Path(keyed).exists())
            else:
                self.assertIn('gocache=shared', tgcli)
            for line in calls.splitlines():
                if not line.startswith(('go build -o build/tgcli', 'check-links')):
                    self.assertIn('keyenv=no', line)
                    self.assertTrue(line.startswith(('build-libsignal', 'cargo')) or line.endswith('gocache=shared'), line)
            # The app: its crates fetched in prepare() as the lock file names them, then built and tested with cargo
            # kept off the network, in a crates folder of its own (libsignal's cargo keeps the default one).
            crates = f'home={root}/src/cargo keyenv=no'
            self.assertEqual([line for line in calls.splitlines() if line.startswith('cargo')], [
                f'cargo fetch --locked --manifest-path app/Cargo.toml | {crates}',
                f'cargo build --frozen --release --manifest-path app/Cargo.toml | {crates}',
                f'cargo test --frozen --manifest-path app/Cargo.toml | {crates}'])
            # Each packaged program is held to the libraries and versions its package names; tgcli and the text tools link none.
            self.assertEqual([line for line in calls.splitlines() if line.startswith('check-links')], [
                'check-links wacli/usr/bin/wacli | GLIBC=2.36 libc.so.6',
                'check-links tgcli/usr/bin/tgcli | ',
                'check-links sigcli/usr/bin/sigcli | GLIBC=2.39 GLIBCXX=3.4.30 libc.so.6 libm.so.6 libresolv.so.2 libz.so.1 libstdc++.so.6 libgcc_s.so.1',
                'check-links gmsgcli/usr/bin/gmsgcli | ',
                'check-links imsgcli/usr/bin/imsgcli | ',
                'check-links messages/usr/bin/messages | GLIBC=2.39 libc.so.6 libm.so.6 libgcc_s.so.1 libglib-2.0.so.0 libgobject-2.0.so.0 '
                'libgio-2.0.so.0 libgtk-4.so.1 libpango-1.0.so.0 libgdk_pixbuf-2.0.so.0 libgraphene-1.0.so.0'])
            # sigcli: a module of its own, cgo with wacli's flags, linking the library its script built.
            library = f'{cache}/libsignal-pinned/arch'
            sigcli = built['go build -o ../build/sigcli ./cmd/sigcli']
            self.assertIn('in=sigcli cgo=1 goflags=-buildmode=pie -trimpath -ldflags=-linkmode=external -mod=readonly -modcacherw', sigcli)
            self.assertIn(f'library={library}', sigcli)
            # texts: a module of its own too, pure Go like tgcli.
            for tool in ('gmsgcli', 'imsgcli'):
                self.assertIn('in=texts cgo=0 goflags=-buildmode=pie -trimpath -mod=readonly -modcacherw', built[f'go build -o ../build/{tool} ./cmd/{tool}'])
            # Modules are downloaded for all, before anything is built.
            order = [line.split(' | ')[0] + next((f' @{m}' for m in MODULES.values() if f' in={m} ' in line), '') for line in calls.splitlines()]
            self.assertLess(order.index('go mod download @sigcli'), order.index('go build -o build/wacli ./cmd/wacli'))
            self.assertLess(order.index('go mod download @texts'), order.index('go build -o build/wacli ./cmd/wacli'))
            self.assertLess(order.index('build-libsignal --fetch'), order.index('go build -o build/wacli ./cmd/wacli'))
            # The library is fetched in prepare() and built with cargo kept offline.
            self.assertIn('build-libsignal build | keyenv=no offline=true', calls)
            self.assertNotIn('build-libsignal --fetch | keyenv=no offline=true', calls)
            # One test run for each module, with no app key in reach.
            tests = [line for line in calls.splitlines() if line.startswith('go test')]
            self.assertEqual(len(tests), 3)
            self.assertIn('go test ./... | in=. cgo=1', tests[0])
            self.assertIn('go test ./... | in=sigcli cgo=1', tests[1])
            self.assertIn(f'library={library}', tests[1])
            self.assertIn('go test ./... | in=texts', tests[2])
            for test in tests:
                self.assertIn('keyfile=no keyenv=no', test)
                self.assertNotIn('-trimpath', test)
            docs = {'wacli': ['whatsapp.md', 'folders.md', 'commands.md'], 'tgcli': ['telegram.md'], 'sigcli': ['signal.md'], 'gmsgcli': ['google-messages.md'], 'imsgcli': ['imessage.md']}
            for package in PACKAGES:
                home = f'{MODULES[package]}/' if package in MODULES else ''
                files = sorted(str(f.relative_to(root / 'pkg' / package)) for f in (root / 'pkg' / package).rglob('*') if f.is_file())
                self.assertEqual(files, sorted([
                    f'usr/bin/{package}', f'usr/lib/systemd/user/{package}-sync.service',
                    *(f'usr/share/doc/{package}/{doc}' for doc in docs[package]), f'usr/share/licenses/{package}/LICENSE']))
                self.assertEqual((root / 'pkg' / package / 'usr/bin' / package).stat().st_mode & 0o777, 0o755)
                self.assertTrue((root / 'pkg' / package / 'usr/bin' / package).read_text().startswith(f'./cmd/{package} '))
                self.assertEqual((root / f'pkg/{package}/usr/lib/systemd/user/{package}-sync.service').read_text(),
                                 f'{home}contrib/systemd/{package}-sync.service\n')
                # Each package carries its own license: sigcli's and texts' are the AGPL's, in their folders.
                self.assertEqual((root / f'pkg/{package}/usr/share/licenses/{package}/LICENSE').read_text(), f'{home}LICENSE\n')
            # The app: its program, its launcher entry and icon, the setup its Accounts dialog runs, and the notices of
            # what is compiled into it. No unit: it saves nothing itself.
            app = root / 'pkg/messages'
            self.assertEqual(sorted(str(f.relative_to(app)) for f in app.rglob('*') if f.is_file()), sorted([
                'usr/bin/messages', 'usr/lib/messages/setup.sh', 'usr/share/applications/messages.desktop',
                'usr/share/icons/hicolor/scalable/apps/messages.svg', 'usr/share/doc/messages/app.md',
                'usr/share/licenses/messages/LICENSE', 'usr/share/licenses/messages/THIRD_PARTY_NOTICES.md',
                'usr/share/licenses/messages/licenses/Lucide-ISC.txt', 'usr/share/licenses/messages/licenses/Strata-MIT.txt']))
            self.assertEqual((app / 'usr/bin/messages').read_text(), 'cargo build --frozen --release --manifest-path app/Cargo.toml\n')
            self.assertEqual((app / 'usr/lib/messages/setup.sh').read_text(), 'plugin/setup.sh\n')
            for program in ('usr/bin/messages', 'usr/lib/messages/setup.sh'):
                self.assertEqual((app / program).stat().st_mode & 0o777, 0o755)
            # No unit is enabled by a package.
            self.assertEqual([f for f in (root / 'pkg').rglob('*') if f.is_symlink()], [])
            self.assertIn('keyfile=yes' if key else 'keyfile=no', (root / 'pkg/tgcli/usr/bin/tgcli').read_text())

    def test_with_key(self): self.run_recipe()
    def test_without_key(self): self.run_recipe(key=False)
    def test_failed_build_leaves_no_key(self): self.run_recipe(tgcli_fails=True)

    def test_library_cache_outside_the_build_tree(self):
        with tempfile.TemporaryDirectory() as cache:
            (Path(cache) / 'libsignal-pinned/arch').mkdir(parents=True)
            (Path(cache) / 'libsignal-pinned/arch/libsignal_ffi.a').touch()
            self.run_recipe(cached=Path(cache))

    def test_licenses_and_build_needs(self):
        recipe = subprocess.check_output(['bash', '-c', '''source "$1"
            printf 'base %s\n' "${license[*]}"; printf 'needs %s\n' "${makedepends[*]}"
            for name in "${pkgname[@]}"; do license=(MIT); eval "$(declare -f "package_$name" | grep license=)"; echo "$name ${license[*]}"; done
            # What each package installs with it: the packages of the libraries its program may link, and for the
            # app GStreamer's plugins, which GTK plays a voice message or a video through.
            for name in "${pkgname[@]}"; do eval "$(declare -f "package_$name" | grep depends=)"; echo "$name needs ${depends[*]}"; done
            ''', '_', str(ROOT / 'packaging/PKGBUILD')], text=True)
        self.assertEqual(recipe, 'base MIT\nneeds go git rust cmake clang protobuf gtk4\nwacli MIT\ntgcli MIT\nsigcli AGPL-3.0-only\ngmsgcli AGPL-3.0-or-later\nimsgcli AGPL-3.0-or-later\nmessages MIT\n'
                         'wacli needs glibc\ntgcli needs glibc\nsigcli needs glibc libgcc libstdc++ zlib\ngmsgcli needs glibc\nimsgcli needs glibc\n'
                         'messages needs glibc libgcc gtk4 glib2 pango gdk-pixbuf2 graphene '
                         'gst-plugins-base gst-plugins-good gst-libav\n')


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
grep -qx messages-for-omarchy-0.4.2/sigcli/cmd/sigcli/main.go listing
grep -qx messages-for-omarchy-0.4.2/texts/cmd/gmsgcli/main.go listing
grep -qx messages-for-omarchy-0.4.2/texts/cmd/imsgcli/main.go listing
grep -qx messages-for-omarchy-0.4.2/app/Cargo.toml listing
[[ $MESSAGES_CARGO_HOME == "$CARGO_CACHE" && -d $MESSAGES_CARGO_HOME ]]
[[ $SIGCLI_LIBSIGNAL_DIR == "$LIBSIGNAL_CACHE" && -d $SIGCLI_LIBSIGNAL_DIR ]]
! grep -q zz_builtin_key listing
tar -xzf source.tar.gz
mkdir -p "$GOMODCACHE/cache" "$GOCACHE"
(cd messages-for-omarchy-0.4.2 && bin/tgcli-builtin-key {KEY_SOURCE})
source=none
[[ ! -e messages-for-omarchy-0.4.2/{KEY_SOURCE} ]] || source='built in'
source=${{BUILT_KEY:-$source}}
mkdir -p wacli/usr/bin tgcli/usr/bin sigcli/usr/bin gmsgcli/usr/bin imsgcli/usr/bin messages/usr/bin
printf '#!/bin/sh\\necho wacli version 0.4.2\\n' > wacli/usr/bin/wacli
printf '#!/bin/sh\\necho sigcli version 0.4.2\\n' > sigcli/usr/bin/sigcli
printf '#!/bin/sh\\necho gmsgcli version 0.4.2\\n' > gmsgcli/usr/bin/gmsgcli
printf '#!/bin/sh\\necho imsgcli version 0.4.2\\n' > imsgcli/usr/bin/imsgcli
printf '#!/bin/sh\\necho messages version 0.4.2\\n' > messages/usr/bin/messages
sed "s/KEY_SOURCE/$source/" "$TGCLI_STUB" > tgcli/usr/bin/tgcli
for package in wacli tgcli sigcli gmsgcli imsgcli messages; do
  chmod +x "$package/usr/bin/$package"
  printf 'pkgname = %s\\npkgver = 0.4.2-1\\narch = aarch64\\n' "$package" > "$package/.PKGINFO"
  tar -C "$package" -czf "$PKGDEST/$package-0.4.2-1-aarch64.pkg.tar.zst" .PKGINFO usr
done
''')
            (root / 'tgcli-stub').write_text(tgcli_stub('KEY_SOURCE'))
            executable(mocks / 'bsdtar', 'exec tar "$@"\n')
            modcache = root / 'module cache'
            output = root / 'output'
            env = dict(without_key(os.environ), PATH=f'{mocks}:{os.environ["PATH"]}', GOMODCACHE=str(modcache), TGCLI_STUB=str(root / 'tgcli-stub'),
                       LIBSIGNAL_CACHE=str(root / 'target/package-cache/aarch64/libsignal'),
                       CARGO_CACHE=str(root / 'target/package-cache/aarch64/cargo'))
            env.pop('MESSAGES_CARGO_HOME', None)
            env.pop('GOCACHE', None)
            env.pop('SIGCLI_LIBSIGNAL_DIR', None)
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
                for package in ALL:
                    self.assertTrue((output / f'{package}-0.4.2-1-aarch64.pkg.tar.zst').is_file())
                # Nothing but packages and the two records: the key is in no file beside them.
                self.assertEqual(sorted(f.name for f in output.iterdir()), sorted(
                    [f'{package}-0.4.2-1-aarch64.pkg.tar.zst' for package in ALL] + ['source-commit.txt', 'tgcli-app-key.txt']))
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
[[ ! -e $HOME/.config/messages-for-omarchy/telegram-api-hash && ! -e ${XDG_CONFIG_HOME:-/none}/messages-for-omarchy/telegram-api-hash ]] || source=files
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
    def run_release(self, failure='', latest='', sandbox=None, real=None):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source_fixture(root)
            copy_script(root, 'bin/release')
            if real:
                # The real script, signing with a key made for this test.
                script = (root / 'bin/release').read_text()
                self.assertEqual(script.count('fingerprint=52130299581DAD685226900CA89CA1A6A1E74251'), 1)
                (root / 'bin/release').write_text(script.replace('52130299581DAD685226900CA89CA1A6A1E74251', real['fingerprint']))
            installer = 'installer fixture\nDEFAULT_PACKAGES=("${PACKAGES[@]}")\nend\n'
            (root / 'packaging/repo/install.sh').write_text(installer)
            # The README's install command names the release whose install.sh it checks.
            pin = '0.4.1' if failure == 'readme-pin' else '0.4.2'
            (root / 'README.md').write_text(f'  curl -fsSLo "$f" https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v{pin}/install.sh &&\n')
            commit = commit_fixture(root, ['tag', 'v0.4.2'])
            binary = root / 'mocks'
            binary.mkdir()
            log = root / 'calls'
            log.touch()
            for source in ('built in', 'none'):
                (root / f'tgcli-{source}').write_text(tgcli_stub(source).replace('case "$1"', f'touch /tmp/tgcli-ran-{root.name} 2>/dev/null\ncase "$1"'))
            # The maintainer's machine can run only its own architecture's binaries.
            executable(binary / 'uname', 'echo aarch64\n')
            executable(binary / 'gh', '''
echo "gh $*" >> "$CALL_LOG"
case "$1 $2" in
  'api repos/ferdousbhai/messages-for-omarchy/releases/latest') echo "${LATEST:-v0.4.1}" ;;
  'api '*) echo "$COMMIT" ;;
  'run list') [[ "$*" == *"--event push --branch v0.4.2 "* ]]; echo 123 ;;
  'run watch') [[ $FAILURE != ci ]] ;;
  'run view')
    branch=v0.4.2
    [[ $FAILURE != branch-run ]] || branch=auto-release/0.4.2   # the same commit, built for a branch without the key
    printf '%s\\t%s\\tpush\\tsuccess\\tNative packages\\n' "$COMMIT" "$branch" ;;
  'run download')
    arch=x86_64
    [[ "$*" != *'--name packages-aarch64 '* ]] || arch=aarch64
    [[ "$*" == *"--name packages-$arch "* ]]
    dest=${!#}; mkdir -p "$dest"
    provenance=$COMMIT
    [[ $FAILURE != source || $arch != aarch64 ]] || provenance=wrong
    echo "$provenance" > "$dest/source-commit.txt"
    metadata_arch=$arch
    [[ $FAILURE != architecture || $arch != aarch64 ]] || metadata_arch=x86_64
    for package in wacli tgcli sigcli gmsgcli imsgcli messages; do
      [[ $FAILURE != missing-package || $package != tgcli || $arch != aarch64 ]] || continue
      meta=$dest/meta-$package; mkdir -p "$meta/usr/bin"
      printf 'pkgname = %s\\npkgbase = messages-for-omarchy\\npkgver = 0.4.2-1\\npkgdesc = test\\nurl = https://example.invalid\\nbuilddate = 1\\npackager = Test\\nsize = 1\\narch = %s\\n' "$package" "$metadata_arch" > "$meta/.PKGINFO"
      built='built in'
      [[ $FAILURE != keyless-binary ]] || built=none
      cp "$FIXTURES/tgcli-$built" "$meta/usr/bin/$package"
      tar -C "$meta" -czf "$dest/$package-0.4.2-1-$arch.pkg.tar.zst" .PKGINFO usr
    done
    # What each build recorded of its own tgcli. An x86_64 binary cannot be asked on this machine.
    record='built in'
    [[ $FAILURE != keyless-record || $arch != x86_64 ]] || record=none
    [[ $FAILURE == no-key-record ]] || echo "$record" > "$dest/tgcli-app-key.txt" ;;
  'release view') [[ $FAILURE != no-release ]]; [[ $FAILURE == published ]] && echo false || echo true ;;
esac
''')
            if failure == 'no-sandbox' or sandbox is False:
                executable(binary / 'bwrap', 'exit 1\n')
            if not real:
                executable(binary / 'bsdtar', 'exec tar "$@"\n')
            executable(binary / ('unused-gpg' if real else 'gpg'), '''
echo "gpg $*" >> "$CALL_LOG"
if [[ "$*" == *--detach-sign* ]]; then
  [[ $FAILURE != signing ]] || exit 1
  touch "${!#}.sig"
elif [[ "$*" == *--export* ]]; then echo public-key; fi
''')
            executable(binary / ('unused-repo-add' if real else 'repo-add'), '''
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
            env = dict(os.environ, PATH=f'{binary}:{os.environ["PATH"]}', CALL_LOG=str(log), COMMIT=commit, FAILURE=failure, FIXTURES=str(root), LATEST=latest)
            if real:
                env['GNUPGHOME'] = real['home']
            result = subprocess.run(['bash', 'bin/release', '0.4.2'], cwd=root, env=env, capture_output=True, text=True)
            calls = log.read_text()
            if real:
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                real['check'](next(root.glob('target/release-repo-*/assets')))
                return result
            # A binary built elsewhere is never run on this machine outside the sandbox
            # (the stand-in leaves a mark where a sandbox's own /tmp hides it).
            self.assertFalse(Path(f'/tmp/tgcli-ran-{root.name}').exists())
            if failure == 'no-sandbox':
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn('Not running the aarch64 tgcli here (no bubblewrap sandbox)', result.stdout)
                self.assertIn('gh release upload v0.4.2', calls)
                return result
            if failure:
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn('gh release upload', calls)
                self.assertNotIn('gh release edit', calls)
                if failure != 'signing':
                    self.assertNotIn('--detach-sign', calls)
                if failure == 'readme-pin':
                    self.assertIn('The README installs from v0.4.1', result.stderr)
                if failure.startswith('keyless') or failure == 'no-key-record':
                    self.assertIn('no built-in Telegram app key', result.stderr)
                    self.assertIn('Not publishing', result.stderr)
            else:
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                assets = next(root.glob('target/release-repo-*/assets'))
                expected = {'install.sh'}
                # Each architecture's packages under both names: the repository's, and its name before 0.29.1.
                for repo, arch in (('messages-for-omarchy', 'x86_64'), ('messages-for-omarchy-aarch64', 'aarch64'), ('wacli', 'x86_64'), ('wacli-aarch64', 'aarch64')):
                    self.assertTrue((assets / f'{repo}.db').is_file())
                    self.assertFalse((assets / f'{repo}.db').is_symlink())
                    self.assertFalse((assets / f'{repo}.db.tar.gz').exists())
                    self.assertTrue((assets / f'{repo}-signing-key.asc').exists())
                    expected |= {f'{repo}.db', f'{repo}.db.sig', f'{repo}.files', f'{repo}.files.sig', f'{repo}-signing-key.asc'}
                    # One database per architecture holds every package.
                    self.assertIn(f'{repo}.db.tar.gz ' + ' '.join(f'{package}-0.4.2-1-{arch}.pkg.tar.zst' for package in ALL) + '\n', calls)
                    for package in ALL:
                        expected |= {f'{package}-0.4.2-1-{arch}.pkg.tar.zst', f'{package}-0.4.2-1-{arch}.pkg.tar.zst.sig'}
                self.assertIn('gh release upload v0.4.2', calls)
                # Uploaded as a draft, then one switch; never the latest below a newer published version.
                switch = '--latest=false' if latest == 'v0.9.0' else '--latest'
                self.assertEqual(calls.splitlines()[-1], f'gh release edit v0.4.2 --repo ferdousbhai/messages-for-omarchy --draft=false {switch}')
                self.assertLess(calls.index('gh release upload v0.4.2'), calls.index('gh release edit v0.4.2'))
                self.assertEqual((assets / 'install.sh').read_text(), installer)
                for package in ALL:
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

    def test_a_readme_installing_another_release_s_installer_is_refused(self):
        self.run_release('readme-pin')
    def test_missing_package(self): self.run_release('missing-package')
    def test_tgcli_without_key_per_its_build(self): self.run_release('keyless-record')
    @unittest.skipUnless(SANDBOX, 'no working bubblewrap: bin/release does not run the built tgcli at all')
    def test_tgcli_without_key_per_its_binary(self): self.run_release('keyless-binary')

    def test_built_tgcli_is_not_run_without_a_sandbox(self): self.run_release('no-sandbox')

    def test_already_published_release_is_refused(self):
        self.run_release('published')

    def test_no_release_drafted(self): self.run_release('no-release')

    def test_run_for_a_branch_is_not_the_tags(self): self.run_release('branch-run')

    def test_first_release_and_same_version_are_latest(self):
        self.run_release(latest='v0.4.2')

    def test_not_latest_below_a_newer_published_version(self): self.run_release(latest='v0.9.0')
    def test_tgcli_without_key_record(self): self.run_release('no-key-record')


def throwaway_key(test):
    """A signing key in a keyring of its own, gone with the test. The machine's keyring is never opened."""
    home = tempfile.mkdtemp(prefix='gpg-')
    os.chmod(home, 0o700)
    env = dict(os.environ, GNUPGHOME=home)
    test.addCleanup(shutil.rmtree, home, ignore_errors=True)
    test.addCleanup(subprocess.run, ['gpgconf', '--kill', 'all'], env=env, capture_output=True)
    subprocess.run(['gpg', '--batch', '--quiet', '--passphrase', '', '--quick-generate-key', 'Packaging test <test@example.invalid>', 'ed25519', 'sign', 'never'],
                   env=env, check=True, capture_output=True)
    listing = subprocess.check_output(['gpg', '--batch', '--with-colons', '--list-secret-keys'], env=env, text=True, stderr=subprocess.DEVNULL)
    fingerprint = next(line.split(':')[9] for line in listing.splitlines() if line.startswith('fpr:'))
    return home, fingerprint, env


@unittest.skipUnless(shutil.which('gpg'), 'gpg is not installed')
class BootstrapVerificationTests(unittest.TestCase):
    """bin/verify-bootstrap with real gpg and keys made for the test."""

    def test_only_a_good_signature_by_the_pinned_key_passes(self):
        home, fingerprint, env = throwaway_key(self)
        _, other, other_env = throwaway_key(self)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'root.tar').write_bytes(b'a root tarball\n' * 100)
            for name, key, key_env in (('pinned', fingerprint, env), ('other', other, other_env)):
                subprocess.run(['gpg', '--batch', '--local-user', key, '--output', str(root / f'{name}.sig'), '--detach-sign', str(root / 'root.tar')], env=key_env, check=True)
                (root / f'{name}.asc').write_bytes(subprocess.check_output(['gpg', '--batch', '--armor', '--export', key], env=key_env))
            (root / 'both.asc').write_bytes((root / 'pinned.asc').read_bytes() + (root / 'other.asc').read_bytes())
            (root / 'tampered.tar').write_bytes(b'a root tarball\n' * 99 + b'and something else\n')
            (root / 'empty.sig').touch()
            clean = {k: v for k, v in os.environ.items() if k != 'GNUPGHOME'}
            clean['HOME'] = str(root / 'home')   # no keyring of the machine is in reach

            def verify(tarball, signature, key, pin):
                return subprocess.run(['bash', str(ROOT / 'bin/verify-bootstrap'), str(root / tarball), str(root / signature), str(root / key), pin],
                                      env=clean, capture_output=True, text=True)

            good = verify('root.tar', 'pinned.sig', 'pinned.asc', fingerprint)
            self.assertEqual(good.returncode, 0, good.stderr)
            self.assertIn(f'is signed by {fingerprint}', good.stdout)
            self.assertFalse((root / 'home').exists())
            for refused in (
                    verify('tampered.tar', 'pinned.sig', 'pinned.asc', fingerprint),   # not what was signed
                    verify('root.tar', 'other.sig', 'pinned.asc', fingerprint),        # signed by someone else
                    verify('root.tar', 'other.sig', 'other.asc', fingerprint),         # the key file is not the pinned key
                    verify('root.tar', 'other.sig', 'both.asc', fingerprint),          # a second key slipped in beside the pinned one
                    verify('root.tar', 'pinned.sig', 'pinned.asc', other),             # the pin names another key
                    verify('root.tar', 'empty.sig', 'pinned.asc', fingerprint),        # no signature
                    verify('root.tar', 'missing.sig', 'pinned.asc', fingerprint)):
                self.assertNotEqual(refused.returncode, 0, refused.stdout)
                self.assertNotIn('Verified', refused.stdout)
                # Says where the pinned keys are explained, and not to change a pin unchecked.
                self.assertIn('packaging/keys/README.md', refused.stderr)
                self.assertIn('only after checking the new fingerprint against the official sources', refused.stderr)


@unittest.skipUnless(all(shutil.which(tool) for tool in ('gpg', 'repo-add', 'pacman', 'fakeroot', 'bsdtar')),
                     'gpg, repo-add, pacman, fakeroot and bsdtar are not all installed: the real-tools release check is skipped')
class RealToolsReleaseTests(unittest.TestCase):
    """What bin/release would upload, made with real gpg and repo-add under a throwaway key, then fetched and
    checked by a real pacman from a file:// copy. GitHub is the only stand-in. Nothing of /etc or the real keyring is touched."""

    def test_pacman_accepts_what_would_be_uploaded(self):
        home, fingerprint, env = throwaway_key(self)
        machine = os.uname().machine

        def check(assets):
            suffix = '' if machine == 'x86_64' else '-aarch64'
            repo = 'messages-for-omarchy' + suffix
            old = 'wacli' + suffix
            names = sorted(f.name for f in assets.iterdir())
            self.assertEqual([n for n in names if n.endswith('.tar.gz') or n.endswith('.tar.gz.sig')], [])
            work = assets.parent / 'pacman'
            for directory in ('db', 'cache', 'gpg'):
                (work / directory).mkdir(parents=True)
            os.chmod(work / 'gpg', 0o700)
            # pacman's keyring for this test holds the published key alone, trusted as the installer makes it.
            keyring = dict(os.environ, GNUPGHOME=str(work / 'gpg'))
            self.addCleanup(subprocess.run, ['gpgconf', '--kill', 'all'], env=keyring, capture_output=True)
            subprocess.run(['gpg', '--batch', '--quiet', '--import', str(assets / f'{repo}-signing-key.asc')], env=keyring, check=True, capture_output=True)
            subprocess.run(['gpg', '--batch', '--quiet', '--import-ownertrust'], input=f'{fingerprint}:6:\n', env=keyring, check=True, capture_output=True, text=True)
            (work / 'pacman.conf').write_text(f'[options]\nArchitecture = auto\nSigLevel = Required DatabaseRequired\n\n[{repo}]\nServer = file://{assets}\n\n[{old}]\nServer = file://{assets}\n')
            pacman = ['fakeroot', 'pacman', '--config', str(work / 'pacman.conf'), '--dbpath', str(work / 'db'), '--cachedir', str(work / 'cache'),
                      '--gpgdir', str(work / 'gpg'), '--logfile', '/dev/null', '--noconfirm']
            synced = subprocess.run([*pacman, '-Sy'], capture_output=True, text=True)
            self.assertEqual(synced.returncode, 0, synced.stdout + synced.stderr)
            # The same packages under the repository's name and under its earlier one.
            for name in (repo, old):
                listed = subprocess.run([*pacman, '-Sl', name], capture_output=True, text=True)
                self.assertEqual(sorted(line.split()[1:3] for line in listed.stdout.splitlines()), [[package, '0.4.2-1'] for package in sorted(ALL)])
            fetched = subprocess.run([*pacman, '-Sw', *ALL], capture_output=True, text=True)
            self.assertEqual(fetched.returncode, 0, fetched.stdout + fetched.stderr)
            for package in ALL:
                self.assertTrue((work / f'cache/{package}-0.4.2-1-{machine}.pkg.tar.zst').is_file())
            # And it refuses the same repository once a package or the database is not what was signed.
            with open(assets / f'tgcli-0.4.2-1-{machine}.pkg.tar.zst', 'ab') as package:
                package.write(b'tampered')
            shutil.rmtree(work / 'cache')
            (work / 'cache').mkdir()
            refused = subprocess.run([*pacman, '-Sw', 'tgcli'], capture_output=True, text=True)
            self.assertNotEqual(refused.returncode, 0, refused.stdout)
            with open(assets / f'{repo}.db', 'ab') as database:
                database.write(b'tampered')
            refused = subprocess.run([*pacman, '-Syy'], capture_output=True, text=True)
            self.assertNotEqual(refused.returncode, 0, refused.stdout)

        ReleaseTests.run_release(self, real={'home': home, 'fingerprint': fingerprint, 'check': check})


class PinsTests(unittest.TestCase):
    """sigcli's PINS and bump.sh with hostile text where upstream's would be: nothing of it may run."""

    def sandbox(self):
        root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, root, ignore_errors=True)
        sigcli = root / 'sigcli'
        sigcli.mkdir()
        for name in ('bump.sh', 'build-libsignal.sh', 'PINS'):
            (sigcli / name).write_text((ROOT / 'sigcli' / name).read_text())
            (sigcli / name).chmod(0o755)
        (sigcli / 'go.mod').write_text('module example\n')
        # What would run after the pins are written: recorded, not run.
        executable(sigcli / 'gen-proto.sh', f'echo "gen-proto" >> "{root}/calls"\n"$(dirname "$0")/build-libsignal.sh" --dir >> "{root}/calls"\n')
        executable(root / 'go', f'echo "go $*" >> "{root}/calls"\n')
        return root, sigcli

    def upstream(self, root, version_line, libsignal='1' * 40):
        """A stand-in for mautrix/signal: its version.go and its libsignal submodule entry."""
        up = root / 'up'
        (up / 'pkg/libsignalgo/signalversion').mkdir(parents=True)
        (up / 'pkg/libsignalgo/signalversion/version.go').write_text(f'package signalversion\n\n{version_line}\n')
        env = dict(os.environ, GIT_AUTHOR_NAME='T', GIT_AUTHOR_EMAIL='t@example.com', GIT_COMMITTER_NAME='T', GIT_COMMITTER_EMAIL='t@example.com',
                   GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_SYSTEM='/dev/null')
        for args in (['init', '-q', '-b', 'main'], ['add', '.'], ['update-index', '--add', '--cacheinfo', f'160000,{libsignal},pkg/libsignalgo/libsignal'], ['commit', '-qm', 'upstream']):
            subprocess.run(['git', *args], cwd=up, env=env, check=True)
        return up, env

    def bump(self, version_line, libsignal='1' * 40, argument='main'):
        root, sigcli = self.sandbox()
        up, env = self.upstream(root, version_line, libsignal)
        before = (sigcli / 'PINS').read_text()
        env = dict(env, SIGCLI_BUMP_UPSTREAM=str(up), GO=str(root / 'go'), SIGCLI_LIBSIGNAL_DIR=str(root / 'cache'), HOME=str(root))
        result = subprocess.run(['bash', str(sigcli / 'bump.sh'), '--no-build', argument], cwd=root, env=env, capture_output=True, text=True)
        calls = (root / 'calls').read_text() if (root / 'calls').exists() else ''
        leftovers = sorted(f.name for f in root.iterdir() if f.name not in ('sigcli', 'up', 'go', 'calls', 'cache'))
        return result, before, (sigcli / 'PINS').read_text(), calls, leftovers

    def test_a_proper_upstream_moves_the_pins(self):
        result, before, after, calls, leftovers = self.bump('const Version = "v1.2.3"', libsignal='2' * 40)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(f'LIBSIGNAL_COMMIT={"2" * 40}\n', after)
        self.assertIn('LIBSIGNAL_VERSION=v1.2.3\n', after)
        # Without building: the generator first, then go.mod; the library is not built.
        lines = calls.splitlines()
        self.assertEqual(lines[0], 'gen-proto')
        self.assertTrue(lines[2].startswith('go get go.mau.fi/mautrix-signal@'))
        self.assertEqual(lines[3], 'go mod tidy')
        self.assertEqual(leftovers, [])

    def test_upstream_text_is_refused_unless_it_is_exactly_a_version(self):
        for payload in ('v9.9.9$(touch PWNED-by-upstream)', 'v9.9.9`touch PWNED-by-upstream`', 'v1.2.3 ; touch PWNED-by-upstream', "v1.2.3'; touch PWNED-by-upstream; '",
                        '-v1.2.3', 'v1.2.3/e touch PWNED-by-upstream', 'v1.2', 'v1.2.3\\nLIBSIGNAL_COMMIT=x', ''):
            result, before, after, calls, leftovers = self.bump(f'const Version = "{payload}"')
            self.assertNotEqual(result.returncode, 0, payload)
            self.assertIn('refused, nothing was changed', result.stderr)
            self.assertEqual(after, before, payload)
            self.assertEqual(calls, '', payload)
            self.assertEqual(leftovers, [], payload)
            # What was refused is not shown back.
            self.assertNotIn('PWNED', result.stdout + result.stderr)
        # Two lines that both look like a version are not one.
        result, before, after, calls, leftovers = self.bump('const Version = "v1.2.3"\nvar OtherVersion = "v9.9.9"')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(after, before)

    def test_the_commit_argument_cannot_be_an_option(self):
        for argument in ('--upload-pack=touch PWNED', '-q', 'main; touch PWNED', '$(touch PWNED)'):
            result, before, after, calls, leftovers = self.bump('const Version = "v1.2.3"', argument=argument)
            self.assertNotEqual(result.returncode, 0, argument)
            self.assertEqual((after, calls, leftovers), (before, '', []), argument)

    def test_pins_is_read_as_data(self):
        root, sigcli = self.sandbox()
        good = (sigcli / 'PINS').read_text()
        env = dict(os.environ, SIGCLI_LIBSIGNAL_DIR=str(root / 'cache'), HOME=str(root))

        def run(mode):
            return subprocess.run(['bash', str(sigcli / 'build-libsignal.sh'), mode], cwd=root, env=env, capture_output=True, text=True)

        self.assertEqual(run('--check-pins').returncode, 0)
        self.assertEqual(run('--dir').stdout.strip(), f'{root}/cache/libsignal-{[l.split("=")[1] for l in good.splitlines() if l.startswith("LIBSIGNAL_COMMIT=")][0]}/{os.uname().machine}')
        commit = 'a' * 40
        for injected in (good + 'touch PWNED\n', good + 'X=$(touch PWNED)\n', good.replace('LIBSIGNAL_VERSION=v', 'LIBSIGNAL_VERSION=$(touch PWNED)v'),
                         good.replace('LIBSIGNAL_VERSION=', 'LIBSIGNAL_VERSION=v1.0.0; touch PWNED #'), good + f'LIBSIGNAL_COMMIT={commit}\n',
                         good + 'export LD_PRELOAD=/tmp/x.so\n', '\n'.join(l for l in good.splitlines() if not l.startswith('LIBSIGNAL_VERSION=')) + '\n',
                         good.replace('LIBSIGNAL_COMMIT=', 'LIBSIGNAL_COMMIT=../../../../tmp/')):
            (sigcli / 'PINS').write_text(injected)
            for mode in ('--check-pins', '--dir', '--src', '--fetch'):
                result = run(mode)
                self.assertNotEqual(result.returncode, 0, (mode, injected[-60:]))
                self.assertEqual(result.stdout, '')
                self.assertIn('refused', result.stderr)
            self.assertEqual(sorted(f.name for f in root.iterdir()), ['go', 'sigcli'])

    def test_the_real_pins_file_is_well_formed(self):
        self.assertEqual(subprocess.run(['bash', str(ROOT / 'sigcli/build-libsignal.sh'), '--check-pins'], capture_output=True).returncode, 0)

    def test_build_script_refuses_pin_drift_between_pins_and_checkout(self):
        root, sigcli = self.sandbox()
        pins = (sigcli / 'PINS').read_text()
        drifted = re.sub(r'^LIBSIGNAL_COMMIT=.*$', 'LIBSIGNAL_COMMIT=' + 'f' * 40, pins, flags=re.M)
        (sigcli / 'PINS').write_text(drifted)
        result = subprocess.run(['bash', str(sigcli / 'build-libsignal.sh'), '--check-pins'], cwd=root, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('does not match PINS', result.stderr)


class SetupScriptTests(unittest.TestCase):
    """plugin/setup.sh, what the bar widget's "Set up" and the app's Accounts dialog run, with stand-ins for the tools and systemctl."""

    def run_setup(self, doctor, running=True, auth_links=False, answer='y', jq=True):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            binary = root / 'bin'
            binary.mkdir()
            log = root / 'calls'
            log.touch()
            (root / 'active').write_text('yes' if running else 'no')
            # doctor answers from a file, which a successful auth rewrites.
            (root / 'doctor').write_text(doctor)
            linked = '{"data":{"accounts":[{"linked":true}]}}'
            executable(binary / 'wacli', f'''
echo "wacli $*" >> "$CALL_LOG"
case "$1" in
  doctor) cat "{root}/doctor"; [[ -s "{root}/doctor" ]] ;;
  auth) {'echo ' + repr(linked) + ' > "' + str(root) + '/doctor"' if auth_links else 'exit 1'} ;;
esac
''')
            executable(binary / 'systemctl', f'''
echo "systemctl $*" >> "$CALL_LOG"
case "$*" in
  *is-active*) [[ $(cat "{root}/active") == yes ]] ;;
  *' stop '*) echo no > "{root}/active" ;;
  *' start '*|*'enable --now'*) echo yes > "{root}/active" ;;
esac
''')
            executable(binary / 'loginctl', 'echo "loginctl $*" >> "$CALL_LOG"\n')
            for tool in ('cat', 'bash'):
                os.symlink(shutil.which(tool), binary / tool)
            if jq:
                os.symlink(shutil.which('jq'), binary / 'jq')
            env = {'PATH': str(binary), 'CALL_LOG': str(log), 'USER': 'tester', 'HOME': str(root)}
            result = subprocess.run([shutil.which('bash'), str(ROOT / 'plugin/setup.sh')], env=env, input=answer + '\n', capture_output=True, text=True)
            return result, log.read_text().splitlines(), (root / 'active').read_text().strip()

    unlinked = '{"data":{"accounts":[{"linked":false}]}}'

    def test_without_jq_nothing_is_touched(self):
        result, calls, active = self.run_setup(self.unlinked, jq=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('jq is needed', result.stdout)
        self.assertEqual(calls, [])
        self.assertEqual(active, 'yes')

    @unittest.skipUnless(shutil.which('jq'), 'jq is not installed')
    def test_a_failing_doctor_is_not_unlinked(self):
        for broken in ('', 'not json', '{"ok":false,"error":{"code":"error","kind":"other","message":"store locked"}}'):
            result, calls, active = self.run_setup(broken)
            self.assertIn("'wacli doctor' gave no answer, so nothing was changed", result.stdout)
            self.assertNotIn('Link WhatsApp now?', result.stdout + result.stderr)
            self.assertEqual([c for c in calls if c.startswith('systemctl')], [])
            self.assertNotIn('wacli auth', calls)
            self.assertEqual(active, 'yes')

    @unittest.skipUnless(shutil.which('jq'), 'jq is not installed')
    def test_a_sync_the_script_stopped_is_started_again_when_linking_fails(self):
        result, calls, active = self.run_setup(self.unlinked, running=True, auth_links=False)
        self.assertIn('systemctl --user stop wacli-sync', calls)
        self.assertIn('wacli auth', calls)
        self.assertEqual(calls[-2:], ['systemctl --user start wacli-sync', 'loginctl enable-linger tester'])
        self.assertEqual(active, 'yes')
        self.assertIn("WhatsApp wasn't linked", result.stdout)

    @unittest.skipUnless(shutil.which('jq'), 'jq is not installed')
    def test_declining_stops_nothing(self):
        result, calls, active = self.run_setup(self.unlinked, answer='n')
        self.assertEqual([c for c in calls if c.startswith('systemctl') or c == 'wacli auth'], [])
        self.assertEqual(active, 'yes')

    @unittest.skipUnless(shutil.which('jq'), 'jq is not installed')
    def test_a_sync_that_was_not_running_is_not_started_unlinked(self):
        result, calls, active = self.run_setup(self.unlinked, running=False, auth_links=False)
        self.assertNotIn('systemctl --user start wacli-sync', calls)
        self.assertNotIn('systemctl --user stop wacli-sync', calls)
        self.assertEqual(active, 'no')

    @unittest.skipUnless(shutil.which('jq'), 'jq is not installed')
    def test_linking_turns_the_service_on(self):
        result, calls, active = self.run_setup(self.unlinked, running=False, auth_links=True)
        self.assertIn('systemctl --user enable --now wacli-sync', calls)
        self.assertEqual(active, 'yes')
        self.assertIn('WhatsApp is saving', result.stdout)


def _run_parallel():
    suite = unittest.defaultTestLoader.loadTestsFromModule(sys.modules[__name__])
    cases = []

    def collect(node):
        if isinstance(node, unittest.TestSuite):
            for child in node:
                collect(child)
        else:
            cases.append(node)

    collect(suite)
    started = time.monotonic()

    def run_one(case):
        res = unittest.TestResult()
        case.run(res)
        return case, res

    workers = min(os.cpu_count() or 1, 4)
    failures, errors, skipped = [], [], 0
    with ThreadPoolExecutor(max_workers=workers) as pool:
        for _, res in pool.map(run_one, cases):
            failures.extend(res.failures)
            errors.extend(res.errors)
            skipped += len(res.skipped)
    for label, items in (('ERROR', errors), ('FAIL', failures)):
        for test, tb in items:
            sys.stderr.write(f'======================================================================\n{label}: {test}\n----------------------------------------------------------------------\n{tb}\n')
    elapsed = time.monotonic() - started
    sys.stderr.write(f'Ran {len(cases)} tests in {elapsed:.3f}s\n\n')
    if failures or errors:
        sys.stderr.write(f'FAILED (failures={len(failures)}, errors={len(errors)})\n')
        sys.exit(1)
    suffix = f' (skipped={skipped})' if skipped else ''
    sys.stderr.write(f'OK{suffix}\n')


if __name__ == '__main__':
    if len(sys.argv) == 1:
        _run_parallel()
    else:
        unittest.main()
