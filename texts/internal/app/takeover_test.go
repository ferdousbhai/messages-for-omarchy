package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/skill"
	"github.com/ferdousbhai/messages-for-omarchy/texts/internal/tool"
)

// What smscli 0.40.0 left is gmsgcli's, whole, and only once.
func TestTakeOver(t *testing.T) {
	newEnv(t)
	agentSkill = skill.Skill{Tool: "gmsgcli", Content: []byte("new"), Revision: 1}
	home := os.Getenv("HOME")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("GMSGCLI_STORE_DIR", "")
	t.Setenv("GMSGCLI_DIR", "")
	write := func(path, text string) {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string { b, _ := os.ReadFile(filepath.Join(home, path)); return string(b) }
	if err := takeOver(); err != nil || there(filepath.Join(home, ".local")) {
		t.Fatalf("with nothing to take over: %v", err)
	}
	write(".local/state/smscli/accounts.json", "accounts")
	write(".local/state/smscli/galaxy/session.json", "pairing")
	write("SMS/galaxy/Sam Okafor/_chat.txt", "chat")
	write("SMS/galaxy/.smscli/state.json", "state")
	write("SMS/Drafts/sam.md", "draft")
	old, err := (skill.Skill{Tool: "smscli", Content: []byte("old"), Revision: 2}).Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Install(false); err != nil {
		t.Fatal(err)
	}

	l, err := lock.Acquire(filepath.Join(home, ".local/state/smscli"))
	if err != nil {
		t.Fatal(err)
	}
	if err := takeOver(); err == nil || !strings.Contains(err.Error(), "still runs") || read("SMS/galaxy/.smscli/state.json") != "state" {
		t.Fatalf("beside a running sync: %v", err)
	}
	_ = l.Release()

	tool.Current = tool.IMessage
	if err := takeOver(); err != nil || !there(filepath.Join(home, "SMS")) {
		t.Fatalf("imsgcli took it: %v", err)
	}
	tool.Current = tool.GoogleMessages
	write("Google Messages/other", "")
	if err := takeOver(); err == nil || read("SMS/galaxy/.smscli/state.json") != "state" {
		t.Fatalf("onto a folder that is there: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(home, "Google Messages")); err != nil {
		t.Fatal(err)
	}
	// The app starts several at once: one moves it all, the others wait for it.
	var all sync.WaitGroup
	for range 32 {
		all.Go(func() {
			if err := takeOver(); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for path, want := range map[string]string{
		".local/state/gmsgcli/accounts.json":          "accounts",
		".local/state/gmsgcli/galaxy/session.json":    "pairing",
		"Google Messages/galaxy/Sam Okafor/_chat.txt": "chat",
		"Google Messages/galaxy/.gmsgcli/state.json":  "state",
		"Google Messages/Drafts/sam.md":               "draft",
		".agents/skills/gmsgcli/SKILL.md":             "new",
	} {
		if got := read(path); got != want {
			t.Errorf("%s holds %q", path, got)
		}
	}
	for _, gone := range []string{"SMS", ".local/state/smscli", ".agents/skills/smscli", ".claude/skills/smscli"} {
		if there(filepath.Join(home, gone)) {
			t.Errorf("%s is still there", gone)
		}
	}
	if err := takeOver(); err != nil {
		t.Errorf("again: %v", err)
	}
}
