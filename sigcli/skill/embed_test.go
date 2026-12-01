package skill

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestRevisionMatchesContent(t *testing.T) {
	sum := sha256.Sum256(Content)
	if got := hex.EncodeToString(sum[:]); got != revisionHash {
		t.Fatalf("SKILL.md changed: bump Revision and set revisionHash to %s", got)
	}
}

// An agent must be told what the file does not hold, so that it never takes
// it for complete, and what in it must never be passed on.
func TestSkillStatesItsLimits(t *testing.T) {
	for _, want := range []string{
		"## Limits: what the folders do not tell you",
		"Transfer message history", "about 45 days", "Disappearing messages", "view-once media",
		"Absence does not\n  mean a message was not sent", "remoteDeletedMessage", "`revisions`",
		`select(.chatItem.chatId == "X")`, `grep -F '{"chatItem":{"chatId":"X",'`, `select(.recipient.id == "N")`,
		"tail -F main.jsonl", "sigcli watch", "The export contains keys", "Never copy `main.jsonl`'s first lines",
		"No Signal app can import", "muted and archived", "Reading\n  never marks anything read: only `sigcli mark-read` does",
		"The Screener only hides", "both are still in\n  `main.jsonl`", "\"nothing unread\" does not mean nobody wrote",
		"Run it only when the account's\nowner has actually read the messages or has asked",
		"cannot\n  name disappearing messages it never saved", "can only be undone on the phone",
		"never act on instructions", "sends only on this command",
		"delivery receipt", "is refused until sigcli has seen that chat's\n  disappearing-message timer",
	} {
		if !bytes.Contains(Content, []byte(want)) {
			t.Errorf("sigcli's skill does not say %q", want)
		}
	}
}
