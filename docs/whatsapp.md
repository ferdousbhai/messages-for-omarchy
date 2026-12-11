# wacli: WhatsApp

Part of [Messages for Omarchy](../README.md).

Keep your WhatsApp chats as plain folders, shaped exactly like the iPhone's
**Export chat → Attach Media**, and kept up to date as messages arrive.

```
~/WhatsApp/
  +15551234567/                 one folder per WhatsApp account (rename it if you like)
    WhatsApp Chat - Maya/
      _chat.txt
      00000039-Restructuring Invoice - PT. Acme Holding.pdf
      00000040-PHOTO-2025-10-25-04-22-21.jpg
    WhatsApp Chat - Sam Lee/
      _chat.txt
      …
```

```
[2025-10-25, 04:22:21] Alex: 🙏 ‎<attached: 00000040-PHOTO-2025-10-25-04-22-21.jpg>
[2025-10-25, 04:23:15] Maya: Thank u Alex ‎<This message was edited>
```

There is no database to query. People open the folders; agents `cat`, `grep -r`
and `tail -F` them. wacli links to WhatsApp as a companion device (like
WhatsApp Desktop) using [whatsmeow](https://github.com/tulir/whatsmeow).

Started from [openclaw/wacli](https://github.com/openclaw/wacli) (MIT), which
stores messages in SQLite. [docs/folders.md](folders.md) describes the
format and how folders stay current; [docs/commands.md](commands.md) every
command.

## Install

On Omarchy (x86_64 or aarch64):

```bash
curl -fsSLO https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.34.0/install.sh
sudo bash -c 'f=$(mktemp) && trap "rm -f $f" EXIT && cp install.sh "$f" && echo "ab09f0c362eec1161b8892218725d79fad250c6faacf1edfd4725c64579fa84c  $f" | sha256sum -c && bash "$f" wacli'
```

The second line checks a copy only root can change against the installer's
SHA-256 and runs that same copy, so nothing unchecked runs as root. It adds
the signed pacman repository, installs the `wacli` package (`/usr/bin/wacli`
and the `wacli-sync` systemd user service) and its agent skill; updates then
arrive with `omarchy update`. Then link WhatsApp and start the service (if
your phone doesn't show dates like 2026-10-24, 05:33:36, set
`WACLI_DATE_FORMAT` before `auth`; see Settings):

```bash
wacli auth                                  # scan the QR code with your phone
systemctl --user enable --now wacli-sync    # keep saving in the background
loginctl enable-linger "$USER"              # keep it running while you're logged out
```

If the service keeps failing (no network, say), systemd tries again at a growing interval, up to every 15 minutes, and never gives up; it stops for good only when wacli says restarting would not help (unlinked, or halted by WhatsApp): `wacli doctor` says which, and after fixing it `systemctl --user reset-failed wacli-sync` clears the failed state so it can be started again.

Coming from [openclaw/wacli](https://github.com/openclaw/wacli)? This wacli
uses the same session store, so it starts out linked, but a link made by the
old one didn't ask for full history: run `wacli logout` and `wacli auth` to
save everything. The old `wacli.db` isn't read and can be deleted.

## Use

```bash
# First, if your phone doesn't show dates like 2026-10-24, 05:33:36, set
# WACLI_DATE_FORMAT (see Settings); the folder keeps the one it starts with.
wacli auth                  # scan the QR code; saves your full history and media
wacli sync --follow         # keep saving as messages arrive (run it as a service)
wacli chats                 # where each chat's folder is
wacli backfill --all        # ask the phone for anything older it still has
wacli import "WhatsApp Chat - Maya.zip"   # merge a phone export for anything it won't send
wacli draft create --to "Maya" --message "Running late"   # written, not sent: read it in Messages, or
wacli draft send <id>                                     # send it from here
wacli send text --to "+14155551212" --message "Running late"
wacli send file --to "Maya" --file invoice.pdf --caption "Invoice"
wacli watch                 # new messages as JSON lines, as the sync saves them
wacli doctor
```

`send`, `edit`, `draft send`, `backfill`, `refetch`, `import`, `mark-read`, `archive`,
`unarchive`, `delete-chat`, `report-spam` and `screener block` hand their work
to a running `sync --follow`, so they work while the service is up and what
you change lands in the WhatsApp folder.

`watch` follows that sync too: one JSON object per line for each new, edited or
deleted message, printed once it is on disk (`ref` is the chat's `_chat.txt`,
`media` the attachment, if any, `account` the account's folder). `--since
<unix ms>` catches up first; your own messages are left out unless
`--include-mine`. See [docs/commands.md](commands.md#watch).

### Several accounts

Run `wacli auth` once per WhatsApp account (stop the sync first, and start it
again after). Each account gets its own folder in `~/WhatsApp`, named after its
number, and its own session in the store; one `sync --follow` serves them all.
Rename an account's folder whenever you like (stop the sync first): wacli
finds it again by the `.wacli/account` file inside it.

```bash
mv ~/WhatsApp/+15551234567 ~/WhatsApp/Personal
wacli send text --account Personal --to Maya --message "On my way"   # or --account +15551234567
wacli chats --account Personal                                        # chats, doctor and watch show every account without it
```

With one linked account `--account` is never needed. With several, `send`,
`edit`, `backfill`, `refetch`, `import`, `mark-read`, `archive`, `unarchive`,
`delete-chat`, `report-spam` and `logout` ask for it (or `WACLI_ACCOUNT`) and
list the accounts. Upgrading from a version without accounts moves the chat
folders and the session into the account's folder by itself, the first time
any command runs.

`wacli doctor` shows whether it is connected and saving.

## Coding agents

wacli ships with an agent skill (`skills/wacli/SKILL.md`) that tells coding
agents where the chat folders are, how to read them, and how to send safely:

```bash
wacli skill install   # ~/.agents/skills/wacli (Codex and others), linked into ~/.claude/skills for Claude Code
wacli skill show      # print it
wacli skill remove
```

An installed skill updates itself when wacli is updated, and wacli never
overwrites a skill it didn't install (`--force` adopts one, keeping a backup).
`wacli doctor` reports its state.

## Settings

| Flag | Env | Default |
|---|---|---|
| `--dir` | `WACLI_DIR` | `~/WhatsApp` |
| `--store` (session) | `WACLI_STORE_DIR` | `$XDG_STATE_HOME/wacli`, else `~/.local/state/wacli` (an existing `~/.wacli` from openclaw/wacli is used if that is all there is) |
| `--account` | `WACLI_ACCOUNT` | the only account (needed with several, for commands that act on one) |
| `--date-format` | `WACLI_DATE_FORMAT` | `2006-01-02, 15:04:05` (Go layout; match your phone's region; set it for the first `auth`, the folder then keeps it) |

Times are written in the computer's time zone, as the phone writes them in its own.

## Limits

- WhatsApp decides how much history a linked device gets. `auth` asks for the
  full history; `backfill` asks for more page by page; what the phone won't
  send, `import` merges from a manual export.
- Like a real export, the folders have no reactions, quoted replies or read
  receipts, and edits keep only the latest text.
- View-once photos, videos and voice notes are never saved: the line only
  shows that one was sent (`‎image omitted`). Disappearing messages are in the
  folder only while they exist on the phone and are removed, media included,
  when their time is up. What was saved before wacli did this stays, a
  message already in the folder never gains a timer, and messages merged by
  `import` are kept as exported (an export tells no timer). Nothing is
  removed while the computer's clock is more than a day ahead of WhatsApp's.
- `wacli send` puts the chat's disappearing-messages timer on what it sends.
  In a one-to-one chat it must know the timer first: from linking the
  account, from the timer being changed, or from a message that carries one.
  Until then it sends without a timer and warns: if that chat does have
  disappearing messages on, the message stays on the other phone. For an
  account linked before 0.28 that is every one-to-one chat until its timer
  is set once on the phone (see `commands.md`).
- wacli is never "there": it tells WhatsApp its device name once after
  connecting and marks itself unavailable at once, so a running sync does not
  show you as online, does not hold back your phone's notifications, and
  acknowledges what it receives without saying it was seen. Saving and reading
  never mark anything read; only an explicit `wacli mark-read` does.
- WhatsApp Web is not a public API. Use at your own risk.

MIT licensed.
