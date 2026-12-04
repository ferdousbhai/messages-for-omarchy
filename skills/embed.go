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
const Revision = 20

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "4ddc00cbe44ce016ccef9e6094fc0c2c39c21f213c7d7c05ae8d1298fe6bd0d9"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 9

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "4e7f76b495c1878a3e2b47208bb7d5cb9bc29bb2a13c583c23c516871db316c7"
