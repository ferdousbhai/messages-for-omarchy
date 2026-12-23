// Package skill holds the agent skill that ships with sigcli.
package skill

import _ "embed"

// Content is SKILL.md, installed by `sigcli skill install`.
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
// only by a sigcli carrying a higher revision, so an older binary never
// downgrades it. Bump it with every change to SKILL.md or references/ (a test checks).
const Revision = 19

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "ec71526852a4f4b8c3fcb6d91300ee732956b6c456634a9531ee71d8ab42f734"
