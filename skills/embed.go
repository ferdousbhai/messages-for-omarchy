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
const Revision = 16

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "ba61937e65c207b3315f3cd9167d793cc287b296702dbe10b6fe9dccfc12e007"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 5

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "9fd61dee7edf2b2bd85976a67b8e097bd92103a4d5705800531280233aed37e4"
