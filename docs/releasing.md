# Releasing

wacli, tgcli and sigcli share one version and are released together: three
packages for x86_64 and aarch64 in one signed pacman repository, published as
the assets of a GitHub release. CI builds the packages; they are signed on the
maintainer's computer, where the only copy of the signing key is.

## By hand

1. Bump the version in all four places: `const version` in
   `cmd/wacli/main.go`, `cmd/tgcli/main.go` and `sigcli/cmd/sigcli/main.go`,
   and `pkgver` in `packaging/PKGBUILD`. `make packaging` fails while they
   disagree.
2. Add the CHANGELOG entry, dated.
3. `make release-check` must pass. It is `make check` (lint with govulncheck,
   tests, the packaging tests, the build of wacli and tgcli), sigcli's own
   `make check` (which needs Rust for libsignal), and the bar widget's test
   where quickshell and jq are installed.
4. Commit as `release: X.Y.Z`, push `main`, then tag and push the tag:
   `git tag -a vX.Y.Z -m "release: X.Y.Z" && git push origin vX.Y.Z`.
   The tag starts the "Native packages" workflow, which builds every package
   on both architectures.
5. Draft the GitHub release:
   `gh release create vX.Y.Z --draft --verify-tag --generate-notes`.
6. `bin/release X.Y.Z`. It waits for that workflow run, checks it built
   exactly the tagged commit, checks every package, signs them and the
   repository databases with the key in your keyring, uploads everything, and
   only then takes the release out of draft.
7. Publishing starts the "Verify published release" workflow, which installs
   the release in a bare Arch root on both architectures. The same check by
   hand: `sudo bin/verify-release X.Y.Z`.

### The Telegram app key

A released tgcli carries Telegram's app key, so that its users only scan a QR
code. CI reads it from the repository secrets `TGCLI_API_ID` and
`TGCLI_API_HASH`. Without them the packages still build, tgcli asks its user
for a key, and `bin/release` refuses to publish: set the secrets, then tag and
build again.

## Automatically, for dependency updates

The tools are built on libraries that follow the messengers' private
protocols: whatsmeow (wacli), gotd/td (tgcli), and mautrix-signal's signalmeow
with the libsignal it pins (sigcli). Signal's servers turn away a client more
than a few weeks behind, and the other two break with less warning. So a new
patch version is released by itself when one of them has moved:
`bin/auto-release`, run weekly by a systemd user timer on the maintainer's
computer.

What a run does:

1. In a clone of its own (never a working checkout), reset to `origin/main`,
   it looks up the newest version of each library that is **at least four days
   old** (`AUTO_RELEASE_MIN_AGE_DAYS`), so that a broken upstream version has
   had time to be fixed: the newest commit of that age for whatsmeow and
   mautrix-signal, the newest tag of that age for gotd/td. It also asks
   govulncheck which vulnerabilities reach our code and have a fixed version.
   With nothing newer than `main` pins and no fix needed, it stops there.
2. It applies those updates (sigcli's through `sigcli/bump.sh`, which moves
   the libsignal pin with it) and runs `make release-check`. If that fails
   with everything applied, each update is tried alone; one that fails is left
   out, remembered, and not tried again until upstream has a newer version.
3. If something passed: it bumps the patch version, writes the CHANGELOG
   entry naming each library and its versions, commits `release: X.Y.Z`,
   and then does steps 4 to 7 above: push `main`, push the tag, draft the
   GitHub release, `bin/release`, and wait for the verification workflow.

It does nothing while `main` is at a version that has not been released (you
are preparing one by hand), and it checks that the signing key can sign
without asking for its passphrase before it pushes anything.

### Turning it on and off

From a checkout, once:

```bash
bin/auto-release --check      # makes the clone the unit runs from; says what is eligible
systemctl --user link "$PWD"/contrib/systemd/messages-auto-release.{service,timer}
systemctl --user enable --now messages-auto-release.timer
```

Off: `systemctl --user disable --now messages-auto-release.timer`. The unit
runs the copy of the script on `origin/main`, in the job's clone, so a change
to the job takes effect once it is pushed.

The key has to sign with nobody there. With a passphrase, gpg-agent forgets it
after ten minutes without use (two hours at most) by default; either give the
agent longer (`default-cache-ttl` and `max-cache-ttl` in
`~/.gnupg/gpg-agent.conf`) or expect the "needs unlocking" message below and
run the job in a terminal when it comes.

By hand, any time: `bin/auto-release --check` only reports;
`bin/auto-release --dry-run` also applies and checks in the clone and says
what would be released, changing nothing remote and remembering nothing.

### Where things are

`~/.local/state/messages-for-omarchy/auto-release/` (under `$XDG_STATE_HOME`):
`logs/` (one file per run, the last twenty), `clone/`, `failed` (the versions
whose checks failed; delete a line to have it tried again), `pending` (a
release that was pushed and is not finished).

### What each notification means

| Notification | State | What to do |
| --- | --- | --- |
| the checks fail with *module version* | Nothing pushed. That version is remembered and skipped. | Nothing, unless it lasts: upstream may need a code change on our side. The log has the failing check. |
| leaves out *module version* | The rest was released; that one is remembered and skipped. | As above. |
| the checks fail with the updates together | Nothing pushed; all of them are remembered. | Update by hand. |
| The signing key needs unlocking | Nothing pushed. | Run `bin/auto-release` in a terminal; gpg asks for the passphrase. |
| could not look up / apply / clone / fetch | Nothing pushed, nothing remembered. | Usually the network; the next run tries again. |
| the push to main was refused | Nothing pushed. | Nothing: `main` moved during the checks, and the next run starts from it. |
| stopped: … (after the push) | Says exactly what is pushed. The GitHub release is a draft, so nothing is published without signed packages. | Fix what the log shows (CI red, key locked), then the command in the notification: `…/clone/bin/auto-release --resume`. |
| is waiting for the signing key | `main` and the tag are pushed, the release is a draft. | Run that `--resume` command in a terminal. |
| The automatic release of X is not finished | An earlier run stopped after its push; nothing new is tried until it is finished. | `--resume`, or finish by hand (`bin/release X`) and delete `pending`. |
| Release X is published, but its installation check did not pass | Published and signed. | Look at the "Verify published release" run, or `sudo bin/verify-release X`. |
| X released | Done. | Nothing. |

### Dependabot

Dependabot still opens weekly pull requests for the root module's other Go
modules and monthly ones for GitHub Actions, for a person to merge; nothing
merges by itself. It is told to ignore whatsmeow and gotd/td, which the job
owns, and it never covered `sigcli/` (it could not move the libsignal pin).
Its security updates are a repository setting, apart from that file; a
vulnerability that reaches our code is also fixed by the job's next run.
