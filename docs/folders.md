# Chat folders

`wacli` keeps every WhatsApp chat as an iPhone **Export chat -> Attach Media** folder (`_chat.txt` + media), updated live. No message database exists: the folders are the data.

## Layout

```
~/WhatsApp/                                   root (--dir, WACLI_DIR)
  .nosync                                     empty; tells Omacloud to skip this folder
  +15551234567/                               one folder per account (number until renamed)
    WhatsApp Chat - Maya/
      _chat.txt
      00000012-PHOTO-2025-10-24-05-33-09.jpg
      00000039-Restructuring Invoice - PT. Acme Holding.pdf
    WhatsApp Chat - Maya (+628110000000)/     name collision -> number suffix
      _chat.txt
    .wacli/                                   bookkeeping (not needed to read chats)
      account                                 account JID (tracks renamed account folders)
      chats.json                              JID -> folder, kind, names, deleting/cutting markers, repaired seconds
      date-format                             locked --date-format Go layout for this account
      index/<jid>.tsv                         row i <-> entry i: msg id, unix ts, from_me, sender JID
      index/<jid>.tsv.orphaned-<time>         index set aside when its chat folder vanished
      pending-media.json                      media download retry queue + given-up records
      no-file.json                            never-download markers (view-once, deleted disappearing)
      expiring.json                           active disappearing timers, 90d removal tombstones, last server time
      timers.json                             known 1:1 disappearing-message timers for `wacli send`
      *.corrupt-<time>                        unreadable bookkeeping files set aside (reported by `doctor`)
      refetched.json                          resolved empty-line types (`wacli refetch`)
      status.json                             sync health (written every 30s, read by `doctor`)
      unread.json / unread-quiet.json         unread state (quiet = muted or archived, excluded from bar)
      archived.json                           archived chats on phone
      screener.json                           waiting and refused chats
      drafts.json                             local unsent drafts (one per chat)
      deleted/<folder>/                       media moved aside when deleted for everyone
      names-scanned                           one-time historical naming pass marker
      tmp/                                    in-progress downloads and atomic temp files
~/.local/state/wacli/                         session store (--store, WACLI_STORE_DIR)
  accounts.json                               JID -> account folder, store folder
  +15551234567/session.db                     WhatsApp login + Signal keys (whatsmeow)
  pending/session.db                          in-progress `wacli auth` link
  LOCK                                        exclusive process lock over sessions
  .send.sock                                  IPC socket for running `sync --follow`
```

`.nosync` is written on initial creation and whenever any session-holding command (`sync`, `auth`, standalone writes) starts; write failures warn and continue.

### Accounts

- **Folder discovery**: named `+<number>` (`"+… (2)"` on collision). You may rename an account folder while `wacli-sync` is stopped; every command locates it via `.wacli/account`, and lock-holding commands persist the updated name in `accounts.json`.
- **Auth staging**: `wacli auth` pairs in `pending/`, creates the account folder once paired, and moves the session to `+<number>/` on exit (resumed by the next command if interrupted). Relinking a logged-out account reuses its folder and replaces its session.
- **Single-account migration**: upgrading from a flat top-level layout checkpoints `session.db` WAL, records pending moves in `accounts.json`, and renames session files (`session.db` last), listed chat folders, and `.wacli/` into `+<number>/` on the same filesystem (leaving unrelated files untouched; resumable if interrupted). Unlinked legacy sessions wait until `wacli auth` adopts them (`doctor` flags them otherwise).
- **Index**: exists only because WhatsApp addresses edits, deletes, and backfill anchors by message ID while `_chat.txt` has none. Row `i` of `index/<jid>.tsv` corresponds to entry `i` of `_chat.txt`.

## `_chat.txt` format (iOS)

Matched byte-for-byte against real iPhone exports (`internal/archive/testdata`, `WACLI_REFERENCE_EXPORT`):

