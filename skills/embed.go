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
const Revision = 24

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "45a1a66cde380beb84f9852c482c630b0543d29cb81b3c7363dc7bbb1cf73e2d"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 13

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "6045c07c259aa0dbdc4038ccce989c1bd076aa21d05d1a2500896f14ef737214"
