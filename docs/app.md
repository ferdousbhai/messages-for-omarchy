# Messages, the app

One window for WhatsApp, Telegram and Signal: every chat the three tools save,
in one list, with the conversation beside it and a box to answer in. It is the
`messages` package, a GTK 4 app in the look of Omarchy's own (it follows the
theme, Hyprland's rounding and the language as they change).

```bash
messages                      # or "Messages" in the app launcher
messages messages:screener    # open at the Screener
```

A click on a chat in the bar widget's card opens that chat here
(`messages messages:chat/<messenger>/<account>/<id>`, the account's folder
and the chat's ID with letters, digits and `. _ ~ -` as they are and every
other byte as `%XX`). So does a tool's [`open`](commands.md#open)
(`wacli open <account folder>/<chat id>`), which is what a card under an
answer of Ghost's runs; for a search hit the link has one part more, the
message's ID, and the chat opens at that message, marked: the pages before
the newest are asked for until it is there (12 at most, about a thousand
messages), and a message further back leaves the chat at its newest. Started
while it runs, the app shows the window it has, at the chat.

It holds no data of its own and talks to no messenger. Everything it shows it
reads through the tools, and everything it does it asks of them:

| The window | Runs |
|---|---|
| The lists of chats, their unread marks | `<tool> chats --json` |
| A conversation | `<tool> messages --chat … --json` |
| New messages as they arrive | `<tool> watch --include-mine` (the running `sync --follow`) |
| Sending | `<tool> send text`, `<tool> send file` |
| Drafts | `<tool> draft list --json` with the chats; `<tool> draft edit`, `draft send`, `draft delete` |
| Reading a chat | `<tool> mark-read` |
| The Screener's yes, no and block | `<tool> screener approve|refuse|block` |
| Accounts | `<tool> doctor --json` |

So it needs at least one of `wacli`, `tgcli` and `sigcli`, at 0.30.0 or later,
with an account linked and its sync running. A tool that is older, or whose
sync is not running, is said under the list's title; the chats it saved before
still show.

## The command

With a command after it, `messages` opens no window: it is one command over
the tools, as the window is one window over them, for a terminal and for
coding agents. It needs no display.

```bash
messages chats [--unread] [--query WORDS] [--account A] [--limit N]
messages read --chat CHAT [--limit N] [--before UNIX_MS]
messages search [WORDS] [--from WHO] [--since DAY] [--before DAY] [--limit N]
messages send text --to CHAT --message TEXT
messages send file --to CHAT --file PATH [--caption TEXT]
messages draft list | create --to CHAT --message TEXT | show ID | edit ID … | send ID | delete ID
messages mark-read --chat CHAT
messages archive --chat CHAT        # and unarchive
messages screener [list [--refused]] | approve CHAT | refuse CHAT | block CHAT
messages watch [--since UNIX_MS] [--include-mine]
messages doctor
messages open ID
messages skill install | show | remove
messages help                       # and: messages commands --json
```

- **A list** (`chats`, `search`, `screener`, `draft list`, `doctor`) asks
  every installed tool and answers once. Each row is the tool's own, with
  `messenger` (`whatsapp`, `telegram`, `signal`) added; chats, hits and
  drafts come newest first over all of them. `chats` has two flags of its
  own, `--unread` and `--limit`. A tool that fails is named in
  `meta.warnings` (a `warning:` line at a terminal) and the rest still
  answer; `doctor` also lists the messengers whose tool is not installed.
- **A command about one chat** (`read`, which is the tools' `messages`;
  `send`, `draft`, `mark-read`, `archive`, `open`, a Screener decision, and
  `search` or `watch` with `--chat`) finds the tool that has the chat among
  the saved chats, by its id or its whole name, and becomes that tool's
  command: what is printed, and the exit status, are the tool's
  ([commands.md](commands.md)). A name that chats of several messengers have
  is refused (exit status 8) with the chats listed; `--messenger
  whatsapp|telegram|signal` says which, and is also how to write to someone
  with no saved chat (`--messenger whatsapp --to +14155551212`).
- **`watch`** is every running sync's stream on one, a line as its tool
  wrote it. A messenger with no running sync is named on standard error and
  left out; with none anywhere it exits with status 7.
- **One messenger's own commands** (`auth`, `sync`, `backfill`, `refetch`,
  `import`, `logout`) run with `--messenger`, or as the tool's.
- **Output** is the tools' rule ([commands.md](commands.md#output)): text at
  a terminal, the JSON envelope when piped or with `--json`, `--quiet`,
  `--ids-only`, `--count`, `--styled`, a failure on standard error with the
  same codes and exit statuses.
- **`skill install`** installs the agent skill for this command
  (`~/.agents/skills/messages`, linked into `~/.claude/skills`): one skill
  for every messenger. It has each installed tool take its own skill out
  (`<tool> skill install` brings one back).
- Where `GHOST_SOURCES` names a file, a list says the rows it shows there, a
  line a row as the tools do (the first 50), under the name of the tool
  whose `open` takes the id.

## What it shows

- **Unread**: the chats with messages you haven't read, exactly as the bar
  counts and lists them: let in, and not muted or archived.
- **Inbox**: every messenger's chats, read or not, the one written to last
  first. Each row says who wrote last and what, and which messenger it is in
  (and which account, where a messenger has several). An unread chat has a
  dot; a muted one that is unread has a fainter dot and is counted nowhere.
