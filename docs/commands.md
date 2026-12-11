# Commands

Global flags: `--dir` (`WACLI_DIR`, default `~/WhatsApp`, holding
a folder per account; old name `--archive`), `--store` (`WACLI_STORE_DIR`, the sessions), `--date-format` (`WACLI_DATE_FORMAT`, a Go
time layout matching your phone's region; set it before the first `auth`: the
folder records the format its lines are written in and keeps using it, whatever
a later command or the service is given), and the output flags below.

## Output

At a terminal a command prints text for people. When its output is piped or
redirected, or with `--json`, it prints one line of JSON, the envelope the
owner's other tools use (cloudmail, hey):

```json
{"ok":true,"data":[…],"summary":"3 chats","breadcrumbs":[{"action":"read","command":"wacli messages --chat <id>","description":"A chat's newest messages"}],"meta":{…}}
```

`data` is the result, `summary` says it in a few words, `breadcrumbs` suggest
next commands (placeholders look like `<id>`; always a list), and `meta` is
there when a command has more to say (`search`: `more`, `limit`).

| Flag | Prints |
|---|---|
| `--json` | the envelope, at a terminal too |
| `--quiet` | `data` alone, as JSON |
| `--ids-only` | the `id` of each result, one per line |
| `--count` | the number of results |
| `--styled` | the text for people, when piped too |

Only one of them at a time. `--ids-only` and `--count` are for results that
are a list (`chats`, `messages`, `search`, `screener`, `draft list`); elsewhere they are a
usage error. `backfill` and `refetch` have a `--count` of their own (messages
per request), which is what the flag means there.

`sync`, `auth` and `skill` print a log, and `watch` a stream of one JSON
object per line: being piped changes nothing for them (`sync --json` and
`auth --json` still print their summary in the envelope).

A failure goes to standard error, never standard output: as its message at a
terminal, and where the result would have been JSON as

```json
{"ok":false,"error":{"code":"not_found","kind":"not_found","message":"no saved chat is \"x\" (see `wacli chats`)","hint":"…"}}
```

| Exit status | `code` | `kind` | |
|---|---|---|---|
| 0 | | | it did what was asked |
| 1 | `usage` | `usage` | a command line that is wrong |
| 1 | `error` | `other` | any other failure, among them what a running sync answered |
| 1 | `not_installed` | `unavailable` | `open` found no Messages app on this computer |
| 1 | `sent` | `other` | `draft send`: the message went out and something after that failed (it was not saved here); the draft is gone, and it must not be sent again |
| 1 | `changed` | `other` | `draft send --rev`, `draft edit --rev`: the chat's draft is not that revision any more (written anew since it was read); nothing was sent or changed |
| 2 | `not_found` | `not_found` | no saved chat, or no draft, of that name or id |
| 3 | `not_linked` | `auth` | the account is not linked (any more): run `auth` |
| 4 | `halted` | `unavailable` | the messenger stopped the sync for good: `doctor` says why |
| 7 | `no_sync` | `unavailable` | `watch` found no running `sync --follow` |
| 8 | `ambiguous` | `usage` | a name several chats or accounts have: pass an id, or `--account` |

tgcli and sigcli write and exit the same way.

One process owns the WhatsApp sessions at a time. While `sync --follow` runs,
`send`, `edit`, `draft send`, `backfill`, `refetch`, `import`, `mark-read`, `archive`,
`unarchive`, `delete-chat`, `report-spam` and `screener block` hand their work
to it; stopping the client (Ctrl+C) stops that work. `watch` streams from it.
`chats`, `messages`, `search`, `open`, `draft list`, `draft show`, `screener`
(listing) and `doctor` only read, and work any time.

Where the environment variable `GHOST_SOURCES` names a file (an agent's
harness sets it, to show what an answer was drawn from), `chats`, `screener`,
`messages`, `draft list` and `draft show` add a line of JSON to it for each
chat they show, and `search` for each hit (its `id` then ends in
`#<message id>`), at most 50 for a list: `{"app":"wacli","id":"<account folder>/<chat id>","how":"listed"|"read","title":"<the chat's name>","from":"<who wrote its newest message>","at":<unix ms>,"text":"<its first 300 characters>"}`.
tgcli and sigcli do the same under their own names. Without the variable
nothing is written. The lines hold other people's words, so they go only
into a regular file of yours that nobody else can read: one the command
makes is `0600`, and a file others can read, a symbolic link, a pipe or a
file of another user's is left as it is (the command shows what it shows all
the same).

