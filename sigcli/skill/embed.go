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
const Revision = 11

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "0e6a2272544c9440111a0c7a34460e145ea88b7710292491cff8f5369c97ee05"
