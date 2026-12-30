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
	Revision:   1,
}

// sha256 of SKILL.md + references that Revision describes.
const revisionHash = "9140ba73c3bd03c3c059bd309e584b93f3662f4c3dc107ed6e3a4e7697ca2e36"
