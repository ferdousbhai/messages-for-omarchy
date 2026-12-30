# Commands

Reference for `wacli` commands and the shared contracts used across `wacli`, `tgcli`, and `sigcli`, by [`gmsgcli`](google-messages.md), which has all of them but `edit` and `archive`, and by [`imsgcli`](imessage.md), which also lacks `react`, `delete-chat` and `report-spam`.

Global flags: `--dir` (`WACLI_DIR`, default `~/WhatsApp`), `--store` (`WACLI_STORE_DIR`), `--date-format` (`WACLI_DATE_FORMAT`, Go time layout; locked into `.wacli/date-format` at first `auth` and takes precedence thereafter), plus the output flags below.

## Output

Shared across `wacli`, `tgcli`, and `sigcli` (`internal/out`). At a terminal, commands print human text; when piped or given `--json`, they emit a single-line JSON envelope:

```json
{"ok":true,"data":[…],"summary":"3 chats","breadcrumbs":[{"action":"read","command":"wacli messages --chat <id>","description":"A chat's newest messages"}],"meta":{…}}
```

`breadcrumbs` is always an array (`<id>` marks placeholders); `meta` appears when applicable (e.g. `search` `more`, `limit`).

| Flag | Output |
|---|---|
| `--json` | JSON envelope on TTY too |
| `--quiet` | `data` alone as JSON |
| `--ids-only` | one result `id` per line (list commands only: `chats`, `messages`, `search`, `screener`, `draft list`) |
| `--count` | item count (list commands only; on `backfill`/`refetch` `--count` means messages per request) |
| `--styled` | human text even when piped |

Output flags are mutually exclusive. `sync`, `auth`, `skill`, and `watch` print logs or NDJSON streams unaffected by piping (`sync --json` and `auth --json` still emit the summary envelope).

Errors go to stderr only (plain text on TTY, with a `hint: …` line when a recovery command applies; JSON in JSON modes):

```json
{"ok":false,"error":{"code":"not_found","kind":"not_found","message":"no saved chat is \"x\" (see `wacli chats`)","hint":"…"}}
```

| Exit | `code` | `kind` | Meaning |
|---:|---|---|---|
| `0` | | | success |
| `1` | `usage` | `usage` | invalid flags or arguments |
| `1` | `error` | `other` | other failure (including forwarded sync error) |
| `1` | `not_installed` | `unavailable` | `open` could not find `messages` on `PATH` |
| `1` | `sent` | `other` | `draft send`: sent on wire, failed locally afterward; draft removed, do not resend |
| `1` | `changed` | `other` | `draft send/edit --rev`: revision mismatch; nothing sent or changed |
| `2` | `not_found` | `not_found` | no matching saved chat or draft |
| `3` | `not_linked` | `auth` | account unlinked (`auth` required; systemd unit does not restart) |
| `4` | `halted` | `unavailable` | sync halted permanently (`doctor` says why; systemd unit does not restart) |
| `7` | `no_sync` | `unavailable` | `watch` found no running `sync --follow` |
| `8` | `ambiguous` | `usage` | ambiguous chat or account name; pass ID or `--account` |

### IPC & `GHOST_SOURCES`

One process holds the store lock at a time. While `sync --follow` runs, `send`, `edit`, `react`, `draft send`, `backfill`, `refetch`, `import`, `mark-read`, `archive`, `delete-chat`, `report-spam`, and `screener block` forward to it over `.send.sock` (Ctrl+C cancels the forwarded request), and `watch` streams from it. Read-only commands (`chats`, `messages`, `search`, `open`, `draft list|show`, `screener`, `doctor`) run anytime.

When `GHOST_SOURCES` points to a file, `chats` (top 50), `screener`, `messages`, `draft list`, `draft show`, and `search` (top 50; `id` ends with `#<message id>`) append one JSON line per shown chat/hit (under `--json` too):
`{"app":"wacli","id":"<account>/<chat>","how":"listed"|"read","title":"…","from":"…","at":<unix ms>,"text":"<first 300 chars>"}`.
Security: writes only to a regular file owned by the current user with no group/other read bits (created `0600`), skipping symlinks, pipes, and write errors silently. Action/status commands never write to `GHOST_SOURCES`.

