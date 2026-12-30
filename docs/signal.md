# sigcli: Signal messages in Signal's own export format

Links to Signal as a companion device and keeps an account's messages in Signal's plaintext export format (`main.jsonl` + `files/`), updated live by `sigcli sync --follow`. Read with `jq`, `grep`, `sigcli messages`, or the Messages app.

Lives in the nested AGPL-3.0 Go module [`sigcli/`](../sigcli/) (the rest of the repo is MIT); see [`sigcli/README.md`](../sigcli/README.md) for license, build, and pin details. Re-releases roughly monthly because Signal rejects outdated clients; outdated clients or cleared keys halt with exit status `4` (`sigcli doctor` says which).

Shared output envelope, exit codes, `GHOST_SOURCES`, `search`, `open`, `draft`, and `watch` contracts follow [commands.md](commands.md). Saving never sends read/viewed receipts or typing indicators.

## Layout

```
~/Signal/                       root (--dir, SIGCLI_DIR)
  .nosync                       empty; tells Omacloud to skip this folder
  +15551234567/                 one folder per account (number or ACI until renamed; 0700)
    main.jsonl                  line 1: BackupInfo; then one backup Frame per line (0600)
    metadata.json               {"version":1}
    files/ab/abcdef….jpg        files/<2 hex>/<SHA-256 hex>[.<ext>]
    chats/                      strictly key-free per-chat readable text mirrors (0700)
      Sam Okafor/               safe chat folder name (collisions get " (<chatId>)"; 0700)
        _chat.txt               [YYYY-MM-DD, HH:MM:SS] Sender: text (local TZ; 0600)
    .sigcli/                    bookkeeping (not part of the export)
      account                   account ACI (finds renamed account folders)
      keys.json                 operational group master keys stripped from main.jsonl (0600)
      pending.jsonl             queued mutations to earlier lines
      media-queue.json          attachments waiting to download
      screener.json             waiting and refused chats
      drafts.json               local unsent drafts (one per chat)
      report-tokens.json        up to 3 newest incoming server report tokens per chat
      chat-ids                  high-water chat ID counter (deleted IDs never reused)
      unread.json  status.json  spool.jsonl  retry.jsonl  tmp/
~/.local/state/sigcli/          session store (--store, SIGCLI_STORE_DIR)
  accounts.json                 ACI -> account folder, store folder
  <account>/session.db          Signal device keys + signalmeow state
```

Whole-account export: `main.jsonl` holds every chat in Signal's native export format, while `chats/<chat>/_chat.txt` maintains a strictly key-free, grep-friendly per-chat readable text mirror updated atomically alongside `main.jsonl`. Directories are `0700`, files `0600`.

## Clean per-chat mirror (`chats/<chat>/_chat.txt`)

- **Strictly key-free**: built solely from allowlisted display fields (sender name, local timestamp, text, safe `files/<h[0:2]>/<file>` attachment pointers, `<This message was edited>`, `[reactions: …]`, `This message was deleted.`). Zero key material (`mediaRootBackupKey`, `profileKey`, `identityKey`, `masterKey`, `key`, `localKey`, `inviteLinkPassword`, `usernameLink`, or raw account/recipient JSON) ever enters `chats/`.
- **Atomic & current**: written atomically (`0600` files in `0700` dirs) whenever the store opens, imports, appends, edits, reacts, deletes, renames, or folds. Prefer `chats/*/_chat.txt` over raw `main.jsonl` for reading and grepping.
- **Disappearing, view-once & delete-chat**: disappearing messages and view-once messages are never written to `_chat.txt`; `delete-chat`, `report-spam`, and full remote deletes remove `chats/<chat>/` completely.
- **Collisions & safety**: chat names are sanitized against path traversal and dotfiles; duplicate sanitized names deterministically append ` (<chatId>)`. `sigcli chats --json` exposes `mirror_path` while keeping `path` pointing to `main.jsonl`.

## The format

