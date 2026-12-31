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
const Revision = 37

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "24f00bd25f8f3741c60a3afda6307452daf8eac3838d046549ae9f1dfabd20a8"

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
const TgcliRevision = 27

// sha256 of SKILL.md + references that TgcliRevision describes.
const tgcliRevisionHash = "05ca1cf4230559ae145c7bb2b5a06daf9aa30b0be6a6be49f5833f6c6669667d"
