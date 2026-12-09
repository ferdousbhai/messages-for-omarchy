# sigcli: build spike and design note

This is history: the note written before sigcli was, kept as it was. The
scratch module it calls "beside this file" was deleted on 2026-12-09; what it
proved is in `sigcli/` now (`internal/sigjson`, `build-libsignal.sh`). Where
this note and [`docs/signal.md`](../../docs/signal.md) differ, `docs/signal.md`
is right.

Written 2026-11-28 on aarch64 Arch (Omarchy). Everything here was read or run
at these commits:

| Source | Commit | Date |
|---|---|---|
| mautrix/signal (`go.mau.fi/mautrix-signal`) | `febc9a661a626a98cfcb4c76171cbd1e4830a7bf` (after v0.2611.0) | 2026-11-27 |
| signalapp/libsignal (its submodule `pkg/libsignalgo/libsignal`) | `904c8dc8216073b078a5f2f5090e3da8382e6a92` = v0.106.1 | 2026-10-27 |
| signalapp/Signal-Desktop | `01e59719454fec204b3f7902fb663d68419848c9` (8.39.0-alpha.1) | 2026-11-19 |
| signalapp/Signal-iOS | `45372289a9387cd4271a2f7a47dba8ba92951e41` | 2026-11-18 |
| signalapp/Signal-Android `LocalArchiver.kt` | `main` on 2026-11-28 | |

Nothing was linked, no Signal server was contacted with credentials, and no
Signal data on this machine was read. The wacli repository was only read.