Every line of `main.jsonl` is rendered by libsignal's `BackupJsonExporter` via cgo (`sigcli/internal/sigjson`), never hand-encoded. Types come from pinned `backup.proto` (`sigcli/internal/backuppb`):
- Line 1 is `BackupInfo`; every following line is `{"<kind>":{…}}` (`account`, `recipient`, `chat`, `chatItem`, `chatFolder`, `installedStickerPack`, `adHocCall`, `notificationProfile`, …).
- Keys are lowerCamelCase in `.proto` field order; 64-bit ints are decimal strings (`"dateSent":"1764300000001"`); bytes are base64; enums use names; default values are omitted.
- `recipient` identifies a `contact`, `group`, or `self`; `chat` links `id` -> `recipientId`; `chatItem` holds `chatId`, `authorId`, `dateSent`, direction (`incoming|outgoing|directionless`), and content (`standardMessage`, `stickerMessage`, `contactMessage`, `poll`, `viewOnceMessage`, `remoteDeletedMessage`, `updateMessage`, …).
- Attachments reference files via base64 `locatorInfo.plaintextHash` -> `files/<2 hex>/<sha256 hex>[.<ext>]`. Pointers carrying `encryptedDigest` instead have no downloaded file.

Recipes (`X` = chat ID from `sigcli chats`, `N` = recipient ID):

```bash
jq -c 'select(.chatItem.chatId == "X") | .chatItem' main.jsonl
grep -F '{"chatItem":{"chatId":"X",' main.jsonl
jq -c 'select(.recipient.id == "N") | .recipient | {id, contact: (.contact | {profileGivenName, systemGivenName, e164}?), group: .group.snapshot.title.title?}' main.jsonl
```

`libsignal` (`BackupJsonExporter`) strips secret keys (`mediaRootBackupKey`, `profileKey`, group `masterKey`, `inviteLinkPassword`, attachment `key`/`localKey`, `packKey`, call-link keys) from `main.jsonl`, keeping operational group master keys in mode-`0600` `.sigcli/keys.json` (and pending download keys in `.sigcli/media-queue.json`). Keep account folders private (`0700`/`0600`) anyway since `main.jsonl` holds message content and public identity metadata.

`sigcli doctor --verify` runs libsignal's `TakeoutExport` validator over `main.jsonl`.

## How `main.jsonl` stays current

- **Appends**: new messages (and any new `recipient`/`chat` frame immediately preceding them) append whole lines + `fsync` before Signal is acknowledged.
- **Folds**: edits, reactions, deletes, read flags, and fetched attachment hashes append durably to `.sigcli/pending.jsonl` and fold after 2s idle (max 30s): the file clones via reflink (`FICLONE` on btrfs; copy elsewhere), rewrites from the earliest changed line to EOF, and atomically `rename`s over `main.jsonl`.
- **Head frames** (recipient names, chat timer/settings, account): batch at most every 15 minutes and on stop.
- Because folds atomically replace `main.jsonl`, `tail -F` restarts from the top; use `sigcli watch` to stream updates.
- Measured on btrfs (100k messages, 31 MB): append 0.3-0.8 ms; recent fold 5-11 ms; head fold 27-58 ms (non-reflink 25-52 ms); startup index scan 60-100 ms; `--verify` 1.3s.

## What is saved

| Signal event | `main.jsonl` |
|---|---|
| Text, formatting, mentions, replies | `standardMessage.text` (`bodyRanges`), `quote` |
| Attachments, voice notes, long text | `attachments`, `longText`, downloaded to `files/` |
| Link previews, stickers, contacts, polls/votes | `linkPreview`, `stickerMessage`, `contactMessage`, `poll` |
| Reactions | current `reactions` on the item |
| Edit | latest text + time; older texts in `revisions` (oldest first) |
| Delete for everyone | contentless `remoteDeletedMessage` (`adminDeletedMessage` for group admin); file removed |
| Delete for me (other device) | line and file removed |
| Chat deleted (`delete-chat`, other device, rejected message request) | lines + unshared files removed up to named newest message; empty chat drops `chat` frame and state (`recipient` kept) |
| Read on another device | `incoming.read` |
| Group / timer updates | `updateMessage.groupChange` (name/desc/timer/membership; else generic) + refreshed `recipient`; `expirationTimerChange` + `chat` |
| Payments / unsupported / outgoing | `paymentNotification` (note only), `UNSUPPORTED_PROTOCOL_MESSAGE`, `outgoing` |

