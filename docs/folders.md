# Chat folders

wacli keeps every WhatsApp chat as a folder shaped exactly like an iPhone
"Export chat → Attach Media" export, and keeps those folders current while
messages keep arriving. There is no message database: the folders are the data.

## Layout

```
~/WhatsApp/                                   the WhatsApp folder (--dir, WACLI_DIR)
  .nosync                                     empty: has Omacloud leave the folder out (see below)
  +15551234567/                               one folder per account: its number until renamed
    WhatsApp Chat - Maya/
      _chat.txt
      00000012-PHOTO-2025-10-24-05-33-09.jpg
      00000039-Restructuring Invoice - PT. Acme Holding.pdf
    WhatsApp Chat - Maya (+628110000000)/     name collision → number suffix
      _chat.txt
    .wacli/                                   bookkeeping, never needed to read chats
      account                                 the account's JID: how a renamed folder is found
      chats.json                              JID → folder, chat kind, names (and a deletion or cut in flight)
      date-format                             the --date-format its lines are written in (used from then on)
      index/<jid>.tsv                         one row per _chat.txt entry, same order:
                                                msg id, unix ts, from_me, sender JID
      index/<jid>.tsv.orphaned-<time>         index set aside when a chat folder went missing
      pending-media.json                      media not downloaded yet (keys to retry), and media given up on
      no-file.json                            messages that never get a file: view-once media, and
                                                disappearing messages deleted for everyone
      expiring.json                           disappearing messages in the folders and when each goes;
                                                the ones removed, for 90 days, so they can't come back;
                                                the last time WhatsApp's server gave
      timers.json                             each one-to-one chat's disappearing-messages timer as last
                                                told (at linking, by a change, by a message carrying one):
                                                what `wacli send` puts on a message
      *.corrupt-<time>                        a bookkeeping file found unreadable, set aside
      refetched.json                          empty lines whose type the phone told (`wacli refetch`)
      status.json                             written by a running sync; read by `wacli doctor`
      unread.json                             chats with messages not yet read on any device (the bar widget)
      unread-quiet.json                       unread chats that are muted or archived (left out of the bar)
      archived.json                           chats in WhatsApp's archive
      screener.json                           chats waiting in the Screener for a yes or a no, and the refused ones
      drafts.json                             messages written and not sent yet (`wacli draft`), one a chat
      deleted/<folder>/                       media of messages later deleted for everyone
      names-scanned                           marks the one-time pass that named old chats
      tmp/                                    downloads and file writes in progress
~/.local/state/wacli/                         session store (--store, WACLI_STORE_DIR)
  accounts.json                               each account: JID, account folder, store folder
  +15551234567/session.db                     an account's WhatsApp login + Signal keys (whatsmeow)
  pending/session.db                          a link in progress, before its number is known
  LOCK                                        held by the one process using the sessions
  .send.sock                                  where a running sync takes send/backfill/refetch/import/mark-read/
                                                archive/delete-chat/report-spam/block/watch
```

Everything under an account folder is laid out as the WhatsApp folder was before
accounts: each account is complete on its own, with its own
`.wacli/`.

