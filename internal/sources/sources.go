// Package sources says what a command showed to an agent's harness that
// asked: where GHOST_SOURCES names a file, each chat a command lists or
// reads is a line added to it, one JSON object a chat. Ghost draws them as
// cards under its answer (its CONTRACTS.md, "Sources"). Nothing is written
// where the variable is not set, and a file that cannot be written changes
// nothing the command does.
package sources

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Env is the variable that names the file.
const Env = "GHOST_SOURCES"

// The harness reads a file's first 400 lines and a line's first 8,000
// bytes: a list says its 50 chats written to last, and what a chat says is
// cut short.
const (
	maxListed = 50
	maxText   = 300
	maxName   = 200
)

// Item is a chat a command showed.
type Item struct {
	ID    string // Chat's
	Title string // the chat's name
	From  string // who wrote its newest message shown, where that is not the chat's name
	At    int64  // when that message was sent, unix ms; 0 for a chat with none
	Text  string // what it says; "" for a file without a caption
}

// Chat is the item of one chat: the account's folder and the chat's ID as
// the tool's `chats` lists it (an ID alone can be a chat in two accounts),
// its name, and its newest message shown.
func Chat(account, id, name string, at time.Time, from, text string) Item {
	it := Item{ID: account + "/" + id, Title: name, Text: text}
	if !at.IsZero() {
		it.At = at.UnixMilli()
	}
	if from != name {
		it.From = from
	}
	return it
}

// Read says the chat whose messages a command printed (the tool's
// `messages`, oldest first): one line for the chat, with the newest of them.
func Read(app string, msgs []watch.Message) {
	if len(msgs) == 0 {
		return
	}
	m := msgs[len(msgs)-1]
	say(app, "read", []Item{Chat(m.Account, m.Thread, m.Chat, time.UnixMilli(m.At), m.From, m.Text)})
}

// Shown says one item a command showed in full: a chat's draft, which
// `draft show` prints.
func Shown(app string, it Item) { say(app, "read", []Item{it}) }

// Hits says the messages a search listed, newest first: the first 50, each
// a line of its own. A message's id is its chat's, "#", and the message's
// own id (its time in unix ms where it has none): no chat's id has a "#",
// so what is before the last one is the chat.
func Hits(app string, msgs []watch.Message) {
	if os.Getenv(Env) == "" || len(msgs) == 0 {
		return
	}
	msgs = msgs[:min(len(msgs), maxListed)]
	items := make([]Item, len(msgs))
	for i, m := range msgs {
		items[i] = Chat(m.Account, m.Thread, m.Chat, time.UnixMilli(m.At), m.From, m.Text)
		id := m.ID
		if id == "" {
			id = strconv.FormatInt(m.At, 10)
		}
		items[i].ID += "#" + id
	}
	say(app, "listed", items)
}

// Listed says the chats a command listed, each made an item by of: the 50
// written to last, where there are more.
func Listed[T any](app string, rows []T, of func(T) Item) {
	if os.Getenv(Env) == "" || len(rows) == 0 {
		return
	}
	items := make([]Item, len(rows))
	for i, r := range rows {
		items[i] = of(r)
	}
	if len(items) > maxListed {
		slices.SortStableFunc(items, func(a, b Item) int { return int(min(max(b.At-a.At, -1), 1)) })
		items = items[:maxListed]
	}
	say(app, "listed", items)
}

type line struct {
	App   string `json:"app"`
	ID    string `json:"id"`
	How   string `json:"how"`
	Title string `json:"title"`
	From  string `json:"from,omitempty"`
	At    int64  `json:"at,omitempty"`
	Text  string `json:"text,omitempty"`
}

func say(app, how string, items []Item) {
	if file := os.Getenv(Env); file != "" {
		sayTo(file, app, how, items)
	}
}

func sayTo(file, app, how string, items []Item) {
	var lines []byte
	for _, it := range items {
		if it.ID == "" || it.Title == "" {
			continue // not an item the harness takes
		}
		b, err := json.Marshal(line{app, it.ID, how, clip(it.Title, maxName), clip(it.From, maxName), it.At, clip(it.Text, maxText)})
		if err != nil {
			continue
		}
		lines = append(append(lines, b...), '\n')
	}
	if len(lines) == 0 {
		return
	}
	// Added to, never rewritten: other commands of the same turn say theirs
	// in the same file.
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(lines)
	_ = f.Close()
}

// clip is the first n characters of s.
func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