**Never stored (disappearing & view-once)**: matching libsignal's export policy (and `AGENTS.md`), **disappearing messages** (any message/edit with a timer or in a timed chat) produce no line and no file anywhere on disk, and **view-once media** keeps a `viewOnceMessage` line with no file downloaded. Even `.sigcli/spool.jsonl` strips timed text/files (storing only chat, sender, timestamp, timer). Tests scan every byte of the folder across all write paths. One transient upstream exception: `signalmeow` holds each decrypted message briefly in `session.db` until the handler returns `true` (if killed mid-event, cleared on next start).

Also not saved: stories/story replies, post-link calls (transferred call history stays), typing, and delivery/read receipts for your outgoing messages (`sendStatus` stays "sent").

### History

When linking, the phone prompts whether to **Transfer message history**:
- **Transfer**: writes the phone's backup frames verbatim into `main.jsonl` and queues attachments from the ~45-day transit CDN window (older ones keep pointers without files). Concurrent live events spool and apply afterward. sigcli polls every minute for up to 24h (surviving restarts), giving up only after 24h or 3 corrupt/unusable transfers (`doctor` reports).
- **No transfer**: writes the minimal valid skeleton (`account`, `self`, "all chats" folder) and records from link time forward.
- **Relink into existing folder**: merges only missing items under existing IDs.

Line encoding, `metadata.json`, attachment hashes, and transferred frames are byte-identical to Signal's app export; differences are limited to line 1 metadata, arrival ordering, post-link IDs, per-device fields (`dateReceived`, `read`, `sendStatus`, `wasDownloaded`), file extensions, and phone-only metadata after linking (wallpapers, folders, mute/archive changes). **No Signal app can import a plaintext export** (read-only format).

## What `sigcli` sends & change authorization

As a real Signal device, `sigcli` sends:
- On connect: capabilities, pre-key refresh, contact-list sync request to your devices.
- On receive: server ack, **delivery receipt to the sender** (senders see "delivered" once this computer receives the message, even with your phone off), and decryption retry requests.
- Only on explicit commands: `send`/`draft send`, `edit`, `react` (each plus a sync copy to your devices), `mark-read` (sync + conditional read receipt), `screener block` (block sync), `delete-chat` (leave group + `DeleteForMe` sync), `report-spam` (spam reports + block/report sync + delete), `auth logout` (device unlink). Never sends viewed receipts or typing indicators.

### Change authorization

Reactions, votes, edits, deletes, and poll-ends apply only inside the target message's chat. Edits, delete-for-everyone, and poll-ends require the original author; admin deletes require live verification from Signal's servers that the sender is currently a group admin (falling back to cached state only if servers are unreachable; unknown is refused). Sync messages from own devices are trusted.

## Settings

