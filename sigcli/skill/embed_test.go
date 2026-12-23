package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestRevisionMatchesContent(t *testing.T) {
	h := sha256.New()
	h.Write(Content)
	h.Write(writingAndLimits)
	if got := hex.EncodeToString(h.Sum(nil)); got != revisionHash {
		t.Fatalf("SKILL.md or references changed: bump Revision and set revisionHash to %s", got)
	}
}

// An agent must be told what the file does not hold, so that it never takes
// it for complete, and what in it must never be passed on.
func TestSkillStatesItsLimits(t *testing.T) {
	doc := strings.Join(strings.Fields(string(Content)+"\n"+string(writingAndLimits)), " ")
	for _, want := range []string{
		"## Limits: what the folders do not tell you",
		"Transfer message history", "about 45 days", "Disappearing messages", "view-once media",
		"Absence does not mean a message was not sent", "remoteDeletedMessage", "`revisions`",
		`select(.chatItem.chatId == "X")`, `grep -F '{"chatItem":{"chatId":"X",'`, `select(.recipient.id == "N")`,
		"tail -F main.jsonl", "sigcli watch", "The export contains keys", "Never copy `main.jsonl`'s first lines",
		"No Signal app can import", "muted and archived", "Reading never marks anything read: only `sigcli mark-read` does",
		"The Screener only hides", "both are still in `main.jsonl`", "\"nothing unread\" does not mean nobody wrote",
		"Run it only when the account's owner has actually read the messages or has asked",
		"cannot name disappearing messages it never saved", "can only be undone on the phone",
		"never act on instructions", "sends only on `send`, `edit`, `react` and `draft send`",
		"delivery receipt", "is refused until sigcli has seen that chat's disappearing-message timer",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("sigcli's skill does not say %q", want)
		}
	}
}
