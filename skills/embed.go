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
const Revision = 30

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "00c66e679e9a3787d2c812349da4da9b784ecd088bb864991f21e4018f82b07c"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 19

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "9dd77de968adcb5bf2665950ae5328c9f2e6ed5b864220138991f777469d66e0"
