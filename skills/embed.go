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
const Revision = 29

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "5f609778cad15f6de2a6da9f9afb4a42de89e21d1a1fbe6e78c2dc17d3d74665"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 18

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "106bb8553612c32c946ed02007e5a436170f9694e67eebb185a6efe5bf3d2d31"
