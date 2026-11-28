#!/usr/bin/env python3
"""bin/auto-release against a local stand-in for GitHub: real git and a bare repository as origin; gh, go, make, gpg,
bin/release and the notifier are stand-ins that record what they were asked. No network, no real push, no key."""
import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
GIT = shutil.which('git')
WA, TD, SIG = 'go.mau.fi/whatsmeow', 'github.com/gotd/td', 'go.mau.fi/mautrix-signal'
WA_OLD, WA_NEW = 'v0.0.0-20260101000000-aaaaaaaaaaaa', 'v0.0.0-20260601000000-cccccccccccc'
SIG_OLD, SIG_NEW = 'v0.2611.1-0.20260101000000-bbbbbbbbbbbb', 'v0.2611.1-0.20260601000000-dddddddddddd'
WA_SHA, SIG_SHA = 'c' * 40, 'd' * 40
DAY = 86400


def executable(path, content):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text('#!/bin/bash\nset -eu\n' + content)
    path.chmod(0o755)


class World:
    """One temporary machine: origin, the mocks, the state directory, and a log of every recorded call."""

    def __init__(self, test, main_version='0.4.2'):
        self.test = test
        self.root = Path(tempfile.mkdtemp())
        test.addCleanup(shutil.rmtree, self.root, ignore_errors=True)
        self.log = self.root / 'calls'
        self.log.touch()
        self.state = self.root / 'state/messages-for-omarchy/auto-release'
        self.origin = self.root / 'origin.git'
        self.env = dict(
            os.environ, HOME=str(self.root / 'home'), XDG_STATE_HOME=str(self.root / 'state'), CALL_LOG=str(self.log),
            PATH=f'{self.root}/mocks:{os.environ["PATH"]}', AUTO_RELEASE_REMOTE=str(self.origin), AUTO_RELEASE_POLL_SECONDS='0',
            GIT_AUTHOR_NAME='Test', GIT_AUTHOR_EMAIL='test@example.com', GIT_COMMITTER_NAME='Test', GIT_COMMITTER_EMAIL='test@example.com',
            GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_SYSTEM='/dev/null', WORLD=str(self.root),
            TGCLI_API_HASH='fedcba9876543210fedcba9876543210')
        self.env.pop('XDG_CONFIG_HOME', None)
        (self.root / 'home').mkdir()
        self.upstream = {'tulir/whatsmeow': '', 'mautrix/signal': ''}   # the commit GitHub answers with
        self.versions = {WA: WA_OLD, SIG: SIG_OLD}                       # the pseudo-version of that commit
        self.tags = {'v0.3.0': 100 * DAY}                                # gotd's tags and their ages in seconds
        self.seed(main_version)
        self.mocks()

    def git(self, *args, cwd=None):
        return subprocess.run([GIT, *args], cwd=cwd or self.origin, env=self.env, check=True, capture_output=True, text=True).stdout.strip()

    def seed(self, main_version):
        seed = self.root / 'seed'
        files = {
            'go.mod': f'module example\n\nrequire (\n\t{TD} v0.3.0\n\t{WA} {WA_OLD}\n)\n',
            'sigcli/go.mod': f'module example/sigcli\n\nrequire (\n\t{SIG} {SIG_OLD}\n)\n',
            'CHANGELOG.md': '# Changelog\n\n## 0.4.2 - 2026-01-01\n\n- Before.\n',
            'Makefile': 'GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.8.0\n',
            'packaging/PKGBUILD': 'pkgname=(wacli tgcli sigcli)\npkgver=0.4.2\n',
            'cmd/wacli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'cmd/tgcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
            'sigcli/cmd/sigcli/main.go': 'package main\n\nconst version = "0.4.2"\n',
        }
        for name, content in files.items():
            (seed / name).parent.mkdir(parents=True, exist_ok=True)
            (seed / name).write_text(content)
        executable(seed / 'packaging/repo/test.sh', 'exit 0\n')
        # sigcli's own script moves its pin; the job must go through it.
        executable(seed / 'sigcli/bump.sh', f'echo "bump.sh $*" >> "$CALL_LOG"\nsed -i "s|{SIG} .*|{SIG} $(cat "$WORLD/sig-version")|" go.mod\n')
        executable(seed / 'bin/release', 'echo "bin/release $*" >> "$CALL_LOG"\n[[ ! -e $WORLD/fail-release ]]\ngpg --detach-sign package\n')
        self.git('init', '-q', '-b', 'main', cwd=seed)
        self.git('add', '-A', cwd=seed)
        self.git('commit', '-qm', 'release: 0.4.2', cwd=seed)
        self.git('tag', '-a', 'v0.4.2', '-m', 'release: 0.4.2', cwd=seed)
        if main_version != '0.4.2':
            (seed / 'packaging/PKGBUILD').write_text(f'pkgname=(wacli tgcli sigcli)\npkgver={main_version}\n')
            self.git('commit', '-qam', 'by hand', cwd=seed)
        self.git('clone', '-q', '--bare', str(seed), str(self.origin), cwd=self.root)

    def mocks(self):
        mocks = self.root / 'mocks'
        # Real git, with every push written down.
        executable(mocks / 'git', f'[[ " $* " != *" push "* ]] || echo "git $*" >> "$CALL_LOG"\nexec {GIT} "$@"\n')
        executable(mocks / 'gh', '''
echo "gh $*" >> "$CALL_LOG"
case "$1 $2" in
  'api -X') repo=${4#repos/}; cat "$WORLD/upstream/${repo%/commits}" ;;
  'release view') [[ -e $WORLD/draft ]] ;;
  'release create') touch "$WORLD/draft" ;;
  'run list') echo 77 ;;
  'run watch') [[ ! -e $WORLD/fail-verify ]] ;;
esac
''')
        executable(mocks / 'go', '''
case "$1 ${2:-}" in
  'version '*) echo go ;;
  'list -m')
    query=${!#}; module=${query%@*}
    if [[ $3 == -versions ]]; then cut -d" " -f1 "$WORLD/tags"
    elif [[ "$*" == *Time.Unix* ]]; then awk -v v="${query#*@}" '$1 == v { print $2 }' "$WORLD/tags"
    else cat "$WORLD/version/${module//\\//_}"; fi ;;
  'get '*) echo "go $* in ${PWD##*/}" >> "$CALL_LOG"; module=${2%@*}; sed -i "s|$module .*|$module ${2#*@}|" go.mod
           grep -q "$module " go.mod || echo "require $module ${2#*@}" >> go.mod ;;
  'mod tidy') ;;
  'run '*) cat "$WORLD/vulnerabilities" 2>/dev/null || true ;;
esac
''')
        # The checks: red while a version named in fail-with is in a go.mod.
        executable(mocks / 'make', '''
echo "make $*" >> "$CALL_LOG"
[[ ! -e $WORLD/fail-with ]] || ! grep -qFf "$WORLD/fail-with" go.mod sigcli/go.mod
''')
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

    def run(self, *args):
        now = int(time.time())
        for repo, sha in self.upstream.items():
            (self.root / 'upstream' / repo).write_text(sha + '\n' if sha else '')
        for module, version in self.versions.items():
            (self.root / 'version' / module.replace('/', '_')).write_text(version + '\n')
        (self.root / 'sig-version').write_text(self.versions[SIG])
        (self.root / 'tags').write_text(''.join(f'{tag} {now - age}\n' for tag, age in self.tags.items()))
        result = subprocess.run(['bash', str(ROOT / 'bin/auto-release'), *args], env=self.env, capture_output=True, text=True, stdin=subprocess.DEVNULL)
        # The log file holds what the terminal showed, and no key.
        logs = sorted((self.state / 'logs').glob('*.log'))
        self.test.assertTrue(logs)
        self.test.assertNotIn(self.env['TGCLI_API_HASH'], result.stdout + ''.join(log.read_text() for log in logs))
        return result

    def calls(self, *prefixes):
        return [line for line in self.log.read_text().splitlines() if line.startswith(prefixes)]

    def remote_changes(self):
        """Everything that changes something outside this machine, in order."""
        changes = []
        for line in self.log.read_text().splitlines():
            if line.startswith(('git ', 'bin/release ')) or line.startswith(('gh release create', 'gh release edit', 'gh release upload', 'gh release delete')):
                changes.append(line)
        return changes

    def main(self):
        return self.git('log', '-1', '--format=%s', 'main')

    def show(self, path):
        return self.git('show', f'main:{path}')


