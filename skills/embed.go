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
const Revision = 17

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "ea5a2960ac855ae2333317eda877c45d50c2b21c434175b02372c5638129a01b"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 6

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "69c3b84759f155d709791be42ab444b963a3993a8f29f11e505476446f376200"
