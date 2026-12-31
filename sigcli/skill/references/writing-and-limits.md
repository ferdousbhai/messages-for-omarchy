# sigcli Writing, Raw Export & Limits Reference

## Direct `jq`/`grep` on `main.jsonl` (only when raw export fields like message IDs, edit `revisions`, or quotes are needed)

Always prefer key-free `~/Signal/<account>/chats/<chat>/_chat.txt` for reading and searching (`rg -g '_chat.txt'`). When you specifically need raw export fields or `<dateSent>-<authorId>` message IDs from `main.jsonl` (line 1 is export metadata; 64-bit numbers `dateSent`, `chatId` are decimal strings; treat `~/Signal/<account>` as read-only):
- Chat `X`: `jq -c 'select(.chatItem.chatId == "X") | .chatItem' ~/Signal/<account>/main.jsonl` (faster on large files: `grep -F '{"chatItem":{"chatId":"X",' main.jsonl`)
- Recipient `N` (safe projection stripping keys): `jq -c 'select(.recipient.id == "N") | .recipient | {id, contact: (.contact | {profileGivenName, profileFamilyName, systemGivenName, systemFamilyName, e164}?), group: .group.snapshot.title.title?, self}' main.jsonl`
- Readable tail: `jq -r 'select(.chatItem.chatId == "X") | .chatItem | "\(.dateSent | tonumber / 1000 | todate) \(.authorId): \(.standardMessage.text.body // "(not text)")"' main.jsonl | tail -20`
- Attachments: base64 `locatorInfo.plaintextHash` -> hex `h` -> `files/${h:0:2}/$h*` (`encryptedDigest` means no file).

## Limits: what the folders do not tell you

Never assume `main.jsonl` or `chats/*/_chat.txt` is complete, and never assume a missing message was not sent.

- **History & media**: nothing before linking exists unless the user chose "Transfer message history" on the phone (`sigcli doctor` shows `history` while importing). Attachments older than about 45 days at link time are absent (pointer only, no file).
- **Disappearing & view-once**: Disappearing messages (any timed chat) and view-once media are never stored anywhere on disk, matching Signal's export (`viewOnceMessage` keeps no file). Absence does not mean a message was not sent; tell the user sigcli cannot see timed chats.
- **Deletes & edits**: deleted-for-everyone keeps a contentless `remoteDeletedMessage` (or `adminDeletedMessage`) line and deletes its file; delete-for-me and deleted chats (`delete-chat`/`report-spam`/remote) are removed completely (`recipient` stays; deleted chat IDs are never reused). Edits show latest text/time with older texts in `revisions` (oldest first); `reactions` show current state only.
- **File order & streaming**: whole account in arrival order (filter by `chatId`, sort by `dateSent` if needed; new recipients/chats appear mid-file). `tail -F main.jsonl` breaks when folds replace the file: use `sigcli watch` instead. Name updates take up to 15 min. Mute/archive state freezes at link time (`muted and archived` changes afterward are not learned).
- **Keys warning**: **The export contains keys** (`mediaRootBackupKey`, `profileKey`, `identityKey`, `masterKey`, `key`, `localKey`, `inviteLinkPassword`, `usernameLink`). Never copy `main.jsonl`'s first lines, raw `account`/`recipient` lines, or any key field into responses, logs, or tools. Always project safe fields (or read `chats/*/_chat.txt`, which is strictly key-free).
- **Export-only & omitted**: No Signal app can import this export. Post-link calls, detailed unrecognized group changes, and outgoing delivery/read receipts are not recorded.
- **Device footprint**: sigcli sends a delivery receipt for every saved message (senders see "delivered" even with the phone off), refreshes keys, and requests the contact list. Reading never marks anything read: only `sigcli mark-read` does (and it cannot name disappearing messages it never saved, so group disappearing messages stay unread on the phone).
- **Timer send guard**: `sigcli send` to a person is refused until sigcli has seen that chat's disappearing-message timer (via transfer or any message since linking; no override).
- **Halted sync (exit 4)**: either client too old for Signal (package update needed) or signalmeow cleared device keys on HTTP 422 (`sigcli doctor` says which; cleared keys require `sigcli auth logout --account <account>` then `sigcli auth`, and reset observed 1:1 timers).
- **Screener**: The Screener only hides unknown senders (`waiting` or `out`); both are still in `main.jsonl` and `chats/*/_chat.txt`. So "nothing unread" does not mean nobody wrote: check `sigcli screener`.
- **Spam reporting**: `sigcli report-spam` only reports messages delivered live while sigcli ran (up to 3 per chat); otherwise it blocks and deletes with `reported: false`.

## Drafting in `Drafts/*.md` (default when asked to write a message)

Write a standalone Markdown file in `~/Signal/Drafts/<name>.md` with YAML frontmatter:

```markdown
---
to: Maya
account: Personal               # optional; CLI --account overrides
file: ~/Downloads/invoice.pdf   # optional; body becomes caption when set
reply_to: 1764300001001-2       # optional; message ID in the same chat to quote
---

Are you free at 3pm?
```

- Validate without sending: `sigcli send draft ~/Signal/Drafts/<name>.md --dry-run` (checks frontmatter, attachment path, and saved chat resolution; Signal requires a saved chat with an observed disappearing-message timer).
- Send ONLY after explicit user approval: `sigcli send draft ~/Signal/Drafts/<name>.md [--account A] [--keep]` (enforces disappearing-timer guards; deletes `<name>.md` on confirmed send or on code `sent` unless `--keep`).
- On code `sent`, the message went out on Signal but failed local save: **never resend**; tell the user.

## Sending, editing & chat actions (other people only)

Confirm recipient and exact text/emoji first; pass `--account` when multiple accounts are linked.

- `sigcli send text --to "<id|name|+number>" --message "…" [--reply-to <msg-id>] [--message-escapes] [--account A]`
- `sigcli send file --to "<id|name|+number>" --file /path [--caption "…"] [--reply-to <msg-id>] [--account A]`
- `sigcli edit --chat "<id|name>" --id <msg-id> --message "…" [--message-escapes] [--account A]` (own text within 24h, <=10 edits; unlimited in Note to Self; refuses files and disappearing chats)
- `sigcli react --chat "<id|name>" --id <msg-id> --emoji 👍 [--account A]` (or `--remove`)
- `sigcli` sends only on `send`, `edit`, `react` and `draft send` (no read receipts or typing; sending lets a Screener chat in; timed sends are not stored locally).
- **`sigcli mark-read --chat "<id|name>"`**: marks read on all devices and sends read receipts if enabled. Run it only when the account's owner has actually read the messages or has asked; never because you read them.
- **`sigcli delete-chat --chat "<id|name>"`** / **`sigcli report-spam --chat "<id|name>"`**: permanent across all devices and removes local history (no undo; refuses Note to Self). Confirm by chat name first; unblocking after `report-spam` can only be undone on the phone.
- **`sigcli screener [--refused]`** / **`screener approve|refuse|block <chat>`**: decide only on user instruction (`block` blocks 1:1 across devices and can only be undone on the phone).
