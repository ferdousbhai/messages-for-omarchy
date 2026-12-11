# tgcli: Telegram chats as folders

tgcli links to Telegram as one more device of your account and keeps every
chat as a folder shaped like Telegram Desktop's "Export chat history" in
JSON, and keeps those folders current while messages keep arriving. There is
no message database: the folders are the data. It is wacli's sibling: the
same commands, where they make sense.

It never shows you online or typing, sends only on an explicit `tgcli send`
or `tgcli draft send`,
and marks a chat read only on an explicit `tgcli mark-read`: saving, listing
and printing messages never does. It deletes a chat on Telegram only on an
explicit `tgcli delete-chat` or `tgcli report-spam`.

## Layout

```
~/Telegram/                                   the Telegram folder (--dir, TGCLI_DIR)
  .nosync                                     empty: has Omacloud leave the folder out; put back by
                                                each sync, auth, or send and backfill run without a sync
  +15551234567/                               one folder per account: its number until renamed
    Maya Keller/                              one folder per chat: its name when first saved
      result.json                             the chat, as an export's result.json
      photos/photo_3@25-12-2024_18-30-05.jpg
      video_files/  voice_messages/  round_video_messages/
      stickers/  animations/  files/  contacts/
    Maya Keller (maya_k)/                     name collision → username, number or id suffix
    Saved Messages/
    .tgcli/                                   bookkeeping, never needed to read chats
      account                                 the account's user id: how a renamed folder is found
      chats.json                              chat id → folder, name, type
      index/<chat id>.tsv                     where each message lies in result.json (a cache)
      journal/<chat id>                       undo record of the last append (crash safety)
      history.json                            how far each chat's older history has been paged
      pending-media.jsonl                     files not downloaded yet, and files given up on (a log)
      changes.jsonl                           changes to saved messages not yet written to result.json
      expiring.json                           messages under an auto-delete timer, and when each goes
      unread.json                             each chat's read state, as Telegram reports it
      screener.json                           chats waiting in the Screener for a yes or a no, and the refused ones
      drafts.json                             messages written and not sent yet (`tgcli draft`), one a chat:
                                                the chats' drafts on Telegram, and the ones with a file
      migrated.json                           basic groups upgraded to a supergroup, by the supergroup
      settings.json                           the account's choices (include_channels)
      status.json                             written by a running sync; read by `tgcli doctor`
      tmp/                                    file writes in progress
~/.local/state/tgcli/                         session store (--store, TGCLI_STORE_DIR; XDG_STATE_HOME)
  accounts.json                               each account: user id, key, account folder, store folder
  +15551234567/                               an account's login: session.json, account.json,
                                              peers.json, updates.json (internal/tg)
  pending/                                    a link in progress, before its account is known
  LOCK                                        held by the one process using the sessions
  .send.sock                                  where a running sync takes send/draft/backfill/mark-read/block/
                                                archive/delete-chat/report-spam/watch
```

An account folder is named after the account's phone number (`+15551234567`),
or `id<user id>` if Telegram does not reveal one. Rename it by hand, with the
sync stopped: tgcli finds it by `.tgcli/account` and records the new name.
Do not rename a chat's folder by hand: tgcli would make the chat a new one
under its old name. A chat renamed in Telegram keeps its folder; the new name
is written to the `name` of its `result.json`.

## Settings

