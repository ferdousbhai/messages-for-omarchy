# tgcli: Telegram chats as folders

Links to Telegram as a companion device and keeps every chat in Telegram Desktop's JSON export format (`result.json` + `_chat.txt` mirror + media), updated live. No message database: the folders are the data. Shared output envelope, exit codes, `GHOST_SOURCES`, `open`, `send draft`, and `watch` contracts follow [commands.md](commands.md).

Never shows you online or typing; sends only on explicit `tgcli send` / `draft send`, marks read only on `tgcli mark-read`, and deletes chats only on `tgcli delete-chat` / `report-spam`.

## Layout

```
~/Telegram/                                   root (--dir, TGCLI_DIR)
  .nosync                                     empty; tells Omacloud to skip this folder
  +15551234567/                               one folder per account (number or id<uid> until renamed)
    Maya Keller/                              chat folder (name when first saved; collisions add suffix)
      _chat.txt                               human-readable plain-text mirror (0600, local TZ)
      result.json                             Telegram Desktop JSON export format
      photos/  video_files/  voice_messages/  round_video_messages/
      stickers/  animations/  files/  contacts/
    Saved Messages/
    .tgcli/                                   bookkeeping (not needed to read chats)
      account                                 user ID (finds renamed account folders)
      chats.json                              chat ID -> folder, name, type
      index/<chat id>.tsv                     message offsets in result.json (cache)
      journal/<chat id>                       undo record for last append (crash recovery)
      history.json                            older-history pagination checkpoints
      pending-media.jsonl                     download queue + given-up log
      media-cache.jsonl                       per-chat file_id -> path dedup cache
      changes.jsonl                           unflushed mutations to result.json
      expiring.json                           auto-delete message timers
      unread.json                             read/mute/archive state from Telegram
      screener.json                           waiting and refused chats
      drafts.json                             mirrored Telegram text drafts + local file drafts
      migrated.json                           basic groups upgraded to supergroups
      settings.json                           per-account flags (include_channels)
      status.json                             sync health (`tgcli doctor`)
      tmp/                                    in-progress writes
~/.local/state/tgcli/                         session store (--store, TGCLI_STORE_DIR)
  accounts.json                               user ID -> key, account folder, store folder
  +15551234567/{session,account,peers,updates}.json
  pending/                                    in-progress `tgcli auth` link
  LOCK                                        exclusive process lock
  .send.sock                                  IPC socket for running `sync --follow`
```

You may rename an account folder while `tgcli-sync` is stopped (`.tgcli/account` tracks it). Never rename a chat folder by hand (tgcli would create a duplicate); Telegram chat renames update `name` in `result.json` while keeping the folder path stable.

## Settings & app key

