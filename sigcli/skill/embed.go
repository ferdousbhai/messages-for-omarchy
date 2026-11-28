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
const Revision = 3

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "044bc2b76e213a389fb25c176b7085bae83d54facac9434ec96790d19aa0fa08"