The scratch module beside this file is the proof: `cmd/spike` (links
signalmeow + libsignal, runs offline), `jsonexport/` (a cgo wrapper for
libsignal's own JSON exporter, with tests), `build-libsignal.sh`, `Makefile`.

## Summary of what changed my mind while doing this

1. **The JSON lines are not written by Signal Desktop's TypeScript. They are
   written by libsignal** (`BackupJsonExporter`, Rust,
   `rust/message-backup/src/json/exporter.rs`), which Desktop, Android and iOS
   all call. That exporter is in `libsignal_ffi.a`, the library sigcli links
   anyway. sigcli should call it instead of re-implementing the JSON mapping.
   Proven here: `jsonexport` reproduces libsignal's own expected output
   (`canonical-backup.takeout-export.expected.jsonl`) byte for byte.
2. **The same exporter enforces the export policy**: it drops any chat item
   with `expiresInMs` set (and such revisions) and removes the attachment of a
   view-once message. sigcli gets the "never store disappearing or view-once"
   rule from Signal's code, for history and live messages alike.
3. **The plaintext export is export-only** in all three apps. No app reads
   `main.jsonl` back. The only formal reader is libsignal's validator
   (`Purpose::TakeoutExport`), also in the static library.
4. **The format allows recipients and chats to appear late.** `Backups.proto`
   says so, and Desktop itself emits recipients between chat items. But a
   second frame for the same recipient or chat is an error, so changes to an
   existing frame must rewrite it in place; "append a newer copy" is invalid.
5. **signalmeow has no message → backup-frame conversion** (the bridge has the
   reverse). Converting live `DataMessage`s into `ChatItem` frames is the
   largest piece of new code.
6. **signalmeow's link-time backup path throws away frames** sigcli needs
   (account data, chat folders, sticker packs, update messages). sigcli needs
   its own ~200-line reader for the transfer archive.

---

## A. The build

### Result

It builds and runs on this machine with what was already installed. Nothing
was installed system-wide, and no Rust toolchain was downloaded.

```
$ ./spike /tmp/x.db
libsignal: v0.106.1 | user agent: signalmeow/0.1.0 libsignal/v0.106.1 go/1.27.1
identity key pair generated, public key 33 bytes
signalmeow client built for a made-up account: logged in=true (events seen: 0)
{"version":"1","backupTimeMs":"1764300000000","mediaRootBackupKey":"AAAA…AAA="}
{"recipient":{"id":"1","self":{}}}
```

The program generates an identity key pair through cgo, creates signalmeow's
schema in a SQLite file through go-sqlite3, stores a made-up
device, builds a `signalmeow.Client` on it, and renders a frame with
libsignal's JSON exporter. `go test -race ./...` passes (3 tests).

| | Size |
|---|---|
| `libsignal_ffi.a` (aarch64, release, with debug information) | 225.8 MB |
| `spike`, plain `go build` | 85.2 MB |
| `spike`, `-trimpath -ldflags="-s -w"` | 45.9 MB |
| `spike`, the PKGBUILD's flags (`-buildmode=pie -trimpath -ldflags=-linkmode=external`), then `strip` | 48.8 MB (unstripped 88.0 MB) |
| for scale: today's `wacli` binary, unstripped | 24.9 MB |

The binary links dynamically only to glibc, libm, libz, libstdc++, libgcc_s.
So the package's `depends` become `glibc gcc-libs zlib`.

Times on this machine (10 cores): `cargo build` of libsignal-ffi **about 2.5
minutes** (332 crates; run twice: 2 min 26 s, then 2 min 37 s through
`build-libsignal.sh` from a fresh clone), `go build` 11 s plain and 31 s with
the PKGBUILD's external-link PIE flags (Go's module and build caches were
partly warm). The Rust build writes about 2 GB of intermediate files. The two
library builds were not bit-identical (225,833,658 and 225,848,510 bytes; the
build directory's path is in the debug information), so pin by source commit,
not by a hash of the library.

### How `libsignal_ffi.a` is obtained

- Module path: `go.mau.fi/mautrix-signal` (its `go.mod`). The packages are
  `go.mau.fi/mautrix-signal/pkg/signalmeow` and `.../pkg/libsignalgo`.
  signalmeow does not import the Matrix bridge libraries; the extra modules it
  brings are grpc, `coder/websocket`, zerolog, `go.mau.fi/util`, gjson.
- `pkg/libsignalgo/cflags.go` has `#cgo LDFLAGS: -lsignal_ffi -ldl -lm -lz
  -lstdc++`: the linker must find `libsignal_ffi.a` on `LIBRARY_PATH` (or in
  `/usr/lib`). The header `libsignal-ffi.h` is committed in the package.
- The pinned libsignal is the git submodule `pkg/libsignalgo/libsignal` →
  commit `904c8dc8…` (tag v0.106.1). `pkg/libsignalgo/version.go` calls
  `signal_ffi_version_0_106_1()`, so linking a library of another version
  fails at link time rather than misbehaving.
- Upstream's own build (`build-rust.sh`): `cargo build -p libsignal-ffi
  --profile=release` in the submodule, then copy
  `target/release/libsignal_ffi.a` (`build.sh`). Their Dockerfile installs
  `git make cmake protoc musl-dev g++ clang-dev protobuf-dev` on Alpine.
  `RUSTFLAGS=-Ctarget-feature=-crt-static` in that script is for musl; it
  does nothing on glibc.
- Precompiled libraries exist (`pkg/libsignalgo/README.md`):
  `https://mau.dev/tulir/gomuks-build-docker/-/jobs/artifacts/master/raw/libsignal_ffi.a?job=libsignal%20linux%20amd64`
  (193 MB today) and `…linux%20arm64` (223 MB). They answer 200, but they are
  "latest on master", built on Alpine, unversioned and unsigned. Not suitable
  for a release package. Upstream's CI uses them for tests only.

### Prerequisites (all present here)

| Need | Why | Here | Arch package |
|---|---|---|---|
| Rust ≥ 1.93.1 (workspace `rust-version`; `rust-toolchain` file says 1.98.1) | libsignal | rustup stable 1.99.0 in `~/.cargo/bin` (not on `PATH`) | `rust` (1.99.1) |
| cmake | builds BoringSSL (`boring-sys`) | 4.4.4 | `cmake` |
| clang / libclang | `bindgen` for BoringSSL | 23.1.3 | `clang` |
| protoc | `prost-build`, `protobuf-codegen` | 36.1 | `protobuf` |
| gcc, g++, make | BoringSSL, cgo | 16.1.1 | `base-devel` |
| git | cargo fetches `signalapp/boring` and `SparsePostQuantumRatchet` by tag | yes | `git` |
| Go 1.26+ | | 1.27.1 through mise | `go` (1.27.2) |

Not needed: cbindgen (the header is committed), nasm, a `go` on `PATH` during
the Rust build. `mise` has no Rust installed; the existing rustup was used.
Under rustup, libsignal's `rust-toolchain` file would download Rust 1.98.1;
`RUSTUP_TOOLCHAIN=stable` avoids that. pacman's `rust` ignores the file.

### Exact commands that worked

```bash
# 1. the static library (what build-libsignal.sh does)
git clone https://github.com/mautrix/signal mautrix-signal
cd mautrix-signal && git checkout febc9a661a626a98cfcb4c76171cbd1e4830a7bf
git submodule update --init --depth 1          # libsignal 904c8dc (v0.106.1)
cd pkg/libsignalgo/libsignal
PATH=$HOME/.cargo/bin:$PATH RUSTUP_TOOLCHAIN=stable RUSTC_WRAPPER="" \
  CARGO_TARGET_DIR=<work>/target cargo build --locked -p libsignal-ffi --profile=release
cp <work>/target/release/libsignal_ffi.a signal-spike/lib/aarch64/

# 2. the Go program
cd signal-spike
GOFLAGS=-mod=mod mise x go@1.27.1 -- go get go.mau.fi/mautrix-signal@febc9a661a626a98cfcb4c76171cbd1e4830a7bf
export LIBRARY_PATH=$PWD/lib/aarch64 CGO_ENABLED=1 CGO_CFLAGS=-Wno-error=missing-braces
mise x go@1.27.1 -- go build -o spike ./cmd/spike
mise x go@1.27.1 -- go test -race -count=1 ./...
```

`go get` resolves the commit to
`go.mau.fi/mautrix-signal v0.2611.1-0.20261127142423-febc9a661a62`.
`make lib`, `make build`, `make test` in the spike directory do the same.

### A clean-chroot package build (x86_64 and aarch64)

The static library must be built in the chroot from the pinned commit. The
libsignal commit is a constant that must match signalmeow's submodule; a test
should fail when `libsignalgo.Version` and the PKGBUILD's tag disagree.

```bash
pkgname=sigcli
license=('AGPL-3.0-only')
depends=('glibc' 'gcc-libs' 'zlib')
makedepends=('go' 'git' 'rust' 'cmake' 'clang' 'protobuf')
_libsignal=904c8dc8216073b078a5f2f5090e3da8382e6a92   # v0.106.1
source=(source.tar.gz "libsignal::git+https://github.com/signalapp/libsignal.git#commit=$_libsignal")

prepare() {   # network allowed here
  cd "$srcdir/libsignal" && cargo fetch --locked --target "$(rustc -vV | sed -n 's/host: //p')"
  cd "$(_srcdir)/sigcli" && _goenv && go mod download
}
build() {
  cd "$srcdir/libsignal"
  RUSTC_WRAPPER="" CARGO_TARGET_DIR="$srcdir/target" cargo build --frozen -p libsignal-ffi --profile=release
  cd "$(_srcdir)/sigcli" && _goenv
  LIBRARY_PATH="$srcdir/target/release" go build -o build/sigcli ./cmd/sigcli
}
```

`Cargo.lock` is committed in libsignal and pins every crate, including the two
git dependencies by tag, so `cargo fetch --locked` + `cargo build --frozen` is
repeatable. Keep the existing `options=('!debug' '!lto')`. CI should cache
`libsignal_ffi.a` keyed on architecture + libsignal commit (2.5 minutes saved
per run); the release build does not use the cache.

**Not verified:** the x86_64 build. There is no x86_64 C toolchain or Rust
target here and I installed nothing. Evidence that it works: upstream builds
and publishes linux amd64 libraries and Docker images from this same script.
The first CI run on the x86_64 runner settles it.

### Two traps found while building

- `client.IsConnected()` panics with a nil pointer before
  `StartReceiveLoops` (it dereferences `AuthedWS`). The wrapper must not call
  it on a client that has not connected.
- Another package can declare and call libsignal functions that libsignalgo
  does not wrap (`jsonexport` does), but it must repeat the
  `#cgo LDFLAGS: -lsignal_ffi …` line.

---

## B. signalmeow's API

Paths are under `pkg/` in mautrix/signal at the commit above.

### Linking as a secondary device

`signalmeow/provisioning.go`:

```go
func PerformProvisioning(ctx, deviceStore store.DeviceStore, deviceName string, allowBackup bool) chan ProvisioningResponse
```

- Opens the provisioning websocket, generates a key pair, and sends on the
  channel `StateProvisioningURLReceived` with
  `sgnl://linkdevice?uuid=<address>&pub_key=<base64>&capabilities=backup5,nopni2`
  (line 319). That string is the QR code. With `allowBackup=false` the
  capability is only `nopni2` and the phone does not offer "Transfer message
  history". sigcli passes `true`.
- After the scan the phone sends an encrypted `ProvisionMessage`
  (`provisioning_cipher.go`), holding the ACI/PNI identity keys, number,
  profile key, provisioning code, **account entropy pool**,
  **ephemeralBackupKey** (only when the user chose to transfer history) and
  **mediaRootBackupKey**.
- `finishProvisioning` generates the registration ids, signed pre-key and
  Kyber last-resort key, and calls `PUT /v1/devices/link` (`confirmDevice`),
  then stores the device (`PutDevice`) and sends
  `StateProvisioningDataReceived` with `*store.DeviceData`.
- **Device name on the phone**: the `deviceName` argument, encrypted to the
  account's identity key (`devicename.go` `EncryptDeviceName`) and sent as
  `accountAttributes.name`. The bridge's default is `mautrix-signal`
  (`connector/example-config.yaml`). `Client.UpdateDeviceName` changes it.
- The channel has a 2-minute timeout. The server closes the provisioning
  socket after 60 s; the bridge starts over with a new QR every 45 s, up to 20
  times (`connector/login.go` `qrRefreshInterval`, `maxQRRefreshes`). sigcli
  must do the same loop and redraw the QR.
- Link errors are `DeviceLinkError{StatusCode}`: 409 a capability is missing,
  411 device limit reached, 403 code invalid or used, 429 rate limited
  (`connector/login.go` `wrapProvisioningError`). Worth distinct messages.
- Unlink: `Client.Unlink` (`DELETE /v1/devices/<id>`), then
  `Container.DeleteDevice`.

### Storage

- `signalmeow/store/container.go`: `store.NewStore(db *dbutil.Database, log)`
  then `Upgrade(ctx)`. `dbutil` is `go.mau.fi/util/dbutil`; dialects are
  Postgres and SQLite (upgrade files come in `.postgres.sql` / `.sqlite.sql`
  pairs). The spike uses the repository's own driver:
  `sql.Open("sqlite3", "file:…?_foreign_keys=on&_journal_mode=WAL")` +
  `dbutil.NewWithDB(db, "sqlite3")`, with `SetMaxOpenConns(1)`. Foreign keys
  must be on (the schema relies on cascades).
- Versions: mautrix-signal's `go.mod` wants `mattn/go-sqlite3 v1.14.53` (the
  repository has v1.14.52) and `go.mau.fi/util v0.11.2-0.20261123…` (the
  repository has v0.11.0, through whatsmeow). See D for why sigcli should be
  its own Go module.
