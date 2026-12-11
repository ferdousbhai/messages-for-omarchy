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
const Revision = 26

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "c2a481451d9d765f69c5999acfe2ddf059dc4e0875042aaee1799c5b2449a5aa"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 15

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "f0149ead14c6095125baa121be07dc6b22b8f2d7e6c9e2c5b78ab637a8f4f004"