| Flag | Environment | Default | |
|---|---|---|---|
| `--dir` | `TGCLI_DIR` | `~/Telegram` | the Telegram folder |
| `--store` | `TGCLI_STORE_DIR` | `$XDG_STATE_HOME/tgcli` (`~/.local/state/tgcli`) | sessions |
| `--account` | `TGCLI_ACCOUNT` | | a number in any spelling, an account folder's name, or `id<user id>` |
| `--include-channels` | `TGCLI_INCLUDE_CHANNELS=1` | off | public groups and channels too; on `auth` and `sync`; recorded per account |
| | `TGCLI_MAX_FILE_MB` | `64` | largest file downloaded; `0` for no limit |
| `--json`, `--quiet`, `--ids-only`, `--count`, `--styled` | | | how the result is written: text at a terminal, the JSON envelope `{"ok","data","summary","breadcrumbs"}` when piped; see [commands.md](commands.md#output), also for the exit statuses |

Times are written in the computer's time zone at the time of writing; no zone
is pinned.

### The app key

Telegram only talks to an app that shows its key (`api_id`, `api_hash`).
tgcli looks for one in this order:

1. the environment: `TGCLI_API_ID` and `TGCLI_API_HASH`;
2. the files `$XDG_CONFIG_HOME/messages-for-omarchy/telegram-api-id` and
   `telegram-api-hash` (default `~/.config/…`), each holding just the value;
3. the key built into the binary: none in the source; release packages are
   built with the app's own key, so installing the package is enough.

Half a key in one place is an error, not skipped. With none, commands that
connect fail saying so. The hash is a secret: no command prints or logs it
(`doctor` says only which of the three is in use), and a test checks every
command's output and every file written.

To Telegram, tgcli presents itself as what it is: app version `tgcli
<version>`, device `Omarchy <architecture>`, system `Linux`. That is how it
appears in Telegram → Settings → Devices.

## What is saved

- Chats: private chats, bots, Saved Messages, basic groups and private
  supergroups. **Public groups and channels are not saved unless the user
  turned them on**: public supergroups and broadcast channels (public or
  private) come only with `--include-channels`, given once for the account
  (`auth` or `sync`; `=false` turns it off again). `tgcli doctor` shows
  whether it is on (`include_channels`; `--json`:
  `.data.accounts[].include_channels`). Turned on later, they come in through
  the comparison with the chat list at the next start, with their history.
  Turned off, their folders are left exactly as they are: nothing new is
  saved, edited or removed in them. Secret chats are never
  saved: they are not in Telegram's cloud.
- New messages, appended as they arrive; edits (the message is
  replaced: an export keeps only the latest text); reactions (replaced:
  the current state only); service messages; chat renames (header
  only).
- Deletions: the message is removed from `result.json` and its file is
  deleted from the folder. Nothing is kept aside (unlike wacli): Telegram's
  terms do not allow keeping what the sender made disappear.
- Auto-delete timers: a message sent under a chat's timer is kept only
  while it exists. Its time (sent plus timer) is recorded when it is saved
  (`expiring.json`), and tgcli removes it then, file included, by itself:
  while running (checked every 30 seconds), at the next start if the
  computer was off, and at exit. One that arrives with its time already up
  is not saved, and one removed does not come back with a later page of
  history.
- Files: a message with a file is written at once with the format's
  placeholder, `(File not included. Change data exporting settings to
  download.)`, and its file is queued (`pending-media.jsonl`; two downloads at
  a time; never holding up messages). When the file is on disk under the
  export's name, the message is changed to point to it (see "Changes are
  written together" below: `result.json` shows it a few seconds later). A failed download
  is tried again after 1 minute, 15 minutes and 2 hours, then given up:
  `(File unavailable, please try again later)`. A file over the size limit is
  never fetched: `(File exceeds maximum size. Change data exporting settings
  to download.)`. A file you send with `tgcli send file` is copied into the
  folder (a photo is fetched back, since Telegram keeps its own version).
- Self-destructing media (view-once, timed) is never downloaded: the
  message has the "not included" placeholder, a size of 0 and
  `self_destruct_period_seconds`.
- History: after linking, and on every start, tgcli compares the chat
  list with the folders. A chat whose newest message is ahead of its folder
  gets the missing stretch paged first; then each chat's older history is
  paged back to its beginning, newest first, 100 messages per request, one
  request at a time with a second's rest (on top of internal/tg's own
  pacing and flood-wait handling). Chats take turns, most recent first, ten
  pages each per round, so a large group does not keep small chats waiting;
  a round is written to `result.json` in one go. How far each chat got is in
  `history.json`: a restart continues there. A chat whose history cannot be
  read is tried again after a minute, then at doubling intervals up to three
  hours. Live messages are never queued behind history.
- Changes are written together: changing a message that is not the
  chat's newest (its file having arrived, a reaction, an edit) rewrites the
  whole `result.json`, so a chat's changes wait and are written in one
  rewrite: after 3 seconds, or longer for a large file (one second per MiB
  of `result.json`, at most a minute), at exit, and at once with any delete.
  Each is recorded first in `changes.jsonl`, so a crash loses none; `watch`
  prints an edit, or a message that waited for its file, only once
  `result.json` has it. New messages and deletes are written at once.
