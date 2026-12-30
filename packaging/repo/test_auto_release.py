#!/usr/bin/env python3
"""bin/auto-release against a local stand-in for GitHub: real git and a bare repository as origin (the job names the
repository's GitHub address, which git's own url.<base>.insteadOf setting turns into that folder); gh (releases, upstream
commits, workflow runs), go, gpg, sigcli's bump.sh, bin/release and the notifier are stand-ins that record what they were
asked. No network, no real push, no key. Days pass by ageing the job's own memory files."""
import atexit
from concurrent.futures import ThreadPoolExecutor
import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
GIT = shutil.which('git')
WA, TD, SIG = 'go.mau.fi/whatsmeow', 'github.com/gotd/td', 'go.mau.fi/mautrix-signal'
GM, GM_OLD = 'go.mau.fi/mautrix-gmessages', 'v0.2612.1-0.20260101000000-eeeeeeeeeeee'
# The new versions carry dates long past: what a version says of its own age counts for nothing.
WA_OLD, WA_NEW = 'v0.0.0-20260101000000-aaaaaaaaaaaa', 'v0.0.0-20260601000000-cccccccccccc'
SIG_OLD, SIG_NEW = 'v0.2611.1-0.20260101000000-bbbbbbbbbbbb', 'v0.2611.1-0.20260601000000-dddddddddddd'
WA_SHA, SIG_SHA = 'c' * 40, 'd' * 40
DAY = 86400
REPO = 'ferdousbhai/messages-for-omarchy'
ADDRESS = f'https://github.com/{REPO}.git'   # the only address the job clones, fetches and pushes
BRANCH = 'auto-release/0.4.3'


def executable(path, content):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text('#!/bin/bash\nset -eu\n' + content)
    path.chmod(0o755)


_SEED_LOCK = threading.Lock()
_SEED_TEMPLATE = None


def _seed_template():
    global _SEED_TEMPLATE
    with _SEED_LOCK:
        if _SEED_TEMPLATE is not None:
            return _SEED_TEMPLATE
        base = Path(tempfile.mkdtemp(prefix='auto-release-tpl-'))
        atexit.register(shutil.rmtree, base, True)
        seed = base / 'seed'
        origin = base / 'origin.git'
        files = {
            'go.mod': f'module example\n\nrequire (\n\t{TD} v0.3.0\n\t{WA} {WA_OLD}\n)\n',
            'go.sum': 'sums\n',
            'sigcli/go.mod': f'module example/sigcli\n\nrequire (\n\t{SIG} {SIG_OLD}\n)\n',
            'texts/go.mod': f'module example/texts\n\nrequire (\n\t{GM} {GM_OLD}\n)\n',
            'sigcli/PINS': 'MAUTRIX_SIGNAL_COMMIT=old\n',
            'CHANGELOG.md': '# Changelog\n\n## 0.4.2 - 2026-01-01\n\n- Before.\n',
            'Makefile': 'GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0\n',
            'packaging/PKGBUILD': 'pkgname=(wacli tgcli sigcli gmsgcli imsgcli messages)\n_apps=(messages)\npkgver=0.4.2\n',
            # The app's crate: its own version, and a dependency whose version is not the app's to change.
            'app/Cargo.toml': '[package]\nname = "messages"\nversion = "0.4.2"\n\n[dependencies]\nserde = { version = "1" }\n',
            'app/Cargo.lock': '[[package]]\nname = "itoa"\nversion = "0.4.2"\n\n[[package]]\nname = "messages"\nversion = "0.4.2"\ndependencies = [\n "itoa",\n]\n',
            'cmd/wacli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'cmd/tgcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'sigcli/cmd/sigcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'texts/cmd/gmsgcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'texts/cmd/imsgcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
        }
        for name, content in files.items():
            (seed / name).parent.mkdir(parents=True, exist_ok=True)
            (seed / name).write_text(content)
        # sigcli's own script moves its pin; the job must go through it, without building.
        executable(seed / 'sigcli/bump.sh', f'''echo "bump.sh $*" >> "$CALL_LOG"
[[ $1 == --no-build ]]
[[ -z ${{SIGCLI_BUMP_UPSTREAM:-}} ]]   # the job does not hand on where sigcli's upstream is read from
sed -i "s|{SIG} .*|{SIG} $(cat "$WORLD/sig-version")|" go.mod
echo "MAUTRIX_SIGNAL_COMMIT=$2" > PINS
[[ ! -e $WORLD/leftover ]] || echo junk > build-output.tmp
''')
        executable(seed / 'bin/release', '''echo "bin/release $*" >> "$CALL_LOG"
[[ ! -e $WORLD/fail-release ]]
gpg --detach-sign package
rm "$WORLD/draft"; touch "$WORLD/published"; echo "v$1" > "$WORLD/latest-tag"; date -u +%Y-%m-%dT%H:%M:%SZ > "$WORLD/published-at"
''')
        env = dict(
            os.environ, GIT_AUTHOR_NAME='Test', GIT_AUTHOR_EMAIL='test@example.com',
            GIT_COMMITTER_NAME='Test', GIT_COMMITTER_EMAIL='test@example.com',
            GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_SYSTEM='/dev/null',
        )
        for args, cwd in ((('init', '-q', '-b', 'main'), seed), (('add', '-A'), seed),
                          (('commit', '-qm', 'release: 0.4.2'), seed),
                          (('tag', '-a', 'v0.4.2', '-m', 'release: 0.4.2'), seed),
                          (('clone', '-q', '--bare', str(seed), str(origin)), base)):
            subprocess.run([GIT, *args], cwd=cwd, env=env, check=True, capture_output=True, text=True)
        _SEED_TEMPLATE = (seed, origin)
        return _SEED_TEMPLATE


