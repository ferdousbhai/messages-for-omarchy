package sigexport

import (
	"bytes"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
)

// A chat deleted whole: its messages and its frame go, its recipient and
// every other chat stay, and a stop before the fold finishes it at the
// next start.
func TestAChatIsRemovedWhole(t *testing.T) {
	for _, crash := range []bool{false, true} {
		s := newStore(t, false)
		noor := &backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
			Aci: bytes.Repeat([]byte{4}, 16), ProfileGivenName: new("Noor"), ProfileSharing: true,
			Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
		}}}
		rid, err := s.AddRecipient(noor)
		must(t, err)
		other := &backuppb.Chat{RecipientId: rid}
		cid, err := s.AddChat(other)
		must(t, err)
		kept := msg(t0+3, "still here")
		kept.ChatId, kept.AuthorId = cid, rid
		for _, it := range []*backuppb.ChatItem{msg(t0+1, "one"), msg(t0+2, "two"), kept} {
			if _, err := s.Append(it); err != nil {
				t.Fatal(err)
			}
		}
		// A change to the chat's frame that waits is replaced by its removal.
		must(t, s.UpdateChat(1, func(c *backuppb.Chat) bool { c.Archived = true; return true }))

		gone, err := s.RemoveItems([]ItemKey{{2, t0 + 1}, {2, t0 + 2}, {2, 99}})
		if err != nil || len(gone) != 2 || gone[0].GetStandardMessage().GetText().GetBody() != "one" {
			t.Fatalf("removed %v: %v", gone, err)
		}
		if again, err := s.RemoveItems([]ItemKey{{2, t0 + 1}}); err != nil || len(again) != 0 {
			t.Errorf("removing it again: %v %v", again, err)
		}
		must(t, s.RemoveChat(1))
		if _, ok := s.Chat(1); ok {
			t.Error("the chat is still there")
		}
		if _, ok := s.ChatOf(2); ok {
			t.Error("its recipient still has it")
		}
		if err := s.RemoveChat(1); err == nil {
			t.Error("a chat removed twice")
		}
		if len(s.Chats()) != 1 || s.Chats()[0].Chat.Id != cid {
			t.Errorf("chats: %+v", s.Chats())
		}

		h := head()
		want := rendered(t, append(append([]*backuppb.Frame{h[0], h[1], h[2], h[4]},
			&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: noor}},
			&backuppb.Frame{Item: &backuppb.Frame_Chat{Chat: other}}), items(kept)...))
		r := s
		if crash {
			s.f.Close() // the process is gone before the fold
			s.f = nil
			r = open(t, s.Root(), false)
		} else {
			must(t, s.Flush(true))
		}
		if got := read(t, r); got != want {
			t.Errorf("crash=%v\n got: %s\nwant: %s", crash, got, want)
		}
		valid(t, r.MainPath())
		if r.Pending() != 0 || r.Has(ItemKey{2, t0 + 1}) || len(r.Chats()) != 1 || len(r.Recipients()) != 3 {
			t.Errorf("crash=%v: pending %d, chats %+v, %d recipients", crash, r.Pending(), r.Chats(), len(r.Recipients()))
		}
		// A new chat with the same person is a chat of its own.
		id, err := r.AddChat(&backuppb.Chat{RecipientId: 2})
		if err != nil || id == cid {
			t.Errorf("a new chat with Sam: %d %v", id, err)
		}
	}
}

// The id of a chat that was removed is never given to another, even when
// it was the newest, and the file no longer says it was ever given.
func TestARemovedChatsIDIsNotGivenAgain(t *testing.T) {
	s := newStore(t, false) // chat 1, with Sam
	must(t, s.RemoveChat(1))
	must(t, s.Flush(true))
	id, err := s.AddChat(&backuppb.Chat{RecipientId: 2})
	if err != nil || id != 2 {
		t.Fatalf("a new chat with Sam: %d %v", id, err)
	}
	must(t, s.RemoveChat(2))
	must(t, s.Flush(true))
	s.Close()
	r := open(t, s.Root(), false)
	if id, err := r.AddChat(&backuppb.Chat{RecipientId: 2}); err != nil || id != 3 {
		t.Errorf("after a restart: %d %v", id, err)
	}
}
