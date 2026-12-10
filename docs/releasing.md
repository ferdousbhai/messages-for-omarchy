# Releasing

wacli, tgcli and sigcli, and the Messages app over them, share one version and
are released together: four packages (`wacli`, `tgcli`, `sigcli` and
`messages`) for x86_64 and aarch64 in one signed pacman repository, published as
the assets of a GitHub release. CI builds the packages; they are signed on the
maintainer's computer, where the only copy of the signing key is.

## By hand

1. Bump the version in all six places: `const version` in
   `cmd/wacli/main.go`, `cmd/tgcli/main.go` and `sigcli/cmd/sigcli/main.go`,
   the app's `version` in `app/Cargo.toml` and in its own entry of
   `app/Cargo.lock`, and `pkgver` in `packaging/PKGBUILD`. `make packaging`
   fails while they disagree.
2. Add the CHANGELOG entry, dated. If `packaging/repo/install.sh` changed
   since the last release, point the install commands in the README and
   `docs/` at this version and the file's new SHA-256 (`make packaging` says
   which pages; `bin/release` refuses a release whose README names an
   install.sh that is not its own).
3. `make release-check` must pass. It is `make check` (lint with govulncheck,
   tests, the packaging tests, the build of wacli and tgcli), sigcli's own
   `make check` (which needs Rust for libsignal), the app's `make app-check`
   (Rust and GTK 4), and the bar widget's test where quickshell and jq are
   installed.
