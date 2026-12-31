package archiver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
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
	unread := func() int { return unreadCount(a, ctx) }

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
	if again := must(loadUnread(ar.Root(), ar.TmpDir())); again.order[dana] == 0 || len(again.order) != 1 {
		t.Fatalf("after a restart: %v", again.order)
	}
}

func TestUnreadLeavesOutQuietChats(t *testing.T) {
	u := must(loadUnread(t.TempDir(), ""))
	u.set(dana, true, time.Time{})
	u.set(group, true, time.Time{})
	muted := map[string]bool{group: true}
	if n := len(u.list(func(c string) bool { return muted[c] })); n != 1 {
		t.Fatalf("a muted chat counted: %d", n)
	}
	// Unmuted: the count is asked again only once the set changes or the
	// last one is old.
	delete(muted, group)
	if n := len(u.list(func(c string) bool { return muted[c] })); n != 1 {
		t.Fatalf("counted again too soon: %d", n)
	}
	u.countedAt = time.Now().Add(-2 * recount)
	if n := len(u.list(func(c string) bool { return muted[c] })); n != 2 {
		t.Fatalf("an old count kept: %d", n)
	}
}

// The bar names the unread chats, the one written to last first, and a
// restart keeps that order.
func TestUnreadChatsAreNamedLatestFirst(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	if got := unreadChats(a, ctx); len(got) != 0 {
		t.Fatalf("unread chats before any message: %v", got)
	}
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", dana, false, t0, text("old"))))
	a.handle(live(dana, dana, "M1", false, t0+10, text("Hi")))
	a.handle(live(group, dana, "G1", false, t0+20, text("anyone?")))
	want := func(when string, names ...string) {
		t.Helper()
		var got []string
		for _, c := range unreadChats(a, ctx) {
			got = append(got, c.Name)
		}
		if !slices.Equal(got, names) {
			t.Fatalf("%s: unread chats %q, want %q", when, got, names)
		}
	}
	want("the group was written to last", "Maya", "Dana Putri")
	// One more message in a chat already unread moves it up.
	a.handle(live(dana, dana, "M2", false, t0+30, text("there?")))
	want("then Dana wrote again", "Dana Putri", "Maya")

	a.Close()
	again := must(loadUnread(ar.Root(), ar.TmpDir()))
	if got := again.list(func(string) bool { return false }); !slices.Equal(got, []string{dana, group}) {
		t.Fatalf("after a restart: %v", got)
	}
	// Read: gone from the names too.
	a2, _ := newTestArchiver(t)
	a2.handle(live(dana, dana, "M1", false, t0+10, text("Hi")))
	a2.handle(readOn(dana, types.ReceiptTypeReadSelf, 0))
	if got := unreadChats(a2, ctx); len(got) != 0 {
		t.Fatalf("a chat that was read is still named: %v", got)
	}
}

// The sync writes down which unread chats are muted or archived, for a
// command beside it to say so: the bar does not count those.
func TestQuietUnreadChatsAreWrittenDown(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".wacli"), 0o700); err != nil {
		t.Fatal(err)
	}
	u := must(loadUnread(root, ""))
	u.set(dana, true, time.Time{})
	u.set(group, true, time.Time{})
	muted := map[string]bool{}
	quiet := func(c string) bool { return muted[c] }
	u.saveQuiet(quietPath(root), quiet)
	if got := must(QuietSaved(root)); len(got) != 0 {
		t.Fatalf("quiet with nothing muted: %v", got)
	}
	// The group is muted on the phone: seen when the count is next asked for.
	muted[group] = true
	u.countedAt = time.Now().Add(-2 * recount)
	u.saveQuiet(quietPath(root), quiet)
	if got := must(QuietSaved(root)); len(got) != 1 || !got[group] {
		t.Fatalf("quiet %v, want the muted group", got)
	}
	// Read: it is no longer an unread chat that is quiet.
	u.set(group, false, time.Time{})
	u.saveQuiet(quietPath(root), quiet)
	if got := must(QuietSaved(root)); len(got) != 0 {
		t.Fatalf("quiet after it was read: %v", got)
	}
}
