package tgarchiver

import (
	"path/filepath"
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
// date, or none as of date (asOf where Telegram gave no time). Only a saved
// chat has a draft here.
func (a *Archiver) draftSeen(peer tg.PeerID, text string, date, asOf time.Time) {
	chat := StorePeer(peer)
	info, ok := a.store.Info(chat)
	if !ok {
		return
	}
	if date.IsZero() {
		date = asOf
	}
	name := info.Name
	if info.Type == tgexport.ChatSavedMessages {
		name = "Saved Messages"
	}
	if _, err := a.drafts.Seen(string(chat), name, text, date); err != nil {
		a.logf("note: the draft of %s as Telegram has it was not written down: %v", name, err)
	}
}

// DraftSeen is what Telegram said a chat's draft is when a command asked it
// for that chat alone (`draft send`, before it sends).
func (a *Archiver) DraftSeen(peer tg.PeerID, text string, date time.Time) {
	a.draftSeen(peer, text, date, date)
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
