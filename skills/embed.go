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
const Revision = 23

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "56ebaa42322cddab4454854c72f7fc0d5025f6f9d569df076335fabc1629ebb8"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 12

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "533f932e6590d891fdb602aebc92bfc2b9cadd4ecc915f18f9ad7c201dfa8bd2"
