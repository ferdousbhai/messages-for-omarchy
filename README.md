# Messages for Omarchy

Your WhatsApp, Telegram and Signal conversations kept as plain folders on your
computer, each in that messenger's own export format, and kept up to date as
messages arrive. People open the folders, or read and answer every messenger
in one window (the Messages app); coding agents read them with `cat`, `grep`
and `jq`, and send a message only when you ask.

![Messages: the Inbox with chats from WhatsApp, Telegram and Signal in one list, and a WhatsApp chat open beside it](docs/images/messages.webp)

<sub>The screenshot uses made-up chats.</sub>

| Messenger | Command | What it keeps | Format | Docs |
|---|---|---|---|---|
| WhatsApp | `wacli` | `~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt` + media | the iPhone's **Export chat** | [docs/whatsapp.md](docs/whatsapp.md) |
| Telegram | `tgcli` | `~/Telegram/<account>/<chat>/result.json` + media | Telegram Desktop's **Export chat history** (JSON) | [docs/telegram.md](docs/telegram.md) |
| Signal | `sigcli` | `~/Signal/<account>/main.jsonl` + `files/` | Signal's own plaintext export (one file per account) | [docs/signal.md](docs/signal.md) |

Each tool links to its messenger as one more device of your account, the way
the desktop apps do: by scanning a QR code with your phone (WhatsApp, Signal)
or typing the login code Telegram sends you. There is no
database to query and no server of ours: the folders are the data. Several
accounts per messenger work, each in its own folder.

