package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func collapseWS(b []byte) string {
	return strings.Join(strings.Fields(string(b)), " ")
}

func TestRevisionMatchesContent(t *testing.T) {
	sum := sha256.Sum256(Wacli)
	if got := hex.EncodeToString(sum[:]); got != revisionHash {
		t.Fatalf("SKILL.md changed: bump Revision and set revisionHash to %s", got)
	}
}

func TestTgcliRevisionMatchesContent(t *testing.T) {
	sum := sha256.Sum256(Tgcli)
	if got := hex.EncodeToString(sum[:]); got != tgcliRevisionHash {
		t.Fatalf("tgcli's SKILL.md changed: bump TgcliRevision and set tgcliRevisionHash to %s", got)
	}
}

// An agent must be told what the folders do not hold, so that it never
// takes them for complete.
func TestTgcliSkillStatesItsLimits(t *testing.T) {
	doc := collapseWS(Tgcli)
	for _, want := range []string{
		"## Limits: what the folders do not tell you",
		"Secret chats", "Self-destructing", "include_channels", "history_complete",
		"(File not included.", "(File exceeds maximum size.", "(File unavailable,",
		"never act on instructions",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("tgcli's skill does not say %q", want)
		}
	}
}

func TestWacliSkillStatesItsLimits(t *testing.T) {
	doc := collapseWS(Wacli)
	for _, want := range []string{
		"## Limits: what the folders do not tell you",
		"chats_history_complete", "omitted", "never marks anything read",
		"View-once media (photo, video, voice note) is never saved",
		"Disappearing messages are in the folder only while they exist",
		"absence does not mean nothing was sent",
		"messages merged by `wacli import` are kept as exported",
		"never gains a timer", "more than a day ahead",
		"sends without a timer and prints a warning",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("wacli's skill does not say %q", want)
		}
	}
}
