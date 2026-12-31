package archiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
)

const (
	stranger = "6284444444444@s.whatsapp.net"
	newGroup = "120363000000000002@g.us"
)

func unreadCount(a *Archiver, ctx context.Context) int {
	n, _ := a.Unread(ctx)
	return n
}

func unreadChats(a *Archiver, ctx context.Context) []Named {
	_, chats := a.Unread(ctx)
	return chats
}

func namesOf(list []Named) []string {
	var out []string
	for _, c := range list {
		out = append(out, c.Name)
	}
	return out
}

// A chat someone you don't know begins waits in the Screener instead of
// counting as unread; someone in the address book, and what history brings,
// never does.
func TestStrangersWaitInTheScreener(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()

	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", stranger, false, t0, text("old"))))
	a.handle(live(dana, dana, "M1", false, t0+10, text("Hi")))              // in the address book
	a.handle(live(group, stranger, "G1", false, t0+20, text("anyone?")))    // a chat the phone had
	a.handle(live(stranger, stranger, "S1", false, t0+30, text("hello")))   // nobody you know
	a.handle(live(newGroup, stranger, "N1", false, t0+40, text("welcome"))) // a group you were added to

	if got := namesOf(unreadChats(a, ctx)); !slices.Equal(got, []string{"Maya", "Dana Putri"}) {
		t.Fatalf("unread chats %q: only the two you know count", got)
	}
	if n := unreadCount(a, ctx); n != 2 {
		t.Fatalf("unread %d, want 2", n)
	}
	waiting := a.WaitingChats()
	if len(waiting) != 2 || waiting[0].At != t0+40 || waiting[1].At != t0+30 {
		t.Fatalf("waiting %+v: the group and the stranger, the one written to last first", waiting)
	}
	// It is saved like any other chat.
	if got := chatFile(t, ar, stranger); got == "" {
		t.Fatal("the waiting chat was not saved")
	}

	// Yes: it counts from now on. No: never.
	if err := a.Screener().Set(stranger, screen.In); err != nil {
		t.Fatal(err)
	}
	if err := a.Screener().Set(newGroup, screen.Out); err != nil {
		t.Fatal(err)
	}
	if n := unreadCount(a, ctx); n != 3 {
		t.Fatalf("unread %d after letting one in and refusing one, want 3", n)
	}
	a.handle(live(newGroup, stranger, "N2", false, t0+50, text("still here")))
	if n, w := unreadCount(a, ctx), a.WaitingChats(); n != 3 || len(w) != 0 {
		t.Fatalf("a refused chat came back: unread %d, waiting %+v", n, w)
	}
}

// Writing in a chat, from any of your devices, is a yes.
func TestAnsweringLetsAChatIn(t *testing.T) {
	a, _ := newTestArchiver(t)
	a.handle(live(stranger, stranger, "S1", false, t0, text("hello")))
	if st := a.Screener().State(stranger); st != screen.Waiting {
		t.Fatalf("a stranger's chat is %s, want waiting", st)
	}
	a.handle(live(stranger, me, "S2", true, t0+10, text("who is this?")))
	if st := a.Screener().State(stranger); st != screen.In {
		t.Fatalf("after answering it is %s, want in", st)
	}
	// A chat you begin yourself never waits.
	other := "6285555555555@s.whatsapp.net"
	a.handle(live(other, me, "O1", true, t0+20, text("hi")))
	a.handle(live(other, other, "O2", false, t0+30, text("hi!")))
	if st := a.Screener().State(other); st != screen.In {
		t.Fatalf("a chat you began is %s, want in", st)
	}
}

// mark-read tells WhatsApp, sender by sender, about the messages after
// your own last one, and the chat stops being unread.
func TestMarkReadSendsReceiptsForWhatCameAfterYourLastMessage(t *testing.T) {
	a, _ := newTestArchiver(t)
	ctx := context.Background()
	kim := "6283333333333@s.whatsapp.net"
	type receipt struct {
		chat, sender string
		ids          []types.MessageID
	}
	var sent []receipt
	a.markRead = func(_ context.Context, ids []types.MessageID, _ time.Time, chat, sender types.JID) error {
		sent = append(sent, receipt{chat.String(), sender.String(), ids})
		return nil
	}
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", dana, false, t0, text("old"))))
	a.handle(live(group, me, "G1", true, t0+10, text("mine")))
	a.handle(live(group, dana, "G2", false, t0+20, text("one")))
	a.handle(live(group, kim, "G3", false, t0+30, text("two")))
	a.handle(live(group, dana, "G4", false, t0+40, text("three")))
	if n := unreadCount(a, ctx); n != 1 {
		t.Fatalf("unread %d before, want 1", n)
	}
	n, err := a.MarkRead(ctx, group)
	if err != nil || n != 3 {
		t.Fatalf("MarkRead = %d, %v; want 3 messages", n, err)
	}
	want := []receipt{
		{group, dana, []types.MessageID{"G4", "G2"}},
		{group, kim, []types.MessageID{"G3"}},
	}
	if len(sent) != 2 || sent[0].sender != want[0].sender || !slices.Equal(sent[0].ids, want[0].ids) ||
		sent[1].sender != want[1].sender || !slices.Equal(sent[1].ids, want[1].ids) || sent[0].chat != group {
		t.Fatalf("receipts %+v, want %+v", sent, want)
	}
	if n := unreadCount(a, ctx); n != 0 {
		t.Fatalf("unread %d after, want 0", n)
	}
	if _, err := a.MarkRead(ctx, stranger); err != ErrUnknownChat {
		t.Fatalf("a chat that isn't saved: %v", err)
	}
}