- Sender names are the names known when each message was saved. A
  message that is saved and seen again (a page of history that overlaps
  what is saved, everything paged again after `history.json` was lost) is
  left as saved; only an edit newer than the saved one is taken, and of it
  the text alone.
- Unread (for the bar): a chat is unread when Telegram says so for your
  account (unread count above zero, or the manual mark), unless it is muted
  or archived. Set from the chat list at each start, then kept current from
  Telegram's read, mute and archive events and from incoming messages.
  Only saved chats count, and not the ones that wait in the
  [Screener](#screener) or were refused there. `unread.json` is written
  within about two seconds of a change, so `tgcli chats --json` beside a
  running sync is current. tgcli changes Telegram's read state only when you
  run [`mark-read`](#mark-read).

Everything is safe to repeat: internal/tg delivers a batch of events again
if saving failed or the process died.

### Comparing with Telegram

After a gap (Telegram could not replay what was missed while tgcli was away),
deletes may be among what was missed, so tgcli asks Telegram about saved
messages by id, 100 per request, at history's pace. This is the one place
where it removes saved messages without a delete having been told, so it is
careful:

- A message is removed **only when Telegram explicitly answers that there
  is no such message**. An id the answer leaves out, an answer of another
  kind, a count that does not add up, an error (a channel you left or
  that became private, a restricted peer) all mean "not known": nothing
  is removed, the batch is asked again later, and after five failures the
  comparison is given up with a note in `doctor`.
- Nothing else is taken from the answer except a timer the saved copy has
  no record of and a file that was never fetched (it is queued). Saved
  text and the names known when a message was saved stay as they are.
- Removal waits until the pass is over, and happens only if few are gone:
  at most 50 messages or 10% of the messages asked about in that pass,
  whichever is more, and never every message asked about. Otherwise (a
  mass deletion, or a chat cleared or deleted in Telegram **that tgcli
  was not told of**) nothing is removed by the comparison: the saved
  folder is kept as it is and `doctor` says so. This holds for the
  comparison only. When Telegram itself tells tgcli of the deletes (a
  private chat cleared, "delete for both sides", a channel's "no longer
  available up to id"), while it is connected or within what Telegram
  can still replay after it was away, those messages are removed, each
  as any deleted message is, however many they are.
- By design a small window errs toward keeping: if every recent message
  asked about after a gap is gone (say the only three of the last 30
  days), none is removed then; the monthly comparison of everything
  removes them, up to about five weeks later. To have the folder hold only
  what Telegram still has, stop the sync, delete that chat's folder and
  start the sync again: it is fetched anew (or, for a chat Telegram no
  longer lists, removed: see "Chats deleted").
- After a gap only the recent messages are compared: those of the 30 days
  before the chat's newest saved message. A gap that comes while a pass
  is under way does not begin it again; the recent messages are compared
  once more after it. Everything is compared about once a month per chat
  (every 30 days, the chats' turns spread over a further week), when
  there is nothing else to do; the chat counts as complete meanwhile. It
  costs one request per 100 saved messages at history's pace: about
  2,500 requests, most of an hour in the background, for a chat of
  250,000 messages; a few for most chats.

When Telegram says a channel's messages up to some id are no longer available
to the account, those are removed (that is told, not inferred).

### Chats deleted

`tgcli delete-chat` and `tgcli report-spam` delete a chat on Telegram and here
(see [delete-chat](#delete-chat)). A chat deleted on your phone or another
device is deleted here too, its folder and all, but only on Telegram's word,
never because something is missing:

- Telegram's own delete events leave a saved chat with no message, and
  Telegram, asked about that one chat (`messages.getPeerDialogs`),
  answers that it has no such dialog any more. A chat cleared but kept
  ("Clear history") is still a dialog: its folder stays, empty.
- Telegram says you left a group or channel that was on your chat list
  (its record says `left`; being removed or banned says "forbidden"
  instead, and keeps the folder), and answers that it has no such dialog,
  or a chat list read whole no longer has it. A group you left long ago
  and kept here is not taken for one left now.
- A chat list read whole and without error (archive included) does not
  have a saved chat that holds no message.

A chat with saved messages that the list merely leaves out (an upgraded
group, a list cut short), one Telegram won't answer about (a channel gone
private), and Saved Messages stay. One it could not be asked about (no
connection, a wait it asked for) is asked again later. A chat that holds
messages and was deleted while tgcli was away longer than Telegram
replays is kept (the comparison above notes it in `doctor`); delete it
with `tgcli delete-chat`. Deleted, a chat leaves nothing here: its folder,
its line in `chats.json`, its index, what is unread of it, its Screener
entry, its draft, the files it waited for and its history's bookkeeping;
`watch` prints a `gone` line, and the bar stops naming it. What Telegram
says of it afterwards (its own echo of the delete, your leaving of the
group) makes nothing again; a later message begins it anew, as a new chat
(it may wait in the Screener).

## Where `result.json` departs from a real export

The keys, their order, the indentation and the escaping are Telegram
Desktop's (`internal/tgexport` checks them against test exports). What
differs:

- Numbers in made-up file names (`photo_12@…`, `audio_3@…`, `contact_1`)
  count on through the folder's life; an export numbers one run from 1.
- A made-up name's extension comes from a short table of content types
  (`.mp4`, `.ogg`, `.webp`, …), not Qt's full one; an unknown type is
  `.unknown`, as in an export.
- `phone_number` of a shared contact is `+<digits>`, without the spacing
  Telegram Desktop adds by country.
- No thumbnails (`thumbnail`, `thumbnail_file_size`).
- Custom emoji are not downloaded: `document_id` is `(unavailable)`, the
  export's own word for that. Reactions have no `recent` list.
- The picture of an `edit_group_photo` or `suggest_profile_photo` action is
  not fetched (`photo` is the "not included" placeholder).
- A service action tgcli has no export name for is written under Telegram's
  own name, with no keys; some actions carry fewer keys than an export
  (`send_premium_gift` has no `cost`, `edit_chat_theme` no `emoticon`).
- Not written: dice, stories, giveaways, paid media, link previews, a game's
  `game_link`, a blockquote's `collapsed: true`.
- Sender names are as known when saved, not as at export time.
- Deleted messages are gone, as in an export made after the deletion.

## Commands

One process owns the sessions at a time. While `sync --follow` runs, `send`,
`draft` (where it writes Telegram's draft, or sends), `backfill`, `mark-read`,
`archive`, `unarchive`, `delete-chat`, `report-spam` and `screener block`
hand their work to it over the socket, and `watch`
streams from it; without one they connect by themselves. `chats`, `messages`, `search`, `open`, `doctor`, `draft list`, `draft show`
and the rest of `screener` only read the folders (and `screener.json`,
`drafts.json`), and work any time. `auth` and `logout` need
the sync stopped. A running sync older than a command says so: update the
package, then `systemctl --user restart tgcli-sync`.

### auth

```bash
tgcli auth [--phone +NUMBER | --qr] [--include-channels] [--idle-exit 3m]
```

Links this computer as a new device. By default it asks for the account's
phone number (or takes it from `--phone`) and then for the login code
Telegram sends to your Telegram apps, which stays good for minutes. `--qr`
draws a QR code to scan in Telegram → Settings → Devices → Link Desktop
Device instead; Telegram replaces each code after about half a minute, and
the window then shows the new one alone. If the account has two-step verification, the password is asked on
the terminal without echo and handed to Telegram's check only. Then it saves
the account's chats and pages their history until all is complete and nothing
has come for `--idle-exit`; Ctrl+C stops it, and the sync carries on from
where it stopped. Run it once per account. Linking an account that is linked
already is refused, and the extra session ended.

### sync

```bash
tgcli sync [--follow] [--include-channels] [--idle-exit 30s]
```

Saves everything new for every linked account. Without `--follow` it stops
once every chat's history is complete and nothing has come for `--idle-exit`.
With `--follow` it runs until stopped (the `tgcli-sync` user service), and
writes the bar's line, `$XDG_RUNTIME_DIR/messages/telegram.json`, in the
format described in [commands.md](commands.md#sync): each account's state,
unread count, up to 20 unread chats (newest first, with their newest message),
and `waiting`/`screener` for chats in the [Screener](#screener). All of it
comes from what the chat list and the saved messages already told; nothing
more is asked of Telegram for it.
If the service keeps failing, systemd stops restarting it after ten tries in an hour: `tgcli doctor` says what is wrong, and `systemctl --user reset-failed tgcli-sync` lets it be started again.

A connection that fails is made again (after 5 seconds, doubling to 5
minutes). An account whose session Telegram ended is left out while the
others carry on. Exit status 3: the last account is unlinked (run `tgcli
auth`). Exit status 4: Telegram refused the app key or wants a newer tgcli
(`tgcli doctor` says which). The unit does not restart after either.

Stopping (`auth`, `sync`, any command): Ctrl+C or SIGTERM ends the work at
once: downloads under way are abandoned (their `.part` files are removed at
the next start), waiting changes are written into `result.json`, and the
process exits, normally within a second or two. A second signal ends it
immediately, and so does tgcli itself if stopping takes more than 25
seconds (it then prints every goroutine's stack and exits with status 1).
Nothing is lost either way: the queue, the changes not yet in `result.json`
and how far history got are synced to disk as they are made, and the next
start carries on from them. The unit needs no `TimeoutStopSec`: systemd's
default 90 seconds is longer than tgcli's own deadline.

### backfill

```bash
tgcli backfill --chat <name|folder|id> | --all [--account A] [--requests 1000]
```

Pages older history now, for one chat or all that are incomplete, instead of
waiting for the background's turn. Resumable; `--requests` caps the pages per
chat.

### chats

```bash
tgcli chats [--query text] [--account A] [--json]
```

`--json` rows: `account`, `name`, `id` (`user123`, `chat123`, `channel123`),
`kind` (the export's chat type), `path`, `messages`, `last`,
`history_complete`, and what a list of chats shows, in fields wacli and
sigcli give under the same names:

- `unread`: it holds messages you haven't read, as Telegram last told the
  sync (which writes that down within seconds). Muted and archived chats
  too, which the bar leaves out.
- `muted`: it is unread, and muted or archived, so the bar does not count
  it.
- `archived`: it is in Telegram's archive, read or not.
- `screen`: `in`, `waiting` or `out` (see [screener](#screener)).
- `last_from`, `last_from_me`, `last_kind`, `last_text`: who wrote the newest
  message, and its kind and text as `watch` gives them.

### messages

```bash
tgcli messages --chat <name|folder|id> [--account A] [--limit 50] [--before <unix ms>] [--json]
```

Prints one saved chat's messages, oldest first: the newest `--limit` of them
(`0` for all), or with `--before` the ones sent at or before that time. To go
further back, ask again with `--before` set to the oldest `at` you have: the
messages of that very second come again, and are told apart by `id`. With
`--json` each message is the object [`watch`](#watch) prints, with `kind`
`text`, `media` or `system`; an edited message comes once, with its current
text, and a message deleted in Telegram is not there (it left the folder).

It reads the chat's folder and nothing else: it opens no Telegram connection,
works whether or not the sync is running, and marks nothing read. `--account`
is needed only when several accounts have a chat of that name. An edit, a
reaction or a file of the last few seconds may not be in `result.json` yet
(see "Changes are written together").

### search

```bash
tgcli search [words] [--exact "a phrase"] [--any "words"] [--none "words"] [--from <name|number|me>]
             [--chat <name|folder|id>] [--account A] [--since T] [--before T] [--limit 25] [--all]
```

Searches the saved messages of every chat, newest hit first, as
[wacli's](commands.md#search) does, with the same flags and the same output:
each hit is the object `watch` prints. It reads the folders alone and marks
nothing read. A chat's `result.json` is read a message at a time, newest chat
first, and a message whose line cannot hold the words is passed over without
being parsed.

### open

```bash
tgcli open [<account folder>/<chat id>[#<message id>]]
```

Shows a chat in the Messages app's window, at a message for a search hit's
id, as [wacli's](commands.md#open) does: the chat's id is the one `chats`
lists (`user7`, `chat12`, `channel34`) and the message's its number in the
chat.

### mark-read

```bash
tgcli mark-read --chat <name|folder|id> [--account A]
```

Tells Telegram you have read the chat, as opening it in an app does: your
other devices stop showing it unread, the bar stops counting it, and **the
people who wrote see their messages read** (the second check mark; Telegram
has no setting that turns that off). It reads the chat up to the newest
message saved in its folder (`messages.readHistory`, or
`channels.readHistory` for a supergroup or channel), so a message that
arrives in the same moment is not marked unseen, and takes away a manual
"mark as unread". It goes through the running sync like `send`, or connects
by itself. `--json`: `{"chat": "<id>", "messages": <n>}`, where `n` counts
the saved messages of others after your own last one that Telegram did not
know read yet (200 at most; Telegram itself gives no count).

Nothing else marks a chat read: not `messages`, not `watch`, not reading the
folder. `internal/tg`'s passive guard blocks read receipts, typing and online
status everywhere else and lets `MarkRead` through for this command alone.

### archive, unarchive

```bash
tgcli archive --chat <name|folder|id> [--account A]
tgcli unarchive --chat <name|folder|id> [--account A]
```

Moves the chat into Telegram's archive folder, or out of it
(`folders.editPeerFolders`), as doing so in an app does: your other devices
move it, and an archived chat stops counting as unread on the bar. Nobody
in the chat is told, and its folder stays as it is. It goes through the
running sync like `send`, or connects by itself. `--json`:
`{"chat": "<id>", "archived": true|false}`. Telegram takes a chat that is
not muted out of the archive when a new message arrives.

### delete-chat

```bash
tgcli delete-chat --chat <name|folder|id> [--account A]
```

Deletes the chat as "Delete chat" in a Telegram app does, for you alone, and
then its saved copy here. A person's or a bot's chat loses its history on
your phone and every other device and leaves the chat list
(`messages.deleteHistory`, repeated until Telegram says nothing is left; the
other side keeps their copy). A basic group is left (`messages.deleteChatUser`
for yourself) and its history deleted, as "Delete and leave" does: the group
sees that you left. A supergroup or channel is left
(`channels.leaveChannel`), which takes it off the list. A group or channel
you are no longer in is deleted all the same (`left` says whether you left
it now). Then everything of it here goes, as for a chat deleted on another
device (see "Chats deleted" above), and `watch` prints a `gone` line.

There is no undo: the saved history is gone too. If Telegram doesn't take
the delete, nothing here changes. Saved Messages can't be deleted; it and a
chat that isn't saved are refused before anything connects. It goes through
the running sync like `send`, or connects by itself. `--json`:
`{"chat": "<id>", "deleted": true, "left": true|false}`.

### report-spam

```bash
tgcli report-spam --chat <name|folder|id> [--account A]
```

Reports the chat to Telegram as spam (`messages.reportSpam`, the report an
app offers on a new chat; where Telegram does not take that one,
`account.reportPeer` with spam as the reason), blocks the person or bot a
one-to-one chat is with (`contacts.block`), and deletes the chat as
`delete-chat` does; a group or channel is reported, left and deleted, and
nobody is blocked. A report Telegram does not take (both requests refused)
still blocks and deletes, with `reported: false`; one that can't be made at
all (no connection) does nothing, and a failed block deletes nothing.
`--json`: `{"chat": "<id>", "reported": true|false, "blocked": true|false,
"deleted": true, "left": true|false}`; at a terminal it says what it did
("Reported, blocked and deleted user123", or "…; Telegram was not told it
was spam"). Unblock someone in a Telegram app.

### screener

```bash
tgcli screener [--refused] [--account A] [--json]
tgcli screener approve <chat>...
tgcli screener refuse <chat>...
tgcli screener block <chat>...
```

A chat that someone you don't know begins waits in the Screener for a yes or
a no. It is saved in its folder like any other chat; it just isn't counted as
unread, and the bar doesn't light up for it, until you decide.

- `screener` lists the chats that wait (`--refused`: the refused ones).
- `approve` is yes: it is a chat like any other from now on. It also undoes a
  `refuse`.
- `refuse` is no: the chat stays hidden and is never unread. Its messages are
  still saved, and your phone still shows them.
- `block` is no, and has Telegram block the person too (`contacts.block`,
  through the running sync like `send`), so the phone goes quiet as well. A
  group or channel can't be blocked. `approve` doesn't unblock: do that in a
  Telegram app.

Known senders never wait: your Telegram contacts, bots (which can only write
after you start or allow them), Telegram's own account, and every chat already
present at linking. Neither the first chat-list comparison nor any history
paging screens anyone, so linking an account and upgrading from a version
before the Screener leave existing chats in. Only a new chat whose first
message comes from someone else can wait: a first message from a non-contact,
or a group or channel you were added to. That decision runs as the message
arrives, and on startup for chats that began while the sync was stopped (when
the newest message isn't yours). Writing in a chat from any device lets it in,
both live and when history brings one of your messages. Public groups and
channels (`--include-channels`) are screened only after the initial sync reads
the chat list, so turning the flag on doesn't screen existing ones. A basic
group upgraded to a supergroup gets a new id and folder, but keeps its
Screener decision.

A `<chat>` is a name, folder or id, as for `backfill`; a name that two
accounts have needs `--account`. The list is `.tgcli/screener.json` in the
account's folder, which the sync and this command both change.

### draft

```bash
tgcli draft create [--account A] --to <chat> --message "text"
tgcli draft create [--account A] --to <chat> --file path [--caption "text"]
tgcli draft list | show <id> | edit <id> … | send <id> | delete <id>...
```

The command is wacli's ([commands.md](commands.md#draft)): one draft a chat,
for a chat `tgcli chats` lists, `<account folder>/<chat id>` its id. What
differs is where a draft is:

- **A draft of text is the chat's draft on Telegram** (`"cloud": true`).
  `draft create` and `draft edit` save it there, so your phone and Telegram
  Desktop show it in the chat's message box at once, and `draft delete`
  clears it there. A copy is in `.tgcli/drafts.json`, which is all that
  `draft list` and `draft show` read: they never ask Telegram.
- **What you draft on another device shows here** while the sync runs: it
  takes each change as Telegram tells it, and at each connection the drafts
  of the chats it lists. Sent or cleared on the phone, a draft is gone here.
  Only its plain text is kept: its formatting, and the message it replies
  to, are not, and sending it from here sends the text alone. A draft in a
  topic of a forum is not taken.
- **A draft with a file is on this computer alone** (`"cloud": false`):
  Telegram's drafts hold no file. Writing one clears the chat's draft on
  Telegram, so that the chat has one draft.
- `draft send` first asks Telegram what the chat's draft is now, since the
  file is only as new as the last sync, and sends a draft of text only if it
  is still the one Telegram has. One you rewrote on another device meanwhile
  is not sent: the command fails, and what the draft says now is the draft
  here, to be read (`draft show`) and sent then. One that went there (sent,
  or deleted) is not sent either, and is gone here (`not_found`).
- It sends as `send` does, then clears the chat's draft on Telegram. If only
  the clearing fails, the message was sent and the answer says so in
  `warning`. If the message went out and could not be saved here, the
  command fails with the code `sent`, and the draft is gone here and on
  Telegram: it must not be sent again.

### send

```bash
tgcli send text [--account A] --to <chat> --message "text"
tgcli send file [--account A] --to <chat> --file path [--caption "text"]
```

`--to` takes a `@username`, a phone number, an exact chat title, or a chat id
from `tgcli chats`. A title several chats share is refused with the
candidates listed. A JPEG or PNG goes as a photo, anything else as a
document. What is sent lands in the chat's folder.

### edit

```bash
tgcli edit [--account A] --chat <name|folder|id> --id <message-id> --message "text" [--message-escapes]
```

Changes the text of one of your own text messages for everyone in the chat, as
"Edit" in Telegram does, and updates `result.json` immediately. `--id` is the
message's ID from `tgcli send`, `tgcli messages --chat <chat> --json`, or
`tgcli search`. Telegram accepts edits for 48 hours after sending (no time
limit in Saved Messages); older messages, someone else's messages, forwarded
messages, and messages with files or attachments are refused. `--json`:
`{"chat": "<id>", "id": "<message-id>", "edited": true}`.

### watch

```bash
tgcli watch [--since <unix ms>] [--chat <name|folder|id>] [--account A] [--include-mine]
```

One JSON object per line for each new, edited or deleted message, and each
deleted chat, once it is on disk (`result.json` is one document, which `tail -F` cannot follow):

```json
{"source":"telegram","account":"Personal","id":"4211","thread":"user123","chat":"Maya Keller","at":1761280773000,"from":"Maya Keller","from_me":false,"kind":"text","text":"Thanks","media":"","ref":"/home/you/Telegram/Personal/Maya Keller/result.json"}
```

The fields are wacli's. `kind` is `text`, `media`, `system` (service
messages, whose `text` is the action's name; locations, polls), `edit`
(`id` is `<id>:edit-<ms>`, `text` the new text), `delete`
(`<id>:delete-<ms>`) or `gone` (the whole chat was deleted, here or on
another device: `id` is `<thread>:gone-<ms>`, `from` and `text` are empty,
and `ref` names the file that was). Edits that change no text (a poll's votes) and
reactions are not printed. A new message with a file waits for its download,
up to a minute. History is not printed; `--since` first replays saved
messages from then. Message ids are per chat for supergroups and channels and
per account for the rest: `thread` and `id` together name a message.

### doctor

```bash
tgcli doctor [--account A] [--json]
```

Where the folders and sessions are, which app key source is in use
(`api_key`: `environment`, `files`, `built in` or `none`), whether a sync is
running, and per account (`--json`: `.data.accounts[]`): `linked`,
`connected`, `last_saved`, `chats`, `chats_history_complete`,
`pending_media`, `include_channels`, `problems`.

### logout

```bash
tgcli logout [--account A]
```

Ends this computer's session only; other devices stay signed in. The folders
are kept, and `tgcli auth` with the same account takes them up again.

### skill, completion

`tgcli skill install [--force] | remove | show` installs the embedded agent
skill into `~/.agents/skills/tgcli` (linked for Claude Code), exactly as
wacli's is. `tgcli completion bash|zsh|fish` prints a completion script.

## Limits

- Not saved: secret chats; self-destructing media; public groups and
  channels unless the user turned them on (`include_channels` in `tgcli
  doctor`).
- A message's absence proves nothing: it may have been deleted, or its
  chat's history may not be paged yet (`history_complete`).
- A message's presence does not prove it still exists in Telegram either:
  a delete missed in a gap is found only by the comparison above, soon for
  recent messages and within about five weeks for old ones. A chat cleared
  or deleted in Telegram is emptied here too when Telegram tells tgcli of
  the deletes (it is connected, or was away briefly enough to be replayed
  them), and a deleted one then goes with its folder (see "Chats deleted");
  if tgcli was not told, the comparison keeps the saved folder and `doctor`
  notes it.
- A chat's absence proves nothing either: it may have been deleted (here,
  or on another device), or never saved.
- A `photo` or `file` can be one of the placeholders above: not a path.
- History of a big account takes hours, on purpose. Do not loop `backfill`
  to hurry it: Telegram answers haste with waits.
- A file that has just arrived, a reaction or an edit can take a few seconds
  (up to a minute in a very large chat) to show in `result.json`.
- If the Telegram folder, or an account's folder in it, is not there (a
  disk not mounted) for an account that was saved before, tgcli refuses to
  save rather than start an empty folder; `doctor` says so. To start afresh
  on purpose, make the empty folder yourself.
- A chat whose `result.json` cannot be read is passed over (deletes in other
  chats still apply) and listed by `doctor`.
- After a power cut mid-write a chat's `result.json` can be invalid JSON
  until tgcli next opens that chat for writing (a starting sync does, for
  every chat) and undoes the cut-short write from its journal. `doctor`
  only reads and does not repair.
- An edit that swaps a message's file for another of the same size, name and
  type is not noticed as a new file.
- Unread state follows Telegram's events; between starts it can lag where
  Telegram sends none (it is set afresh from the chat list at each start).
- The Screener only hides: a waiting or refused chat is in its folder like
  any other. It goes by what Telegram last said of a person: someone you
  made a contact a moment ago can still wait once. A broadcast channel you
  joined yourself (with `--include-channels`) waits too when its first post
  arrives, because Telegram does not say who brought you in; a group you
  joined does not (its first message is your own joining). Channels and
  public groups brought in by turning `--include-channels` on never wait.
- One sync per store: `auth` and `logout` need it stopped.