class AutoReleaseTests(unittest.TestCase):
    def eligible_whatsmeow(self, world):
        world.upstream['tulir/whatsmeow'] = WA_SHA
        world.versions[WA] = WA_NEW

    def assert_nothing_remote(self, world):
        self.assertEqual(world.remote_changes(), [])
        self.assertEqual(world.main(), 'release: 0.4.2')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertFalse((world.state / 'pending').exists())

    def test_nothing_eligible(self):
        world = World(self)
        # GitHub answers with the commit already pinned; gotd has nothing newer.
        world.upstream['tulir/whatsmeow'] = 'a' * 40
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual(world.calls('make', 'notify', 'gpg'), [])
        self.assert_nothing_remote(world)
        # Commits are asked for as of four days ago.
        asked = world.calls('gh api')
        self.assertEqual(len(asked), 2)
        cutoff = time.strftime('%Y-%m-%d', time.gmtime(time.time() - 4 * DAY))
        for line in asked:
            self.assertIn(f'-f until={cutoff}T', line)
        self.assertIn('repos/tulir/whatsmeow/commits -f sha=main', asked[0])
        self.assertIn('repos/mautrix/signal/commits -f sha=main', asked[1])

    def test_too_young(self):
        world = World(self)
        world.tags['v0.4.0'] = 1 * DAY
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'{TD}: v0.3.0 is the newest that is at least 4 days old.', result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual(world.calls('make', 'notify'), [])
        self.assert_nothing_remote(world)

    def test_newest_tag_that_is_old_enough(self):
        world = World(self)
        world.tags.update({'v0.4.0': 30 * DAY, 'v0.5.0': 5 * DAY, 'v0.6.0': 2 * DAY, 'v0.7.0-rc.1': 9 * DAY})
        result = world.run('--check')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(f'tgcli . {TD} v0.3.0 v0.5.0 -', result.stdout)
        self.assertIn('Eligible for 0.4.3:', result.stdout)
        self.assertEqual(world.calls('make', 'notify', 'gpg', 'go get'), [])
        self.assert_nothing_remote(world)

    def test_min_age_is_configurable(self):
        world = World(self)
        world.tags['v0.4.0'] = 1 * DAY
        world.env['AUTO_RELEASE_MIN_AGE_DAYS'] = '0'
        self.assertIn(f'{TD} v0.3.0 v0.4.0', world.run('--check').stdout)

    def test_checks_fail(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.flag('fail-with', WA_NEW)
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assert_nothing_remote(world)
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn(f'the checks fail with {WA} {WA_NEW}', notes[0])
        self.assertIn('Nothing was pushed', notes[0])
        self.assertEqual((world.state / 'failed').read_text(), f'{WA} {WA_NEW}\n')
        # The clone is back on main, with nothing of the failed update.
        self.assertEqual(world.git('status', '--porcelain', cwd=world.state / 'clone'), '')
        self.assertIn(WA_OLD, (world.state / 'clone/go.mod').read_text())
        # The same version is not tried again, and nobody is told again.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('failed the checks before', result.stdout)
        self.assertEqual(world.calls('make', 'notify'), [])
        # A newer upstream commit is.
        world.versions[WA] = 'v0.0.0-20260701000000-eeeeeeeeeeee'
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.main(), 'release: 0.4.3')

    def test_one_of_two_fails(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.upstream['mautrix/signal'] = SIG_SHA
        world.versions[SIG] = SIG_NEW
        world.flag('fail-with', WA_NEW)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual((world.state / 'failed').read_text(), f'{WA} {WA_NEW}\n')
        self.assertIn(f'leaves out {WA} {WA_NEW}', world.calls('notify')[0])
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertIn(WA_OLD, world.show('go.mod'))
        self.assertIn(SIG_NEW, world.show('sigcli/go.mod'))
        # sigcli moves through its own script, by commit.
        self.assertIn(f'bump.sh {SIG_SHA}', world.calls('bump.sh'))
        changelog = world.show('CHANGELOG.md')
        self.assertIn(f'`{SIG}` {SIG_OLD} → {SIG_NEW}', changelog)
        self.assertNotIn(WA_NEW, changelog)

    def test_key_locked(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.flag('key-locked')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('make'), [])
        notes = world.calls('notify')
        self.assertEqual(len(notes), 1)
        self.assertIn('The signing key needs unlocking', notes[0])
        self.assertIn('Run bin/auto-release in a terminal.', notes[0])
        # It is asked in a way that cannot wait for a passphrase.
        self.assertIn('--batch --pinentry-mode error --local-user 52130299581DAD685226900CA89CA1A6A1E74251 --clearsign', world.calls('gpg')[0])
        self.assertFalse((world.state / 'failed').exists())

    def test_happy_path(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.tags['v0.4.0'] = 10 * DAY
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        commit = world.git('rev-parse', 'main')
        notes = world.state / 'notes.md'
        # Exactly these change anything remote, in this order.
        self.assertEqual(world.remote_changes(), [
            f'git push -q origin {commit}:refs/heads/main',
            'git push -q origin refs/tags/v0.4.3',
            f'gh release create v0.4.3 --repo ferdousbhai/messages-for-omarchy --draft --verify-tag --title Messages for Omarchy 0.4.3 --notes-file {notes}',
            'bin/release 0.4.3',
        ])
        # The checks ran once, on everything, before any of it; the key was tried before too.
        order = world.calls('make', 'git push', 'gpg', 'go get', 'gh run watch')
        self.assertIn('--clearsign', order[0])
        self.assertEqual([line.split(' in ')[0] for line in order[1:4]], [f'go get {WA}@{WA_NEW}', f'go get {TD}@v0.4.0', 'make release-check'])
        self.assertEqual(world.calls('make'), ['make release-check'])
        self.assertLess(order.index('make release-check'), order.index(f'git push -q origin {commit}:refs/heads/main'))
        self.assertIn('--clearsign', order[order.index(f'git push -q origin {commit}:refs/heads/main') - 1])
        self.assertTrue(order[-1].startswith('gh run watch 77'))
        # bin/release's gpg cannot wait for a passphrase when nobody is there.
        self.assertIn('gpg --batch --pinentry-mode error --detach-sign package', world.calls('gpg'))
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual(world.git('cat-file', '-t', 'v0.4.3'), 'tag')
        self.assertEqual(world.git('rev-parse', 'v0.4.3^{commit}'), commit)
        self.assertEqual(world.show('packaging/PKGBUILD'), 'pkgname=(wacli tgcli sigcli)\npkgver=0.4.3')
        for main in ('cmd/wacli/main.go', 'cmd/tgcli/main.go', 'sigcli/cmd/sigcli/main.go'):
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
        # With that out, the next run has nothing to do.
        world.log.write_text('')
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Nothing to release', result.stdout)
        self.assertEqual(world.remote_changes(), [])

    def test_resume_after_the_push(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.flag('fail-release')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        commit = world.git('rev-parse', 'main')
        self.assertEqual(world.main(), 'release: 0.4.3')
        self.assertEqual((world.state / 'pending').read_text(), f'version=0.4.3\ncommit={commit}\nstep=publish\n')
        note = world.calls('notify')[-1]
        self.assertIn('Automatic release of 0.4.3 stopped in bin/release', note)
        self.assertIn('main and v0.4.3 are pushed', note)
        self.assertIn(f'Resume with: {world.state}/clone/bin/auto-release --resume', note)
        # The timer's next run tries nothing new and changes nothing; it says what is waiting.
        world.log.write_text('')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(world.remote_changes(), [])
        self.assertEqual(world.calls('make'), [])
        self.assertIn('The automatic release of 0.4.3 is not finished (next: publish)', world.calls('notify')[0])
        # Resuming does only what is left: no second push, tag or draft.
        world.log.write_text('')
        world.unflag('fail-release')
        result = world.run('--resume')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(world.remote_changes(), ['bin/release 0.4.3'])
        self.assertEqual(world.calls('make'), [])
        self.assertFalse((world.state / 'pending').exists())
        self.assertEqual(world.git('rev-parse', 'main'), commit)
        self.assertIn('Nothing to resume', world.run('--resume').stdout)

    def test_key_locked_after_the_push_leaves_a_draft(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        # Unlocked for the checks, locked by the time CI is done: bin/release's signing fails.
        executable(world.root / 'mocks/gpg', 'echo "gpg $*" >> "$CALL_LOG"\n[[ "$*" != *--detach-sign* ]]\n')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('step=publish', (world.state / 'pending').read_text())
        self.assertEqual(world.calls('gh release edit', 'gh release upload'), [])
        self.assertTrue((world.root / 'draft').exists())

    def test_verification_failure_is_reported(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.flag('fail-verify')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('Release 0.4.3 is published, but its installation check did not pass', world.calls('notify')[-1])
        self.assertFalse((world.state / 'pending').exists())

    def test_main_moved_during_the_checks(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        # The checks take long enough for someone to push.
        executable(world.root / 'mocks/make', f'''
work=$(mktemp -d)
{GIT} clone -q "$AUTO_RELEASE_REMOTE" "$work" && cd "$work" && echo more >> CHANGELOG.md && {GIT} commit -qam "someone else" && {GIT} push -q origin main
''')
        result = world.run()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(world.main(), 'someone else')
        self.assertEqual(world.git('tag'), 'v0.4.2')
        self.assertEqual(world.calls('gh release', 'bin/release'), [])
        self.assertFalse((world.state / 'pending').exists())
        self.assertIn('the push to main was refused', world.calls('notify')[0])

    def test_lock_contention(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        world.state.mkdir(parents=True)
        with open(world.state / 'lock', 'w') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            result = subprocess.run(['bash', str(ROOT / 'bin/auto-release')], env=world.env, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0)
        self.assertIn('Another bin/auto-release is running', result.stderr)
        self.assertEqual(world.log.read_text(), '')
        self.assertFalse((world.state / 'clone').exists())

    def test_version_prepared_by_hand(self):
        world = World(self, main_version='0.5.0')
        self.eligible_whatsmeow(world)
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('main is at 0.5.0 and the newest release is 0.4.2: a release is being prepared by hand.', result.stdout)
        self.assertEqual(world.log.read_text(), '')
        self.assertEqual(world.main(), 'by hand')

    def test_dry_run_changes_nothing_remote_and_remembers_nothing(self):
        world = World(self)
        self.eligible_whatsmeow(world)
        result = world.run('--dry-run')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn('Dry run: 0.4.3 would be released with:', result.stdout)
        self.assertIn('Nothing remote was changed.', result.stdout)
        self.assertEqual(world.calls('make'), ['make release-check'])
        self.assert_nothing_remote(world)
        self.assertEqual(world.calls('notify'), [])
        world.flag('fail-with', WA_NEW)
        result = world.run('--dry-run')
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((world.state / 'failed').exists())
        self.assertEqual(world.calls('notify'), [])
        self.assert_nothing_remote(world)

    def test_security_fix_govulncheck_demands(self):
        world = World(self)
        called = {'finding': {'osv': 'GO-1', 'fixed_version': 'v1.2.3', 'trace': [{'module': 'example.org/lib', 'function': 'Parse'}, {'module': 'example', 'function': 'main'}]}}
        older = {'finding': {'osv': 'GO-2', 'fixed_version': 'v1.2.1', 'trace': [{'module': 'example.org/lib', 'function': 'Other'}]}}
        imported_only = {'finding': {'osv': 'GO-3', 'fixed_version': 'v9.9.9', 'trace': [{'module': 'example.org/unused'}]}}
        stdlib = {'finding': {'osv': 'GO-4', 'fixed_version': 'v1.99.0', 'trace': [{'module': 'stdlib', 'function': 'Read'}]}}
        world.flag('vulnerabilities', '\n'.join(json.dumps(message, indent=2) for message in ({'config': {}}, called, older, imported_only, stdlib)))
        result = world.run()
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual([line.split(' in ')[0] for line in world.calls('go get')], ['go get example.org/lib@v1.2.3'])
        self.assertIn('- Security fix: `example.org/lib` indirect → v1.2.3.', world.show('CHANGELOG.md'))
        self.assertEqual(world.main(), 'release: 0.4.3')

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
        service = (ROOT / 'contrib/systemd/messages-auto-release.service').read_text()
        timer = (ROOT / 'contrib/systemd/messages-auto-release.timer').read_text()
        for unit in (service, timer):
            self.assertTrue(unit.startswith("# For the maintainer's machine only: no package installs this unit."))
            self.assertIn('systemctl --user enable --now messages-auto-release.timer', unit)
        self.assertIn('Type=oneshot\n', service)
        self.assertIn('ExecStart=%S/messages-for-omarchy/auto-release/clone/bin/auto-release\n', service)
        for line in ('OnCalendar=weekly\n', 'Persistent=true\n', 'RandomizedDelaySec='):
            self.assertIn(line, timer)
        self.assertNotIn('auto-release', (ROOT / 'packaging/PKGBUILD').read_text())
        self.assertNotIn('auto-release', (ROOT / 'packaging/repo/install.sh').read_text())

    def test_tracked_modules_are_required_and_left_to_the_job(self):
        script = (ROOT / 'bin/auto-release').read_text()
        dependabot = (ROOT / '.github/dependabot.yml').read_text()
        for module, gomod in ((WA, 'go.mod'), (TD, 'go.mod'), (SIG, 'sigcli/go.mod')):
            self.assertIn(module, script)
            self.assertIn(f'\t{module} v', (ROOT / gomod).read_text())
        for module in (WA, TD):
            self.assertIn(f'dependency-name: {module}\n', dependabot)


if __name__ == '__main__':
    unittest.main()