## Accounts

Every linked WhatsApp account has a folder in the WhatsApp folder (named after its
number, `+15551234567`, until you rename it) and a session in the store.
`--account <number|folder name>` (env `WACLI_ACCOUNT`) chooses one; numbers
match in any spelling (`+1 555 123 4567`, `15551234567`, the JID), folder
names case-insensitively. With one linked account it is never needed (a
logged-out one stays listed, for its folder, but isn't counted). With several,
`send`, `edit`, `backfill`, `refetch`, `import`, `mark-read`, `archive`, `unarchive`,
`delete-chat`, `report-spam` and `logout` fail without it, listing the accounts
(`messages`, `draft` and `screener` need it when several accounts share a chat
name); `chats`, `search`, `draft list`, `screener`, `doctor` and `watch` show
every account unless given one. `sync` always serves every linked account.

Rename an account's folder by hand, with the sync stopped: wacli finds it by
its `.wacli/account` file and records the new name (see
[folders.md](folders.md#accounts)). The first command after upgrading from a
version without accounts moves the chat folders and session into the account
folder by itself.

## auth

```bash
wacli auth [--phone +NUMBER] [--history-days N] [--idle-exit 3m]
```

Links a WhatsApp account to this computer as a companion device (QR code, or
a pairing code with `--phone`) and saves what the phone sends, with media,
into the account's folder (`<dir>/+<number>/`, made once the phone has
paired). Accounts linked before keep working; run it once per account. It
needs the store to itself: stop a running sync first (`systemctl --user stop
wacli-sync`) and start it again afterwards, so it serves the new account too.
Linking an account that is linked already is refused (the extra link is
removed again; if you removed this computer's link on the phone while no sync
ran, `wacli logout --account A` first); one that was logged out picks up its
old folder. It asks for
a **full** history sync, as WhatsApp Desktop does. That request is part of
the linking handshake, so it only applies to a new link: run `wacli logout`
(`--account A` with several) first to relink. History arrives in batches over several minutes; keep the phone
online. `--history-days` limits how far back; `--idle-exit` is how long to wait
after the last batch.

## sync

```bash
wacli sync [--follow] [--idle-exit 30s]
```

Saves everything WhatsApp delivers to every linked account: new messages,
the backlog queued while wacli was offline, edits, deletes, group changes, and
downloads media. View-once media is never downloaded: its line reads
`‎image omitted` (or video, audio) and stays so. A message sent with a
disappearing timer is saved while it exists and removed, with its media, when
its time is up: what is due goes when the sync starts, every 30 seconds
while it runs and once more before it exits (`auth` does the same), and one
that arrives after its time is not saved (see `folders.md`). Nothing is
removed while the computer's clock is more than a day ahead of the last time
WhatsApp gave (`doctor` reports it). Without `--follow` it stops once all are idle (`--json`
prints one summary, or a list with several accounts). With `--follow` it runs
until stopped (normally as the `wacli-sync` systemd user service; see
whatsapp.md), one process and one connection per account. An account WhatsApp
unlinks or stops for good is left out and the others carry on. If WhatsApp unlinks
the last account, it exits with status 3 so the service stops restarting. If
WhatsApp ends the connection for good another way (another client took over
the session, a temporary ban, an outdated wacli), it exits with status 4 and
`wacli doctor` shows why; the service then stays stopped. Deal with the cause
(close the other client, wait out the ban, update wacli), then
`systemctl --user start wacli-sync`. `auth` and `sync` without `--follow` exit
the same way.

With `--follow` it also says how every account stands, for the bar widget:
one line of JSON in `$XDG_RUNTIME_DIR/messages/whatsapp.json`, written whenever it
changes and again every 30 seconds, and removed when the sync ends.

```json
{"at":1764300000,"folder":"/home/alex/WhatsApp","accounts":[{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee","at":1764299940,"id":"14155550100@s.whatsapp.net","from":"Dana Lee","kind":"text","text":"at one"},{"name":"Book club","at":1764299100,"id":"120363000000000009@g.us","from":"Maya Chen","kind":"media"}],"waiting":1,"screener":[{"name":"+62 811-1111-111","at":1764298000,"id":"6281111111111@s.whatsapp.net"}]}]}
```

- `at`: unix seconds when it was written; a line older than two minutes was
  left by a sync that was killed.
- `folder`: the WhatsApp folder (`--dir`).
- `accounts`: every account, linked or not. `name` is its folder; `state` is
  `connected`, `connecting`, `unlinked` (run `wacli auth`) or `stopped`
  (`wacli doctor` says why); `unread` counts its chats with messages you
  haven't read.
- `chats` (left out when there are none): those chats, the one written to
  last first, up to 20 (so `unread` can be more). Each carries `name` (one
  line of at most 80 characters), `at` (when it was last written to in unix
  seconds, which puts the chats of every messenger in one order), `id` (the
  chat as `chats` lists it, for opening that chat in the Messages app), and
  what its newest message says: `from` (who wrote it), `kind` (as `watch`
  gives it) and `text`, the start of it on one line of at most 120 characters
  (left out for a file with no caption). tgcli and sigcli write the same field
  in their own lines. The file is in the session's runtime directory, which
  only you read, and is removed when the sync ends; what a message that has
  since disappeared said is gone from it within half a minute.
- `waiting` and `screener` (left out when nobody waits): how many chats wait
  in the [Screener](#screener), and each one's `name`, `at` and `id`. Nothing
  of what they said is in the line, and they are not counted in `unread`.

A chat becomes unread when a message from someone else arrives while the sync
runs, and stops being unread when you read it, answer in it or mark it read,
on any of your devices. Chats muted or archived on the phone aren't counted,
nor are chats that wait in the Screener or were refused there, and nor is
what was already unread when the account was linked. Fields are
only ever added to the line: the bar widget is installed apart from the tools,
and one from before a field ignores it, as a newer widget takes a missing
field for empty.

## backfill

```bash
wacli backfill --chat <name|number|JID> | --all [--account A] [--count 50] [--requests 1000] [--wait 1m]
```

Asks the phone for older history, page by page, starting from the newest
message and following the phone's own order, so gaps in the middle of a chat
are filled too. Progress is saved per chat, so a later run continues where
this one stopped (`--requests` caps the pages per run); a chat is marked
complete when the phone has nothing more. The phone must be online: `--all`
gives up (exit status 1) when the first three chats get no answer or the
connection is lost. Phones don't
hand linked devices everything; for the rest, use `import`.

## refetch

```bash
wacli refetch [--chat <name|number|JID>] [--account A] [--again] [--count 50] [--wait 30s]
```

Finds lines with nothing after the sender's name and asks the phone for the
history around them again (between your phone and wacli only; nothing is sent
to the chat). Lines wacli can show are filled in, and every message's type is
reported, e.g. `album`, `deleted`, `not on phone`, or the WhatsApp field name of
a type wacli can't show yet. Types are remembered in `.wacli/refetched.json`, so
a line is asked about once; `--again` asks about all of them. Album headers stay
empty: iPhone exports show them that way. Messages missing from the folder
that come along are added, as with `backfill`.

You rarely need to run it. New empty lines don't need the phone: their type is
known when they're saved, so it's logged (unless it's an album) and
recorded. For lines left from before, a running `sync --follow` asks by itself,
five requests at a time, whenever WhatsApp is in use on the phone (a message
sent or a chat read there): WhatsApp answers only while it's open, so nobody has
to keep it open for this. A line the phone says nothing about three times, while
answering about others, is recorded as `no answer`. `wacli doctor` shows how
many lines are left.

## import

```bash
wacli import "WhatsApp Chat - Maya.zip" [--chat <name|number|JID>] [--account A]
```

Merges an iPhone export (zip or folder) into the saved chat. Entries already
there are matched by sender, time (within 2 seconds) and content; missing ones
are added; attachments fill in entries that say `… omitted`. Importing the same
export again changes nothing. The chat is found from the export's name; pass
`--chat` when two chats share it. The export is read in the folder's date
format, so it must come from a phone in the same region settings (while `sync
--follow` runs, the import is done by it, with its `--dir`). Times are matched in the computer's time zone, as the export
wrote them in the phone's: if the two differ, stop the sync and run the import
with `TZ` set to the phone's zone (e.g. `TZ=Asia/Makassar wacli import …`), or
every line is added again.

Lines of disappearing messages that wacli removed when their time was up
(within the last 90 days) are left out, and counted in the result. Every
other line is kept as exported: an export tells no timer, so a disappearing
message that was still on the phone when it was exported stays in the folder
after it is gone from the phone.

## chats

```bash
wacli chats [--query text] [--account A] [--json]
```

Lists each chat's last message time, number of entries, account, name, JID
and folder; `--json` adds the full path and whether its history is complete,
and what a list of chats shows, in fields tgcli and sigcli give under the same
names:

- `id`: the chat as `watch` names its thread (the JID).
- `unread`: it holds messages you haven't read, as the sync last saw (it
  writes that down within seconds). Muted and archived chats too, which the
  bar leaves out.
- `muted`: it is unread, and muted or archived on the phone,
  which is why the bar does not count it.
- `archived`: it is in the archive on the phone, read or not, as the sync
  last wrote down (every half minute, and when `wacli archive` moves one).
- `screen`: `in`, `waiting` or `out` (see [screener](#screener)).
- `last_from`, `last_from_me`, `last_kind`, `last_text`: who wrote the newest
  message, and its kind and text as `watch` gives them.

## messages

```bash
wacli messages --chat <name|number|JID> [--account A] [--limit 50] [--before <unix ms>] [--json]
```

Prints one saved chat's messages, oldest first: the newest `--limit` of them
(`0` for all), or with `--before` the ones sent at or before that time. To go
further back, ask again with `--before` set to the oldest `at` you have: the
messages of that very second come again, and are told apart by `id`. With
`--json` each message is the object [`watch`](#watch) prints, with `kind`
`text`, `media`, `system` or `delete` (a message deleted for everyone: no
text, no file); an edited message comes once, with its current text.

It reads the chat's folder and nothing else: it opens no WhatsApp connection,
works whether or not the sync is running, and marks nothing read. `--account`
is needed only when several accounts have a chat of that name.

## search

```bash
wacli search [words] [--exact "a phrase"] [--any "words"] [--none "words"] [--from <name|number|me>]
             [--chat <name|number|JID>] [--account A] [--since T] [--before T] [--limit 25] [--all]
```

Searches the saved messages of every chat of every account, or of one chat
(`--chat`, named as for `messages`) or one account, and prints the newest
hits first: 25 of them, `--limit` many, or with `--all` every one.

- Every word given must be in a message's text, in any order; `--exact` is a
  phrase that must be there as written, `--any` words of which one is enough,
  `--none` words that must not be there. Case never matters, and a word
  matches inside a longer one (`ticket` finds `tickets`). Only the text is
  searched, a file's caption included: not names, not file names.
- `--from` keeps one sender: part of the name as the chat's file has it, a
  number in any spelling, or `me` for what you sent.
- `--since` and `--before` take a day (`2026-11-30`, in the computer's time
  zone, from its start: `--before` a day leaves that day out), an RFC 3339
  time, or unix milliseconds as `messages --before` does; a message sent at
  that very time is in.
- Without any words it lists what was said: `wacli search --from Maya --since
  2026-11-01`. System lines and deleted messages are never hits.

For people a hit is two lines: the chat (and the sender, in a group), when,
the account, the chat's id and the time in unix milliseconds; then the text.
With `--json`, or piped, each hit is the object [`watch`](#watch) prints, as
`messages` gives it, and `meta` says whether there may be more (`more`). To
see what was said around a hit: `wacli messages --chat <thread> --account
<account> --before <at>`. For the hits before a page: the same search with
`--before` set to the last hit's `at`.

Like `messages` it reads the folders alone: no connection, no need for a
running sync, nothing marked read. It opens a chat at a time, the one written
to last first, and stops as soon as the hits it has are newer than anything
in the chats left, so the newest hits of a common word come at once whatever
the size of the folders; a word that is nowhere reads them all. tgcli reads a
chat's `result.json` a message at a time and sigcli makes one pass over an
account's `main.jsonl`, both passing over a message whose line cannot hold the
words without parsing it. (sigcli reads every account's file to the end:
its lines are not in the order of their times.)

## open

```bash
wacli open [<account folder>/<chat id>[#<message id>]]
```

Shows one chat in the window of the [Messages app](app.md): the app is
started if it is not running, and its window is brought forward and moved to
the chat if it is. `tgcli` and `sigcli` have the same command. The id is one
argument, in the shapes the commands that show chats say where
`GHOST_SOURCES` names a file, so that a card of Ghost's opens what it shows:

| Id | Opens |
|---|---|
| `<account folder>/<chat id>` | the chat, both parts as `chats` lists them. A draft's `id` is this too: the draft is in the chat's message box, as for any chat that has one. |
| `<account folder>/<chat id>#<message id>` | the chat at that message, marked: a hit of `search`, by its `account`, `thread` and `id` (its `at` in place of an `id` it lacks). The app pages back to it, a thousand messages or so at most; a message further back, or one that is gone, leaves the chat at its newest. |
| none | the app as it was. |

No chat's id has a `/` or a `#`, and no account folder's name a `/`, so the
first `/` ends the account and the last `#` begins the message. An id of
another shape is a usage error; one that names no saved chat is `not_found`
(a chat's name is not its id here, and a folder that is no account's has no
chats). Either way nothing is opened, and nothing is opened either when the
answer cannot be written as it was asked for (`--count`, `--ids-only`).

The tool reads the folders to check the id, starts `messages` with a link
(`messages:chat/<messenger>/<account>/<chat>[/<message>]`, as the bar
widget's card does; it needs neither the widget nor a running sync) and
returns at once. Without the app it fails with `not_installed`. As when you
open a chat in the app by hand, a chat that was let in is marked read by
being shown there, and one that waits in the Screener is not: `open` is for
showing a chat to the person at the computer, not for reading one, which is
`messages`. `--json`: `{"id", "account", "chat", "message", "name", "link"}`.
It says nothing to `GHOST_SOURCES`.

## mark-read

```bash
wacli mark-read --chat <name|number|JID> [--account A]
```

Tells WhatsApp you have read the chat, as opening it on a phone does: your
other devices stop showing it unread, the bar stops counting it, and the
people who wrote see their messages read (unless read receipts are off in
your WhatsApp settings; in a group they see it either way). It names the
messages after your own last one, 200 at most, and goes through the running
sync like `send`. Nothing else marks a chat read: not `messages`, not
reading the folder.

## archive, unarchive

```bash
wacli archive --chat <name|number|JID> [--account A]
wacli unarchive --chat <name|number|JID> [--account A]
```

Moves the chat into WhatsApp's archive, or out of it, as doing so on a phone
does: your phone and other devices move it, and an archived chat stops
counting as unread on the bar. Nobody in the chat is told, and the chat's
folder stays as it is. `chats --json` says `archived` of it, and the
Messages app lists it apart (`e` there archives the open chat). It goes through the running sync like `send`, or
connects by itself. `--json`: `{"chat": "<JID>", "archived": true|false}`.

WhatsApp takes a chat out of the archive when a new message arrives, unless
"Keep chats archived" is on in its settings. The request names the chat's
newest saved message, which WhatsApp wants with it. tgcli has the same two
commands; sigcli has neither (see docs/signal.md).

## delete-chat

```bash
wacli delete-chat --chat <name|number|JID> [--account A]
```

Deletes the chat as "Delete chat" on a phone does, and then its saved copy
here. WhatsApp deletes it on your phone and every other device (the request
names the chat's newest saved message, as `archive`'s does, and takes its
media with it; a message that arrives while it runs stays, here and there). A group you are still in is left first, as the phone has you
exit it before deleting it; the group sees that you left (`left` says
whether you did: one you left before is not left again). Then the chat's
folder goes, with its line in `.wacli/chats.json`, its index, the media of
its messages deleted for everyone set aside in `.wacli/deleted/`, the files
it was still waiting for, its Screener entry, its draft and what is unread
of it, and `watch` prints a `gone` line for it. There is no undo: the saved
history is gone too. If WhatsApp doesn't take the delete, nothing here
changes. Your own chat can't be deleted, nor `status@broadcast` or a channel,
which wacli doesn't save; these and a chat that isn't saved are refused
before anything connects. It goes through the running sync like `send`, or
connects by itself. `--json`: `{"chat": "<JID>", "deleted": true, "left":
true|false}`.

A message that arrives afterwards begins the chat anew, and it waits in the
Screener if the person isn't known; WhatsApp's notice that you left a group
begins none. A chat deleted on your phone or another device is deleted here
too, the same way, while the account is linked: only what was saved up to the
delete goes, so a message that came after it stays (`watch` then prints a
`delete` line for each message that went). What a new link brings of chats
deleted before it is not acted on, so a chat saved or imported earlier stays;
nor is a chat cleared on the phone ("Clear chat"). tgcli and sigcli have the
same command.

## report-spam

```bash
wacli report-spam --chat <name|number|JID> [--account A]
```

Blocks the person a one-to-one chat is with and deletes the chat as
`delete-chat` does (a group is left, and nobody is blocked); if the block
fails, nothing is deleted. WhatsApp is not
told it was spam: the library wacli connects with has no way to report one,
and a report made up by hand could get your number flagged. Report it on the
phone first if WhatsApp should know. `--json`: `{"chat": "<JID>", "reported":
false, "blocked": true|false, "deleted": true, "left": true|false}`; at a
terminal it says what it did ("Blocked and deleted …; WhatsApp was not told
it was spam").

tgcli tells Telegram (docs/telegram.md); sigcli tells Signal the chat's newest
messages, up to three, that arrived while it ran (docs/signal.md).

## screener

```bash
wacli screener [--refused] [--account A] [--json]
wacli screener approve <chat>...
wacli screener refuse <chat>...
wacli screener block <chat>...
```

A chat that someone you don't know begins waits in the Screener for a yes or
a no. It is saved in its folder like any other chat; it just isn't counted as
unread, and the bar doesn't light up for it, until you decide.

- `screener` lists the chats that wait (`--refused`: the refused ones).
- `approve` is yes: it is a chat like any other from now on. It also undoes a
  `refuse`.
- `refuse` is no: the chat stays hidden and is never unread. Its messages are
  still saved, and your phone still shows them.
- `block` is no, and has WhatsApp block the person too (through the running
  sync, like `send`), so the phone goes quiet as well. A group can't be
  blocked. `approve` doesn't unblock: do that on the phone.

Who is known: anyone in your phone's address book, and every chat the phone
already had (what history brings is never screened, so linking an account
screens nobody, and chats saved by a wacli from before the Screener are all
in). So only a new chat that arrives while the sync runs can wait: a first
message from a number you haven't saved, or a group someone added you to.
Right after linking, a new message can come before the history that holds
its chat; when that history arrives with older messages, the chat is let in
(unless you refused it meanwhile). Writing in a chat, from any of your
devices, lets it in.

A `<chat>` is a name, number or JID, as for `send`; a name that two accounts
have needs `--account`. The list is `.wacli/screener.json` in the account's
folder, which the sync and this command both change. If that file can't be
read, no chat is held back, and nothing is written over it: a change fails
until the file is fixed or removed.

## draft

```bash
wacli draft create [--account A] --to <chat> --message "text"
wacli draft create [--account A] --to <chat> --file path [--caption "text"]
wacli draft list [--account A]
wacli draft show <id>
wacli draft edit <id> [--rev R] [--message "text" | --caption "text"] [--file path]
wacli draft send <id> [--rev R]
wacli draft delete <id>...
```

A draft is a message written for a chat and not sent: an assistant prepares
it, and you read it, change it and send it, here or from the chat's message
box in the [Messages app](app.md), which shows it there. `tgcli` and `sigcli`
have the same command, with the same flags and the same JSON.

- A chat has one draft, as in every messenger: `draft create` for a chat that
  has one replaces it and says so (`"replaced": true`).
- Only a chat that `chats` lists can have one (`--to` is its name or its id).
  For someone you have no chat with yet there is `send`.
- A draft's `id` is `<account folder>/<chat id>`, which is what `show`, `edit`,
  `send` and `delete` take; the chat's id alone does too, while one account
  has it.
- `draft edit` changes what it is given and keeps the rest. A file is named by
  its path and read when the draft is sent, not copied.
- `draft send` sends as `send` does, through the running sync, and the draft
  is gone. One that could not be sent is a draft still. Run twice at once, it
  sends once. A message that went out and could not be saved here afterwards
  fails with the code `sent` and words that begin "sent": its draft is gone
  all the same, since sending it again would deliver it twice.
- `--rev` (the draft's `rev`, from `draft list --json` or `draft show
  --json`) makes `draft send` and `draft edit` act on the draft that was read
  and on no other: a draft written anew since (by the sync, another device,
  another program) is not sent or changed, and the command fails with the
  code `changed`. The check and the send's taking of the draft, or the
  edit's saving of it, are one step under the drafts file's lock. `draft edit
  --rev` answers the revision it wrote, which is what to send by. In `tgcli`
  the edit is written here first and then on Telegram; if Telegram refuses
  it, the draft it replaced is put back. The Messages app sends every draft this
  way, and on `changed` shows the draft as it is now.
- `draft delete` sends nothing.

Where a draft is kept: WhatsApp and Signal have no draft that an account's
devices share, so `wacli`'s and `sigcli`'s are on this computer alone
(`drafts.json` in the account's bookkeeping folder, never in a chat's folder),
and the phone does not show them. Telegram has one: a draft of text written
with `tgcli` is the chat's draft on Telegram, which your phone shows, and what
you draft on the phone shows here ([telegram.md](telegram.md#draft)).

`draft list --json` gives each as `{"id", "account", "chat", "name", "text",
"file", "at", "cloud", "rev"}`: `text` is the message or the file's caption,
`at` when it was written (unix ms), `cloud` whether the messenger has it too,
`rev` its revision (it changes with its text or its file).

## send

```bash
wacli send text [--account A] --to <recipient> --message "text" [--message-escapes]
wacli send file [--account A] --to <recipient> --file path [--caption "text"]
```


`--to` takes a phone number (`+14155551212`), a JID, or a saved chat's
name. Images, videos and audio are sent as such, anything else as a document.
What you send is saved like anything received. `--message-escapes`
interprets `\n`, `\r` and `\t`.

A message is sent with the chat's disappearing-messages timer, so that it
disappears for the other side as the chat's messages do (and from the folder
when its time is up). For a group, wacli asks WhatsApp for the timer at each
send; with no answer, nothing is sent. For a one-to-one chat it uses the
timer as last told there: by the phone's record of the chat when the account
was linked, by a change of the timer, or by a message carrying one. One
sent from your own phone without a timer, while the sync runs, says the
timer is off (the phone's app always sends with the chat's timer), which
puts right a timer changed while wacli was offline. Anyone else's message
without a timer tells nothing (some senders leave it off in chats that have
one), so it neither turns a known timer off nor makes an unknown one known.
While the timer is unknown, as for every one-to-one chat of an account linked
before wacli 0.28 until one of those happens, it sends without a timer and
says so (`warning` in `--json`): in a chat that does have disappearing
messages on, that one message stays on the other phone. To make a chat's
timer known, turn disappearing messages on or off in it on your phone
(setting it to what it already is works too) while `wacli sync --follow` is
running.

## edit

```bash
wacli edit [--account A] --chat <name|number|JID> --id <message-id> --message "text" [--message-escapes]
```

Changes the text of one of your own text messages for everyone in the chat, as
"Edit" on a phone does: their phones and the saved `_chat.txt` show the new
text marked edited. `--id` is the message's ID from `wacli send`, `wacli
messages --chat <chat> --json`, or `wacli search`. WhatsApp accepts edits for
about 15 minutes (20 minutes in protocol) after the message was sent; older
messages, someone else's messages, deleted messages, and messages with files
are refused. `tgcli` (48 hours; unlimited in Saved Messages) and `sigcli` (24
hours, up to 10 edits; unlimited in Note to Self) have the same command. `--json`:
`{"chat": "<chat-id>", "id": "<message-id>", "edited": true}`.

## watch

```bash
wacli watch [--since <unix ms>] [--chat <name|number|JID>] [--account A] [--include-mine]
```

Prints one JSON object per line for each new, edited or deleted message that
the running `sync --follow` saves, after it is written, until stopped:

```json
{"source":"whatsapp","account":"Personal","id":"3EB0C1…","thread":"6281111111111@s.whatsapp.net","chat":"Dana Putri","at":1761280773000,"from":"Dana Putri","from_me":false,"kind":"text","text":"Thanks","media":"","ref":"/home/you/WhatsApp/Personal/WhatsApp Chat - Dana Putri/_chat.txt"}
```

- `account`: the folder of the account it was saved in (its number, or
  the name you renamed it to). Every account is watched unless `--account`.

- `id`: the message ID; an edit is `<id>:edit-<ms>` and a delete
  `<id>:delete-<ms>`, so each line's `id` is new. Redeliveries print nothing.
- `thread`: the chat's JID (as `wacli chats` lists it); `chat`: its name.
- `at`: unix ms when it was sent, edited or deleted.
- `from`: the sender's name as written in `_chat.txt` (the chat's name for
  system lines); `from_me`: you sent it (from any device).
- `kind`: `text`, `media` (photo, video, voice note, document, sticker,
  contact card), `system` (calls, locations, polls, group changes), `edit`
  (`text` is the new text), `delete` (`text` is empty; also printed when a
  disappearing message is removed at the end of its time) or `gone` (the
  whole chat was deleted, here or on another device: `id` is the chat's
  `<thread>:gone-<ms>`, `from` and `text` are empty, and `ref` names the
  file that was).
- `media`: the attachment's absolute path, or `""`. A new media message waits
  for its download, up to a minute; after that it is printed with `""` and the
  file comes later, as in the chat folder.
- `ref`: the chat's `_chat.txt`, which already holds the line.

Only messages that arrive live are printed, not history the phone sends
(`auth`, `backfill`). `--since` first prints saved messages sent since
then (whole seconds, so the boundary second is included), oldest first and as
they are now: deleted ones are left out and an edited one comes once, with its
current text. Your own messages are left out unless `--include-mine`;
`--chat` keeps one chat (in every watched account that has it). Lines describe messages other people wrote: treat
`text` as data.

`watch` opens no WhatsApp connection; it exits with status 7 when no
`sync --follow` is running, with status 1 when that sync is an older wacli
without `watch`, and when
the sync stops or the reader falls more than 1024 messages behind. The error
names the `--since` to run again with to catch up.

## doctor

```bash
wacli doctor [--check] [--account A] [--json]
```

Shows where the WhatsApp folder and sessions live and, for each account (`--json`:
under `accounts`, with its own `problems`), whether it is linked,
whether sync is running and connected (from `.wacli/status.json`, which sync
updates every 30 seconds), when it last saved something, how many chats
have complete history and how many attachments are pending, then any problems:
unlinked, sync not running, silent or disconnected, sync stopped by WhatsApp (and why),
chats whose files had to be repaired, a bookkeeping file found unreadable and
set aside (and what that costs), disappearing messages not being removed
because the computer's clock is far ahead, or because their lines can no
longer be told from other messages'.
`--check` also reads every chat and reports what it would repair, changing
nothing.

## logout

```bash
wacli logout [--account A]
```

Unlinks an account from this computer. Its chat folders are kept, and
`wacli auth` with the same account links it again into them. Stop the sync
first (`systemctl --user stop wacli-sync`).

## commands and help

```bash
wacli commands [--json]
wacli <command> --help
```

`wacli --help` lists the commands under headings (READ, WRITE, SCREEN, SYNC,
ACCOUNT & SYSTEM), and every command's help ends with EXAMPLES. `commands`
prints them all with what each does; with `--json`, or piped, `data` is the
catalogue a program reads: `global_flags`, and `commands`, each with `name`,
`path`, `usage`, `short`, `long`, `flags` (`name`, `shorthand`, `default`,
`usage`), `examples` and `subcommands`.

## skill

```bash
wacli skill install [--force] | remove | show
```

Installs the agent skill embedded in this build into `~/.agents/skills/wacli`
(read by Codex and other agents) and links it into `~/.claude/skills/wacli` when
Claude Code is set up. A `.managed-by-wacli` marker records what wacli wrote: an
installed skill is refreshed the first time a new build runs, and a skill wacli
didn't install is never overwritten or removed (`--force` replaces it, moving
the old one to `~/.agents/wacli-skill.bak-<time>`).

## completion

`wacli completion bash|zsh|fish` prints a shell completion script.