- **Archived chats** are left out of the Inbox and of a messenger's list, as
  on a phone; a search finds them, and "archived chats…" under the title
  lists them with **Unarchive**. `e` archives the open chat on WhatsApp or
  Telegram, on your phone too (the toast that follows undoes it); a Signal
  chat is archived on the phone, which sigcli cannot do. The messenger takes
  a chat out of its archive when someone writes in it (WhatsApp: unless
  "Keep chats archived" is on), which shows here within half a minute.
- **Screener**: the chats that wait for a yes or a no (see
  [commands.md](commands.md#screener)). **Let in** makes one a chat like any
  other. **Refuse** hides it here for good; the toast that follows takes it
  back, and so does "refused chats…" under the Screener's title, which lists
  every refused chat with **Let in**. **Block…** also blocks the person on
  the messenger itself, after asking. Writing an answer in a waiting chat
  lets it in.
- **WhatsApp, Telegram, Signal**: one messenger's chats, on the keys from 4
  in the sidebar's order (only the messengers whose tool is installed are
  there).
- A conversation shows what the folder holds: text, pictures (scaled down; a
  click opens the file), other files as a button that opens them, system
  lines, and "This message was deleted" where the folder says so. A voice
  message, a song or a video has a play button beside its file's: it plays
  where it is, the button pauses it, and the line under it shows how far it is
  and moves it (drag it, or the arrow keys). A video shows over its buttons,
  and a click on it plays and pauses too. One plays at a time, and leaving the
  chat stops it. Playing needs GStreamer's plugins, which the package asks
  for (`gst-plugins-base`, `gst-plugins-good`, `gst-libav`). What the
  tools never save is not here either: view-once media, disappearing messages
  after their time, and on WhatsApp reactions and quoted replies.

## Drafts

A message an assistant wrote for you with `<tool> draft create`
([commands.md](commands.md#draft)), or one you left unsent in a Telegram chat
on your phone, waits in its chat:

- The chat's row says "Draft: …" where it would say who wrote last.
- Opening the chat puts the draft in the message box, with "Draft" over it
  (and the file it sends, for a draft with a file). Change it as you like.
- **Send** sends it, as it reads now, and the draft is gone. One that could
  not be sent is still a draft. One that went out and could not be saved by
  its tool afterwards is not: the box stays empty, and the tool's words say
  that it was sent.
- **Discard** deletes it and sends nothing. So does taking every word out of
  the box, for a draft without a file.
- Leaving the chat leaves the draft as it was saved: what you changed in the
  box and did not send is not kept.
- What you are typing is never written over: a draft that arrives meanwhile
  shows in the chat's row, and in the box once that is empty.

A draft is sent or discarded as it is: no other file is attached while the
box holds one. The window makes no drafts of its own.

## What it tells the messengers

- **Opening a chat marks it read on the messenger**, as opening it in the
  messenger's own app does: your phone stops showing it unread and the people
  who wrote see their messages read, where the messenger shows that and your
  settings allow it. A message that arrives in the chat on screen is read the
  same way while the window is in front; one that arrives while it is behind
  others, or on another workspace, is read once you come back to it.
- **A chat that waits in the Screener is not marked read** while you look at
  it: its sender learns nothing until you let it in.
- Nothing else is sent unless you send it: no typing notices, no "online".
  A draft is sent only by **Send**; discarding one on Telegram clears the
  chat's draft there, as clearing it on your phone does.

## Keys

| Key | Does |
|---|---|
| `j / k` | Next / previous chat |
| `r` | Write in the open chat |
| `c` | New message |
| `y / n` | Screener: let in / refuse |
| `e` | Archive the open chat |
| `R` | Refresh |
| `1 2 3` | Screener · Unread · Inbox |
| `4 …` | One messenger's chats, in the sidebar's order |
| `/` | Search |
| `Esc` | Clear the search, or leave the message you are writing |
| `Enter` | Send |
| `Shift+Enter` | A new line |
| `Ctrl+O` | Send a file |
| `Ctrl+W` | Close this window |
| `Ctrl+Q` | Quit |
| `? / F1` | These shortcuts (while typing: F1) |

## Accounts

"Accounts" in the sidebar says how each messenger's accounts stand, in the
tools' own words, and "Set up…" opens a terminal that links an account (a QR
code to scan with your phone, or Telegram's login code) and turns its sync on:
the same script the bar widget runs.

## Limits

- A new message goes to someone by a chat's name, a phone number with its
  country code, or on Telegram a @username: there is no address book to pick
  from.
- Search looks at the chats' names and their newest message, not at whole
  conversations (`grep` the folders for that, or ask an agent).
- No reactions, replies to one message, edits or deletes of your own, voice
  notes or calls: the tools do not send them.
- Letting a blocked chat back in does not unblock the person: that is done
  on your phone.

## Working on it

`app/` is a Rust crate of its own (GTK 4 on
[omui](https://github.com/ferdousbhai/omui)); the root `make check` never
builds it.

```bash
make app          # app/target/release/messages
make app-check    # rustfmt, clippy, tests, and the window driven by its QA scripts
```

The QA scripts (`app/dev/qa/*.jsonl`, run by `app/dev/qa.sh`) drive the window
on a hidden display against `app/dev/fake-tool`, a stand-in for all three
tools with made-up chats: no window opens, no messenger is reached, and
nothing of the desktop they run on is read. `MESSAGES_TOOLS_DIR` names the one
folder the app looks in for the tools, in place of `PATH`. A script's `.fake`
file has the stand-in do more as the window runs (others writing, editing and
deleting, a burst of messages, a sync that starts late, a second account), its
`.log` is what the tools must have been asked to change, and `.seconds` the
longest it may take.
