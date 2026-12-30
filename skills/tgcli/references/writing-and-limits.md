# tgcli Writing & Limits Reference

## Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/Telegram` as read-only (`.tgcli/` holds bookkeeping).

- **Not saved**: Secret chats are never saved (device-only; tell the user tgcli cannot see them). Self-destructing (view-once or timed) media is never downloaded (placeholder + `self_destruct_period_seconds`). Public supergroups and broadcast channels are saved only if `--include-channels` is enabled: check `.data.accounts[].include_channels` in `tgcli doctor --json`. Thumbnails, group-photo-change images, custom emoji (`document_id: "(unavailable)"`), dice, stories, and link previews are omitted.
- **Deletes, expiry & edits**: deleted messages and expired auto-delete messages are removed from `result.json` with their files (absence never proves nothing was sent). Conversely, a saved message may already be deleted on Telegram until live events, timer expiry, or periodic ID rechecks run: say "saved copy" when it matters. Remote chat deletes and `delete-chat`/`report-spam` remove the folder completely. Edits and `reactions` keep current state only.
- **Incomplete history & delayed flushes**: history pages gradually in the background; check `history_complete` in `tgcli chats --json` (or `chats_history_complete` in `tgcli doctor --json`). Never loop `backfill` (Telegram rate-limits). Use `tgcli backfill --chat "<name|folder|id>"` once when older history is needed.
- **File placeholders** (never treat as paths):
  - `(File not included. Change data exporting settings to download.)`: pending
  - `(File exceeds maximum size. Change data exporting settings to download.)`: over size cap (64 MB default)
  - `(File unavailable, please try again later)`: download given up, or self-destructing
- **Names, `result.json` & Screener**: sender names are historical (use `from_id`). `result.json` is a single JSON document: never `tail -F` it (use `tgcli watch`). Unread counts mirror Telegram (excluding muted, archived, Screener). Reading never marks read. The Screener only hides unknown chats (`screen`: `in|waiting|out`); waiting and refused chats still save normally; never decide them unless asked.

## Drafting (default when asked to write a message)

- `tgcli draft create --to "Maya" --message "Are you free at 3pm?" [--reply-to <msg-id>]` (or `--file /path --caption "…"`). One draft per saved chat (`"replaced": true` on overwrite).
- **Cloud sync**: text drafts (`"cloud": true`, including `--reply-to`) sync to Telegram immediately and show on the user's phone (tell the user). File drafts (`"cloud": false`) stay local.
- Manage: `tgcli draft list`, `draft show <id>`, `draft edit <id> [--rev R] [--reply-to <msg-id>] …` (`--reply-to ""` clears), `draft delete <id>`.
- Send (only when asked): `tgcli draft send <id> [--rev R]`. Checks live Telegram state first: on `changed`, show updated draft and confirm again. On code `sent`, the message went out but failed local save: **never resend**; tell the user.
- **Markdown drafts**: `~/Telegram/Drafts/<name>.md` with YAML frontmatter (`to`, optional `account`, optional `file`, optional `reply_to`), validated/sent via `tgcli send draft <path.md> [--account A] [--dry-run] [--keep]`.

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
