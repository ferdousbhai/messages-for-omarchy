// Package skills holds the agent skills that ship with the tools.
package skills

import _ "embed"

// Wacli is skills/wacli/SKILL.md, installed by `wacli skill install`.
//
//go:embed wacli/SKILL.md
var Wacli []byte

//go:embed wacli/references/writing-and-limits.md
var wacliWritingAndLimits []byte

// WacliReferences holds on-demand reference files installed under references/.
var WacliReferences = map[string][]byte{
	"writing-and-limits.md": wacliWritingAndLimits,
}

// Revision numbers the skill's content. An installed skill is refreshed
// only by a wacli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md or references/ (a test checks).
const Revision = 34

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "eeb918082fcf45dfbaf31345f5c6f4ae1a376b59e5de2c8cda39c40ab1a87b9d"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

//go:embed tgcli/references/writing-and-limits.md
var tgcliWritingAndLimits []byte

// TgcliReferences holds on-demand reference files installed under references/.
var TgcliReferences = map[string][]byte{
	"writing-and-limits.md": tgcliWritingAndLimits,
}

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md or references/ (a test checks).
const TgcliRevision = 23

// sha256 of SKILL.md + references that TgcliRevision describes.
const tgcliRevisionHash = "9ac4d290ffbf5ebb4705237a5195bc3a4678593cb45fb215c12c914571dad636"
