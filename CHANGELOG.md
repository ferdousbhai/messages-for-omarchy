# Changelog

## 0.42.1 - 2027-01-01

- On Linux, an update restarts the sync services you use. There is no command to run after it any more.

## 0.42.0 - 2026-12-31

- **Restart the sync services after updating**, or reads stop with a message that says so: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync gmsgcli-sync` (those you use).
- `wacli`: a WhatsApp message is acknowledged only once it is saved. When saving fails (a full disk, say), the sync stops with the reason, and WhatsApp delivers the message again at the next start. Before, it was lost.
- `tgcli`, `sigcli`, `gmsgcli`, `imsgcli`: a damaged bookkeeping file stops the start with its name, instead of counting as empty and being overwritten.
- The app says when drafts or a new message could not be read. A read that the running sync does not answer is an error, not an older answer from disk.
- Fixed: clicking a Google Messages or iMessage chat in the bar opens it.
- **Breaking**: `WACLI_ARCHIVE_DIR` is gone; use `WACLI_DIR`.

## 0.41.2 - 2026-12-31

- Fixed a split-package conflict in `packaging/PKGBUILD` where `gmsgcli`'s `conflicts`/`replaces` leaked onto sibling packages (`v0.41.0` and `v0.41.1` were tagged but never kept published; everything listed under `0.41.0` below is first released here).

## 0.41.1 - 2026-12-31 (never published)

- Fixed a Bash 3.2 empty-array expansion in `bin/tgcli-key-source` on macOS.

## 0.41.0 - 2026-12-31 (never published)

- **`smscli` is now two tools: `gmsgcli` for Google Messages on Android, and `imsgcli` for iMessage.** The update replaces `smscli` with `gmsgcli`. Your pairing, chats and agent skill move over the first time it runs, and `~/SMS` becomes `~/Google Messages`. If you used `smscli`, run: `systemctl --user stop smscli-sync; gmsgcli doctor; systemctl --user enable --now gmsgcli-sync`. In JSON and in the bar's files the source `sms` is now `google-messages`.
- **New: `imsgcli`, your iPhone's messages.** `imsgcli import` saves the whole history from a backup: iMessage, SMS, groups, photos, reactions and quotes. `imsgcli auth` brings in new messages and sends over Bluetooth. Not yet tried with a real iPhone. Setup and limits: `docs/imessage.md`.
- **New: the command-line tools on a Mac** with Apple silicon, with an installer and a background service each. `imsgcli auth` takes up the Messages app there: the whole history, live, and sending, to groups too. Not yet tried with real accounts. Setup: `docs/mac.md`.
- **New: `wacli import` reads the WhatsApp app's own database**, all chats and files. Only in chats with disappearing messages are the last 90 days left out. On a Mac it finds the app itself; on Linux it takes the `ChatStorage.sqlite` of an iPhone backup.

## 0.40.0 - 2026-12-30

- **New: `smscli`, the texts on your Android phone.** It pairs with Google Messages and keeps SMS, MMS and RCS as chat folders in `~/SMS`, live. Agents read whole conversations, search, draft and send; texts go out from the phone's own number. SMS shows in the Messages app and the bar too. Several phones work side by side. Tested on one Galaxy S25 with SMS. Photos, RCS and two SIMs are not yet tried on a real phone. Setup: `docs/sms.md`.
- **Restart the sync services after updating**: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`.
- **Breaking CLI cleanup (`wacli`, `tgcli`, `sigcli`)**: `unarchive` is now `archive --chat <c> --undo` (`wacli`, `tgcli`), `logout` is `auth logout`, and duplicate `screener list`, hidden `chats list` and legacy `wacli --archive` are gone. Each old form prints the new one.
- All tools: a mistyped command never suggests one that deletes a chat. An unknown `--account` answers `not_found` (exit 2) and a tool with no account `not_linked` (exit 3), each with a hint.
- `wacli`, `tgcli`, `sigcli`: saved chats match the messengers' own exports more closely.
- Updated the WhatsApp, Telegram and app libraries.

## 0.39.0 - 2026-12-28

