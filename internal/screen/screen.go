// Package screen is the Screener every tool shares: a chat that someone you
// have never written to begins waits for a yes or a no before it counts as
// unread anywhere. Yes lets it in for good; no hides it for good. The chat is
// saved in its folder either way, like any other: the Screener decides what
// is shown and what lights the bar, never what is kept.
//
// One account's list is one small file in its bookkeeping folder
// (screener.json). It holds only the chats that wait and the ones refused: a
// chat it does not name is let in, so every chat from before the Screener is
// in without anything being written for it.
//
// The following sync adds to it (a new chat arrives, you answer in one) and
// the `screener` command changes it, each from its own process: every change
// is made under a lock beside the file, on what the file holds at that
// moment, and a reader looks again when the file has changed.
package screen

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// How a chat stands.
const (
	In      = "in"      // shown like any chat
	Waiting = "waiting" // someone new began it: it waits for a yes or a no
	Out     = "out"     // refused: hidden, and never unread
)

// File is the list's name in an account's bookkeeping folder.
const File = "screener.json"

// List is one account's Screener.
type List struct {
	path string

	mu      sync.Mutex
	waiting map[string]bool
	out     map[string]bool
	mod     time.Time // the file's, when it was last read
	size    int64
	file    os.FileInfo // the file itself: every write is a rename, so a new one is another file
	read    bool
}

// stored is the file: the chats' IDs, as the tool's `chats` lists them.
type stored struct {
	Waiting []string `json:"waiting"`
	Out     []string `json:"out"`
}

// Open is the list kept in dir, an account's bookkeeping folder. Nothing is
// read or written until it is asked something.
func Open(dir string) *List {
	return &List{path: filepath.Join(dir, File), waiting: map[string]bool{}, out: map[string]bool{}}
}

// State is how chat stands: In, Waiting or Out.
func (l *List) State(chat string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refresh()
	return l.state(chat)
}

func (l *List) state(chat string) string {
	switch {
	case l.out[chat]:
		return Out
	case l.waiting[chat]:
		return Waiting
	}
	return In
}

// Waiting is the chats that wait, in the order of their IDs.
func (l *List) Waiting() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refresh()
	return sorted(l.waiting)
}

// Refused is the chats that were refused, in the order of their IDs.
func (l *List) Refused() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refresh()
	return sorted(l.out)
}

// Arrived notes that someone new began chat: it waits, unless it was
// decided already.
func (l *List) Arrived(chat string) error {
	return l.change(func() bool {
		if l.waiting[chat] || l.out[chat] {
			return false
		}
		l.waiting[chat] = true
		return true
	})
}

// Answered notes that you wrote in chat, on any of your devices: writing to
// someone is a yes, also to someone refused before.
func (l *List) Answered(chat string) error {
	if l.State(chat) == In { // nearly every message: no lock, no write
		return nil
	}
	return l.Set(chat, In)
}

// Set decides chat: In, Waiting or Out.
func (l *List) Set(chat, state string) error {
	if state != In && state != Waiting && state != Out {
		return errors.New("screener: a chat is in, waiting or out, not " + state)
	}
	return l.change(func() bool {
		if l.state(chat) == state {
			return false
		}
		delete(l.waiting, chat)
		delete(l.out, chat)
		switch state {
		case Waiting:
			l.waiting[chat] = true
		case Out:
			l.out[chat] = true
		}
		return true
	})
}

// change runs edit on what the file holds now, under the lock every process
// changing it takes, and writes the list when edit says it changed.
func (l *List) change(edit func() bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(l.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	// A file that can't be read or understood is left as it is: an edit
	// written over it would lose every decision it holds.
	s, err := l.readFile()
	if err != nil {
		l.load() // what readers see meanwhile: an empty list
		return err
	}
	l.use(s)
	if !edit() {
		return nil
	}
	data, err := json.Marshal(stored{Waiting: sorted(l.waiting), Out: sorted(l.out)})
	if err != nil {
		return err
	}
	err = fsutil.WriteAtomic(l.path, "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(append(data, '\n'))
		return err
	})
	if err != nil {
		l.load() // the edit is not in the file, so it is not in the list either
		return err
	}
	l.stamp()
	return nil
}

// readFile is what the file holds: an empty list when there is none.
func (l *List) readFile() (stored, error) {
	var s stored
	data, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", l.path, err)
	}
	return s, nil
}

// refresh reads the file again if it is not the one last read.
func (l *List) refresh() {
	st, err := os.Stat(l.path)
	switch {
	case err != nil && !l.read:
		l.read = true // no file: an empty list, until there is one
	case err != nil:
		if len(l.waiting)+len(l.out) > 0 || !l.mod.IsZero() {
			l.load() // the file went away
		}
	case !l.read || !st.ModTime().Equal(l.mod) || st.Size() != l.size || l.file == nil || !os.SameFile(st, l.file):
		l.load()
	}
}

// load reads the file: a missing or unreadable one is an empty list, so a
// broken file hides no chat.
func (l *List) load() {
	s, _ := l.readFile()
	l.use(s)
}

// use makes s the list, as the file now is.
func (l *List) use(s stored) {
	l.waiting, l.out, l.read = map[string]bool{}, map[string]bool{}, true
	l.stamp()
	for _, chat := range s.Waiting {
		l.waiting[chat] = true
	}
	for _, chat := range s.Out { // a chat named twice is refused
		delete(l.waiting, chat)
		l.out[chat] = true
	}
}

func (l *List) stamp() {
	l.mod, l.size, l.file = time.Time{}, 0, nil
	if st, err := os.Stat(l.path); err == nil {
		l.mod, l.size, l.file = st.ModTime(), st.Size(), st
	}
}

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for chat := range set {
		out = append(out, chat)
	}
	slices.Sort(out)
	return out
}
