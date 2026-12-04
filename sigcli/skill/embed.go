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
const Revision = 8

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "8af4eb0e583aff29436f3646d9107eca976f647bf29b7badec9376eb8d05b660"
