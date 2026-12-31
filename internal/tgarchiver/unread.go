package tgarchiver

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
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
	// Last is when the newest message known from someone else was sent, in
	// unix seconds: what orders the unread chats for the bar.
	Last int64 `json:"last,omitempty"`
}

// unread is the read state of the chats that are saved: what the bar widget
// lights up for. It is Telegram's own account of it, set from the chat list
// at each start and kept current from the read, mute and archive events.
// Nothing here marks a chat read by itself: that is the owner's to do, in a
// Telegram app or with `tgcli mark-read` (MarkRead). Kept in
// .tgcli/unread.json so a restart shows the same until the chat list is
// read, and so a command beside the sync can read it (SavedReadState).
type unread struct {
	mu        sync.Mutex
	path, tmp string
	chats     map[tgexport.PeerID]*chatRead
	dirty     bool
	dirtyCh   chan struct{}
	onChange  func()
	// changed is when an event last changed each chat's state in this run:
	// a chat list read from before then says the chat as it was (seed).
	changed map[tgexport.PeerID]time.Time
}

func loadUnread(path, tmp string) (*unread, error) {
	u := &unread{path: path, tmp: tmp, chats: map[tgexport.PeerID]*chatRead{}, dirtyCh: make(chan struct{}, 1)}
	if err := fsutil.ReadJSON(path, &u.chats); err != nil {
		return nil, err
	}
	return u, nil
}

func (u *unread) markDirty() {
	u.dirty = true
	select {
	case u.dirtyCh <- struct{}{}:
	default:
	}
	if u.onChange != nil {
		u.onChange()
	}
}

// seed replaces everything with the chat list's account of the saved
// chats, read from listing on. Where the list came without a chat's newest
// message, when it was last written to stays as it was known. A chat an
// event changed since listing stays as the event left it: a message that
// came while the list was read is newer than what the list says of it.
func (u *unread) seed(states map[tgexport.PeerID]chatRead, listing time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	was := u.chats
	u.chats = make(map[tgexport.PeerID]*chatRead, len(states))
	for peer, s := range states {
		if old, ok := was[peer]; ok && s.Last == 0 {
			s.Last = old.Last
		}
		u.chats[peer] = &s
	}
	for peer, at := range u.changed {
		if at.Before(listing) {
			delete(u.changed, peer) // the list says it as it is now
		} else if old, ok := was[peer]; ok {
			u.chats[peer] = old
		}
	}
	u.markDirty()
}

// touched notes that an event changed the chat's state (mu held).
func (u *unread) touched(peer tgexport.PeerID) {
	if u.changed == nil {
		u.changed = map[tgexport.PeerID]time.Time{}
	}
	u.changed[peer] = time.Now()
}

// change applies f to a chat's state, if the chat is one that is saved.
func (u *unread) change(peer tgexport.PeerID, f func(c *chatRead)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c, ok := u.chats[peer]; ok {
		f(c)
		u.markDirty()
		u.touched(peer)
	}
}

// incoming notes a message from someone else, sent at sent and just saved:
// its chat (new to the list, if need be) is unread unless it was read past
// that message.
func (u *unread) incoming(peer tgexport.PeerID, id int, sent time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	c, ok := u.chats[peer]
	if !ok {
		c = &chatRead{}
		u.chats[peer] = c
	}
	u.touched(peer)
	dirty := false
	if at := unixOrZero(sent); at > c.Last {
		c.Last, dirty = at, true
	}
	if id > c.ReadMax && !c.Unread {
		c.Unread, dirty = true, true
	}
	if dirty {
		u.markDirty()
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

// listed is the chats on Telegram's list as last known: the list's at the
// last comparison, and those a message came to since.
func (u *unread) listed() map[tgexport.PeerID]bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make(map[tgexport.PeerID]bool, len(u.chats))
	for peer := range u.chats {
		out[peer] = true
	}
	return out
}

// forget drops a chat that is gone.
func (u *unread) forget(peer tgexport.PeerID) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.chats[peer]; ok {
		delete(u.chats, peer)
		u.markDirty()
	}
	delete(u.changed, peer)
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

// list is the chats that are unread, leaving out the muted and the
// archived: the one written to last first.
func (u *unread) list(now time.Time) []tgexport.PeerID {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []tgexport.PeerID
	for peer, c := range u.chats {
		if (c.Unread || c.Mark) && !c.Archived && c.MuteUntil <= now.Unix() {
			out = append(out, peer)
		}
	}
	slices.SortFunc(out, func(a, b tgexport.PeerID) int {
		return cmp.Or(cmp.Compare(u.chats[b].Last, u.chats[a].Last), strings.Compare(string(a), string(b)))
	})
	return out
}

// last is when the chat was last written to by someone else, as far as is
// known (unix seconds, else 0).
func (u *unread) last(peer tgexport.PeerID) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c, ok := u.chats[peer]; ok {
		return c.Last
	}
	return 0
}

// readState is how far Telegram knows the chat read, and whether it carries
// the manual "mark as unread".
func (u *unread) readState(peer tgexport.PeerID) (readMax int, marked bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if c, ok := u.chats[peer]; ok {
		return c.ReadMax, c.Mark
	}
	return 0, false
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
	err = fsutil.WriteFile(u.path, u.tmp, 0o600, data)
	u.dirty = err != nil
}

// loud is the chats holding messages the account has not read, the one
// written to last first, leaving out the ones muted or in the archive and
// the ones the Screener holds back or refused.
func (a *Archiver) loud() []tgexport.PeerID {
	peers := a.unread.list(time.Now())
	return slices.DeleteFunc(peers, func(peer tgexport.PeerID) bool { return !a.let(peer) })
}

// Unread is how many saved chats hold messages the account has not read,
// leaving out the ones muted or in the archive and the ones in the Screener.
func (a *Archiver) Unread() int { return len(a.loud()) }

// UnreadChats is those chats by name, the one written to last first: for
// the bar. Nothing is asked of
// Telegram for it.
func (a *Archiver) UnreadChats() []Named { return a.named(a.loud()) }

// ReadState returns the live unread, quiet (unread and muted or archived at
// now), and archived chat sets directly from the running archiver's memory.
func (a *Archiver) ReadState(now time.Time) (unread, quiet, archived map[tgexport.PeerID]bool) {
	a.unread.mu.Lock()
	defer a.unread.mu.Unlock()
	return readStateFrom(a.unread.chats, now)
}

// SavedReadState reads .tgcli/unread.json once and returns the unread,
// quiet (unread and muted or archived at now), and archived chat sets.
func SavedReadState(root string, now time.Time) (unread, quiet, archived map[tgexport.PeerID]bool, err error) {
	u, err := loadUnread(filepath.Join(root, metaDir, "unread.json"), "")
	if err != nil {
		return nil, nil, nil, err
	}
	unread, quiet, archived = readStateFrom(u.chats, now)
	return unread, quiet, archived, nil
}

func readStateFrom(chats map[tgexport.PeerID]*chatRead, now time.Time) (unread, quiet, archived map[tgexport.PeerID]bool) {
	unread, quiet, archived = map[tgexport.PeerID]bool{}, map[tgexport.PeerID]bool{}, map[tgexport.PeerID]bool{}
	nowUnix := now.Unix()
	for peer, c := range chats {
		if c.Archived {
			archived[peer] = true
		}
		if c.Unread || c.Mark {
			unread[peer] = true
			if c.Archived || c.MuteUntil > nowUnix {
				quiet[peer] = true
			}
		}
	}
	return unread, quiet, archived
}
