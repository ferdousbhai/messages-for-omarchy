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
const Revision = 15

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "5986dff20cf3f7ac9999ba6760cd7889e5ebe80609cdbf4e5bb78d46ee8eb04c"
