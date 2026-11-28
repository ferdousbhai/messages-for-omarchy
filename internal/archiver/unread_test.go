package archiver

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// readOn is the receipt WhatsApp sends when you read chat on one of your
// own devices.
func readOn(chat string, kind types.ReceiptType, device uint16) *events.Receipt {
	c, _ := types.ParseJID(chat)
	own, _ := types.ParseJID(me)
	own.Device = device
	return &events.Receipt{
		MessageSource: types.MessageSource{Chat: c, Sender: own, IsFromMe: true},
		Type:          kind,
		Timestamp:     time.Now(),
	}
}

func TestUnreadFollowsWhatYouHaveSeen(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	unread := func() int { return a.Unread(ctx) }

	// History the phone sends isn't news.
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", dana, false, t0, text("old"))))
	if n := unread(); n != 0 {
		t.Fatalf("history counted as unread: %d", n)
	}

	a.handle(live(dana, dana, "M1", false, t0+10, text("Hi")))
	a.handle(live(dana, dana, "M2", false, t0+20, text("there")))
	a.handle(live(group, dana, "G1", false, t0+30, text("anyone?")))
	if n := unread(); n != 2 {
		t.Fatalf("two chats have unread messages, counted %d", n)
	}

	// Read on the phone, with read receipts off.
	a.handle(readOn(dana, types.ReceiptTypeReadSelf, 0))
	if n := unread(); n != 1 {
		t.Fatalf("after reading one chat on the phone: %d", n)
	}
	// Someone else reading your message says nothing about you.
	theirs := readOn(group, types.ReceiptTypeRead, 0)
	theirs.IsFromMe = false
	a.handle(theirs)
	if n := unread(); n != 1 {
		t.Fatalf("another member's receipt cleared the chat: %d", n)
	}
	// Answering, from another of your devices, is having seen it.
	a.handle(live(group, me, "G2", true, t0+40, text("here")))
	if n := unread(); n != 0 {
		t.Fatalf("after answering: %d", n)
	}

	// Marked unread on the phone, then read in WhatsApp Web.
	g, _ := types.ParseJID(group)
	a.handle(&events.MarkChatAsRead{JID: g, Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(false)}})
	if n := unread(); n != 1 {
		t.Fatalf("marked unread: %d", n)
	}
	a.handle(readOn(group, types.ReceiptTypeRead, 3))
	if n := unread(); n != 0 {
		t.Fatalf("read on a linked device: %d", n)
	}

	// A restart remembers.
	a.handle(live(dana, dana, "M3", false, t0+50, text("ping")))
	a.Close()
	if again := loadUnread(ar.Root(), ar.TmpDir()); !again.chats[dana] || len(again.chats) != 1 {
		t.Fatalf("after a restart: %v", again.chats)
	}
}

func TestUnreadLeavesOutQuietChats(t *testing.T) {
	u := loadUnread(t.TempDir(), "")
	u.set(dana, true)
	u.set(group, true)
	muted := map[string]bool{group: true}
	if n := u.count(func(c string) bool { return muted[c] }); n != 1 {
		t.Fatalf("a muted chat counted: %d", n)
	}
	// Unmuted: the count is asked again only once the set changes or the
	// last one is old.
	delete(muted, group)
	if n := u.count(func(c string) bool { return muted[c] }); n != 1 {
		t.Fatalf("counted again too soon: %d", n)
	}
	u.countedAt = time.Now().Add(-2 * recount)
	if n := u.count(func(c string) bool { return muted[c] }); n != 2 {
		t.Fatalf("an old count kept: %d", n)
	}
}