- **Restart the sync services after updating** to pick up quoted replies, Signal mirror ownership checks, and CLI IPC updates: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`.
- `sigcli`: preserved pre-existing unowned `_chat.txt` files in `~/Signal/<account>/chats/`, verified mirror directories via `os.Root`, and persisted mirror folder ownership in `.sigcli/mirror-folders.json` only after a successful write and sync.
- `wacli`, `tgcli`, `sigcli`, `messages`: added quoted replies (`--reply-to <msg-id>` on `send text`, `send file`, `draft create`, `draft edit`, and `reply_to:` in file drafts), saved quote metadata in Telegram and Signal exports, and rendered clickable quote headers in the Messages app.
- `wacli`, `tgcli`, `sigcli`: added structured usage errors and `Try:` recovery hints, bounded `chats` output (`--limit`, default 50), pagination truncation cues on `messages`, explicit empty-state output, consistent `--message-escapes` across `send text`, and tightened embedded `SKILL.md` references.
- `messages` & docs: tightened UI copy and documentation prose.
- Updated pinned installer `RELEASE_TAG` to `v0.39.0`.

## 0.38.0 - 2026-12-23

- `wacli`, `tgcli`, `sigcli`: added bounded post-send watch flags (`--exit-on-first`, `--timeout`) so agents wait cleanly for incoming replies.
- `wacli`, `tgcli`, `sigcli`: split embedded agent skills into progressive-disclosure `SKILL.md` + `references/` and updated the README top-of-fold with suite links.

## 0.37.0 - 2026-12-22

- **Restart the sync services after updating** to start populating the key-free Signal chat mirror live: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`.
- `sigcli`: added a clean, strictly key-free per-chat text mirror at `~/Signal/<account>/chats/<safe-chat>/_chat.txt` alongside `main.jsonl`, synced atomically on new messages, edits, reactions, attachment downloads, and chat deletions (disappearing/view-once rules preserved, zero crypto keys written).
- `wacli`, `tgcli`, `sigcli`: added shared file-based Markdown drafts (`<tool> send draft <path.md> [--account A] [--dry-run] [--keep]`) that validate recipients, preserve disappearing-timer guards and no-double-send semantics, and remove the draft file on confirmed send.
- `messages` app & CLIs: added a Drafts review queue, live reload, and drafts for unsaved recipients.
- `wacli`: cached `LastSent` by index `FileStamp` to speed up repeated lookups.

## 0.36.2 - 2026-12-19

- **Restart the sync services after updating** to apply both media safety fixes live: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`.
- `wacli`: required a verified matching sender before HD paired media upgrades can replace an archived attachment across live messages, history sync, LID/phone matching, group JID checks, and previously queued upgrades (never replacing files whose original message has no verified sender).
- `sigcli`: bounded encrypted Signal attachment transfers before buffer/disk reservation and during streaming (including gzip-expanded responses) via `limitedTransport`, rejecting oversized attachments cleanly without retrying or leaving temp files behind.
- Replaced `cobra`, `pflag`, and `rsc.io/qr` with local stdlib implementations (`internal/subcmd`, `internal/qr`) and added `bin/check-deps` Go/Rust dependency budget checks.
- Updated pinned installer `RELEASE_TAG` to `v0.36.2`.

## 0.36.1 - 2026-12-18

- Fixed two test races in `sigcli/internal/sigarchiver` (`waitReady` + `arc.Close()` in `parallel_test.go`, which failed `aarch64` package checks on `v0.36.0`) and `cmd/tgcli` (`signalContext` synchronization in `TestReadRPCsServeLiveSyncAndFallbackOnDirMismatch`). `v0.36.0` was tagged but never published; everything listed under it below is first released here.

## 0.36.0 - 2026-12-18 (never published)

- **Restart the sync services after updating** to pick up the live `.send.sock` read RPCs and sync speedups: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync` (older running syncs stay compatible and fall back to spawning the CLI).
- Disposable stat-validated read indexes across all three tools: `wacli` 45x faster, `sigcli` 18x faster, and `tgcli` 7.6x faster on `chats`, `messages`, `search`, and status reads.
- Live `.send.sock` read RPCs (`chats`, `messages`, `drafts`) in the Messages GTK app: reads hit the running sync daemon directly instead of spawning CLI subprocesses, falling back to the CLI when no sync is listening.
- Parallel `sigcli` media fetching + bounded 5 s server lookup timeouts in Signal WebSocket callbacks so slow profile/group RPCs never stall incoming messages.
- Dirty-channel wakeups across sync loops and bar status publishers instead of periodic idle rewrites.
- `wacli`: sized media HTTP connection pools per host to 16 (direct + whatsmeow) for the 8 media workers, bounded concurrent `retryFromPhone` requests to 2, added `c.Unload()` in `chats`/`doctor --check` so `_chat.txt` buffers are released, and folded WhatsApp HD dual-upload child copies into their parent messages.
- `tgcli`: batched expired file-reference (`freshRef`) refreshes up to 100 IDs per peer, shared `FLOOD_WAIT` cooldown across goroutines, and capped `tgexport` scanner buffers to the remaining section/header hint.
- `sigcli`: used cached `Group()` in `React()` while keeping `FreshGroup()` on `Send()` and `Edit()` for disappearing-timer safety.
- Added +/-25% jittered reconnect backoff in `tgcli` and `sigcli`.
- Removed arbitrary `mark-read` (200-message cap), `tgcli delete-chat` (1,000-round cap), and 32-byte emoji caps (full RGI ZWJ single-emoji validation in `react`).

## 0.35.3 - 2026-12-15

- Required an explicit `.opted-in-by-<tool>` consent marker written only by `<tool> skill install` (or `install.sh --with-skill`) before CLI upgrades refresh `~/.agents/skills/<tool>/SKILL.md`, leaving pre-0.35.1 copies untouched until the user explicitly opts in.
- Hardened `internal/skill` against symlinks and non-regular files at `~/.agents/skills/<tool>`, `SKILL.md`, marker files, and `~/.claude`.
- Updated pinned installer `RELEASE_TAG` to `v0.35.3`.

## 0.35.2 - 2026-12-14

- UI polish across the Messages window on upgraded `omui`: polarity-aware tonal planes, flush 1px pane hairlines, quieter active states, refined chat list hierarchy, and cleaner message bubbles and composer.

