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
const Revision = 22

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "32f6bf05f17a4368e2645160dd6028d2faa5b96034ff088e0394ad5bdcbd3c91"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 11

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "5fe403b8399fb47d2584552c316c934dd8e825c5e39cbba8853653298aed6017"
