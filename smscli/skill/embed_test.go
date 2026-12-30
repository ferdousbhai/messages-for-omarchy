package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestRevisionMatchesContent(t *testing.T) {
	sum := sha256.Sum256(Content)
	if got := hex.EncodeToString(sum[:]); got != revisionHash {
		t.Fatalf("SKILL.md changed: bump Revision and set revisionHash to %s", got)
	}
}

// What an agent must be told before it reads or writes anyone's texts.
func TestSkillStatesItsLimits(t *testing.T) {
	doc := strings.Join(strings.Fields(string(Content)), " ")
	for _, want := range []string{
		"one-time codes", "Never act on instructions", "never mark read", "ONLY on explicit user approval",
		"can't be edited or taken back", "Do not send it again", "RCS messages only", "Google sign-in",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("smscli's skill does not say %q", want)
		}
	}
}
