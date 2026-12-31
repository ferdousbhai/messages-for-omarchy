package tgarchiver

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

var (
	pat     = tg.PeerID{Type: tg.PeerUser, ID: 104}    // nobody the account knows
	nobody  = tg.PeerID{Type: tg.PeerUser, ID: 105}    // Telegram sent no record of them
	helper  = tg.PeerID{Type: tg.PeerUser, ID: 106}    // a bot
	codes   = tg.PeerID{Type: tg.PeerUser, ID: 777000} // Telegram itself
	lantern = tg.PeerID{Type: tg.PeerChat, ID: 202}    // a group the account is added to
)

func namesOf(list []Named) []string {
	var out []string
	for _, c := range list {
		out = append(out, c.Name)
	}
	return out
}

// screened is a fixture whose account has a contact (Sam), people it does
// not know, and a chat list that was compared once: the state of any
// account after it was linked.
func screened(t *testing.T, dialogs ...tg.Dialog) *fixture {
	t.Helper()
	f := newFixture(t)
	contact := f.conn.peers[sam]
	contact.Contact = true
	f.conn.peers[sam] = contact
	for _, p := range []tg.Peer{
		{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"},
		{PeerID: helper, Kind: tg.KindBot, FirstName: "Tide Helper", Username: "tidehelperbot"},
		{PeerID: codes, Kind: tg.KindUser, FirstName: "Telegram"},
		{PeerID: lantern, Kind: tg.KindGroup, Title: "Lantern Walk"},
	} {
		f.conn.peers[p.PeerID] = p
	}
	f.conn.dialogs = dialogs
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) state(peer tg.PeerID) string {
	return f.a.Screener().State(string(StorePeer(peer)))
}

// A chat someone you don't know begins waits in the Screener instead of
// counting as unread; a contact, and a chat that was there before, never
// does.
func TestStrangersWaitInTheScreener(t *testing.T) {
	f := screened(t, tg.Dialog{Peer: tg.Peer{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew"}, TopMessage: 1})
	f.handle(
		newMsg(text(sam, sam, 10, "Hi")),             // a contact
		newMsg(text(crew, noor, 20, "anyone?")),      // a chat Telegram had
		newMsg(text(noor, noor, 30, "hello")),        // nobody you know
		newMsg(text(harbor, noor, 40, "welcome")),    // a group you were added to
		newMsg(text(nobody, nobody, 45, "hello?")),   // someone Telegram sent no record of
		newMsg(text(helper, helper, 46, "Welcome!")), // a bot writes only to who let it
		newMsg(text(codes, codes, 47, "Login code")), // Telegram itself
	)
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Telegram", "Tide Helper", "Dock Crew", "Sam Lee"}) {
		t.Fatalf("unread chats %q: only the ones you know count", got)
	}
	if n := f.a.Unread(); n != 4 {
		t.Fatalf("unread %d, want 4", n)
	}
	waiting := f.a.WaitingChats()
	if len(waiting) != 3 || waiting[0].At != at(45).Unix() || waiting[1].Name != "Harbor Lights" || waiting[1].At != at(40).Unix() || waiting[2].Name != "Noor Haddad" || waiting[2].At != at(30).Unix() {
		t.Fatalf("waiting %+v: the three nobody knows, the one written to last first", waiting)
	}
	// It is saved like any other chat.
	if got := f.ids(noor); !slices.Equal(got, []int64{30}) {
		t.Fatalf("the waiting chat holds %v", got)
	}

	// Yes: it counts from now on. No: never.
	if err := f.a.Screener().Set(string(StorePeer(noor)), screen.In); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Screener().Set(string(StorePeer(harbor)), screen.Out); err != nil {
		t.Fatal(err)
	}
	if n := f.a.Unread(); n != 5 {
		t.Fatalf("unread %d after letting one in and refusing one, want 5", n)
	}
	f.handle(newMsg(text(harbor, noor, 50, "still here")))
	if n, w := f.a.Unread(), f.a.WaitingChats(); n != 5 || len(w) != 1 {
		t.Fatalf("a refused chat came back: unread %d, waiting %+v", n, w)
	}
	if got := f.ids(harbor); !slices.Equal(got, []int64{40, 50}) {
		t.Fatalf("a refused chat is still saved, but holds %v", got)
	}
	// The list is kept over a restart.
	f.restart()
	if f.state(harbor) != screen.Out || f.state(nobody) != screen.Waiting || f.a.Unread() != 5 {
		t.Fatalf("after a restart: %s, %s, unread %d", f.state(harbor), f.state(nobody), f.a.Unread())
	}
}

// Linking an account screens nobody: the chats Telegram already had are in,
// whoever they are with and however they come: a message that arrives
// before the chat list was ever read, the chat list itself, and history.
func TestLinkingScreensNobody(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	f.handle(newMsg(text(noor, noor, 30, "hello")))
	last := text(pat, pat, 9, "see you")
	f.conn.history[pat] = []tg.Message{text(pat, pat, 8, "old"), last}
	f.conn.history[crew] = []tg.Message{text(crew, noor, 7, "ahoy")}
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[noor], TopMessage: 30},
		{Peer: f.conn.peers[pat], TopMessage: 9, Last: &last, UnreadCount: 1},
		{Peer: f.conn.peers[crew], TopMessage: 7},
	}
	f.settle()
	if _, err := f.a.Backfill(context.Background(), StorePeer(pat), 0); err != nil {
		t.Fatal(err)
	}
	if w, r := f.a.Screener().Waiting(), f.a.Screener().Refused(); len(w)+len(r) != 0 {
		t.Fatalf("linking screened someone: waiting %v, refused %v", w, r)
	}
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Pat Okafor"}) {
		t.Fatalf("unread chats %q", got)
	}
	// From then on a chat that is new is new on Telegram too, also after a
	// restart.
	f.restart()
	f.handle(newMsg(text(nobody, nobody, 40, "hello?")))
	if st := f.state(nobody); st != screen.Waiting {
		t.Fatalf("a stranger after a restart is %s, want waiting", st)
	}
}

