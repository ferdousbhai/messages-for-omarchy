# Repository Guidelines

## Project Structure
- `cmd/wacli/`: CLI (auth, sync, backfill, refetch, import, chats, send, watch, doctor, logout, skill) and the IPC that lets `send`/`backfill`/`refetch`/`import` run inside a running `sync --follow` and `watch` stream from it.
- `internal/archive/`: the data. Chat folders shaped like iPhone exports (`_chat.txt` + media), the iOS line format (render/parse), per-chat ID index, holds/flushes, repair, import merge. No whatsmeow dependency.
- `internal/archiver/`: whatsmeow events → archive entries: history sync, live messages, edits/deletes, system lines, names and mentions, media download/retry queue, backfill paging, name refresh, status.json.
- `internal/wa/`: whatsmeow client wrapper and message parsing (only what the archiver and send use).
- `skills/wacli/SKILL.md`: the agent skill, embedded in the binary (`skills/embed.go`) and installed by `wacli skill install`. Update it whenever commands or the folder format change.
- `packaging/PKGBUILD`: the Arch package (`/usr/bin/wacli`, the `wacli-sync` user unit from `contrib/systemd/`; never enabled by the package). `packaging/repo/`: the signed-repo `install.sh` (its `add_signed_repo` is shared byte-for-byte with the owner's other products and hash-pinned in `add_signed_repo.sha256`) and its tests.
- `bin/build-package <arch>`: native, unsigned package build from committed HEAD; `bin/arch-run` wraps it in a disposable Arch chroot (CI, `.github/workflows/packages.yml`); `bin/release <version>`: maintainer-only signing and publishing; `bin/verify-release` (also `.github/workflows/verify-release.yml`).
- `internal/accounts/`: the linked accounts (`<store>/accounts.json`), finding renamed account folders, `--account` selection, migrating the single-account layout, settling a new link's session. No whatsmeow dependency.
- `manifest.json`, `plugin/`: the Omarchy bar widget (Messages, id `ferdousbhai.messages`: one widget for every messenger; each tool writes its own `<messenger>.json` beside the others), installed apart from the package (`omarchy plugin add <this repository>`, which clones it whole; the manifest must stay at the root for the plugin marketplace). It only reads the line `sync --follow` writes to `$XDG_RUNTIME_DIR/messages/whatsapp.json` (`internal/bar`, which every messenger's tool uses; unread chats come from `internal/archiver/unread.go`). The widget and the package update separately, so fields are only ever added to that line, and the widget treats a missing one as empty. `plugin/setup.sh` is what a click runs when nothing is saving.
- `cmd/tgcli/`: wacli's sibling for Telegram (auth, sync, backfill, chats, send, watch, doctor, logout, skill): chats as Telegram-Desktop-export folders in `~/Telegram/<account>/<chat>/result.json`. Spec and commands: `docs/telegram.md`. The app key is looked up in `apikey.go` (environment, files, built in by `-ldflags`); its hash is never printed (a test checks).
- `internal/tg/`: the Telegram connection (gotd/td) behind plain Go types. `internal/tgexport/`: the chat folders in Telegram Desktop's JSON export format. `internal/tgarchiver/`: tg events and pages → tgexport writes (media queue, history paging, unread, status.json); no gotd imports. `internal/tgaccounts/`: tgcli's accounts (`internal/accounts`' sibling, keyed by user id). Tests never connect: fake connections only.
- `skills/tgcli/SKILL.md`: tgcli's agent skill (`skills.Tgcli`, `TgcliRevision`); it must keep its "Limits" section (a test checks). `contrib/systemd/tgcli-sync.service`: its unit.
- Shared by the tools: `internal/cli/` (env, Ctrl+C, printing errors once), `internal/skill/` (the skill installer), `internal/watch/` (the `watch` stream: hub, frames, client), `internal/delegate/` (socket transport and the request/serve plumbing), `internal/qr/`, `internal/bar/`, `internal/lock/` (the store LOCK, and whether a sync is running).
- `internal/config/`: store-dir resolution. `internal/lock/`: the store LOCK. `internal/delegate/`: socket transport for IPC. `internal/out/`, `internal/fsutil/`, `internal/sqliteutil/`: helpers.

## Key Architectural Facts
- **The folders are the data.** `~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt` must stay byte-compatible with an iPhone export; `internal/archive/testdata` and `WACLI_REFERENCE_EXPORT` (a real export, never committed) check that. Never add markers or IDs to `_chat.txt`.
- **Accounts**: each linked WhatsApp account is complete on its own in `<dir>/<account>/` (its number, `+15551234567`, until the owner renames it; `.wacli/account` holds its JID so a rename is found) with a session in `<store>/<number>/session.db`; `<store>/accounts.json` maps them (`internal/accounts`). One `sync --follow` serves all accounts over one socket. The single-account layout is migrated by renames recorded first, resumable (`internal/accounts/migrate.go`).
- **Bookkeeping lives in `<dir>/<account>/.wacli/`**: `chats.json`, `index/<jid>.tsv` (row i ↔ entry i), `pending-media.json`, `refetched.json`, `date-format` (the layout its lines use; it wins over the flag), `status.json`. `session.db` (whatsmeow, one per account) is the only database.
- **Writes**: in-memory entries are authoritative. Newest message = two appends; anything else, or any failure, rewrites both files from memory (temp file + rename). History chunks `Hold` the chats they touch; other writers `Flush` before acknowledging.
- **Times** use the computer's time zone at write time. Don't pin a zone.
- **Backfill** follows the phone's page order (last message of each page), not timestamps.
- Spec: `docs/folders.md`; commands: `docs/commands.md`.

## Build, Test, and Development Commands
- `make build` → `dist/wacli`. To try a development build, stop the service (`systemctl --user stop wacli-sync`) and run `dist/wacli` yourself (e.g. `dist/wacli sync --follow`); the service always runs the packaged `/usr/bin/wacli`.
- `make test`: `go test -race ./...` and the cgo-required check.
- `make lint`: gofmt, `go vet`, deadcode (production and tests), govulncheck.
- `make widget`: lints the bar widget and runs it headless against lines as the sync writes them (`scripts/bar-widget.sh`; needs quickshell, qmllint and jq, so it is not part of `make check`). Run it after touching `plugin/`, `manifest.json` or `internal/bar`.
- `make packaging`: installer, release and package-build script tests (stubbed pacman/gpg/gh; no system changes).
- `make check`: lint + test + packaging + build. Must pass before every commit; CI runs it.
- `WACLI_REFERENCE_EXPORT=<unzipped iPhone export> go test -run Reference ./internal/archive` checks the format against a real export.

## Releases
- Bump `const version` in `cmd/wacli/main.go` and `pkgver` in the PKGBUILD together (`make packaging` checks), add a CHANGELOG entry, tag `vX.Y.Z` and push it (CI builds both architectures), draft the GitHub release, then `bin/release X.Y.Z`. The signing key lives only in the maintainer's keyring, never CI. Don't run release scripts unless asked.
- Local package build on Arch: `bin/build-package "$(uname -m)"` (needs `go` from pacman); in a clean chroot: `sudo bin/arch-run bin/build-package "$(uname -m)" /output`.

## Coding Style
- Standard `gofmt`. Short, early-return functions; explicit errors, no panics.
- Structured data to stdout (`--json` / tables); progress and errors to stderr.
- Keep the dependency tree minimal; cgo only for sqlite3.

## Testing Guidelines
- Every bug fix ships with a regression test.
- Archiver tests drive `handle` with fake whatsmeow events (`archiver_test.go`); never hit real WhatsApp in tests.
- Never commit real chat content; tests and docs use fictional names.

## Commit Guidelines
- Conventional Commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `ci:`), imperative summary, focused commits.