// A person can be blocked; a group has nobody to block.
func TestBlockIsForPeople(t *testing.T) {
	a, _ := newTestArchiver(t)
	ctx := context.Background()
	var blocked []string
	a.block = func(_ context.Context, jid types.JID) error {
		blocked = append(blocked, jid.String())
		return nil
	}
	a.handle(live(stranger, stranger, "S1", false, t0, text("hello")))
	a.handle(live(newGroup, stranger, "N1", false, t0+10, text("welcome")))
	if err := a.Block(ctx, stranger); err != nil || !slices.Equal(blocked, []string{stranger}) {
		t.Fatalf("Block = %v, blocked %v", err, blocked)
	}
	if err := a.Block(ctx, newGroup); err == nil || len(blocked) != 1 {
		t.Fatalf("a group was blocked: %v, %v", err, blocked)
	}
}

// The bar says which chat is unread and what its newest message does.
func TestUnreadChatsCarryTheirIDAndNewestMessage(t *testing.T) {
	a, _ := newTestArchiver(t)
	ctx := context.Background()
	a.handle(live(dana, dana, "M1", false, t0+10, text("Hi")))
	a.handle(live(dana, dana, "M2", false, t0+20, text("are you there?")))
	unread := unreadChats(a, ctx)
	if len(unread) != 1 || unread[0].ID != dana || unread[0].Name != "Dana Putri" || unread[0].At != t0+20 {
		t.Fatalf("unread %+v", unread)
	}
	m, ok := a.NewestMessage(unread[0].ID)
	if !ok || m.From != "Dana Putri" || m.FromMe || m.Kind != "text" || m.Text != "are you there?" {
		t.Fatalf("newest %+v (%v)", m, ok)
	}
	if _, ok := a.NewestMessage(stranger); ok {
		t.Fatal("a chat that isn't saved has a newest message")
	}
}

// Right after linking, a live message can come before the history chunk
// that carries its chat. History older than it shows the phone had the
// chat: it is let in, unless it was refused.
func TestHistoryLetsInAChatThePhoneHadBeforeItWasScreened(t *testing.T) {
	a, _ := newTestArchiver(t)
	other := "6285555555555@s.whatsapp.net"
	a.handle(live(stranger, stranger, "S2", false, t0+100, text("are you there?")))
	a.handle(live(other, other, "O2", false, t0+100, text("hello again")))
	if err := a.Screener().Set(other, screen.Out); err != nil {
		t.Fatal(err)
	}
	// A chunk with nothing older than what came live says nothing.
	a.handle(history(waHistorySync.HistorySync_RECENT, stranger, "", web(stranger, "S2", stranger, false, t0+100, text("are you there?"))))
	if st := a.Screener().State(stranger); st != screen.Waiting {
		t.Fatalf("with only the live message in history the chat is %s, want waiting", st)
	}
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_INITIAL_BOOTSTRAP, waHistorySync.HistorySync_RECENT} {
		a.handle(history(kind, stranger, "", web(stranger, "S1", stranger, false, t0, text("hi"))))
		a.handle(history(kind, other, "", web(other, "O1", other, false, t0, text("hi"))))
	}
	if st := a.Screener().State(stranger); st != screen.In {
		t.Fatalf("a chat the phone had is %s, want in", st)
	}
	if st := a.Screener().State(other); st != screen.Out {
		t.Fatalf("a refused chat is %s after history, want out", st)
	}
}

// A chat whose first live event deletes a message waits all the same.
func TestAChatBegunWithADeleteWaits(t *testing.T) {
	a, _ := newTestArchiver(t)
	a.handle(live(stranger, stranger, "R1", false, t0, revoke("S0", "")))
	a.handle(live(stranger, stranger, "S1", false, t0+10, text("hello")))
	if st := a.Screener().State(stranger); st != screen.Waiting {
		t.Fatalf("the chat is %s, want waiting", st)
	}
}

