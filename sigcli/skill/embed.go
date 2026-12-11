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
const Revision = 13

// sha256 of the SKILL.md that Revision describes.
const revisionHash = "e329a049397e5471fd55db65019caf1ae2b86dc8a89db726a4b59add54c10b1b"
