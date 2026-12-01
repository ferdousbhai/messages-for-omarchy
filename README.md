# Messages for Omarchy

Your WhatsApp, Telegram and Signal conversations kept as plain folders on your
computer, each in that messenger's own export format, and kept up to date as
messages arrive. People open the folders; coding agents read them with `cat`,
`grep` and `jq`, and send a message only when you ask.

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
sends a message unless you ask (`<tool> mark-read`, `<tool> send`; the
Messages app asks when you open a chat or write in one). What a linked device has to send by its protocol, it
sends: with `sigcli`, as with Signal Desktop, people who write to you see
"delivered" once this computer has the message, even with your phone off
([docs/signal.md](docs/signal.md) lists everything it sends); `wacli`
announces its device name with a momentary presence at each connection
(available, then unavailable at once; see [docs/whatsapp.md](docs/whatsapp.md)).

## Install

On Omarchy (x86_64 or aarch64):

```bash
curl -fsSLO https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.29.2/install.sh
echo "1fa7aa34e5b87d9d32bab22eff8de9a3886568b31e8d29120c0000f354ecbea4  install.sh" | sha256sum -c && sudo bash install.sh
```

The second line runs the installer only if it is the file this page was
written for (its SHA-256), so nothing unchecked runs as root. It installs all
three; `sudo bash install.sh tgcli` installs only the ones named. It adds one
signed pacman repository and installs the packages; updates then
arrive with `omarchy update`. With the repository added, `sudo pacman -S
messages-for-omarchy` installs all three as well. Then, for each tool you installed (shown for
`tgcli`; the same three lines with `wacli` or `sigcli`):

```bash
tgcli auth                                  # type the login code Telegram sends you (wacli, sigcli: scan the QR code)
systemctl --user enable --now tgcli-sync    # keep saving in the background
loginctl enable-linger "$USER"              # once: keep saving while you're logged out
```

`<tool> doctor` shows whether it is linked, connected and saving.

## Bar widget

Messages in Omarchy's bar, one widget for all three tools: dimmed while nothing is saving or it is still connecting, plain while every
account is, and lit in the bar's active colour when a chat has messages you
haven't read on any device (muted and archived chats don't count) or an
account needs linking again. The tooltip names each account.

![The Messages widget lit in the bar, and its card: WhatsApp, Signal and Telegram with their accounts and the names of the unread chats](preview.png)

A click drops a card from the bar, as Omarchy's own widgets do. It says in
one line what wants you, then lists each messenger with its accounts, how
each stands, and the names of the chats with unread messages. A click on a
chat, or on "Open WhatsApp" (or Telegram, or Signal), opens that messenger's
own app the way Omarchy starts it: the WhatsApp web app, Telegram Desktop,
Signal Desktop; where that app isn't installed it opens the folder of saved
chats instead, which also has a button of its own. An account that needs
linking again has "Link account", and a messenger that is installed and not
saving has "Turn on": both open a terminal that links one (a QR code, or
Telegram's login code) and turns the service on.

The card shows names and counts only, never what a message says, and nothing
in it marks a chat read or answers one: reading it in the messenger's app
does. It names up to eight unread chats for an account and counts the rest.

```bash
omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable   # add it to the bar
omarchy plugin update ferdousbhai.messages                                            # update it
omarchy plugin remove ferdousbhai.messages                                            # remove it
```

After an update the bar may keep running the previous version: the Omarchy shell (up to at least 4.6.0rc2) re-creates an updated plugin from code it loaded earlier ([omacom/omarchy#21053](https://github.com/omacom/omarchy/issues/21053)). If it looks or behaves unchanged, run `omarchy restart shell` once; turning the plugin off and on is not enough.

The widget only shows what the tools do (0.28.0 or later; the chats are
named from 0.29.0, and counted before): install at least one first, as above. It reads the line each tool's `sync --follow` writes to
`$XDG_RUNTIME_DIR/messages/` (`whatsapp.json`, `telegram.json`, `signal.json`)
and talks to nothing else. Removing the widget leaves the tools and your
folders alone; to remove a tool itself, `sudo pacman -Rns wacli` (or `tgcli`,
`sigcli`); your folders stay.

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
  never stores them, as Signal's own export doesn't). wacli's exceptions
  (messages merged by `import`, ones already in the folder before their timer
  was known, and the safeguards that delay a removal) are in
  [docs/folders.md](docs/folders.md).

The reasoning is in [docs/folders.md](docs/folders.md).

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