- One database can hold several accounts ("a SQL database that can contain
  multiple signalmeow sessions"; every table is keyed by `account_id`), and
  `Container.DeviceByACI` returns one account's `*store.Device`. One database
  per account also works and matches the repository
  (`<store>/<account>/session.db`). **Recommended: one per account**, so
  logout is deleting a folder.
- What it holds: the device row (identity keys, password, **account entropy
  pool**, master key, ephemeral and media-root backup keys, the storage
  service `AccountRecord`), pre-keys, Kyber pre-keys, sessions, identity keys,
  sender keys, profile keys, recipients (names, numbers, profile, blocked),
  group master keys, backup tables (unused by sigcli, see below), and an event
  buffer.
- The **event buffer** stores each decrypted message's plaintext until the
  event handler returns `true` (`receiving.go` `handleDecryptedResult`,
  `store/event_buffer.go`). So a handler that returns `true` only after its
  write is on disk loses nothing in a crash. The server is acknowledged only
  after the handler succeeds.

### Receiving

```go
cli := signalmeow.NewClient(device, log, func(events.SignalEvent) bool)
statusCh, err := cli.StartReceiveLoops(ctx)   // chan SignalConnectionStatus
cli.StopReceiveLoops()
```

Connection status (`receiving.go`): `SignalConnectionEventConnected`,
`…Disconnected` (it reconnects by itself), `…LoggedOut`, `…Error`,
`…FatalError`, `SignalConnectionCleanShutdown`. Logged out is an HTTP 403, or
401 with credentials, when opening the authenticated websocket
(`web/signalwebsocket.go:312`): the connect loop stops for good. The bridge
then calls `ClearKeysAndDisconnect`. This is wacli's "exit 3, link again".
`events.LoggedOut` also arrives from the pre-key loop on a 422.

Events (`signalmeow/events/message.go`):

| Event | Carries | sigcli |
|---|---|---|
| `ChatEvent{Info, Event}` with `*signalpb.DataMessage` | text, `Attachments` (pointers), `Quote`, `Sticker`, `Contact`, `Preview`, `Reaction` (also removal), `Delete` (target timestamp), `ExpireTimer`, `IsViewOnce`, `GroupV2` (also group changes), polls, pins, `Payment`, `GiftBadge`, `GroupCallUpdate` | new item, or a change to an existing one |
| `ChatEvent` with `*signalpb.EditMessage` | `TargetSentTimestamp` + the new `DataMessage` | new revision |
| `ChatEvent` with `*signalpb.TypingMessage` | | ignore |
| `ReadSelf{Timestamp, Messages []*SyncMessage_Read}` | read on another of my devices: `(senderAci, timestamp)` pairs | unread count, `incoming.read` |
| `DeleteForMe` | messages, attachments or whole conversations deleted on my device | remove from the file |
| `ViewOnceOpen` | | nothing stored anyway |
| `MessageRequestResponse` | accept / block / delete | recipient state |
| `Receipt` | delivery / read / viewed for what I sent | see C (send status) |
| `Call` | 1:1 ring / hangup, group call started | call update item (later) |
| `ContactList{Contacts, IsFromDB}` | after a contact sync or a storage sync | recipient frames |
| `ACIFound`, `IdentityChange`, `ProfileKeyChanged` | | recipient frames |
| `DecryptionError` | a message that could not be decrypted (a retry is requested by signalmeow) | log; `doctor` |
| `QueueEmpty` | the server's backlog is drained | "caught up" |
| `PrimaryDeviceSeen` | the phone was active (clears the idle warning) | bar/doctor |
| `LoggedOut{Error}` | | exit 3 |

`MessageInfo`: `Sender` (ACI), `ChatID` (the group id in base64, or the other
party's service id), `GroupRevision`, `ServerTimestamp`, `ServerGUID`.

Messages sent from my other devices arrive as the same `ChatEvent` with
`Info.Sender == my ACI` (`handleSyncMessage`, `SyncMessage_Sent`). A known
gap, marked TODO upstream: the sync message's `expirationStartTimestamp` is
dropped.

Sync messages that signalmeow handles itself: `Keys` (master key),
`FetchLatest` (storage manifest → storage sync), `Contacts`. Others not in the
table are ignored (`// TODO: handle more sync messages`), for example
`Blocked`, `Configuration`, `StickerPackOperation`, `CallLogEvent`.

Contact and group information:

- Storage service (`storageservice.go`): `StorageSync` / `QueueStorageSync`
  read the account's encrypted records: `Contact` (names, nickname, blocked,
  whitelisted, profile key, ACI/PNI/number), `GroupV2` (master keys),
  `Account`. Read-only; signalmeow never writes storage. Needs the master key
  derived from the account entropy pool in the provisioning message. Chat
  folders, sticker packs, story lists and notification profiles are skipped.
- Profiles: `RetrieveProfileByID`, cached 1 hour (`profile.go`).
- Groups: `RetrieveGroupByID(ctx, gid, revision)` fetches and decrypts group
  state; `DecryptGroupChange` for the change attached to a message
  (`groups.go`).

### Attachments

`signalmeow/attachments.go`:

```go
func DownloadAttachmentWithPointer(ctx, a *signalpb.AttachmentPointer, plaintextHash []byte, into *os.File) ([]byte, error)
func DownloadAttachment(ctx, cdnID uint64, cdnKey string, cdnNumber uint32, key, digest []byte, plaintextDigest bool, size uint32, into *os.File) ([]byte, error)
```

Unauthenticated GET from `cdn{,2,3}.signal.org`, MAC check, AES-CBC decrypt,
digest check, padding removed. With `into` it streams to a file; without, it
returns the bytes. `ErrAttachmentNotFound` on 404 (the transit CDN keeps
attachments about 45 days). Sticker data: `sticker.go`
`DownloadStickerPackItem`.

Not implemented upstream:

- **Downloading from the backup media tier.** `msgconv/from-signal.go:618`:
  `// TODO add support for downloading attachments from backup`
  (`ErrBackupNotSupported`). History attachments older than the transit
  window cannot be fetched even when the account has paid backups.
- **Attachment backfill requests.** The device advertises the
  `attachmentBackfill` capability (`provisioning.go:377`), but no code sends
  `SyncMessage.AttachmentBackfillRequest`. This is how Signal Desktop asks
  the phone to re-upload an old attachment; it would be new code in sigcli.

### Link-time history ("link and sync")

`signalmeow/backup.go`, used by `connector/chatsync.go`:

1. **Trigger**: `Store.EphemeralBackupKey != nil`, which is true only when the
   user picked "Transfer message history". The key is saved in the device row
   and cleared after a successful import, so an interrupted import resumes
   after a restart.
2. `cli.WaitForTransfer(ctx)` long-polls
   `GET /v1/devices/transfer_archive?timeout=N` on the authenticated websocket
   for up to 1 hour (5 minutes per request). The answer is
   `{cdn, key}` or `{error: "RELINK_REQUESTED" | "CONTINUE_WITHOUT_UPLOAD"}`.
   The device must be connected (`StartReceiveLoops`) first; the bridge runs
   a storage sync, then this.
3. `cli.FetchAndProcessTransfer(ctx, meta)` downloads the archive from the CDN
   to a temp file, verifies the HMAC over the whole file, then decrypts
   (AES-256-CBC, IV first), gunzips, checks the zero padding, and splits
   varint-length-prefixed protobufs: one `backuppb.BackupInfo` (version must
   be 1; `mediaRootBackupKey` must equal the provisioning one), then
   `backuppb.Frame`s. So yes: **it is a stream of `Backups.proto` frames**, the
   same messages the plaintext export renders. The keys come from the
   ephemeral backup key: `DeriveBackupID(aci)` →
   `MessageBackupKeyFromBackupKeyAndID` → `GetAESKey` / `GetHMACKey`
   (`deriveTransferKeys`; all exported from libsignalgo).
4. **What signalmeow does with the frames is not what sigcli wants**
   (`processFrame`): it keeps only `Recipient`, `Chat` and `ChatItem`, drops
   `UpdateMessage` and `DirectStoryReplyMessage` items, and drops every other
   frame (`AccountData`, `ChatFolder`, sticker packs, `AdHocCall`,
   `NotificationProfile`), writing the rest into `signalmeow_backup_*` tables
   for the bridge's backfill. `aesDecryptStream`, `splitChunksStream` and
   `verifyMACStream` are unexported.
   **sigcli must read the archive itself** (`internal/sig/transfer.go`,
   about 200 lines: `WaitForTransfer` for the metadata, `web.GetAttachment`
   for the download, its own HMAC/CBC/gzip/varint reader) and hand every
   frame to the export unchanged. An upstream change adding a frame callback
   would remove this copy; worth proposing, not worth waiting for.
5. The archive is made with Desktop's `link-and-sync` policy
   (`policy.std.ts`): **all** expiring messages and view-once attachments are
   included. sigcli must not download media for those; the exporter then
   drops them from the file (see C).
6. **Media pointers**: every attachment is a `FilePointer` with
   `locatorInfo { key, size, plaintextHash | encryptedDigest, transitCdnKey,
   transitCdnNumber, transitTierUploadTimestamp, mediaTierCdnNumber }`.
   Attachments still on the transit CDN (about the last 45 days) have
   `transitCdnKey`/`transitCdnNumber` and download with `DownloadAttachment(ctx,
   0, transitCdnKey, transitCdnNumber, key, digestOrPlaintextHash,
   plaintextDigest, size, file)` (`msgconv/from-signal-backup.go:213`). Older
   ones have at most `mediaTierCdnNumber`, which signalmeow cannot fetch.

If the user declines the transfer there are no frames at all, and sigcli must
make the minimum itself: `AccountData`, a `Self` recipient, the "all chats"
`ChatFolder` (the validator requires all three).

### Sending

`signalmeow/sending.go`, mirroring `connector/handlematrix.go`:

```go
ptr, err := cli.UploadAttachment(ctx, body []byte)            // *signalpb.AttachmentPointer; whole file in memory
res := cli.SendMessage(ctx, serviceID, signalmeow.WrapDataMessage(dm))   // SendMessageResult{WasSuccessful, …}
gres, err := cli.SendGroupMessage(ctx, groupID, content)      // *GroupMessageSendResult
```

The caller builds the `signalpb.DataMessage`: `Timestamp` (this is the
message's identity), `Body`, `Attachments` (the pointer plus `ContentType`,
`FileName`, sizes), `ProfileKey`, for a group `GroupV2{MasterKey, Revision}`,
and **`ExpireTimer`/`ExpireTimerVersion` equal to the chat's current timer**.
A sender that leaves the timer out breaks disappearing messages for the chat.
signalmeow sends the copy to my other devices itself (`sendSyncCopy`), fetches
pre-keys, handles 409/410/428, sender keys and sealed sender. It emits no
event for what it sends: sigcli writes its own sent message to the export.

### Several accounts in one process

Yes. The bridge runs one `signalmeow.Client` per login in one process. Shared
process-wide state is only `web.SignalHTTPClient`, `web.UserAgent` and the
libsignal log hook (`misc.go` `SetLogger`).

### What a standalone tool must do that the bridge does

| Duty | Where | sigcli |
|---|---|---|
| Pre-key refresh | `keys.go` `keyCheckLoop`, started by `StartReceiveLoops`: at once, then every 36–60 h | automatic |
| Capabilities | `RegisterCapabilities` on connect | automatic |
| Sender certificate | fetched on demand, refetched within a day of expiry (`sending.go` `senderCertificate`) | automatic |
| Delivery receipts | sent after the handler returns `true` | automatic |
| Retry receipts | `retry.go`; the send cache (2048 messages) is memory only | automatic |
| Websocket keepalive, reconnect with backoff | `web/signalwebsocket.go` (ping 30 s) | automatic |
| Master key request | `SendStorageMasterKeyRequest` on connect when missing | automatic |
| QR refresh loop | `connector/login.go` | **replicate** |
| After link: storage sync, then wait for and import the archive | `connector/client.go` `tryConnect`, `chatsync.go` | **replicate** |
| Storage sync on `FetchLatest`, contact sync at most every 3 days (`SyncContactsOnConnect`) | `connector.go` | set the flag; turn `ContactList` into frames |
| Profile refresh for message senders | `handlesignal.go` `queueProfileRefresh` | **replicate** (names) |
| Logged-out handling: `ClearKeysAndDisconnect`, tell the user | `connector/client.go` `bridgeStateLoop` | **replicate** → exit 3 |
| Reconnect retry when the first connect fails (2, 4, … 150 s) | `tryConnect` | **replicate** |
| Phone idle warning | `X-Signal-Alert: idle-primary-device` → `AuthedWS.PrimaryDeviceIdle()`, `events.PrimaryDeviceSeen` | show in `doctor` and the bar |
| Staying linked | Signal unlinks a device that has not connected for a long time. A running `sync --follow` holds the authenticated websocket open, which is what counts. | service running; `doctor` warns when the last connection is old |

**Version and expiry.** `web/web.go:42`:
`UserAgent = "signalmeow/0.1.0 libsignal/<libsignalgo.Version> go/<version>"`,
`X-Signal-Agent: MAU`. The `signalmeow/0.1.0` part has never changed; there is
no build-expiry timer as in the official apps. Signal's "client too old"
answer (HTTP 499) is recognised only in group requests (`groups.go:1543`
`DeprecatedVersionError`); on the websocket it surfaces as a generic
connection error. What moves is libsignal: upstream bumped it on 2026-08-28,
09-14, 10-01, 10-08 and 11-02, about every two to four weeks, and tags a
bridge release monthly (v0.2607.0 … v0.2611.0). So:

- sigcli needs a routine dependency bump (monthly, with the libsignal commit
  in the PKGBUILD moving with it) and a test that the two agree.
- `sync --follow` should treat 499 / repeated `FatalError` as wacli's exit 4
  ("outdated; update sigcli") so the service stops restarting.
- `web.UserAgent` is a variable. Whether to leave it as upstream's (blends in
  with every bridge) or add `sigcli/<version>` is the owner's call; I would
  leave it.

