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
const Revision = 21

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "d8652f2f1992dc1ba72b8eddeee11312f7beb061980f4a9cb805043144c871c1"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 10

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "a9879bca948c81f3e8c126d0bb732fd2b90f54c8774ebbcc0774152928a2e505"
