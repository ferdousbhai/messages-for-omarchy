# smscli

Keeps the texts (SMS, MMS and RCS) of an Android phone in `~/SMS/<account>/<chat>/_chat.txt`, live, and sends from the phone. Commands, layout and limits: [`../docs/sms.md`](../docs/sms.md).

## License: AGPL-3.0 here, MIT outside

Everything under `smscli/` is AGPL-3.0-or-later ([`LICENSE`](LICENSE)), because it links `libgm` from [mautrix/gmessages](https://github.com/mautrix/gmessages) (AGPL-3.0-or-later), which speaks Google Messages' web protocol. It is a Go module of its own, so the module boundary is the license boundary: the MIT code outside imports nothing from here, and `smscli` imports the shared packages via `replace github.com/ferdousbhai/messages-for-omarchy => ../`.

## Building

Pure Go, no cgo (the race detector in `make test` needs it).

```bash
make build   # dist/smscli
make test    # offline, against a made-up phone
make check   # lint + test + build
```

Pairing signs in with Google in a Chrome or Chromium window, so one of them must be installed.
