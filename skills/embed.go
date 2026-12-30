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
const Revision = 36

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "51ce26e051345af133b90f5ceb4f3a9c72467cf9aec0e469aebab800526f177d"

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
const TgcliRevision = 26

// sha256 of SKILL.md + references that TgcliRevision describes.
const tgcliRevisionHash = "c9441542c2437b710a12ea53026e9b55865b5419934ad1403e6fb3399990ca6f"
