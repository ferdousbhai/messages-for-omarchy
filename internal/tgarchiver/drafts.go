package tgarchiver

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
)

// A chat's draft on Telegram is the account's: every device of it shows the
// same one. The drafts file (internal/draft) holds them as this computer
// last saw them, so that `tgcli draft list` and the Messages app read a
// file and ask Telegram nothing. What another device drafts or takes away
// comes as an event while the sync runs, and with the chat list at each
// comparison (Reconcile) for what happened while nothing ran.

// OpenDrafts is the drafts of the account whose folder is root, for the
// `draft` command.
func OpenDrafts(root string) *draft.Store { return draft.Open(filepath.Join(root, metaDir)) }

// Drafts is the account's drafts.
func (a *Archiver) Drafts() *draft.Store { return a.drafts }

// draftSeen takes what Telegram says a chat's draft is: text written at
// date, or none as of date (asOf where Telegram gave no time), unless newer
// says the draft changed since (see draftTimes). Only a saved chat has a
// draft here.
func (a *Archiver) draftSeen(peer tg.PeerID, text string, date, asOf time.Time, newer func() bool) {
	chat := StorePeer(peer)
	info, ok := a.store.Info(chat)
	if !ok {
		return
	}
	if date.IsZero() {
		date = asOf
	}
	name := chatName(info)
	if _, err := a.drafts.SeenUnless(string(chat), name, text, date, newer); err != nil {
		a.logf("note: the draft of %s as Telegram has it was not written down: %v", name, err)
	}
}

// DraftSeen is what Telegram said a chat's draft is when a command asked it
// for that chat alone (`draft send`, before it sends).
func (a *Archiver) DraftSeen(peer tg.PeerID, text string, date time.Time) {
	a.redrafted.touch(StorePeer(peer))
	a.draftSeen(peer, text, date, date, nil)
}

// DraftWritten notes that a command through the sync is about to write the
// chat's draft, or take it away: see draftTimes.
func (a *Archiver) DraftWritten(chat tgexport.PeerID) { a.redrafted.touch(chat) }

// draftTimes are when each chat's draft last changed in this run, by an
// event or a command, noted before it is written. A chat list read that
// began before then says a draft that was, not the one there is:
// Telegram's chat list gives a draft the time it was written, and a draft
// taken away leaves nothing here to hold that time against, so the list
// would bring it back. Whether it did is asked under the lock of the
// drafts' file (draft.Store.SeenUnless), so a change that comes between
// the asking and the writing is never written over.
type draftTimes struct {
	mu sync.Mutex
	at map[tgexport.PeerID]time.Time
}

func (d *draftTimes) touch(chat tgexport.PeerID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.at == nil {
		d.at = map[tgexport.PeerID]time.Time{}
	}
	d.at[chat] = time.Now()
}

// since reports whether the chat's draft changed at or after t.
func (d *draftTimes) since(chat tgexport.PeerID, t time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.at[chat]
	return ok && !at.Before(t)
}

// cloudDrafts is the chats whose draft here is one Telegram had.
func (a *Archiver) cloudDrafts() map[tgexport.PeerID]bool {
	list, _ := a.drafts.List()
	out := map[tgexport.PeerID]bool{}
	for _, d := range list {
		if d.Cloud {
			out[tgexport.PeerID(d.Chat)] = true
		}
	}
	return out
}