---

## C. The native export format

### Layout

Desktop `ts/services/backups/index.preload.ts` `exportPlaintext`, iOS
`PlaintextTakeoutManager.swift`, Android `LocalArchiver.kt` `exportPlaintext`
all write:

```
signal-export-YYYY-MM-DD-HH-MM-SS/      UTC time of the export (Desktop, iOS)
  main.jsonl
  metadata.json
  files/<first two hex characters>/<plaintext hash in hex>[.<extension>]
```

`files/` exists only when the user chose to include media.

sigcli: `~/Signal/<account>/main.jsonl`, `metadata.json`, `files/…`, plus
`.sigcli/` for bookkeeping (as `.wacli/`, `.tgcli/`).

### metadata.json

Desktop: `JSON.stringify({version: LOCAL_BACKUP_VERSION})` with
`LOCAL_BACKUP_VERSION = 1` (`constants.std.ts`): the 13 bytes `{"version":1}`,
no newline. iOS encodes `Metadata(version: 1)`: the same. Android writes
`Metadata(version, backupId = <encrypted backup id>).toJson()`, so it has a
second key; I did not chase its exact spelling. sigcli writes `{"version":1}`.

### main.jsonl: who writes each line

`ts/services/backups/encoding.node.ts` `toJSONIterable`:

