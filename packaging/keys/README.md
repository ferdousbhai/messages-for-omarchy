# Keys the build trusts

`bin/arch-run` builds and verifies the packages in a fresh Arch root unpacked
from a tarball it downloads. Before unpacking, `bin/verify-bootstrap` checks
the tarball's detached signature (`<tarball>.sig`, beside it on the mirror)
against the one key pinned here for that architecture, in a keyring made for
the check. No signature, a bad one, or another key: nothing is unpacked.

| File | Signs | Primary key fingerprint | Owner |
| --- | --- | --- | --- |
| `archlinux-release.asc` | `archlinux-bootstrap-x86_64.tar.zst` (x86_64) | `3E80CA1A8B89F69CBA57D98A76A5EF9054449A5C` | Pierre Schmitz <pierre@archlinux.org>, Arch Linux's release engineer |
| `archlinuxarm-build.asc` | `ArchLinuxARM-aarch64-latest.tar.gz` (aarch64) | `68B3537F39A313B3E574D06777193F152BDBE6A6` | Arch Linux ARM Build System <builder@archlinuxarm.org> |

The fingerprints are also written in `bin/arch-run`; `make packaging` fails
when the files, this table and the script disagree.

## Where they came from (2026-11-29)

Each file is a minimal export (`gpg --export-options export-minimal --armor
--export <fingerprint>`) of the key as the distribution's own keyring package
ships it: `archlinux-keyring` 20260909-1 (`/usr/share/pacman/keyrings/archlinux.gpg`)
and `archlinuxarm-keyring` 20240419-2 (`/usr/share/pacman/keyrings/archlinuxarm.gpg`,
the one key in `archlinuxarm-trusted`).

Each fingerprint was then compared with sources independent of that package:

- Arch Linux: the fingerprint printed on <https://archlinux.org/download/>
  ("PGP fingerprint"); the key Arch's own Web Key Directory returns for
  `pierre@archlinux.org`; the key <https://keys.openpgp.org> returns for the
  fingerprint.
- Arch Linux ARM: the build system key's fingerprint printed on
  <https://archlinuxarm.org/about/package-signing>; the key
  <https://keyserver.ubuntu.com> returns for the fingerprint.

And both were used: the current tarball of each architecture verified with
its file here.

## When a check starts failing

A project that changes its release key says so on the pages above. Replace
the file from the new keyring package, check the fingerprint against two of
those sources again, and update the table, `bin/arch-run` and the date here
in one commit.
