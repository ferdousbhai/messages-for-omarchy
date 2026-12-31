# gmsgcli Writing & Limits Reference

## Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/Google Messages/<account>` chat folders as read-only (`.gmsgcli/` holds bookkeeping); write drafts only in `~/Google Messages/Drafts/*.md`.

- **History is what the phone still has.** Texts deleted before pairing are gone. `chats_history_complete` in `gmsgcli doctor --json` counts chats read back to their first message.
- **The phone must be on and online.** When it stops answering, `gmsgcli doctor` says since when messages may be missing. Check it before you say that nobody replied. The sync catches up by itself.
- **Deletes**: a chat deleted on the phone is deleted here. A single message deleted on the phone stays here. One its sender took back reads `This message was deleted.`
- **Files**: `image omitted`, `video omitted`, `audio omitted` or `document omitted` means the file is not here (still coming, over `GMSGCLI_MAX_FILE_MB`, or no longer on the phone). `pending_media` and `lost_media` in `gmsgcli doctor --json` count them.
- **Not saved**: chats in the phone's spam or blocked folder, and reactions or quotes in `_chat.txt` (stored in `.gmsgcli/details/`, RCS messages only).
- **Names** come from the phone's contacts. A number that is not saved there is the chat's name: match it with the user's contacts before you ask who it is.
- **Codes and banks**: a sender that is a name or a short code is not proof of who sent it.
- **Screener**: it only hides unknown senders; their chats are saved all the same. "Nothing unread" does not mean nobody wrote: check `gmsgcli screener`.

## Drafting in `Drafts/*.md` (default when asked to write a message)

Write a standalone Markdown file in `~/Google Messages/Drafts/<name>.md` with YAML frontmatter:

```markdown
---
to: Maya
account: galaxy                 # optional; CLI --account overrides
file: ~/Downloads/photo.jpg     # optional; body becomes caption when set
reply_to: 118                   # optional; RCS message ID in the same chat
---

Are you free at 3pm?
```

- Validate without sending: `gmsgcli send draft "~/Google Messages/Drafts/<name>.md" --dry-run`.
- Send ONLY when asked: `gmsgcli send draft "~/Google Messages/Drafts/<name>.md" [--account A] [--keep]` (deletes `<name>.md` on confirmed send or code `sent` unless `--keep`).
- On code `sent`, **never resend**: look at `_chat.txt`, then tell the user.

## Sending & chat actions (other people only)

Confirm the recipient and the exact text first. With several phones, `--account` picks the one that sends.

- `gmsgcli send text --to "<id|name|+number>" --message "…" [--reply-to <msg-id>] [--message-escapes] [--account A]`. A number needs its country code: `0813…` in Indonesia is `+62813…`.
- `gmsgcli send file --to "<id|name|+number>" --file /path [--caption "…"] [--account A]` (an MMS costs more than a text, and carriers shrink or refuse large files).
- **Sent is not delivered**: success means the phone sent it.
- `gmsgcli react --chat "<id|name>" --id <msg-id> --emoji 👍 [--account A]` (or `--remove`): RCS messages only.
- `gmsgcli mark-read --chat "<id|name>"`: on the phone too, and an RCS sender may see it. Run it only when the user read the messages or asked.
- `gmsgcli delete-chat --chat "<id|name>"` / `gmsgcli report-spam --chat "<id|name>"`: gone from the phone and from here, no undo. `report-spam` also tells Google and blocks the number. Confirm by the chat's name first.
- `gmsgcli screener [--refused]` / `screener approve|refuse|block <chat>`: only on the user's instruction (`block` blocks the number on the phone, and is undone there).