## 0.35.1 - 2026-12-14

- Hardened `sigcli/build-libsignal.sh` to chain the pinned 40-character commit checkout directly into `cargo build --locked` with literal inline revision pins.
- Hardened `packaging/repo/install.sh` and upgraded the README install command to single-step root `mktemp` download + SHA-256 verification. Initial key fetch and package installation now use the pinned release (`v0.35.1`) before switching `/etc/pacman.d/messages-for-omarchy*.conf` to signed latest releases for ongoing `omarchy update` (`--pin-release` stays on this release), and coding-agent skill registration is now opt-in (`--with-skill` or `<tool> skill install`).

## 0.35.0 - 2026-12-12

- **After updating, restart the sync services**, or the running ones go on as the version before and refuse the new `react` command: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`, naming the ones you use.
- **Reactions** across all three tools and the Messages app: `<tool> react --chat <chat> --id <message-id> --emoji 👍` puts one emoji on anyone's message for everyone in the chat, in place of any reaction of yours there, and `--remove` takes yours back. Telegram and Signal save it at once: `messages --json` and `watch` gain `reactions` (`[{"emoji","count","from","mine"}]`), and a change to a message's reactions is a `watch` line of kind `react`, which comes without `--include-mine` too. WhatsApp only sends: like an iPhone export, the folder keeps no reactions, not even yours. Telegram's `result.json` now keeps who reacted (`recent`), as Telegram Desktop's export does.
- In the Messages app, reactions show under each message (yours highlighted, names on hover). The ☺ button beside a message, React… in its right-click menu, or `+` for the newest message from someone else offers six emoji and Take back; a WhatsApp reaction is confirmed by a toast, as nothing shows for it.
- The bar widget offers "Install Messages…" where Messages isn't installed: the card opens the README's install section in the browser (a fixed address; the widget runs no installer), and "Set up" shows only when there is an account to link or a messenger to turn on.
- Faster: the Messages app's chat list draws only the rows on screen, recently opened conversations and picture thumbnails are kept for switching back at once, and scrolling no longer jumps. `messages` reads a chat's newest page from the end of its file instead of the whole chat.
- Fixed: Ctrl+C while a command was handing its request to the running sync said "another <tool> is running and is not accepting requests"; it now says it was cancelled.

## 0.34.0 - 2026-12-11

- **After updating, restart the sync services**, or the running ones go on as the version before and refuse the new `edit` command: `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`, naming the ones you use.
- **Message editing** across all three tools and the Messages app: `<tool> edit --chat <chat> --id <message-id> --message "text"` (with `--message-escapes` for `\n`, `\r`, `\t`) changes one of your own text messages for everyone in the chat and updates the saved folder immediately (WhatsApp within ~15m / 20m protocol window; Telegram within 48 hours, or any time in Saved Messages; Signal up to 10 edits within 24 hours, or unlimited in Note to Self). `messages --json` and `watch` gain `"edited": true` on edited messages.
- In the Messages app, recent own text messages have an Edit button (on hover or focus) and an Edit item in the text right-click menu, and pressing `Up` in an empty message box edits your last message; an Editing bar over the composer shows Cancel and switches Send to Save while preserving any draft, and edited bubbles show `Edited · HH:MM`.
- Fixed: Signal messages keep their original `<sent ms>-<author id>` id and chronological position across edits and live deletes in `sigcli messages` and `sigcli watch`.
- Fixed: `tgcli` protects in-flight `SaveDraft` RPCs from concurrent `Reconcile` reads so a newly saved draft is not overwritten by a stale dialog list.
- Fixed: the Messages app defers GStreamer `GstPlay` media teardown after stopping a recording, avoiding occasional crashes when leaving a chat.
- Fixed: `install.sh` removes the stale pre-0.29.1 `[wacli]` repo entry before adding `[messages-for-omarchy]` and guards user home lookups.
- Fixed: terminal colour detection checks the real TTY; various performance, race, leak, and transport fixes across the tools, app, and bar widget; bumped Go toolchain to 1.27.5 and `golang.org/x/net` to `v0.64.0` (resolving GO-2026-7052, GO-2026-7051, GO-2026-7049, GO-2026-7038).

## 0.33.0 - 2026-12-10

- **After updating, restart the sync services**, or the running ones go on as the version before and refuse the new commands (`delete-chat`, `report-spam`): `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`, naming the ones you use.
- `<tool> delete-chat --chat …` deletes a chat as a phone does, on every device, and removes its saved copy here; a group is left first, and there is no undo. `<tool> report-spam --chat …` reports the chat where the messenger can be told (Telegram yes; Signal for the newest messages that arrived while the sync ran; WhatsApp never, and it says so), blocks the person, and deletes the chat. A chat deleted on the phone or another device is deleted here too: WhatsApp while linked, Telegram when it empties the chat or you left it, Signal's conversation delete. `watch` gains the kind `gone`.
- The Messages app has a chat menu (⋮) with Archive, Unarchive, Block…, Report spam and delete… and Delete chat…, each behind a confirmation, and a chat deleted elsewhere leaves the window.
- In the app's lists that mix messengers (the Inbox, Unread, the Screener), the tag that names a chat's messenger takes a colour near the messenger's own: WhatsApp green, Telegram cyan, Signal blue.
- Fixed: tgcli's sync no longer stops receiving messages when NTP sets the clock after boot. That happens on machines whose clock doesn't keep time while off: the sync looked "connecting" and got nothing until it was restarted.
- Fixed: a draft is sent only as it was shown. Every draft row has `rev`; `draft send --rev` and `draft edit --rev` act only on that revision and fail with code `changed`, sending nothing, if the chat's draft was written anew meanwhile (by the sync, the phone or an assistant). The app sends every draft this way, and on `changed` it shows the draft as it is now, to be read and sent again.
- Fixed: the README's install command runs the very installer it checked. Root copies install.sh to a file of its own, checks that copy's SHA-256 and runs that same copy, so the file can't be swapped between the check and the run.
- Fixed: `wacli search` across an account holds one chat at a time, newest first; a long history could use up memory for a default search of 25 hits.
- Fixed: where `GHOST_SOURCES` names a file, the tools write only into a regular file of yours that nobody else can read (one they make is 0600). A link, a pipe or another user's file is left as it is.
- Fixed: reading a Telegram chat (the app, a read command) while the sync appends to it no longer crashes; a read caught mid-write is tried again.
- Fixed: the tools' `watch` commands end with the Messages app however it ends; a crash or a SIGTERM left them running.
- Fixed: tgcli no longer brings back a chat you deleted (delete-chat, report-spam, or on another device) when the delete comes while the sync is comparing its chats with Telegram's list.
- Fixed: a Telegram draft sent or dropped on another device no longer comes back when that happens while the sync is reading Telegram's chat list.
- Fixed: a Telegram message that arrives while the sync reads Telegram's chat list shows as unread on the bar. It could count as read until the next comparison.

## 0.32.0 - 2026-12-09

- The Messages app plays voice messages, other audio and videos where they are: each has a play button beside the button that opens its file. Pressed, it plays and becomes a pause button, and a line under it shows how far it is and moves it; a video shows over its buttons at a picture's size, and a click on it plays and pauses too. One plays at a time, and leaving the chat stops it. The `messages` package now depends on `gst-plugins-base`, `gst-plugins-good` and `gst-libav`, which do the playing.
- Fixed: a command a running sync does for it (`send`, `draft`, `mark-read`, `archive`, `backfill`, a Screener block) now fails as it would have by itself: the exit status and the `code`, `kind` and `hint` of the failure are the sync's. They were lost on the way, so a chat that was not found exited 1 with code `error`, not 2 with `not_found`.
- Fixed: tgcli no longer picks another account's chat for a name that several chats of one account have; it says the name is ambiguous, as wacli does.
- Fixed: `sigcli watch --chat <name>` refuses a name several chats have. It watched the first of them.
- Fixed: `tgcli backfill --json` that fails prints the failure alone; it also printed lines of text for people.
- Fixed: what the tools log, and the line `wacli send` prints, carry no control characters from a name or a message, which could change what a terminal shows.
- Fixed: tgcli's sync no longer stops when a file it gives up on belongs to a chat whose `result.json` cannot be read; the file waits.
- Fixed: sigcli keeps trying a transferred history that could not be saved because the disk failed, where it gave the transfer up; a change queue that cannot be read is no longer taken for an empty one; and a change that changes nothing is not queued.
- Fixed in the Messages app: a link to an archived chat (a bar card, `<tool> open`) opens that chat; a recording stops when its chat is closed (archived, refused, or its messenger left), where it could play on with nothing on screen; and the tools the app runs no longer write to a `GHOST_SOURCES` file the app was started with.
- tgcli no longer compares every chat with Telegram once for a folder that held chats before its first sync (a repair for folders from before tgcli's first release, which also ran for exports copied in by hand). In a Telegram export it keeps, a to-do list, giveaway, paid-stars amount or game link is carried as it is written and no longer checked for its type.
- Less code that does the same thing twice: the three tools share how a command is handed to a running sync, the bar's line, the `chats --json` row and the atomic write of a small file, and what nothing used is gone. Nothing a command prints changed.
- The bar widget (1.2.6): with no chat listed, its card's "Open Messages" sits beside the summary, so the card is one row; the row under it is only for "Open Screener" and "Set up". Update it with `omarchy plugin update ferdousbhai.messages`.

## 0.31.0 - 2026-12-05

- **The tools and the Messages app update together.** The app of 0.30.1 cannot read what these tools print, and the other way round: run the installer with no arguments (or update all four packages at once), not one package alone.
- **After updating, restart the sync services**, or the running ones go on as the version before and refuse the new commands (drafts on Telegram, `archive`): `systemctl --user restart wacli-sync tgcli-sync sigcli-sync`, naming the ones you use.
- **Changed for scripts: piped output is JSON.** At a terminal a command prints text for people, as before. When its output is piped or redirected, or with `--json`, it now prints one line of JSON, `{"ok", "data", "summary", "breadcrumbs", "meta"}`, in all three tools: the result is in `data`. Until now `--json` printed `{"success", "data", "error"}` and piped output was the text. A script that read the text needs `--styled`; one that read `--json` reads `.data` under the new names, or passes `--quiet` to get the data alone. `--ids-only` prints one id a line and `--count` a number. A failure goes to standard error (`{"ok": false, "error": {"code", "kind", "message", "hint"}}` in the JSON forms), and the exit status says what kind: 2 no such chat, 3 not linked, 4 halted by the messenger, 7 no sync running, 8 a name several chats have, 1 anything else; every failure but 3 and 4 used to be 1. `sync`, `auth`, `skill` and `watch` print as they did, and `watch` is still one JSON object a line (docs/commands.md, "Output").
- `<tool> search [words]` finds messages in the saved chats, newest first, in all three tools. It reads the folders alone: no connection, and nothing is marked read. Every word must be in a message, in any case; `--exact` takes a phrase, `--any` and `--none` words that may or must not be there, `--from` who wrote it (a name, a number, `me`), `--chat` and `--account` where, `--since` and `--before` when, and `--limit` (25) or `--all` how many.
- Drafts: `<tool> draft create --to <chat> --message <text>` (or `--file`, with `--caption`) writes a message for a saved chat without sending it, one a chat; `draft list`, `draft show <id>`, `draft edit <id>`, `draft send <id>` and `draft delete <id>...` read, change, send and drop it (all three tools; the bundled skills now draft by default and send when asked). A tgcli draft of text is the chat's own draft on Telegram, so the phone shows it and what is drafted on the phone shows here; wacli's and sigcli's are on this computer alone. The Messages app shows a chat's draft in its message box, with **Discard**, and sends it as it reads. `draft send` sends at most once: a draft that could not be sent is still a draft; one whose message went out and could not be saved afterwards is not (the failure's code is `sent`), and tgcli sends a Telegram draft only if it is still what Telegram has, so one rewritten or sent on the phone meanwhile does not go out as it was.
- `wacli open <id>`, `tgcli open <id>` and `sigcli open <id>` show a chat in the Messages app's window, starting the app or bringing its window forward: `<account folder>/<chat id>` for a chat (and its draft, which is in its message box), `<account folder>/<chat id>#<message id>` for a search hit, which opens the chat at that message. These are the ids the tools say to Ghost for the cards under an answer, so a click on a card opens what it shows. Without the app the command fails and says so.
- `wacli archive --chat …` and `wacli unarchive --chat …` move a chat into WhatsApp's archive or out of it, on the phone and every other device, as archiving it there does; `tgcli archive` and `tgcli unarchive` do the same on Telegram. Nobody in the chat is told, and an archived chat stops counting on the bar. sigcli has neither: Signal keeps a chat's archived state in its storage service, which the library sigcli uses can read and not write.
- `<tool> chats --json` gains `archived` (the chat is in the messenger's archive; all three tools). The Messages app leaves archived chats out of the Inbox and of a messenger's list, as a phone does: a search finds them, and "archived chats…" under the title lists them with **Unarchive**. `e` archives the open chat (WhatsApp and Telegram; the toast that follows undoes it).
- Help is easier to read: `<tool> --help` lists the commands under what they do (read, write, screen, sync, account and system), every command's help ends with examples, and `<tool> commands` prints every command with its flags and examples.
- For Ghost: where `GHOST_SOURCES` names a file, `chats`, `messages`, `screener`, `search`, `draft list` and `draft show` write down there which chats they showed, a line each, so Ghost can show them as cards under its answer. Nothing is written where the variable is not set.

## 0.30.1 - 2026-12-02

- The bar shows the start of a new message as soon as it is saved. It could show nothing for a chat, or with sigcli the message before it, for up to half a minute after a message arrived.
- The Messages app counts unread chats as the bar does. `<tool> chats --json` gains `muted` (the chat is unread, and muted or archived, so the bar does not count it), and the app leaves those chats out of its counts and marks them with a fainter dot; it used to count them, so its number could be higher than the bar's.
- The app has an **Unread** view, between the Screener and the Inbox: the chats with messages you haven't read, exactly the ones the bar's card lists. The Inbox is every chat, read or not. The keys are `1` `2` `3` for the Screener, Unread and the Inbox, and `4` onward for the messengers, in the sidebar's order.
- In the app's lists a chat's name and time have the first line to themselves; which messenger and account it is in comes at the end of the second.
- The bar widget (1.2.5): each unread chat is its name and, under it, the start of its newest message; "Open Messages" is there only when no chat is listed, since a click on a chat opens it in the app. Update it with `omarchy plugin update ferdousbhai.messages`.
- The bar widget: a `%1` in a sender's or an account's name is shown as written; it used to take the place of the next word.
- The bar widget: a bar line with an account that is not one, or with a count below zero or past any real one, no longer blanks the widget or upsets its number.
- The bar widget: a line dated in the future goes old two minutes after it is read when nothing follows it, as any other does; the widget believed it for as long as its date said.
- The bar widget: a chat in an account whose folder has a long name opens in that account; the name was cut short before it was handed on.
- The Screener lets in a chat the phone already had when it is first heard from just after linking, before the history that holds it: wacli kept it waiting. A chat whose first message was deleted for everyone is screened like any other (wacli). Telegram: channels and public groups brought in by `--include-channels` never wait, a group upgraded to a supergroup keeps its answer, and a chat first seen through a gap or an edit is decided too. Signal: accepting a group's message request on the phone lets it in, and an invitation to a group that could not be read waits.
- An unreadable `screener.json` is never written over: a change to it fails and says so, where it used to start the list again from nothing.
- Signal: `mark-read` sends no read receipt to someone whose message request you never accepted (the read sync to your own devices still goes), and a chat deleted on the phone is unread again when that person writes. Without a running sync it waits for Signal's backlog first, so nobody is told twice.
- Telegram: `mark-read` clears a chat's "mark as unread" also when nothing of it is saved.
- The Messages app:
  - A chat waiting in the Screener is not marked read when a message arrives in it while it is open; nor is any chat while the window is not in front (it is, once the window comes back).
  - A burst of messages no longer freezes the window for seconds; a new message no longer pulls you down from older ones you are reading; the keyboard stays on the list when it is rebuilt.
  - A message is not taken twice when the app catches up after its sync restarts, so a chat you read stays read.
  - The tool's warning when a WhatsApp message went without its chat's disappearing timer is shown; a new message opens the chat it went to.
  - "No sync is running" goes as soon as the sync starts; "Earlier messages" no longer stays disabled; messages of the same second keep their order across pages; editing or deleting a chat's newest message updates its row.
- The installer says to keep saving while logged out (`loginctl enable-linger`) only when it installs a tool, not for the app alone.

## 0.30.0 - 2026-12-01

- **Messages, the app** (a new package, `messages`; "Messages" in the app launcher): one window for WhatsApp, Telegram and Signal. Every chat the three tools save is in one Inbox, the one written to last first, with the conversation beside it and a box to answer in; a view per messenger, search, sending files, and new messages as they arrive. It keeps nothing itself and talks to no messenger: it reads and sends through the tools (docs/app.md). Opening a chat marks it read on the messenger, as the messenger's own app does. The installer installs it with the tools; `sudo bash install.sh messages` installs it alone.
- **The Screener**, in all three tools: a new chat that someone you don't know begins waits for a yes or a no. It is saved in its folder like any other chat, but it is not counted as unread and the bar does not light up for it until you decide. `<tool> screener` lists who waits; `screener approve` lets a chat in, `screener refuse` hides it for good, and `screener block` also blocks the person on the messenger. Nobody you know is screened (WhatsApp: your phone's address book; Telegram: your contacts; Signal: your contacts and anyone whose message request you accepted), nor any chat that was there before or that history brings, so nothing changes for the chats you have. Writing in a chat lets it in. The app has it as a view of its own, with the same three answers and a list of the refused chats to take one back from.
- `<tool> messages --chat <chat>` prints a saved chat's messages as JSON, each the object `watch` prints, the newest `--limit` or the ones `--before` a time. It reads the folder alone and marks nothing read.
- `<tool> mark-read --chat <chat>` tells the messenger you have read a chat, through the running sync like `send`: your other devices stop showing it unread and the senders see their messages read, where the messenger shows that. Nothing else marks a chat read; the skills tell agents to run it only when you have read the messages or ask for it.
- `<tool> chats --json` says of every chat whether it is `unread`, how the Screener has it (`screen`: `in`, `waiting`, `out`), and who wrote its newest message and what (`last_from`, `last_from_me`, `last_kind`, `last_text`), under the same names in all three tools. What is unread is written down within seconds of changing, where it took up to half a minute.
- The bar's line (`$XDG_RUNTIME_DIR/messages/<messenger>.json`) gains, per account, `waiting` and `screener` (how many chats wait in the Screener, and their names) and for each named chat `at`, when it was last written to, and `id`. An unread chat also says what its newest message does: `from`, `kind` and `text`, the start of it on one line of at most 120 characters; until now the line held names only. A chat that waits in the Screener is named and no more. Chats in the Screener are no longer counted in `unread`.
- The Messages bar widget (1.2.0) shows the number of unread chats beside its icon, over every messenger and account. Its card is simpler: one list of the unread chats, the one written to last first whatever its messenger, each as who it is, where, and the start of its newest message, then "Open Messages" and, when someone waits, "Open Screener"; "Set up" when an account needs linking or a messenger isn't saving. A click on a chat opens that chat in the app. The sections per messenger, the account rows, and the buttons that opened each messenger's own app or its folder are gone: the chats open in the app, so the card needs the `messages` package. Update it with `omarchy plugin update ferdousbhai.messages`.
- sigcli: a message deleted for everyone is `kind` `delete` in `watch --since` and `messages`, as in wacli; it was `system`.