- **Entries**: `[2025-10-24, 05:33:36] Sender: text` using the account's locked `--date-format` (default `2006-01-02, 15:04:05`) in local time at write time. Entries terminate with `\r\n`; embedded newlines are bare `\n`.
- **Attachments**: entry prefixed with U+200E; `‎<attached: NNNNNNNN-PHOTO-YYYY-MM-DD-HH-MM-SS.jpg>` (caption first on the same line). Kinds: `PHOTO .jpg`, `VIDEO .mp4`, `AUDIO .opus`, `STICKER .webp`, `GIF .mp4`; documents keep `NNNNNNNN-<name>` preceded by `<name> • ‎<n> pages`; contact cards are `NNNNNNNN-<name>.vcf`.
- **Sequence numbers (`NNNNNNNN`)**: 0-based entry position when first written, never renumbered (backfill or expiry removals can leave gaps; filename collisions get `-2`, `-3`, …). Imported files keep export names.
- **System lines**: attributed to the chat name, prefixed with U+200E (`‎You created group “…”`, `‎Messages and calls are end-to-end encrypted…`, `‎Voice call, ‎‎32 min • ‎3 joined`).
- **Edits, deletes, mentions, locations**: edits append `‎<This message was edited>`; deletes read `‎This message was deleted.` / `‎You deleted this message.`; mentions use `@⁨Name⁩` (U+2068 … U+2069); locations use `‎Location: https://maps.google.com/?q=<lat>,<lng>`.
- **Senders**: contact name, else `~ Profile name`, else phone number; own messages use your profile name. Newly learned names rewrite previously written numbers.
- **Omitted by format**: reactions (including those `wacli react` sends), quoted replies, read receipts, starred state, and disappearing-timer change notices are not stored.
- **View-once media**: `‎image omitted`, `‎video omitted`, or `‎audio omitted` (no caption, never a file). WhatsApp help states view-once messages are omitted from exports; a real iPhone export containing them under `WACLI_REFERENCE_EXPORT` would confirm exact wording. View-once text renders empty after the sender's name.

### Content the sender made disappear

- **View-once media** is never downloaded or saved (a local file breaks single-viewing and leaks into backups, and there is no reliable deletion signal).
- **Disappearing messages** are kept while alive on your devices and deleted completely (media included) at expiry, since users often enable chat timers globally and read them freely during their lifetime.
- `wacli send` attaches the chat's timer ([commands.md](commands.md#send)). Data saved before this rule lacks metadata and is not retroactively cleaned up.

## How chats stay current

`wacli sync --follow` is the sole live writer (mutating commands forward over `.send.sock`). History sync writes batch per chunk (`Hold`/`Flush`).

- **Append vs atomic rewrite**: newest entry in a chat appends directly to `_chat.txt` and `index/<jid>.tsv`. Out-of-order inserts (backlog, history, backfill), edits, deletes, or write failures rewrite both atomically from in-memory state (`tmp/` + `rename`). Duplicates by ID are ignored (except filling an empty line or re-queueing unqueued omitted media).
- **View-once media**: written as `‎<kind> omitted` and recorded in `no-file.json`; never downloaded by redelivery, `refetch`, `backfill`, or `import`. If `no-file.json` is corrupt, it is set aside (`doctor` warns) and all prior uncaptioned photo/video/audio lines are treated as view-once to fail safe.
- **Disappearing messages (`expiring.json`)**: expiry timestamp (`sent + timer`, or 90d fallback if unreadable; for history sync, `max(sent + timer, ephemeralStartTimestamp + timer, ephemeralExpirationTimestamp)` so wacli never deletes earlier than the phone) is persisted before writing `_chat.txt`. Sweeps run on start, every 30s, and on exit (in `sync` and `auth`): expired entries vanish from `_chat.txt` and the index with no notice, and their files are deleted (not moved to `.wacli/deleted/`). Messages arriving already expired are dropped; existing unsaved-timer entries never gain a timer; orders/invoices/payments are exempt; "Keep" messages stay until unkept (out-of-order keeps remembered 24h); deleted-for-everyone disappearing messages delete media immediately and keep the deleted notice until expiry. Removed messages leave a 90-day tombstone (ID + timestamp + sender/content hash) blocking redelivery and re-import.
- **Removal safety guards**:
  - *Identity check*: before removing an expired line, wacli verifies that its second was never index-repaired (`chats.json`), the sender matches, the recorded content hash matches (updated on edit/delete/fill), and no non-due look-alike shares that second and sender (matching due look-alikes like albums all go). Failed checks hold the line and warn in `doctor`.
  - *Clock-skew guard*: if local clock is >1 day ahead of WhatsApp server time (tracked from message/receipt timestamps + monotonic elapsed time, or login server time within a week offline), all expiry removals and expired-arrival drops pause until confirmed (`doctor` warns).
