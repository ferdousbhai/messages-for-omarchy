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
const Revision = 17

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "d6be578c739c6b0494c10489c2dc8b24a5b11dc363c4b8cd6e81d377c95b82d8"
