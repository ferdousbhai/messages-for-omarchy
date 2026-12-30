// Package skill holds the agent skill that ships with smscli.
package skill

import _ "embed"

// Content is SKILL.md, installed by `smscli skill install`.
//
//go:embed SKILL.md
var Content []byte

//go:embed references/writing-and-limits.md
var writingAndLimits []byte

// References holds on-demand reference files installed under references/.
var References = map[string][]byte{
	"writing-and-limits.md": writingAndLimits,
}

// Revision numbers the skill's content. An installed skill is refreshed
// only by a smscli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md or references/ (a test checks).
const Revision = 3

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "ebe23a9c4215ecad75a62db6e1398c6875bfb58906438bd7b0e50917e5d238da"
