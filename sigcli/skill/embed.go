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
const Revision = 10

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "37d95402c1b216daa53dc1083b1c308814878f1fc21184a9a91f6a64fcb3d13b"
