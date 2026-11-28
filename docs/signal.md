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
`sigcli doctor` and stops with exit status 4.

It never marks anything read, sends no read or viewed receipts and no typing
indicators, and sends a message only when `sigcli send` is run.

## Layout

```
~/Signal/                       the Signal folder (--dir, SIGCLI_DIR)
  +15551234567/                 one folder per linked account: its number, until renamed
    main.jsonl                  line 1: BackupInfo; then one backup Frame per line
    metadata.json               {"version":1}
    files/ab/abcdef….jpg        attachments: files/<2 hex>/<SHA-256 of the file, hex>[.<ext>]
    .sigcli/                    sigcli's bookkeeping, not part of the export
      account                   the account's id (ACI): finds a renamed folder
      pending.jsonl             changes to earlier lines, queued (see below)
      media-queue.json          attachments still to fetch
      unread.json  status.json  spool.jsonl  tmp/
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

- **New things are appended**: a message is one whole line, written and synced
  before Signal is told it arrived. A recipient or chat first seen after
  linking is appended just before the first message that needs it (the format
  allows that, and Signal Desktop does it too).
- **Changes to an earlier line** (an edit, a reaction, a delete, a read flag,
  a fetched attachment's hash) first go to `.sigcli/pending.jsonl`, synced to
  disk, and are folded into `main.jsonl` once the queue has been quiet for 2
  seconds (at the latest after 30): the file is rewritten from the earliest
  changed line to its end into a clone (a reflink where the filesystem has
  them, as btrfs does; a plain copy otherwise) which is renamed over the
  original. A reader, or a crash at any point, sees the file before the change
  or after it; opening the folder again finishes what a crash interrupted.
- **Head frames** (a recipient's name, a chat's mute, archive or timer state,
  the account) rewrite nearly the whole file, so they are folded at most every
  15 minutes and when the sync stops. Until then the file is valid and shows
  the older state.
- `tail -F main.jsonl` shows appended lines, but a fold replaces the file: to
  follow, use `sigcli watch`.

Measured on this project's development machine (btrfs, 100,000 messages, a
31 MB file; two runs, the second beside other work): a change to a recent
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
| read on another of your devices | `incoming.read` |
| a group's changes | `updateMessage.groupChange`: name, description, timer, members added, left or removed are told apart; anything else is a generic update. The group's `recipient` frame is refreshed |
| a chat's disappearing-message timer changing | `updateMessage.expirationTimerChange`, and the `chat` frame |
| a payment | `paymentNotification` with its note only |
| a message needing a newer Signal | `updateMessage.simpleUpdate` `UNSUPPORTED_PROTOCOL_MESSAGE` |
| your own messages from other devices, and from `sigcli send` | `outgoing` |

**Never stored**, exactly as in Signal's own export (libsignal's exporter
enforces both, and tests check): **disappearing messages** (any message with a
timer, whether or not it has started: no line, no file) and **view-once
media** (the message keeps a `viewOnceMessage` line; its media is never
fetched). So a chat with a timer on shows nothing, and absence never means a
message was not sent. This is the repository's rule for all three tools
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

## Settings

| Flag | Environment | Default |
|---|---|---|
| `--dir` | `SIGCLI_DIR` | `~/Signal` |
| `--store` | `SIGCLI_STORE_DIR` | `$XDG_STATE_HOME/sigcli` (`~/.local/state/sigcli`) |
| `--account` | `SIGCLI_ACCOUNT` | all accounts when reading; the only linked one when sending |
| `--json` | | off: the shared envelope `{"success","data","error"}` |
| | `SIGCLI_MAX_FILE_MB` | 64: larger attachments are not fetched (0: no limit) |

## Commands

Exit status: 0; 1 for an error; 3 when the account is not linked (or Signal
removed this device): run `sigcli auth`; 4 when the sync stopped for good
because Signal's servers refuse this version: update sigcli. The systemd unit
does not restart on 3 or 4.

### auth

`sigcli auth` draws a QR code in the terminal (redrawn as each code expires)
to scan with the phone: Signal → Settings → Linked devices → Link a new
device. The phone lists the computer as "sigcli (Omarchy <architecture>)". It
then saves what the phone transfers, if anything, and exits when nothing new
has come for `--idle-exit` (1 minute). Run it once per account, with the sync
stopped (`systemctl --user stop sigcli-sync`), and start the sync again after.

### sync

`sigcli sync` saves what Signal has for this device and exits when idle;
`sigcli sync --follow` keeps running: the `sigcli-sync` user service
(`sigcli/contrib/systemd/sigcli-sync.service`), one process for all accounts.
It serves `send` and `watch` over a local socket and writes the Messages bar
widget's line (`$XDG_RUNTIME_DIR/messages/signal.json`): each account's state
(`connected`, `connecting`, `unlinked`, `stopped`) and how many chats hold
messages you have not read on your own devices, muted and archived chats left
out.

### chats

`sigcli chats [--query text] [--account a] [--json]` lists each chat's id (its
`chatId` in the file), kind, name, message count and last message time.

### send

```
sigcli send text --to <chat> --message <text>
sigcli send file --to <chat> --file <path> [--caption <text>]
```

`--to` is a chat id, the exact name of a person or group, or the phone number
of someone the account already knows (sigcli does not look numbers up with
Signal). A name several share is refused. A running sync does the sending.
The message is saved as your other devices have it; in a chat with
disappearing messages it is sent with the chat's timer and not stored.

### watch

`sigcli watch [--chat c] [--since ms] [--include-mine] [--account a]` prints a
JSON line per new, edited or deleted message the running sync saves, in the
shape wacli's and tgcli's `watch` use: `source` is `"signal"`, `thread` the
chat id, `id` `<sent ms>-<author's recipient id>`, `ref` the account's
`main.jsonl`.

### doctor

`sigcli doctor [--verify] [--json]`: `.data.sync_running`, and per account
`.data.accounts[]` `.linked`, `.connected`, `.history` (while a transfer is
awaited or read), `.messages`, `.pending_media`, `.pending_changes`,
`.problems`; with `--verify`, `.valid_export` from libsignal's validator.

### logout

`sigcli logout [--account a]` removes this computer from the account's linked
devices and forgets its keys. The folder is kept; linking again continues it.

### skill, completion

`sigcli skill install|show|remove` manages the bundled agent skill
(`sigcli/skill/SKILL.md`, with its "Limits" section); `sigcli completion
bash|zsh|fish` prints shell completions.

## Limits

- Nothing from before linking without a history transfer; attachments older
  than about 45 days at linking are absent.
- Disappearing messages and view-once media are never stored.
- Signal drops a linked device that does not connect for a long time: keep
  the service running. `sigcli auth` links again into the same
  folder.
- Changed names and mute or archive state show in the file within 15 minutes;
  mute and archive changes made after linking are not learned at all (Signal's
  library reads only names from the account's synced settings), so the unread
  count leaves out the chats that were muted or archived at link time.
- Names of people are fetched when they first write; a group that cannot be
  read at that moment is recorded by its key and filled in at its next
  message.
- Without a history transfer the account's own name in the `account` frame is
  what was known at linking (often empty), and its settings are Signal's
  defaults: only the phone knows the real ones.
- An index of the file is held in memory (about 60 bytes per message) and
  rebuilt by reading the file at start.
- A sent file is read into memory whole (Signal's limit is 100 MB).
