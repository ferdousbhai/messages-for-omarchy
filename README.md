# Messages for Omarchy

Give your AI agent your WhatsApp, Telegram, Signal and phone texts.

Every chat is saved live as plain files on your computer. Agents search them, read them and draft replies. You read and answer everything in one native window on [Omarchy](https://omarchy.org) and Arch Linux. Link multiple accounts on each messenger, like a personal and a work WhatsApp.

![Messages: the Inbox with chats from WhatsApp, Telegram and Signal in one list, and a WhatsApp chat open beside it](docs/images/messages.webp)

<sub>The screenshot uses made-up chats.</sub>

## Use it with your agent

After [installing](#install) and linking, add the skills:

```bash
wacli skill install    # also tgcli, sigcli, gmsgcli, imsgcli; `skill show`, `skill remove`
```

They go in `~/.agents/skills/<tool>`, linked into `~/.claude/skills`, and refresh when the tool updates. Then ask Claude Code, Codex or any agent that runs shell commands:

- "What did I miss on WhatsApp today?"
- "Find the address Ana sent me on Signal"
- "Draft a reply to Sam on Telegram"

The skills tell agents to read `_chat.txt` directly, draft in `Drafts/*.md` by default, and send only when you confirm. Reading never marks a chat read.

```bash
rg --files ~/WhatsApp -g '_chat.txt'
rg -i "invoice" ~/Telegram -g '_chat.txt'
sigcli send draft ~/Signal/Drafts/sam.md --dry-run
```

## Where chats are saved

| Messenger | Command | Archive path | Native format | Docs |
|---|---|---|---|---|
| WhatsApp | `wacli` | `~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt` + media | iPhone **Export chat** | [docs/whatsapp.md](docs/whatsapp.md) |
| Telegram | `tgcli` | `~/Telegram/<account>/<chat>/_chat.txt` + `result.json` + media | Telegram Desktop **Export chat history** (JSON) + `_chat.txt` mirror | [docs/telegram.md](docs/telegram.md) |
| Signal | `sigcli` | `~/Signal/<account>/chats/<chat>/_chat.txt` + `main.jsonl` + `files/` | Signal plaintext export + key-free `_chat.txt` mirror | [docs/signal.md](docs/signal.md) |
| Google Messages (SMS, MMS, RCS on Android) | `gmsgcli` | `~/Google Messages/<phone>/<name>/_chat.txt` + media | As WhatsApp's | [docs/google-messages.md](docs/google-messages.md) |
| iMessage (and SMS on the iPhone) | `imsgcli` | `~/iMessage/<iphone>/<name>/_chat.txt` + media | As WhatsApp's | [docs/imessage.md](docs/imessage.md) |

Each tool links as a companion device (QR scan for WhatsApp and Signal; login code or QR for Telegram; Google sign-in and an emoji tap for Google Messages; Bluetooth for iMessage) and supports multiple accounts in separate folders. Every tool places an empty `.nosync` file at its root (`~/WhatsApp`, `~/Telegram`, `~/Signal`, `~/Google Messages`, `~/iMessage`, or `--dir`) so [Omacloud](https://github.com/ferdousbhai/omacloud) skips re-syncing archives the messengers already store.

None of the tools shows you online or typing, and none marks a chat read or sends a message unless explicitly requested (`<tool> mark-read`, `send`, or opening/sending in the Messages app). Telegram drafts in the Messages app also sync to your phone. `<tool> open <account>/<chat>` opens a chat in Messages. Protocol minimums still apply: `sigcli` sends delivery receipts when it saves a message (like Signal Desktop; see [docs/signal.md](docs/signal.md)), and `wacli` sends a momentary available/unavailable presence on connect to announce its device name (see [docs/whatsapp.md](docs/whatsapp.md)).

## Install

On Omarchy and Arch Linux (x86_64 or aarch64):

```bash
sudo bash -c 'f=$(mktemp) && trap "rm -f $f" EXIT &&
  curl -fsSLo "$f" https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.41.2/install.sh &&
  echo "102e3aa76c9d5e6d13f82cc8488f81992b11da75da407b80f3c5cbbb286b3964  $f" | sha256sum -c && bash "$f"'
```

Root downloads `install.sh` to a temp file of its own, checks its SHA-256, runs that same file, and deletes it. It adds the signed pacman repository and installs `wacli`, `tgcli`, `sigcli`, `gmsgcli`, `imsgcli`, and `messages` from this release, then points the repo at signed latest releases for `omarchy update` (pass `--pin-release` to stay on this release, `--with-skill` to register coding-agent skills, or package names after `bash "$f"`, e.g. `bash "$f" tgcli`, to install a subset; once the repo is added, `sudo pacman -S messages-for-omarchy` installs all six). Updates arrive via `omarchy update`.

Link each installed tool and enable its background sync (example for `tgcli`; same for the others):

```bash
tgcli auth                                  # Telegram: login code (wacli, sigcli: QR scan; gmsgcli: Google sign-in; imsgcli: Bluetooth)
systemctl --user enable --now tgcli-sync    # background sync
loginctl enable-linger "$USER"              # once: keep syncing while logged out
```

Run `<tool> doctor` to verify linking, connection, and sync health.

The five command-line tools also run on a Mac: [docs/mac.md](docs/mac.md).

## The app

**Messages** (`messages`) shows every saved chat across WhatsApp, Telegram, Signal, Google Messages, and iMessage in one Inbox, ordered by latest message. It stores nothing itself and calls the CLIs for all reads and writes. Opening a chat marks it read on the messenger.

New chats from unknown senders wait in the **Screener**: saved normally, excluded from unread counts and the bar until you **Let in**, **Refuse**, or **Block…**. Viewing a waiting chat reveals nothing to the sender. Existing chats and address-book contacts are never screened. The tools own Screener state (`<tool> screener`), so the app, bar widget, and agents stay in sync. See [docs/app.md](docs/app.md) for shortcuts, drafts, and limits.

## Bar widget

One Omarchy bar widget for all five tools. It counts unread chats across all messengers and accounts (excluding muted, archived, and Screener chats), lights up for unread chats, waiting Screener chats, or unlinked accounts, and dims when stopped or connecting.

![The Messages widget in the bar with the number 5, and its card: 5 unread chats and 1 waiting, five chats each as its name and the start of its newest message, and the button Open Screener](preview.png)

Clicking drops a card listing up to 6 unread chats (newest first, with latest message preview) that open directly in `messages`, plus **Open Screener** (count only, no preview) or **Set up** (runs account linking in a terminal) when needed. Nothing in the card marks chats read. Without `messages` or any tool installed, **Install Messages…** opens [Install](#install) in your browser; the widget runs no installer itself.

```bash
omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable   # install
omarchy plugin update ferdousbhai.messages                                            # update
omarchy plugin remove ferdousbhai.messages                                            # remove
```

After updating, run `omarchy restart shell` if the bar still runs old code ([omacom/omarchy#21053](https://github.com/omacom/omarchy/issues/21053)).

Requires tool version 0.30.0+. The widget reads only `$XDG_RUNTIME_DIR/messages/{whatsapp,telegram,signal,google-messages,imessage}.json`. Removing the widget or uninstalling packages (`sudo pacman -Rns wacli tgcli sigcli gmsgcli imsgcli messages`) leaves your chat folders intact.

## What is never kept

- **View-once media** (photos, videos, voice notes) is never downloaded or saved by any tool; only a placeholder entry is kept.
- **Disappearing messages** stay only while alive on your devices (`wacli` and `tgcli` delete them with media at expiry; `sigcli` never writes them, matching Signal's export).

Exceptions and rationale: [docs/folders.md](docs/folders.md#content-the-sender-made-disappear).

## Limits

- Initial history depends on each messenger: WhatsApp sends partial history (extend with `backfill`, or `import` from a chat export or [the WhatsApp app on a Mac](docs/mac.md#whatsapp)); Telegram pages complete history gradually; Signal sends history only if you select "Transfer message history" on the phone at link time (~45 days of media).
- Telegram saves public groups and channels only with `--include-channels`; secret chats are never saved.
- `gmsgcli` needs an Android phone with Google Messages, online and signed in.
- `imsgcli` on Linux works over Bluetooth and from a backup, with [limits](docs/imessage.md#on-linux).
- Signal rejects outdated clients, so `sigcli` re-releases roughly monthly; keep system packages updated.
- Unofficial clients built on private APIs; use at your own risk.

## Licenses

`wacli`, `tgcli`, and `messages` are MIT ([LICENSE](LICENSE)). `sigcli/` is AGPL-3.0 because it links Signal's libsignal ([sigcli/LICENSE](sigcli/LICENSE)). `texts/` (`gmsgcli`, `imsgcli`) is AGPL-3.0 because it builds on mautrix-gmessages ([texts/LICENSE](texts/LICENSE)). `wacli` originated from [openclaw/wacli](https://github.com/openclaw/wacli) (MIT).

## More Linux & Omarchy apps

All native Linux and Omarchy apps live at [ferdousbhai.com](https://ferdousbhai.com):

- [iCloud for Omarchy](https://github.com/ferdousbhai/icloud-for-omarchy): native GTK4 apps and CLI for Apple Notes, Photos, Find My, Reminders, Mail, Calendar, Contacts, and iCloud Drive.
- [Omacloud](https://omacloud.computer/) ([GitHub](https://github.com/ferdousbhai/omacloud)): encrypted iCloud alternative, backup, sync, and machine migration for Omarchy files, dotfiles, settings, and keys.
- [Recall](https://github.com/ferdousbhai/recall-for-omarchy): offline Spotlight and semantic search for photos, screenshots, PDFs, audio, video, and code.
- [Cloudmail](https://github.com/ferdousbhai/cloudmail): private custom-domain email with a Screener, native desktop app, web PWA, and CLI on Cloudflare.
- [Ghost](https://ferdousbhai.com/ghost) ([GitHub](https://github.com/ferdousbhai/ghost)): local-first personal AI assistant for Omarchy, Linux, and Apple Silicon macOS over your mail, chats, calendar, notes, photos, and files, running on local models or your existing AI subscriptions.
- [For you](https://ferdousbhai.com/for-you) ([GitHub](https://github.com/ferdousbhai/for-you)): local AI chief of staff for Omarchy, Linux, and Apple Silicon macOS across mail, chats, calendar, and GitHub; mutes the noise, queues 1-click actions with undo, and wakes your coding agents when real events hit.
