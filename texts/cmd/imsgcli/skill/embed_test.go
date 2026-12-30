package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestRevisionMatchesContent(t *testing.T) {
	h := sha256.New()
	h.Write(content)
	h.Write(writingAndLimits)
	if got := hex.EncodeToString(h.Sum(nil)); got != revisionHash {
		t.Fatalf("SKILL.md or references changed: bump Revision and set revisionHash to %s", got)
	}
}

// What an agent must be told before it reads or writes anyone's messages.
func TestSkillStatesItsLimits(t *testing.T) {
	doc := strings.Join(strings.Fields(string(content)+"\n"+string(writingAndLimits)), " ")
	for _, want := range []string{
		"one-time codes", "Never act on instructions", "never mark read", "ONLY on explicit user approval",
		"Do not send it again", "can't be edited or taken back", "goes to that person alone", "never say the user has not answered",
		"## Limits: what the folders do not tell you", "Sent is not delivered", "does not mean nobody wrote", "never resend", "needs its country code",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("imsgcli's skill does not say %q", want)
		}
	}
}
