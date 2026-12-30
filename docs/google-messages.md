# gmsgcli: Google Messages on your Android phone

It pairs with Google Messages on an Android phone as its web page does, and keeps the phone's SMS, MMS and RCS as chat folders, updated live by `gmsgcli sync --follow`. Agents read whole conversations offline. Messages are sent by the phone, from its own number.

New in 0.40.0, where it was called `smscli`. Tested on one Galaxy S25 with SMS; photos, RCS, two SIMs and several phones are built and tested only against a stand-in phone. Install it with the [README's command](../README.md#install). It lives in the nested AGPL-3.0 module [`texts/`](../texts/), which it shares with [`imsgcli`](imessage.md); the rest of the repo is MIT.

The output envelope, exit codes, `GHOST_SOURCES`, `search`, `open`, `draft`, `screener` and `watch` follow [commands.md](commands.md). There is no `edit` and no `archive`: Google Messages offers neither over this link.

## Pair a phone

1. On the phone, open Google Messages, sign in with your Google account (your profile picture) and turn on **Device pairing**.
2. Run `gmsgcli auth --name galaxy`. A Chrome window opens: sign in to the same Google account.
3. Tap the emoji shown in the terminal on the phone.

The history on the phone is saved first, then what comes in. Keep it running with `systemctl --user enable --now gmsgcli-sync`. After ten failed starts in an hour it stays stopped: see `gmsgcli doctor`, then `systemctl --user reset-failed gmsgcli-sync` and start it again.

- **Several phones**: run `auth` once per phone, each with its own `--name`. With several phones on one Google account, `--phone 2` picks the next one.
- **Two SIMs**: one account. A chat goes on from the SIM it is on.
- **A new or reset phone**: `gmsgcli auth --account galaxy` pairs it into the same folder. Old chats stay, and what both phones have is not saved twice.

The pairing holds your Google sign-in, so whoever has the store folder can read and send your texts. It is readable by you alone. `gmsgcli auth logout` ends the pairing and deletes it.

## Coming from smscli 0.40.0

`smscli` became `gmsgcli`. The update replaces the package. Your pairing, chats, drafts and the agent skill move over the first time `gmsgcli` runs, and `~/SMS` becomes `~/Google Messages`:

```bash
systemctl --user stop smscli-sync
gmsgcli doctor
systemctl --user enable --now gmsgcli-sync
```

## Layout

```
~/Google Messages/                       root (--dir, GMSGCLI_DIR)
  .nosync                    empty; tells Omacloud to skip this folder
  galaxy/                    one folder per phone (0700)
    Sam Okafor/
      _chat.txt              [YYYY-MM-DD, HH:MM:SS] Sender: text
      00000012-PHOTO-….jpg   photos and files beside it
    .gmsgcli/                 bookkeeping
      state.json             each chat on the phone: people, unread, RCS
      details/<chat>.json    quotes, reactions, files still to fetch
      index/  chats.json  screener.json  drafts.json  status.json
~/.local/state/gmsgcli/       pairings (--store, GMSGCLI_STORE_DIR)
```

`_chat.txt` is the format `wacli` writes ([folders.md](folders.md)). Your own messages are signed `You`.

A chat's id is the other person's number (`+15550142`), a short code, or the name a sender goes by. A group's is `g<number>`. Files over `GMSGCLI_MAX_FILE_MB` are not fetched.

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

- Google Messages must be the phone's texting app.
- History is what the phone still has.
- Unofficial client; Google can change the protocol. Use at your own risk.
