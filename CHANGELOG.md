# Changelog

## Unreleased

- GitHub notifications in the Messages app: a **GitHub** entry in the sidebar lists the notifications you take part in (a mention, a review asked of you, your own issues and pull requests, ones you are assigned or wrote in), apart from the chats and outside the bar's count. One shows its newest comment; **Open on GitHub** (`o`) opens its page and `e` marks it done. It comes from `ghcli`, a new command in the `messages` package that asks GitHub through the `gh` command with its sign-in (`gh auth login`; package `github-cli`), with the other tools' `chats`, `messages`, `mark-read`, `archive`, `watch` and `doctor`. It writes no comment. See docs/github.md.
- Drafts: `<tool> draft create --to <chat> --message <text>` (or `--file`, with `--caption`) writes a message for a saved chat without sending it, one a chat; `draft list`, `draft show <id>`, `draft edit <id>`, `draft send <id>` and `draft delete <id>...` read, change, send and drop it (all three tools; the bundled skills now draft by default and send when asked). A tgcli draft of text is the chat's own draft on Telegram, so the phone shows it and what is drafted on the phone shows here; wacli's and sigcli's are on this computer alone. The Messages app shows a chat's draft in its message box, with **Discard**, and sends it as it reads. `draft send` sends at most once: a draft that could not be sent is still a draft; one whose message went out and could not be saved afterwards is not (the failure's code is `sent`), and tgcli sends a Telegram draft only if it is still what Telegram has, so one rewritten or sent on the phone meanwhile does not go out as it was.
- `wacli open <id>`, `tgcli open <id>` and `sigcli open <id>` show a chat in the Messages app's window, starting the app or bringing its window forward: `<account folder>/<chat id>` for a chat (and its draft, which is in its message box), `<account folder>/<chat id>#<message id>` for a search hit, which opens the chat at that message. These are the ids the tools say to Ghost for the cards under an answer, so a click on a card opens what it shows. Without the app the command fails and says so.
- `wacli archive --chat …` and `wacli unarchive --chat …` move a chat into WhatsApp's archive or out of it, on the phone and every other device, as archiving it there does; `tgcli archive` and `tgcli unarchive` do the same on Telegram. Nobody in the chat is told, and an archived chat stops counting on the bar. sigcli has neither: Signal keeps a chat's archived state in its storage service, which the library sigcli uses can read and not write.
- `<tool> chats --json` gains `archived` (the chat is in the messenger's archive; all three tools). The Messages app leaves archived chats out of the Inbox and of a messenger's list, as a phone does: a search finds them, and "archived chats…" under the title lists them with **Unarchive**. `e` archives the open chat (WhatsApp and Telegram; the toast that follows undoes it).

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
