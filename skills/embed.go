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
const Revision = 33

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "76c85cf2874c7851a21b2e40c79d1bca40e751e117fb743e861f167025678cdb"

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
const TgcliRevision = 22

// sha256 of SKILL.md + references that TgcliRevision describes.
const tgcliRevisionHash = "b7bb4c6bab8936b4e978a89e713602aa9f5a131de0f1f9e9dc92109ffd2521a1"
