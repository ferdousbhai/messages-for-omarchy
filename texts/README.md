# gmsgcli and imsgcli

- `gmsgcli` keeps the texts (SMS, MMS and RCS) of an Android phone's Google Messages in `~/Google Messages/<account>/<chat>/_chat.txt`, live, and sends from the phone: [`../docs/google-messages.md`](../docs/google-messages.md).
- `imsgcli` keeps an iPhone's messages, iMessage among them, in `~/iMessage/<account>/<chat>/_chat.txt`: [`../docs/imessage.md`](../docs/imessage.md).

They share their code. `internal/tool` says which of the two runs.

## License: AGPL-3.0 here, MIT outside

Everything under `texts/` is AGPL-3.0-or-later ([`LICENSE`](LICENSE)), because it links `libgm` from [mautrix/gmessages](https://github.com/mautrix/gmessages) (AGPL-3.0-or-later), which speaks Google Messages' web protocol. It is a Go module of its own, so the module boundary is the license boundary: the MIT code outside imports nothing from here, and `texts` imports the shared packages via `replace github.com/ferdousbhai/messages-for-omarchy => ../`.

## Building

Pure Go, no cgo (the race detector in `make test` needs it).

```bash
make build   # dist/gmsgcli and dist/imsgcli
make test    # offline, against made-up phones
make check   # lint + test + build
```
