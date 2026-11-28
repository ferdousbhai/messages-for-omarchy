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
const Revision = 1

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "6447694d78cdf9c2d452c0db7105e787a2af5cfbf3ec8bad31d47a57fedaacd8"
