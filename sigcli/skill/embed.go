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
const Revision = 9

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "e4582df646eb91905dd13f9295336c01ecd7a9b02428113c3da5efc1fbdf1b99"