4. Optional rehearsal: run the "Native packages" workflow by hand on `main`
   (`gh workflow run packages.yml`). It builds every package on both
   architectures without publishing anything. (`bin/release` never accepts
   such a run: it takes only the run of the tag's own push.) A run on a
   branch gets no Telegram app key, so the compile of tgcli with the key
   built in happens for real first in the tag's build. If that breaks, the
   tag's build fails or `bin/release` refuses, and nothing is published:
   fix it, bump to the next patch version and tag that. Never move or reuse
   a tag that was pushed.
5. Commit as `release: X.Y.Z`, push `main`, then tag and push the tag:
   `git tag -a vX.Y.Z -m "release: X.Y.Z" && git push origin vX.Y.Z`.
   The tag starts the "Native packages" workflow for the release. A tag's
   build is deliberately uncached (no module cache, build cache, libsignal
   library or app crates from earlier runs is restored, and none is saved),
   so what gets signed is built from the tagged source and its pins alone;
   expect 11 to 16 minutes.
6. **Draft** the GitHub release, before anything else touches it:
   `gh release create vX.Y.Z --draft --verify-tag --generate-notes`.
7. `bin/release X.Y.Z`. It refuses a release that is not a draft, waits for
   the tag's workflow run, checks it built exactly the tagged commit, checks
   every package, signs them and the repository databases with the key in
   your keyring, uploads everything to the draft, and only then publishes it
   with one switch. It becomes the "latest" release (what the installer
   downloads) unless a higher version is already published.
8. Publishing starts the "Verify published release" workflow, which installs
   the release in a bare Arch root on both architectures. The same check by
   hand: `sudo bin/verify-release X.Y.Z`.

If a release was published without its packages, or with some missing, take it
back to a draft (`gh release edit vX.Y.Z --draft=true`) and run `bin/release`
again. While it is a draft, installers get the release before it.

### The Telegram app key

A released tgcli carries Telegram's app key, so that its users need no key of
their own. CI reads it from the repository secrets `TGCLI_API_ID` and
`TGCLI_API_HASH`, for a tag's build only, and hands it to tgcli's compile
alone. Without them the packages still build, tgcli asks its user for a key,
and `bin/release` refuses to publish: set the secrets, then tag and build
again. `bin/release` reads what each build recorded about its tgcli; it runs
the built binary to ask again only inside a bubblewrap sandbox (no network,
an empty home), and not at all where `bwrap` is not installed.

### What the build trusts

`bin/arch-run` builds in a fresh Arch root. The tarball it unpacks is checked
first against the distribution's release key pinned in `packaging/keys/` (see
the README there). The workflows that build and verify run their actions by
commit, not by tag, and are moved to newer releases by hand (see "Other
dependencies" below).

## Never do

- **Never create or fork a repository named `wacli` or `wacli-for-omarchy`
  under this account.** The repository had those names, and installs made
  then still have `Server = https://github.com/ferdousbhai/wacli/...` (or
  `wacli-for-omarchy`) in `/etc/pacman.d/`. They keep updating only because
  GitHub redirects a renamed repository's old addresses, and a new repository
  under an old name takes the redirect away: those installs would then fetch
  whatever that repository publishes. (Its packages would still have to be
  signed by our key to install, so the harm is updates stopping, not foreign
  code.)
- **Never rename this repository again** without first shipping, and leaving
  out for long enough to reach everyone, an installer and a package update
  that rewrite the `Server =` line on existing installs to the new address.
- **Never stop publishing the pacman repository under its first name.** It is
  `messages-for-omarchy` (`-aarch64` on ARM) since 0.29.1 and was `wacli`
  before. pacman asks for `<name>.db`, so an install made before 0.29.1
  still asks every release for `wacli.db` (or `wacli-aarch64.db`). `bin/release`
  therefore writes and signs both names' databases over the same packages,
  and `bin/verify-release` checks both. The installer moves a machine to the
  new name when it is run again, but nobody has to run it again.
- Never upload to a published release by hand, never move a `v*` tag, never
  put the signing key or its passphrase on GitHub.

## Automatically, for dependency updates

The tools are built on libraries that follow the messengers' private
protocols: whatsmeow (wacli), gotd/td (tgcli), and mautrix-signal's signalmeow
with the libsignal it pins (sigcli). Signal's servers turn away a client more
than a few weeks behind, and the other two break with less warning. So a new
patch version is released by itself when one of them has moved:
`bin/auto-release`, run daily by a systemd user timer on the maintainer's
computer. Most runs only look; a release comes at most once a week.

Two rules shape it:

- **Nothing of a new upstream version is compiled, tested or run on the
  maintainer's computer**, where the signing key and the GitHub login are.
  The update is applied with commands that only download and rewrite files,
  pushed to a branch, and built and tested by GitHub's runners, which hold
  neither.
- **A version is taken only some days after this job first saw it**, whatever
  date the version gives itself (a commit can be backdated; a tag can be put
  on an old commit).

What a run does, and where:

| Step | Where it runs |
| --- | --- |
| Wait for the network (up to five minutes; without it, stop quietly). | here |
| Reset the job's own clone to `origin/main`. Stop unless `main` is exactly the newest *published* release: with a tag whose release is not published yet "a release is in progress", and with other commits on `main` you are told once to release them yourself. | here |
| Ask what upstream has: the newest commit of whatsmeow and of mautrix-signal (GitHub's API), gotd/td's tags and the commits they name, and which vulnerabilities reach our code and have a fixed version (govulncheck, the pinned tool, on `main` as it is). Each version not seen before is written down with today's date. | here: only lookups |
| Pick what is eligible, per library, in two stages (below). Security fixes: the fixed version, first seen at least 1 day ago (`AUTO_RELEASE_SECURITY_MIN_AGE_DAYS`), counted apart from the library's own versions. A tag that comes to name another commit starts its wait again and you are told. Nothing is released within 7 days of the last release (`AUTO_RELEASE_MIN_INTERVAL_DAYS`) unless a security fix is due. | here |
| Check the signing key can sign without asking. | here |
| Apply, sigcli first: `go get <module>@<version>` and `go mod tidy`; for sigcli `sigcli/bump.sh --no-build`, which also moves the libsignal pin and regenerates `internal/backuppb` with the protobuf generator already pinned on `main`, from the new `backup.proto` (read, not run). Bump the patch version, write the CHANGELOG entry, commit `release: X.Y.Z`. Only the files an update is expected to change are committed; anything else changed or new stops the run. | here: downloads and file rewrites; no dependency code runs |
| Push that commit to the branch `auto-release/X.Y.Z`. | here |
| `ci.yml` (lint, tests, sigcli's check with the libsignal build, the app's check) and `packages.yml` (every package on both architectures, without the app key) for that branch and commit; every job of both has to pass. A workflow that fails has its failed jobs run once more. | **GitHub** |
| Both green for that exact commit: check the key again, fast-forward `main` to the commit (refused if `main` moved), delete the branch, push the tag `vX.Y.Z`, draft the GitHub release. | here |
| The tag's `packages.yml` run builds the packages that are released, with the app key. | **GitHub** |
| `bin/release X.Y.Z`: checks, signs, uploads to the draft, publishes. | here |
| "Verify published release" installs it in a bare Arch root; the job waits for the verdict. | **GitHub** |

Which version of a library is taken:

1. **Its newest, once it has rested.** Upstream's newest version (the head of
   its branch, or its newest tag) is taken once this job has known it for 4
   days (`AUTO_RELEASE_MIN_AGE_DAYS`). If upstream moves on while a version
   is waiting, the newer one is waited for instead: a version replaced
   within the delay was probably fixed by its successor.
2. **Otherwise, the newest that has itself been public for the delay.** These
   libraries rarely rest four days (whatsmeow and mautrix-signal each did so
   about twice in a month and a half), and Signal turns away a client about
   a month behind. So once `main` has been behind a library for 14 days
   (`AUTO_RELEASE_MAX_WAIT_DAYS`) without stage 1 ever applying, the job
   takes the newest version it first saw at least 4 days ago, though newer
   ones exist, and tells you which it took and which it passed over. A
   restless library is thus released about fortnightly, from a version that
   has been public for the delay. The job remembers the first sight of the
   last 50 versions of each library for this.

Whatever comes from upstream (commit ids, versions, the libsignal version in
mautrix-signal's source, what the vulnerability database names) is taken only
in its exact form and otherwise refused; `sigcli/PINS` and the job's own state
files are read as data, never run as shell.

If the update cannot be applied, or the checks fail twice, the branch is deleted, `main` is never touched, and
that set of versions is left alone for 7 days (`AUTO_RELEASE_FAILURE_DAYS`)
or until upstream has something newer. A set of several updates that failed
together is then tried one at a time on the following runs (wacli, tgcli,
sigcli, then security fixes), so the one at fault is found and the others get
out.

### Turning it on and off

From a checkout, once:

```bash
bin/auto-release --check      # makes the clone the unit runs from; notes what upstream has today
systemctl --user link "$PWD"/contrib/systemd/messages-auto-release.{service,timer} \
  "$PWD"/contrib/systemd/messages-auto-release-failed.service
systemctl --user enable --now messages-auto-release.timer
```

Off: `systemctl --user disable --now messages-auto-release.timer`. The unit
runs the copy of the script on `origin/main`, in the job's clone, so a change
to the job takes effect once it is pushed. A run that dies in any way the
script does not report itself starts `messages-auto-release-failed.service`,
which sends a notification.

The key has to sign with nobody there, and twice: before anything is pushed,
and again after GitHub's checks (twenty minutes or more later). With a
passphrase, gpg-agent forgets it after ten minutes without use (two hours at
most) by default; either give the agent longer (`default-cache-ttl` and
`max-cache-ttl` in `~/.gnupg/gpg-agent.conf`) or expect the "waiting for the
signing key" message below and resume in a terminal when it comes.

By hand, any time: `bin/auto-release --check` only reports (and notes what it
sees); `bin/auto-release --dry-run` also applies the update in the clone and
shows the commit it would push, changing nothing remote and building nothing.

### Where things are

`~/.local/state/messages-for-omarchy/auto-release/` (under `$XDG_STATE_HOME`):

- `logs/`: one file per run, the last twenty.
- `clone/`: the job's own clone.
- `seen`: `<module> <version> <commit> <first seen>`, the last 50 versions
  of each library (`security:<module>` for a fix); the waits are counted
  from here. Deleting a line makes that version start again.
- `waiting`: since when `main` has been behind each library.
- `told`: the states you were told of once (a stuck tag, unreleased commits).
- `failed`: `<when> <versions>` for sets the checks refused. **Delete a line
  to have it tried again at the next run**; it expires by itself after 7 days.
- `pending`: a release that has pushed something and is not finished.

### Notifications

| Notification | State | What to do |
| --- | --- | --- |
| *workflow* fails with *module@version* | Nothing released: the branch is deleted, `main` untouched. The set is left alone for 7 days. | Look at the run on GitHub. If upstream changed something we must follow, update by hand; if the check was wrong, delete the line in `failed`. |
| *module* never rests: taking *version* | Stage 2: `main` was 14 days behind; that version has been public for 4 days and is being released, the newer ones named are not. | Nothing, unless one of the newer ones is a fix you want: then update by hand. |
| *module* has not been quiet for 4 days in 14 | `main` is 14 days behind and the job knows no version old enough (it was not running, or its memory was cleared). Told once. | Wait four days, or update by hand. |
| could not apply *module@version* | Nothing pushed. The set is left alone for 7 days. | The log says which command failed. If it was the network, delete the line in `failed`. |
| The tag vX has no published release | Nothing done while it is so. Told once per tag. | Publish it (`bin/release X`), or delete the tag on GitHub if the release was given up. |
| has a damaged state file | Nothing done. | Look at `pending`; finish by hand what was under way and delete it. |
| main has unreleased commits | Nothing done. Told once per state of `main`. | Release them yourself (above). The job waits until `main` is exactly the newest published release. |
| *module version* is not what it was | Upstream moved a tag to another commit. Its wait started again. | Find out why before it comes due. |
| The signing key needs unlocking | Nothing pushed. | Run `bin/auto-release` in a terminal; gpg asks for the passphrase. |
| is waiting for the signing key | Either the checks passed on the branch and `main` is untouched, or `main` and the tag are pushed and the release is a draft; the message says which. Nothing is published. | Run the `--resume` command it gives, in a terminal. |
| could not look up / clone / fetch / ask GitHub | Nothing pushed, nothing remembered. | Usually the network; the next run tries again. (Also when upstream answers with something that is not a commit id or a version.) |
| the update changed files it should not | Nothing pushed. The message names the files. | Find out what wrote them (`sigcli/bump.sh`, most likely) before the next run. |
| the push to main was refused | The branch is deleted, nothing released. | Nothing: `main` moved during the checks, and the job now waits for you to release what is on it. |
| GitHub has not started *workflow* | The branch is pushed and waiting. | Check GitHub Actions, then `--resume`. |
| stopped: … / stopped in bin/release | Says exactly what is pushed. The GitHub release is a draft, so nothing is published without signed packages. | Fix what the log shows (the tag's CI red, key locked), then the `--resume` command in the notification. |
| The automatic release of X is not finished | An earlier run stopped part-way; nothing new is tried until it is finished. | `--resume`; or finish by hand (`bin/release X`) and delete `pending`; or give it up: delete `pending` and the `auto-release/X` branch. |
| Release X is published, but its installation check did not pass | Published and signed. | Look at the "Verify published release" run, or `sudo bin/verify-release X`. |
| automatic release: The run failed | The service ended without saying why (killed, timed out). | `journalctl --user -u messages-auto-release` and the newest log. |
| X released | Done. | Nothing. |

### Other dependencies

The job moves only whatsmeow, gotd/td and sigcli's mautrix-signal and
libsignal, and a fix of a vulnerability that reaches our code (any module of
the root). The root module's other Go modules and the GitHub Actions the
workflows pin are moved by hand: `go get <module>@<version>` and
`go mod tidy`, or each `uses:` line's new commit with its version beside it
(`make packaging` checks the form), then `make check` and a commit on `main`.
There is no Dependabot: its configuration logged pull requests that were never
opened, and changes here go straight to `main`. Its security updates are off
too; GitHub's vulnerability alerts stay on. A commit of yours on `main` that
no release has makes the job wait until you release it.