```ts
const { exporter, chunk } = BackupJsonExporter.start(Backups.BackupInfo.encode(info), { validate: false });
yield `${chunk}\n`;                                   // line 1: BackupInfo
for (item of frames) for (r of exporter.exportFrames(delimited(Frame.encode({item}))))
  if (r.line) yield `${r.line}\n`;                    // one line per frame
```

`BackupJsonExporter` is libsignal
(`rust/message-backup/src/json/exporter.rs`). For each frame it:

1. parses the binary `Frame`;
2. **sanitizes**: a `ChatItem` with `expiresInMs` set produces **no line**;
   revisions with `expiresInMs` are removed; a `ViewOnceMessage` loses its
   `attachment`;
3. renders with `serde_json::to_string` over pbjson-generated types
   (`backup.rs` `frame_to_json_string`).

The mapping is the standard protobuf JSON mapping as pbjson does it:

| Aspect | Encoding |
|---|---|
| Lines | compact (no spaces), one object per line, `\n` after every line including the last |
| Top level | `{"<oneof member>":{…}}`: `account`, `recipient`, `chat`, `chatItem`, `installedStickerPack`, `adHocCall`, `notificationProfile`, `chatFolder`, `hiddenStickerPack`, `favoriteStickerList`. Line 1 is the bare `BackupInfo` object. An empty frame is `{}` |
| Key names | lowerCamelCase, as in the `.proto` |
| Key order | field order of the `.proto` (not alphabetical) |
| 64-bit integers | decimal strings: `"dateSent":"1764300000001"`, `"id":"10"` |
| 32-bit integers, floats | numbers: `"universalExpireTimerSeconds":3600` |
| `bytes` | standard base64 with padding |
| Enums | the value's name: `"restrictions":"NONE"`. An unknown number makes the frame fail to render: no line |
| Oneofs | the chosen member appears as a normal key (`"incoming":{…}`, `"standardMessage":{…}`); no wrapper |
| Absent / default | plain proto3 fields at their default (0, false, "", empty list) are omitted. Fields with presence (`optional`, messages, oneof members) are written when set, even when the value is the default: `"reactionNotifications":false`, `"self":{}` |
| Strings | UTF-8 as is (emoji not escaped); only `"`, `\` and control characters are escaped |
| Unknown fields | silently dropped |

**Do not reimplement this.** `jsonexport/jsonexport.go` in the spike calls the
same exporter through five C functions already in `libsignal_ffi.a`
(`signal_backup_json_exporter_new`, `_get_initial_chunk`, `_export_frames`,
`_finish`, `_destroy`; libsignalgo does not wrap them). Its tests show:

- libsignal's own vector `tests/res/canonical-backup.binproto` gives
  `canonical-backup.takeout-export.expected.jsonl` byte for byte, with
  validation on;
- frames built in Go produce the expected lines; a message with `expiresInMs`
  produces none;
- a line can be read back in Go with `protojson`, re-encoded and re-rendered
  to the identical line (so sigcli can change a frame and rewrite it).

Speed here: 470,000 frames/s rendered, 115,000 lines/s parsed with `protojson`.

**Use libsignal's `backup.proto`, not signalmeow's `backuppb`, for the Go
types.** signalmeow's copy is older: frame field 5 is named `stickerPack`
(libsignal: `installedStickerPack`), and `hiddenStickerPack` (9) and
`favoriteStickerList` (10) are missing. On the wire that is harmless, but
`protojson` would refuse the line `{"installedStickerPack":…}`. sigcli should
generate its own package from `rust/message-backup/src/proto/backup.proto` at
the pinned libsignal commit (it is byte-compatible with Desktop's
`protos/Backups.proto` apart from the Java package line), commit the generated
code, and test that it matches the pinned commit.

### Line 1 (BackupInfo)

Desktop `export.preload.ts:309`: `version: 1`, `backupTimeMs: <now>`,
`mediaRootBackupKey: <the account's real media root backup key>`,
`firstAppVersion` (only if restored from a backup), `currentAppVersion:
"Desktop <version>"`, `debugInfo` unset. For example:

