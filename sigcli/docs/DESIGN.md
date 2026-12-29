# sigcli: build spike and design note (historical)

Historical spike note written 2026-11-28 on aarch64 Arch (Omarchy) before `sigcli` was built. The scratch spike module was deleted on 2026-12-09; what it proved lives in `sigcli/` (`internal/sigjson`, `build-libsignal.sh`). Current spec: [`docs/signal.md`](../../docs/signal.md) (authoritative wherever this note differs).

## Upstream commits analyzed (2026-11-28)

| Source | Commit | Date |
|---|---|---|
| `mautrix/signal` (`go.mau.fi/mautrix-signal`) | `febc9a661a626a98cfcb4c76171cbd1e4830a7bf` (post-v0.2611.0) | 2026-11-27 |
| `signalapp/libsignal` (`pkg/libsignalgo/libsignal`) | `904c8dc8216073b078a5f2f5090e3da8382e6a92` (v0.106.1) | 2026-10-27 |
| `signalapp/Signal-Desktop` | `01e59719454fec204b3f7902fb663d68419848c9` (8.39.0-alpha.1) | 2026-11-19 |
| `signalapp/Signal-iOS` | `45372289a9387cd4271a2f7a47dba8ba92951e41` | 2026-11-18 |
| `signalapp/Signal-Android` (`LocalArchiver.kt`) | `main` on 2026-11-28 | 2026-11-28 |

No real Signal account was linked or contacted during the spike.

## Findings that shaped `sigcli`

1. **libsignal renders the JSON, not Signal Desktop.** Desktop, iOS, and Android all call Rust `BackupJsonExporter` (`rust/message-backup/src/json/exporter.rs`), already compiled into `libsignal_ffi.a`. Wrapping its five C FFI functions (`signal_backup_json_exporter_{new,get_initial_chunk,export_frames,finish,destroy}`) reproduces `canonical-backup.takeout-export.expected.jsonl` byte-for-byte (~470k frames/s rendered, ~115k lines/s parsed via `protojson`).
2. **libsignal enforces the export policy.** `BackupJsonExporter` drops any `ChatItem` (and revisions) with `expiresInMs` set and strips `ViewOnceMessage` attachments. `sigcli` inherits Signal's exact exclusion rule rather than reimplementing it.
3. **Plaintext exports are write-only.** No Signal app imports `main.jsonl`. The formal contract is libsignal's `Purpose::TakeoutExport` validator, also in `libsignal_ffi.a`.
4. **Late recipients/chats are legal; duplicates are not.** `Backups.proto` allows emitting new recipients and chats immediately before their first referencing `ChatItem` (Desktop does this), but a second frame with the same recipient/chat ID or `AccountData` fails validation. Updating an existing frame requires rewriting it in place rather than appending superseding copies.
5. **signalmeow lacks live message -> backup frame conversion** and its link-time backup importer drops non-message frames (`AccountData`, `ChatFolder`, sticker packs, `UpdateMessage`, `AdHocCall`, `NotificationProfile`). `sigcli` therefore implements its own `DataMessage` -> `ChatItem` converter (`internal/sigarchiver`) and transfer archive reader (`internal/sig/transfer.go`: `WaitForTransfer` + HMAC/AES-CBC/gzip/varint stream).
6. **Generate Go proto types from libsignal's `backup.proto`, not signalmeow's.** signalmeow's bundled `backuppb` lags libsignal (e.g. `stickerPack` vs `installedStickerPack`, missing `hiddenStickerPack`/`favoriteStickerList`), which breaks `protojson` round-trips.

## Architectural decisions adopted

- **Nested Go module (`sigcli/`, AGPL-3.0)**: isolates the AGPL license boundary, keeps root `make check` free of Rust/2.5 min libsignal builds, and isolates signalmeow's pre-release dependencies while importing shared MIT `internal/` packages via `replace => ../`.
- **Build `libsignal_ffi.a` from pinned commit**: upstream's prebuilt Alpine artifacts are unversioned and unsigned; building from source (`~2.5 min`, `~226 MB` `.a`, `~46-49 MB` stripped binary) pins exact versions (`signal_ffi_version_X_Y_Z()` enforces link-time match). Binary bytes vary by build path in debug info, so pin by source commit, not `.a` hash. Dynamic deps: `glibc`, `libgcc`, `libstdc++`, `zlib`.
- **Per-account `session.db`**: SQLite with `_foreign_keys=on&_journal_mode=WAL` and `SetMaxOpenConns(1)`; matches `wacli`/`tgcli` store layout and keeps `logout` isolated. signalmeow's event buffer holds decrypted plaintext until the handler returns `true`, giving crash-safe delivery before server ack.
- **Append + queued reflink/copy rename fold**: new messages/recipients/chats append directly + `fsync`; edits/reactions/deletes/read flags durably queue in `.sigcli/pending.jsonl` and fold from the earliest affected line via `FICLONE` reflink (or copy) + atomic `rename`. Head-frame updates batch on a 15-minute cadence. Preserves strict atomic validity over in-place tail rewrites.
- **Native secrets policy**: write real `mediaRootBackupKey` (as official apps do; group and profile keys are already in the format) and lock folders to `0700` / files `0600`.
- **Scope boundaries**: write outgoing `sendStatus` at send time (skip per-receipt rewrites); attachments from history transfers are limited to the ~45-day transit CDN window (signalmeow lacks backup-tier media download and `AttachmentBackfillRequest`).

## Upstream traps discovered

- `signalmeow.Client.IsConnected()` panics on nil `AuthedWS` if called before `StartReceiveLoops`.
- Additional cgo packages calling `libsignal_ffi.a` (like `internal/sigjson`) must declare their own `#cgo LDFLAGS: -lsignal_ffi -ldl -lm -lz -lstdc++`.
- `RUSTUP_TOOLCHAIN=stable` prevents rustup from downloading libsignal's `rust-toolchain` version when a newer toolchain is installed.
- Signal's provisioning socket closes after 60s, requiring a ~45s QR redraw loop; linking must pass `allowBackup=true` (`capabilities=backup5,nopni2`) or the phone never offers "Transfer message history".
- Sending without the chat's current `ExpireTimer`/`ExpireTimerVersion` breaks disappearing messages for both sides; `sigcli` therefore refuses unknown-timer sends.
- HTTP 499 ("client too old") is surfaced only on group calls in signalmeow (generic error on websocket), and HTTP 422 on pre-key upload triggers key clearing; `sigcli` handles both by halting with exit status `4`.
