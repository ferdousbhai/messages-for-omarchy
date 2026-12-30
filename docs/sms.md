# smscli: the texts on your phone

For an Android phone and an iPhone, in one folder format. The iPhone part is [below](#iphone).

On Android it pairs with Google Messages on an Android phone as its web page does, and keeps the phone's SMS, MMS and RCS as chat folders, updated live by `smscli sync --follow`. Agents read whole conversations offline. Messages are sent by the phone, from its own number.

New in 0.40.0. Tested on one Galaxy S25 with SMS; photos, RCS, two SIMs and several phones are built and tested only against a stand-in phone. Install it with the [README's command](../README.md#install). It lives in the nested AGPL-3.0 module [`smscli/`](../smscli/); the rest of the repo is MIT.

The output envelope, exit codes, `GHOST_SOURCES`, `search`, `open`, `draft`, `screener` and `watch` follow [commands.md](commands.md). There is no `edit` and no `archive`: Google Messages offers neither over this link.

## Pair an Android phone

1. On the phone, open Google Messages, sign in with your Google account (your profile picture) and turn on **Device pairing**.
2. Run `smscli auth --name galaxy`. A Chrome window opens: sign in to the same Google account.
3. Tap the emoji shown in the terminal on the phone.

The history on the phone is saved first, then what comes in. Keep it running with `systemctl --user enable --now smscli-sync`. After ten failed starts in an hour it stays stopped: see `smscli doctor`, then `systemctl --user reset-failed smscli-sync` and start it again.

- **Several phones**: run `auth` once per phone, each with its own `--name`. With several phones on one Google account, `--phone 2` picks the next one.
- **Two SIMs**: one account. A chat goes on from the SIM it is on.
- **A new or reset phone**: `smscli auth --account galaxy` pairs it into the same folder. Old chats stay, and what both phones have is not saved twice.

The pairing holds your Google sign-in, so whoever has the store folder can read and send your texts. It is readable by you alone. `smscli auth logout` ends the pairing and deletes it.

## iPhone

Not released yet. Built and tested against a stand-in phone only: not yet tried with a real iPhone.

**On a Mac** the Messages app has everything, so neither half below is needed: see [mac.md](mac.md#imessage-and-sms).

On Linux there are two halves, saved into one folder. Use either alone, or both.

| | What it has | What it lacks |
|---|---|---|
| **Backup** (`smscli import`) | Every message on the phone: iMessage, SMS, RCS, groups, photos, files, reactions, quotes, names | Anything newer than the backup |
| **Bluetooth** (`smscli auth --iphone`) | New messages as they come, and sending. The phone picks iMessage or SMS | Photos, files, reactions, which group a message is from, and what you send from the phone |

The next import fills in what Bluetooth left out. Nothing is saved twice.

**History, over the cable.** Needs `libimobiledevice` and `sqlite`.

1. `systemctl --user stop smscli-sync` if it runs.
2. Plug the iPhone in, unlock it and run `smscli import`. Tap **Trust** and enter the passcode when the phone asks.

An iPhone only makes a backup of everything, so this takes as much room as the phone is full. The backup is deleted once it was read. `--keep` leaves it, and the next import is quicker. `smscli import <folder>` reads a backup you already have and leaves it alone. An encrypted backup's password is asked for, or taken from `SMSCLI_BACKUP_PASSWORD`. Messages kept only in iCloud are not in a backup.

**Live, over Bluetooth.** Needs `bluez-obex`.

1. Pair the iPhone with this computer in the Bluetooth menu.
2. Run `smscli auth --iphone`.
3. On the iPhone: Settings → Bluetooth → ⓘ beside this computer → turn on **Show Notifications**.
4. `systemctl --user enable --now smscli-sync`

If the phone does not show that switch, it takes this computer for something without a use for messages. Have it say it is a hands-free set: put `Class = 0x240408` under `[General]` in `/etc/bluetooth/main.conf`, run `sudo systemctl restart bluetooth`, then forget the computer on the phone and pair again.

- **The phone has to be near**, and it serves one computer at a time. Messages from while it was away are read when it is back, as far as the phone still lists them.
- **A group message** shows in its sender's own chat until the next import moves it to the group. **An answer there goes to that person alone**, not to the group. Groups can't be written to.
- **Not possible**: sending files, `react`, `--reply-to`, `delete-chat`, `report-spam`, and blocking. Do these on the phone.
- `history_complete` is true only for chats an import has read.

## Layout

```
~/SMS/                       root (--dir, SMSCLI_DIR)
  .nosync                    empty; tells Omacloud to skip this folder
  galaxy/                    one folder per phone (0700)
    Sam Okafor/
      _chat.txt              [YYYY-MM-DD, HH:MM:SS] Sender: text
      00000012-PHOTO-….jpg   photos and files beside it
    .smscli/                 bookkeeping
      state.json             each chat on the phone: people, unread, RCS
      details/<chat>.json    quotes, reactions, files still to fetch
      index/  chats.json  screener.json  drafts.json  status.json
~/.local/state/smscli/       pairings (--store, SMSCLI_STORE_DIR)
```

`_chat.txt` is the format `wacli` writes ([folders.md](folders.md)). Your own messages are signed `You`.

A chat's id is the other person's number (`+15550142`), a short code, or the name a sender goes by. A group's is `g<number>`. Files over `SMSCLI_MAX_FILE_MB` are not fetched.

## What differs from the other tools

- **Reactions and quotes are RCS only.** On a plain text the phone would send a reaction as a message of its own, so `react` and `--reply-to` refuse it. `chats --json` says `rcs` per chat.
- **Some senders can't be answered** (`read_only`): banks and services that send under a name.
- **New numbers**: `send` and `draft create` take any number with its country code.
- **The phone must be on and online.** If it takes a message and never says it went out, `send` fails with code `sent`. Look at the chat before sending again.
- **Deleting**: a chat deleted on the phone is deleted here. A single message deleted on the phone stays here. A message its sender took back is marked deleted.
- **`delete-chat`** deletes on the phone too, leaving an RCS group first. **`report-spam`** tells Google, blocks the number, then deletes the chat.
- **Spam**: chats in the phone's spam or blocked folder are not saved.
- **One web session at a time**: opening messages.google.com with the same phone takes the connection over until the sync reconnects. Nothing is lost.

## Limits

- On Android, Google Messages must be the phone's texting app.
- History is what the phone still has.
- Unofficial client; Google can change the protocol. Use at your own risk.

## Thanks

The iPhone part builds on what these projects found out: [Tether](https://github.com/zackb/tether), [blue](https://github.com/maxberggren/blue), [omatext](https://github.com/NostraJames/omatext) and [bluez-message](https://github.com/morganorix/bluez-message) for Bluetooth, [iphone_backup_decrypt](https://github.com/jsharkey13/iphone_backup_decrypt) and [ios](https://github.com/dunhamsteve/ios) for backups. No code of theirs is in it.