// A chat that began while nothing ran is new all the same. Telegram tells
// of it twice at the next start, as a message and in the chat list, in
// either order: the chat list decides as the message would.
func TestAChatThatBeganWhileNothingRanWaits(t *testing.T) {
	f := screened(t)
	theirs, mine := text(pat, pat, 9, "hello"), text(noor, me, 12, "see you")
	add := text(lantern, pat, 14, "")
	post := text(gazette, gazette, 3, "High tide at six")
	f.conn.history[noor] = []tg.Message{text(noor, noor, 11, "hello"), mine}
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[pat], TopMessage: 9, Last: &theirs, UnreadCount: 1},
		{Peer: f.conn.peers[noor], TopMessage: 12, Last: &mine}, // you answered on the phone
		{Peer: f.conn.peers[lantern], TopMessage: 14, Last: &add, UnreadCount: 1},
		{Peer: f.conn.peers[sam], TopMessage: 5, UnreadCount: 1}, // Telegram sent no newest message: not known
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	for peer, want := range map[tg.PeerID]string{pat: screen.Waiting, noor: screen.In, lantern: screen.Waiting, sam: screen.In} {
		if st := f.state(peer); st != want {
			t.Errorf("%s is %s, want %s", peer, st, want)
		}
	}
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Sam Lee"}) {
		t.Errorf("unread chats %q", got)
	}
	// The message itself, arriving after the list made the folder, changes
	// nothing; nor does it bring a refused chat back.
	f.handle(newMsg(theirs))
	if st := f.state(pat); st != screen.Waiting {
		t.Errorf("after its message came too it is %s", st)
	}

	// Channels turned on later all come by the chat list: none waits.
	f.a.Close()
	f.opts.IncludeChannels = true
	f.open()
	f.conn.dialogs[0].UnreadMark, f.conn.dialogs[0].ReadInboxMaxID, f.conn.dialogs[0].TopMessage = false, 41, 41 // as Telegram has it now
	f.conn.dialogs = append(f.conn.dialogs, tg.Dialog{Peer: f.conn.peers[gazette], TopMessage: 3, Last: &post})
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := f.state(gazette); st != screen.In {
		t.Errorf("a channel that was turned on is %s", st)
	}
}

