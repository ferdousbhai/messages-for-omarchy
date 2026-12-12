# Keys the build trusts

`bin/arch-run` builds and verifies packages in a fresh Arch root tarball. Before unpacking, `bin/verify-bootstrap` checks `<tarball>.sig` against the single pinned key here for that architecture in an isolated keyring; any missing, invalid, or mismatched signature aborts before extraction.

| File | Signs | Primary key fingerprint | Owner |
| --- | --- | --- | --- |
| `archlinux-release.asc` | `archlinux-bootstrap-x86_64.tar.zst` (x86_64) | `3E80CA1A8B89F69CBA57D98A76A5EF9054449A5C` | Pierre Schmitz <pierre@archlinux.org>, Arch Linux release engineer |
| `archlinuxarm-build.asc` | `ArchLinuxARM-aarch64-latest.tar.gz` (aarch64) | `68B3537F39A313B3E574D06777193F152BDBE6A6` | Arch Linux ARM Build System <builder@archlinuxarm.org> |

`bin/arch-run` embeds the same fingerprints; `make packaging` fails if the key files, this table, and `bin/arch-run` diverge.

## Provenance (2026-11-29)

Minimal exports (`gpg --export-options export-minimal --armor --export <fingerprint>`) from `archlinux-keyring` 20260909-1 (`/usr/share/pacman/keyrings/archlinux.gpg`) and `archlinuxarm-keyring` 20240419-2 (`/usr/share/pacman/keyrings/archlinuxarm.gpg`), cross-checked against independent sources and verified against live tarballs:

- Arch Linux: <https://archlinux.org/download/>, Arch WKD for `pierre@archlinux.org`, and <https://keys.openpgp.org>.
- Arch Linux ARM: <https://archlinuxarm.org/about/package-signing> and <https://keyserver.ubuntu.com>.

## Rotating a key

When a distribution announces a new release key on the pages above, export the new key from its keyring package, cross-check the fingerprint against at least two independent sources, and update the `.asc` file, this table, the date, and `bin/arch-run` in one commit.
