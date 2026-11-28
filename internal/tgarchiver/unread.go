package tgarchiver

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// chatRead is what Telegram says of one chat's read state for the account.
type chatRead struct {
	Unread    bool  `json:"unread,omitempty"`     // it holds messages not read on any device
	Mark      bool  `json:"mark,omitempty"`       // the manual "mark as unread"
	ReadMax   int   `json:"read_max,omitempty"`   // read up to this message id
	MuteUntil int64 `json:"mute_until,omitempty"` // unix seconds; 0 when not muted
	Archived  bool  `json:"archived,omitempty"`
}

// unread is the read state of the chats that are saved: what the bar widget
// lights up for. It is Telegram's own account of it, set from the chat list
// at each start and kept current from the read, mute and archive events.
// Nothing here ever marks a chat read: that is the owner's to do, in a
// Telegram app. Kept in .tgcli/unread.json so a restart shows the same
// until the chat list is read.
type unread struct {
	mu        sync.Mutex
	path, tmp string
	chats     map[tgexport.PeerID]*chatRead
	dirty     bool
}

func loadUnread(path, tmp string) *unread {
	u := &unread{path: path, tmp: tmp, chats: map[tgexport.PeerID]*chatRead{}}
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &u.chats) != nil {
			u.chats = map[tgexport.PeerID]*chatRead{}
		}
	}
	return u
}

// seed replaces everything with the chat list's account of the saved
// chats.
func (u *unread) seed(states map[tgexport.PeerID]chatRead) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.chats = make(map[tgexport.PeerID]*chatRead, len(states))
	for peer, s := range states {
		u.chats[peer] = &s
	}
	u.dirty = true
}

// change applies f to a chat's state, if the chat is one that is saved.
func (u *unread) change(peer tgexport.PeerID, f func(c *chatRead)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c, ok := u.chats[peer]; ok {
		f(c)
		u.dirty = true
	}
}

// incoming notes a message from someone else, just saved: its chat (new to
// the list, if need be) is unread unless it was read past that message.
func (u *unread) incoming(peer tgexport.PeerID, id int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	c, ok := u.chats[peer]
	if !ok {
		c = &chatRead{}
		u.chats[peer] = c
	}
	if id > c.ReadMax && !c.Unread {
		c.Unread, u.dirty = true, true
	}
}

// read: the account read the chat up to maxID on some device, and Telegram
// counts still messages unread after it.
func (u *unread) read(peer tgexport.PeerID, maxID, still int) {
	u.change(peer, func(c *chatRead) {
		c.ReadMax = max(c.ReadMax, maxID)
		c.Unread = still > 0
		if still == 0 {
			c.Mark = false // reading a chat takes its mark away too
		}
	})
}

func (u *unread) mark(peer tgexport.PeerID, on bool) {
	u.change(peer, func(c *chatRead) { c.Mark = on })
}

func (u *unread) mute(peer tgexport.PeerID, until time.Time) {
	u.change(peer, func(c *chatRead) { c.MuteUntil = unixOrZero(until) })
}

func (u *unread) archive(peer tgexport.PeerID, archived bool) {
	u.change(peer, func(c *chatRead) { c.Archived = archived })
}

// count is how many chats are unread, leaving out the muted and the
// archived.
func (u *unread) count(now time.Time) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, c := range u.chats {
		if (c.Unread || c.Mark) && !c.Archived && c.MuteUntil <= now.Unix() {
			n++
		}
	}
	return n
}

func (u *unread) save() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.dirty {
		return
	}
	data, err := json.Marshal(u.chats)
	if err != nil {
		return
	}
	err = fsutil.WriteAtomic(u.path, u.tmp, 0o600, func(w *bufio.Writer) error {
		_, err := w.Write(data)
		return err
	})
	u.dirty = err != nil
}

// Unread is how many saved chats hold messages the account has not read,
// leaving out the ones muted or in the archive.
func (a *Archiver) Unread() int { return a.unread.count(time.Now()) }
