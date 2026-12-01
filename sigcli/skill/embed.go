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
const Revision = 5

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "fbb432376f71c136038366c34298947d9246e1c85af707780ddf74b60fb4ba41"
