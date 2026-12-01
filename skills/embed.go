// Package skills holds the agent skills that ship with the tools.
package skills

import _ "embed"

// Wacli is skills/wacli/SKILL.md, installed by `wacli skill install`.
//
//go:embed wacli/SKILL.md
var Wacli []byte

// Revision numbers the skill's content. An installed skill is refreshed
// only by a wacli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md (a test checks).
const Revision = 18

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "29519d467d8b17f7ffbfa7e3624d4d3a9c991f02202d0d38de4a68c3fe5c25a7"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 7

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "59d10ba1a90640d47d3d1db24421db5bb7169d7381ebc56255eb00d26f9e4f12"
