// Package skill holds the agent skill that ships with imsgcli.
package skill

import (
	_ "embed"

	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
)

var (
	//go:embed SKILL.md
	content []byte
	//go:embed references/writing-and-limits.md
	writingAndLimits []byte
)

// Skill is SKILL.md with its references, as `imsgcli skill install` installs
// it. Bump Revision with every change to either (a test checks): an installed
// skill is refreshed only by a higher one, so an older imsgcli never
// downgrades it.
var Skill = skill.Skill{
	Content:    content,
	References: map[string][]byte{"writing-and-limits.md": writingAndLimits},
	Revision:   2,
}

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "ec51c318db32e405e95b66ce3a0de5de396462b65b8765d0a699b1bb1e8eb73f"