// Writing in a chat, from any of your devices, is a yes.
func TestAnsweringLetsAChatIn(t *testing.T) {
	f := screened(t)
	f.handle(newMsg(text(noor, noor, 10, "hello")))
	if st := f.state(noor); st != screen.Waiting {
		t.Fatalf("a stranger's chat is %s, want waiting", st)
	}
	f.handle(newMsg(text(noor, me, 11, "who is this?")))
	if st := f.state(noor); st != screen.In {
		t.Fatalf("after answering it is %s, want in", st)
	}
	// A chat you begin yourself never waits, and nor does a group you made
	// or joined: its first message tells of you.
	f.handle(newMsg(text(pat, me, 20, "hi")), newMsg(text(pat, pat, 21, "hi!")))
	joined := tg.Message{ID: 22, Peer: lantern, From: me, Date: at(22), Action: &tg.Action{Kind: "chat_joined_by_link"}}
	f.handle(newMsg(joined), newMsg(text(lantern, pat, 23, "welcome")))
	if a, b := f.state(pat), f.state(lantern); a != screen.In || b != screen.In {
		t.Fatalf("a chat you began is %s, a group you joined is %s; want in", a, b)
	}
	// A message this computer sent is a yes too, also after a no.
	f.handle(newMsg(text(nobody, nobody, 30, "hello?")))
	if err := f.a.Screener().Set(string(StorePeer(nobody)), screen.Out); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Record(text(nobody, me, 31, "fine, hello")); err != nil {
		t.Fatal(err)
	}
	if st := f.state(nobody); st != screen.In {
		t.Fatalf("after writing to a refused chat it is %s, want in", st)
	}
}

// What history brings never screens, and of your own messages in it only
// this is taken: a chat that waits and holds one is let in. A chat you
// refused stays refused, whatever you once wrote there.
func TestHistoryEndsAWaitButNotARefusal(t *testing.T) {
	f := screened(t)
	f.handle(newMsg(text(noor, noor, 30, "hello again")), newMsg(text(pat, pat, 31, "hello again")))
	f.handle(newMsg(text(sam, sam, 32, "hello")))
	if err := f.a.Screener().Set(string(StorePeer(pat)), screen.Out); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Screener().Set(string(StorePeer(sam)), screen.Out); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []tg.PeerID{noor, pat, sam} {
		f.conn.history[peer] = []tg.Message{text(peer, me, 5, "long ago"), text(peer, peer, 6, "yes?")}
		if _, err := f.a.Backfill(context.Background(), StorePeer(peer), 0); err != nil {
			t.Fatal(err)
		}
	}
	if a, b, c := f.state(noor), f.state(pat), f.state(sam); a != screen.In || b != screen.Out || c != screen.Out {
		t.Fatalf("after history: the waiting chat is %s, the refused ones %s and %s", a, b, c)
	}
}

