# sigcli

Signal companion archiver keeping `~/Signal/<account>/main.jsonl`, `metadata.json`, and `files/` in Signal's plaintext export format, updated live by `sigcli sync --follow`. Full spec, commands, and limits: [`../docs/signal.md`](../docs/signal.md).

## License: AGPL-3.0 here, MIT outside

Everything under `sigcli/` is licensed under AGPL-3.0-or-later ([`LICENSE`](LICENSE)); everything outside stays MIT ([`../LICENSE`](../LICENSE)).

`sigcli` links two AGPL libraries:
- [libsignal](https://github.com/signalapp/libsignal) (protocol + backup exporter/validator): AGPL-3.0-only
- [signalmeow](https://github.com/mautrix/signal) (`pkg/signalmeow`, `pkg/libsignalgo`): AGPL-3.0-or-later

Because libsignal is AGPL-3.0-only, compiled `sigcli` binaries are distributed under AGPL-3.0-only. `sigcli/` is a separate Go module so the module boundary is the license boundary: `wacli` and `tgcli` import nothing from here, while `sigcli` imports shared MIT packages via `replace github.com/ferdousbhai/messages-for-omarchy => ../`. Three files here are libsignal copies: `internal/backuppb/backup.proto` (package renamed via `gen-proto.sh`) and two test vectors in `internal/sigjson/testdata/`.

Exact corresponding source for any released binary is the git release tag plus the commits pinned in [`PINS`](PINS).

## Building

Requires cgo and Rust-built `libsignal_ffi.a` (cached outside git in `~/.cache/sigcli/libsignal-<commit>/`). Root `make check` skips `sigcli/`.

Dependencies (Arch): `go git rust cmake clang protobuf base-devel` (Rust >= 1.93.1).

```bash
make libsignal   # ~2.5 min first build, ~2 GB scratch, then cached
make build       # dist/sigcli
make test        # go test -race ./... (offline)
make lint        # gofmt, go vet, go mod tidy -diff, backup.proto pin check
make check       # lint + test + build
make bench       # fold benchmark at 100,000 messages
```

Override Go with `make GO="…" check`. For direct `go` commands, run `eval "$(make -s env)"` first.

## Keeping up with Signal

Signal servers reject outdated clients, so `sigcli` bumps roughly monthly. Both upstream pins live in [`PINS`](PINS) (mautrix/signal commit + its libsignal submodule commit):

```bash
make bump MAUTRIX=<mautrix/signal commit>   # updates PINS, go.mod, libsignal_ffi.a, internal/backuppb
make check
```

Tests fail if `PINS`, `go.mod`, and the linked `libsignal_ffi.a` disagree. When Signal rejects an old client or signalmeow clears keys after an HTTP 422 key-upload error, `sigcli sync` exits with status `4` (systemd does not restart); `sigcli doctor` reports which occurred.
