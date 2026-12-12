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
const Revision = 27

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "0268a25dd80b16849f7aec8ca8afb2cddade3c2a9330dfcbc0056a04b88db648"

// Tgcli is skills/tgcli/SKILL.md, installed by `tgcli skill install`.
//
//go:embed tgcli/SKILL.md
var Tgcli []byte

// TgcliRevision numbers tgcli's skill as Revision does wacli's. Bump it
// with every change to its SKILL.md (a test checks).
const TgcliRevision = 16

// sha256 of the SKILL.md that TgcliRevision describes.
const tgcliRevisionHash = "bcff7b4bdcd294ef33b1b20c39cd3a84e5e703ffe77a516ddb7e28574faf1a82"