The empty `.nosync` file at the top keeps
[Omacloud](https://github.com/ferdousbhai/omacloud) from syncing or backing
up the folder: WhatsApp keeps these messages itself. wacli puts it there
when the first account makes the folder, and again whenever a command that
holds the sessions starts (`sync`, `auth`, and `send`, `backfill`, `refetch`
or `import` run without a sync), so older folders get it too.
If it can't be written, wacli says so and goes on.

### Accounts

- An account folder is named after the account's number (`+15551234567`; `"+…
  (2)"` if a folder that isn't this account's has the name). The owner may
  rename it. `accounts.json` records the name; when that folder's
  `.wacli/account` doesn't name the account, wacli looks through the WhatsApp folder's
  folders for the one that does. Every command follows a rename; one that takes
  the store lock (sync, send, backfill, …) also records it, logging the
  change. Stop the sync before renaming, since the running one keeps writing
  to the path it started with.
- A new account (`wacli auth`) pairs in `pending/`; once paired, its account
  folder is made and history goes there. When auth ends, the session moves to
  `+<number>/` (finished by the next command if auth was interrupted).
  Relinking an account that was logged out reuses its folder; the unlinked
  old session is replaced.
- Upgrading from the single-account layout (`session.db` at the top of the
  store, chat folders and `.wacli/` at the top of the WhatsApp folder): under the
  store lock, wacli reads the session's JID (checkpointing its WAL), records
  the account in `accounts.json` with what is still to move, then renames the
  session files into `+<number>/` (the database last) and the chat folders
  `chats.json` lists, then `.wacli/`, into the account folder. Only renames
  from the top of the store or WhatsApp folder into a folder inside it (the same
  filesystem); nothing is copied or
  deleted, and other files at the top of the WhatsApp folder stay. An interrupted
  move is finished by the next command (the record says what's left); a
  finished one does nothing. Read-only commands do it too, unless another
  wacli (an older sync) holds the lock: they then say to restart it.
- An unlinked single-account session has no number to move under: its chat
  folders stay at the top until `wacli auth` links the first account, which
  takes them (relinking used to continue the same folders). `doctor` reports
  them otherwise.

The index exists only because WhatsApp refers to earlier messages by ID (edits,
deletes, backfill anchors) and the export format has no IDs. Row *i* of the
index describes entry *i* of `_chat.txt`.

## `_chat.txt` format (iOS)

Matched against a real iOS export (`internal/archive/testdata`).

- Entry: `[2025-10-24, 05:33:36] Sender: text`, with date format from the phone's
  locale (`--date-format`, default `2006-01-02, 15:04:05`), local time zone.
- Entries end in `\r\n`; newlines inside a message are bare `\n`.
- Attachment: `‎<attached: NNNNNNNN-PHOTO-YYYY-MM-DD-HH-MM-SS.jpg>`, caption
  first on the same line; the entry line itself is prefixed with U+200E.
  Kinds: PHOTO .jpg, VIDEO .mp4, AUDIO .opus, STICKER .webp, GIF .mp4;
  documents keep their filename (`NNNNNNNN-<name>`) and are preceded by
  `<name> • ‎<n> pages`; a shared contact is its card, `NNNNNNNN-<name>.vcf`.
- `NNNNNNNN` is the entry's 0-based position when it was first written and
  never changes afterwards (a later backfill, or the removal of a
  disappearing message before it, can make numbers non-monotonic; a name
  already taken gets `-2`, `-3`, … so no entry's file is ever replaced).
  Files merged by `import` keep the export's own names.
- System lines are attributed to the chat name and prefixed with U+200E:
  `‎You created group “…”`, `‎Messages and calls are end-to-end encrypted…`,
  `‎Voice call, ‎‎32 min • ‎3 joined`.
- Edited: `text ‎<This message was edited>`. Deleted: `‎This message was
  deleted.` / `‎You deleted this message.`
- Mentions: `@⁨Name⁩` (U+2068 … U+2069).
- Locations: `‎Location: https://maps.google.com/?q=<lat>,<lng>`.
- Senders are the names in your contacts; people not in them appear as
  `~ Profile name` or as their number, as on the phone. Your own messages use
  your profile name. Names learned later replace numbers already written.
- Reactions, quotes, receipts, starred state: not exported, not stored.
- View-once photo, video or voice note: `‎image omitted`, `‎video omitted`,
  `‎audio omitted` (the line of an export without media), with no caption and
  never a file. This wording is a choice: WhatsApp's help says view-once
  messages are not exported, and no public description or sample of an
  iPhone export shows what its `_chat.txt` holds at that place (a line of
  its own, an empty line, or nothing). An iPhone export of a chat holding a
  view-once photo, video and voice note, checked with
  `WACLI_REFERENCE_EXPORT`, would settle it. A view-once text is a line with
  nothing after the sender's name.
- Disappearing messages are written like any other message, and their line
  is taken out again when their time is up (see below). The notices about
  the timer itself ("… turned on disappearing messages …") are not written,
  as before.

### Content the sender made disappear

View-once media and disappearing messages are treated differently, on
purpose. A view-once photo is meant to be seen a single time with nothing
kept; a file in a folder can be opened again, copied, and picked up by
whatever syncs or backs up the folder, so wacli never saves it at all. There
is also no clean moment at which it could be deleted: it goes when it is
opened on the phone, or after about two weeks unopened. A disappearing
message is freely readable for its whole life, so wacli keeps it while it
exists and removes it, media included, when its time is up; people who turn
the timer on for every chat still get their current conversations.

What `wacli send` sends carries the chat's timer (see `commands.md`), so it
disappears on the other phone and from the folder like any other message
there.

What was saved before wacli did this stays as it is: it recorded neither
which messages were view-once nor which carried a timer, so nothing on disk
can be told apart and nothing is cleaned up afterwards.

## How chats stay current

`wacli sync --follow` (normally a systemd user service) is the only writer.

| Event | What changes on disk |
|---|---|
| New message, newest in chat (the normal case) | One rendered entry is appended to `_chat.txt` with a single `write` (fast path), one row appended to the index. |
| New message older than the last entry (offline backlog, history sync, backfill) | Entry is inserted in timestamp order; `_chat.txt` and index are rewritten to a temp file and renamed over the original, so readers never see a partial file. |
| Same message again (history overlap, redelivery) | Kept once: its ID is already in the index. Only an entry saved empty gets the text, and media still "omitted" but no longer queued is queued again. |
| View-once photo, video or voice note | The entry is written as `‎image omitted` (or video, audio) and marked in `no-file.json`. Nothing is queued or downloaded, and nothing later gives it a file: not a redelivery, `refetch`, `backfill`, nor an `import` of an export that holds one. If `no-file.json` is ever found unreadable it is set aside (`wacli doctor` says so) and, to stay safe, every photo, video or voice-note line without a caption from before then is treated as view-once: it never gets a file. A view-once photo that wacli 0.27 had queued but not yet downloaded can't be told from an ordinary one (that version recorded nothing): it is dropped from the queue the first time WhatsApp delivers the message again, and may otherwise still be tried. |
| Message with a disappearing timer | Saved like any other, and its time (when it was sent plus its timer, as WhatsApp counts: "24 hours, 7 days, or 90 days after they are sent") is recorded in `expiring.json` before the entry is written. When the time is up the entry is removed: its line leaves `_chat.txt` (no "deleted" notice), its row the index, its file is deleted (not moved to `.wacli/deleted/`), a download still running is dropped. What is due is removed when a sync or `auth` starts, every 30 seconds while it runs, and once more before it exits, so time spent switched off loses nothing. The timer is the message's own (`ContextInfo.expiration`, or the duration history gives with it); one sent as disappearing whose timer can't be read gets 90 days, WhatsApp's longest. |
| Disappearing message arriving after its time (history, a backlog after a long time offline) | Not saved. |
| A message already in the folder arriving again with a timer (a redelivery, history, an edit, anyone reusing its ID) | Nothing changes: a time is recorded only at the moment a message is first saved. What is in the folder without one never gets one, so what an earlier wacli saved stays. |
| History telling when the phone itself removes a message | The latest of: when it was sent plus its timer, the phone's own start of the count plus the timer (`ephemeralStartTimestamp`), and the phone's own expiry time (`ephemeralExpirationTimestamp`). wacli is never earlier than the phone: late keeps a message a little longer, early would delete what the phone still shows. |
| Order, invoice or payment message in a chat with a timer | Kept: the phone exempts orders from the timer, and invoices and payments are treated alike. |
| Disappearing message kept in the chat ("Keep") | Stays past its timer, as on the phone, until that is undone (a "keep" arriving before its message is remembered for a day). |
| Disappearing message deleted for everyone | `‎This message was deleted.` until its time, then removed like the others; its media is deleted at once. |
| A removed message again (redelivery, history, a delete naming it, its line in an `import`) | Ignored: its ID, and what tells its line in an export (time, and a hash of sender and content), are remembered for 90 days after the removal. |
| The time comes, but wacli can't be sure the line saved under the message's ID is that message | Nothing is removed, the time stays due, and `wacli doctor` says how many such messages there are (the log names their chat and time). After a crash between the two files' writes, or a hand edit, lines and IDs are paired again by their times, and within one second an ID can end up on another message's line; a removal is for good. So a line is removed only if: its second is not one where such a pairing ever happened (recorded in `chats.json`, for good); it carries the sender's name (the one it was written with, or the sender's name now); it shows what was recorded for the message (a hash of its content, kept with its time and renewed whenever wacli changes the line: an edit, a delete for everyone, an empty line filled in; the same whether its file is there yet or not); and no other line of that second from the same sender shows the same and stays (look-alikes that are all due, like an album's photos, all go). |
| The computer's clock is more than a day ahead of WhatsApp's server's time as far as known | Nothing is removed, and nothing arriving is dropped as expired, until the time is confirmed; `wacli doctor` says so. A clock set forward by mistake would otherwise remove every disappearing message at once. The server's time is what it last stamped on a message or receipt plus the time passed since by the clock that can't be set, saved every 30 seconds, so a sync that restarts knows it however quiet the account. After time switched off it comes from the connection itself (the time on the server's answer to the login, which whatsmeow shows only up to whole weeks, so it is believed when less than a week has passed), and after more than a week off from the first message or receipt. A day is the shortest timer WhatsApp offers and more than any time-zone mistake. The guard only ever delays a removal. |
| Media message | The entry is written as `‎image omitted` (or video, audio, …) and the file is queued in `pending-media.json`. A download worker fetches it (from WhatsApp's servers, else by asking the phone to re-upload) and rewrites the entry to `‎<attached: …>`. A failed download is tried twice more (after 15 minutes, then 2 hours), then given up; media the phone no longer has, or that is given up on, stays "omitted" (`wacli import` of a phone export can fill it in). |
| Edit | Entry located through the index, text replaced, `‎<This message was edited>` appended, file rewritten atomically. |
| Delete for everyone | Entry becomes `‎This message was deleted.`; its media file moves to `.wacli/deleted/`, keeping the chat folder identical to an export. |
| Reaction, receipt, typing, presence | Ignored. |
| Group renamed | System entry `‎X changed the group name to “Y”`. The folder keeps its name, so saved paths keep working. |
| Other group changes, calls | System entries as iOS writes them: created, added, removed, left, joined using the invite link, description or icon changed, missed and finished calls (call records come only from your own phone). |
| Edit or delete naming someone else's message | Ignored, unless it deletes as a group admin: only a message's sender may change it. A live edit of a message not saved yet is ignored too (the original arrives with history). |
| Deleted before wacli saw it | `‎This message was deleted.` (or `‎You deleted this message.`) at the original time (from history) or the time of deletion (live); a message an admin deleted keeps its sender. |
| New chat | Folder created. Until the contact's or group's name is known (right after linking) it is named by number; it is renamed once the name arrives. |
| Chat deleted (`wacli delete-chat`, `report-spam`) | Once WhatsApp took the delete (a group left first): the chat's folder goes, with its index (and any index set aside from it), `.wacli/deleted/<folder>`, its line in `chats.json`, its marks in `no-file.json`, its downloads in `pending-media.json`, what `refetched.json` knew of its lines, its Screener entry, its draft and its unread state; its disappearing messages are recorded as gone in `expiring.json`, so a copy arriving later writes nothing. `timers.json` keeps its timer, which is the chat's on WhatsApp. Its line in `chats.json` is marked `deleting` first: a deletion a crash interrupted is finished by the next command that opens the folder. `wacli watch` prints `gone`. |
| Chat deleted on another device (WhatsApp's `deleteChat`, while linked) | What was saved up to the time of the delete goes. With nothing after it, the whole chat goes as above. With messages after it, only the earlier entries leave `_chat.txt` and the index (both rewritten from memory, `_chat.txt` first, the cut recorded in `chats.json` as `cutting` until both are written, so loading the chat finishes one a crash interrupted), with their files, their bookkeeping and `.wacli/deleted/<folder>`; `wacli watch` prints a `delete` for each. What a full sync replays at linking, and a chat cleared on the phone ("Clear chat"), change nothing. |
| A message in a deleted chat | Begins it anew: a new folder, under its old name if it is free, holding nothing of before, and waiting in the Screener if the person isn't known. WhatsApp's notice that you left a group begins none, nor does a backfill or refetch page asked for before the delete. |

Writes during a history sync are batched: each chat is written once per batch,
not once per message.

If `_chat.txt` and its index ever disagree (a crash between the two writes, a
hand edit), the index is rebuilt on load by pairing rows with entries in time
order; entries that can't be paired keep working but can no longer be edited
or deleted by WhatsApp. `wacli doctor` lists such chats.

Timestamps are written in the computer's time zone at the time of writing.

Gaps:

- While wacli is offline, the server queues messages for the linked device and
  replays them on reconnect; they go through the insert path above.
- For missing older history, `wacli backfill` walks backwards from the newest
  message, page by page; each request starts after the last message of the
  previous page in the phone's own order. That order isn't always time order,
  so this also fills gaps in the middle of a chat.
- In a chat with a disappearing-messages timer, only what still exists on the
  phone stays in the folder, so a stretch with no lines doesn't mean nothing
  was said. Exceptions where a timed message stays: one imported from a phone
  export (an export tells no timer, so it is kept as exported), one already in
  the folder before its timer was known, or one whose bookkeeping was lost
  (`expiring.json` found unreadable: `wacli doctor` says so).
- Phones don't hand linked devices every stretch of history; `wacli import
  <export.zip>` merges a phone export into the chat folder, matching entries by
  time, sender and text.

Readers need nothing from wacli: `cat`, `grep -r`, `tail -F _chat.txt`
(capital F: edits replace the file), or an editor. Write commands (`send`,
`edit`, `draft send`, `backfill`, `refetch`, `import`, `mark-read`, `archive`,
`unarchive`, `delete-chat`, `report-spam`, `screener block`) go through the
running sync over its socket, so what they change lands in the folders like
anything else.
