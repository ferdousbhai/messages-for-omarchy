// Package draft is the drafts every tool shares: a message that is written
// and waits to be read, changed and sent, one a chat, as every messenger has
// it. An account's drafts are a file in its bookkeeping folder, beside the
// Screener's list and never in a chat's folder, whose format is the
// messenger's export format. The `draft` command is built here once for all
// three tools (command.go).
//
// WhatsApp and Signal have no draft an account's devices share, so wacli's
// and sigcli's are on this computer alone. Telegram has: tgcli saves a
// draft's text as the chat's draft on Telegram too, and its sync writes
// what another device drafts into the same file (Cloud says which those
// are).
package draft

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// File is the drafts' name in an account's bookkeeping folder.
const File = "drafts.json"

// Draft is the message that waits in one chat.
type Draft struct {
	Chat string `json:"chat"` // the chat's ID, as the tool's `chats` lists it
	Name string `json:"name"` // the chat's name when the draft was written
	Text string `json:"text"` // the message, or the file's caption
	File string `json:"file,omitempty"`
	At   int64  `json:"at"` // when it was last written, unix ms
	// Cloud: it is the chat's draft on the messenger too, which the
	// account's other devices show (tgcli's, without a file).
	Cloud bool `json:"cloud,omitempty"`
}

// Store is one account's drafts. Every call reads the file as it is then:
// a command and the running sync each have it open.
type Store struct{ path string }

type stored struct {
	Drafts []Draft `json:"drafts"`
}

// Open is the drafts kept in dir, an account's bookkeeping folder. Nothing
// is read or written until it is asked something.
func Open(dir string) *Store { return &Store{path: filepath.Join(dir, File)} }

// List is every draft, the one written last first.
func (s *Store) List() ([]Draft, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st stored
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path, err)
	}
	slices.SortStableFunc(st.Drafts, func(a, b Draft) int { return int(min(max(b.At-a.At, -1), 1)) })
	return st.Drafts, nil
}

// Get is the chat's draft.
func (s *Store) Get(chat string) (Draft, bool, error) {
	list, err := s.List()
	if err != nil {
		return Draft{}, false, err
	}
	for _, d := range list {
		if d.Chat == chat {
			return d, true, nil
		}
	}
	return Draft{}, false, nil
}

// Set saves d as its chat's draft, in place of the one there was: replaced
// says there was one.
func (s *Store) Set(d Draft) (replaced bool, err error) {
	err = s.change(func(list []Draft) ([]Draft, bool) {
		list, replaced = without(list, d.Chat)
		return append(list, d), true
	})
	return replaced, err
}

// Delete removes the chat's draft; ok is false when it has none.
func (s *Store) Delete(chat string) (ok bool, err error) {
	_, ok, err = s.Take(chat)
	return ok, err
}

// Take removes the chat's draft and returns it: what `draft send` does
// before it sends, so that a draft asked for twice at once goes out once.
func (s *Store) Take(chat string) (d Draft, ok bool, err error) {
	err = s.change(func(list []Draft) ([]Draft, bool) {
		for _, one := range list {
			if one.Chat == chat {
				d, ok = one, true
			}
		}
		list, _ = without(list, chat)
		return list, ok
	})
	return d, ok, err
}

// Restore puts back a draft that was taken and not sent, unless the chat
// has another by now.
func (s *Store) Restore(d Draft) error {
	return s.change(func(list []Draft) ([]Draft, bool) {
		for _, one := range list {
			if one.Chat == d.Chat {
				return list, false
			}
		}
		return append(list, d), true
	})
}

// Seen takes what the messenger says a chat's draft is, as another device
// left it: text written at a time, or "" for none as of a time. A draft
// written here after that time stays, and so does one with a file when the
// messenger only says it has none, which it never had. Changed says the
// file was written.
func (s *Store) Seen(chat, name, text string, at time.Time) (changed bool, err error) {
	ms := at.UnixMilli()
	err = s.change(func(list []Draft) ([]Draft, bool) {
		var have *Draft
		for i := range list {
			if list[i].Chat == chat {
				have = &list[i]
			}
		}
		switch {
		case have != nil && have.At > ms:
			return list, false
		case text == "" && (have == nil || !have.Cloud):
			return list, false
		case have != nil && have.Cloud && have.Text == text:
			return list, false
		}
		list, _ = without(list, chat)
		if text != "" {
			list = append(list, Draft{Chat: chat, Name: name, Text: text, At: ms, Cloud: true})
		}
		changed = true
		return list, true
	})
	return changed, err
}

func without(list []Draft, chat string) ([]Draft, bool) {
	n := len(list)
	list = slices.DeleteFunc(list, func(d Draft) bool { return d.Chat == chat })
	return list, len(list) != n
}

// change runs edit on what the file holds now, under the lock every process
// changing it takes, and writes what edit returns when it says it changed.
// A file that can't be read or understood is left as it is.
func (s *Store) change(edit func([]Draft) ([]Draft, bool)) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	list, err := s.List()
	if err != nil {
		return err
	}
	list, changed := edit(list)
	if !changed {
		return nil
	}
	if list == nil {
		list = []Draft{}
	}
	data, err := json.Marshal(stored{Drafts: list})
	if err != nil {
		return err
	}
	return fsutil.WriteAtomic(s.path, "", 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(append(data, '\n'))
		return err
	})
}
