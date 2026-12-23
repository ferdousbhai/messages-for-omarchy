package main

import (
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/skills"
)

// agentSkill is the skill embedded in this build (see internal/skill).
var agentSkill = skill.Skill{Tool: "wacli", Content: skills.Wacli, References: skills.WacliReferences, Revision: skills.Revision}