```
{"version":"1","backupTimeMs":"1715636551000","mediaRootBackupKey":"q6ur…q6s=","currentAppVersion":"Desktop 8.39.0"}
```

sigcli has the media root backup key from the provisioning message, and the
link archive's `BackupInfo` carries it too.

### Frame order

`Backups.proto` states the rules:

1. exactly one `AccountData`, and it is the first frame;
2. a frame referenced by id must come before the frame that references it;
3. chat items appear in the order the client received them;
4. chat folders in display order; recipients, chats, sticker packs, ad-hoc
   calls, notification profiles and the favorite sticker list "can be in any
   order" subject to rule 2. "Chats may all be together at the beginning, or
   may each immediately precede its first ChatItem."

What Desktop writes (`export.preload.ts` `#unsafeRun`): account; one recipient
per conversation; the release-notes recipient; distribution lists; call links;
installed then hidden sticker packs; one chat per conversation (chat id =
recipient id); ad-hoc calls; notification profiles; chat folders; favorite
stickers; then every message in database row order (**arrival order, across
all chats, not sorted by time**). Before a chat item it may emit **more
recipients** (`#flushPendingRecipients`: authors with no conversation). So
official files already have recipients after chat items.

libsignal's validator (`rust/message-backup/src/backup.rs`) enforces: a
recipient exists before a chat uses it; a chat exists before its items; an
author exists; **no second frame with the same recipient id, chat id or
sticker pack; no second `AccountData`**; at the end, an `AccountData`, a
`Self` recipient and exactly one "all chats" folder exist, and no two contacts
share an ACI, PNI, number or username. It does not check chat item order or
duplicate chat items.

### Attachments

- **Name**: the hex SHA-256 of the plaintext file
  (`mediaId.preload.ts` `getPlaintextExportFileNameForAttachment` returns
  `attachment.plaintextHash`; iOS `attachmentName(plaintextHash:)`; Android
  `MediaName.forPlaintextExportFilename`). Identical files share one file.
  The frame names it only through
  `locatorInfo.plaintextHash` (base64 of the same 32 bytes): a reader converts
  base64 → hex to find `files/ab/abcdef….jpg`.
- **Extension** differs by app. Desktop
  (`jobs/AttachmentLocalBackupManager.preload.ts` `getExtension`): the file
  name's extension if it matches `^[A-Za-z\d](?:[\w+.-]{0,30}[A-Za-z\d])?$`;
  else the MIME subtype after `application/x-`, `application/`, `audio/`,
  `image/`, `video/`, `text/x-` (so `image/jpeg` → `.jpeg`);
  `text/x-signal-plain` → `.txt`; else none. Android: Android's MIME table.
  iOS: the extension of its decrypted temp copy. A reader must match on the
  hash and ignore the extension.
- **Local key**: Desktop's key for its own encrypted attachment store. In a
  plaintext export Desktop still writes `locatorInfo.localKey` for files it
  has on disk (`filePointers.preload.ts` `getLocatorInfoForAttachment`), then
  writes the file decrypted. It is not needed to read the export. sigcli has
  no such key and leaves it out.
- **Never downloaded**: the frame is still written, with `wasDownloaded`
  absent (false), `locatorInfo` holding `key`, `size`, `encryptedDigest` in
  place of `plaintextHash`, and the transit CDN fields if still fetchable; no
  `localKey`; **no file** in `files/`. If nothing at all is known,
  `locatorInfo` is empty. sigcli's "media not fetched yet" and "media gone"
  states are exactly this, so no bookkeeping needs to leak into the file.
- `mediaTierCdnNumber` is written when Desktop knows the file is in the backup
  tier.

### What the policy excludes

`policy.std.ts`, `plaintext-export`: `expiringMessages: 'exclude-all'`,
`includeViewOnceAttachments: false`, `attachmentTarget: 'local-plaintext'`.

- Any message with a disappearing timer is left out, whether or not the timer
  has started (`util/expiration.std.ts`); the exporter in libsignal enforces
  the same on the frame.
- View-once messages keep an item (`viewOnceMessage` with reactions) but never
  the attachment.
- Also never exported (any policy): stories, group story replies, messages
  whose chat or author cannot be resolved (`export.preload.ts:1585`).

### Can any Signal app import it?

No. Desktop's import types are `remote`, `local-encrypted`, `link-and-sync`
and a test-only binary one (`types.std.ts` `BackupImportOptions`); the
"plaintext" import at `index.preload.ts:777` reads length-delimited binary and
asserts a test environment. iOS's `PlaintextTakeoutManager` has only
`exportTakeout`. Android's `LocalArchiver.exportPlaintext` has no matching
restore. libsignal does have `convert_from_json` (JSON → binary frames) for
its tools, so the file is convertible, but no app offers it.

So "valid at all times" means: every line parses, the file passes libsignal's
`TakeoutExport` validator, and a tool written for official exports reads it.
There is no importer to satisfy.

### Keeping main.jsonl current

What changes after a line is written:

| Change | How often | Where in the file |
|---|---|---|
| new message | constantly | end |
| new recipient or chat | sometimes | may go at the end (rule 2 allows it; Desktop does it) |
| reaction, edit (new revision), delete, read flag on an item | often | an earlier line, almost always a recent one |
| recipient, chat or account data changed (name, mute, archive, group members) | rare | the head of the file |

Rejected: **append a superseding frame and compact later.** A second frame for
the same recipient or chat fails validation, and anyone reading the file with
`grep` or `jq` would see stale items. The file would not be a native export
between compactions.

Rejected: **rewrite the whole file on every change.** A large account is
hundreds of MB (about 300 bytes per text item); reactions in a busy group
would rewrite it all day.

**Recommended: append for what is new; for a change, replace the line and
rewrite from that line to the end, published by rename.**

1. **Appends.** A new chat item is one `write` of one whole line at the end,
   then `fsync`. A new recipient or chat is appended the same way, just before
   the first item that needs it. This is the common path and costs one line.
2. **Changes go through a small durable queue first.**
   `.sigcli/pending.jsonl` gets the change (target key + what to do) with
   `fsync`; only then does the event handler return `true`. Nothing is lost if
   the process dies before the file is updated, and the handler never waits on
   a rewrite.
3. **Fold** the queue into `main.jsonl` when it has been quiet for about 2 s,
   at most every 30 s, before any read by sigcli's own commands, and on stop:
   - find the earliest affected line through the index (below);
   - make `main.jsonl.tmp` as a **reflink clone** of the file (`FICLONE`;
     `/home` here is btrfs, Omarchy's default, so this is instant and shares
     the data), truncate it at that line, and write the changed lines and the
     untouched remainder (copied as bytes, not re-rendered);
   - `fsync`, `rename` over `main.jsonl`, sync the directory, truncate the
     queue.

   The cost is the distance from the changed line to the end. Reactions,
   edits, deletes and read flags target recent messages, so it is usually
   kilobytes. Where `FICLONE` is not supported (ext4), the same code copies
   the prefix; correct, only slower.
