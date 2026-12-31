# tgcli Writing & Limits Reference

## Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/Telegram/<account>` chat folders as read-only (`.tgcli/` holds bookkeeping); write drafts only in `~/Telegram/Drafts/*.md`.

- **Format (`_chat.txt` & `result.json`)**: each chat folder keeps human-readable `_chat.txt` (`[2026-03-15, 14:30:05] Sender: text`, with `<attached: photos/…>`, `[reply to #ID]`, `(edited)`, and `* …` service lines) alongside Telegram Desktop byte-compatible `result.json`. Read and `rg -g '_chat.txt'` on `_chat.txt` for everyday lookups; read `result.json` (or `.tgcli/chats.json`) when you need numeric message IDs for `--reply-to`, `edit`, or `react`, or `from_id`. `result.json` is a single JSON document: never `tail -F` it (use `tgcli watch`).
- **Not saved**: Secret chats are never saved (device-only; tell the user tgcli cannot see them). Self-destructing (view-once or timed) media is never downloaded (placeholder + `self_destruct_period_seconds`). Public supergroups and broadcast channels are saved only if `--include-channels` is enabled: check `.data.accounts[].include_channels` in `tgcli doctor --json`. Thumbnails, group-photo-change images, custom emoji (`document_id: "(unavailable)"`), dice, stories, and link previews are omitted.
- **Deletes, expiry & edits**: deleted messages and expired auto-delete messages are removed from `result.json` and `_chat.txt` with their files (absence never proves nothing was sent). Conversely, a saved message may already be deleted on Telegram until live events, timer expiry, or periodic ID rechecks run: say "saved copy" when it matters. Remote chat deletes and `delete-chat`/`report-spam` remove the folder completely. Edits and `reactions` keep current state only.
- **Incomplete history & delayed flushes**: history pages gradually in the background; check `chats_history_complete` in `tgcli doctor --json` (and `history_complete` per chat in `.tgcli/history.json`). Never loop `backfill` (Telegram rate-limits). Use `tgcli backfill --chat "<name|folder|id>"` once when older history is needed.
- **File placeholders** in `result.json` (never treat as paths; shown as `<… omitted>` in `_chat.txt`):
  - `(File not included. Change data exporting settings to download.)`: pending
  - `(File exceeds maximum size. Change data exporting settings to download.)`: over size cap (64 MB default)
  - `(File unavailable, please try again later)`: download given up, or self-destructing
- **Names & Screener**: sender names are historical (use `from_id` in `result.json` when identity matters). Unread counts mirror Telegram (excluding muted, archived, Screener). Reading never marks read. The Screener only hides unknown chats (`tgcli screener`); waiting and refused chats still save normally; never decide them unless asked.

## Drafting in `Drafts/*.md` (default when asked to write a message)

Write a standalone Markdown file in `~/Telegram/Drafts/<name>.md` with YAML frontmatter:

```markdown
---
to: Maya
account: Personal               # optional; CLI --account overrides
file: ~/Downloads/invoice.pdf   # optional; body becomes caption when set
reply_to: 42                    # optional; message ID in the same chat to quote
---

Are you free at 3pm?
```

- Validate without sending: `tgcli send draft ~/Telegram/Drafts/<name>.md --dry-run` (checks frontmatter, attachment path, and `@username` / `+phone` / saved chat resolution).
- Send ONLY after explicit user approval: `tgcli send draft ~/Telegram/Drafts/<name>.md [--account A] [--keep]` (deletes `<name>.md` on confirmed send or on code `sent` unless `--keep`).
- On code `sent`, the message went out on Telegram but failed local save: **never resend**; tell the user.

## Sending, editing & chat actions (other people only)

Confirm recipient and exact text/emoji first; ask if ambiguous (including `--account`).

- `tgcli send text --to "<@username|+phone|title|id>" --message "…" [--reply-to <msg-id>] [--message-escapes] [--account A]`
- `tgcli send file --to "<recipient>" --file /path [--caption "…"] [--reply-to <msg-id>] [--account A]`
- `tgcli edit --chat "<chat>" --id <msg-id> --message "…" [--message-escapes] [--account A]` (own text within 48h or anytime in Saved Messages)
- `tgcli react --chat "<chat>" --id <msg-id> --emoji 👍 [--account A]` (or `--remove`)
- `tgcli mark-read --chat "<chat>"`: **always shows read receipts on Telegram** (no opt-out, cannot be undone). Run only when the user actually read the messages or explicitly asked.
- `tgcli archive --chat "<chat>" [--undo]` (archives across devices, or unarchives with `--undo`; keeps folder; run only when asked).
- `tgcli delete-chat --chat "<chat>"` / `tgcli report-spam --chat "<chat>"`: permanent across all devices and removes local folder (no undo; refuses Saved Messages).
- `tgcli screener [--refused]` / `screener approve|refuse|block <chat>`: decide only on user instruction (`block` blocks 1:1 on Telegram; unblock in Telegram).
