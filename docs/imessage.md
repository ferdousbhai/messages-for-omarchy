# imsgcli: iMessage

It keeps an iPhone's messages (iMessage, and the SMS and RCS in the same app) as chat folders, in the format of the other tools. Agents read whole conversations offline, search, draft and send.

Not released yet. Built and tested against a stand-in phone and a made-up Mac only: not yet tried with a real one.

**On a Mac** the Messages app has everything: see [mac.md](mac.md#imessage). The Linux part below is not needed there.

An Android phone's texts are [`gmsgcli`](google-messages.md)'s. The output envelope, exit codes, `GHOST_SOURCES`, `search`, `open`, `draft`, `screener` and `watch` follow [commands.md](commands.md). The code is in the nested AGPL-3.0 module [`texts/`](../texts/).

## On Linux

There are two halves, saved into one folder. Use either alone, or both.

| | What it has | What it lacks |
|---|---|---|
| **Backup** (`imsgcli import`) | Every message on the phone: iMessage, SMS, RCS, groups, photos, files, reactions, quotes, names | Anything newer than the backup |
| **Bluetooth** (`imsgcli auth`) | New messages as they come, and sending. The phone picks iMessage or SMS | Photos, files, reactions, which group a message is from, and what you send from the phone |

The next import fills in what Bluetooth left out. Nothing is saved twice.

### History, over the cable

Needs `libimobiledevice` and `sqlite`.

1. `systemctl --user stop imsgcli-sync` if it runs.
2. Plug the iPhone in, unlock it and run `imsgcli import`. Tap **Trust** and enter the passcode when the phone asks.

An iPhone only makes a backup of everything, so this takes as much room as the phone is full. The backup is deleted once it was read. `--keep` leaves it, and the next import is quicker. `imsgcli import <folder>` reads a backup you already have and leaves it alone. An encrypted backup's password is asked for, or taken from `IMSGCLI_BACKUP_PASSWORD`. Messages kept only in iCloud are not in a backup.

### Live, over Bluetooth

Needs `bluez-obex`.

1. Pair the iPhone with this computer in the Bluetooth menu.
2. Run `imsgcli auth`.
3. On the iPhone: Settings → Bluetooth → ⓘ beside this computer → turn on **Show Notifications**.
4. `systemctl --user enable --now imsgcli-sync`

After ten failed starts in an hour the service stays stopped: see `imsgcli doctor`, then `systemctl --user reset-failed imsgcli-sync` and start it again.

If the phone does not show that switch, it takes this computer for something without a use for messages. Have it say it is a hands-free set: put `Class = 0x240408` under `[General]` in `/etc/bluetooth/main.conf`, run `sudo systemctl restart bluetooth`, then forget the computer on the phone and pair again.

- **The phone has to be near**, and it serves one computer at a time. Messages from while it was away are read when it is back, as far as the phone still lists them.
- **A group message** shows in its sender's own chat until the next import moves it to the group. **An answer there goes to that person alone**, not to the group. Groups can't be written to.
- **Not possible**: sending files, `react`, `--reply-to`, `delete-chat`, `report-spam`, and blocking. Do these on the phone.
- `history_complete` is true only for chats an import has read.

## Layout

`~/iMessage/<iphone>/<chat>/_chat.txt` with photos and files beside it (`--dir`, `IMSGCLI_DIR`), bookkeeping in `~/iMessage/<iphone>/.imsgcli/`, connections in `~/.local/state/imsgcli/` (`--store`, `IMSGCLI_STORE_DIR`). `_chat.txt` is the format `wacli` writes ([folders.md](folders.md)). Your own messages are signed `You`.

A chat's id is the other person's number (`+15550142`) or address, a short code, or a group's own id. Files over `IMSGCLI_MAX_FILE_MB` are not fetched.

- **Several iPhones**: run `auth` once per phone, each with its own `--name`.
- **A single message deleted on the phone** stays here. One its sender took back is marked deleted.

## Thanks

The iPhone part builds on what these projects found out: [Tether](https://github.com/zackb/tether), [blue](https://github.com/maxberggren/blue), [omatext](https://github.com/NostraJames/omatext) and [bluez-message](https://github.com/morganorix/bluez-message) for Bluetooth, [iphone_backup_decrypt](https://github.com/jsharkey13/iphone_backup_decrypt) and [ios](https://github.com/dunhamsteve/ios) for backups. No code of theirs is in it.
