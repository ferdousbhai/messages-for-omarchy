# Repository Guidelines

## Repository Map

| Path | Ownership | Key notes |
|---|---|---|
| `cmd/wacli/`, `internal/wa/` | WhatsApp CLI, sync IPC, whatsmeow wrapper | cgo required (`go-sqlite3`); `cgo_required.go` enforces readable error without cgo |
| `texts/` | `gmsgcli` (Google Messages) and `imsgcli` (iMessage: a backup and Bluetooth on Linux, the Messages app on a Mac) (**nested Go module, AGPL-3.0**, pure Go) | Same `replace` as `sigcli`; root `make check` skips it. `internal/gm` is the only package that knows `libgm`; `internal/tool` says which of the two runs, and `tool.Text` fills their names into shared words; `internal/iphone` (backup reader, BlueZ `obexd` client) speaks its types, with a made-up iPhone in `iphonetest` (never a real one or the real bus in tests); `smsarchiver` saves through `internal/archive` ; tests use the made-up phones in `internal/app` ([docs/google-messages.md](docs/google-messages.md), [docs/imessage.md](docs/imessage.md)) |
| `internal/chatfile/` | A `_chat.txt` chat as `watch.Message`s | Shared by `wacli`, `gmsgcli` and `imsgcli` |
| `internal/archive/`, `internal/archiver/` | iOS `_chat.txt` + media format, whatsmeow events -> archive | `archive` has no whatsmeow dep; `archiver` handles history, media retries, expiry, timers, backfill, unread, screen |
| `internal/accounts/` | WhatsApp multi-account registry (`<store>/accounts.json`) | JID-keyed; rename discovery via `.wacli/account`; resumable single-account migration (`migrate.go`) |
| `cmd/tgcli/`, `internal/tg/`, `internal/tgexport/`, `internal/tgarchiver/`, `internal/tgaccounts/` | Telegram CLI (`CGO_ENABLED=0`), gotd/td wrapper, Telegram Desktop JSON format, archiver | `tgarchiver` has no gotd imports; `apikey.go` resolves env/files/built-in key (hash never logged, tested); `tgaccounts` wraps `internal/registry` |
| `sigcli/` | Signal CLI (**nested Go module, AGPL-3.0**) | `replace … => ../` for shared MIT `internal/`; root `make check` skips it. Pins in `sigcli/PINS`; `build-libsignal.sh` builds Rust `libsignal_ffi.a`; `gen-proto.sh` generates `sigcli/internal/backuppb/` |
| `sigcli/internal/{sigjson,sigexport,sig,sigarchiver,sigaccounts}/` | libsignal cgo exporter/validator, `main.jsonl` append/fold store, signalmeow wrapper + transfer reader, archiver, ACI registry | `sigjson` renders/validates every line via libsignal (never hand-encoded); tests are 100% offline |
| `internal/out/` | Shared output envelope & exit codes (all 3 tools) | Terminal text vs piped/`--json` single-line envelope; `PlainOutput` for `sync`/`auth`/`skill`/`watch` |
| `internal/cli/` | Shared env, signals, `Flogf`, `PrintSent`, `forward.go` IPC, `help.go`, `chatcmd.go` | `help.go` builds grouped help + `commands`; tests fail if any command lacks heading/examples |
| `internal/{draft,screen,search,open,sources}/` | Shared `draft`, `screener`, `search`, `open` commands + `GHOST_SOURCES` | Built once, wired by each tool; `drafts.json` and `screener.json` mutated under file lock |
| `internal/{watch,bar,delegate,lock,fsutil,skill,qr,subcmd,registry,config,sqliteutil}/` | `watch` stream (`watch.Listed`), bar status JSON (`bar.Newest`), Unix socket IPC, store lock, atomic writes/`.nosync`, skill installer, pure-Go QR encoder, stdlib CLI command/flag dispatcher | Shared across root module and `sigcli` |
| `skills/{wacli,tgcli}/SKILL.md`, `skills/embed.go`, `sigcli/skill/{SKILL.md,embed.go}` | Embedded agent skills | Bump `Revision`/`TgcliRevision` + sha256 on every `SKILL.md` edit; tests check required "Limits" phrases |
| `app/` | Messages GTK 4 app (`messages` package, Rust + pinned [omui](https://github.com/ferdousbhai/omui)) | Holds no data, links no messenger libs. `src/tools.rs` & `src/model.rs` are GTK-free; `src/ui/` is window; `src/i18n/en.json` holds all visible strings (tested); `dev/qa.sh` + `dev/fake-tool` test headless |
| `manifest.json`, `plugin/` | Omarchy bar widget (`ferdousbhai.messages`) | `manifest.json` must stay at repo root; `Widget.qml` + `Card.qml` read `$XDG_RUNTIME_DIR/messages/*.json`; `open.sh` builds `messages:chat/…` URI; `setup.sh` also installed as `/usr/lib/messages/setup.sh` |
| `scripts/` | Bar widget tests (`bar-widget.sh`, `bar-widget/`) and marketplace screenshot (`preview.sh` -> `preview.png`) | Never replace `preview.png` or `docs/images/messages.webp` (`app/dev/qa/tour.jsonl`) with real screenshots |
| `packaging/`, `bin/`, `contrib/systemd/`, `.github/workflows/` | Split `PKGBUILD` (`wacli tgcli sigcli messages`), signed repo `install.sh` (`add_signed_repo.sha256`), bootstrap GPG keys (`packaging/keys/`), build/release/auto-release scripts | `bin/check-links` enforces per-package shared library and glibc/libstdc++ ceilings; `bin/check-deps` enforces Go/Rust dependency budgets |

## Core Invariants & Contracts

### Native Export Formats & Storage
- **WhatsApp (`_chat.txt`)**: `~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt` must stay byte-compatible with iPhone exports (`internal/archive/testdata`, `WACLI_REFERENCE_EXPORT`). Never add markers or IDs to `_chat.txt`. In-memory entries are authoritative: newest message appends to `_chat.txt` + `.wacli/index/<jid>.tsv`; any out-of-order write, edit, or failure atomically rewrites both. History chunks `Hold` touched chats; other writers `Flush` before ack. Backfill follows phone page order, not timestamps.
- **Times**: Always use the machine's local time zone at write time (never pin a zone).
- **Sessions & Bookkeeping**: `session.db` (one per account under `<store>`) is the only SQLite database. Per-account bookkeeping lives in `.wacli/`, `.tgcli/`, or `.sigcli/` (including `screener.json`, `drafts.json`, `status.json`, `date-format` which overrides `--date-format` once written). One `sync --follow` serves all linked accounts over one socket.

### Shared Three-Tool Contract (App + CLI)
- `chats --json` (`watch.Listed`: `id`, `unread`, `muted`, `archived`, `screen`, `last_*`), `messages` (emits `watch` objects), `edit`, `react`, `mark-read`, `delete-chat`, `report-spam`, `screener`, `draft` (`id` and `--rev`), `archive [--undo]` (wacli/tgcli), `watch`, and `doctor` share identical flags and JSON schemas across `wacli`, `tgcli`, and `sigcli`. `gmsgcli` shares them too, without `edit` and `archive`, and `imsgcli`, also without `react`, `delete-chat` and `report-spam`; both add `rcs` and `read_only` to `chats`.
- **Change one -> update all four tools, `app/src/tools.rs`, and `app/dev/fake-tool` in the same commit.**

### Output Envelope (`internal/out`)
- Terminal: human text. Piped or `--json`: one-line `{ok, data, summary, breadcrumbs, meta}` envelope. Flags: `--quiet` (`data` only), `--ids-only`, `--count`, `--styled`.
- Errors go to stderr (`{ok:false, error:{code, kind, message, hint}}` in JSON modes). Exit codes (`out.Error`): `2` not_found, `3` not_linked, `4` halted, `7` no_sync, `8` ambiguous, `1` other. Systemd units set `RestartPreventExitStatus=3 4`.
- `sync`, `auth`, `skill`, `watch` opt out via `out.PlainOutput` (`watch` stays NDJSON). Commands always write through `Mode.Write`, never raw `json.Marshal` to stdout.
- Keep all consumers synced: `app/src/tools.rs`, `app/dev/fake-tool`, `plugin/setup.sh` (`.data.accounts`), `bin/tgcli-key-source`, the three `SKILL.md` files, `docs/commands.md`, and `terminal_test.go`.

### `GHOST_SOURCES` & `<tool> open` (`internal/sources`, `internal/open`)
- Read/list commands (`chats` top 50, `screener`, `messages`, `draft list`, `draft show`, `search` top 50) append JSON lines to the file named by `GHOST_SOURCES` (even under `--json`). Action/status commands (`send`, `draft create|edit|send|delete`, `open`, `watch`, `sync`, `doctor`, etc.) write nothing.
- Security (`sources.open`): only writes a regular file owned by the current user with no group/other read bits (created `0600`); ignores symlinks, pipes, and write errors.
- **ID coupling**: every emitted `id` (`<account>/<chat>` or `<account>/<chat>#<msg>`) MUST be accepted by `<tool> open <id>` (`open.Parse`), enforced by `TestOpenTakesEveryIDTheSourcesSay` in each tool. `open.Start` focuses an existing `messages` window via `hyprctl` and launches via `uwsm-app` when available (`not_installed` if absent). Tests replace `Start` (`noApp`; default panics in test binaries). App side: `chat_link` in `app/src/main.rs`, `Ui::show_message` (`SEEK_PAGES`), `Reader::scroll_to`, QA tests `hit-link.jsonl` & `draft-link.jsonl`.

### Drafts (`internal/draft`)
- One draft per saved chat in `drafts.json` under file lock (never inside chat folders).
- `draft send` removes the draft before sending and restores it on failure (at-most-once). `--rev` checks and pops/saves atomically (`Store.SetIf`), failing with `changed` on mismatch; the app always sends by the revision displayed.
- **Point-of-no-return error marks (`mark.go`)**: any failure in `doSend` after the message went out MUST be wrapped in `draft.Sent` (code `sent`, exit 1, draft NOT restored). `draft.Gone` marks a Telegram draft deleted/sent on another device (`not_found`). Both cross sync IPC via `draft` beside `error`.
- `wacli` and `sigcli` drafts are local. `tgcli` text drafts sync with Telegram (`messages.saveDraft`, `UpdateDraftMessage`, `Reconcile` in `internal/tgarchiver/drafts.go`); `draft list`/`show` stay offline; `draft send` checks live state (`draftIsCurrent` in `cmd/tgcli/draft.go`). File drafts are always local.

### Screener (`internal/screen`)
- Hides only: waiting/refused chats save normally and are excluded from unread counts and the bar. Never screens history, backfill, or link-time transfers. Viewing a waiting chat in `messages` never triggers `mark-read`.

### UI, Bar Widget & Media Safety
- **Plain text only**: every label in `app/src/ui/` and every `Text` in `plugin/*.qml` showing third-party names/messages must be plain text (`Text.PlainText`); chat names/messages never enter shell commands.
- **Bar status contract (`internal/bar`)**: widget and tools update independently; only add fields, treat missing fields as empty. `bar.Newest` refreshes previews every 30s so disappeared messages drop promptly. Screener chats carry no message preview in the line or card. `plugin/open.sh` percent-encodes `messages:chat/…`. `Install Messages…` opens only the fixed README `#install` URL via `xdg-open` (never runs installers).
- **Audio/video (`Recording` in `app/src/ui/reader.rs`)**: lazy `gtk::MediaFile` played via GStreamer plugins (packaged in `depends`, never linked); muted under `qa` feature so checks make no sound.
- **Shortcuts**: `app/src/ui/shortcuts.rs` asserts row-for-row parity with the Keys table in `docs/app.md`.

### Packaging & `tgcli` Built-In App Key
- `packaging/PKGBUILD` lists `pkgname=(wacli tgcli sigcli messages)` and `_apps=(messages)`; `install.sh` (`APPS`/`PACKAGES`), `bin/*`, and tests parse those exact single-line arrays. All 6 version spots (`cmd/{wacli,tgcli}/main.go`, `sigcli/cmd/sigcli/main.go`, `app/Cargo.{toml,lock}`, `packaging/PKGBUILD`) must match (`make packaging` checks).
- `bin/tgcli-builtin-key` writes git-ignored `cmd/tgcli/zz_builtin_key.go` only during `_build_tgcli` with an isolated temporary `GOCACHE`; `TGCLI_API_ID`/`TGCLI_API_HASH` come from env only (tags only in `packages.yml`), never CLI flags or logs (`make packaging` greps). `bin/tgcli-key-source` verifies offline (`tgcli-app-key.txt`); `bin/release` requires `built in`.
- `bin/arch-run` verifies bootstrap tarballs with `bin/verify-bootstrap` against `packaging/keys/` and mounts source read-only except `target/package-cache/<arch>` (all caches live under it; tag builds disable CI cache).

## Content the sender made disappear (all three tools)

Owner decision (2026-11-28), non-negotiable across all tools:
- **View-once media is never downloaded or saved** in any tool; keep only the messenger's native placeholder line.
- **Disappearing (timed) messages stay only while alive** on user devices, then are removed completely (media included). `wacli` sweeps at local expiry (WhatsApp sends no expiry event); `tgcli` removes on delete event, timer expiry, or post-gap recheck.
- **`sigcli` stores neither**, matching libsignal's `BackupJsonExporter` policy.
- **Deleted-for-everyone** matches native export: WhatsApp keeps `"This message was deleted"`, Telegram removes the entry, Signal keeps contentless `remoteDeletedMessage` without revisions/media.
- Keeps tools within platform terms and consistent for agents: every bundled `SKILL.md` states that absence never proves nothing was sent. No retroactive cleanup for pre-rule data.

## Deleting a chat and reporting spam

Owner decision (2026-12-09):
- **`delete-chat` deletes everywhere**: deletes on the messenger for all devices (leaving groups first), then removes local folder/frames/files/index/Screener/draft/unread/pending media and emits `watch.Gone`. No undo; app confirms first; self-chats (Saved Messages, Note to Self, own number) are refused.
- **Remote deletes mirror locally**: WhatsApp live `deleteChat` up to its timestamp (never history replay at link time, never Clear chat); Telegram when delete events leave a chat empty and dialog is gone, or user left a group/channel; Signal `DeleteForMe` (up to newest named messages) and message requests answered with delete / block+delete / report spam.
- **`report-spam`**: reports where supported, blocks 1:1 chats, and deletes as above. Telegram reports via `messages.reportSpam`/`account.reportPeer`; `sigcli` reports up to 3 cached server tokens (stored in `.sigcli/report-tokens.json`, never `main.jsonl`); WhatsApp never reports (`reported: false`, whatsmeow lacks it; hand-crafted reports risk bans).
- Both are `cli.ChatCommand` IPC commands (`--chat`, `--account`), outputting `{"chat","deleted","left"}` / `{"chat","reported","blocked","deleted","left"}` (`cli.SpamText` on TTY) and writing nothing to `GHOST_SOURCES`. Update all 3 tools, `app/src/tools.rs`, and `app/dev/fake-tool` together.

## Reactions

Owner decision (2026-12-12):
- **`react` in all three tools and the app**: `--chat`, `--id`, and `--emoji` (one emoji, checked by `cli.Emoji`) or `--remove`; `{"chat","id","emoji"}`. A `cli.ReactCommand` forwarded over sync IPC, writing nothing to `GHOST_SOURCES`.
- **Shown for Telegram and Signal**: `messages`/`watch` carry `reactions` (`[{emoji,count,from,mine}]`), and each change emits a `react` frame (`<id>:react-<ms>`, the full list) that `watch` passes without `--include-mine`. Telegram's `result.json` keeps `recent` as Telegram Desktop does; Signal keeps `main.jsonl` `reactions`.
- **WhatsApp is send-only**: no reaction is stored, not even yours, and no side file is added, so `_chat.txt` stays byte-compatible. The app confirms a WhatsApp reaction with a toast instead.
- **Quoted replies across all three tools**: `wacli`, `tgcli`, and `sigcli` all support `--reply-to <msg-id>` on `send text`, `send file`, `draft create`, `draft edit` (`""` clears), and `reply_to:` in `send draft <path.md>`. `tgcli` saves `reply_to_message_id` in `result.json` (and syncs draft `ReplyTo` with Telegram cloud drafts), `sigcli` saves `quote` in `main.jsonl` (libsignal-validated), and both expose `quote` (`watch.Quote`) in `messages`/`watch` rendered as clickable quote headers in the Messages app. `wacli` is send-only (built from `c.RowEntry(id)` without modifying `_chat.txt` or `.wacli/index/*.tsv`; `wa.WithQuote` composes with `wa.WithTimer`), and the Messages app confirms with a `"Sent as reply"` toast.

## Build, Test, and Development Commands

- `make build`: `dist/wacli` (cgo) and `dist/tgcli` (`CGO_ENABLED=0`). Stop `wacli-sync` before running `dist/wacli` against live state.
- `make test`: `go test -race ./...`, wacli no-cgo error check, `packaging/repo/test_builtin_key.sh`.
- `make lint`: `gofmt`, `go vet`, `go mod tidy -diff`, `deadcode` (prod + test), `govulncheck`.
- `make packaging`: stubbed installer, release, auto-release, PKGBUILD, and link-check tests (needs `cc`, `readelf`).
- `make check`: `lint` + `test` + `packaging` + `build` (no Rust; required before commit).
- `make sigcli` / `make sigcli-check`: builds/checks nested `sigcli/` module (needs Rust + cached `libsignal_ffi.a`).
- `make texts` / `make texts-check`: builds/checks nested `texts/` module (pure Go).
- `make app` / `make app-check`: builds/checks `app/` (`rustfmt`, `clippy`, unit tests, headless `dev/qa.sh` via `gtk4-broadwayd` + GStreamer). Run after touching `app/` or any shared CLI output.
- `make widget`: `scripts/bar-widget.sh` (needs `quickshell`, `qmllint`, `jq`; also tests on live Omarchy shell at `OMARCHY_SHELL_DIR` if present). Run after touching `plugin/`, `manifest.json`, or `internal/bar`.
- `make release-check`: `check` + `sigcli-check` + `texts-check` + `app-check` + `widget`.
- `WACLI_REFERENCE_EXPORT=<unzipped iPhone export> [WACLI_DATE_FORMAT=<its Go layout>] go test -run Reference ./internal/archive`: golden check against a real export, including stamps written from each message's time.

## Releases

Full process in `docs/releasing.md`. Summary: bump all 6 version spots + `CHANGELOG.md`, pass `make release-check`, tag `vX.Y.Z` and push, create a **draft** GitHub release, run `bin/release X.Y.Z`. Signing key stays only in the maintainer's local keyring (never CI). Do not run release scripts unless asked.

`bin/auto-release` (local daily timer `contrib/systemd/messages-auto-release*`, unpackaged) automates upstream protocol bumps (`whatsmeow`, `gotd/td`, `mautrix-signal`/`libsignal`, reachable security fixes) only when `main` equals the latest published release. **Security boundary**: never compile, test, or run new upstream versions locally; apply updates with download/rewrite commands only, validate all upstream strings strictly, parse `sigcli/PINS` and state files as data (never `source`/`eval`), and let GitHub Actions verify the `auto-release/<version>` branch before fast-forwarding `main`. Tests: `packaging/repo/test_auto_release.py`.

Local Arch build: `bin/build-package "$(uname -m)"` or clean chroot `sudo bin/arch-run bin/build-package "$(uname -m)" /output`.

## Style, Testing, and Commits

- Standard `gofmt`; short early-return functions; explicit errors, no panics; minimal dependencies (cgo only for sqlite3 and libsignal).
- Every bug fix ships with a regression test. Drive archivers with fake events/clients only; never connect to real messengers or run `draft send` against real accounts in tests. Never commit real chat content (fictional names only).
- Conventional Commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `ci:`), imperative summary.
- Subtractive UI and clean copy across `app/`, `plugin/`, CLI output, and docs: cut redundant labels, duplicate links/CTAs, and restating captions, and keep prose `slop-detector` clean.
- Commit finished work straight to `main`, push, and watch all triggered GitHub Actions runs green (`gh run watch`); note if locally installed `wacli`/`tgcli`/`sigcli`/`messages` binaries or sync services are behind `HEAD` without restarting live services unexpectedly.
