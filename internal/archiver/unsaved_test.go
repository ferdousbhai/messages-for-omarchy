package archiver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
)

func halted(a *Archiver) bool {
	select {
	case <-a.Halted():
		return true
	default:
		return false
	}
}

func TestUnsavedMessageIsNotAcknowledgedAndStopsTheSync(t *testing.T) {
	for name, tc := range map[string]struct {
		saved bool // the chat has a folder already
	}{"new chat": {false}, "saved chat": {true}} {
		t.Run(name, func(t *testing.T) {
			a, ar := newTestArchiver(t)
			if tc.saved && !a.handle(live(dana, dana, "M0", false, t0, text("first"))) {
				t.Fatal("a saved message was not acknowledged")
			}
			broken := []string{ar.Root(), ar.TmpDir()}
			if c, _ := ar.Chat(dana); c != nil {
				broken = append(broken, c.Dir())
				os.Chmod(filepath.Join(c.Dir(), archive.ChatFile), 0o400)
			}
			for _, dir := range broken {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				os.Chmod(dir, 0o500) // writes fail
			}
			restore := func() {
				for _, dir := range broken {
					os.Chmod(dir, 0o700)
				}
				if c, _ := ar.Chat(dana); c != nil {
					os.Chmod(filepath.Join(c.Dir(), archive.ChatFile), 0o600)
				}
			}
			t.Cleanup(restore)
			msg := live(dana, dana, "M1", false, t0+60, text("the address is 12 Elm"))
			if a.handle(msg) {
				t.Error("a message that was not saved was acknowledged")
			}
			if h := a.Halt(); !halted(a) || h.Retry || !strings.Contains(h.Reason, "could not be saved") {
				t.Fatalf("halt = %+v", h)
			}
			restore()
			if a.handle(live(dana, dana, "M2", false, t0+120, text("later"))) {
				t.Error("a message after the failure was acknowledged by a sync that is stopping")
			}
			a.Close()

			// The next run gets both again.
			ar2, err := archive.Open(archive.Options{Root: ar.Root(), Location: ar.Location()})
			if err != nil {
				t.Fatal(err)
			}
			b, err := New(ar2, a.wa, t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			if !b.handle(msg) || !b.handle(live(dana, dana, "M2", false, t0+120, text("later"))) {
				t.Error("a redelivered message was not acknowledged")
			}
			if got := chatFile(t, ar2, dana); strings.Count(got, "12 Elm") != 1 || strings.Count(got, "later") != 1 {
				t.Errorf("_chat.txt: %q", got)
			}
			b.Close()
			if b.handle(live(dana, dana, "M3", false, t0+180, text("too late"))) {
				t.Error("a message after Close was acknowledged")
			}
		})
	}
}

func TestUnsavedHistoryStopsTheSync(t *testing.T) {
	a, ar := newTestArchiver(t)
	a.handle(live(dana, dana, "M1", false, t0, text("first")))
	c, _ := ar.Chat(dana)
	os.Chmod(c.Dir(), 0o500)
	os.Chmod(ar.TmpDir(), 0o500)
	t.Cleanup(func() { os.Chmod(c.Dir(), 0o700); os.Chmod(ar.TmpDir(), 0o700) })
	a.handle(history(waHistorySync.HistorySync_RECENT, dana, "Dana", web(dana, "M0", dana, false, t0-60, text("older"))))
	if h := a.Halt(); !halted(a) || !strings.Contains(h.Reason, "history") {
		t.Fatalf("halt = %+v", h)
	}
}

func TestUnreadableUnreadListIsNotTakenForNone(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".wacli"), 0o700)
	os.WriteFile(unreadPath(root), []byte(`["62`), 0o600)
	if _, err := loadUnread(root, ""); err == nil {
		t.Error("loadUnread: no error")
	}
	if _, _, _, err := SavedReadState(root); err == nil {
		t.Error("SavedReadState: no error")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