| Flag | Env | Default |
|---|---|---|
| `--dir` | `SIGCLI_DIR` | `~/Signal` |
| `--store` | `SIGCLI_STORE_DIR` | `$XDG_STATE_HOME/sigcli` |
| `--account` | `SIGCLI_ACCOUNT` | all accounts (read) / sole linked account (write) |
| `--json`, `--quiet`, `--ids-only`, `--count`, `--styled` | | shared output modes ([commands.md](commands.md#output)) |
| | `SIGCLI_MAX_FILE_MB` | `64` (`0` = unlimited) |

## Commands

Mutating commands forward over IPC to a running `sync --follow` (or connect standalone). `auth` and `auth logout` require sync stopped.

- **`sigcli auth [--idle-exit 1m]` / `sigcli auth logout [--account A]`**: `auth` draws a refreshing QR code (`Signal -> Settings -> Linked devices`; appears as `"sigcli (Omarchy <arch>)"`), imports transfer if chosen, exits on idle; `auth logout` unlinks this device while keeping the folder.
- **`sigcli sync [--follow] [--idle-exit 1m]`**: one-shot drains queue (5m fallback cap) and exits; `--follow` runs as `sigcli-sync`, writing `$XDG_RUNTIME_DIR/messages/signal.json` ([commands.md](commands.md#sync)) and `.sigcli/unread.json` within 2s. Systemd stops restarting after 10 failures/hour (or immediately on exit `3`/`4`); check `sigcli doctor` and run `systemctl --user reset-failed sigcli-sync` after fixing.
- **`sigcli chats|messages|search|open`**: shared contracts ([commands.md](commands.md#chats)). `chats` uses numeric `chatId`; `messages` reads `main.jsonl` offline (recent pending edits appear after fold); `search` makes a linear pass over `main.jsonl`; `open` takes `<account>/<chatId>[#<msgId>]`.
- **`sigcli mark-read --chat <id|name>`**: marks up to 200 unread incoming messages in `main.jsonl`, sends read sync to your devices, and sends read receipts only when Signal settings enable them and the sender is not blocked or an unaccepted stranger (or unknown settings). Cannot name unsaved disappearing messages (keeps newest 1:1 timestamp; group disappearing messages stay unread on phone) or clear phone-only "marked unread". **`sigcli` has no `archive`** (signalmeow cannot write Signal's storage service; archive on your phone).
- **`sigcli delete-chat --chat <id|name>`**: leaves active groups first (sole admin of a non-empty group fails safely; unaccepted invites stay on phone), sends conversation `DeleteForMe` naming the 5 newest messages to your devices, then deletes local frames, unshared files, Screener/draft/unread/report tokens, keeping the `recipient` frame and never reusing the chat ID (`.sigcli/chat-ids`), and emits `watch` `gone`. Refuses Note to Self. Remote deletes and rejected message requests mirror locally up to the named message. `--json`: `{"chat","deleted":true,"left"}`.
- **`sigcli report-spam --chat <id|name>`**: leaves groups first, reports up to 3 cached incoming server tokens (`.sigcli/report-tokens.json`; none exist for transferred history), sends `block and report spam` (1:1) or `report spam` (group) sync, and deletes as `delete-chat`. Unblock on phone. Refuses Note to Self. `--json`: `{"chat","reported","blocked","deleted":true,"left"}`.
- **`sigcli screener [--refused] | approve|refuse|block <chat>...`**: `.sigcli/screener.json` ([commands.md](commands.md#screener)). Known people: synced contacts or profile-sharing/accepted message requests (fails open if storage hasn't synced yet). Groups wait only when the first message shows a fresh add/invite. Writing, phone acceptance, or `approve` lets in; `block` sends message-request block sync (1:1 only; unblock on phone).
- **`sigcli draft create|list|show|edit|send|delete`**: identical to [commands.md](commands.md#draft) (including `--reply-to <msg-id>`); local-only in `.sigcli/drafts.json` (Signal has no synced drafts).
- **`sigcli send text|file|draft`**: `send text` / `send file` take `--to <id|name|+phone>` (matches chat ID, exact case-insensitive name, or known number; never queries Signal directory) and optional `--reply-to <msg-id>` (quotes any saved message in the chat and records `quote` in `main.jsonl`); `send draft <path.md> [--account A] [--dry-run] [--keep]` sends a standalone Markdown draft file (supporting optional `reply_to:` frontmatter) and removes it on confirmed send or point-of-no-return `sent` error ([commands.md](commands.md#send)). **Disappearing-timer safety**: refuses 1:1 sends with no override until the current session has seen that chat's timer (transfer or any message since linking); for groups, fetches live group state from Signal and refuses on error. Disappearing sends are not stored locally.
- **`sigcli edit --chat <id|name> --id <sentMs-authorId> --message "text"`**: edits own text messages within 24h (up to 10 edits; unlimited in Note to Self; refuses files and disappearing chats) and folds immediately.
- **`sigcli react --chat <id|name> --id <sentMs-authorId> --emoji 👍 | --remove`**: reacts to anyone's message (replacing yours) or takes yours back, and records it in the item's `reactions` at once ([commands.md](commands.md#react)). `--remove` with no reaction of yours sends nothing.
- **`sigcli watch [--chat c] [--since ms] [--include-mine] [--exit-on-first] [--timeout dur]`**: shared NDJSON schema ([commands.md](commands.md#watch)); `source: "signal"`, `id: "<sentMs>-<authorId>"`, `ref: "…/main.jsonl"`.
- **`sigcli doctor [--verify] [--json]`**, **`sigcli skill install|show|remove`**, **`sigcli completion bash|zsh|fish`**.

## Unlinked accounts & cleared keys

- **Unlinked (exit `3`)**: requires 3 consecutive auth refusals (HTTP 401/403; reset after 5m connected). Leaves `session.db` untouched until `auth logout` or `auth`.
- **Cleared keys (exit `4`)**: on HTTP 422 pre-key upload rejection, signalmeow wipes device keys and password internally. `sigcli` halts saving permanently for that account (restoring only the device password so `sigcli auth logout` can still unlink cleanly on Signal's side) and tells you in `doctor` to run `sigcli auth logout --account <account>` then `sigcli auth`.
- **Relink state reset**: `auth logout` and fresh `auth` clear old history-transfer waits, spools, status, and known 1:1 timers (requiring timers to be re-observed before sending). A relink with history transfer updates chat timers, mute/archive/unread marks, contact names, and groups from the phone while preserving saved messages, read flags, Screener decisions, and pending media.

## First supervised link checklist

1. `systemctl --user stop sigcli-sync`, run `sigcli auth`, scan QR (`sigcli (Omarchy <arch>)`), and select **Transfer message history** on the phone.
2. Keep awake until `sigcli doctor` reports `HISTORY done: transferred` (do not Ctrl+C during import).
3. Start `sigcli-sync` and run `sigcli doctor --verify`: expect `LINKED true`, `CONNECTED true`, `VALID_EXPORT true`, `SPOOLED 0`, `RETRYING 0`, `PENDING_MEDIA` draining to `0`, and `PENDING_CHANGES` returning to `0` within ~30s.
4. Confirm live behaviors before relying on writes: send/receive text, media, edit, reaction, delete; confirm disappearing and view-once content never appear in `main.jsonl` or `files/`; test `mark-read`, `screener block`, `send` (with timer preserved), and repeated service restarts.

## Limits

- Pre-link history requires Transfer; attachments older than ~45 days at link time are absent.
- Disappearing messages and view-once media are never stored.
- Signal unlinks long-idle devices: keep `sigcli-sync` running.
- Name changes fold within 15m; mute and archive states freeze at link-time transfer (signalmeow only reads names from storage sync). Without a transfer, account name/settings default.
- In-memory index costs ~60 bytes/message (rebuilt on start). Sent files buffer whole in memory (Signal limit: 100 MB). An attachment declared larger than `SIGCLI_MAX_FILE_MB` is never fetched, and a download stops as soon as it is larger than its message says.
- Own messages synced from other devices are delivered once; disk errors buffer in `.sigcli/retry.jsonl` (or memory if unwritable, lost on crash).
- `send` to a person requires observed timer; `mark-read` cannot name unsaved disappearing messages or phone-only unread marks; `report-spam` only reports messages received live; sole group admin cannot leave/delete non-empty groups; remote chat delete stops at the other device's newest named message.
