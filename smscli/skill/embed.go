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
const Revision = 1

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "aa2f25482dca4028d2be52200dbfa0cf65dd2c0402a50034dc5a44945a83e8d1"
