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
const Revision = 28

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "f8ac0077b41492081124e465f0c801204eec6dfb28a4de4ba3a6eaa26817d433"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 17

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "059576883d930c0c976f5145a2d9d9a7f2d9c908a84a4dd7ff2d39b198a7f0c1"