class World:
    """One temporary machine: origin, the mocks, the state directory, and a log of every recorded call."""

    def __init__(self, test):
        self.test = test
        self.root = Path(tempfile.mkdtemp())
        test.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        self.log = self.root / 'calls'
        self.log.touch()
        self.state = self.root / 'state/messages-for-omarchy/auto-release'
        self.origin = self.root / 'origin.git'
        self.env = dict(
            os.environ, HOME=str(self.root / 'home'), XDG_STATE_HOME=str(self.root / 'state'), CALL_LOG=str(self.log),
            PATH=f'{self.root}/mocks:{os.environ["PATH"]}', ORIGIN=str(self.origin), AUTO_RELEASE_POLL_SECONDS='0',
            GIT_AUTHOR_NAME='Test', GIT_AUTHOR_EMAIL='test@example.com', GIT_COMMITTER_NAME='Test', GIT_COMMITTER_EMAIL='test@example.com',
            GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_SYSTEM='/dev/null', WORLD=str(self.root),
            TGCLI_API_HASH='fedcba9876543210fedcba9876543210', SIGCLI_BUMP_UPSTREAM='/somewhere/else')
        self.reach(self.origin)
        for name in ('XDG_CONFIG_HOME', 'AUTO_RELEASE_MIN_AGE_DAYS', 'AUTO_RELEASE_SECURITY_MIN_AGE_DAYS', 'AUTO_RELEASE_MIN_INTERVAL_DAYS',
                     'AUTO_RELEASE_FAILURE_DAYS', 'AUTO_RELEASE_NETWORK_WAIT'):
            self.env.pop(name, None)
        (self.root / 'home').mkdir()
        self.heads = {'tulir/whatsmeow': 'a' * 40, 'mautrix/signal': 'b' * 40, 'mautrix/gmessages': 'e' * 40}   # each upstream branch's newest commit
        self.versions = {WA: WA_OLD, SIG: SIG_OLD, GM: GM_OLD}                              # the pseudo-version of that commit
        self.tags = {'v0.3.0': '3' * 40}                                        # gotd's tags and the commits they name
        self.seed()
        self.mocks()
        self.flag('latest-tag', 'v0.4.2\n')
        self.flag('published-at', time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - 30 * DAY)) + '\n')

    def reach(self, folder):
        """Where the repository's GitHub address leads on this machine."""
        self.env.update(GIT_CONFIG_COUNT='1', GIT_CONFIG_KEY_0=f'url.{folder}.insteadOf', GIT_CONFIG_VALUE_0=ADDRESS)

    def git(self, *args, cwd=None):
        return subprocess.run([GIT, *args], cwd=cwd or self.origin, env=self.env, check=True, capture_output=True, text=True).stdout.strip()

    def seed(self):
        tpl_seed, tpl_origin = _seed_template()
        shutil.copytree(tpl_seed, self.root / 'seed')
        shutil.copytree(tpl_origin, self.origin)

    def push_to_main(self, message='wip: half finished'):
        seed = self.root / 'seed'
        (seed / 'cmd/wacli/half.go').write_text('package main\n')
        self.git('add', '-A', cwd=seed)
        self.git('commit', '-qm', message, cwd=seed)
        self.git('push', '-q', str(self.origin), 'main', cwd=seed)

    def mocks(self):
        mocks = self.root / 'mocks'
        # Real git, with every push written down; gotd's tags come from a file, not GitHub.
        executable(mocks / 'git', f'''
if [[ "$*" == "ls-remote --tags https://github.com/gotd/td" ]]; then cat "$WORLD/gotd-tags"; exit 0; fi
[[ " $* " != *" push "* ]] || echo "git $*" >> "$CALL_LOG"
exec {GIT} "$@"
''')
        executable(mocks / 'gh', f'''
echo "gh $*" >> "$CALL_LOG"
# A workflow run answers for the commit the job's branch holds; fail-<id> counts the tries that still fail.
checked() {{ {GIT} --git-dir="$ORIGIN" rev-parse -q --verify refs/heads/{BRANCH} || {GIT} --git-dir="$ORIGIN" rev-parse main; }}
case "$1 $2" in
  'api repos/{REPO}/releases/latest') [[ "$*" == *published_at* ]] && cat "$WORLD/published-at" || cat "$WORLD/latest-tag" ;;
  'api repos/'*/commits/*) repo=${{2#repos/}}; cat "$WORLD/upstream/${{repo%/commits/*}}" ;;
  'run list')
    [[ ! -e $WORLD/no-runs ]] || exit 0
    case "$*" in *ci.yml*) echo 11 ;; *packages.yml*) echo 12 ;; *verify-release.yml*) echo 77 ;; esac ;;
  'run watch') [[ $3 != 77 || ! -e $WORLD/fail-verify ]]; [[ ! -x $WORLD/during-checks ]] || "$WORLD/during-checks" ;;
  'run view')
    left=$(cat "$WORLD/fail-$3" 2>/dev/null || echo 0)
    if (( left > 0 )); then echo $(( left - 1 )) > "$WORLD/fail-$3"; printf '%s\\tfailure\\n' "$(checked)"; else printf '%s\\tsuccess\\n' "$(checked)"; fi ;;
  'release view')
    if [[ "$*" == *isDraft* ]]; then [[ -e $WORLD/draft ]] && echo true || echo false; else [[ -e $WORLD/draft || -e $WORLD/published ]]; fi ;;
  'release create') touch "$WORLD/draft" ;;
esac
''')
        executable(mocks / 'go', '''
case "$1 ${2:-}" in
  'version '*) echo go ;;
  'list -m')
    query=${!#}; module=${query%@*}
    if [[ $3 == -versions ]]; then cut -f2 "$WORLD/gotd-tags" | sed 's|refs/tags/||'
    else cat "$WORLD/version/${module//\\//_}"; fi ;;
  'get --') echo "go $* in ${PWD##*/}" >> "$CALL_LOG"; [[ ! -e $WORLD/fail-get ]]; module=${3%@*}; sed -i "s|$module .*|$module ${3#*@}|" go.mod
           grep -q "$module " go.mod || echo "require $module ${3#*@}" >> go.mod ;;
  'mod tidy') echo "tidied" >> go.sum ;;
  'run '*) cat "$WORLD/vulnerabilities" 2>/dev/null || true ;;
  *) echo "go $*" >> "$CALL_LOG" ;;
esac
''')
        # Anything that would build or test here is a failure of the design.
        for forbidden in ('make', 'cargo', 'protoc'):
            executable(mocks / forbidden, f'echo "{forbidden} $*" >> "$CALL_LOG"\nexit 1\n')
        # Without a working `go` the job would look for mise's: the tests must never get there.
        executable(mocks / 'mise', 'echo "mise $*" >> "$CALL_LOG"\nexit 1\n')
        executable(mocks / 'gpg', 'echo "gpg $*" >> "$CALL_LOG"\n[[ ! -e $WORLD/key-locked ]]\n')
        executable(mocks / 'omarchy-notification-send', 'echo "notify $*" >> "$CALL_LOG"\n')
        (self.root / 'upstream/tulir').mkdir(parents=True)
        (self.root / 'upstream/mautrix').mkdir(parents=True)
        (self.root / 'version').mkdir()

    def flag(self, name, content=''):
        (self.root / name).write_text(content)

    def unflag(self, name):
        (self.root / name).unlink()

    def age(self, days, name='seen'):
        """Let days pass for what the job remembers."""
        memory = self.state / name
        column = {'seen': 3, 'waiting': 1, 'failed': 0}[name]
        lines = []
        for line in memory.read_text().splitlines():
            fields = line.split(' ')
            fields[column] = str(int(fields[column]) - days * DAY)
            lines.append(' '.join(fields))
        memory.write_text(''.join(line + '\n' for line in lines))

    def run(self, *args):
        for repo, sha in self.heads.items():
            (self.root / 'upstream' / repo).write_text(sha + '\n')
        for module, version in self.versions.items():
            (self.root / 'version' / module.replace('/', '_')).write_text(version + '\n')
        (self.root / 'sig-version').write_text(self.versions[SIG])
        (self.root / 'gotd-tags').write_text(''.join(f'{sha}\trefs/tags/{tag}\n' for tag, sha in self.tags.items()))
        result = subprocess.run(['bash', str(ROOT / 'bin/auto-release'), *args], env=self.env, capture_output=True, text=True, stdin=subprocess.DEVNULL)
        # The log file holds what the terminal showed, and no key.
        logs = sorted((self.state / 'logs').glob('*.log'))
        self.test.assertTrue(logs)
        self.test.assertNotIn(self.env['TGCLI_API_HASH'], result.stdout + ''.join(log.read_text() for log in logs))
        # Nothing was ever built, tested or generated on this machine.
        self.test.assertEqual(self.calls('make', 'cargo', 'protoc', 'mise', 'go build', 'go test', 'go generate', 'go vet'), [])
        return result

    def calls(self, *prefixes):
        return [line for line in self.log.read_text().splitlines() if line.startswith(prefixes)]

    def remote_changes(self):
        """Everything that changes something outside this machine, in order."""
        return [line for line in self.log.read_text().splitlines()
                if line.startswith(('git ', 'bin/release ', 'gh release create', 'gh release edit', 'gh release upload', 'gh release delete', 'gh run rerun'))]

    def main(self):
        return self.git('log', '-1', '--format=%s', 'main')

    def show(self, path, ref='main'):
        return self.git('show', f'{ref}:{path}')

    def branches(self):
        return self.git('for-each-ref', '--format=%(refname:short)', 'refs/heads')