Each messenger keeps these messages itself, so the folders need no second
copy: every tool leaves an empty `.nosync` file at the top of its folder
(`~/WhatsApp`, `~/Telegram`, `~/Signal`, or where `--dir` points), and
[Omacloud](https://github.com/ferdousbhai/omacloud) then leaves that folder
out of its sync.

None of them shows you online or typing, and none marks a chat read or
sends a message unless you ask (`<tool> mark-read`, `<tool> send`,
`<tool> draft send`; the Messages app asks when you open a chat or write in
one). An assistant asked to write a message leaves it as a draft
(`<tool> draft create`), which waits in the chat's message box in Messages
for you to read, change and send; on Telegram it is the chat's draft on your
phone too. `<tool> open <account folder>/<chat id>` shows a chat in Messages
(at a message, for a search hit), which is how a card of an assistant's
answer opens what it names. What a linked device has to send by its protocol, it
sends: with `sigcli`, as with Signal Desktop, people who write to you see
"delivered" once this computer has the message, even with your phone off
([docs/signal.md](docs/signal.md) lists everything it sends); `wacli`
announces its device name with a momentary presence at each connection
(available, then unavailable at once; see [docs/whatsapp.md](docs/whatsapp.md)).

## Install

On Omarchy (x86_64 or aarch64):

```bash
curl -fsSLO https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.34.0/install.sh
sudo bash -c 'f=$(mktemp) && trap "rm -f $f" EXIT && cp install.sh "$f" && echo "ab09f0c362eec1161b8892218725d79fad250c6faacf1edfd4725c64579fa84c  $f" | sha256sum -c && bash "$f"'
```

The second line verifies a root-owned copy against its SHA-256 before running
and removing it, so nothing unchecked runs as root and the file cannot change
between check and run. It installs the three tools
and the app (`messages`); names after `bash "$f"` (`bash "$f" tgcli`) install
only those. It adds one signed pacman repository and installs the packages;
updates then arrive with `omarchy update`. With the repository
added, `sudo pacman -S messages-for-omarchy` installs all of them as well. Then, for each tool you installed (shown for
`tgcli`; the same three lines with `wacli` or `sigcli`):

```bash
tgcli auth                                  # type the login code Telegram sends you (wacli, sigcli: scan the QR code)
systemctl --user enable --now tgcli-sync    # keep saving in the background
loginctl enable-linger "$USER"              # once: keep saving while you're logged out
```

`<tool> doctor` shows whether it is linked, connected and saving.

## The app

**Messages** in the app launcher (or `messages`) is one window for all three:
every chat in one Inbox, the one written to last first, with the conversation
beside it and a box to answer in. It keeps nothing itself: it shows what the
tools save and sends through them. Opening a chat marks it read on the
messenger, as the messenger's own app does.

A chat that someone you don't know begins waits in the **Screener** instead of
the Inbox: it is saved like any other, but it isn't counted as unread and
nothing lights up for it until you say yes (**Let in**) or no (**Refuse**, or
**Block…** to block them on the messenger too). Looking at a waiting chat
tells its sender nothing. People in your address book, and every chat you
already had, are never screened. The tools decide this, not the app, so the
bar and coding agents see the same (`<tool> screener`).

Keys, what it tells the messengers, and its limits: [docs/app.md](docs/app.md).

## Bar widget

Messages in Omarchy's bar, one widget for all three tools. It shows how many
chats hold messages you haven't read on any device, over every messenger and
account (muted and archived chats don't count, nor do chats in the Screener),
and is lit in the bar's active colour when there are some, when someone waits
in the Screener, or when an account needs linking again. It is dimmed while
nothing is saving or it is still connecting. The tooltip names each account.

![The Messages widget in the bar with the number 5, and its card: 5 unread chats and 1 waiting, five chats each as its name and the start of its newest message, and the button Open Screener](preview.png)

A click drops a card from the bar, as Omarchy's own widgets do. It says in
one line what wants you, then lists the chats with unread messages, the one
written to last first whatever its messenger: its name, and under it the
start of its newest message (in a group, with who wrote it). A click on a
chat opens that chat in the app, "Open Messages" is there when no chat is listed (the
card's title opens the app too), and "Open Screener" when someone waits. "Set up" is there when an
account needs linking again or an installed messenger isn't saving: it opens
a terminal that links one (a QR code, or Telegram's login code) and turns
the service on. The chats open in the app, so the card needs the `messages`
package for that. Without it, or without any tool, the card says so, and
"Install Messages…" opens [Install](#install) in the browser; the widget
installs nothing itself.

Nothing in the card marks a chat read, answers one or decides one in the
Screener: the app does. Of a chat that waits in the Screener it shows
nothing but the count. It lists up to six unread chats and counts the rest.

```bash
omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable   # add it to the bar
omarchy plugin update ferdousbhai.messages                                            # update it
omarchy plugin remove ferdousbhai.messages                                            # remove it
```

After an update the bar may keep running the previous version: the Omarchy shell re-creates an updated plugin from code it loaded earlier ([omacom/omarchy#21053](https://github.com/omacom/omarchy/issues/21053)). If it looks or behaves unchanged, run `omarchy restart shell` once; turning the plugin off and on is not enough.

The widget only shows what the tools write (needs 0.30.0 or later):
install at least one first, as above. It reads the line each tool's `sync --follow` writes to
`$XDG_RUNTIME_DIR/messages/` (`whatsapp.json`, `telegram.json`, `signal.json`)
and talks to nothing else. Removing the widget leaves the tools and your
folders alone; to remove a tool itself, `sudo pacman -Rns wacli` (or `tgcli`,
`sigcli`, or `messages` for the app); your folders stay.

## Coding agents

Each tool ships an agent skill that tells coding agents where the folders are,
how to read the format, how to send safely, and the tool's limits (what is
never saved, what can still be arriving, what absence does and doesn't mean).
The installer installs it for every tool it installs. By hand:

```bash
wacli skill install    # likewise tgcli, sigcli; `skill show` prints it, `skill remove` removes it
```

Skills go to `~/.agents/skills/<tool>` (Codex and others) and are linked into
`~/.claude/skills` for Claude Code. An installed skill updates itself when the
tool is updated.

## What is never kept

- **View-once photos, videos and voice notes** are never downloaded or saved
  by any of the tools; the conversation only shows that one was sent.
- **Disappearing messages** are kept only while they exist on your devices
  (wacli and tgcli remove them, media included, when their time is up; sigcli
  never stores them, as Signal's own export doesn't).

Details, wacli's exceptions (messages merged by `import`, ones already in the
folder before their timer was known, and the safeguards that delay a removal),
and the reasoning are in [docs/folders.md](docs/folders.md).

## Limits

- Each messenger decides how much history a newly linked device gets:
  WhatsApp sends some and can be asked for more; Telegram's is complete but
  paged in gradually; Signal sends past messages only if you choose
  "Transfer message history" on the phone when linking, with about 45 days of
  media. Each tool's docs say what can be filled in afterwards.
- Telegram: public groups and channels are saved only with
  `--include-channels`; secret chats never.
- Signal's servers reject clients that fall behind, so `sigcli` is
  re-released about monthly: keep the system updated.
- These are not official clients and the messengers' private APIs can change.
  Use at your own risk.

## Licenses

`wacli` and `tgcli` are MIT licensed ([LICENSE](LICENSE)). `sigcli` lives in
[sigcli/](sigcli/) and is AGPL-3.0, because it links Signal's libsignal
([sigcli/LICENSE](sigcli/LICENSE)). wacli started from
[openclaw/wacli](https://github.com/openclaw/wacli) (MIT).
