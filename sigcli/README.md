# sigcli

Keeps a Signal account's messages as a folder in the format of Signal's own
plaintext export (`~/Signal/<account>/main.jsonl`, `metadata.json`,
`files/`), kept current by `sigcli sync --follow`. It is the Signal sibling of
`wacli` and `tgcli` in this repository. What it does, every command and its
limits: [`../docs/signal.md`](../docs/signal.md).

## License: this directory is AGPL, the rest of the repository is MIT

Everything under `sigcli/` is licensed under the GNU Affero General Public
License, version 3 or (at your option) any later version: see
[`LICENSE`](LICENSE) in this directory. Everything outside it stays under the
repository's MIT license ([`../LICENSE`](../LICENSE)).

Why: sigcli links two libraries that are AGPL themselves, and a program that
links them has to be offered under the AGPL too:

- [libsignal](https://github.com/signalapp/libsignal) (Signal's protocol
  library and its backup exporter and validator), AGPL-3.0-only;
- [signalmeow](https://github.com/mautrix/signal) (`pkg/signalmeow` and
  `pkg/libsignalgo` of mautrix-signal, the Go Signal client), AGPL-3.0-or-later.

Because libsignal is "version 3 only", a built `sigcli` binary, which
contains it, is distributed under AGPL version 3. The source in this
directory is sigcli's own and is offered under version 3 or later.

The directory is its own Go module, so the module boundary is the license
boundary: `wacli` and `tgcli` neither import nor link anything from here.
sigcli does compile in the repository's shared MIT packages (`../internal/…`),
which the MIT license allows. Three files here are copies of libsignal's:
`internal/backuppb/backup.proto` (with its proto package renamed, see
`gen-proto.sh`) and the two test vectors in `internal/sigjson/testdata/`.

The exact source of a released binary is this repository at the release's tag
together with the libsignal and mautrix-signal commits named in
[`PINS`](PINS).

## Building

sigcli needs cgo and libsignal's static library, `libsignal_ffi.a`, which is
built from Rust source once and kept outside git
(`~/.cache/sigcli/libsignal-<commit>/`). The root `make check` never builds
this directory and needs no Rust.

Needs: Go, git, Rust (cargo; 1.93.1 or newer), cmake, clang, protoc
(`protobuf`), gcc/g++, make. On Arch: `go git rust cmake clang protobuf
base-devel`.

```
make libsignal   # about 2.5 minutes the first time, 2 GB of scratch space; then cached
make build       # dist/sigcli
make test        # go test -race ./..., all offline
make lint        # gofmt, go vet, go mod tidy -diff, backup.proto is the pinned one
make check       # lint + test + build
make bench       # the fold at 100,000 messages
```

Where `go` is not the Go to use: `make GO="mise x go@1.27.1 -- go" check`.
To run `go` yourself here: `eval "$(make -s env)"` first.

The shared packages come from this checkout, not from a published module:
`go.mod` has `replace github.com/ferdousbhai/messages-for-omarchy => ../`. A
package build from a tagged commit therefore needs the whole repository's
tree (which a tag's source archive is) and no network for the root module;
the other modules are pinned in `go.sum` and fetched by `go mod download`.

## Keeping up with Signal

Signal's servers stop serving clients that fall too far behind. The versions
sigcli is built against are in one place, [`PINS`](PINS): the mautrix/signal
commit (signalmeow) and the libsignal commit that commit pins. To move both:

```
make bump MAUTRIX=<mautrix/signal commit>   # PINS, go.mod, libsignal_ffi.a, internal/backuppb
make check
```

A test fails when `PINS`, `go.mod` and the linked library disagree. Expect to
do this about monthly; an outdated sigcli says so in `sigcli doctor` and its
service stops with exit status 4 instead of restarting. Status 4 means
stopped for good: either too old (update) or the device's keys were cleared
(link again); `sigcli doctor` says which.