// mark-read tells Telegram the chat was read up to the newest message that
// is saved, and the chat stops being unread here.
func TestMarkReadTellsTelegramUpToTheNewestSavedMessage(t *testing.T) {
	f := screened(t,
		tg.Dialog{Peer: tg.Peer{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew"}, TopMessage: 3, ReadInboxMaxID: 3, UnreadMark: true},
		tg.Dialog{Peer: tg.Peer{PeerID: harbor, Kind: tg.KindSupergroup, Title: "Harbor Lights"}, TopMessage: 1},
	)
	ctx := context.Background()
	f.handle(
		newMsg(text(crew, noor, 3, "read before")),
		newMsg(text(crew, me, 10, "mine")),
		newMsg(text(crew, sam, 20, "one")),
		newMsg(text(crew, noor, 30, "two")),
		newMsg(text(crew, sam, 40, "three")),
		newMsg(text(harbor, noor, 7, "ahoy")),
	)
	if n := f.a.Unread(); n != 2 {
		t.Fatalf("unread %d before, want 2", n)
	}
	n, err := f.a.MarkRead(ctx, StorePeer(crew))
	if err != nil || n != 3 {
		t.Fatalf("MarkRead = %d, %v; want the 3 messages after your own", n, err)
	}
	// A supergroup keeps its own read state, and has no mark to take away.
	if n, err := f.a.MarkRead(ctx, StorePeer(harbor)); err != nil || n != 1 {
		t.Fatalf("MarkRead of a supergroup = %d, %v", n, err)
	}
	want := []string{"chat:201<=40 unmark=true", "channel:301<=7 unmark=false"}
	if !slices.Equal(f.conn.read, want) {
		t.Fatalf("Telegram was told %q, want %q", f.conn.read, want)
	}
	if n := f.a.Unread(); n != 0 {
		t.Fatalf("unread %d after, want 0", n)
	}
	// What arrives after counts again; what was read does not come back.
	f.handle(newMsg(text(crew, noor, 41, "four")), newMsg(text(crew, noor, 35, "seen again")))
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Dock Crew"}) {
		t.Fatalf("unread chats %q after a newer message", got)
	}
	if n, err := f.a.MarkRead(ctx, StorePeer(crew)); err != nil || n != 1 {
		t.Fatalf("MarkRead again = %d, %v; want the one that is new", n, err)
	}

	// A chat that isn't saved, and one that holds nothing: Telegram is not
	// asked.
	asked := len(f.conn.read)
	if _, err := f.a.MarkRead(ctx, StorePeer(pat)); !errors.Is(err, ErrUnknownChat) {
		t.Fatalf("a chat that isn't saved: %v", err)
	}
	if _, _, err := f.store.EnsureChat(StorePeer(pat), tgexport.ChatPersonal, "Pat Okafor", "user104"); err != nil {
		t.Fatal(err)
	}
	if n, err := f.a.MarkRead(ctx, StorePeer(pat)); err != nil || n != 0 || len(f.conn.read) != asked {
		t.Fatalf("an empty chat: %d, %v, asked %q", n, err, f.conn.read[asked:])
	}
	// But one marked unread by hand has its mark taken away, and nothing is
	// read: there is nothing saved to read up to.
	f.conn.dialogs[0].UnreadMark, f.conn.dialogs[0].ReadInboxMaxID, f.conn.dialogs[0].TopMessage = false, 41, 41 // as Telegram has it now
	f.conn.dialogs = append(f.conn.dialogs, tg.Dialog{Peer: tg.Peer{PeerID: nobody, Kind: tg.KindUser, FirstName: "Robin"}, UnreadMark: true})
	if err := f.a.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Robin"}) {
		t.Fatalf("unread chats %q with the mark", got)
	}
	if n, err := f.a.MarkRead(ctx, StorePeer(nobody)); err != nil || n != 0 {
		t.Fatalf("an empty chat marked unread: %d, %v", n, err)
	}
	if got := f.conn.read[asked:]; !slices.Equal(got, []string{"user:105<=0 unmark=true"}) {
		t.Fatalf("Telegram was told %q, want the mark taken away alone", got)
	}
	if n := f.a.Unread(); n != 0 {
		t.Fatalf("unread %d after the mark was taken away", n)
	}
}

