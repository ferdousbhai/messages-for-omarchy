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
const Revision = 4

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "22ce52fa5f783487e8e93c77488a0997d8e8695d903d4762c6f7899cbb45bf95"
