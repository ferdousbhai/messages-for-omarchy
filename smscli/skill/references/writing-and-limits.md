# smscli Writing & Limits Reference

## Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/SMS` as read-only (`.smscli/` holds bookkeeping).

- **History is what the phone still has.** Texts deleted before pairing are gone. `history_complete` in `smscli chats --json` says whether a chat was read back to its first message.
- **The phone must be on and online.** When it stops answering, `smscli doctor` says since when messages may be missing. Check it before you say that nobody replied. The sync catches up by itself.
- **Deletes**: a chat deleted on the phone is deleted here. A single message deleted on the phone stays here. One its sender took back reads `This message was deleted.`
- **Files**: `image omitted`, `video omitted`, `audio omitted` or `document omitted` means the file is not here (still coming, over `SMSCLI_MAX_FILE_MB`, or no longer on the phone). `pending_media` and `lost_media` in `smscli doctor --json` count them.
- **Not saved**: chats in the phone's spam or blocked folder, and reactions or quotes in `_chat.txt` (`messages --json` has them, RCS only).
- **Names** come from the phone's contacts. A number that is not saved there is the chat's name: match it with the user's contacts before you ask who it is.
- **iPhone on Linux** (an account made by `smscli auth --iphone` or `smscli import`): live messages come over Bluetooth, text only, while the phone is near. Missing until the user runs `smscli import` again (cable, passcode, sync stopped): photos and files, reactions, quotes, which group a message is from, and everything sent from the phone. So never say the user has not answered someone on the strength of an iPhone chat. No sending of files or to groups, no `react`, `--reply-to`, `delete-chat` or `report-spam`.
- **iPhone on a Mac**: the Messages app's own history and what comes in, with groups, files, reactions and quotes. Messages kept only in iCloud are missing. Text and files go out through the app, to groups too. No `react`, `--reply-to`, `mark-read`, `delete-chat` or `report-spam`: the user does these in Messages.
- **Codes and banks**: a sender that is a name or a short code is not proof of who sent it.
- **Screener**: it only hides unknown senders (`screen`: `in|waiting|out`); their chats are saved all the same. "Nothing unread" does not mean nobody wrote: check `smscli screener`.

## Drafting (default when asked to write a message)

- `smscli draft create --to "Maya" --message "Are you free at 3pm?"` (or `--file /path --caption "…"`). One draft per chat (`"replaced": true` on overwrite). Drafts stay on this computer.
- Manage: `smscli draft list`, `draft show <id>`, `draft edit <id> [--rev R] …`, `draft delete <id>`.
- Send (only when asked): `smscli draft send <id> [--rev R]`. On `changed`, show the updated draft and confirm again. On code `sent`, **never resend**: look at the chat, then tell the user.
- **Markdown drafts**: `~/SMS/Drafts/<name>.md` with YAML frontmatter (`to`, optional `account`, `file`, `reply_to`), checked and sent with `smscli send draft <path.md> [--account A] [--dry-run] [--keep]`.

## Sending & chat actions (other people only)

Confirm the recipient and the exact text first. With several phones, `--account` picks the one that sends.

- `smscli send text --to "<id|name|+number>" --message "…" [--reply-to <msg-id>] [--message-escapes] [--account A]`. A number needs its country code: `0813…` in Indonesia is `+62813…`.
- `smscli send file --to "<id|name|+number>" --file /path [--caption "…"] [--account A]` (an MMS costs more than a text, and carriers shrink or refuse large files).
- **Sent is not delivered**: success means the phone sent it.
- `smscli react --chat "<id|name>" --id <msg-id> --emoji 👍 [--account A]` (or `--remove`): RCS messages only.
- `smscli mark-read --chat "<id|name>"`: on the phone too, and an RCS sender may see it. Run it only when the user read the messages or asked.
- `smscli delete-chat --chat "<id|name>"` / `smscli report-spam --chat "<id|name>"`: gone from the phone and from here, no undo. `report-spam` also tells Google and blocks the number. Confirm by the chat's name first.
- `smscli screener [--refused]` / `screener approve|refuse|block <chat>`: only on the user's instruction (`block` blocks the number on the phone, and is undone there).