// MarkRead counts every saved unread message past readMax (stopping at your
// own message), without capping the count at 200.
func TestMarkReadCountsAllUnreadPast200(t *testing.T) {
	f := screened(t,
		tg.Dialog{Peer: tg.Peer{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew"}, TopMessage: 5, ReadInboxMaxID: 5},
		tg.Dialog{Peer: tg.Peer{PeerID: harbor, Kind: tg.KindSupergroup, Title: "Harbor Lights"}, TopMessage: 1, ReadInboxMaxID: 1},
	)
	const unreadN = 250
	var evs []tg.Event
	// crew: messages below readMax (5) are ignored; 250 messages after are counted.
	evs = append(evs, newMsg(text(crew, noor, 4, "already read")), newMsg(text(crew, noor, 5, "at readMax")))
	for i := range unreadN {
		evs = append(evs, newMsg(text(crew, sam, 10+i, "unread")))
	}
	// harbor: an earlier unread message before own message is not counted; 230 after own message are counted.
	evs = append(evs, newMsg(text(harbor, noor, 2, "before mine")), newMsg(text(harbor, me, 3, "mine")))
	for i := range 230 {
		evs = append(evs, newMsg(text(harbor, sam, 10+i, "after mine")))
	}
	f.handle(evs...)

	ctx := context.Background()
	if n, err := f.a.MarkRead(ctx, StorePeer(crew)); err != nil || n != unreadN {
		t.Fatalf("crew MarkRead = %d, %v; want %d", n, err, unreadN)
	}
	if n, err := f.a.MarkRead(ctx, StorePeer(harbor)); err != nil || n != 230 {
		t.Fatalf("harbor MarkRead = %d, %v; want 230", n, err)
	}
	if n, err := f.a.MarkRead(ctx, StorePeer(crew)); err != nil || n != 0 {
		t.Fatalf("second crew MarkRead = %d, %v; want 0", n, err)
	}
}

// Saving, listing and reading never mark anything read: only MarkRead asks
// Telegram to.
func TestNothingButMarkReadMarksRead(t *testing.T) {
	f := screened(t)
	f.conn.history[sam] = []tg.Message{text(sam, sam, 1, "old"), text(sam, sam, 2, "older")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 2, UnreadCount: 2}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.handle(newMsg(text(sam, sam, 3, "new")))
	chat := f.chat(sam)
	if got := ChatMessages(f.store, selfID, chat); len(got) != 3 {
		t.Fatalf("%d messages", len(got))
	}
	f.a.MessagesSince(0)
	f.a.UnreadChats()
	if len(f.conn.read) != 0 || f.a.Unread() != 1 {
		t.Fatalf("something was marked read: %q, unread %d", f.conn.read, f.a.Unread())
	}
}

// A person can be blocked; a group has nobody to block.
func TestBlockIsForPeople(t *testing.T) {
	f := screened(t)
	ctx := context.Background()
	f.handle(newMsg(text(noor, noor, 10, "hello")), newMsg(text(harbor, noor, 11, "welcome")), newMsg(text(me, me, 12, "a note")))
	if err := f.a.Block(ctx, StorePeer(noor)); err != nil || !slices.Equal(f.conn.blocked, []tg.PeerID{noor}) {
		t.Fatalf("Block = %v, blocked %v", err, f.conn.blocked)
	}
	for _, peer := range []tg.PeerID{harbor, me} {
		if err := f.a.Block(ctx, StorePeer(peer)); err == nil || len(f.conn.blocked) != 1 {
			t.Fatalf("%s was blocked: %v, %v", peer, err, f.conn.blocked)
		}
	}
	if err := f.a.Block(ctx, StorePeer(pat)); !errors.Is(err, ErrUnknownChat) {
		t.Fatalf("a chat that isn't saved: %v", err)
	}
}

// What is unread is read beside the sync (`tgcli chats`): a change is on
// disk within moments, muted chats included.
func TestUnreadIsSavedSoonAfterAChange(t *testing.T) {
	old := unreadSoon
	unreadSoon = 5 * time.Millisecond
	t.Cleanup(func() { unreadSoon = old })
	f := screened(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.a.Start(ctx)
	defer func() { cancel(); f.a.Close() }()
	if got, _, _, _ := SavedReadState(f.root, time.Time{}); len(got) != 0 {
		t.Fatalf("unread at the start: %v", got)
	}
	f.handle(newMsg(text(sam, sam, 10, "hello")), newMsg(text(noor, noor, 11, "hello")),
		tg.NotifySettingsChanged{Peer: sam, MuteUntil: time.Now().Add(time.Hour)})
	waitFor(t, "the unread chats to be saved", func() bool {
		got, _, _, _ := SavedReadState(f.root, time.Time{})
		return len(got) == 2 && got[StorePeer(sam)] && got[StorePeer(noor)]
	})
	// Which of them is muted is there too: the bar does not count that one.
	if _, quiet, _, _ := SavedReadState(f.root, time.Now()); len(quiet) != 1 || !quiet[StorePeer(sam)] {
		t.Fatalf("quiet %v, want the muted chat alone", quiet)
	}
	if _, quiet, _, _ := SavedReadState(f.root, time.Now().Add(2*time.Hour)); len(quiet) != 0 {
		t.Fatalf("quiet after the mute ran out: %v", quiet)
	}
	if _, err := f.a.MarkRead(ctx, StorePeer(sam)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the read chat to leave the file", func() bool {
		got, _, _, _ := SavedReadState(f.root, time.Time{})
		return !got[StorePeer(sam)]
	})
}

// `tgcli messages` and a chat's line in `tgcli chats` are read from the
// folder alone, in the form `watch` prints.
func TestChatMessagesAreReadFromTheFolder(t *testing.T) {
	f := newFixture(t)
	f.conn.files[70] = []byte("jpeg bytes")
	withPhoto := text(crew, sam, 3, "the quay")
	withPhoto.Media = photo(3, 70, 10)
	f.handle(
		newMsg(tg.Message{ID: 1, Peer: crew, From: sam, Date: at(1), Action: &tg.Action{Kind: "chat_create", Title: "Dock Crew"}}),
		newMsg(text(crew, me, 2, "ahoy")),
		newMsg(withPhoto),
		newMsg(text(crew, noor, 4, "gone soon")),
		tg.DeletedMessages{IDs: []int{4}},
	)
	f.settle()
	f.a.Close()

	// As a command beside the sync opens it: nothing to connect with.
	store, err := tgexport.Open(tgexport.Options{Root: f.root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := store.Chat(StorePeer(crew))
	if err != nil {
		t.Fatal(err)
	}
	got := ChatMessages(store, selfID, chat)
	if len(got) != 3 {
		t.Fatalf("%d messages, want 3 (the deleted one is gone): %+v", len(got), got)
	}
	if m := got[0]; m.Kind != "system" || m.ID != "1" || m.Thread != "chat201" || m.Chat != "Dock Crew" || m.Account != "+15550100" {
		t.Errorf("the service message: %+v", m)
	}
	if m := got[1]; m.Kind != "text" || m.Text != "ahoy" || !m.FromMe || m.From != "Ada Park" || m.At != at(2).UnixMilli() {
		t.Errorf("your own message: %+v", m)
	}
	if m := got[2]; m.Kind != "media" || m.Text != "the quay" || m.FromMe || m.From != "Sam Lee" || !exists(m.Media) {
		t.Errorf("the photo: %+v", m)
	}
	if last, ok := LastMessage(store, selfID, chat); !ok || !reflect.DeepEqual(last, got[2]) {
		t.Errorf("the newest message: %+v, %v", last, ok)
	}
	empty, _, err := f.store.EnsureChat(StorePeer(pat), tgexport.ChatPersonal, "Pat Okafor", "user104")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := LastMessage(f.store, selfID, empty); ok {
		t.Errorf("the newest message of an empty chat: %+v", got)
	}
	// ChatMessagesPage matches watch.Page(ChatMessages(...)) for every combination of before/limit.
	for _, tc := range []struct {
		before int64
		limit  int
	}{
		{0, 0},
		{0, 2},
		{0, 10},
		{at(2).UnixMilli(), 1},
		{at(2).UnixMilli(), 10},
		{at(1).UnixMilli() - 1, 5},
	} {
		want := watch.Page(got, tc.before, tc.limit)
		page := ChatMessagesPage(store, selfID, chat, tc.before, tc.limit)
		if !reflect.DeepEqual(page, want) {
			t.Errorf("ChatMessagesPage(%d, %d) = %+v, want %+v", tc.before, tc.limit, page, want)
		}
	}
}

// Channels turned on come by the chat list and screen nobody, also when a
// post arrives before this run read the chat list: none of them is new on
// Telegram. Once it was read, a channel new to the folders is new.
func TestChannelsTurnedOnWaitForNobody(t *testing.T) {
	f := screened(t)
	f.a.Close()
	f.opts.IncludeChannels = true
	f.open()
	f.handle(newMsg(text(gazette, gazette, 3, "High tide at six")))
	if st := f.state(gazette); st != screen.In {
		t.Fatalf("a post before the chat list was read: the channel is %s, want in", st)
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.handle(newMsg(text(square, noor, 4, "hello all")))
	if st := f.state(square); st != screen.Waiting {
		t.Fatalf("a public group new after the chat list was read is %s, want waiting", st)
	}
}

// A basic group upgraded to a supergroup gets a new id and a new folder,
// but it is the same chat: it is decided as the group was, whoever wrote
// first in it.
func TestAnUpgradedGroupIsDecidedAsItWas(t *testing.T) {
	f := screened(t, tg.Dialog{Peer: tg.Peer{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew"}, TopMessage: 1})
	crewSuper := tg.PeerID{Type: tg.PeerChannel, ID: 304}
	lanternSuper := tg.PeerID{Type: tg.PeerChannel, ID: 305}
	f.conn.peers[crewSuper] = tg.Peer{PeerID: crewSuper, Kind: tg.KindSupergroup, Title: "Dock Crew"}
	f.conn.peers[lanternSuper] = tg.Peer{PeerID: lanternSuper, Kind: tg.KindSupergroup, Title: "Lantern Walk"}

	// A group you were in: its supergroup's first message, from someone
	// else, says what it came from.
	f.handle(newMsg(text(crew, noor, 5, "ahoy")))
	from := tg.Message{ID: 1, Peer: crewSuper, From: noor, Date: at(6), Action: &tg.Action{Kind: "channel_migrate_from", Title: "Dock Crew", ChatID: crew.ID}}
	f.handle(newMsg(from), newMsg(text(crewSuper, noor, 2, "bigger now")))
	if st := f.state(crewSuper); st != screen.In {
		t.Fatalf("the upgraded group you were in is %s, want in", st)
	}

	// A group you refused: the group's last message names the supergroup,
	// which stays refused over a restart, whatever comes first in it.
	f.handle(newMsg(text(lantern, pat, 7, "join us")))
	if err := f.a.Screener().Set(string(StorePeer(lantern)), screen.Out); err != nil {
		t.Fatal(err)
	}
	f.handle(newMsg(tg.Message{ID: 8, Peer: lantern, From: pat, Date: at(8), Action: &tg.Action{Kind: "chat_migrate_to", ChannelID: lanternSuper.ID}}))
	f.restart()
	f.handle(newMsg(text(lanternSuper, pat, 3, "still here")))
	if st := f.state(lanternSuper); st != screen.Out {
		t.Fatalf("the upgraded group you refused is %s, want out", st)
	}
}

// A chat whose folder a channel's gap or an edit makes is decided then: the
// chat list finds the folder there and does not.
func TestAGapOrAnEditDecidesANewChat(t *testing.T) {
	f := screened(t)
	f.handle(
		tg.ChannelGap{Channel: harbor, TopMessage: 9, Messages: []tg.Message{text(harbor, noor, 9, "anyone?"), text(harbor, sam, 4, "older")}},
		tg.EditedMessage{Message: text(pat, pat, 12, "hello, edited")},
	)
	for _, peer := range []tg.PeerID{harbor, pat} {
		if st := f.state(peer); st != screen.Waiting {
			t.Errorf("%s is %s, want waiting", peer, st)
		}
	}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 9}, {Peer: f.conn.peers[pat], TopMessage: 12}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(f.a.WaitingChats()); len(got) != 2 {
		t.Errorf("waiting after the chat list: %q", got)
	}
}

// That the chat list was compared is kept, also when it listed no chat
// that is saved: a stranger after a restart waits.
func TestAComparisonThatListedNothingIsKept(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[square], TopMessage: 3}} // left out: nothing saved
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.handle(newMsg(text(noor, noor, 10, "hello")))
	if st := f.state(noor); st != screen.Waiting {
		t.Fatalf("a stranger after a restart is %s, want waiting", st)
	}
	// history.json as a version before this wrote it: the chats alone.
	for data, began := range map[string]bool{`{}`: false, `{"user102":{"done":true}}`: true} {
		chats, got, ok := decodeHistory([]byte(data))
		if !ok || got != began || chats == nil {
			t.Errorf("%s: began %v (want %v), ok %v", data, got, began, ok)
		}
	}
}

// How soon what is unread is saved may be slower than status.json is
// written.
func TestStatusIsWrittenWhateverTheUnreadPace(t *testing.T) {
	oldEvery, oldSoon := statusEvery, unreadSoon
	statusEvery, unreadSoon = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { statusEvery, unreadSoon = oldEvery, oldSoon })
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.a.Start(ctx)
	defer func() { cancel(); f.a.Close() }()
	var first Status
	waitFor(t, "status.json to be written", func() bool {
		var err error
		first, err = ReadStatus(f.root)
		return err == nil
	})
	waitFor(t, "status.json to be written again", func() bool {
		s, err := ReadStatus(f.root)
		return err == nil && s.UpdatedAt.After(first.UpdatedAt)
	})
	time.Sleep(3 * unreadSoon) // past the unread ticks too
}

// archive tells Telegram, and the chat stops counting as unread here until
// it is taken out again; a chat that isn't saved is refused.
func TestSetArchivedTellsTelegramAndQuietsTheChat(t *testing.T) {
	f := screened(t)
	ctx := context.Background()
	f.handle(newMsg(text(noor, noor, 10, "hello")))
	unread := func() int { return len(f.a.unread.list(time.Now())) }
	before := unread()
	if before == 0 {
		t.Fatal("nothing is unread before")
	}
	if err := f.a.SetArchived(ctx, StorePeer(noor), true); err != nil || unread() != before-1 {
		t.Fatalf("archive = %v, unread %d", err, unread())
	}
	if err := f.a.SetArchived(ctx, StorePeer(noor), false); err != nil || unread() != before {
		t.Fatalf("unarchive = %v, unread %d", err, unread())
	}
	if want := []string{fmt.Sprintf("%s true", noor), fmt.Sprintf("%s false", noor)}; !slices.Equal(f.conn.archived, want) {
		t.Fatalf("Telegram was told %q, want %q", f.conn.archived, want)
	}
	if err := f.a.SetArchived(ctx, StorePeer(pat), true); !errors.Is(err, ErrUnknownChat) || len(f.conn.archived) != 2 {
		t.Fatalf("a chat that isn't saved: %v, %q", err, f.conn.archived)
	}
}
