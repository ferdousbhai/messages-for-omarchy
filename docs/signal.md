# sigcli: Signal messages in Signal's own export format

sigcli links to Signal as one more device of an account and keeps the
account's messages in the layout and format of Signal's own plaintext export
(what Signal Desktop, Android and iOS write when you export your chats), kept
current while `sigcli sync --follow` runs. Read it with `jq`, `grep` or an
editor.

It lives in [`sigcli/`](../sigcli/), a Go module of its own under the AGPL
(the rest of the repository is MIT): see [`sigcli/README.md`](../sigcli/README.md)
for the license, how to build it, and how its pinned Signal libraries are
bumped. The package is re-released about monthly, because Signal's servers
stop serving clients that fall behind; an outdated sigcli says so in
`sigcli doctor` and stops with exit status 4 (which is also how an account
whose keys were cleared stops: `sigcli doctor` says which).

Saving never marks anything read and sends no read or viewed receipts and no
typing indicators. A chat is marked read only when `sigcli mark-read` is run,
someone is blocked only by `sigcli screener block` or `sigcli report-spam`, a
chat is deleted only by `sigcli delete-chat` or `sigcli report-spam`, and a
message is sent only when `sigcli send` or `sigcli draft send` is run.

## Layout

```
~/Signal/                       the Signal folder (--dir, SIGCLI_DIR)
  .nosync                       empty: has Omacloud leave the folder out; put back by each
                                  sync, auth, or send run without a sync
  +15551234567/                 one folder per linked account: its number, until renamed
    main.jsonl                  line 1: BackupInfo; then one backup Frame per line
    metadata.json               {"version":1}
    files/ab/abcdef….jpg        attachments: files/<2 hex>/<SHA-256 of the file, hex>[.<ext>]
    .sigcli/                    sigcli's bookkeeping, not part of the export
      account                   the account's id (ACI): finds a renamed folder
      pending.jsonl             changes to earlier lines, queued (see below)
      media-queue.json          attachments still to fetch
      screener.json             the Screener: the chats that wait, and the ones refused
      drafts.json               messages written and not sent yet (`sigcli draft`), one a chat
      report-tokens.json        what reports each chat's newest three messages from others as
                                  spam (`sigcli report-spam`): who sent each, and Signal's ids for it
      chat-ids                  the highest chat id given out, once a chat was deleted: a
                                  deleted chat's id is never given to another
      unread.json  status.json  spool.jsonl  retry.jsonl  tmp/
```

There are no per-chat folders: the format is whole-account, and one file holds
every chat. Folders are 0700 and files 0600.

