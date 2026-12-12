# Messages, the app

One GTK 4 window (`messages` package) over `wacli`, `tgcli`, and `sigcli`: unified Inbox, conversation view, composer, and Screener. Follows Omarchy's live theme, Hyprland rounding, and language.

```bash
messages                      # or "Messages" in the app launcher
messages messages:screener    # open at the Screener
```

Deep links (`messages messages:chat/<messenger>/<account>/<id>[/<message>]`, percent-encoding every byte outside `[A-Za-z0-9._~-]`) are launched by the bar widget card and `<tool> open` ([commands.md](commands.md#open)). When a `<message>` ID is given (search hit), the app pages back up to 12 pages (~1,000 messages) and highlights it; older or missing targets leave the chat at its newest message. Launching while already running focuses and navigates the existing window.

The app stores no data and links no messenger libraries; every action delegates to the CLIs:

| Action | CLI call |
|---|---|
| Chat lists & unread state | `<tool> chats --json` |
| Conversation history | `<tool> messages --chat … --json` |
| Live updates | `<tool> watch --include-mine` |
| Send / Edit / React | `<tool> send text\|file`, `<tool> edit`, `<tool> react` |
| Drafts | `<tool> draft list --json`, `draft edit --rev`, `draft send --rev`, `draft delete` |
| Mark read / Archive | `<tool> mark-read`, `<tool> archive\|unarchive` (WhatsApp, Telegram) |
| Delete / Report spam | `<tool> delete-chat`, `<tool> report-spam` |
| Screener / Accounts | `<tool> screener approve\|refuse\|block`, `<tool> doctor --json` |

Requires at least one tool at a matching version. If a tool is older or its sync is stopped, the list header says so while saved chats remain readable.

## Views and actions

- **Unread**: let-in, non-muted, non-archived unread chats (matches the bar count).
- **Inbox**: all non-archived chats across installed messengers, newest first. Unread chats show a dot (fainter for muted unread, which are uncounted).
- **Archived**: hidden from Inbox and messenger tabs; searchable, and listed under "archived chats…" with **Unarchive**. `e` archives the open chat on WhatsApp/Telegram (toast offers undo); Signal chats must be archived on the phone. Incoming messages unarchive a chat per messenger settings (synced within ~30s).
- **Screener**: waiting chats from unknown senders ([commands.md](commands.md#screener)). **Let in** moves to Inbox; **Refuse** hides permanently (recoverable via toast or "refused chats…"); **Block…** confirms and blocks on the messenger. Sending a reply also lets the chat in.
- **Chat menu (`⋮`)**: archive/unarchive, block (1:1 only), **Delete chat…**, and **Report spam and delete…**. Deletion removes the chat on all devices (leaving groups first) and deletes local history permanently after confirmation. Spam reporting tells Telegram always, Signal up to 3 recent synced messages, and WhatsApp never (dialog and toast state what happened). Remote deletes remove the chat here too ([commands.md](commands.md#delete-chat)).
- **Messenger tabs (`4 …`)**: filtered list per installed tool, in sidebar order.
- **Conversation & media**: text, scaled images (click to open), file buttons, system lines, deleted placeholders, reactions under each message (yours highlighted, names on hover), and inline audio/video playback via GStreamer (`gst-plugins-base`, `gst-plugins-good`, `gst-libav`; one plays at a time, stops on chat switch). Excludes whatever the tools never save (view-once media, expired disappearing messages, WhatsApp reactions/quotes).
- **Reacting**: the ☺ button beside a message (or **React…** in its right-click menu, or `+` for the newest message from someone else) offers six emoji and **Take back**. WhatsApp keeps no reactions, so a toast confirms instead and **Take back** is always offered there.

## Drafts

Drafts created by `<tool> draft create` ([commands.md](commands.md#draft)) or unsent Telegram phone drafts appear in the chat list as `"Draft: …"` and load into the composer with a "Draft" banner:

- **Send** sends the current composer text with `--rev` (the revision shown). If another device or agent changed the draft meanwhile, nothing is sent and the updated draft loads instead. If sending succeeds but local save fails (`sent`), the draft is cleared and the error explains it was already sent; other send failures keep the draft.
- **Discard** (or clearing all text of a text-only draft) deletes the draft without sending.
- Leaving the chat discards unsubmitted edits without touching the saved draft. Active typing is never overwritten by an incoming draft. No extra file can be attached while a draft is loaded, and the app creates no drafts of its own.

## What it tells the messengers

- **Opening a let-in chat marks it read** on the messenger; incoming messages in the open chat are marked read while the window is focused (or once refocused).
- **Waiting Screener chats are never marked read** by viewing them.
- **Block…**, **Delete chat…**, and **Report spam and delete…** mutate the messenger only after confirmation. A reaction is sent at the click, to everyone in the chat.
- No online status or typing indicators are sent. Discarding a Telegram text draft clears it on Telegram.

## Keys

| Key | Does |
|---|---|
| `j / k` | Next / previous chat |
| `r` | Write in the open chat |
| `c` | New message |
| `y / n` | Screener: let in / refuse |
| `e` | Archive the open chat |
| `+` | React to the newest message |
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

"Accounts" in the sidebar shows `<tool> doctor --json` status; **Set up…** runs `/usr/lib/messages/setup.sh` in a terminal to link an account and enable its sync service.

## Limits

- New messages address chats by saved name, phone number with country code, or Telegram `@username` (no contact picker).
- In-app `/` search matches chat names and newest messages only; use `<tool> search` or `grep` for full-text search.
- Cannot send quoted replies, self-deletes, voice notes, or calls; reactions offer only six emoji per messenger. Editing works on recent own text messages only (WhatsApp 20 min, Telegram 48h / Saved Messages unlimited, Signal 24h / Note to Self unlimited).
- Letting a blocked chat back in does not unblock the sender (unblock on your phone).

## Development

`app/` is an independent Rust crate (not built by root `make check`):

```bash
make app          # app/target/release/messages
make app-check    # rustfmt, clippy, unit tests, and headless QA scripts
```

`app/dev/qa.sh` runs `app/dev/qa/*.jsonl` on `gtk4-broadwayd` against `app/dev/fake-tool` (`MESSAGES_TOOLS_DIR` replaces `PATH`). Sidecars: `.fake` injects live events/state, `.log` asserts CLI mutations, `.seconds` sets timeout.
