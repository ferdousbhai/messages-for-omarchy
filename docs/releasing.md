# Releasing

`wacli`, `tgcli`, `sigcli`, `gmsgcli`, `imsgcli`, and `messages` share one version and ship together as six Arch packages (`x86_64` and `aarch64`) in one signed pacman repository on GitHub Releases. The same release carries the tools for a Mac (`bin/build-macos`, `packaging/macos/install.sh`): an archive with its SHA-256, not signed. CI builds unsigned packages; signing happens only on the maintainer's machine, where the sole signing key lives.

## By hand

1. Bump version in all **seven** places (`make packaging` enforces parity):
   - `const version` in `cmd/wacli/main.go`, `cmd/tgcli/main.go`, `sigcli/cmd/sigcli/main.go`, `texts/cmd/gmsgcli/main.go`, `texts/cmd/imsgcli/main.go`
   - `version` in `app/Cargo.toml` and the `messages` entry in `app/Cargo.lock`
   - `pkgver` in `packaging/PKGBUILD`
2. Add a dated `CHANGELOG.md` entry. If `packaging/repo/install.sh` changed since the last release, update the pinned version and SHA-256 in `README.md` and `docs/*.md` (`make packaging` and `bin/release` check this).
3. Pass `make release-check` (`check` + `sigcli-check` + `texts-check` + `app-check` + `widget` if quickshell/jq installed).
4. Optional rehearsal: `gh workflow run packages.yml` on `main` tests both architectures without publishing (`bin/release` rejects non-tag runs; branch runs lack the Telegram app key). Never move or reuse a pushed tag; if a tag build breaks, bump patch and retag.
5. Commit `release: X.Y.Z`, push `main`, tag and push:
   ```bash
   git tag -a vX.Y.Z -m "release: X.Y.Z" && git push origin vX.Y.Z
   ```
   Tag builds intentionally disable all CI caches (~11-16 min) so signed packages build strictly from tagged source and pins.
6. Create a **draft** GitHub release first:
   ```bash
   gh release create vX.Y.Z --draft --verify-tag --generate-notes
   ```
7. Run `bin/release X.Y.Z`. It verifies the release is a draft, waits for the tag's `packages.yml` run, verifies exact commit provenance and package metadata, signs packages and repo DBs locally, uploads all assets, and flips the draft live (setting `latest` unless a higher version exists).
8. Publishing triggers `verify-release.yml` (clean Arch root install test on both arches). Manual equivalent: `sudo bin/verify-release X.Y.Z`.

Recovery if a release published missing assets: set back to draft (`gh release edit vX.Y.Z --draft=true`) and re-run `bin/release X.Y.Z`.

### Telegram app key & build trust

- **Telegram key**: `packages.yml` passes `TGCLI_API_ID` and `TGCLI_API_HASH` secrets **only on tag pushes** and only to tgcli's own compile, in `_build_tgcli` and `bin/build-macos` (never logged, never on CLI flags, isolated temp `GOCACHE`). `bin/release` refuses any package whose `tgcli-app-key.txt` is not `built in` (re-verifying inside `bwrap` with no network/home when installed).
- **Bootstrap & Actions trust**: `bin/arch-run` verifies Arch bootstrap tarballs with `bin/verify-bootstrap` against `packaging/keys/`. `packages.yml` and `verify-release.yml` pin every GitHub Action by full 40-char commit SHA (`make packaging` checks).

## Never do

- **Never create or fork a repo named `wacli` or `wacli-for-omarchy`** under this account: older installs rely on GitHub's redirect from those legacy `Server =` URLs.
- **Never rename this repo** without a prior migration window rewriting `Server =` lines on existing installs.
- **Never stop publishing `wacli.db` and `wacli-aarch64.db`**: pre-0.29.1 installs still query the legacy repo name. `bin/release` signs and uploads both `messages-for-omarchy*.db` and `wacli*.db` over the same packages, and `bin/verify-release` tests both.
- **Never** upload to a published release by hand, move a `v*` tag, or put the signing key/passphrase in CI.

## Automatically, for dependency updates

