package tgarchiver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/fsutil"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// expiring is a message sent under an auto-delete timer: it is in its chat
// folder only until At, as it is in Telegram only until then.
type expiring struct {
	Chat tgexport.PeerID `json:"chat"`
	ID   int64           `json:"id"`
	At   int64           `json:"at"` // unix seconds: when it was sent plus its timer
	// Gone is when it was removed, or arrived with its time already up. It
	// is remembered for rememberGone so that it can't come back.
	Gone int64 `json:"gone,omitempty"`
}

// rememberGone is how long a removed message's id is remembered, so that a
// copy arriving later (a batch delivered again, a page of history fetched a
// moment before Telegram removed it) writes nothing.
const rememberGone = 7 * 24 * time.Hour

// expireEvery is how often a running sync removes what is due, and clockNow
// reads the current time (variables for tests).
var (
	expireEvery = 30 * time.Second
	clockNow    = time.Now
)

// expiries is .tgcli/expiring.json: the messages with an auto-delete timer
// that are in the chat folders and when each goes, kept on disk so that a
// restart, a crash or the computer being off loses none. Telegram sends a
// delete when a timer runs out, but only to a client that is connected or
// can still be replayed what it missed: this list does not depend on it.
type expiries struct {
	path, tmp string
	logf      func(string, ...any)

	mu    sync.Mutex
	items map[string]*expiring
	dirty bool
}

func loadExpiries(path, tmp string, logf func(string, ...any)) *expiries {
	x := &expiries{path: path, tmp: tmp, logf: logf, items: map[string]*expiring{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return x
	}
	var list []*expiring
	if err := json.Unmarshal(data, &list); err != nil {
		// As the download queue does: kept to look at, and the sync goes on.
		aside := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		logf("warning: %s unreadable (%v); moved to %s: messages with a timer saved so far are removed only when Telegram says so", path, err, aside)
		_ = os.Rename(path, aside)
		return x
	}
	for _, e := range list {
		x.items[mediaKey(e.Chat, e.ID)] = e
	}
	return x
}

// note records when a message goes, and reports whether that was news. The
// first record stands.
func (x *expiries) note(chat tgexport.PeerID, id, at int64) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, ok := x.items[mediaKey(chat, id)]; ok {
		return false
	}
	x.items[mediaKey(chat, id)] = &expiring{Chat: chat, ID: id, At: at}
	x.dirty = true
	return true
}

// gone reports a message removed when its time was up.
func (x *expiries) gone(chat tgexport.PeerID, id int64) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[mediaKey(chat, id)]
	return ok && e.Gone != 0
}

// drop records that the message is gone from its folder, or never entered.
func (x *expiries) drop(chat tgexport.PeerID, id int64, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.items[mediaKey(chat, id)]
	if !ok {
		e = &expiring{Chat: chat, ID: id}
		x.items[mediaKey(chat, id)] = e
	}
	e.Gone, x.dirty = now.Unix(), true
}

// forgetChat drops a chat's messages from the list: the chat is gone.
func (x *expiries) forgetChat(chat tgexport.PeerID) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for k, e := range x.items {
		if e.Chat == chat {
			delete(x.items, k)
			x.dirty = true
		}
	}
}

// due lists the messages whose time is up at now, and forgets the ones gone
// for longer than rememberGone.
func (x *expiries) due(now time.Time) []expiring {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []expiring
	for k, e := range x.items {
		switch {
		case e.Gone != 0:
			if now.Sub(time.Unix(e.Gone, 0)) > rememberGone {
				delete(x.items, k)
				x.dirty = true
			}
		case e.At <= now.Unix():
			out = append(out, *e)
		}
	}
	return out
}

// flush writes the list if it changed. On failure it stays marked, so the
// next flush tries again.
func (x *expiries) flush() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.dirty {
		return
	}
	list := make([]*expiring, 0, len(x.items))
	for _, e := range x.items {
		list = append(list, e)
	}
	err := fsutil.WriteAtomic(x.path, x.tmp, 0o600, func(w *bufio.Writer) error {
		return json.NewEncoder(w).Encode(list)
	})
	if err != nil {
		x.logf("warning: saving %s: %v", x.path, err)
		return
	}
	x.dirty = false
}

// expire removes the messages whose auto-delete time is up: each leaves
// result.json and its file the folder, as when Telegram's delete arrives.
// A removal that fails is tried again the next time.
func (a *Archiver) expire() {
	now := clockNow()
	byChat := map[tgexport.PeerID][]int64{}
	for _, x := range a.expiry.due(now) {
		byChat[x.Chat] = append(byChat[x.Chat], x.ID)
	}
	removed := 0
	for peer, ids := range byChat {
		if _, ok := a.store.Info(peer); ok {
			chat, err := a.store.Chat(peer)
			if err == nil {
				// Whether or not its chat is still being saved: the sender's
				// timer is not a setting of this tool's.
				err = a.remove(chat, ids)
			}
			if err != nil {
				a.logf("warning: removing messages whose time is up: %v", err)
				continue
			}
		}
		for _, id := range ids {
			a.expiry.drop(peer, id, now)
		}
		removed += len(ids)
	}
	a.expiry.flush()
	if removed > 0 {
		a.logf("%d messages reached their auto-delete time and were removed", removed)
	}
}

// flight is the history being fetched: a page is on its way for some time
// before it is saved, and a message deleted meanwhile must not be saved
// from it. The archiver's mu guards it.
type flight struct {
	peer   tgexport.PeerID
	ids    map[int64]bool
	upTo   int64
	shared bool // the chat's ids are of the account's one sequence
}

// gone reports whether message id of peer was deleted since the flight
// began. A nil flight has none.
func (f *flight) gone(peer tgexport.PeerID, id int64) bool {
	return f != nil && f.peer == peer && (f.ids[id] || id <= f.upTo)
}

// delete notes deleted ids: of peer, or ("") of the account's one sequence.
func (f *flight) delete(peer tgexport.PeerID, ids []int64) {
	if peer != f.peer && !(peer == "" && f.shared) {
		return
	}
	for _, id := range ids {
		f.ids[id] = true
	}
}

func (f *flight) deleteUpTo(peer tgexport.PeerID, id int64) {
	if peer == f.peer {
		f.upTo = max(f.upTo, id)
	}
}

// inFlight applies f to the flight under way, if there is one.
func (a *Archiver) inFlight(f func(*flight)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.flight != nil {
		f(a.flight)
	}
}

// takeOff begins a flight for peer; the func it returns ends it.
func (a *Archiver) takeOff(peer tgexport.PeerID) (land func()) {
	a.mu.Lock()
	a.flight = &flight{peer: peer, ids: map[int64]bool{}, shared: !peer.OwnSequence()}
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		a.flight = nil
		a.mu.Unlock()
	}
}
