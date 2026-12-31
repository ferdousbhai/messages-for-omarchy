# wacli: WhatsApp

Part of [Messages for Omarchy](../README.md). Links to WhatsApp as a companion device via [whatsmeow](https://github.com/tulir/whatsmeow) and maintains each chat as a plain iPhone **Export chat -> Attach Media** folder (`_chat.txt` + media). No message database: read with `cat`, `grep -r`, `tail -F`, or the Messages app.

```
~/WhatsApp/
  +15551234567/                 one folder per account (renameable)
    WhatsApp Chat - Maya/
      _chat.txt
      00000039-Restructuring Invoice - PT. Acme Holding.pdf
      00000040-PHOTO-2025-10-25-04-22-21.jpg
```

```
[2025-10-25, 04:22:21] Alex: 🙏 ‎<attached: 00000040-PHOTO-2025-10-25-04-22-21.jpg>
[2025-10-25, 04:23:15] Maya: Thank u Alex ‎<This message was edited>
```

Format and sync invariants: [folders.md](folders.md). Full command reference: [commands.md](commands.md).

## Install

On Omarchy (x86_64 or aarch64):

```bash
sudo bash -c 'f=$(mktemp) && trap "rm -f $f" EXIT &&
  curl -fsSLo "$f" https://github.com/ferdousbhai/messages-for-omarchy/releases/download/v0.41.2/install.sh &&
  echo "102e3aa76c9d5e6d13f82cc8488f81992b11da75da407b80f3c5cbbb286b3964  $f" | sha256sum -c && bash "$f" wacli'
```

Installs the signed pacman repo, `/usr/bin/wacli`, and the `wacli-sync` systemd user unit (pass `--with-skill` or run `wacli skill install` to register the coding-agent skill); updates come via `omarchy update`. If your phone does not format dates as `2026-10-24, 05:33:36`, set `WACLI_DATE_FORMAT` before your first `auth`:

```bash
wacli auth                                  # scan QR code with phone
systemctl --user enable --now wacli-sync    # background sync
loginctl enable-linger "$USER"              # keep running while logged out
```

On transient failures (such as no network), `wacli-sync` retries indefinitely with backoff up to 15 minutes; it stops permanently only on exit status `3` (unlinked) or `4` (halted by WhatsApp, or a message could not be saved: it stays unacknowledged, and WhatsApp delivers it again once the sync runs). Check `wacli doctor`, fix the issue, then clear the failed state with `systemctl --user reset-failed wacli-sync` before starting it again.

Migrating from [openclaw/wacli](https://github.com/openclaw/wacli): shares the session store, but old links did not request full history; run `wacli auth logout` then `wacli auth`. The old `wacli.db` is ignored and safe to delete.

## Quick start & accounts

```bash
rg --files ~/WhatsApp -g '_chat.txt'                             # list saved chats
wacli backfill --all                                             # request older history from phone
wacli import "WhatsApp Chat - Maya.zip"                          # merge manual phone export
wacli import                                                     # on a Mac: all the WhatsApp app has
wacli send draft ~/WhatsApp/Drafts/maya.md --dry-run             # validate Markdown draft
wacli send text --to "+14155551212" --message "Running late"     # send via running sync
wacli send file --to "Maya" --file invoice.pdf --caption "PDF"
wacli watch                                                      # NDJSON stream of live events
wacli doctor
```

All mutating commands (`send`, `edit`, `react`, `draft send`, `backfill`, `refetch`, `import`, `mark-read`, `archive`, `delete-chat`, `report-spam`, `screener block`) forward over IPC to a running `sync --follow`.

### Multiple accounts

Stop `wacli-sync`, run `wacli auth` per account, then restart `wacli-sync` (one process serves all accounts). You may rename account folders while the sync is stopped (`mv ~/WhatsApp/+15551234567 ~/WhatsApp/Personal`); `.wacli/account` tracks the JID. With multiple linked accounts, pass `--account <name|number>` (or `WACLI_ACCOUNT`) to single-account commands; `doctor`, `screener`, and `watch` span all accounts by default. Single-account layouts auto-migrate on first run.

## Coding agents

```bash
wacli skill install [--force]   # ~/.agents/skills/wacli + ~/.claude/skills symlink
wacli skill show | remove
```

Installed skills auto-refresh on upgrade; unmanaged skills are never overwritten unless `--force` (which backs them up).

## Settings

| Flag | Env | Default |
|---|---|---|
| `--dir` | `WACLI_DIR` | `~/WhatsApp` |
| `--store` | `WACLI_STORE_DIR` | `$XDG_STATE_HOME/wacli` (`~/.local/state/wacli`; falls back to existing `~/.wacli`) |
| `--account` | `WACLI_ACCOUNT` | sole linked account (required when multiple) |
| `--date-format` | `WACLI_DATE_FORMAT` | `2006-01-02, 15:04:05` (Go layout; locked per account at first `auth`) |

Times are written in the computer's local time zone at write time.

## Limits

- WhatsApp controls companion history depth: `auth` requests full history, `backfill` pages older history from the phone, and `import` merges manual exports or [the WhatsApp app's own database](mac.md#whatsapp).
- Like iPhone exports, folders omit reactions, quoted replies, and read receipts; edits keep only the latest text. `wacli react` and `wacli send --reply-to` send reactions and quoted replies without saving them, not even yours.
- **View-once media** is never downloaded (`‎image omitted` / video / audio). **Disappearing messages** stay only until expiry, then vanish with their media. Exceptions: pre-rule data, already-saved messages (never gain a timer), and `wacli import` merges (exports carry no timers). Expiry pauses if the local clock is more than 1 day ahead of WhatsApp server time.
- **`wacli send` timer safety**: messages carry the chat's disappearing timer. For groups, wacli queries WhatsApp live and refuses to send on failure. For 1:1 chats, wacli uses the last known timer (link record, timer change, timed message, or an untimed message sent from your phone). If unknown (including pre-0.28 accounts until updated on the phone), wacli sends without a timer and emits a warning ([commands.md](commands.md#send)).
- Passive presence: wacli briefly sends available then unavailable on connect to announce its device name, never holds phone notifications, and never marks chats read except on explicit `wacli mark-read`.
- WhatsApp Web is an unofficial API; use at your own risk. MIT licensed.
