// Package skill holds the agent skill that ships with gmsgcli.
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

// Skill is SKILL.md with its references, as `gmsgcli skill install` installs
// it. Bump Revision with every change to either (a test checks): an installed
// skill is refreshed only by a higher one, so an older gmsgcli never
// downgrades it.
var Skill = skill.Skill{
	Content:    content,
	References: map[string][]byte{"writing-and-limits.md": writingAndLimits},
	Revision:   1,
}

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "d08ea0f5d93087033d1f16dee472d0a778f815f086d6fe9ddc29d752512d2eb0"