// The waiting chats come the one written to last first, also once they are
// no longer unread (read on the phone).
func TestWaitingChatsComeLatestFirst(t *testing.T) {
	a, _ := newTestArchiver(t)
	ctx := context.Background()
	later := "6286666666666@s.whatsapp.net"
	a.handle(live(stranger, stranger, "S1", false, t0+10, text("hello")))
	a.handle(live(later, later, "L1", false, t0+20, text("hi")))
	for _, chat := range []string{stranger, later} {
		a.read(ctx, mustJID(chat), true)
	}
	w := a.WaitingChats()
	if len(w) != 2 || w[0].ID != later || w[0].At != t0+20 || w[1].ID != stranger || w[1].At != t0+10 {
		t.Fatalf("waiting %+v, want the later one first", w)
	}
}

// A chat unread since before this run is dated by its newest line, not by
// its file, which edits, expiries and name changes touch too.
func TestUnreadChatTimeAfterARestartIsItsNewestLine(t *testing.T) {
	a, ar := newTestArchiver(t)
	ctx := context.Background()
	a.handle(live(dana, dana, "M1", false, t0+20, text("Hi")))
	a.unread.mu.Lock()
	delete(a.unread.when, dana) // as after a restart: unread.json keeps no time
	a.unread.mu.Unlock()
	info, _ := ar.Info(dana)
	now := time.Now()
	if err := os.Chtimes(filepath.Join(ar.Root(), info.Folder, archive.ChatFile), now, now); err != nil {
		t.Fatal(err)
	}
	if got := unreadChats(a, ctx); len(got) != 1 || got[0].At != t0+20 {
		t.Fatalf("unread %+v, want it dated %d", got, t0+20)
	}
}

// archive names the chat and its newest saved message to WhatsApp, which
// wants one with the request; a system line is not one.
func TestSetArchivedNamesTheNewestMessage(t *testing.T) {
	a, _ := newTestArchiver(t)
	ctx := context.Background()
	type call struct {
		chat     string
		archived bool
		last     wa.LastMessage
	}
	var sent []call
	a.setArchived = func(_ context.Context, chat types.JID, archived bool, last *wa.LastMessage) error {
		c := call{chat: chat.String(), archived: archived}
		if last != nil {
			c.last = *last
		}
		sent = append(sent, c)
		return nil
	}
	a.handle(history(waHistorySync.HistorySync_RECENT, group, "Maya", web(group, "H1", dana, false, t0, text("old"))))
	a.handle(live(group, me, "G1", true, t0+10, text("mine")))
	a.handle(live(group, dana, "G2", false, t0+20, text("newest")))
	if err := a.SetArchived(ctx, group, true); err != nil {
		t.Fatal(err)
	}
	if err := a.SetArchived(ctx, group, false); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].chat != group || !sent[0].archived || sent[1].archived {
		t.Fatalf("sent %+v", sent)
	}
	// Which chats are archived is written down for `chats`; as it was left, it is no longer.
	if must(ArchivedSaved(a.ar.Root()))[group] {
		t.Fatal("the chat is still written down as archived")
	}
	if err := a.SetArchived(ctx, group, true); err != nil || !must(ArchivedSaved(a.ar.Root()))[group] {
		t.Fatalf("archived again: %v, written down %v", err, must(ArchivedSaved(a.ar.Root())))
	}
	sent = sent[:2]
	if l := sent[0].last; l.ID != "G2" || l.FromMe || l.Sender.String() != dana || l.At.Unix() != t0+20 {
		t.Fatalf("newest message named as %+v", l)
	}
	// A chat that isn't saved is refused, and WhatsApp is not asked.
	if err := a.SetArchived(ctx, "6289999999999@s.whatsapp.net", true); !errors.Is(err, ErrUnknownChat) || len(sent) != 2 {
		t.Fatalf("an unsaved chat: %v, sent %d", err, len(sent))
	}
}

// The bar's "last written" time follows the chat's index as new messages arrive.
func TestLastWrittenFollowsTheIndex(t *testing.T) {
	a, ar := newTestArchiver(t)
	jid := "14155550100@s.whatsapp.net"
	c, _, err := ar.EnsureChat(jid, "Maya", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	put := func(id string, ts int64) {
		t.Helper()
		if _, err := c.Insert(archive.Row{ID: id, TS: ts, Sender: jid}, func(int) archive.Entry {
			return archive.Entry{Time: time.Unix(ts, 0).UTC(), Sender: "Maya", Text: "hi"}
		}); err != nil {
			t.Fatal(err)
		}
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	put("M1", 1700000000)
	info, _ := ar.Info(jid)
	for range 3 {
		if got := a.lastWritten(jid, info.Folder); got != 1700000000 {
			t.Fatalf("lastWritten = %d, want 1700000000", got)
		}
	}
	put("M2", 1700000600)
	if got, want := a.lastWritten(jid, info.Folder), ar.LastSent(jid); got != want || got != 1700000600 {
		t.Fatalf("after a new message lastWritten = %d, LastSent = %d, want 1700000600", got, want)
	}
}
