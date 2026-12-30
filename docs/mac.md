# On a Mac

`wacli`, `tgcli`, `sigcli` and `smscli` run on a Mac with Apple silicon (macOS 13 or later): the same commands, folders and agent skills as on Linux. Not released yet.

This repo's Messages app, the bar widget and `<tool> open` are for Linux only.

## Install

With the next release:

```bash
curl -fsSLO https://github.com/ferdousbhai/messages-for-omarchy/releases/latest/download/install-macos.sh
bash install-macos.sh          # or name the tools: bash install-macos.sh wacli
```

No `sudo`. The tools go in `~/.local/bin`, a background service for each in `~/Library/LaunchAgents`. Run it again to update. It checks the download against the checksum published with it. The tools are not notarized by Apple.

From a checkout, `bin/build-macos` builds the same archive.

## Link and sync

```bash
wacli auth
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ferdousbhai.wacli-sync.plist
wacli skill install
```

| Do | Command |
|---|---|
| Start | `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ferdousbhai.<tool>-sync.plist` |
| Stop | `launchctl bootout gui/$(id -u)/com.ferdousbhai.<tool>-sync` |
| Restart | `launchctl kickstart -k gui/$(id -u)/com.ferdousbhai.<tool>-sync` |
| Log | `~/Library/Logs/<tool>-sync.log` |

A service starts again when you log in. It stays stopped after the account was unlinked: run `<tool> auth`, then restart it.

## Full history

| Messenger | Where older messages come from |
|---|---|
| WhatsApp | `wacli import`, from the WhatsApp app on the Mac |
| Telegram | Telegram's servers, all of it, on its own |
| Signal | The phone, when you choose **Transfer message history** while linking |
| iMessage and SMS | The Messages app on the Mac, all it has |
| Android texts | The phone, through Google Messages |

### WhatsApp

WhatsApp sends a new device only part of the history. The WhatsApp app on your Mac often has more. With that app installed and linked to the same account:

```bash
launchctl bootout gui/$(id -u)/com.ferdousbhai.wacli-sync   # if it runs
wacli import
```

macOS asks whether your terminal may read another app's data, or wants it under **System Settings > Privacy & Security > Full Disk Access**.

- It adds every chat, with the photos and files the app has. Nothing is saved twice, and the app's data is only read.
- **In chats with disappearing messages, the last 90 days are left out**, as the app doesn't say which ones are set to disappear. The same goes for a chat where `wacli` can't tell yet. It names those chats when it is done. Their recent messages come from WhatsApp itself, and `wacli backfill` asks the phone for more.
- View-once media is never imported.
- It stops if the app is linked to another account.
- The app may have only part of the history too. `wacli backfill --all` asks the phone for the rest.

On Linux, give it the `ChatStorage.sqlite` of an iPhone backup or a Mac, with the `Message` folder beside it for the files: `wacli import ChatStorage.sqlite --account <number>`.

### iMessage and SMS

`smscli` reads what the Mac's Messages app has, and sends through it.

1. Allow `smscli` to read Messages: **System Settings > Privacy & Security > Full Disk Access**. Add your terminal, and `~/.local/bin/smscli` for the service (press ⇧⌘G in the file window to type the path).
2. Run `smscli auth --iphone`. It saves the whole history first.
3. Start the service: `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.ferdousbhai.smscli-sync.plist`

The first message you send has macOS ask whether `smscli` may control Messages.

- **Saved**: iMessage, SMS and RCS, groups, photos and files, reactions, quotes, edits, and what you send from any of your devices. Names come from Contacts.
- **SMS** needs **Text Message Forwarding** for this Mac, on the iPhone under **Settings > Apps > Messages**.
- **Messages kept only in iCloud** are not on the Mac, so they are not saved. Turn on **Messages in iCloud** and leave the app open to have it fetch them.
- **Sending** works for text and files, to people and groups. `smscli` waits until Messages says that the message went out.
- **Not possible**: `react`, `--reply-to`, `mark-read`, `delete-chat`, `report-spam`, and blocking. Do these in Messages.
- **After an update** macOS may ask for Full Disk Access again, as the tools are not signed by Apple. Remove `smscli` from the list and add it again.
- An Android phone is an account of its own: `smscli auth --name galaxy`.
