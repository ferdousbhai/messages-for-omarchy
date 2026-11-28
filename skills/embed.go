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
const Revision = 10

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "1519502b082dc80e91bb1f99c5cb842292f8c4a44dbf8db09395fbeb20bc1248"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 1

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "c5de2c6bc585be2b7cbd2981e0ac84a75f089f75177c829c34bc1b09a071231a"
