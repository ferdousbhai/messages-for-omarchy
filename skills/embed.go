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
const Revision = 25

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "2b99114768805ecf53eabc63c3fd5fc8ec7caeda198f0ef8aa61c32a332c058e"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 14

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "c895dfdfe5b57d1f0a3bf39d8d3cf77a6a654fe952c96b25d07b3d2405d56d56"
