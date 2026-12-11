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
| Editing | `<tool> edit` |
| Drafts | `<tool> draft list --json` with the chats; `<tool> draft edit --rev`, `draft send --rev` (the revision shown: one written anew meanwhile is shown, not sent), `draft delete` |
| Reading a chat | `<tool> mark-read` |
| Archiving | `<tool> archive`, `<tool> unarchive` (WhatsApp, Telegram) |
| Deleting and reporting spam | `<tool> delete-chat`, `<tool> report-spam` |
| The Screener's yes, no and block | `<tool> screener approve|refuse|block` |
| Accounts | `<tool> doctor --json` |

So it needs at least one of `wacli`, `tgcli` and `sigcli` at a matching
version (the packages update together), with an account linked and its sync
running. A tool that is older, or whose
sync is not running, is said under the list's title; the chats it saved before
still show.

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
- **The chat menu** (⋮ over the open chat) archives it or takes it out of
  the archive, blocks who it is with (not a group), and deletes it, as spam
  or not. **Delete chat…** deletes it as a phone does, on your phone too (a
  group is left first), and its saved history on this computer goes with it;
  it asks first, and nothing can bring it back. **Report spam and delete…**
  deletes it the same way after telling the messenger it was spam and
  blocking the person: Telegram is always told, Signal for the chat's newest
  messages that came while its sync ran, and WhatsApp never (the dialog says
  so, and the toast after says what was done). A chat deleted on your phone
  or another device leaves the window too (see
  [commands.md](commands.md#delete-chat)).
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
  that it was sent. Only the draft the box showed is sent: if the chat's
  draft was written anew meanwhile (on the phone, by an assistant), nothing
  is sent, and the box shows the draft as it is now, to be read and sent
  again.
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
- **Block…**, **Report spam and delete…** and **Delete chat…** change the
  chat on the messenger, on your phone too, and only after you confirm.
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
| `Up` | Edit your last message |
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
  conversations (use `<tool> search`, `grep` the folders, or ask an agent).
- No reactions, replies to one message, deletes of your own, voice
  notes or calls: the tools do not send them. Editing works for your own recent
  text messages (WhatsApp 20 minutes, Telegram 48 hours or Saved Messages,
  Signal 24 hours or Note to Self).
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
