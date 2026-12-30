# Messages, the app

One GTK 4 window (`messages` package) over `wacli`, `tgcli`, `sigcli`, [`gmsgcli`](google-messages.md), and [`imsgcli`](imessage.md): unified Inbox, conversation view, composer, and Screener. Follows Omarchy's live theme, Hyprland rounding, and language.

```bash
messages                      # or "Messages" in the app launcher
messages messages:screener    # open at the Screener
messages messages:drafts      # open at the Drafts queue
```

Deep links (`messages messages:chat/<messenger>/<account>/<id>[/<message>]`, percent-encoding every byte outside `[A-Za-z0-9._~-]`) are launched by the bar widget card and `<tool> open` ([commands.md](commands.md#open)). When a `<message>` ID is given (search hit), the app pages back up to 12 pages (~1,000 messages) and highlights it; older or missing targets leave the chat at its newest message. Launching while already running focuses and navigates the existing window.

The app stores no data and links no messenger libraries; every action delegates to the CLIs:

| Action | CLI call |
|---|---|
| Chat lists & unread state | `<tool> chats --json` |
| Conversation history | `<tool> messages --chat … --json` |
| Live updates | `<tool> watch --include-mine` |
| Send / Edit / React | `<tool> send text\|file`, `<tool> edit`, `<tool> react` |
| Drafts | `<tool> draft list --json`, `draft create`, `draft edit --rev`, `draft send --rev`, `draft delete` |
| Mark read / Archive | `<tool> mark-read`, `<tool> archive [--undo]` (WhatsApp, Telegram) |
| Delete / Report spam | `<tool> delete-chat`, `<tool> report-spam` |
| Screener / Accounts | `<tool> screener approve\|refuse\|block`, `<tool> doctor --json` |

Requires at least one tool at a matching version. If a tool is older or its sync is stopped, the list header says so while saved chats remain readable.

## Views and actions

- **Unread**: let-in, non-muted, non-archived unread chats (matches the bar count).
- **Inbox**: all non-archived chats across installed messengers, newest first (bumped by newer drafts, including unsaved WhatsApp/Telegram draft recipients). Unread chats show a dot (fainter for muted unread, which are uncounted).
- **Drafts (`4`)**: every pending draft across all messengers and accounts (including archived, empty, waiting, refused, and unsaved recipients), newest draft first, with a sidebar count badge.
- **Archived**: hidden from Inbox and messenger tabs; searchable, and listed under "archived chats…" with **Unarchive**. `e` archives the open chat on WhatsApp/Telegram (toast offers undo); others must be archived on the phone. Incoming messages unarchive a chat per messenger settings (synced within ~30s).
- **Screener**: waiting chats from unknown senders ([commands.md](commands.md#screener)). **Let in** moves to Inbox; **Refuse** hides permanently (recoverable via toast or "refused chats…"); **Block…** confirms and blocks on the messenger. Sending a reply also lets the chat in.
- **Chat menu (`⋮`)**: archive/unarchive, block (1:1 only), **Delete chat…**, and **Report spam and delete…**. Deletion removes the chat on all devices (leaving groups first) and deletes local history permanently after confirmation. Spam reporting tells Telegram always, Signal up to 3 recent synced messages, and WhatsApp never (dialog and toast state what happened). Remote deletes remove the chat here too ([commands.md](commands.md#delete-chat)).
- **Messenger tabs (`5 …`)**: filtered list per installed tool, in sidebar order.
- **Conversation & media**: text, quoted-reply previews (Telegram and Signal; click to jump to the quoted message), scaled images (click to open), file buttons, system lines, deleted placeholders, reactions under each message (yours highlighted, names on hover), and inline audio/video playback via GStreamer (`gst-plugins-base`, `gst-plugins-good`, `gst-libav`; one plays at a time, stops on chat switch). Excludes whatever the tools never save (view-once media, expired disappearing messages, WhatsApp reactions/quotes).
- **Reacting**: the ☺ button beside a message (or **React…** in its right-click menu, or `+` for the newest message from someone else) offers six emoji and **Take back**. WhatsApp keeps no reactions, so a toast confirms instead and **Take back** is always offered there.
- **Quoted replies**: the reply button beside any text or media message (or **Reply** in its right-click menu) quotes that message (yours or theirs) above the composer for normal messages, file sends, and saved drafts across WhatsApp, Telegram, and Signal (`Esc` or **Cancel** clears it). Telegram and Signal display the quoted message inside the sent bubble; WhatsApp is send-only (`_chat.txt` omits quotes), so a toast confirms **Sent as reply**.
- **Google Messages**: only RCS chats offer reactions and quoted replies, nothing can be edited, and a sender nobody can answer has no message box.
- **iMessage**: text only over Bluetooth. No reactions, quoted replies, edits, blocking or deleting: do these on the phone.

## Drafts

Drafts created by `<tool> draft create` ([commands.md](commands.md#draft)), saved in the app, or synced from Telegram appear in **Drafts** (`4`, with an accent sidebar badge and a one-click jump bar above other views) and in the chat list with a pencil icon and `"Draft: …"` (bumping older chats to the top by draft timestamp, searchable via `/`). External `drafts.json` writes are picked up live via file monitoring (with a clickable arrival toast when Messages is open), on window focus, and on `<tool> open` links.

- **Review queue**: opening **Drafts** (`4`, the jump bar, or `messages messages:drafts`) immediately opens the first pending draft; sending or discarding automatically advances to the next waiting draft.
- **Save draft**: type in any open chat and click **Save draft** (or `Ctrl+S`), or choose **Save draft** in the **New message** (`c`) dialog (including brand-new WhatsApp phone numbers/JIDs or Telegram `@username`/`+phone` targets).
- **Send**: sends the current composer text with `--rev` (the revision shown). If another device or agent changed the draft meanwhile, nothing is sent and the updated draft loads instead. If sending succeeds but local save fails (`sent`), the draft is cleared and the error explains it was already sent; other send failures keep the draft. Sending an unsaved-recipient draft starts the chat and loads it once saved.
- **Discard** (or clearing all text of a text-only draft): deletes the draft without sending.
- Leaving a chat discards unsaved edits without touching the stored draft (and clears unsent text so it never bleeds into the next chat). Active typing is never overwritten by an incoming draft, and no extra file can be attached while a draft is loaded.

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
| `1 2 3 4` | Screener · Unread · Inbox · Drafts |
| `5 …` | One messenger's chats, in the sidebar's order |
| `/` | Search |
| `Esc` | Clear the search, or leave the message you are writing |
| `Enter` | Send |
| `Shift+Enter` | A new line |
| `Ctrl+S` | Save draft |
| `Up` | Edit your last message |
| `Ctrl+O` | Send a file |
| `Ctrl+W` | Close this window |
| `Ctrl+Q` | Quit |
| `? / F1` | These shortcuts (while typing: F1) |

## Accounts

"Accounts" in the sidebar shows `<tool> doctor --json` status; **Set up…** runs `/usr/lib/messages/setup.sh` in a terminal to link an account and enable its sync service.

## Limits

- New messages address chats by saved name, phone number with country code, or Telegram `@username` (no contact picker).
- In-app `/` search matches chat names, newest messages, and pending draft text/filenames; use `<tool> search` or `grep` for full-text search.
- Cannot send self-deletes, voice notes, or calls; reactions offer only six emoji per messenger. Editing works on recent own text messages only (WhatsApp 20 min, Telegram 48h / Saved Messages unlimited, Signal 24h / Note to Self unlimited).
- Letting a blocked chat back in does not unblock the sender (unblock on your phone).

## Development

`app/` is an independent Rust crate (not built by root `make check`):

```bash
make app          # app/target/release/messages
make app-check    # rustfmt, clippy, unit tests, and headless QA scripts
```

`app/dev/qa.sh` runs `app/dev/qa/*.jsonl` on `gtk4-broadwayd` against `app/dev/fake-tool` (`MESSAGES_TOOLS_DIR` replaces `PATH`). Sidecars: `.fake` injects live events/state, `.log` asserts CLI mutations, `.seconds` sets timeout.
