// Package bar says how a messenger's accounts stand, for Omarchy's bar. A
// tool's following sync writes a line of JSON to messages/<messenger>.json
// in the session's runtime directory whenever that changes, and again every
// half minute, and the Messages bar widget (plugin/) watches the file,
// beside the other messengers' own. The line says when it was written: a
// sync that was killed says nothing more, and the widget takes a line gone
// old for a sync gone. A sync that ends removes the file.
//
// The widget is installed apart from the packages and may be newer or older
// than the tool writing: fields are only ever added to the line, never
// renamed or removed.
package bar

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// Account is one linked account.
type Account struct {
	Name   string `json:"name"`   // the account's folder
	State  string `json:"state"`  // connected | connecting | unlinked | stopped
	Unread int    `json:"unread"` // chats with unread messages, muted and archived ones and the Screener's left out
	// Chats names those chats, the most recently written-to first where the
	// tool knows: at most MaxChats of them, so Unread can be more. Left out
	// when there are none, and by tools from before 0.29.0.
	Chats []Chat `json:"chats,omitempty"`
	// Waiting is how many chats wait in the Screener (internal/screen) for
	// a yes or a no, and Screener names them as Chats names the unread
	// ones. Left out when none wait, and by tools from before 0.30.0.
	Waiting  int    `json:"waiting,omitempty"`
	Screener []Chat `json:"screener,omitempty"`
}

// Chat is one chat with unread messages, or one that waits in the Screener:
// its name, and never a word of what was said in it.
type Chat struct {
	Name string `json:"name"`
	// At is when it was last written to (unix seconds), which puts every
	// messenger's chats in one order. Left out where the tool doesn't know,
	// and by tools from before 0.30.0.
	At int64 `json:"at,omitempty"`
}

// What a line holds of the unread chats at most: it is read by a bar, and a
// name is chosen by whoever is on the other end.
const (
	MaxChats = 20 // chats named for one account
	MaxName  = 80 // characters of one name
)

// Clean is chats as a line carries them: the first MaxChats whose name is
// not empty, each name on one line and no longer than MaxName. nil for none.
func Clean(chats []Chat) []Chat {
	var out []Chat
	for _, c := range chats {
		if len(out) == MaxChats {
			break
		}
		// A name is one line: any run of spaces, tabs and line ends is a space.
		c.Name = strings.Join(strings.Fields(c.Name), " ")
		if r := []rune(c.Name); len(r) > MaxName {
			c.Name = string(r[:MaxName-1]) + "…"
		}
		if c.Name != "" {
			out = append(out, c)
		}
	}
	return out
}

// Line is what the file holds.
type Line struct {
	At       int64     `json:"at"`     // unix seconds
	Folder   string    `json:"folder"` // the messenger's folder
	Accounts []Account `json:"accounts"`
}

// Again is how often what was said is said again, so it doesn't go old.
const Again = 30 * time.Second

// Writer writes one messenger's line.
type Writer struct {
	Path string
	said Line
	at   time.Time
}

// Path is where messenger's line goes ("whatsapp", "signal", "telegram");
// "" without a session runtime directory.
func Path(messenger string) string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "messages", messenger+".json")
}

// Say writes the line if it differs from the last one or that one is
// getting old.
func (w *Writer) Say(folder string, accts []Account, now time.Time) {
	line := Line{Folder: folder, Accounts: accts}
	if reflect.DeepEqual(line, w.said) && now.Sub(w.at) < Again {
		return
	}
	w.said, w.at = line, now
	line.At = now.Unix()
	data, err := json.Marshal(line)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		return
	}
	_ = fsutil.WriteAtomic(w.Path, "", 0o600, func(b *bufio.Writer) error {
		_, err := b.Write(data)
		return err
	})
}

// Remove takes the line away: the sync has ended.
func (w *Writer) Remove() { _ = os.Remove(w.Path) }