4. **Head changes** (account, recipient, chat frames) rewrite everything after
   them, which is the whole file. Fold those at most every 15 minutes and on
   stop. Until then the file is valid but shows the older name or mute state.
   Nothing sigcli itself needs waits on this: the unread count and names come
   from `.sigcli/` state.
5. **Readers** always see a complete file: either the old one or the new one.
   `tail -F main.jsonl` restarts from the top after a rename, so following is
   `sigcli watch`, as with wacli.

A journaled in-place tail rewrite (what `internal/tgexport/journal.go` does)
would also work and avoids the rename, but for a moment a reader can see a
half-written tail. Rename keeps (a) strictly. If the owner prefers one
mechanism across tools, tgexport's is the alternative.

**Index.** `.sigcli/index.bin`: one fixed record per chat item,
`(author recipient id, dateSent, byte offset)`, plus one per revision
timestamp pointing at the same line (a reaction or a second edit may name any
revision). 24 bytes per message; held in memory, appended with each message,
offsets after a fold adjusted by the size difference. It is rebuilt by
scanning `main.jsonl` when missing or when the file's size or inode is not
what was recorded. Signal identifies a message by (author ACI, sent
timestamp), and every reaction, edit, delete and read sync carries exactly
that, so this key is enough. Recipients and chats: a small map
(ACI / PNI / number / group master key → recipient id → line), rebuilt from
the recipient frames. New recipient ids continue from the highest id in the
file.

**How each change is written**, using only what the format has:

- reaction: add or remove an entry in the item's `reactions`;
- edit: the item becomes the new revision; the previous content is appended
  to `revisions` (oldest first), `dateSent` becomes the edit's timestamp;
- delete for everyone: the item's content becomes `remoteDeletedMessage`
  (`adminDeletedMessage` when a group admin did it), as the apps export it;
- delete for me (`DeleteForMe` from my devices): the line is removed;
- read on another device: `incoming.read` becomes true;
- a chat's disappearing timer turned on: later messages carry `expiresInMs`
  and the exporter writes nothing for them. sigcli also skips their media.

**Send status.** An outgoing item has `outgoing.sendStatus` per recipient
(sent / delivered / read / viewed). Following every receipt would mean a fold
per receipt. Recommended for the first version: write what is known at send
time and ignore later receipts; wacli has no receipts either.

**Checking (a).** `jsonexport.New(info, validate=true)` + `Frames` + `Finish`
runs libsignal's validator over the frames. Use it in tests after every kind
of change, and in `sigcli doctor --verify`.

### What can and cannot be byte-identical to an app's export

Can be, and is by construction:

- the encoding of every line (same encoder, when the libsignal versions
  render the same; unknown newer fields are the risk);
- `metadata.json` (Desktop, iOS);
- media file names and contents (hash of the same bytes);
- history lines: frames from the link archive pass through untouched, so they
  are the phone's own frames, with the phone's recipient and chat ids.

Cannot be:

- line 1: `backupTimeMs`, `currentAppVersion` (sigcli's own);
- order: sigcli's is the phone's order at link time, then arrival order on
  this device, with recipients and chats created later sitting among the
  items. Each app's own export has its own order;
- ids for recipients and chats created after linking;
- per-device facts: `incoming.dateReceived`, `sealedSender`, `read`,
  `outgoing.sendStatus`, `wasDownloaded`, `localKey`, and whether an
  undownloaded attachment has `plaintextHash` or `encryptedDigest`;
- file extensions (they already differ between Desktop, Android and iOS);
- things only the phone knows after linking: chat styles and wallpapers,
  notification profiles, chat folders, most account settings, sticker packs,
  call history, payment details. signalmeow's storage sync reads only
  contacts, groups and the account record, so these stay as they were at link
  time;
- group change messages: the apps write detailed `groupChange` updates;
  sigcli will start with a simpler rendering (see D);
- anything older than what the phone transferred, and media older than the
  transit window.

### What a real export from the owner's phone would settle

1. A golden test like `WACLI_REFERENCE_EXPORT`: parse every line with sigcli's
   Go types and re-render through libsignal; every line must come back
   identical. That proves sigcli's reader and writer lose nothing on real
   data, and shows any libsignal version skew between the phone and sigcli.
2. Whether the phone's export uses the same recipient and chat ids as the
   archive it sends when linking (decides how comparable the two are).
3. The actual frame order, and where late recipients appear.
4. The real shape of undownloaded attachments, view-once items and deleted
   messages.
5. Android only: the exact `metadata.json`, and its extensions.
6. That libsignal's validator accepts a real export (if it complains about
   real data, sigcli's `--verify` must tolerate the same complaints).

---

## D. Build plan

### Shape: a nested Go module

Put the Signal tool in **`sigcli/` with its own `go.mod`**
(`github.com/ferdousbhai/messages-for-omarchy/sigcli`, with
`replace github.com/ferdousbhai/messages-for-omarchy => ../`). Checked in the
spike: a nested module can import the parent's `internal/…` packages, and the
parent's `go build ./...` / `go test ./...` skip the nested module.

Why not one module:

- the root `make check` and CI would need `libsignal_ffi.a` (Rust, 2.5
  minutes, 2 GB) to vet and test wacli and tgcli, because cgo links the
  library even for `go vet`;
- wacli and tgcli would inherit sigcli's dependency versions (`go.mau.fi/util`
  pre-release, grpc);
- the directory is the licence boundary: everything under `sigcli/` is
  AGPL-3.0, everything else MIT.

The owner's sketch used `internal/sig…` and `cmd/sigcli` at the root; the
packages below are the same ones, one directory down.

### Packages

| Package (under `sigcli/`) | Owns | Imports libsignal? |
|---|---|---|
| `internal/backuppb` | Go types generated from libsignal's `backup.proto` at the pinned commit; generated code committed; `make proto` | no |
| `internal/sigjson` | the cgo wrapper for libsignal's JSON exporter and validator (the spike's `jsonexport`) | yes |
| `internal/sigexport` | the folder: `main.jsonl`, `metadata.json`, `files/`, `.sigcli/` (index, pending queue, status, recipient map). Append, change, fold, rebuild, verify. Knows frames, not the network. Takes a `Renderer` interface so most tests run without libsignal | no (interface) |
| `internal/sig` | signalmeow wrapper: session database, link (QR loop), connect, status, transfer archive reader, attachment download, send, profile and group lookups | yes |
| `internal/sigarchiver` | events → frames: link archive import, `DataMessage`/`EditMessage` → `ChatItem`, reactions, deletes, read syncs, recipients from contacts/profiles/groups, media queue and retry, unread chats, `watch` stream | types only |
| `cmd/sigcli` | `auth`, `sync [--follow]`, `chats`, `send text|file`, `watch`, `doctor`, `logout`, `skill` | yes |
| `skills/sigcli/SKILL.md` | the agent skill | |

### Reused from the repository