The session (Signal's keys for this device) is in the store,
`$XDG_STATE_HOME/sigcli/<account>/session.db` (`--store`, `SIGCLI_STORE_DIR`),
with `accounts.json` beside the account folders. An account without a phone
number is named by its id.

## The format

Every line of `main.jsonl` is written by libsignal's `BackupJsonExporter`, the
same code the Signal apps call, linked into sigcli; sigcli does not render the
JSON itself. The types come from libsignal's `backup.proto` at the pinned
commit (`sigcli/internal/backuppb`). In short:

- line 1 is the `BackupInfo` object; every other line is `{"<kind>":{…}}` with
  kind `account`, `recipient`, `chat`, `chatItem`, `chatFolder`,
  `installedStickerPack`, `adHocCall`, `notificationProfile`, …;
- keys are lowerCamelCase in the order of the `.proto`; 64-bit numbers are
  decimal strings (`"dateSent":"1764300000001"`); bytes are base64; enums are
  their names; fields at their default are left out;
- a `recipient` is a person (`contact`), a `group`, the account (`self`) or
  another of the format's kinds, with an `id`; a `chat` has an `id` and a
  `recipientId`; a `chatItem` (a message) has `chatId`, `authorId`,
  `dateSent`, a direction (`incoming`, `outgoing`, `directionless`) and its
  content (`standardMessage`, `stickerMessage`, `contactMessage`, `poll`,
  `viewOnceMessage`, `remoteDeletedMessage`, `updateMessage`, …);
- an attachment's pointer names its file by `locatorInfo.plaintextHash`
  (base64 of the file's SHA-256): the file is `files/<first two hex
  characters>/<hash in hex>` with an extension chosen as Signal Desktop does.
  A pointer with `encryptedDigest` instead has no file in the folder.

Recipes (`X` a chat id from `sigcli chats`, `N` a recipient id):

```
jq -c 'select(.chatItem.chatId == "X") | .chatItem' main.jsonl
grep -F '{"chatItem":{"chatId":"X",' main.jsonl
jq -c 'select(.recipient.id == "N") | .recipient | {id, contact: (.contact | {profileGivenName, systemGivenName, e164}?), group: .group.snapshot.title.title?}' main.jsonl
```

**The file holds keys**, as the apps' exports do: the account's media root
backup key (line 1), profile and identity keys (the `account` and `recipient`
lines) and group master keys (enough to read a group). Keep the folder private
and select fields rather than copying whole lines anywhere.

`sigcli doctor --verify` runs libsignal's own validator, as for a plaintext
export, over the file. The tests run it after every kind of change.

## How the file is kept current

- New messages are appended as whole lines, written and synced before Signal
  is told they arrived. A recipient or chat first seen after linking is
  appended just before the first message that needs it (the format allows
  that, and Signal Desktop does it too).
- Changes to an earlier line (an edit, a reaction, a delete, a read flag,
  a fetched attachment's hash) first go to `.sigcli/pending.jsonl`, synced to
  disk, and are folded into `main.jsonl` once the queue has been quiet for 2
  seconds (at the latest after 30): the file is rewritten from the earliest
  changed line to its end into a clone (a reflink where the filesystem has
  them, as btrfs does; a plain copy otherwise) which is renamed over the
  original. A reader, or a crash at any point, sees the file before the change
  or after it; opening the folder again finishes what a crash interrupted.
- Head frames (a recipient's name, a chat's timer state, the account;
  mute and archive state only as the phone transferred it at linking, see
  Limits) rewrite nearly the whole file, so they are folded at most every
  15 minutes and when the sync stops. Until then the file is valid and shows
  the older state.
- `tail -F main.jsonl` shows appended lines, but a fold replaces the file: to
  follow, use `sigcli watch`.

Measured on a btrfs volume (100,000 messages, 31 MB): a change to a recent
line folds in 5 to 11 ms, to a line in the middle in 20 to 37 ms, a head
change in 27 to 58 ms; without reflinks any of them takes 25 to 52 ms. An
append is 0.3 to 0.8 ms, queueing a change 0.2 to 0.5 ms, opening the folder
and indexing the file 60 to 100 ms, libsignal's validator over it 1.3 s.

## What is saved

| In Signal | In `main.jsonl` |
|---|---|
| text, with formatting and mentions | `standardMessage.text` (`bodyRanges`) |
| attachments, voice messages, long text | `attachments`, `longText`; the file in `files/` once fetched |
| a reply | `quote` |
| link previews, stickers, contact cards, polls and votes | `linkPreview`, `stickerMessage`, `contactMessage`, `poll` |
| reactions | `reactions` on the message's line (current state) |
| an edit | the line takes the new text and time; earlier texts in `revisions`, oldest first |
| delete for everyone | the content goes; the line stays as `remoteDeletedMessage` (`adminDeletedMessage` when a group admin did it), as Signal's export has it; its file is removed |
| delete for me (on another of your devices) | the line and its file are removed |
| a chat deleted (on another of your devices, or with `sigcli delete-chat`) | its lines and their files are removed, up to the newest message the deleting device named (what came after stays); a chat left with nothing loses its `chat` frame too, and everything sigcli keeps of it (see delete-chat). Whoever it was with keeps their `recipient` frame |
| a message request answered with delete, block and delete, or report spam (on another of your devices) | the chat is removed, as above |
| read on another of your devices | `incoming.read` |
| a group's changes | `updateMessage.groupChange`: name, description, timer, members added, left or removed are told apart; anything else is a generic update. The group's `recipient` frame is refreshed |
| a chat's disappearing-message timer changing | `updateMessage.expirationTimerChange`, and the `chat` frame |
| a payment | `paymentNotification` with its note only |
| a message needing a newer Signal | `updateMessage.simpleUpdate` `UNSUPPORTED_PROTOCOL_MESSAGE` |
| your own messages from other devices, and from `sigcli send` | `outgoing` |

**Never stored**, anywhere on disk, exactly as in Signal's own export (libsignal's exporter
enforces both, and tests check): **disappearing messages** (any message with a
timer, whether or not it has started: no line, no file) and **view-once
media** (the message keeps a `viewOnceMessage` line; its media is never
fetched). So a chat with a timer on shows nothing sent while the timer was
on, and absence never means a message was not sent. The same holds for sigcli's own bookkeeping: while a
history transfer is awaited, events are kept in `.sigcli/spool.jsonl`, and of
a disappearing message only its chat, sender, time and timer go there (never
its text or files; a view-once message goes without its media); an edit that
carries a timer, or arrives in a chat whose timer is on, is not stored. A
message deleted while its attachment was being fetched leaves no file. A test
sends every form of a timed and of a view-once message down every path that
writes before the exporter (the spool, the retry file, the change queue, the
bookkeeping, the log) and searches every byte of the folder for it.

One place is outside sigcli's reach, and holds such a message for a moment:
signalmeow, the library that talks to Signal, keeps each received message
decrypted in its own database (`session.db`, in the store, not in the Signal
folder) from the moment it arrives until sigcli has finished handling it,
and removes it then. If sigcli is killed in between, it stays there until
the next start handles it. This
is the repository's rule for all three tools
(AGENTS.md, "Content the sender made disappear"); wacli and tgcli keep timed
messages while they exist, sigcli does not, because the format is Signal's.

Also not saved: stories and replies to them; calls made after linking (a
linked device is not told how a call ended; calls in a transferred history
are kept); typing; delivery and read receipts for what you sent
(`outgoing.sendStatus` says "sent" and stays so).

### History

When linking, the phone asks whether to transfer message history.

- **With "Transfer"**: the phone uploads a backup of its messages, sigcli
  reads it and writes its frames into `main.jsonl` untouched (the phone's own
  frames and ids). Attachments uploaded within about the last 45 days are then
  fetched through a queue that survives restarts; older ones are absent
  (Signal's servers keep a file about that long, and sigcli does not ask the
  phone for more): their messages are there, with a pointer and no file.
  Messages that arrive while the phone prepares the transfer are kept aside
  and applied after it.
- **Without**: the file starts with the least a valid export has (account,
  self, the "all chats" folder) and saving starts at linking.
- **Linking again** into a folder that has a file: only what the file lacks is
  added, under the file's own ids.

The phone can take long to prepare its history transfer. sigcli asks for it
every minute for up to 24 hours from the first asking, and that count survives
restarts (signalmeow keeps the one-time key until the history has been taken,
so asking again after a restart is possible; whether Signal's servers still
hold the phone's upload that long only a real link shows). A dropped
connection, a suspended computer or "not ready yet" costs nothing. Only two
things end the waiting: the 24 hours running out, or a history that did arrive
and cannot be used (it fails its check, is of an unknown version, or the phone
answers that the device must be linked again), three times. Then saving starts
without the history and `sigcli doctor` says "history was not transferred
(why): link again and choose Transfer to try once more". One event that cannot
be saved is logged and left out; it never holds up the rest.

## Where it can and cannot match an app's export

Matches by construction: the encoding of every line (the same encoder);
`metadata.json` (as Desktop and iOS write it); attachment file names and
contents; and, after a history transfer, the phone's own frames.

Cannot match: line 1's time and app version (`sigcli <version>`, or the
phone's after a transfer); the order (the phone's at link time, then arrival
order here, with later recipients and chats among the messages); ids of
recipients and chats created after linking; per-device facts (`dateReceived`,
`read`, `sendStatus`, `wasDownloaded`, whether an unfetched attachment has
`plaintextHash` or `encryptedDigest`); file extensions (which already differ
between the apps); what only the phone knows after linking (chat colours and
wallpapers, folders, notification profiles, sticker packs, most account
settings, call history, payment details: these stay as they were at link
time, or at Signal's defaults without a transfer); the detail of group
changes; and anything a disappearing timer or a missing transfer left out.

No Signal app imports a plaintext export: it is for reading.

## What sigcli sends

A linked sigcli is a Signal device, and a device is not silent. In normal
operation it sends:

- at each connection: its capabilities and the upkeep of its pre-keys (the
  keys others need to write to it), and a request to the account's own
  devices for the contact list;
- an acknowledgement to Signal's server for each message it has saved;
- **a delivery receipt to the sender of each message it has saved.** A sender
  therefore sees "delivered" as soon as this computer has the message, even
  while the phone is off;
- a request to send again, to the sender, when a message cannot be decrypted;
- on `sigcli send`: the message, and a copy of it to the account's other
  devices;
- on `sigcli mark-read`: a read receipt to each person whose messages are
  marked, and the read sync message to the account's other devices (see
  mark-read for when the receipt is left out);
- on `sigcli screener block`: the "block" answer to a message request, as a
  sync message to the account's other devices;
- on `sigcli delete-chat`: for a group, the change that has the account leave
  it (its members see that you left); then the conversation's delete, as a
  sync message to the account's other devices;
- on `sigcli report-spam`: what `delete-chat` sends, and before it a report
  to Signal of each of the chat's newest messages from others that it can
  report (three at most), and the "report spam" answer (for a person "block
  and report spam") as a sync message to the account's other devices;
- on `sigcli logout`: the removal of its own device from the account.

Saving never sends read or viewed receipts or typing indicators and never
marks anything read; viewed receipts and typing indicators are never sent at
all; and sigcli never asks the phone or Signal for anything else.

## Who may change a saved message

A message names another by its author and time, and sigcli carries out a
change only where the sender has the right to it: a reaction, a vote, an
edit, a delete or a poll's end counts only in the chat the message is in; an
edit, a "delete for everyone" and a poll's end only for the sender's own
message; a delete of someone else's message only from an administrator of
the group the message is in, sent in that group. Signal's servers are asked
for the group as it is at that moment (never an earlier answer). If they
answer no (the account has left the group, there is no such group), the
delete is not carried out, whatever the file remembers. Only if they cannot
be reached at all does the group as the file has it decide. Unknown is
refused, since removed content cannot be put back. What the account's own devices sync (read, delete for me) is
trusted.

## Settings

| Flag | Environment | Default |
|---|---|---|
| `--dir` | `SIGCLI_DIR` | `~/Signal` |
| `--store` | `SIGCLI_STORE_DIR` | `$XDG_STATE_HOME/sigcli` (`~/.local/state/sigcli`) |
| `--account` | `SIGCLI_ACCOUNT` | all accounts when reading; the only linked one when sending |
| `--json`, `--quiet`, `--ids-only`, `--count`, `--styled` | | how the result is written: text at a terminal, the JSON envelope `{"ok","data","summary","breadcrumbs"}` when piped; see [commands.md](commands.md#output), also for the exit statuses |
| | `SIGCLI_MAX_FILE_MB` | 64: larger attachments are not fetched (0: no limit) |

## Commands

Exit statuses follow [commands.md](commands.md#output). In particular, 3
means the account is not linked (or Signal removed this device: run `sigcli
auth`), and 4 means the sync stopped for good, either because Signal's servers
refuse this version as too old (update sigcli) or because the device's keys
were cleared (link again: `sigcli logout --account <account>`, then `sigcli
auth`); `sigcli doctor` says which. The systemd unit does not restart on 3 or
4.

### auth

`sigcli auth` draws a QR code in the terminal (redrawn as each code expires)
to scan with the phone: Signal → Settings → Linked devices → Link a new
device. The phone lists the computer as "sigcli (Omarchy <architecture>)". It
then saves what the phone transfers, if anything, and exits when nothing new
has come for `--idle-exit` (1 minute). Run it once per account, with the sync
stopped (`systemctl --user stop sigcli-sync`), and start the sync again after.

### sync

`sigcli sync` saves what Signal has for this device and exits when idle:
once Signal has said that everything it held for the device is delivered
(or, should that word never come, after five minutes connected) and nothing
has been handled or fetched for `--idle-exit`;
`sigcli sync --follow` keeps running: the `sigcli-sync` user service
(`sigcli/contrib/systemd/sigcli-sync.service`), one process for all accounts.
It serves `send`, `draft send`, `mark-read`, `delete-chat`, `report-spam`,
`screener block` and `watch` over a local socket and writes the Messages bar
widget's line (`$XDG_RUNTIME_DIR/messages/signal.json`) in the format
described in [commands.md](commands.md#sync): each account's state, unread
count, up to 20 unread chats (newest first, with their newest message), and
`waiting`/`screener` for chats in the Screener, leaving out muted and archived
chats and the Screener's from the unread count. What is unread is also written
to `.sigcli/unread.json` within two seconds of a change, which is where
`sigcli chats` reads it.
If the service keeps failing, systemd stops restarting it after ten tries in an hour: `sigcli doctor` says what is wrong, and `systemctl --user reset-failed sigcli-sync` lets it be started again.

### chats

`sigcli chats [--query text] [--account a] [--json]` lists each chat's id (its
`chatId` in the file), kind, name, message count and last message time. With
`--json` each row also has what wacli's and tgcli's have, for an app that
lists the chats of all three: `unread` (it holds messages you have not read
on any device, as far as the sync saw, or is marked unread; muted and
archived chats too, which the bar leaves out), `muted` (unread, and muted or
archived), `archived` (in the archive on the phone), `screen` (`in`, `waiting` or
`out`: see the Screener), and the newest message: `last_from`,
`last_from_me`, `last_kind` and `last_text` (as `watch` gives them). It reads
the folder only, beside a running sync or without one.

### messages

`sigcli messages --chat <id|name> [--limit 50] [--before <unix ms>]
[--account a] [--json]` prints one saved chat's messages, oldest first: the
newest `--limit` (0: all), or with `--before` the ones sent at or before that
time, to go further back (ask again with the oldest one's `at`; messages of
that very millisecond come again and are told apart by `id`). With `--json`
it is one array of the objects `watch` prints; `kind` is `text`, `media`,
`system` or `delete` (the contentless line Signal's export keeps of a message
deleted for everyone). It reads `main.jsonl` and nothing else: no connection,
with or without a sync, and nothing is marked read. A change of the last
seconds (an edit, a reaction) shows once the sync has folded it into the file.
Disappearing messages are not in the file, so not here.

### search

`sigcli search [words] [--exact "a phrase"] [--any "words"] [--none "words"]
[--from <name|number|me>] [--chat <id|name>] [--account a] [--since T]
[--before T] [--limit 25] [--all]` searches the saved messages of every chat,
newest hit first, as [wacli's](commands.md#search) does, with the same flags
and the same output: each hit is the object `watch` prints. It makes one pass
over each account's `main.jsonl` (its lines are not in the order of their
times), parsing only the lines that can hold the words; no connection, and
nothing is marked read.

### open

`sigcli open [<account folder>/<chat id>[#<message id>]]` shows a chat in the
Messages app's window, at a message for a search hit's id, as
[wacli's](commands.md#open) does: the chat's id is the number `chats` lists.

### mark-read

`sigcli mark-read --chat <id|name> [--account a] [--json]` tells Signal the
chat was read, as opening it in Signal does (here, as everywhere a chat is
named, a name matches whole, ignoring case). A running sync does it;
without one the command connects for that one request. The answer is
`{"chat": "<id>", "messages": <how many were named>}`. It names the messages
from others that the file has as unread (the newest 200 at most), and:

- **your own devices** get the read sync message for them, and stop showing
  them unread;
- **the people who wrote them** get a read receipt, where Signal's own apps
  would send one: not when read receipts are off in your Signal settings, not
  to someone you blocked, not to a stranger (someone whose message request
  you have not accepted, answered or not, and whom your contacts do not
  name), and not while sigcli has not yet read your settings from Signal's
  storage (nothing then says receipts are on). In those cases only your own
  devices are told;
- **here**, the messages get their `read` flag in `main.jsonl`, and the chat
  leaves the bar's count and `chats`' `unread`.

What it cannot do: a disappearing message is not saved, so it cannot be named
later. In a chat with one person the newest such message is still named (its
time is what made the chat unread); in a group none is, and those stay unread
on the phone. A chat that was only *marked* unread on the phone stops
counting here but stays marked there (that mark lives in the account's synced
settings, which Signal's library does not write). And signalmeow sends the
sync message together with the receipt without saying how the sync message
went: if only that part failed, sigcli cannot tell.

sigcli has no `archive` or `unarchive`, which wacli and tgcli have: whether
a chat is archived also lives in the account's synced settings (Signal's
storage service), which signalmeow reads and does not write. Archive a
Signal chat on the phone.

Reading the folder never does any of this. Run `mark-read` only when the
person the account belongs to has read the messages, or asked for it.

### delete-chat

`sigcli delete-chat --chat <id|name> [--account a] [--json]` deletes the chat
as "Delete chat" on a phone does, and then its saved copy here. A running sync
does it; without one the command connects for that one request, and first
takes what Signal held for the device (so that a message that came for the
chat meanwhile does not begin it again a moment later). The answer is
`{"chat": "<id>", "deleted": true, "left": <bool>}`.

- **A group is left first**, as the phone has you leave a group before
  deleting it: its members see that you left. `left` is false when the account
  was no longer in the group (or only invited to it: an invitation never
  accepted cannot be read, so it is not declined, and stays on the phone). As
  on the phone, the only administrator of a group others are in cannot leave
  it: the command fails and nothing is deleted.
- **Your own devices** are told to delete the chat (a "delete for me" of the
  whole conversation, naming its newest five messages, yours and others', as
  this computer has them). Each deletes what it has of the chat up to the
  newest of those, and the chat with it; a message that reached the phone but
  not this computer stays there.
- **Here**, every message of the chat goes from `main.jsonl`, with its files in
  `files/` (a file another chat still has stays) and the files it still waited
  for; then its `chat` frame, and what sigcli keeps of it beside the file: its
  Screener entry, its draft, what is unread of it, its report tokens. Whoever
  the chat was with stays in the file as a `recipient`: other chats' lines may
  name them. The bar and `chats` no longer show it, and `watch` prints a line
  of kind `gone` for it.

Nothing is removed here unless Signal took the delete. There is no undo: the
saved history goes too. A message that arrives afterwards begins a new chat,
with an id of its own (a deleted chat's id is never given again). Note to Self
is refused. A chat deleted on another of your devices, or a message request
answered there with delete, block and delete, or report spam, is deleted here
too, the same way (only as far as the newest message that device named).

### report-spam

`sigcli report-spam --chat <id|name> [--account a] [--json]` reports the chat
as spam, as "Report spam" on a phone does, and deletes it as `delete-chat`
does. The answer is `{"chat": "<id>", "reported": <bool>, "blocked": <bool>,
"deleted": true, "left": <bool>}`.

- A group is left first, as `delete-chat` leaves it (and an administrator who
  cannot leave it has reported nothing).
- Signal is told of the chat's newest messages from others, up to three, by
  what its server attached to each as it delivered it (a message's id on the
  server and its reporting token). sigcli keeps those for each chat's newest
  three in `.sigcli/report-tokens.json`, never in `main.jsonl`, and only for
  messages delivered to it while it ran: a history transfer has none. A report
  Signal refuses is said in the sync's log and does not stop the rest.
  `reported` is true when at least one went through.
- Your other devices are told it was reported: for a person "block and report
  spam", and the person is blocked (`blocked`; their `recipient` frame says
  `blocked`); for a group "report spam", and nobody is blocked.
- Then the chat is deleted, everywhere, as `delete-chat` deletes it.

A chat with nothing to report it by (nobody wrote in it while sigcli ran) is
blocked and deleted with `reported` false; at a terminal the command says
that Signal was not told it was spam. Unblock someone on the phone. Note to
Self is refused.

### screener

```
sigcli screener [--refused] [--account a] [--json]   the chats that wait (or the refused ones)
sigcli screener approve <chat>...   yes: a chat like any other from now on
sigcli screener refuse <chat>...    no: it stays hidden, and is never unread
sigcli screener block <chat>...     no, and block them on Signal too
```

The Screener holds back a chat that someone you don't know begins: it is
saved like any other (in `main.jsonl`, with the same exceptions as every
chat: nothing disappearing, no view-once media), but it does not count as
unread and the bar does not light up for it until you say yes or no. The list
is `.sigcli/screener.json`, by chat id; a chat it does not name is in. It
only hides: nothing is deleted, and waiting and refused chats can be read in
`main.jsonl` and with `messages` like the rest.

- Only a chat that is new to the file and is made by a message Signal delivers
  while sigcli is linked is screened. What a phone transfers at linking is
  never screened, so linking screens nobody, and a chat the file already has
  is never screened later.
- Someone you know is never screened. On Signal that is someone in the
  account's own contact list (a name from your phone's address book, or a
  nickname you gave them in Signal), or someone Signal's own records say you
  accepted messages from (a message request you answered, someone you wrote
  to: what Signal calls profile sharing). sigcli takes this from what
  signalmeow keeps of the account's synced settings. Nobody is held back on a
  guess: while those settings have not been read yet (the first moments after
  linking), or when a person cannot be looked up, their chat is let in.
- A group waits when the message that makes its chat shows you were only
  just added or invited, by someone else: a group change that adds or
  invites you (it waits even when the group itself could not be read from
  Signal's servers, as an invited account usually cannot), an invitation not
  yet accepted, or the notice of a group made with you in it. A group you
  were in before sigcli first heard of it (linked without a history
  transfer, its first message arrives later) is not new to you and never
  waits; nor does a group whose first message is an ordinary one and which
  Signal's servers could not be asked about.
- Letting a chat in happens through `screener approve`, writing in the chat
  from any of your devices or with `sigcli send`, accepting a person's message
  request or saving them to your contacts on your phone, or accepting a
  group's invitation on your phone (both learned from Signal by the sync). A
  chat refused here stays refused.
- `screener block` tells your other devices to block the person, the way a
  linked device does (the "block" answer to a message request), and your
  phone, which keeps the block list, blocks them everywhere; this device drops
  their messages from then on. It needs a connection (the running sync, or one
  made for the request). It is for people: a group is refused here and left or
  blocked on the phone. `approve` undoes a refuse, not a block: unblock on the
  phone.

A sync started by a sigcli from before these commands answers them with an
error that says to update and restart it.

### draft

```
sigcli draft create --to <chat> --message <text>
sigcli draft create --to <chat> --file <path> [--caption <text>]
sigcli draft list | show <id> | edit <id> … | send <id> | delete <id>...
```

The command is wacli's ([commands.md](commands.md#draft)): a message written
for a chat `sigcli chats` lists and not sent, one a chat, with
`<account folder>/<chat id>` as its id. Signal keeps no draft for an
account's devices to share (each app keeps its own), so a draft is on this
computer alone, in `.sigcli/drafts.json`: the phone does not show it. The
Messages app shows it in the chat's message box. `draft send` sends as
`send` does, with everything said below, and nothing is sent before it. A
message that went out and could not be saved afterwards fails with the code
`sent`: its draft is gone, and it must not be sent again.

### send

```
sigcli send text --to <chat> --message <text>
sigcli send file --to <chat> --file <path> [--caption <text>]
```

`--to` is a chat id, the name of a person or group (whole, but in any
case: names match ignoring case), or the phone number
of someone the account already knows (sigcli does not look numbers up with
Signal). A name several share is refused. A running sync does the sending.
The message is saved as your other devices have it; in a chat with
disappearing messages it is sent with the chat's timer and not stored.

Every Signal message repeats its chat's disappearing-message timer, and one
sent without it does not disappear for the other side and can turn the timer
off for both. So sigcli never sends on a guess:

- **to a person**, it refuses until it has seen that chat's timer: in a
  transferred history, or with any message in that chat since linking (from
  either side, from any of your devices). The error says so. There is no
  override; signalmeow gives no way to read a contact's timer from the
  account's synced settings.
- **to a group**, the group is read from Signal's servers as the message
  goes (afresh, not from the library's day-long memory of it), and its timer
  of that moment is used; if the group cannot be read,
  nothing is sent.

### edit

```
sigcli edit [--account a] --chat <id|name> --id <message-id> --message <text> [--message-escapes]
```

Changes the text of one of your own text messages for everyone in the chat, as
"Edit" on Signal does, and folds the new revision into `main.jsonl` right away.
`--id` is the message's ID from `sigcli send`, `sigcli messages --chat <chat>
--json`, or `sigcli search` (a message keeps its original `<sent ms>-<author
id>` across edits). Signal takes up to 10 edits within 24 hours of when the
message was first sent (no time or count limit in Note to Self); older or
over-edited messages, someone else's messages, deleted messages, messages with
files, and chats with disappearing messages on are refused. `--json`:
`{"chat": "<id>", "id": "<message-id>", "edited": true}`.

### watch

`sigcli watch [--chat c] [--since ms] [--include-mine] [--account a]` prints a
JSON line per new, edited or deleted message the running sync saves, in the
shape wacli's and tgcli's `watch` use: `source` is `"signal"`, `thread` the
chat id, `id` `<sent ms>-<author's recipient id>`, `ref` the account's
`main.jsonl`. Chats in the Screener are watched like any other: `chats
--json` says how each stands. A chat deleted (with `delete-chat` or
`report-spam`, or on another of your devices) prints one line of `kind`
`"gone"`, `id` `<chat id>:gone-<ms>`, and no line for each of its messages.

### doctor

`sigcli doctor [--verify] [--json]`: `.data.sync_running`, `.data.libsignal`
(the pinned libsignal version), and per account `.data.accounts[]` `.linked`,
`.connected`, `.history` (`awaited: …`, `in progress: …`, `done: …`,
`given up: why`, or `none pending`), `.spooled` (events waiting for the
account's file), `.retrying` (own messages waiting for a failing disk), `.messages`, `.pending_media`, `.pending_changes`,
`.problems`; with `--verify`, `.valid_export` from libsignal's validator.

### logout

`sigcli logout [--account a]` removes this computer from the account's linked
devices and forgets its keys. The folder is kept; linking again continues it.

### skill, completion

`sigcli skill install|show|remove` manages the bundled agent skill
(`sigcli/skill/SKILL.md`, with its "Limits" section); `sigcli completion
bash|zsh|fish` prints shell completions.

## Unlinked, and what is and is not deleted

Signal answering "not authorised" once is not believed: the sync reports an
account unlinked (exit status 3) only after Signal refused the device on
three connections in a row; a connection that held for five minutes in
between starts the count anew. sigcli itself deletes nothing on that report:
the session stays in the store until `sigcli logout`, or until `sigcli auth`
links the account again (which replaces a session the sync reported dropped,
and says that the old device may still be listed on the phone, where it can
be removed).

One path is not sigcli's, and it ends the link: when Signal's server rejects
an upload of this device's keys (HTTP 422), signalmeow by itself deletes every
pre-key of the device and all its sessions and empties its password, before
sigcli is asked. A device in that state could still connect, but could
decrypt nothing sent to it: each message would fail, be acknowledged and be
lost, and each failure would ask its sender to send again. So sigcli does not
connect it again. It stops saving for that account (the others carry on; exit
status 4 when it was the last), remembers that across restarts, and `sigcli
doctor` says: this device's keys were cleared by Signal's library after the
server rejected a key upload; nothing more can be saved for this account
until it is linked again: run `sigcli logout --account <account>`, then
`sigcli auth`; the saved folder is kept and the new link merges into it. The
one thing sigcli puts back is the device's password, so that `logout` can
still remove the device on Signal's side.

A new session knows nothing of the one before it. On `logout`, and whenever
`auth` adopts a link, what the old session knew of itself is cleared: the
wait for a history transfer, the spools, the sync's status, and what it had
seen of each chat's disappearing-message timer (so nothing is sent on an old
session's word). When a link is made again with a history transfer, the
phone's frames win for chats and people the file already has: each chat's
timer, mute, archive and unread mark, people's names, and each group as the
phone has it. The saved messages, the read state, the Screener's list and the
attachments still to fetch are kept.

## Checklist for a first supervised link

**The first link (receive-only). Do, and watch, in this order:**

1. Stop the service: `systemctl --user stop sigcli-sync`.
2. Run `sigcli auth` in a terminal and scan the QR; the phone lists "sigcli
   (Omarchy <architecture>)". On the phone choose "Transfer message history".
3. Keep the computer awake and online until `sigcli doctor` shows the history
   as done: `HISTORY awaited: …` first, then `in progress: reading…`, then
   `done: transferred`. Do not press Ctrl+C while the archive is being read.
4. Start the sync (`systemctl --user start sigcli-sync`) and run `sigcli
   doctor --verify`. Expect `LINKED true`, `CONNECTED true`, `VALID_EXPORT
   true`, `SPOOLED 0`, `RETRYING 0`, `LIBSIGNAL` the pinned version, and "No
   problems found."
5. Watch `PENDING_MEDIA` fall as `files/` fills, and `PENDING_CHANGES` return
   to 0 within about half a minute of activity.
6. No `sigcli send` during this first test.
7. Stop and report if the journal (`journalctl --user -u sigcli-sync`)
   repeatedly says a message could not be decrypted, or `doctor` shows the
   history given up or the device refused.

What else only a real account can confirm, in the order to try it:

1. `sigcli auth`: the QR draws and is replaced about every 45 s; the phone
   lists "sigcli (Omarchy <architecture>)".
2. On the phone choose "Transfer message history": `sigcli doctor` shows
   `history`, then `main.jsonl` appears. Link once more without it: the
   transfer is then not waited for at all (the one-time key should be present
   only when Transfer was chosen).
3. `sigcli doctor --verify` on the phone's own frames.
4. `files/` fills for recent attachments only; `pending_media` reaches 0.
5. With the service running: a text, a photo, a reaction, an edit, a delete,
   a disappearing message, a view-once photo. The last two never appear, and
   every disappearing message does carry its timer (`expireTimer`).
6. Reading a chat on the phone lowers the bar's unread count.
   `sigcli mark-read` does the same from here: the phone stops showing the
   chat unread, and the sender sees "read" if your read receipts are on.
   `sigcli screener block` on a test contact: the phone lists them as blocked.
7. `sigcli send` to a person and to a group; a chat with a timer keeps it.
8. Restart the service several times in a row: the contact-list request at
   each start is tolerated by the phone.
9. Remove the device on the phone (Linked devices): the service stops with
   status 3 after three refusals (HTTP 401 or 403 when connecting), and
   `session.db` is still there.
10. Not reproducible on demand: a sigcli too old for Signal's servers should
    be told so with HTTP 499 when connecting, and stop with status 4.

## Limits

- Nothing from before linking without a history transfer; attachments older
  than about 45 days at linking are absent.
- Disappearing messages and view-once media are never stored.
- Signal drops a linked device that does not connect for a long time: keep
  the service running. `sigcli auth` links again into the same
  folder.
- Changed names show in the file within 15 minutes. A chat's mute and
  archive state is what the phone transferred at linking and is never
  updated afterwards (Signal's library reads only names from the account's
  synced settings); without a transfer it is unknown. So the unread count
  leaves out the chats that were muted or archived at linking.
- Names of people are fetched when they first write; a group that cannot be
  read at that moment is recorded by its key and filled in at its next
  message.
- Without a history transfer the account's own name in the `account` frame is
  what was known at linking (often empty), and its settings are Signal's
  defaults: only the phone knows the real ones.
- An index of the file is held in memory (about 60 bytes per message) and
  rebuilt by reading the file at start.
- A sent file is read into memory whole (Signal's limit is 100 MB).
- `sigcli send` to a person works only once that chat's disappearing-message
  timer has been seen (see send).
- `sigcli mark-read` cannot name disappearing messages it never saved, nor
  clear a chat's "marked unread" on the phone (see mark-read).
- `sigcli report-spam` can report only messages delivered to sigcli while it
  ran (Signal attaches what reports a message as it delivers it); a chat with
  none is blocked and deleted unreported. `sigcli delete-chat` cannot decline
  a group invitation never accepted, and its only administrator cannot leave a
  group others are in (see delete-chat).
- A chat deleted on another device goes here only as far as the newest message
  that device named; a message it never had stays, and keeps the chat.
- The Screener knows people by the account's synced contact list and Signal's
  record of whom it accepted; it cannot know a group you were added to from
  one you were in already unless the message that brings it says so (see
  screener).
- A message you sent from another device is handed to sigcli once. If the
  disk refuses it at that moment it is kept (in `.sigcli/retry.jsonl`, or in
  memory if that cannot be written either) and saved when the disk allows; a
  crash in between loses it.
- The attachment size limit is checked against what was actually fetched,
  after it was fetched: a sender who understates a file's size costs the
  download, not the disk.
