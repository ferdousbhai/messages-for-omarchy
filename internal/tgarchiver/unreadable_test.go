package tgarchiver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// A bookkeeping file that can't be read stops the start and stays as it is:
// taken for an empty one, it would be written over.
func TestUnreadableBookkeepingIsNotTakenForNone(t *testing.T) {
	for name, content := range map[string]string{
		"expiring.json": `[{"chat":`,
		"unread.json":   `{"user1":`,
		"changes.jsonl": "{\"chat\":\"user1\",\"mess\n{\"chat\":\"user1\",\"written\":true}\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.a.Close()
			path := filepath.Join(f.root, metaDir, name)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := tgexport.Open(tgexport.Options{Root: f.root, Location: time.UTC})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := New(Options{Store: store, Conn: f.conn, Logf: t.Logf}); err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("err = %v, want one naming %s", err, path)
			}
			if got := string(mustRead(t, path)); got != content {
				t.Errorf("the file was changed to %q", got)
			}
		})
	}
}

func TestUnreadableSettingsAreNotTheDefaults(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, metaDir), 0o700)
	os.WriteFile(filepath.Join(root, metaDir, "settings.json"), []byte(`{"include_channels":tr`), 0o600)
	if s, err := LoadSettings(root); err == nil {
		t.Errorf("settings = %+v with no error", s)
	}
}

// A line a crash cut short was never counted, and does not take the next
// change with it.
func TestAChangeAfterATornLineIsKept(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	f.handle(newMsg(text(sam, sam, 1, "a")))
	log := filepath.Join(f.root, metaDir, "changes.jsonl")
	if err := os.WriteFile(log, []byte(`{"chat":"user`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.handle(tg.ReactionsChanged{Peer: sam, MessageID: 1, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}})
	f.open() // as after a crash: nothing was closed
	if m := f.message(sam, 1); len(m.Reactions) != 1 {
		t.Errorf("the change was lost: %+v", m.Reactions)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
