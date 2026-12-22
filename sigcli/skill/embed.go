// Package skill holds the agent skill that ships with sigcli.
package skill

import _ "embed"

// Content is SKILL.md, installed by `sigcli skill install`.
//
//go:embed SKILL.md
var Content []byte

// Revision numbers the skill's content. An installed skill is refreshed
// only by a sigcli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md (a test checks).
const Revision = 16

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "4a9a12b826b25f6e54ada9a627ea19336b82ce3fa4f9593be9190fdbb3642e4c"
