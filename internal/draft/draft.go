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
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
)

// File is the drafts' name in an account's bookkeeping folder.
const File = "drafts.json"

// Draft is the message that waits in one chat.
type Draft struct {
	Chat    string `json:"chat"` // the chat's ID, as the tool's `chats` lists it
	Name    string `json:"name"` // the chat's name when the draft was written
	Text    string `json:"text"` // the message, or the file's caption
	File    string `json:"file,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"` // message ID being replied to (quoted), or ""
	At      int64  `json:"at"`                 // when it was last written, unix ms
	// Cloud: it is the chat's draft on the messenger too, which the
	// account's other devices show (tgcli's, without a file).
	Cloud bool `json:"cloud,omitempty"`
}

// Rev is the draft's revision: it is another as soon as what the draft
// sends is, its text, its file or what it replies to, and the same for the
// same draft written again. A draft is sent or changed by the revision that
// was shown (`draft send <id> --rev`), so that one replaced meanwhile, by the
// sync or another program, is never sent in its place.
func (d Draft) Rev() string {
	raw := d.Chat + "\x00" + d.File + "\x00" + d.Text
	if d.ReplyTo != "" {
		raw += "\x00" + d.ReplyTo
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// ErrChanged is what a change asked for a revision of a draft (Draft.Rev)
// answers when the chat's draft is another by now: nothing was done.
var ErrChanged = errors.New("the draft changed since it was read")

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
	slices.SortStableFunc(st.Drafts, func(a, b Draft) int { return cmp.Compare(b.At, a.At) })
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
	_, replaced, err = s.SetIf(d, "")
	return replaced, err
}

// SetIf is Set for an edit of the draft that was read: with rev, d is saved
// only if the chat's draft is still that revision (Draft.Rev). One that is
// another by now, or gone, stays as it is, and SetIf answers ErrChanged.
// The check and the saving are one change under the file's lock, so
// nothing can replace the draft between them. Was is the draft d replaced,
// for a tool that must put it back when the messenger refuses the edit.
func (s *Store) SetIf(d Draft, rev string) (was Draft, replaced bool, err error) {
	changed := false
	err = s.change(func(list []Draft) ([]Draft, bool) {
		was, replaced = of(list, d.Chat)
		if rev != "" && (!replaced || was.Rev() != rev) {
			changed = true
			return list, false
		}
		list, _ = without(list, d.Chat)
		return append(list, d), true
	})
	if err == nil && changed {
		return was, false, ErrChanged
	}
	return was, replaced, err
}

// Delete removes the chat's draft; ok is false when it has none.
func (s *Store) Delete(chat string) (ok bool, err error) {
	_, ok, err = s.Take(chat, "")
	return ok, err
}

// Take removes the chat's draft and returns it: what `draft send` does
// before it sends, so that a draft asked for twice at once goes out once.
// With rev, only that revision of it (Draft.Rev) is taken: one that is
// another by now stays as it is, and Take answers it with ErrChanged. The
// check and the taking are one change under the file's lock, so nothing
// can replace the draft between them.
func (s *Store) Take(chat, rev string) (d Draft, ok bool, err error) {
	changed := false
	err = s.change(func(list []Draft) ([]Draft, bool) {
		d, ok = of(list, chat)
		if ok && rev != "" && d.Rev() != rev {
			changed = true
			return list, false
		}
		list, _ = without(list, chat)
		return list, ok
	})
	if err == nil && changed {
		return d, false, ErrChanged
	}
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
	return s.SeenUnless(chat, name, text, at, nil)
}

// SeenUnless is Seen, unless newer, asked under the file's lock, says the
// draft changed since the messenger said it: a draft taken away leaves no
// time here to hold an older word against. A writer that newer knows of
// says so before it writes, so either this comes first and its change is
// written over it, or newer is true.
func (s *Store) SeenUnless(chat, name, text string, at time.Time, newer func() bool) (changed bool, err error) {
	return s.SeenReplyUnless(chat, name, text, "", at, newer)
}

// SeenReplyUnless is SeenUnless with an optional quoted reply target ID.
func (s *Store) SeenReplyUnless(chat, name, text, replyTo string, at time.Time, newer func() bool) (changed bool, err error) {
	ms := at.UnixMilli()
	err = s.change(func(list []Draft) ([]Draft, bool) {
		if newer != nil && newer() {
			return list, false
		}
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
		case have != nil && have.Cloud && have.Text == text && have.ReplyTo == replyTo:
			return list, false
		}
		list, _ = without(list, chat)
		if text != "" {
			list = append(list, Draft{Chat: chat, Name: name, Text: text, ReplyTo: replyTo, At: ms, Cloud: true})
		}
		changed = true
		return list, true
	})
	return changed, err
}

// of is the chat's draft in list.
func of(list []Draft, chat string) (d Draft, ok bool) {
	for _, one := range list {
		if one.Chat == chat {
			d, ok = one, true
		}
	}
	return d, ok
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
	unlock, err := fsutil.Lock(s.path)
	if err != nil {
		return err
	}
	defer unlock()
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
	return fsutil.WriteFile(s.path, "", 0o600, append(data, '\n'))
}
