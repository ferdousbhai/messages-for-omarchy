package tgarchiver

import (
	"context"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

// A chat list read from before a draft changed says the draft as it was:
// the change, taken in while the list was read, stays. Here the phone took
// Sam's draft away while the list, read just before, still had it; it gives
// the draft the time it was written, older than its going, and nothing is
// left here to hold that time against. The next list says what Telegram has
// then.
func TestAChatListFromBeforeADraftChangeLeavesTheChange(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 1, "lunch?")))
	written := time.Now().Add(-time.Minute)
	f.handle(tg.DraftChanged{Peer: sam, Text: "see you there", Date: written})
	chat := string(StorePeer(sam))
	if d, ok, _ := f.a.Drafts().Get(chat); !ok || d.Text != "see you there" {
		t.Fatalf("the draft is %+v (%v)", d, ok)
	}

	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 1, Draft: "see you there", DraftDate: written}}
	f.conn.listing = func() { f.handle(tg.DraftChanged{Peer: sam}) }
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d, ok, _ := f.a.Drafts().Get(chat); ok {
		t.Errorf("the list read before the draft went brought it back: %q", d.Text)
	}

	f.conn.listing = nil
	f.conn.dialogs[0].Draft, f.conn.dialogs[0].DraftDate = "on second thought", time.Now()
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d, ok, _ := f.a.Drafts().Get(chat); !ok || d.Text != "on second thought" {
		t.Errorf("the next list's draft is not written down: %+v (%v)", d, ok)
	}
}

// A Reconcile that starts after a local draft is written to disk but before
// SaveDraft finishes on Telegram sees Telegram's older empty draft; holding
// DraftWriting across the RPC prevents Reconcile from erasing the local draft.
func TestReconcileDuringInFlightDraftWriteKeepsLocalDraft(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 1, "lunch?")))
	peer := StorePeer(sam)
	chat := string(peer)

	done := f.a.DraftWriting(peer)
	if _, err := f.a.Drafts().Set(draft.Draft{
		Chat: chat, Name: "Sam Lee", Text: "from the computer", At: time.Now().Add(-time.Second).UnixMilli(), Cloud: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 1, Draft: ""}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	done()
	if d, ok, _ := f.a.Drafts().Get(chat); !ok || d.Text != "from the computer" {
		t.Fatalf("Reconcile erased an in-flight draft write: %+v (%v)", d, ok)
	}
}