## Accounts

Each linked account has `<dir>/<account>/` (its number until renamed) and `<store>/<number>/session.db`. `--account <number|folder>` (`WACLI_ACCOUNT`) matches numbers in any formatting and folder names case-insensitively.

- Unneeded with one linked account (logged-out accounts stay listed for their folders but are not counted).
- With multiple linked accounts: required for `send`, `edit`, `react`, `backfill`, `refetch`, `import`, `mark-read`, `archive`, `delete-chat`, `report-spam`, `auth logout` (and for `messages`, `draft`, `screener` when names collide); optional filter for `chats`, `search`, `draft list`, `screener`, `doctor`, `watch`. `sync` serves all linked accounts.
- Rename an account folder only with sync stopped ([folders.md](folders.md#accounts)).

## auth

```bash
wacli auth [--phone +NUMBER] [--history-days N] [--idle-exit 3m]
wacli auth logout [--account A]
```

Links as a companion device (QR code or `--phone` pairing code) and requests **full** history during handshake (requires `wacli auth logout` first to relink an existing link). Stop `wacli-sync` before running and restart after. Refuses already-linked accounts; relinking a logged-out account reuses its folder. Keep the phone online until batches finish (`--idle-exit`).

`auth logout` unlinks the account (stop `wacli-sync` first); chat folders stay intact and resume on future `wacli auth`.

## sync

```bash
wacli sync [--follow] [--idle-exit 30s]
```

Saves live messages, offline backlog, edits, deletes, group updates, and media for all linked accounts; sweeps expired disappearing messages on start, every 30s, and on exit (pausing if local clock is >1 day ahead of server time). One-shot mode exits on idle (`--json` outputs summary or account list).

`--follow` serves all accounts in one process (the `wacli-sync` unit). If one account unlinks or halts, others continue; when the last account fails, exits `3` (unlinked) or `4` (halted: session takeover, temp ban, outdated client; check `wacli doctor`).

With `--follow`, writes bar status JSON to `$XDG_RUNTIME_DIR/messages/whatsapp.json` on change and every 30s (removed on clean exit); `tgcli` and `sigcli` write `telegram.json` and `signal.json` in the exact same schema (fields are append-only for compatibility):

```json
{"at":1764300000,"folder":"/home/alex/WhatsApp","accounts":[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee","at":1764299940,"id":"14155550100@s.whatsapp.net","from":"Dana Lee","kind":"text","text":"at one"}],"waiting":1,"screener":[{"name":"+62 811-1111-111","at":1764298000,"id":"6281111111111@s.whatsapp.net"}]}]}
```

- `at`: unix seconds (stale if >2 min old).
- `accounts[]`: `name` (folder), `state` (`connected|connecting|unlinked|stopped`), `unread` (unmuted, unarchived, let-in chats with messages arrived since linking).
- `chats[]` (optional, up to 20, newest first): `name` (<=80 chars), `at` (unix s), `id`, `from`, `kind`, `text` (<=120 chars, omitted for uncaptioned media; refreshed every 30s so expired messages clear).
- `waiting` / `screener[]` (optional): Screener count and `name`/`at`/`id` only (no message text, excluded from `unread`).

## backfill

```bash
wacli backfill --chat <name|number|JID> | --all [--account A] [--count 50] [--requests 1000] [--wait 1m]
```

Requests older history page by page in phone page order (filling mid-chat gaps), checkpointing progress per chat until the phone reports complete. Requires phone online; `--all` aborts (exit 1) if the first 3 chats get no reply or connection drops.

## refetch

```bash
wacli refetch [--chat <name|number|JID>] [--account A] [--again] [--count 50] [--wait 30s]
```

Asks the phone (never the chat) about empty lines (nothing after sender's name), fills recoverable messages, and caches types (`album`, `deleted`, `not on phone`, `no answer`, or raw WhatsApp field name) in `.wacli/refetched.json`. Rarely needed manually: new empty lines are classified immediately, and `sync --follow` auto-fetches legacy ones 5 at a time whenever WhatsApp is active on the phone.

## import

```bash
wacli import "WhatsApp Chat - Maya.zip" [--chat <name|number|JID>] [--account A]
wacli import [ChatStorage.sqlite] [--account A]
```

Idempotently merges an iPhone export (zip or folder), matching existing entries by sender, timestamp (+/-2s), and content, and backfilling `… omitted` media. Uses the account's locked date format and local TZ; if the export used another TZ, stop sync and run with `TZ=<zone> wacli import …` to avoid duplicating lines. Skips lines matching 90-day disappearing tombstones; other imported lines carry no timers and remain permanently.

The second form reads the WhatsApp app's own database (on a Mac without a path: the installed app's) and adds every chat with its files, by message ID. It leaves out view-once media, kinds it can't read, and the last 90 days of chats where messages are, or may be, set to disappear, and refuses a database of another account. It needs no connection, but the sync must be stopped. `--json` gives `chats`, `added`, `already_saved`, `files`, `unreadable`, `left_out` and `left_out_chats`. See [mac.md](mac.md#whatsapp).

## chats

```bash
wacli chats [--query text] [--limit 50] [--account A] [--json]
```

Lists saved chats (up to `--limit`, default 50 newest-first when truncated; `--limit 0` for all). `--json` includes `path` (`sigcli` also adds `mirror_path` for its key-free `chats/<chat>/_chat.txt` mirror), `history_complete`, and the shared cross-tool fields (`watch.Listed`): `id` (JID), `unread` (includes muted/archived), `muted` (unread AND muted/archived), `archived`, `screen` (`in|waiting|out`), `last_from`, `last_from_me`, `last_kind`, `last_text`. When truncated, `meta` reports `{total, more, limit}`.

## messages

```bash
wacli messages --chat <name|number|JID> [--account A] [--limit 50] [--before <unix ms>] [--json]
```

Prints saved messages oldest first (`--limit 0` for all). Paginate backward by passing the oldest `at` to `--before` (boundary second repeats; deduplicate by `id`). `--json` emits `watch` objects (`kind`: `text|media|system|delete`; edited messages appear once with latest text; `tgcli` and `sigcli` add `reactions` and `quote`, see [react](#react) and [send](#send)). Offline; never marks read.

## search

```bash
wacli search [words] [--exact "phrase"] [--any "words"] [--none "words"] [--from <name|number|me>]
             [--chat <name|number|JID>] [--account A] [--since T] [--before T] [--limit 25] [--all]
```

Offline full-text search across saved messages (text + captions only; case-insensitive substring match; excludes system/deleted lines), newest hits first. `--since`/`--before` accept `YYYY-MM-DD` (local midnight; `--before` excludes that day), RFC 3339, or unix ms. `--json` emits `watch` objects + `meta.more`. Opens chats newest-first and stops early once remaining chats are older than collected hits (`tgcli` streams `result.json`; `sigcli` scans `main.jsonl` linearly since lines are not time-ordered).

## open

```bash
wacli open [<account folder>/<chat id>[#<message id>]]
```

Focuses or launches the [Messages app](app.md) at the given chat (or search hit `#<message id>`, using unix ms `at` when a message lacks an ID; identical in `tgcli`/`sigcli`). Validates the saved chat (or pending unsaved-recipient draft in `wacli`/`tgcli`) offline, builds `messages:chat/<messenger>/<account>/<chat>[/<message>]`, and returns immediately (`not_installed` if `messages` is missing). No chat ID contains `/` or `#`, and no account folder contains `/`. Showing a let-in chat in Messages marks it read (waiting Screener chats stay unread); use `messages` for silent reading. `--json`: `{"id","account","chat","message","name","link"}`. Writes nothing to `GHOST_SOURCES`.

## mark-read

```bash
wacli mark-read --chat <name|number|JID> [--account A]
```

Marks up to 200 messages after your own last message as read on WhatsApp (clears phone/bar unread and sends read receipts per WhatsApp settings; groups always show read). Only explicit `mark-read` marks chats read.

## archive

```bash
wacli archive --chat <name|number|JID> [--undo] [--account A]
```

Archives or unarchives (`--undo`) the chat across devices (silently; keeps folder intact; unarchives on new message unless "Keep chats archived" is enabled). Names the newest saved message to WhatsApp. `--json`: `{"chat","archived"}`. Same in `tgcli`; absent in `sigcli` ([signal.md](signal.md)), `gmsgcli` and `imsgcli`.

## delete-chat

```bash
wacli delete-chat --chat <name|number|JID> [--account A]
```

Deletes the chat on WhatsApp across all devices (leaving active groups first, which notifies the group), then permanently deletes its local folder, index, `.wacli/deleted/<folder>`, pending media, Screener entry, draft, and unread state, and emits `watch` `gone`. No undo. Fails without local changes if WhatsApp rejects; refuses self-chat, `status@broadcast`, channels, and unsaved chats. `--json`: `{"chat","deleted":true,"left":bool}`. Live remote `deleteChat` mirrors locally up to its timestamp (link-time history replays and "Clear chat" do not). Same command in `tgcli` and `sigcli`.

## report-spam

```bash
wacli report-spam --chat <name|number|JID> [--account A]
```

Blocks the contact (1:1 chats; groups are left without blocking; if block fails, nothing is deleted) and deletes the chat like `delete-chat`. **WhatsApp is not told it was spam** (`reported: false`; whatsmeow lacks a report API and custom packets risk bans). `--json`: `{"chat","reported":false,"blocked":bool,"deleted":true,"left":bool}`. (`tgcli` reports to Telegram; `sigcli` reports up to 3 recent synced messages.)

## screener

```bash
wacli screener [--refused] [--account A] [--json]
wacli screener approve|refuse|block <chat>...
```

Holds new chats begun by unknown senders (non-contacts or groups you were added to after linking) out of unread counts and the bar while still saving them normally. Existing chats, history/backfill, address-book contacts, and chats you write in from any device are let in automatically. `block` also blocks 1:1 senders on WhatsApp (`approve` does not unblock). Stored in `.wacli/screener.json`; if unreadable, fails open for reads and refuses writes until fixed/removed.

## draft

```bash
wacli draft create [--account A] --to <chat> --message "text" | --file path [--caption "text"] [--reply-to <msg-id>]
wacli draft list [--account A]
wacli draft show <id>
wacli draft edit <id> [--rev R] [--message "text" | --caption "text"] [--file path] [--reply-to <msg-id>]
wacli draft send <id> [--rev R]
wacli draft delete <id>...
```

Shared across all three tools (`id` is `<account folder>/<chat id>`, or `<chat id>` if unambiguous). One draft per recipient (`draft create` overwrites and sets `"replaced": true`). `wacli` also accepts unsaved phone numbers (`+14155551212`) or JIDs, and `tgcli` accepts unsaved `@username` or `+phone` targets (stored local-only until sent); `sigcli` requires a saved chat because Signal cannot look up unknown numbers or send before observing a chat's disappearing-messages timer. Files are stored by path and read on send. Across all three tools, `--reply-to <msg-id>` quotes a saved message in the same chat (`draft edit --reply-to ""` clears it; `tgcli` also syncs the reply target with Telegram cloud drafts).

- **Concurrency & at-most-once**: `draft send` pops the draft under lock before sending and restores it on send failure. Passing `--rev` checks and pops/edits atomically, failing with code `changed` if modified meanwhile. If sending succeeds on the wire but local saving fails afterward, the draft is **not** restored and exits `1` with code `sent` (never resend).
- **Storage**: local-only in `drafts.json` for `wacli` and `sigcli`; text drafts sync with Telegram in `tgcli` (`"cloud": true`; see [telegram.md](telegram.md#draft)).
- `draft list --json` rows: `{"id","account","chat","name","text","file","reply_to","at","cloud","rev"}` (`reply_to` omitted when empty).

## send

```bash
wacli send text [--account A] --to <recipient> --message "text" [--message-escapes] [--reply-to <msg-id>]
wacli send file [--account A] --to <recipient> --file path [--caption "text"] [--reply-to <msg-id>]
wacli send draft <path.md> [--account A] [--dry-run] [--keep]
```

`--to` takes a phone number, JID, or saved chat name. Images/video/audio send natively; other files send as documents. Across all three tools, `--message-escapes` expands `\n`, `\r`, `\t`, and `--reply-to <msg-id>` sends a quoted reply to any saved text or media message (yours or theirs) in the same chat: `tgcli` saves `reply_to_message_id` in `result.json`, `sigcli` saves `quote` in `main.jsonl` (both expose `quote` in `messages`/`watch`), while `wacli` is send-only (`_chat.txt` omits quotes to match iPhone exports, and group messages from others without a recorded sender JID are refused).

### File-based Markdown drafts

Shared across `wacli`, `tgcli`, and `sigcli`, `send draft` reads a standalone `.md` file (e.g. `~/WhatsApp/Drafts/maya.md`, `~/Telegram/Drafts/maya.md`, `~/Signal/Drafts/maya.md`) with YAML frontmatter:

```markdown
---
to: Maya
account: +1437...   # optional; CLI --account overrides
file: ~/Downloads/invoice.pdf   # optional; body becomes caption when set
reply_to: 3EB0...   # optional; message ID in the same chat to quote
---

Are you free at 3pm?
```

- `--dry-run` validates frontmatter, attachment path, and recipient resolution without sending or deleting the file.
- Dispatches through the exact same `send` pipeline (preserving WhatsApp/Signal disappearing-timer guards and `sent` point-of-no-return semantics). Deletes `<path.md>` on confirmed send or on code `sent` (so it can never be sent twice) unless `--keep` is passed; leaves `<path.md>` untouched on normal failure. Never writes to `GHOST_SOURCES`.

### Disappearing timer

Groups query WhatsApp live on every send (refusing on failure). 1:1 chats use the last known timer from linking, a timer change, a timed message, or an untimed message sent from your phone (which confirms off; incoming untimed messages prove nothing). If unknown (e.g. accounts linked before 0.28), sends without a timer and emits a `warning` (toggle or re-apply the timer on your phone while `wacli-sync` runs to record it).

## edit

```bash
wacli edit [--account A] --chat <name|number|JID> --id <message-id> --message "text" [--message-escapes]
```

Edits your own recent text message (no files) for everyone and updates `_chat.txt`. Windows: WhatsApp ~15 min (20 min protocol), Telegram 48h (Saved Messages unlimited), Signal 24h / 10 edits (Note to Self unlimited). `--json`: `{"chat","id","edited":true}`.

## react

```bash
wacli react [--account A] --chat <name|number|JID> --id <message-id> --emoji 👍
wacli react [--account A] --chat <name|number|JID> --id <message-id> --remove
```

Reacts to a message (yours or theirs) for everyone in the chat, replacing any reaction of yours on it; `--remove` takes yours back. `--emoji` takes one emoji (skin tones, flags, keycaps and ZWJ sequences count as one), not words. `--json`: `{"chat","id","emoji"}` (`emoji` is `""` after `--remove`). Refuses system lines and deleted messages.

- **WhatsApp**: send-only. Reactions are never saved, not even yours: `_chat.txt` has no place for them, matching the iPhone export. A group message from someone else is refused if its sender's JID was not recorded (WhatsApp needs it to place the reaction).
- **Telegram**: a chat may allow only some reactions (`REACTION_INVALID` is a usage error); the usual ones are 👍 ❤️ 🔥 🤣 😢 🙏. Telegram names emoji without U+FE0F (`❤`, not `❤️`). `result.json` updates at once.
- **Signal**: any emoji; `main.jsonl` updates at once.
- **Google Messages**: RCS messages only; kept in `.gmsgcli/details/`.

`messages` and `watch` from `tgcli`, `sigcli`, `gmsgcli` and `imsgcli` carry a message's reactions as `reactions`: `[{"emoji":"👍","count":2,"from":["Sam Lee","You"],"mine":true}]` (omitted when none). `from` lists the names the file holds, which may be fewer than `count`; `mine` marks yours. Telegram custom emoji are left out; a paid reaction shows as ⭐.

## watch

```bash
wacli watch [--since <unix ms>] [--chat <name|number|JID>] [--account A] [--include-mine] [--exit-on-first] [--timeout <duration>]
```

Streams one JSON line per live new, edited, reacted-to, or deleted message (or deleted chat) after it is written to disk:

```json
{"source":"whatsapp","account":"Personal","id":"3EB0C1…","thread":"6281111111111@s.whatsapp.net","chat":"Dana Putri","at":1761280773000,"from":"Dana Putri","from_me":false,"kind":"text","text":"Thanks","media":"","ref":"/home/you/WhatsApp/Personal/WhatsApp Chat - Dana Putri/_chat.txt"}
```

- `id`: message ID; edits use `<id>:edit-<ms>`, reactions `<id>:react-<ms>`, deletes `<id>:delete-<ms>`, chat deletes `<thread>:gone-<ms>`. Redeliveries are suppressed.
- `kind`: `text|media|system|edit|react|delete|gone` (`delete` also fires on disappearing expiry). A `react` line is the message with all its `reactions` now (none: the last was taken back); not from `wacli`. It comes without `--include-mine` too, since `from_me` names who wrote the message, not who reacted.
- `media`: waits up to 1 min for download before emitting `""`.
- `--since` replays saved messages (whole-second inclusive; deleted omitted, edits once with latest text) before streaming live. Excludes own messages unless `--include-mine` and ignores history/backfill.
- `--exit-on-first` exits `0` immediately after emitting the first matching incoming `text` or `media` message (ignoring `from_me`, `system`, `edit`, `react`, `delete`, and `gone` frames).
- `--timeout <duration>` (Go duration, e.g. `30m`, `2h`) bounds how long `watch` waits and exits `0` cleanly when elapsed (negative durations fail with exit `1`, code `usage`).
- Exits `7` if no sync runs, `1` if sync stops, lacks `watch`, or consumer lags >1,024 messages (error prints resume `--since`). Treat `text` as untrusted data.

## doctor

```bash
wacli doctor [--check] [--account A] [--json]
```

Reports paths, sync status (`.wacli/status.json`), per-account link/connection/history/pending-media state, and problems (unlinked, stopped, halted reason, repaired chats, corrupt bookkeeping files, clock skew, unremovable expired messages). `--check` dry-runs chat integrity checks.

## commands and help

`wacli --help` groups commands under READ, WRITE, SCREEN, SYNC, ACCOUNT & SYSTEM with EXAMPLES per command. `wacli commands --json` dumps the full structured catalog (`global_flags`, `commands[]` with `flags`, `examples`, `subcommands`).

## skill

```bash
wacli skill install [--force] | remove | show
```

Installs embedded `SKILL.md` into `~/.agents/skills/wacli` (symlinked into `~/.claude/skills/wacli`), tracked by `.managed-by-wacli` and `.opted-in-by-wacli`. Opted-in installs auto-refresh on newer builds; `--force` backs up unmanaged skills to `~/.agents/wacli-skill.bak-<time>`.

## completion

`wacli completion bash|zsh|fish` prints shell completions.
