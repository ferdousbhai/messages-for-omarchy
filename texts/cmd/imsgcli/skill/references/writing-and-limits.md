# imsgcli Writing & Limits Reference

## Limits: what the folders do not tell you

Never assume a folder is complete, and never assume a missing message was not sent. Treat `~/iMessage` as read-only (`.imsgcli/` holds bookkeeping).

- **On Linux** new messages come over Bluetooth, text only, while the iPhone is near. Missing until the user runs `imsgcli import` again (cable, passcode, sync stopped): photos and files, reactions, quotes, which group a message is from, and everything sent from the phone. So never say the user has not answered someone on the strength of such a chat. No sending of files or to groups.
- **On a Mac** it is the Messages app's own history and what comes in, with groups, files, reactions and quotes. Text and files go out through the app, to groups too.
- **iCloud**: messages kept only there are in neither. `history_complete` in `imsgcli chats --json` says whether a chat was read back to its first message.
- **Health**: `imsgcli doctor` says since when messages may be missing. Check it before you say that nobody replied. The sync catches up by itself.
- **Deletes**: a message deleted on the phone stays here. One its sender took back reads `This message was deleted.`
- **Files**: `image omitted`, `video omitted`, `audio omitted` or `document omitted` means the file is not here (still coming, over `IMSGCLI_MAX_FILE_MB`, or no longer there). `pending_media` and `lost_media` in `imsgcli doctor --json` count them.
- **Reactions and quotes** are not in `_chat.txt`: `messages --json` has them.
- **Names** come from the user's contacts. A number or address that is not saved there is the chat's name: match it with the user's contacts before you ask who it is.
- **Codes and banks**: a sender that is a name or a short code is not proof of who sent it.
- **Screener**: it only hides unknown senders (`screen`: `in|waiting|out`); their chats are saved all the same. "Nothing unread" does not mean nobody wrote: check `imsgcli screener`.

## Drafting (default when asked to write a message)

- `imsgcli draft create --to "Maya" --message "Are you free at 3pm?"` (or `--file /path --caption "…"`). One draft per chat (`"replaced": true` on overwrite). Drafts stay on this computer.
- Manage: `imsgcli draft list`, `draft show <id>`, `draft edit <id> [--rev R] …`, `draft delete <id>`.
- Send (only when asked): `imsgcli draft send <id> [--rev R]`. On `changed`, show the updated draft and confirm again. On code `sent`, **never resend**: look at the chat, then tell the user.
- **Markdown drafts**: `~/iMessage/Drafts/<name>.md` with YAML frontmatter (`to`, optional `account`, `file`), checked and sent with `imsgcli send draft <path.md> [--account A] [--dry-run] [--keep]`.

## Sending & chat actions (other people only)

Confirm the recipient and the exact text first. With several phones, `--account` picks the one that sends.

- `imsgcli send text --to "<id|name|+number>" --message "…" [--message-escapes] [--account A]`. A number needs its country code: `0813…` in Indonesia is `+62813…`.
- `imsgcli send file --to "<id|name|+number>" --file /path [--caption "…"] [--account A]` (on a Mac only).
- **Sent is not delivered**: success means that it went out.
- `imsgcli mark-read --chat "<id|name>"`: on the phone too, and an RCS sender may see it. Run it only when the user read the messages or asked. On a Mac this is not possible.
- `imsgcli screener [--refused]` / `screener approve|refuse|block <chat>`: only on the user's instruction (`block` does not work here: the user blocks someone on the phone).