## 0.29.2 - 2026-12-01

- The installer installs each tool's agent skill for the desktop user, where it used to print the command for it. `<tool> skill remove` takes one out; a skill of that name the tool did not install is left alone and said.
- Running the installer on a machine that already has the tools brings them to the newest version. It used to add only what was missing and leave the rest to the next `omarchy update`.
- The install command in the README downloads a release's `install.sh` and runs it only if its SHA-256 is the one written there, so nothing unchecked runs as root. The one-line command through ferdousbhai.com still works.

## 0.29.1 - 2026-12-01

- The three packages are in one pacman group: with the repository added, `sudo pacman -S messages-for-omarchy` installs wacli, tgcli and sigcli.
- The pacman repository is named `messages-for-omarchy` (`messages-for-omarchy-aarch64` on ARM), no longer `wacli`. Nothing is asked of an existing install: every release still publishes the repository under the old name as well, with the same signed packages, so updates keep arriving. Running the installer again moves a machine to the new name and takes out the old entry.
- The installer's address is `https://ferdousbhai.com/messages/install.sh`. The first one, `/wacli/install.sh`, keeps working.

## 0.29.0 - 2026-12-01

- All three tools leave an empty `.nosync` file at the top of their folder (`~/WhatsApp`, `~/Telegram`, `~/Signal`, or where `--dir` points), which has [Omacloud](https://github.com/ferdousbhai/omacloud) leave the folder out: each messenger keeps these messages itself, so they are not synced or backed up a second time. It is written when the first account makes the folder and again by every `sync` and `auth` (and by a `send`, `backfill`, `refetch` or `import` run without a sync), so a folder from an earlier version gets it the next time its sync starts; a folder it can't be written into is only noted.
- The Messages bar widget (1.1.0) opens a card that drops from the bar, as Omarchy's own widgets do, where a click used to open the chats' folder. The card says in one line what wants you, then lists each messenger with its accounts, how each stands, and the names of the chats with unread messages. A click on a chat or on "Open WhatsApp" (Telegram, Signal) opens that messenger's own app the way Omarchy starts it, or the folder of saved chats where the app isn't installed; the folder has a button too, an account to link again has "Link account", and a messenger that is installed and not saving has "Turn on". It shows names and counts only, never what a message says, and nothing in it marks a chat read. Update it with `omarchy plugin update ferdousbhai.messages`.
- `sync --follow` of all three tools names the chats with unread messages in its bar line (`$XDG_RUNTIME_DIR/messages/<messenger>.json`): each account gains `"chats": [{"name": …}]`, the one written to last first, at most 20 names of at most 80 characters, left out when there are none (see docs/commands.md). Nothing is asked of a messenger to get them, and an older widget ignores the field; the new widget shows only the count beside a tool from before 0.29.0.
- wacli remembers which unread chat was written to last (`.wacli/unread.json` keeps them in that order), and tgcli when each chat's newest message from someone else was sent (`.tgcli/unread.json`).

## 0.28.1 - 2026-11-30

- The released tgcli carries Telegram's app key, as 0.28.0 meant it to: the package recipe took the key away before tgcli was compiled. The build noticed and refused, so 0.28.0 was tagged but never published; everything listed under it below is first released here.

## 0.28.0 - 2026-11-30 (never published)

- wacli now lives in **Messages for Omarchy**, which will hold a tool per messenger: the repository is `ferdousbhai/messages-for-omarchy` (the command, the package and the pacman repository are still `wacli`, and existing installs keep updating through GitHub's redirect). It is built and supported for Omarchy only; the Windows and macOS code, building with `go install` and `make install` are gone.
- A Messages bar widget for Omarchy, one for every messenger in this repository (`omarchy plugin add https://github.com/ferdousbhai/messages-for-omarchy.git --enable`): dimmed while nothing is saving or it is still connecting, lit in the bar's active colour when a chat has unread messages or an account needs linking again, with every account named in the tooltip. A click opens the folder of the messenger with unread chats (else the first one saving), or a terminal that links an account and turns the service on.
- `sync --follow` says how every account stands in `$XDG_RUNTIME_DIR/messages/whatsapp.json` (see docs/commands.md), and keeps which chats are unread in `.wacli/unread.json`: a chat is unread from a message arriving until you read it, answer in it or mark it read on any device; chats muted or archived on the phone aren't counted.
- View-once photos, videos and voice notes are never downloaded or saved (the line only shows one was sent), and messages sent with a disappearing timer are removed from the chat folder, media included, when their time is up (a message kept in the chat stays until it is un-kept); what earlier versions saved stays: a message already in the folder never gains a timer, imports are kept as exported, and nothing is removed while the clock is over a day ahead of WhatsApp's. docs/folders.md says why the two are treated differently.
- wacli no longer leaves the account marked "available": it announces its name to WhatsApp and says "unavailable" at once. Before, a running sync could show you as online, and WhatsApp holds back the phone's notifications while a linked device is available.
- `wacli send` puts the chat's disappearing-messages timer on what it sends, and where it has not seen a one-to-one chat's timer yet it sends without one and warns (setting the timer once on the phone makes it known).
- New: `tgcli`, the same for Telegram, in its own package: chats kept as folders in Telegram Desktop's export format (`~/Telegram/<account>/<chat>/result.json`), linked by typing the login code Telegram sends (or `--qr`), with `watch`, `send`, `backfill` and `doctor` as in wacli. Private chats and private groups are saved; public groups and channels only with `--include-channels`. See docs/telegram.md.
- New: `sigcli`, the same for Signal, in its own package: an account's messages kept as `~/Signal/<account>/main.jsonl` + `files/` in Signal's own plaintext-export format, linked by scanning a QR code, with the history transferred if you choose that on the phone. It never stores disappearing messages or view-once media, and a one-to-one send is refused until the chat's disappearing-message timer is known. It is AGPL-3.0, because it links Signal's libsignal (the rest stays MIT). See docs/signal.md.
- The installer installs all three tools, or only the ones named (`install.sh tgcli`); people who have wacli keep getting wacli alone.
- All three tools' bundled agent skills have a "Limits" section saying what the folders do not tell an agent.
- The `wacli-sync` unit in the repository runs `/usr/bin/wacli`, as the packaged one always did.
- Releases no longer upload the pacman repository's `.tar.gz` copies, which nothing fetched.

## 0.27.1 - 2026-11-16

- wacli no longer calls `~/WhatsApp` "the archive" (in WhatsApp, archiving hides a chat): `--archive` is now `--dir` (env `WACLI_DIR`; `--archive` and `WACLI_ARCHIVE_DIR` still work), `--json` output says `dir` instead of `archive` and `last_saved` instead of `last_archived`, and messages and docs say "saved". `docs/archive.md` is now `docs/folders.md`. No change to the folders themselves.

## 0.27.0 - 2026-11-16

- Several WhatsApp accounts: run `wacli auth` once per account (with the sync stopped). Each account is archived in its own folder, `~/WhatsApp/<account>/WhatsApp Chat - <name>/` (`<account>` is its number, `+15551234567`, until you rename the folder; wacli finds a renamed one by its `.wacli/account`), with its session in `<store>/<number>/session.db`. The chat folders themselves are unchanged. One `sync --follow` serves every account; an account WhatsApp unlinks is left out while the others carry on. `--account <number|folder>` (env `WACLI_ACCOUNT`) picks one for `send`, `backfill`, `refetch`, `import` and `logout`, and is needed only when several are linked; `chats`, `doctor` and `watch` show all accounts unless given one. `chats` gains an `account` column; `doctor --json` lists accounts under `accounts`; `sync --json` and `auth --json` add `account`.
- Upgrading moves the existing archive by itself: the first command finds `session.db` at the top of the store and the chat folders at the top of the archive and renames them into `+<number>/` (nothing is copied or deleted; other files in `~/WhatsApp` stay), logging what it moved once. An interrupted move finishes on the next command. A running older sync must be restarted with this version for the move to happen.
- New `watch`: prints each new, edited or deleted message as one JSON line (`source`, `account`, `id`, `thread`, `chat`, `at`, `from`, `from_me`, `kind`, `text`, `media`, `ref`) once the running `sync --follow` has written it, so agents get messages as they arrive instead of polling files. A media message waits for its file (up to a minute). `--since <unix ms>` first replays archived messages from then, `--chat` keeps one chat, `--include-mine` adds your own messages. It uses the sync's connection; it exits non-zero when no sync is running or the sync stops, naming the `--since` to resume from. The running sync must be this version. No change to the archive.

## 0.26.2 - 2026-10-30

- Install on Omarchy/Arch (x86_64 and aarch64) from a signed pacman repository: `curl -fsSL https://ferdousbhai.com/wacli/install.sh | sudo bash`. The `wacli` package ships `/usr/bin/wacli` and the `wacli-sync` systemd user service (enable it after `wacli auth`); updates come with `omarchy update`. `go install` remains the way elsewhere. No change to the archive, its times or sync.

## 0.26.1 - 2026-10-26

- Editing or deleting a message keeps its sender's name whole when the name holds ": ", and a photo such a sender deleted mid-download is set aside as for anyone.
- The archive records the `--date-format` its lines are written in and keeps using it, so a later command or the service can't mix in another (older lines would become unreadable for edits and deletes). An archive from before this is checked against its lines; a mismatch is reported by `doctor` (by `doctor --check` while the sync is stopped).
- `backfill` counts exactly the messages its pages added.
- `doctor` sees a running sync by its held lock, whatever the binary is called, or, where the lock is out of sight (a sandbox, a container), by a fresh status.
- An unusable `WACLI_DATE_FORMAT` is an error when setting up a new archive; for an existing one (a service's environment, say) it's ignored with a note. A mistyped `--date-format` is always an error.

## 0.26.0 - 2026-10-26

First release of this fork: WhatsApp chats kept as iPhone-style export folders.

- Rewrite storage: chats are iPhone-style export folders (`_chat.txt` + media) under `~/WhatsApp`, kept current by `sync`; the SQLite message store, FTS search and the commands built on it are removed.
- `auth` asks for a full history sync by default; media is always downloaded, with re-upload requests for expired files.
- `backfill` walks history in the phone's page order, fixing chats where an out-of-order system message hid older messages.
- New `import` merges a phone export into the archive.
- Messages sent in the same second (an album and its photos, a quick burst) keep their order when they arrive through history.
- New `refetch` asks the phone again about lines archived empty (types an older version couldn't show), fills in what it can and records each type; a running sync does it by itself while WhatsApp is in use on the phone. New empty lines are logged and recorded with their type.
- New `skill install`: the agent skill ships in the binary and is kept current.
- `doctor` reports link, sync, media and empty-line status with what to do about each problem.
- `send`, `backfill`, `refetch` and `import` run inside a running `sync --follow`.