| Flag | Env | Default | Notes |
|---|---|---|---|
| `--dir` | `TGCLI_DIR` | `~/Telegram` | archive root |
| `--store` | `TGCLI_STORE_DIR` | `$XDG_STATE_HOME/tgcli` | sessions |
| `--account` | `TGCLI_ACCOUNT` | | number, folder name, or `id<uid>` |
| `--include-channels` | `TGCLI_INCLUDE_CHANNELS=1` | off | include public supergroups and broadcast channels (`auth`/`sync`, saved per account; `=false` disables) |
| | `TGCLI_MAX_FILE_MB` | `64` | max download size (`0` = unlimited) |
| `--json`, `--quiet`, `--ids-only`, `--count`, `--styled` | | | shared output modes ([commands.md](commands.md#output)) |

Times use the machine's local time zone at write time.

**App key (`api_id`, `api_hash`)** resolves in order:
1. Environment: `TGCLI_API_ID` and `TGCLI_API_HASH`
2. Files: `$XDG_CONFIG_HOME/messages-for-omarchy/telegram-api-id` and `telegram-api-hash`
3. Built-in key: absent in source; release packages compile in the app key automatically.

Providing only one half in a source is an error (never falls through). The hash is never printed or logged (`doctor` reports only the source name). Device identification in Telegram -> Settings -> Devices: `tgcli <version>`, `Omarchy <arch>`, `Linux`.

## What is saved

- **Scope**: private chats, bots, Saved Messages, basic groups, and private supergroups are always saved. Public supergroups and broadcast channels require `--include-channels` (turning it off later freezes their existing folders without deleting them). **Secret chats are never saved** (device-local, not in Telegram's cloud).
- **Edits, reactions, deletes**: edits and reactions overwrite in place (latest state only). Deleted messages are removed from `result.json` with their files deleted (nothing kept aside, per Telegram terms).
- **Auto-delete timers**: tracked in `expiring.json` (`sent + timer`), swept on start, every 30s, and on exit. Already-expired arrivals are dropped; removed messages never return on backfill.
- **Media & self-destructing files**: messages write immediately with `(File not included. Change data exporting settings to download.)` and queue downloads (2 concurrent; retries at 1m, 15m, 2h, then `(File unavailable, please try again later)`). Oversized files record `(File exceeds maximum size. Change data exporting settings to download.)`. Self-destructing (view-once or timed) media is **never downloaded**: like Telegram Desktop, it records `(File unavailable, please try again later)`, size `0` and `self_destruct_period_seconds`. Files sent via `tgcli send file` are copied in (photos are refetched to match Telegram's stored version).
- **History pacing**: on start, gaps at the head of each chat fill first; then older history pages newest-first, 100 messages/request with >=1s rest plus flood-wait handling, round-robin 10 pages per chat (`history.json` checkpoints progress; errors back off 1m..3h). Live messages never wait behind history.
- **Coalesced writes**: new messages and deletes write immediately. Mid-file changes (downloaded media, reactions, edits) durably log in `changes.jsonl` and flush together in one rewrite after 3s (or 1s/MiB of `result.json`, max 60s), on exit, or on any delete. `watch` emits edits/media only after `result.json` reflects them.
- **Idempotency & unread**: `internal/tg` replays failed batches safely; repeated messages keep saved sender names and take only newer edits. Unread mirrors Telegram (excluding muted, archived, and Screener chats); `unread.json` updates within ~2s.

### Comparing with Telegram (recheck)

After an update gap, tgcli queries saved message IDs (100/request at history pace) to detect missed deletes:
- Removes a message **only** when Telegram explicitly answers it does not exist. Errors or ambiguous replies retry up to 5 times, then warn in `doctor`.
- Updates only missing timers or unfetched files; saved text and historical sender names stay untouched.
- **Safety cap**: applies removals at pass end only if missing messages are <= `max(50, 10%)` of queried IDs and strictly < 100%. Larger gaps (mass wipe or offline chat delete) keep the folder and warn in `doctor`. (Live or replayed delete events still apply at any size, as do channel history cutoffs.)
- Post-gap passes check only the 30 days prior to the newest saved message; a full per-chat pass runs roughly every 30-37 days in the background (1 request per 100 messages). To force a clean resync of one chat, stop sync, delete its folder, and restart.

### Chats deleted

Remote deletes remove the local chat (folder, `chats.json`, index, unread, Screener, draft, pending media, history state, and `watch` `gone`) only on explicit Telegram confirmation:
- Delete events empty the chat AND `messages.getPeerDialogs` reports no dialog (plain "Clear history" keeps an empty folder).
- Telegram reports you `left` a previously listed group/channel (banned/forbidden keeps the folder) AND no dialog remains.
- A complete error-free dialog list (including archive) omits a saved chat that has zero messages.

Saved Messages, migrated groups, restricted channels, and non-empty chats deleted while offline past replay stay (`doctor` notes the last; delete with `tgcli delete-chat`).

## Where `result.json` departs from a real export

Keys, order, indentation, and escaping match Telegram Desktop (`internal/tgexport` golden tests). Known differences:
- Generated media filenames (`photo_12@…`) number monotonically over the folder's lifetime rather than resetting to 1.
- Extensions come from a small MIME table (unknown -> `.unknown`); contact `phone_number` is unspaced `+<digits>`.
- No thumbnails; custom emoji set `document_id: "(unavailable)"`; a reaction's `recent` lists only who Telegram names as recent (often fewer than `count`); `edit_group_photo` / `suggest_profile_photo` keep the placeholder.
- Unmapped service actions use Telegram's raw name without extra keys; some actions omit fields (`send_premium_gift` `cost`, `edit_chat_theme` `emoticon`).
- Not written: dice, stories, giveaways, paid media, link previews, `game_link`, blockquote `collapsed: true`.
- Sender names reflect when each message was saved; deleted messages are absent.

## Commands

Mutating commands (`send`, `edit`, `react`, `draft` cloud writes/sends, `backfill`, `mark-read`, `archive`, `delete-chat`, `report-spam`, `screener block`) forward over `.send.sock` to a running `sync --follow` (or connect standalone). Read commands work anytime; `auth` and `auth logout` require sync stopped.

### auth

```bash
tgcli auth [--phone +NUMBER | --qr] [--include-channels] [--idle-exit 3m]
tgcli auth logout [--account A]
```

Links via phone login code (default) or `--qr` (refreshes every ~30s); prompts for 2FA password without echo if enabled. Begins paging history until `--idle-exit` (safe to Ctrl+C and continue in `sync`). Refuses already-linked accounts. `auth logout` ends this device's session only; folders remain.

### sync

```bash
tgcli sync [--follow] [--include-channels] [--idle-exit 30s]
```

One-shot exits after history completes and idle; `--follow` runs as `tgcli-sync`, writing `$XDG_RUNTIME_DIR/messages/telegram.json` ([commands.md](commands.md#sync)). Reconnects with 5s..5m backoff; exits `3` (last account unlinked) or `4` (refused app key or outdated client; check `tgcli doctor`). After 10 failures in 1h systemd halts restarts; after fixing, run `systemctl --user reset-failed tgcli-sync`.

Clean shutdown: first Ctrl+C/SIGTERM abandons in-flight `.part` downloads, flushes pending `changes.jsonl`, and exits (hard 25s self-deadline prints goroutine stacks and exits 1; durable journals prevent data loss).

### backfill

```bash
tgcli backfill --chat <name|folder|id> | --all [--account A] [--requests 1000]
```

Prioritizes older history paging immediately instead of waiting for background turns.

### `_chat.txt` & `open`

Read and search `~/Telegram/<account>/<chat>/_chat.txt` directly with `rg -g '_chat.txt'`. Chat IDs are `user<id>`, `chat<id>`, `channel<id>`; `open` takes `<account>/<chat>[#<msg-id>]` ([commands.md](commands.md#open)). (Hidden `chats`, `messages`, and `draft` subcommands serve the `messages` GTK4 app and sync Telegram cloud drafts.)

### mark-read

```bash
tgcli mark-read --chat <name|folder|id> [--account A]
```

Calls `messages.readHistory` / `channels.readHistory` up to the newest saved message and clears manual unread marks. **Telegram always shows read receipts to senders** (no setting disables this). `internal/tg`'s passive guard blocks read receipts, typing, and online status everywhere else. `--json`: `{"chat","messages"}` (<=200 estimated unread incoming messages).

### archive

```bash
tgcli archive --chat <name|folder|id> [--undo] [--account A]
```

Moves the chat into (or out of, with `--undo`) Telegram's archive folder (`folders.editPeerFolders`). Unmuted archived chats unarchive automatically on new messages. `--json`: `{"chat","archived"}`.

### delete-chat

```bash
tgcli delete-chat --chat <name|folder|id> [--account A]
```

Deletes for your account only (`messages.deleteHistory` for 1:1/bots; leaves basic groups via `messages.deleteChatUser`, supergroups/channels via `channels.leaveChannel`), then removes all local files/state and emits `watch` `gone`. Refuses Saved Messages and unsaved chats. `--json`: `{"chat","deleted":true,"left":bool}`.

### report-spam

```bash
tgcli report-spam --chat <name|folder|id> [--account A]
```

Reports via `messages.reportSpam` (fallback `account.reportPeer`), blocks 1:1/bots (`contacts.block`), and deletes as `delete-chat`. If both report RPCs are refused, still blocks and deletes (`reported: false`); failed block aborts deletion. `--json`: `{"chat","reported","blocked","deleted":true,"left"}`.

### screener

```bash
tgcli screener [--refused] [--account A] [--json]
tgcli screener approve|refuse|block <chat>...
```

Same contract as [commands.md](commands.md#screener) (`.tgcli/screener.json`). Known senders (never screened): Telegram contacts, bots, Telegram's official account, existing chats at link time, and chats you write in. Basic groups upgraded to supergroups preserve their Screener decision. `block` calls `contacts.block` (1:1 only; unblock in Telegram).

### draft

```bash
tgcli draft create [--account A] --to <chat> --message "text" | --file path [--caption "text"] [--reply-to <msg-id>]
tgcli draft list | show <id> | edit <id> [--rev R] … | send <id> [--rev R] | delete <id>...
```

Same interface as [commands.md](commands.md#draft), with Telegram cloud sync:
- **Text drafts** (`"cloud": true`) sync via `messages.saveDraft` / `UpdateDraftMessage` / reconnect dialog sync (plain text and same-chat reply target; formatting and forum topic drafts are skipped). `draft list` and `draft show` read `.tgcli/drafts.json` offline.
- **File drafts** (`"cloud": false`) stay local and clear any existing Telegram server draft on that chat.
- **`draft send`** queries live Telegram draft state first: if rewritten on another device, updates `.tgcli/drafts.json` and aborts without sending; if deleted/sent elsewhere, removes locally and returns `not_found`. After sending, clears Telegram's draft (clearing failure reports `warning`; post-send local save failure returns code `sent` and clears both drafts).

### send, edit & react

```bash
tgcli send text [--account A] --to <@user|+phone|title|id> --message "text" [--message-escapes] [--reply-to <msg-id>]
tgcli send file [--account A] --to <@user|+phone|title|id> --file path [--caption "text"] [--reply-to <msg-id>]
tgcli send draft <path.md> [--account A] [--dry-run] [--keep]
tgcli edit [--account A] --chat <name|folder|id> --id <message-id> --message "text" [--message-escapes]
tgcli react [--account A] --chat <name|folder|id> --id <message-id> --emoji 👍 | --remove
```

JPEG/PNG upload as photos; other files as documents. `--reply-to` quotes a saved message in the chat and saves `reply_to_message_id` in `result.json` (`quote` in `messages`/`watch`). `edit` edits own text messages within 48h (unlimited in Saved Messages; refuses forwarded/media messages). `--json`: `{"chat","id","edited":true}`. `react` sets or takes back your reaction (`messages.sendReaction`) and rewrites the message's `reactions` in `result.json` at once; a chat may limit which emoji it takes ([commands.md](commands.md#react)).

### watch

```bash
tgcli watch [--since <unix ms>] [--chat <name|folder|id>] [--account A] [--include-mine] [--exit-on-first] [--timeout <duration>]
```

Same NDJSON schema as [commands.md](commands.md#watch) (`source: "telegram"`, `ref` -> `result.json`; `result.json` cannot be tailed with `tail -F`). Reactions come as `react` lines once `result.json` has them; omits non-text edits (poll votes). Note: message IDs are per-chat in supergroups/channels and per-account elsewhere, so identify messages by `(thread, id)`.

### doctor & skill

- `tgcli doctor [--account A] [--json]`: paths, `api_key` source, `sync_running`, per-account `linked`, `connected`, `last_saved`, `chats`, `chats_history_complete`, `pending_media`, `include_channels`, `problems`.
- `tgcli skill install|show|remove`.

## Limits

- Never saved: secret chats, self-destructing media, public groups/channels unless `--include-channels`.
- Absence never proves a message was not sent (deletes, expiry, or incomplete history); presence does not guarantee it still exists on Telegram (up to ~5 weeks for old missed deletes; mass-delete safeguard preserves folders).
- Never loop `backfill` (Telegram enforces flood waits).
- If an existing account's folder is missing (e.g. unmounted disk), tgcli refuses to recreate an empty folder (`doctor` warns); create the empty folder manually to reset.
- A power cut mid-write can leave `result.json` temporarily invalid until the next sync start replays its journal (`doctor` is read-only).
- Editing a file in place with identical size, filename, and MIME type is not detected as a new file.
- Unread counts can lag between restarts if Telegram omits an event (resynced on every start).
- A broadcast channel you join manually under `--include-channels` lands in the Screener on its first post (Telegram does not expose who joined you); channels present when enabling `--include-channels` never wait.