class AutoReleaseTests(unittest.TestCase):
    def whatsmeow_moves(self, world):
        world.heads['tulir/whatsmeow'] = WA_SHA
        world.versions[WA] = WA_NEW

    def signal_moves(self, world):
        world.heads['mautrix/signal'] = SIG_SHA
        world.versions[SIG] = SIG_NEW

    def known_for(self, world, days=4):
        """The job sees what upstream has now, and that many days pass."""
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        world.age(days)
        world.log.write_text('')

    def assert_nothing_remote(self, world):
        self.assertEqual(world.remote_changes(), [])
        self.assertEqual(world.main(), 'release: 0.4.2')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertEqual(world.branches(), 'main')
        self.assertFalse((world.state / 'pending').exists())

    def test_nothing_new_upstream(self):
        world = World(self)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual(world.calls('notify', 'gpg'), [])
        self.assertEqual((world.state / 'seen').read_text(), '')
        self.assert_nothing_remote(world)
        asked = world.calls('gh api')
        self.assertIn(f'gh api repos/{REPO}/releases/latest --jq .tag_name', asked)
        self.assertIn('gh api repos/tulir/whatsmeow/commits/main --jq .sha', asked)
        self.assertIn('gh api repos/mautrix/signal/commits/main --jq .sha', asked)

    def test_a_version_waits_from_when_this_job_first_saw_it(self):
        world = World(self)
        # The commit is dated months ago and the tag claims nothing: neither counts.
        self.whatsmeow_moves(world)
        world.tags['v0.4.0'] = '4' * 40
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'{WA}: {WA_NEW} seen for the first time; it can be released from ', result.stdout)
        self.assertIn(f'{TD}: v0.4.0 seen for the first time', result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('notify', 'gpg', 'go get'), [])
        seen = (world.state / 'seen').read_text()
        self.assertIn(f'{WA} {WA_NEW} {WA_SHA} ', seen)
        self.assertIn(f'{TD} v0.4.0 {"4" * 40} ', seen)
        # Three days on it still waits; on the fourth it is eligible.
        world.age(3)
        self.assertIn('Nothing to release', world.run('--check').stdout)
        world.age(1)
        result = world.run('--check')
        self.assertIn('Eligible for 0.4.3:', result.stdout)
        self.assertIn(f'wacli . {WA} {WA_OLD} {WA_NEW} {WA_SHA}', result.stdout)
        self.assertIn(f'tgcli . {TD} v0.3.0 v0.4.0 -', result.stdout)
        self.assert_nothing_remote(world)

    def test_min_age_is_configurable(self):
        world = World(self)
        self.whatsmeow_moves(world)
        world.env['AUTO_RELEASE_MIN_AGE_DAYS'] = '0'
        self.assertIn(f'wacli . {WA} {WA_OLD} {WA_NEW}', world.run('--check').stdout)

    def test_a_version_upstream_replaced_within_the_delay_is_passed_over(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world, 3)
        # A day before it was due upstream moves on (a fix, perhaps): the newer one is waited for instead.
        later = 'v0.0.0-20260701000000-eeeeeeeeeeee'
        world.heads['tulir/whatsmeow'] = 'e' * 40
        world.versions[WA] = later
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'{WA}: upstream has moved from {WA_NEW} to {later}, which starts its own wait', result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        # Both are remembered, each with its own first sight.
        self.assertEqual([line.split()[:2] for line in (world.state / 'seen').read_text().splitlines()], [[WA, WA_NEW], [WA, later]])
        world.age(3)
        world.age(6, 'waiting')
        # The replaced one is six days old by now, and still not taken: the head has not rested, and main is not long behind.
        self.assertIn('Nothing to release', world.run().stdout)
        self.assert_nothing_remote(world)
        world.age(1)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'{WA} {later}', world.show('go.mod'))
        self.assertEqual([c for c in world.calls('notify') if 'never rests' in c], [])

    def test_a_library_that_never_rests_is_released_from_a_version_that_has(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world, 3)
        world.age(3, 'waiting')
        versions = [WA_NEW]
        # Its head moves every three days: days 3, 6, 9 and 12 pass with nothing rested.
        for n in range(4):
            world.heads['tulir/whatsmeow'] = f'{n + 1:x}' * 40
            world.versions[WA] = f'v0.0.0-2026070{n + 1}000000-{f"{n + 1:x}" * 12}'
            versions.append(world.versions[WA])
            result = world.run()
            self.assertEqual(result.returncode, 0, result.stdout)
            self.assertIn('Nothing to release', result.stdout)
            self.assert_nothing_remote(world)
            world.age(3)
            world.age(3, 'waiting')
        self.assertEqual(world.calls('notify'), [])
        # Day 15, a new head again: main has been behind for a fortnight. The newest version that has itself
        # been known for four days is taken (seen on day 9), not the ones of day 12 and today, nor the older ones.
        world.heads['tulir/whatsmeow'] = 'f' * 40
        world.versions[WA] = 'v0.0.0-20260709000000-ffffffffffff'
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        taken, skipped = versions[3], [versions[4], world.versions[WA]]
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertIn(f'{WA} {taken}', world.show('go.mod'))
        note = world.calls('notify')[0]
        self.assertIn(f'{WA} never rests: taking {taken}', note)
        self.assertIn(f'newer, not taken: {", ".join(skipped)}.', note)
        self.assertEqual(len([c for c in world.calls('notify') if 'never rests' in c]), 1)
        # What main has reached is forgotten; the count of days behind starts again from this release.
        world.flag('published-at', time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - 30 * DAY)) + '\n')
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual([line.split()[1] for line in (world.state / 'seen').read_text().splitlines()], skipped)
        self.assertEqual((world.state / 'waiting').read_text().split()[3], taken)

    def test_long_behind_with_nothing_old_enough_is_reported_once(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world, 3)
        world.age(14, 'waiting')
        (world.state / 'seen').write_text('')   # as if every sighting were recent
        for _ in range(2):
            result = world.run()
            self.assertEqual(result.returncode, 0, result.stdout)
            world.age(1, 'waiting')
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn(f'{WA} has not been quiet for 4 days in 14', notes[0])
        self.assert_nothing_remote(world)

    def test_no_more_than_fifty_versions_are_remembered(self):
        world = World(self)
        world.state.mkdir(parents=True)
        (world.state / 'seen').write_text(''.join(f'{WA} v0.0.0-20260201{n:06d}-{"a" * 12} {"a" * 40} 1\n' for n in range(60)) + f'{TD} v0.9.0 {"9" * 40} 1\n')
        self.whatsmeow_moves(world)
        world.run('--check')
        seen = (world.state / 'seen').read_text().splitlines()
        self.assertEqual(len([line for line in seen if line.startswith(WA + ' ')]), 50)
        self.assertEqual(seen[-1].split()[:2], [WA, WA_NEW])
        self.assertNotIn(f'v0.0.0-20260201000000-{"a" * 12}', '\n'.join(seen))

    def test_a_security_fix_for_a_tracked_library_waits_apart_from_its_head(self):
        world = World(self)
        self.whatsmeow_moves(world)
        world.flag('vulnerabilities', json.dumps({'finding': {'osv': 'GO-1', 'fixed_version': 'v0.0.0-20260301000000-ffffffffffff', 'trace': [{'module': WA, 'function': 'Parse'}]}}))
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        # Two sightings, neither overwriting the other, run after run.
        expected = [[WA, WA_NEW], [f'security:{WA}', 'v0.0.0-20260301000000-ffffffffffff']]
        self.assertEqual([line.split()[:2] for line in (world.state / 'seen').read_text().splitlines()], expected)
        first = (world.state / 'seen').read_text()
        self.assertEqual(world.run().returncode, 0)
        self.assertEqual((world.state / 'seen').read_text(), first)
        # A day on the fix is due, though the head has three more days to wait.
        world.age(1)
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual([line.split(' in ')[0] for line in world.calls('go get')], [f'go get -- {WA}@v0.0.0-20260301000000-ffffffffffff'])
        self.assertIn(f'- Security fix: `{WA}` {WA_OLD} → v0.0.0-20260301000000-ffffffffffff.', world.show('CHANGELOG.md'))

    def test_a_moved_tag_starts_its_wait_again_and_is_reported(self):
        world = World(self)
        world.tags['v0.4.0'] = '4' * 40
        self.known_for(world, 4)
        world.tags['v0.4.0'] = '5' * 40
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        note = world.calls('notify')
        self.assertEqual(len(note), 1)
        self.assertIn(f'{TD} v0.4.0 is not what it was', note[0])
        self.assertIn(f'It named {"4" * 40} and now names {"5" * 40} upstream', note[0])
        self.assertIn('Nothing to release', result.stdout)
        self.assert_nothing_remote(world)

    def test_newest_tag_known_long_enough(self):
        world = World(self)
        world.tags.update({'v0.4.0': '4' * 40, 'v0.5.0': '5' * 40, 'v0.7.0-rc.1': '7' * 40})
        self.known_for(world, 4)
        result = world.run('--check')
        self.assertIn(f'tgcli . {TD} v0.3.0 v0.5.0 -', result.stdout)
        self.assertNotIn('rc.1', (world.state / 'seen').read_text())
        world.tags['v0.6.0'] = '6' * 40
        result = world.run('--check')
        self.assertIn(f'{TD}: upstream has moved from v0.5.0 to v0.6.0', result.stdout)
        self.assertIn('Nothing to release', result.stdout)

    def test_happy_path(self):
        world = World(self)
        self.whatsmeow_moves(world)
        world.tags['v0.4.0'] = '4' * 40
        self.known_for(world)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        commit = world.git('rev-parse', 'main')
        notes = world.state / 'notes.md'
        # Exactly these change anything remote, in this order.
        self.assertEqual(world.remote_changes(), [
            f'git push -q origin +{commit}:refs/heads/{BRANCH}',
            f'git push -q origin {commit}:refs/heads/main',
            f'git push -q origin --delete {BRANCH}',
            'git push -q origin refs/tags/v0.4.3',
            f'gh release create v0.4.3 --repo {REPO} --draft --verify-tag --title Messages for Omarchy 0.4.3 --notes-file {notes}',
            'bin/release 0.4.3',
        ])
        # Between the branch and main: GitHub's runs for that branch and commit, both workflows, asked for their verdict.
        order = world.calls('git push', 'gh run', 'gpg', 'go get')
        branch_pushed = order.index(f'git push -q origin +{commit}:refs/heads/{BRANCH}')
        main_pushed = order.index(f'git push -q origin {commit}:refs/heads/main')
        between = order[branch_pushed + 1:main_pushed]
        for workflow, run in (('ci.yml', 11), ('packages.yml', 12)):
            self.assertIn(f'gh run list --repo {REPO} --workflow {workflow} --commit {commit} --branch {BRANCH} --event push --json databaseId --jq .[0].databaseId // empty', between)
            self.assertIn(f'gh run watch {run} --repo {REPO} --exit-status', between)
            self.assertIn(f'gh run view {run} --repo {REPO} --json headSha,conclusion --jq [.headSha,.conclusion] | @tsv', between)
        # The key is tried before anything is pushed, and again just before main.
        self.assertIn('--clearsign', order[0])
        self.assertIn('--clearsign', between[-1])
        self.assertEqual([line.split(' in ')[0] for line in order[1:branch_pushed]], [f'go get -- {WA}@{WA_NEW}', f'go get -- {TD}@v0.4.0'])
        self.assertTrue(order[-1].startswith('gh run watch 77'))
        # bin/release's gpg cannot wait for a passphrase when nobody is there.
        self.assertIn('gpg --batch --pinentry-mode error --detach-sign package', world.calls('gpg'))
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual(world.branches(), 'main')
        self.assertEqual(world.git('cat-file', '-t', 'v0.4.3'), 'tag')
        self.assertEqual(world.git('rev-parse', 'v0.4.3^{commit}'), commit)
        # The commit is the update and the version, and nothing else.
        self.assertEqual(sorted(world.git('show', '--name-only', '--format=', 'main').splitlines()), [
            'CHANGELOG.md', 'app/Cargo.lock', 'app/Cargo.toml', 'cmd/tgcli/main.go', 'cmd/wacli/main.go', 'go.mod', 'go.sum', 'packaging/PKGBUILD',
            'sigcli/cmd/sigcli/main.go', 'sigcli/go.sum', 'texts/cmd/gmsgcli/main.go', 'texts/cmd/imsgcli/main.go', 'texts/go.sum'])
        self.assertEqual(world.git('rev-parse', 'main~1'), world.git('rev-parse', 'v0.4.2^{commit}'))
        self.assertEqual(world.show('packaging/PKGBUILD'), 'pkgname=(wacli tgcli sigcli gmsgcli imsgcli messages)\n_apps=(messages)\npkgver=0.4.3')
        # The app's crate takes the version in its manifest and in its own entry of the lock file, and nothing else there does.
        self.assertEqual(world.show('app/Cargo.toml'), '[package]\nname = "messages"\nversion = "0.4.3"\n\n[dependencies]\nserde = { version = "1" }')
        self.assertEqual(world.show('app/Cargo.lock'),
                         '[[package]]\nname = "itoa"\nversion = "0.4.2"\n\n[[package]]\nname = "messages"\nversion = "0.4.3"\ndependencies = [\n "itoa",\n]')
        for main in ('cmd/wacli/main.go', 'cmd/tgcli/main.go', 'sigcli/cmd/sigcli/main.go', 'texts/cmd/gmsgcli/main.go', 'texts/cmd/imsgcli/main.go'):
            self.assertIn('const version = "0.4.3"', world.show(main))
        self.assertIn(f'{WA} {WA_NEW}', world.show('go.mod'))
        self.assertIn(f'{TD} v0.4.0', world.show('go.mod'))
        today = time.strftime('%Y-%m-%d')
        self.assertTrue(world.show('CHANGELOG.md').startswith(
            f"# Changelog\n\n## 0.4.3 - {today}\n\n"
            f"- wacli follows its messenger's current protocol: `{WA}` {WA_OLD} → {WA_NEW}.\n"
            f"- tgcli follows its messenger's current protocol: `{TD}` v0.3.0 → v0.4.0.\n\n## 0.4.2 - 2026-01-01\n"))
        self.assertTrue(notes.read_text().startswith(f'## 0.4.3 - {today}\n\n- wacli follows'))
        self.assertFalse((world.state / 'pending').exists())
        self.assertEqual(world.calls('notify'), ['notify Messages for Omarchy 0.4.3 released Signed and published by the automatic job.'])
        self.assertEqual((world.state / 'failed').read_text(), '')
        # With that out, the next run has nothing to do, and what was released is forgotten.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual(world.remote_changes(), [])
        self.assertEqual((world.state / 'seen').read_text(), '')

    def test_gmsgcli_follows_its_library(self):
        world = World(self)
        new = 'v0.2612.1-0.20260601000000-ffffffffffff'
        world.heads['mautrix/gmessages'] = 'f' * 40
        world.versions[GM] = new
        world.run()
        world.age(5)
        world.run()
        self.assertIn(new, world.show('texts/go.mod'))
        self.assertIn(f"- gmsgcli follows its messenger's current protocol: `{GM}` {GM_OLD} → {new}.", world.show('CHANGELOG.md'))

    def test_sigcli_moves_through_its_script_without_building(self):
        world = World(self)
        self.signal_moves(world)
        self.known_for(world)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.calls('bump.sh'), [f'bump.sh --no-build {SIG_SHA}'])
        self.assertIn(SIG_NEW, world.show('sigcli/go.mod'))
        self.assertIn('sigcli/PINS', world.git('show', '--name-only', '--format=', 'main'))
        self.assertIn(f"- sigcli follows its messenger's current protocol: `{SIG}` {SIG_OLD} → {SIG_NEW}.", world.show('CHANGELOG.md'))

    def test_a_check_that_fails_once_is_run_again(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-11', '1')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.calls('gh run rerun'), [f'gh run rerun 11 --repo {REPO} --failed'])
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual((world.state / 'failed').read_text(), '')

    def test_checks_fail(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-12', '2')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        # The branch came and went; main, the tags and the releases were never touched.
        changes = world.remote_changes()
        self.assertEqual(len(changes), 3)
        self.assertTrue(changes[0].startswith('git push -q origin +') and changes[0].endswith(f':refs/heads/{BRANCH}'))
        self.assertEqual(changes[1:], [f'gh run rerun 12 --repo {REPO} --failed', f'git push -q origin --delete {BRANCH}'])
        self.assertEqual(world.main(), 'release: 0.4.2')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertEqual(world.branches(), 'main')
        self.assertFalse((world.state / 'pending').exists())
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn(f'packages.yml fails with {WA}@{WA_NEW}', notes[0])
        self.assertIn('Nothing was released', notes[0])
        failed = (world.state / 'failed').read_text().split()
        self.assertEqual(failed[1:], [f'{WA}@{WA_NEW}'])
        self.assertEqual(world.git('status', '--porcelain', cwd=world.state / 'clone'), '')
        self.assertIn(WA_OLD, (world.state / 'clone/go.mod').read_text())
        # The same version is not tried again, and nobody is told again.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('failed the checks', result.stdout)
        self.assertEqual(world.calls('notify', 'git push'), [])
        # But not for ever: after a week it is.
        world.age(7, 'failed')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('7 days old: it may be tried again', result.stdout)
        self.assertEqual(world.main(), 'release: 0.4.3')

    def test_a_newer_upstream_version_is_tried_after_a_failure(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-11', '2')
        self.assertNotEqual(world.run().returncode, 0)
        world.heads['tulir/whatsmeow'] = 'e' * 40
        world.versions[WA] = 'v0.0.0-20260701000000-eeeeeeeeeeee'
        self.known_for(world)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('v0.0.0-20260701000000-eeeeeeeeeeee', world.show('go.mod'))

    def test_a_set_that_fails_is_taken_apart(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.signal_moves(world)
        self.known_for(world)
        world.flag('fail-11', '2')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual((world.state / 'failed').read_text().split()[1], f'{SIG}@{SIG_NEW}+{WA}@{WA_NEW}')
        self.assertIn(f'ci.yml fails with {SIG}@{SIG_NEW}, {WA}@{WA_NEW}', world.calls('notify')[0])
        # The next run tries the first of them alone, and it gets out.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('These failed the checks together; trying the first alone', result.stdout)
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertIn(WA_NEW, world.show('go.mod'))
        self.assertIn(SIG_OLD, world.show('sigcli/go.mod'))

    def test_github_never_starts_the_checks(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('no-runs')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(world.main(), 'release: 0.4.2')
        self.assertIn('step=checks', (world.state / 'pending').read_text())
        self.assertEqual((world.state / 'failed').read_text(), '')
        self.assertIn('GitHub has not started ci.yml', world.calls('notify')[0])
        # Resumed once GitHub has: only what is left.
        world.unflag('no-runs')
        world.log.write_text('')
        result = world.run('--resume')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertFalse(any(BRANCH in line and '+' in line for line in world.calls('git push')))
        self.assertEqual(world.main(), 'release: 0.4.3')

    def test_key_locked(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('key-locked')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('go get'), [])
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn('The signing key needs unlocking', notes[0])
        self.assertIn('Run bin/auto-release in a terminal.', notes[0])
        # It is asked in a way that cannot wait for a passphrase.
        self.assertIn('--batch --pinentry-mode error --local-user 52130299581DAD685226900CA89CA1A6A1E74251 --clearsign', world.calls('gpg')[0])
        self.assertEqual((world.state / 'failed').read_text(), '')

    def test_key_locks_while_github_checks(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        executable(world.root / 'during-checks', 'touch "$WORLD/key-locked"\n')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        # The branch is checked and waiting; main, tags and releases are untouched.
        self.assertEqual(world.main(), 'release: 0.4.2')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertEqual(world.branches(), f'{BRANCH}\nmain')
        self.assertIn('step=main', (world.state / 'pending').read_text())
        note = world.calls('notify')[-1]
        self.assertIn('is waiting for the signing key', note)
        self.assertIn('main is untouched', note)
        self.assertIn(f'{world.state}/clone/bin/auto-release --resume', note)
        # The timer's next run tries nothing new; it says what is waiting.
        world.log.write_text('')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(world.remote_changes(), [])
        self.assertIn('The automatic release of 0.4.3 is not finished (next: main)', world.calls('notify')[0])
        # Unlocked and resumed: the checks are not waited for again.
        (world.root / 'during-checks').unlink()
        world.unflag('key-locked')
        world.log.write_text('')
        result = world.run('--resume')
        self.assertEqual(result.returncode, 0, result.stdout)
        commit = world.git('rev-parse', 'main')
        self.assertEqual(world.remote_changes()[:3], [
            f'git push -q origin {commit}:refs/heads/main', f'git push -q origin --delete {BRANCH}', 'git push -q origin refs/tags/v0.4.3'])
        self.assertEqual(world.calls('gh run list --repo ferdousbhai/messages-for-omarchy --workflow ci.yml'), [])
        self.assertEqual(world.branches(), 'main')

    def test_resume_after_bin_release_fails(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-release')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        commit = world.git('rev-parse', 'main')
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertIn(f'version=0.4.3\ncommit={commit}\n', (world.state / 'pending').read_text())
        self.assertIn('step=publish', (world.state / 'pending').read_text())
        note = world.calls('notify')[-1]
        self.assertIn('Automatic release of 0.4.3 stopped in bin/release', note)
        self.assertIn('the GitHub release is still a draft, so nothing is published', note)
        self.assertIn(f'Resume with: {world.state}/clone/bin/auto-release --resume', note)
        self.assertTrue((world.root / 'draft').exists())
        # Resuming does only what is left: no second push, tag or draft.
        world.log.write_text('')
        world.unflag('fail-release')
        result = world.run('--resume')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.remote_changes(), ['bin/release 0.4.3'])
        self.assertFalse((world.state / 'pending').exists())
        self.assertEqual(world.git('rev-parse', 'main'), commit)
        self.assertIn('Nothing to resume', world.run('--resume').stdout)

    def test_resume_does_not_fill_a_release_already_published(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-verify')
        self.assertNotEqual(world.run().returncode, 0)
        self.assertIn('Release 0.4.3 is published, but its installation check did not pass', world.calls('notify')[-1])
        self.assertFalse((world.state / 'pending').exists())

    def test_main_has_unreleased_commits(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.push_to_main()
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to do: main has commits that v0.4.2 does not.', result.stdout)
        self.assertEqual(world.remote_changes(), [])
        self.assertEqual(world.main(), 'wip: half finished')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn('main has unreleased commits', notes[0])
        self.assertIn('Release them yourself', notes[0])
        self.assertEqual((world.state / 'failed').read_text(), '')
        # Told once for that state of main, not every day.
        world.log.write_text('')
        self.assertEqual(world.run().returncode, 0)
        self.assertEqual(world.calls('notify'), [])
        self.assertEqual(world.remote_changes(), [])

    def test_a_tag_without_a_published_release_means_wait(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        # Someone has tagged v0.4.3 by hand; its GitHub release is still a draft.
        seed = world.root / 'seed'
        world.git('tag', '-a', 'v0.4.3', '-m', 'by hand', cwd=seed)
        world.git('push', '-q', str(world.origin), 'v0.4.3', cwd=seed)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('the tag v0.4.3 has no published release (the latest published is v0.4.2): a release is in progress', result.stdout)
        self.assertEqual(world.remote_changes(), [])
        # Said once, so that a tag nobody ever publishes does not idle the job unseen.
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn('The tag v0.4.3 has no published release', notes[0])
        world.log.write_text('')
        self.assertEqual(world.run().returncode, 0)
        self.assertEqual(world.calls('notify'), [])
        # The tag is given up and deleted on GitHub: the job's clone drops it too, and the job works again.
        world.git('tag', '-d', 'v0.4.3')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual(world.git('rev-parse', 'v0.4.3^{commit}'), world.git('rev-parse', 'main'))

    def test_leftovers_are_never_committed(self):
        world = World(self)
        self.signal_moves(world)
        self.known_for(world)
        world.flag('leftover')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assert_nothing_remote(world)
        note = world.calls('notify')[0]
        self.assertIn('the update changed files it should not', note)
        self.assertIn('Not committed: sigcli/build-output.tmp.', note)
        self.assertEqual(world.git('status', '--porcelain', cwd=world.state / 'clone'), '')

    def test_main_moved_during_the_checks(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        executable(world.root / 'during-checks', f'''
[[ ! -e $WORLD/moved ]] || exit 0
touch "$WORLD/moved"; work=$(mktemp -d)
{GIT} clone -q "$ORIGIN" "$work" && cd "$work" && echo more >> CHANGELOG.md && {GIT} commit -qam "someone else" && {GIT} push -q origin main
''')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(world.main(), 'someone else')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertEqual(world.branches(), 'main')
        self.assertEqual(world.calls('gh release create', 'bin/release'), [])
        self.assertFalse((world.state / 'pending').exists())
        self.assertEqual((world.state / 'failed').read_text(), '')
        self.assertIn('the push to main was refused', world.calls('notify')[0])

    def test_no_more_than_one_release_a_week_except_for_security(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('published-at', time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - 2 * DAY)) + '\n')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Eligible, but the last release is less than 7 days old; waiting:', result.stdout)
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('notify'), [])
        # A security fix that is due goes out, and takes the rest with it.
        called = {'finding': {'osv': 'GO-1', 'fixed_version': 'v1.2.3', 'trace': [{'module': 'example.org/lib', 'function': 'Parse'}]}}
        world.flag('vulnerabilities', json.dumps(called))
        self.known_for(world, 1)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertIn('Security fix: `example.org/lib`', world.show('CHANGELOG.md'))
        self.assertIn(WA_NEW, world.show('go.mod'))

    def test_security_fix_waits_a_day_from_first_sight(self):
        world = World(self)
        called = {'finding': {'osv': 'GO-1', 'fixed_version': 'v1.2.3', 'trace': [{'module': 'example.org/lib', 'function': 'Parse'}, {'module': 'example', 'function': 'main'}]}}
        older = {'finding': {'osv': 'GO-2', 'fixed_version': 'v1.2.1', 'trace': [{'module': 'example.org/lib', 'function': 'Other'}]}}
        imported_only = {'finding': {'osv': 'GO-3', 'fixed_version': 'v9.9.9', 'trace': [{'module': 'example.org/unused'}]}}
        stdlib = {'finding': {'osv': 'GO-4', 'fixed_version': 'v1.99.0', 'trace': [{'module': 'stdlib', 'function': 'Read'}]}}
        world.flag('vulnerabilities', '\n'.join(json.dumps(message, indent=2) for message in ({'config': {}}, called, older, imported_only, stdlib)))
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('example.org/lib: v1.2.3 seen for the first time', result.stdout)
        self.assertIn('example.org/lib: the security fix v1.2.3 has not been known for 1 days yet.', result.stdout)
        self.assert_nothing_remote(world)
        world.age(1)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual([line.split(' in ')[0] for line in world.calls('go get')], ['go get -- example.org/lib@v1.2.3'])
        self.assertIn('- Security fix: `example.org/lib` indirect → v1.2.3.', world.show('CHANGELOG.md'))
        self.assertEqual(world.main(), 'release: 0.4.3')

    def test_an_update_that_cannot_be_applied_is_remembered(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        world.flag('fail-get')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assert_nothing_remote(world)
        self.assertEqual((world.state / 'failed').read_text().split()[1:], [f'{WA}@{WA_NEW}'])
        self.assertIn(f'could not apply {WA}@{WA_NEW}', world.calls('notify')[0])
        self.assertEqual(world.git('status', '--porcelain', cwd=world.state / 'clone'), '')
        # Not again every day.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.calls('notify', 'go get'), [])

    def test_sigcli_is_bumped_before_the_root_module_moves(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.signal_moves(world)
        self.known_for(world)
        self.assertEqual(world.run().returncode, 0)
        order = world.calls('bump.sh', 'go get')
        self.assertEqual([line.split(' in ')[0] for line in order], [f'bump.sh --no-build {SIG_SHA}', f'go get -- {WA}@{WA_NEW}'])

    def test_what_upstream_says_is_taken_only_in_its_exact_form(self):
        world = World(self)
        marker = world.root / 'pwned'
        payloads = [f'v9.9.9$(touch {marker})', f'v1.0.0`touch {marker}`', 'v1.0.0 extra', '-rf', "v1.0.0'; touch " + str(marker), 'v1.0.0\nv2.0.0', '--upload-pack=touch']
        for payload in payloads:
            # As a version the module proxy answers with, and as a commit id GitHub answers with.
            for where in ('version', 'head'):
                world.log.write_text('')
                self.whatsmeow_moves(world)
                if where == 'version':
                    world.versions[WA] = payload.replace('\\n', '\n')
                else:
                    world.heads['tulir/whatsmeow'] = payload
                result = world.run()
                self.assertNotEqual(result.returncode, 0, payload)
                self.assertIn(f'could not look up {WA}', world.calls('notify')[0])
                self.assertEqual((world.state / 'seen').read_text(), '')
                self.assert_nothing_remote(world)
                self.assertFalse(marker.exists(), payload)
        # A fix the vulnerability database names in no form a module and a version have is left alone.
        world = World(self)
        marker = world.root / 'pwned-vuln'
        bad = [{'finding': {'osv': 'GO-1', 'fixed_version': version, 'trace': [{'module': module, 'function': 'F'}]}}
               for module, version in (('-modfile=/etc/passwd', 'v1.0.0'), ('example.org/lib', f'v1.0.0$(touch {marker})'), ('example.org/a b', 'v1.0.0'))]
        world.flag('vulnerabilities', '\n'.join(json.dumps(message) for message in bad))
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('left for a person', result.stdout)
        self.assertEqual((world.state / 'seen').read_text(), '')
        self.assertFalse(marker.exists())

    def test_the_state_file_is_read_never_run(self):
        world = World(self)
        marker = world.root / 'pwned-state'
        self.whatsmeow_moves(world)
        self.known_for(world)
        for content in (f'version=0.4.3\ncommit={"a" * 40}\nsignature=x$(touch {marker})\nstep=main\n',
                        f'version=0.4.3\ncommit={"a" * 40}\nsignature=x\nstep=main\ntouch {marker}\n',
                        f'version=0.4.3; touch {marker}\ncommit={"a" * 40}\nstep=main\n'):
            (world.state / 'pending').write_text(content)
            for mode in ((), ('--resume',)):
                world.log.write_text('')
                result = world.run(*mode)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('damaged state file', world.calls('notify')[0])
                self.assertEqual(world.remote_changes(), [])
                self.assertFalse(marker.exists())

    def test_lock_contention(self):
        world = World(self)
        self.whatsmeow_moves(world)
        world.state.mkdir(parents=True)
        with open(world.state / 'lock', 'w') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            result = subprocess.run(['bash', str(ROOT / 'bin/auto-release')], env=world.env, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0)
        self.assertIn('Another bin/auto-release is running', result.stderr)
        self.assertEqual(world.log.read_text(), '')
        self.assertFalse((world.state / 'clone').exists())

    def test_the_job_knows_one_address_and_no_other(self):
        """It clones, fetches and pushes this repository by its GitHub address, written in the script: neither the
        environment nor the origin of the checkout it is started from can send it elsewhere."""
        script = (ROOT / 'bin/auto-release').read_text()
        self.assertIn(f'\nREMOTE={ADDRESS}\n', script)
        self.assertIn(f'git clone -q {ADDRESS} "$CLONE"', script)   # the same address, written out where it is cloned
        self.assertNotIn('remote get-url', script)
        world = World(self)
        elsewhere = world.root / 'elsewhere.git'
        world.git('init', '-q', '--bare', str(elsewhere), cwd=world.root)
        world.env.update(AUTO_RELEASE_REMOTE=str(elsewhere))
        self.whatsmeow_moves(world)
        self.known_for(world)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.git('config', '--get', 'remote.origin.url', cwd=world.state / 'clone'), ADDRESS)
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual(world.git('for-each-ref', cwd=elsewhere), '')

    def test_no_network_is_no_failure(self):
        world = World(self)
        self.whatsmeow_moves(world)
        world.reach(world.root / 'unreachable.git')
        world.env.update(AUTO_RELEASE_NETWORK_WAIT='0')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('No network after 0s', result.stdout)
        self.assertEqual(world.log.read_text(), '')
        self.assertFalse((world.state / 'clone').exists())

    def test_dry_run_changes_nothing_remote_and_disturbs_nobody(self):
        world = World(self)
        self.whatsmeow_moves(world)
        self.known_for(world)
        result = world.run('--dry-run')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'Dry run: this commit would be pushed to the branch {BRANCH} for GitHub to check', result.stdout)
        self.assertIn('release: 0.4.3', result.stdout)
        self.assertIn('Nothing remote was changed, and nothing of the update was built or run here.', result.stdout)
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('notify', 'gh run'), [])
        self.assertEqual(world.git('status', '--porcelain', cwd=world.state / 'clone'), '')
        self.assertEqual(world.git('rev-parse', 'HEAD', cwd=world.state / 'clone'), world.git('rev-parse', 'main'))

    def test_keeps_twenty_logs(self):
        world = World(self)
        (world.state / 'logs').mkdir(parents=True)
        for n in range(30):
            log = world.state / f'logs/2020010{n % 10}-00000{n // 10}-check-{n}.log'
            log.write_text('old\n')
            os.utime(log, (n, n))
        world.run('--check')
        self.assertEqual(len(list((world.state / 'logs').iterdir())), 20)

    def test_units_are_the_maintainers_and_never_packaged(self):
        units = {name: (ROOT / f'contrib/systemd/messages-auto-release{name}').read_text() for name in ('.service', '.timer', '-failed.service')}
        for unit in units.values():
            self.assertTrue(unit.startswith("# For the maintainer's machine only: no package installs this unit."))
            self.assertIn('systemctl --user enable --now messages-auto-release.timer', unit)
        service, timer = units['.service'], units['.timer']
        self.assertIn('Type=oneshot\n', service)
        self.assertIn('ExecStart=%S/messages-for-omarchy/auto-release/clone/bin/auto-release\n', service)
        # A run that dies is seen; and nothing pretends a user unit can wait for the network.
        self.assertIn('OnFailure=messages-auto-release-failed.service\n', service)
        self.assertNotIn('\nWants=network-online.target', service)
        self.assertNotIn('\nAfter=network-online.target', service)
        for line in ('OnCalendar=daily\n', 'Persistent=true\n', 'RandomizedDelaySec='):
            self.assertIn(line, timer)
        self.assertNotIn('auto-release', (ROOT / 'packaging/PKGBUILD').read_text())
        self.assertNotIn('auto-release', (ROOT / 'packaging/repo/install.sh').read_text())

    def test_tracked_modules_are_required_and_left_to_the_job(self):
        script = (ROOT / 'bin/auto-release').read_text()
        for module, gomod in ((WA, 'go.mod'), (TD, 'go.mod'), (SIG, 'sigcli/go.mod'), (GM, 'texts/go.mod')):
            self.assertIn(module, script)
            self.assertIn(f'\t{module} v', (ROOT / gomod).read_text())

    def test_nothing_of_an_update_runs_beside_the_key(self):
        """The job's own text: no build, test or check command, and sigcli's script only without building."""
        script = (ROOT / 'bin/auto-release').read_text()
        code = '\n'.join(
            line for line in script.splitlines()
            if not line.lstrip().startswith('#') and not line.startswith('EXPECTED=')
        )
        for forbidden in ('make ', 'go_ build', 'go_ test', 'go_ vet', 'go_ generate', 'cargo', 'build-libsignal', 'release-check', 'git add -A', 'git add .'):
            self.assertFalse(forbidden in code, forbidden)
        self.assertIn('./bump.sh --no-build "$sha"', code)
        bump = (ROOT / 'sigcli/bump.sh').read_text()
        no_build = bump[bump.index('if (( ! build )); then'):bump.index('fi\n', bump.index('if (( ! build )); then'))]
        self.assertNotIn('build-libsignal', no_build)
        # The generator runs before go.mod moves: it is the one already pinned.
        self.assertLess(no_build.index('gen-proto.sh'), no_build.index('get "go.mau.fi/mautrix-signal'))
        # GitHub checks the job's branches, and builds their packages without the app key.
        ci = (ROOT / '.github/workflows/ci.yml').read_text()
        packages = (ROOT / '.github/workflows/packages.yml').read_text()
        self.assertIn('branches: ["main", "auto-release/**"]', ci)
        self.assertIn("branches: ['auto-release/**']", packages)
        self.assertIn("TGCLI_API_HASH: ${{ github.ref_type == 'tag' && secrets.TGCLI_API_HASH || '' }}", packages)


def _run_parallel():
    loader = unittest.defaultTestLoader
    suite = loader.loadTestsFromModule(sys.modules[__name__])
    cases = []

    def collect(node):
        if isinstance(node, unittest.TestSuite):
            for child in node:
                collect(child)
        else:
            cases.append(node)

    collect(suite)
    _seed_template()  # build git template once before workers start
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
