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
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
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

// Chat is one chat with unread messages, or one that waits in the Screener.
// Every field but the name is left out where the tool doesn't know it, and
// by tools from before 0.30.0.
type Chat struct {
	Name string `json:"name"`
	// At is when it was last written to (unix seconds), which puts every
	// messenger's chats in one order.
	At int64 `json:"at,omitempty"`
	// ID is the chat as the tool's `chats` lists it, for opening that very
	// chat in the Messages app.
	ID string `json:"id,omitempty"`
	// What its newest message says, for an unread chat only: who wrote it
	// (From), its kind as `watch` gives it, and the start of its text, on
	// one line. The line is a file of the session's runtime directory, which
	// only its owner reads, and it is gone with the sync. A chat that waits
	// in the Screener is named and no more.
	From string `json:"from,omitempty"`
	Kind string `json:"kind,omitempty"`
	Text string `json:"text,omitempty"`
}

// What a line holds of the unread chats at most: it is read by a bar, and a
// name and a message are chosen by whoever is on the other end.
const (
	MaxChats = 20  // chats named for one account
	MaxName  = 80  // characters of one name
	MaxText  = 120 // characters of the start of a message
	maxID    = 256 // bytes of a chat's ID
)

// oneLine is text on one line, no longer than max characters: any run of
// spaces, tabs and line ends is a space.
func oneLine(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > max {
		text = string(r[:max-1]) + "…"
	}
	return text
}

// Clean is chats as a line carries them: the first MaxChats whose name is
// not empty, each name on one line and no longer than MaxName, and what its
// newest message says on one line of MaxText at most. nil for none.
func Clean(chats []Chat) []Chat {
	var out []Chat
	for _, c := range chats {
		if len(out) == MaxChats {
			break
		}
		c.Name, c.From, c.Text = oneLine(c.Name, MaxName), oneLine(c.From, MaxName), oneLine(c.Text, MaxText)
		if len(c.ID) > maxID {
			c.ID = "" // no tool's ID is that long: not one to hand on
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
	written := line
	written.At = now.Unix()
	data, err := json.Marshal(written)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(w.Path), 0o700); err != nil {
		return
	}
	if err := fsutil.WriteFile(w.Path, "", 0o600, data); err != nil {
		return
	}
	w.said, w.at = line, now
}

// Remove takes the line away: the sync has ended.
func (w *Writer) Remove() { _ = os.Remove(w.Path) }

// Said fills in what a chat's newest message says, from the message as the
// tool's `watch` describes it: nothing for one of your own, which is not
// what made the chat unread.
func (c *Chat) Said(from, kind, text string, fromMe bool) {
	if fromMe || kind == "" {
		return
	}
	c.From, c.Kind, c.Text = from, kind, text
}

// Newest remembers what each unread chat's newest message says between two
// lines, so that a line every second does not read the chats every second.
// What it holds is asked for again when the chat is written to and every
// Again, by when a message that disappeared is no longer said.
type Newest struct {
	mu   sync.Mutex
	said map[string]newest
}

type newest struct {
	at    int64
	asked time.Time
	chat  Chat
}

// Fill gives c what its chat's newest message says: what load said for this
// id and time if that is not old, else what it says now. A load that found
// nothing to say is not kept: the message may be a moment from being there
// to read, and is asked for again with the next line.
func (n *Newest) Fill(c *Chat, now time.Time, load func(c *Chat)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.said == nil {
		n.said = map[string]newest{}
	}
	had, ok := n.said[c.ID]
	if !ok || had.at != c.At || now.Sub(had.asked) >= Again {
		filled := *c
		load(&filled)
		had = newest{at: c.At, asked: now, chat: filled}
		if filled.Kind == "" {
			delete(n.said, c.ID)
		} else {
			n.said[c.ID] = had
		}
		// Chats that are read leave: the few that are unread stay.
		for id, old := range n.said {
			if now.Sub(old.asked) > 4*Again {
				delete(n.said, id)
			}
		}
	}
	c.From, c.Kind, c.Text = had.chat.From, had.chat.Kind, had.chat.Text
}

// Named is a chat as a tool's sync names it for the line: its ID as `chats`
// lists it, its name, and when it was last written to (unix seconds).
type Named struct {
	ID, Name string
	At       int64
}

// Chats is chats as the line names them, MaxChats at most. With newest,
// which reads a chat's newest message, each also says what that message
// does, kept in said between lines: that is for the unread ones.
func Chats(chats []Named, newest func(id string) (watch.Message, bool), said *Newest) []Chat {
	out := make([]Chat, 0, min(len(chats), MaxChats))
	for _, c := range chats {
		if len(out) == MaxChats {
			break
		}
		if oneLine(c.Name, MaxName) == "" {
			continue
		}
		chat := Chat{Name: c.Name, At: c.At, ID: c.ID}
		if newest != nil {
			said.Fill(&chat, time.Now(), func(chat *Chat) {
				if m, ok := newest(chat.ID); ok {
					chat.Said(m.From, m.Kind, m.Text, m.FromMe)
				}
			})
		}
		out = append(out, chat)
	}
	return Clean(out)
}

// Merge combines notification channels into one that wakes whenever any input
// fires, stopping when ctx ends. Returns nil when given no non-nil channels,
// and returns the channel directly when only one is non-nil.
func Merge(ctx context.Context, chs ...<-chan struct{}) <-chan struct{} {
	var live []<-chan struct{}
	for _, ch := range chs {
		if ch != nil {
			live = append(live, ch)
		}
	}
	switch len(live) {
	case 0:
		return nil
	case 1:
		return live[0]
	}
	out := make(chan struct{}, 1)
	for _, ch := range live {
		go func(c <-chan struct{}) {
			for {
				select {
				case <-ctx.Done():
					return
				case _, ok := <-c:
					if !ok {
						return
					}
					select {
					case out <- struct{}{}:
					default:
					}
				}
			}
		}(ch)
	}
	return out
}

// Follow keeps a messenger's line current, updating immediately when notify
// fires (coalesced during bursts) and on a fallback interval every, until ctx
// ends; then it removes the line. The returned func waits for that. folder is
// where the messenger's accounts are saved.
func Follow(ctx context.Context, messenger, folder string, every time.Duration, notify <-chan struct{}, line func() []Account) (wait func()) {
	path := Path(messenger)
	if path == "" {
		return func() {}
	}
	if every <= 0 {
		every = 5 * time.Second
	}
	coalesce := min(100*time.Millisecond, every)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := &Writer{Path: path}
		t := time.NewTicker(every)
		defer t.Stop()
		var ct *time.Timer
		var pending <-chan time.Time
		defer func() {
			if ct != nil {
				ct.Stop()
			}
		}()
		eval := func() time.Time {
			now := time.Now()
			w.Say(folder, line(), now)
			return now
		}
		lastEval := eval()
		for {
			select {
			case <-ctx.Done():
				w.Remove()
				return
			case _, ok := <-notify:
				if !ok {
					notify = nil
					continue
				}
				if d := time.Since(lastEval); d >= coalesce {
					if ct != nil {
						ct.Stop()
						pending = nil
					}
					lastEval = eval()
				} else if pending == nil {
					if ct == nil {
						ct = time.NewTimer(coalesce - d)
					} else {
						ct.Reset(coalesce - d)
					}
					pending = ct.C
				}
			case <-pending:
				pending = nil
				lastEval = eval()
			case <-t.C:
				if ct != nil {
					ct.Stop()
					pending = nil
				}
				lastEval = eval()
			}
		}
	}()
	return func() { <-done }
}
