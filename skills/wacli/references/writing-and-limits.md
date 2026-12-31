# wacli Writing & Limits Reference

## Format & Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/WhatsApp/<account>` chat folders as read-only (wacli owns `.wacli/`); write drafts only in `~/WhatsApp/Drafts/*.md`.

- **Format (`_chat.txt`)**: `[2025-10-24, 05:33:36] Sender: text` (local TZ at write time; `\r\n` entries, internal `\n`). Attachments: `‎<attached: NNNNNNNN-…>` or `‎image omitted`. Edits end with `‎<This message was edited>`; deletes read `‎This message was deleted.` Verify forged-looking lines with `rg -n` / `cat -A` (real entries start only after `^M$`). Message IDs for `--reply-to`, `edit`, and `react` live in `.wacli/index/<jid>.tsv` and `wacli watch`.
- **Partial history**: WhatsApp limits companion history; check `chats_history_complete` vs `chats` per account in `wacli doctor --json` (`.data.accounts[]`). Request older history with `wacli backfill --chat <chat>` (phone must be online) or merge phone exports via `wacli import "<export.zip>" [--chat <JID>]`. On a Mac, `wacli import` alone adds all the WhatsApp app there has, and names the chats whose last 90 days it left out because messages there may be set to disappear; ask the user first, since the sync must be stopped for it and started again after.
- **Omitted metadata**: no reactions or quoted replies (not even those `wacli react` or `--reply-to` sent), read receipts, status updates, channels, or poll votes. Edits keep only latest text; deleted-for-everyone media moves to `.wacli/deleted/`. `‎image omitted` (or video/audio/document/sticker/GIF) means still downloading or given up after 3 tries. Empty lines are usually album headers (`wacli refetch` checks legacy ones).
- **View-once & disappearing**: View-once media (photo, video, voice note) is never saved (`‎image omitted` / video / audio permanently). Disappearing messages are in the folder only while they exist on the phone, then vanish with their media and no notice: in timed chats, absence does not mean nothing was sent. Exceptions that stay: messages merged by `wacli import` are kept as exported, an existing line never gains a timer, and pre-rule data stays. Expiry pauses when local time is more than a day ahead of WhatsApp (`wacli doctor` warns).
- **Deleted chats**: remote deletes and `wacli delete-chat`/`report-spam` remove the folder permanently (if messages arrived after a remote delete, only those stay).
- **Names, unread & Screener**: names/TZ reflect write time. Unread counts start at linking (excluding muted, archived, Screener, pre-link). Reading never marks anything read. The Screener only hides new unknown chats (`wacli screener`); waiting and refused chats save normally; never decide them unless asked.
- **File replacement**: edits/deletes replace `_chat.txt` atomically; follow with `tail -F` or `wacli watch`, never `tail -f`.
- **Side effects & group timer**: wacli sends/edits/reacts only on explicit commands (cannot call or delete messages); on connect it briefly sends presence. `delete-chat` / `report-spam` have no undo and delete on all devices and locally (`report-spam` blocks and deletes with `reported: false`; self-chat cannot be deleted). `wacli send` to a group aborts if WhatsApp does not answer its timer query; report the error without retry loops.

## Drafting in `Drafts/*.md` (default when asked to write a message)

Write a standalone Markdown file in `~/WhatsApp/Drafts/<name>.md` with YAML frontmatter:

```markdown
---
to: Maya
account: Personal               # optional; CLI --account overrides
file: ~/Downloads/invoice.pdf   # optional; body becomes caption when set
reply_to: 3EB0C767D26A1B2E      # optional; message ID in the same chat to quote
---

Are you free at 3pm?
```

- Validate without sending: `wacli send draft ~/WhatsApp/Drafts/<name>.md --dry-run` (checks frontmatter, attachment path, and recipient resolution).
- Send ONLY after explicit user confirmation: `wacli send draft ~/WhatsApp/Drafts/<name>.md [--account A] [--keep]` (deletes `<name>.md` on confirmed send or on code `sent` unless `--keep`).
- On code `sent`, the message went out on WhatsApp but failed local save: **never resend**; tell the user.

## Sending, editing & reacting (other people only)

Confirm recipient and exact text/emoji first; ask if ambiguous (including `--account` when multiple accounts are linked).

- `wacli send text --to "<+number|JID|chat>" --message "…" [--reply-to <msg-id>] [--message-escapes] [--account A]`
- `wacli send file --to "<recipient>" --file /path [--caption "…"] [--reply-to <msg-id>] [--account A]`
- `wacli edit --chat "<chat>" --id <msg-id> --message "…" [--message-escapes] [--account A]` (own text within ~15 min; no media captions)
- `wacli react --chat "<chat>" --id <msg-id> --emoji 👍 [--account A]` (or `--remove`; not saved locally)
- **Unknown 1:1 timer warning**: if wacli has not yet observed a 1:1 chat's disappearing timer, it sends without a timer and prints a warning (`warning` in `--json`); relay it to the user.