`bin/auto-release` (daily user timer on the maintainer's machine) automatically releases patch updates when `whatsmeow`, `gotd/td`, `mautrix-signal`/`libsignal`, or reachable root vulnerabilities move (at most weekly unless security fix).

Two strict security rules:
1. **No new upstream code is compiled, tested, or executed locally** (where the signing key and GitHub login live). Local commands only fetch metadata and rewrite files; GitHub runners build and test the `auto-release/<version>` branch.
2. **Observation-based rest delay**: every version ages from when this job first observed it (ignoring commit/tag dates). All upstream strings are strictly validated; `sigcli/PINS` and state files are parsed as data, never sourced.

### Pipeline & eligibility

| Stage | Where | Summary |
|---|---|---|
| Preflight | local | Wait up to 5 min for network; reset clone to `origin/main`; stop unless `main` equals the latest *published* release. |
| Lookup | local | Query `whatsmeow` HEAD, `mautrix-signal` HEAD, `gotd/td` tags/commits, and pinned `govulncheck` on current `main`; record first-seen dates. |
| Eligibility | local | **Stage 1**: newest upstream version rests >= 4 days (`AUTO_RELEASE_MIN_AGE_DAYS`). **Stage 2**: if `main` has been behind >= 14 days (`AUTO_RELEASE_MAX_WAIT_DAYS`) without Stage 1 firing, pick newest version first seen >= 4 days ago (tracked over last 50 versions). **Security**: fixed version seen >= 1 day (`AUTO_RELEASE_SECURITY_MIN_AGE_DAYS`); bypasses 7-day release interval (`AUTO_RELEASE_MIN_INTERVAL_DAYS`). Moved tag resets its timer and notifies. |
| Apply & push | local | Verify signing key; run `sigcli/bump.sh --no-build` (regenerates `backuppb` with pinned protoc) + `go get` + `go mod tidy`; bump patch version + `CHANGELOG.md`; abort if unexpected files changed; push `auto-release/X.Y.Z`. |
| Verify | **GitHub** | `ci.yml` + `packages.yml` (no TG key) must both pass on exact commit (1 retry of failed jobs). On double failure: delete branch, hold set for 7 days (`AUTO_RELEASE_FAILURE_DAYS`), then isolate failing library one-by-one on subsequent runs. |
| Publish | local + **GitHub** | Re-check key; fast-forward `main` (abort if `main` moved); delete branch; push `vX.Y.Z`; draft release -> GitHub builds tagged packages with TG key -> `bin/release X.Y.Z` -> wait for `verify-release.yml`. |

### Control & state

```bash
bin/auto-release --check      # initialize clone and inspect upstream without changes
systemctl --user link "$PWD"/contrib/systemd/messages-auto-release.{service,timer} \
  "$PWD"/contrib/systemd/messages-auto-release-failed.service
systemctl --user enable --now messages-auto-release.timer
```

Disable: `systemctl --user disable --now messages-auto-release.timer`. Dry-run locally: `bin/auto-release --dry-run`. The unit runs `origin/main`'s copy in its own clone. Because gpg-agent's default passphrase cache (10 min) expires before CI finishes (~20+ min), raise `default-cache-ttl`/`max-cache-ttl` in `~/.gnupg/gpg-agent.conf` or resume in a terminal when notified.

State lives in `~/.local/state/messages-for-omarchy/auto-release/`:
- `logs/` (last 20 runs), `clone/` (dedicated git clone)
- `seen` (`<module> <ver> <commit> <first_seen>`, last 50/lib + `security:<mod>`)
- `waiting` (when `main` fell behind), `told` (one-shot alerts), `pending` (in-flight release)
- `failed` (7-day cooldown entries; delete a line to retry next run)

### Notifications

| Notification | Meaning / Action |
|---|---|
| *workflow* fails with *module@version* | Branch deleted, `main` untouched, 7d cooldown. Inspect CI; fix by hand if breaking API change, or delete line in `failed` if flake. |
| *module* never rests: taking *version* | Stage 2 fired (14d behind; taking >=4d-old version). No action unless you want a newer commit by hand. |
| *module* has not been quiet for 4 days in 14 | No known version >=4d old (job was off/cleared). Wait 4 days or bump manually. |
| could not apply *module@version* | Nothing pushed, 7d cooldown. Check log; delete `failed` line if transient network error. |
| The tag vX has no published release | Paused until `bin/release X` finishes or tag is deleted. |
| main has unreleased commits | Paused until you release `main` manually. |
| *module version* is not what it was | Upstream re-tagged a version; timer reset. Audit before release. |
| signing key needs unlocking / waiting for signing key | Run `bin/auto-release` or the notified `--resume` command in a terminal. |
| damaged state file / not finished / stopped / workflow not started | Inspect `pending` and log; run `--resume`, finish via `bin/release X` and remove `pending`, or abort (`rm pending` + delete `auto-release/X`). |
| update changed files it should not | Nothing pushed; inspect listed files (likely `sigcli/bump.sh`). |
| push to main was refused | `main` moved during CI; branch deleted, release manually. |
| Release X published, verification failed | Signed and live; check `verify-release.yml` or `sudo bin/verify-release X`. |
| automatic release: The run failed | Uncaught exit/timeout; check `journalctl --user -u messages-auto-release` and newest log. |

### Other dependencies

Other Go modules and commit-pinned GitHub Actions are bumped manually (`go get`, `go mod tidy`, update SHA + version comment, `make check`, commit to `main`). Dependabot PRs and security PRs are off (GitHub vulnerability alerts stay on); any unreleased commit on `main` pauses `bin/auto-release` until released.
