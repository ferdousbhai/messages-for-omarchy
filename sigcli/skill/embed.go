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
const Revision = 2

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "740a905b575a0a3b6b565aa4a1c0468c8af44f9c899ed552c7925a06ec737663"