- **Media downloads**: initially written as `‎<kind> omitted` and queued in `pending-media.json`. Workers fetch from WhatsApp CDN or request phone re-upload, rewriting to `‎<attached: …>`; failures retry after 15m and 2h, then stay omitted (`wacli import` can fill gaps).
- **Edits & deletes**: only the original sender may edit/delete (plus group admins for group deletes); live edits for unsaved messages are ignored. Delete-for-everyone rewrites the line and moves media to `.wacli/deleted/<folder>/`. Reactions, receipts, typing, and presence are ignored.
- **Chat renames & new chats**: new chats start as number folders until names arrive, then rename once; group renames emit a system line and keep the folder path stable.
- **Deleting a chat (`delete-chat` / `report-spam`)**: after WhatsApp accepts (leaving groups first), `chats.json` marks the chat `deleting` (crash-resumable), removes the folder, index (and orphaned indexes), `.wacli/deleted/<folder>`, `chats.json`, `no-file.json`, `pending-media.json`, `refetched.json`, Screener entry, draft, and unread state, records disappearing tombstones in `expiring.json`, keeps `timers.json`, and emits `watch` `gone`.
- **Remote `deleteChat` (live app-state only)**: removes entries up to the delete timestamp. If nothing remains, deletes the chat as above; if newer messages exist, marks `cutting` in `chats.json` until `_chat.txt` and index are atomically rewritten, deleting old media and emitting `watch` `delete` per removed entry. Full-sync replays at linking and phone "Clear chat" are ignored. A new message starts a fresh chat (screened if sender is unknown); self-leave notices and stale backfill/refetch pages never recreate deleted chats.
- **Index repair**: if `_chat.txt` and `index/<jid>.tsv` disagree (crash or manual edit), load rebuilds the index by pairing in timestamp order; unpaired entries stay readable but cannot be edited/deleted remotely (`doctor` lists affected chats).

## Gaps and reading

- Offline backlog replays on reconnect. `wacli backfill` walks backward in phone page order (filling mid-chat gaps); `wacli import <export.zip>` merges phone exports by time, sender, and text (imported messages carry no timers and stay permanently).
- Read directly with `cat`, `grep -r`, or `tail -F _chat.txt` (capital `-F`: edits atomically replace the file).
- **Signal clean per-chat mirror**: `sigcli` keeps `~/Signal/<account>/main.jsonl` untouched in Signal's native export format and maintains a strictly key-free per-chat readable text mirror at `~/Signal/<account>/chats/<chat>/_chat.txt` (same `[YYYY-MM-DD, HH:MM:SS] Sender: text` style; see [signal.md](signal.md)).
- **File-based Markdown drafts**: standalone `.md` drafts (e.g. `~/WhatsApp/Drafts/maya.md`, `~/Telegram/Drafts/maya.md`, `~/Signal/Drafts/maya.md`) live outside chat folders and send via `<tool> send draft <path.md>` ([commands.md](commands.md#send)).
