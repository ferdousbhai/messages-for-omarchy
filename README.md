# Messages for Omarchy

WhatsApp, Telegram, and Signal in one native Linux GTK4 app (`messages`) with a HEY-style Screener, local plaintext chat folders, scriptable CLIs (`wacli`, `tgcli`, `sigcli`), bundled agent skills, and an Omarchy bar widget for [Omarchy](https://omarchy.org) and Arch Linux. Messages save live in each messenger's native export format with no database or server: the folders are the data.

![Messages: the Inbox with chats from WhatsApp, Telegram and Signal in one list, and a WhatsApp chat open beside it](docs/images/messages.webp)

<sub>The screenshot uses made-up chats.</sub>

| Messenger | Command | Archive path | Native format | Docs |
|---|---|---|---|---|
| WhatsApp | `wacli` | `~/WhatsApp/<account>/WhatsApp Chat - <name>/_chat.txt` + media | iPhone **Export chat** | [docs/whatsapp.md](docs/whatsapp.md) |
| Telegram | `tgcli` | `~/Telegram/<account>/<chat>/result.json` + media | Telegram Desktop **Export chat history** (JSON) | [docs/telegram.md](docs/telegram.md) |
| Signal | `sigcli` | `~/Signal/<account>/main.jsonl` + `files/` | Signal plaintext export (one file per account) | [docs/signal.md](docs/signal.md) |

Each tool links as a companion device (QR scan for WhatsApp and Signal; login code or QR for Telegram) and supports multiple accounts in separate folders. Every tool places an empty `.nosync` file at its root (`~/WhatsApp`, `~/Telegram`, `~/Signal`, or `--dir`) so [Omacloud](https://github.com/ferdousbhai/omacloud) skips re-syncing archives the messengers already store.

None of the tools shows you online or typing, and none marks a chat read or sends a message unless explicitly requested (`<tool> mark-read`, `send`, `draft send`, or opening/sending in the Messages app). Agents default to `<tool> draft create`, which shows in the Messages composer for review (and syncs to your phone on Telegram). `<tool> open <account>/<chat>` opens a chat (or search hit) in Messages. Protocol minimums still apply: `sigcli` sends delivery receipts when it saves a message (like Signal Desktop; see [docs/signal.md](docs/signal.md)), and `wacli` sends a momentary available/unavailable presence on connect to announce its device name (see [docs/whatsapp.md](docs/whatsapp.md)).

## Install

On Omarchy and Arch Linux (x86_64 or aarch64):

```bash
sudo bash -c 'f=$(mktemp) && trap "rm -f $f" EXIT &&
  curl -fsSLo "$f" https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.36.2/install.sh &&
  echo "1da30f7f75b03d0ba1132df1e18648f6cbe6ef9ed38ad55c872d39b4884a4c5b  $f" | sha256sum -c && bash "$f"'
```

Root downloads `install.sh` to a temp file of its own, checks its SHA-256, runs that same file, and deletes it. It adds the signed pacman repository and installs `wacli`, `tgcli`, `sigcli`, and `messages` from this release, then points the repo at signed latest releases for `omarchy update` (pass `--pin-release` to stay on this release, `--with-skill` to register coding-agent skills, or package names after `bash "$f"`, e.g. `bash "$f" tgcli`, to install a subset; once the repo is added, `sudo pacman -S messages-for-omarchy` installs all four). Updates arrive via `omarchy update`.

Link each installed tool and enable its background sync (example for `tgcli`; same for `wacli` and `sigcli`):

```bash
tgcli auth                                  # Telegram: login code (wacli, sigcli: QR scan)
systemctl --user enable --now tgcli-sync    # background sync
loginctl enable-linger "$USER"              # once: keep syncing while logged out
```

Run `<tool> doctor` to verify linking, connection, and sync health.

## The app

**Messages** (`messages`) shows every saved chat across WhatsApp, Telegram, and Signal in one Inbox, ordered by latest message. It stores nothing itself and calls the three CLIs for all reads and writes. Opening a chat marks it read on the messenger.

New chats from unknown senders wait in the **Screener**: saved normally, excluded from unread counts and the bar until you **Let in**, **Refuse**, or **Block…**. Viewing a waiting chat reveals nothing to the sender. Existing chats and address-book contacts are never screened. The tools own Screener state (`<tool> screener`), so the app, bar widget, and agents stay in sync. See [docs/app.md](docs/app.md) for shortcuts, drafts, and limits.

## Bar widget

One Omarchy bar widget for all three tools. It counts unread chats across all messengers and accounts (excluding muted, archived, and Screener chats), lights up for unread chats, waiting Screener chats, or unlinked accounts, and dims when stopped or connecting.

![The Messages widget in the bar with the number 5, and its card: 5 unread chats and 1 waiting, five chats each as its name and the start of its newest message, and the button Open Screener](preview.png)

Clicking drops a card listing up to 6 unread chats (newest first, with latest message preview) that open directly in `messages`, plus **Open Screener** (count only, no preview) or **Set up** (runs account linking in a terminal) when needed. Nothing in the card marks chats read. Without `messages` or any tool installed, **Install Messages…** opens [Install](#install) in your browser; the widget runs no installer itself.

```bash
omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable   # install
omarchy plugin update ferdousbhai.messages                                            # update
omarchy plugin remove ferdousbhai.messages                                            # remove
```

After updating, run `omarchy restart shell` if the bar still runs old code ([omacom/omarchy#21053](https://github.com/omacom/omarchy/issues/21053)).

Requires tool version 0.30.0+. The widget reads only `$XDG_RUNTIME_DIR/messages/{whatsapp,telegram,signal}.json`. Removing the widget or uninstalling packages (`sudo pacman -Rns wacli tgcli sigcli messages`) leaves your chat folders intact.

## Coding agents

Each tool embeds a skill explaining folder layout, reading, drafting/sending safety, and archive limits. Skill registration is opt-in (pass `--with-skill` to `install.sh`, or manage manually):

```bash
wacli skill install    # also tgcli, sigcli; `skill show`, `skill remove`
```

Skills install into `~/.agents/skills/<tool>` (symlinked into `~/.claude/skills`) and auto-refresh when the tool updates.

## What is never kept

- **View-once media** (photos, videos, voice notes) is never downloaded or saved by any tool; only a placeholder entry is kept.
- **Disappearing messages** stay only while alive on your devices (`wacli` and `tgcli` delete them with media at expiry; `sigcli` never writes them, matching Signal's export).

Exceptions and rationale: [docs/folders.md](docs/folders.md#content-the-sender-made-disappear).

## Limits

- Initial history depends on each messenger: WhatsApp sends partial history (extend with `backfill` or `import`); Telegram pages complete history gradually; Signal sends history only if you select "Transfer message history" on the phone at link time (~45 days of media).
- Telegram saves public groups and channels only with `--include-channels`; secret chats are never saved.
- Signal rejects outdated clients, so `sigcli` re-releases roughly monthly; keep system packages updated.
- Unofficial clients built on private APIs; use at your own risk.

## Licenses

`wacli`, `tgcli`, and `messages` are MIT ([LICENSE](LICENSE)). `sigcli/` is AGPL-3.0 because it links Signal's libsignal ([sigcli/LICENSE](sigcli/LICENSE)). `wacli` originated from [openclaw/wacli](https://github.com/openclaw/wacli) (MIT).

## More Linux & Omarchy apps

All native Linux and Omarchy apps live at [ferdousbhai.com](https://ferdousbhai.com):

- [iCloud for Omarchy](https://github.com/ferdousbhai/icloud-for-omarchy): native GTK4 apps and CLI for Apple Notes, Photos, Find My, Reminders, Mail, Calendar, Contacts, and iCloud Drive.
- [Omacloud](https://github.com/ferdousbhai/omacloud): encrypted backup, sync, and machine migration for Linux files, dotfiles, settings, and packages.
- [Recall](https://github.com/ferdousbhai/recall-for-omarchy): offline Spotlight and semantic search for photos, screenshots, PDFs, audio, video, and code.
- [Cloudmail](https://github.com/ferdousbhai/cloudmail): private custom-domain email with a Screener, native desktop app, web PWA, and CLI on Cloudflare.
- [Ghost](https://github.com/ferdousbhai/ghost): personal desktop assistant over your local mail, chats, calendar, notes, and files.
