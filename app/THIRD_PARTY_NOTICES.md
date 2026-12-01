# Third-party notices

The Messages app (`app/`, the `messages` package) is drawn by
[omui](https://github.com/ferdousbhai/omui) (MIT), whose code is compiled into
its binary. omui includes or derives from the two projects below, so the
binary does too.

## Strata

- Project: <https://github.com/lgse/strata>
- Copyright: (c) 2026 LGSE Ltd.
- License: MIT
- Full license: [`licenses/Strata-MIT.txt`](licenses/Strata-MIT.txt)

omui follows Strata's way of theming GTK 4 on an Omarchy desktop, and parts of
it are adapted from Strata's source (omui's own notices list which).

## Lucide

- Project: <https://github.com/lucide-icons/lucide>
- Copyright: Lucide Icons and Contributors; for the icons derived from Feather, Cole Bemis
- License: ISC, and MIT for the icons derived from Feather
- Included: the icons omui bundles, as GTK symbolic icons
- Full license: [`licenses/Lucide-ISC.txt`](licenses/Lucide-ISC.txt)

## Rust crates

The binary is also built from the crates `app/Cargo.lock` names (gtk-rs,
serde, async-channel and what they need), each under MIT, Apache-2.0 or both;
their texts are in their sources.
