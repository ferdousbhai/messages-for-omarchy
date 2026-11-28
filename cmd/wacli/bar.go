package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// How every account stands, for Omarchy's bar: `sync --follow` writes a line
// of JSON to messages/whatsapp.json in the session's runtime directory
// whenever that changes, and again every half minute, and the Messages bar
// widget (plugin/) watches the file, beside the other messengers' own. The line says when it was written: a sync that was
// killed says nothing more, and the widget takes a line gone old for a sync
// gone. A sync that ends removes the file.
//
// The widget is installed apart from the package and may be newer or older
// than this wacli: fields are only ever added to the line, never renamed
// or removed.

type barAccount struct {
	Name   string `json:"name"`   // the account's folder
	State  string `json:"state"`  // connected | connecting | unlinked | stopped
	Unread int    `json:"unread"` // chats with unread messages, muted and archived ones left out
}

type barLine struct {
	At       int64        `json:"at"`     // unix seconds
	Folder   string       `json:"folder"` // the WhatsApp folder
	Accounts []barAccount `json:"accounts"`
}

// barAgain is how often what was said is said again, so it doesn't go old.
const barAgain = 30 * time.Second

type bar struct {
	path string
	said barLine
	at   time.Time
}

// barPath is where the line goes; "" without a session runtime directory.
func barPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "messages", "whatsapp.json")
}

// say writes the line if it differs from the last one or that one is
// getting old.
func (b *bar) say(folder string, accts []barAccount, now time.Time) {
	line := barLine{Folder: folder, Accounts: accts}
	if reflect.DeepEqual(line, b.said) && now.Sub(b.at) < barAgain {
		return
	}
	b.said, b.at = line, now
	line.At = now.Unix()
	data, err := json.Marshal(line)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(b.path), 0o700); err != nil {
		return
	}
	_ = fsutil.WriteAtomic(b.path, "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// followBar keeps the bar's line current until ctx ends, then removes it.
// The returned func waits for that.
func followBar(ctx context.Context, f *rootFlags, accts []*account) (wait func()) {
	path := barPath()
	if path == "" {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := &bar{path: path}
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			line := make([]barAccount, 0, len(accts))
			for _, a := range accts {
				// An account that ended keeps saying why; one never
				// linked again has no connection to wait for.
				state := a.arc.Standing()
				if state == "connecting" && !a.wa.IsAuthed() {
					state = "unlinked"
				}
				line = append(line, barAccount{Name: a.Folder, State: state, Unread: a.arc.Unread(ctx)})
			}
			b.say(f.archiveDir, line, time.Now())
			select {
			case <-ctx.Done():
				_ = os.Remove(path)
				return
			case <-t.C:
			}
		}
	}()
	return func() { <-done }
}
