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
const Revision = 19

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "2282ae34e51454ecb533dc27121d857fc977ac26d8df36a9b224e8cd5a9f978f"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 8

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "336d803287560efb014580b00e71760aefcbd5775bc0ca275939c52cf522977f"