- as is: `internal/lock`, `internal/delegate`, `internal/config` (give it the
  tool's name for the store directory), `internal/bar`
  (`bar.Path("signal")` already anticipates it), `internal/fsutil`
  (`WriteAtomic`, `EnsurePrivateDir`, `Sync`), `internal/out`,
  `internal/sqliteutil`, and the pieces the other agent is moving out of
  `cmd/wacli` right now (`internal/cli`, `internal/qr`, `internal/skill`);
- the IPC pattern in `cmd/wacli/ipc.go` (send and watch through the running
  sync) is copied in shape; it is `package main` today;
- **`internal/accounts` is not reusable as it stands**: it imports
  `internal/archive`, stores a WhatsApp JID, and hard-codes `.wacli` and
  `session.db` migration. Either make it take the bookkeeping folder name and
  an opaque account id, or write `sigcli/internal/accounts` (about 150 lines
  without the legacy migration). The first is better and is a root-module
  change, so it belongs to whoever owns that code.

Account folder name: the phone number (`+15551234567`), as wacli; the ACI in
`.sigcli/account` finds a renamed folder. A username-only account (no number)
falls back to the ACI.

### Order of work, and how each step is tested offline

1. **`backuppb` + `sigjson`.** Tests: libsignal's canonical vector byte for
   byte (done in the spike); read-back round trip; the pinned-version check.
2. **`sigexport`.** Tests with hand-built frames and libsignal's vector:
   append; each kind of change; fold with and without reflink; a crash at
   every step of a fold (kill between queue write, temp write, rename); index
   rebuild; **the validator passes after every operation**; byte comparison
   against a file made by rendering the final frames once.
   `SIGCLI_REFERENCE_EXPORT=<a real export>` golden test, never committed.
3. **Transfer archive reader** in `sig`. Test: build an archive in the test
   (frames → gzip → pad → AES-CBC → HMAC, keys from a random backup key
   through libsignalgo) and read it back into `sigexport`; corrupt MAC,
   wrong media key, truncated file.
4. **`sigarchiver` conversion.** Table tests from `signalpb` messages to
   expected lines: text with styles and mentions, attachments, quote, link
   preview, sticker, contact, reaction add/remove, edit, delete, view-once,
   message with a timer (no line, no download), sync-sent message, read sync,
   group message from an unknown member (late recipient), timer change. As in
   wacli, tests drive `handle` with fake events; never a real server.
5. **`sig` link and connect**, `cmd/sigcli auth` and `sync`. Offline tests
   cover the state machine with a fake client interface (QR refresh, logged
   out → exit 3, outdated → exit 4, resume of an interrupted archive import).
   The first real link is a manual step by the owner.
6. **Media queue**, `send`, IPC, `watch`, unread count and `internal/bar`
   line, `doctor`, skill, systemd unit (`sigcli-sync.service`, same exit-code
   rules).
7. Packaging and CI.

Scope to leave out of the first version, stated in the README's Limits:
delivery/read receipts on sent messages; detailed group change messages
(write `updateMessage.groupChange` with `genericGroupUpdate`); call history;
payments; stories; media beyond the transit window; chat folders and other
phone-only settings after link time.

### Packaging

- A second package, `sigcli`, in the same signed pacman repository:
  `packaging/sigcli/PKGBUILD` (sketch in A), `license=('AGPL-3.0-only')`
  (libsignal is AGPL-3.0-only; mautrix-signal is AGPL-3.0-or-later; the
  combination is 3.0-only), `depends=('glibc' 'gcc-libs' 'zlib')`,
  `makedepends=('go' 'git' 'rust' 'cmake' 'clang' 'protobuf')`. Package size
  about 46–49 MB installed binary.
- `bin/build-package` reads the version from `cmd/wacli/main.go` and checks
  `pkgname = wacli`; it needs a package argument. `bin/arch-run` installs
  `base-devel go git`; add the four makedepends for sigcli. CI: a
  `sigcli` job per architecture with the library cached by libsignal commit.
- Root `Makefile`: `make check` stays as is. `sigcli/Makefile`: `lib`
  (builds the static library into `target/libsignal/<arch>/`), `build`,
  `test`, `lint`, with `LIBRARY_PATH` set.
- Dependabot: a second `gomod` entry for `/sigcli`; a mautrix-signal bump must
  move the libsignal commit in the PKGBUILD with it.
- **Licences.** Yes, per-directory files: keep the root `LICENSE` (MIT), add
  `sigcli/LICENSE` (the AGPL-3.0 text), an SPDX line
  (`// SPDX-License-Identifier: AGPL-3.0-only`) in files under `sigcli/`, and
  one paragraph in the root README saying which is which. The package
  installs `sigcli/LICENSE`. The shared MIT packages stay MIT; MIT code may be
  compiled into an AGPL program. AGPL needs the exact source to be available
  to whoever gets the binary: the tagged public repository plus the pinned
  libsignal commit named in the PKGBUILD covers it. The bar widget
  (`manifest.json`, MIT) only reads a status file and is unaffected.

---

## Decisions for the owner

1. **Secrets in the native file.** A real export's first line holds the
   account's media root backup key; recipient frames hold profile keys and
   identity keys; group frames hold group master keys (enough to read and join
   the group). That is the native format. Options for the media root key:
   write it as the apps do, or write 32 zero bytes (still valid; nothing reads
   it). I would write the real key and keep `~/Signal/<account>` at 0700 with
   files 0600, since the group and profile keys are in the file either way.
2. **Rename versus journaled in-place** for changes (C). I recommend rename.
3. **Send status**: ignore receipts in the first version (C).
4. **Nested module** `sigcli/` rather than `cmd/sigcli` at the root (D).
5. **Old media.** Only about 45 days of history media can be downloaded.
   Older attachments stay as pointers without files unless sigcli implements
   attachment backfill requests to the phone, which signalmeow does not have.
   Decide whether that is in scope later.
6. **User agent**: leave upstream's, or add `sigcli/<version>` (B).

## Not verified, and what would settle it

| Not verified | Settled by |
|---|---|
| x86_64 build | first CI run on the x86_64 runner |
| the PKGBUILD sketch in a clean chroot (the same commands ran here outside one) | `sudo bin/arch-run bin/build-package` once written |
| linking, receiving, the transfer archive, sending against Signal's servers (all read from source only) | the owner linking a device with a development build |
| that a history transfer really arrives for a signalmeow device from the current iOS/Android app, and how large an account it handles | same |
| the reflink fold (design only; not prototyped) | step 2's tests on btrfs and on ext4 |
| a real phone export against this description | one export from the owner's phone (list above) |
| Android's `metadata.json` exact text; iOS/Android attachment extension rules beyond the code quoted | a real Android export; not needed for Desktop/iOS parity |
| how long Signal keeps an idle linked device, and the transit CDN's exact retention (I did not find either constant in the sources read) | Signal's support pages / server source |
| whether go-sqlite3 v1.14.52 (the repository's) works with signalmeow, which asks for v1.14.53 | moot with a nested module; otherwise bump and run `make check` |
