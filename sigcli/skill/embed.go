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
const Revision = 12

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "0f7c74db254c0a3316beef3d68caed1f4568b62cb7d711f69b02c08e3999ede6"
