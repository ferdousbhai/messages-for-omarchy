package tgarchiver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// gone checks that nothing of the chat is left here: no folder, no record,
// nothing unread, waiting, drafted, queued or due.
func (f *fixture) gone(peer tg.PeerID, dir string) {
	f.t.Helper()
	id := StorePeer(peer)
	if _, ok := f.store.Info(id); ok {
		f.t.Errorf("%s is still a saved chat", peer)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		f.t.Errorf("%s: the folder is still there (%v)", peer, err)
	}
	if slices.ContainsFunc(f.a.UnreadChats(), func(n Named) bool { return n.ID == string(id) }) {
		f.t.Errorf("%s still counts as unread", peer)
	}
	if slices.ContainsFunc(f.a.WaitingChats(), func(n Named) bool { return n.ID == string(id) }) {
		f.t.Errorf("%s still waits in the Screener", peer)
	}
	if s := f.a.Screener().State(string(id)); s != screen.In {
		f.t.Errorf("%s is still %s in the Screener", peer, s)
	}
	if _, ok, _ := f.a.Drafts().Get(string(id)); ok {
		f.t.Errorf("%s still has a draft", peer)
	}
	f.a.hist.mu.Lock()
	_, paged := f.a.hist.chats[id]
	listed := slices.Contains(f.a.hist.order, id)
	f.a.hist.mu.Unlock()
	if paged || listed {
		f.t.Errorf("%s: its history is still kept (%v, %v)", peer, paged, listed)
	}
	f.a.mu.Lock()
	_, waiting := f.a.changes.chats[id]
	f.a.mu.Unlock()
	if waiting {
		f.t.Errorf("%s: changes still wait to be written", peer)
	}
	f.a.expiry.mu.Lock()
	for _, e := range f.a.expiry.items {
		if e.Chat == id {
			f.t.Errorf("%s: message %d is still due to expire", peer, e.ID)
		}
	}
	f.a.expiry.mu.Unlock()
	f.a.media.mu.Lock()
	for _, p := range f.a.media.items {
		if p.Chat == id {
			f.t.Errorf("%s: a file is still queued: %+v", peer, p)
		}
	}
	f.a.media.mu.Unlock()
}

// Deleting a chat deletes it on Telegram and takes everything of it away
// here, and `watch` says so; what Telegram tells of it afterwards makes
// nothing again, and a later message begins it anew.
func TestDeleteChatTakesEverythingAway(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 1}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	pic := text(pat, pat, 3, "look")
	pic.Media = photo(3, 3001, 5) // never downloads: it stays queued
	timed := text(pat, pat, 4, "for a while")
	timed.TTLPeriod = 10 * 365 * 24 * 3600
	f.handle(newMsg(text(pat, pat, 2, "hello")), newMsg(pic), newMsg(timed), newMsg(text(sam, sam, 5, "unrelated")))
	edited := text(pat, pat, 2, "hello there")
	edited.EditDate = at(9)
	f.handle(tg.EditedMessage{Message: edited}) // waits to be written
	if _, err := f.a.Drafts().Set(draft.Draft{Chat: string(StorePeer(pat)), Name: "Pat Okafor", Text: "who is this?"}); err != nil {
		t.Fatal(err)
	}
	if f.a.Screener().State(string(StorePeer(pat))) != screen.Waiting || f.a.PendingMedia() != 1 {
		t.Fatalf("the chat is not set up: %s, %d pending", f.a.Screener().State(string(StorePeer(pat))), f.a.PendingMedia())
	}
	dir := f.chat(pat).Dir()
	ch, cancel := f.a.Subscribe()
	defer cancel()

	left, err := f.a.DeleteChat(context.Background(), StorePeer(pat))
	if err != nil || left {
		t.Fatalf("delete: left %v, %v", left, err)
	}
	if !slices.Equal(f.conn.deleted, []tg.PeerID{pat}) {
		t.Errorf("deleted on Telegram: %v", f.conn.deleted)
	}
	f.gone(pat, dir)
	if got := f.ids(sam); !slices.Equal(got, []int64{5}) {
		t.Errorf("another chat changed: %v", got)
	}
	select {
	case m := <-ch:
		want := watch.Gone("+15550100", string(StorePeer(pat)), "Pat Okafor", filepath.Join(dir, tgexport.ResultFile), time.UnixMilli(m.At))
		if !reflect.DeepEqual(m, want) || m.Kind != "gone" {
			t.Errorf("watch:\n%+v\nwant\n%+v", m, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch was not told")
	}
	f.a.Flush()

	// Telegram's echo: the messages again, an edit, the delete itself, a
	// gap. Nothing is made again.
	f.handle(newMsg(text(pat, pat, 2, "hello")), tg.EditedMessage{Message: edited},
		tg.DeletedMessages{IDs: []int{2, 3, 4}}, tg.DialogUnreadMark{Peer: pat, Unread: true})
	f.a.Flush()
	if _, ok := f.store.Info(StorePeer(pat)); ok {
		t.Fatal("the echo made the chat again")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the echo made the folder again (%v)", err)
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.store.Info(StorePeer(pat)); ok {
		t.Fatal("the chat list made the chat again")
	}

	// Deleted a second time: there is no such chat.
	if _, err := f.a.DeleteChat(context.Background(), StorePeer(pat)); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("deleted again: %v", err)
	}

	// A new message begins it anew, with that message alone, and the
	// Screener decides it as the new chat it is.
	f.handle(newMsg(text(pat, pat, 30, "it's Pat, from the dock")))
	if got := f.ids(pat); !slices.Equal(got, []int64{30}) {
		t.Errorf("begun anew with %v", got)
	}
	if s := f.a.Screener().State(string(StorePeer(pat))); s != screen.Waiting {
		t.Errorf("begun anew, it is %s", s)
	}

	// And after a restart the same holds.
	f.restart()
	if got := f.ids(pat); !slices.Equal(got, []int64{30}) {
		t.Errorf("after a restart: %v", got)
	}
}

// A chat deleted while one of its files downloads: the download makes
// nothing of its folder again.
func TestDeleteChatWhileAFileDownloads(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 7, "look")
	m.Media = photo(7, 7001, 5)
	f.conn.files[7001] = []byte("pixel")
	f.handle(newMsg(m))
	dir := f.chat(sam).Dir()
	f.conn.during = func() {
		if _, err := f.a.DeleteChat(context.Background(), StorePeer(sam)); err != nil {
			t.Error(err)
		}
	}
	stop := f.work()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f.a.WaitMedia(ctx)
	stop()
	if len(f.conn.downloads) != 1 {
		t.Fatalf("downloads: %v", f.conn.downloads)
	}
	f.gone(sam, dir)
}

// A chat deleted while the chat list is read stays deleted, also when the
// delete comes after the list was looked at for it and before the chat
// would be made from it: the archiver asks whose account this is in
// between (the kind of chat), and the delete comes then.
func TestADeleteWhileTheChatListIsReadStays(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	f.handle(newMsg(text(pat, pat, 1, "hello, is this Ada?")))
	dir := f.chat(pat).Dir()
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[pat], TopMessage: 1}}
	f.conn.listing = func() {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		f.conn.onSelf = func() {
			if _, err := f.a.DeleteChat(context.Background(), StorePeer(pat)); err != nil {
				t.Error(err)
			}
		}
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.conn.deleted, []tg.PeerID{pat}) {
		t.Fatalf("deleted on Telegram: %v", f.conn.deleted)
	}
	f.gone(pat, dir)
}

// A chat made while the chat list is read, its first message not saved
// yet, is not taken for one Telegram no longer has: the list, read before
// the message came, does not have it.
func TestAChatMadeWhileTheChatListIsReadStays(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	f.conn.listing = func() {
		// Pat's first message is being saved: its chat is made first.
		if _, made, ok, err := f.a.ensure(f.conn.peers[pat], nil); err != nil || !made || !ok {
			t.Errorf("made %v, ok %v: %v", made, ok, err)
		}
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, saved := f.store.Info(StorePeer(pat)); !saved {
		t.Fatal("the chat made while the list was read was dropped")
	}
	f.conn.listing = nil
	f.handle(newMsg(text(pat, pat, 1, "hello, is this Ada?")))
	if got := f.ids(pat); !slices.Equal(got, []int64{1}) {
		t.Errorf("messages %v", got)
	}
}

// So does one deleted as an edit of its message is being saved: the
// message is one the delete took away.
func TestADeleteAsAnEditIsSavedStays(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	m := text(pat, pat, 1, "hello, is this Ada?")
	f.handle(newMsg(m))
	dir := f.chat(pat).Dir()
	f.conn.mu.Lock()
	f.conn.onSelf = func() {
		if _, err := f.a.DeleteChat(context.Background(), StorePeer(pat)); err != nil {
			t.Error(err)
		}
	}
	f.conn.mu.Unlock()
	m.Text = "hello, is this Ada Okafor?"
	f.handle(tg.EditedMessage{Message: m})
	if !slices.Equal(f.conn.deleted, []tg.PeerID{pat}) {
		t.Fatalf("deleted on Telegram: %v", f.conn.deleted)
	}
	f.gone(pat, dir)
}

// A basic group is left and deleted; Telegram's word of the leaving
// (the account's own service message, newer than anything saved) makes
// nothing again.
func TestDeleteChatLeavesAGroup(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(crew, noor, 3, "ahoy")))
	dir := f.chat(crew).Dir()
	left, err := f.a.DeleteChat(context.Background(), StorePeer(crew))
	if err != nil || !left {
		t.Fatalf("delete: left %v, %v", left, err)
	}
	f.gone(crew, dir)
	leaving := tg.Message{ID: 9, Peer: crew, From: me, Out: true, Date: at(9), Action: &tg.Action{Kind: "chat_delete_user", UserIDs: []int64{selfID}}}
	f.handle(newMsg(leaving))
	if _, ok := f.store.Info(StorePeer(crew)); ok {
		t.Error("the leaving made the group again")
	}
	// Someone else's message after that is the group begun anew (the
	// account was added back).
	f.handle(newMsg(text(crew, noor, 12, "welcome back")))
	if got := f.ids(crew); !slices.Equal(got, []int64{12}) {
		t.Errorf("begun anew with %v", got)
	}
}

// A channel is left; a gap Telegram tells of it afterwards makes nothing
// again.
func TestDeleteChatLeavesAChannel(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(harbor, sam, 7, "lights on at eight")))
	dir := f.chat(harbor).Dir()
	left, err := f.a.DeleteChat(context.Background(), StorePeer(harbor))
	if err != nil || !left {
		t.Fatalf("delete: left %v, %v", left, err)
	}
	f.gone(harbor, dir)
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 9, Messages: []tg.Message{text(harbor, sam, 7, "lights on at eight")}})
	if _, ok := f.store.Info(StorePeer(harbor)); ok {
		t.Error("a gap made the channel again")
	}
}

// Saved Messages is never deleted, a chat that is not saved is not asked
// about, and a delete Telegram refused changes nothing here.
func TestDeleteChatRefusals(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(me, me, 1, "note to self")), newMsg(text(sam, sam, 2, "hi")))
	if _, err := f.a.DeleteChat(context.Background(), StorePeer(me)); !errors.Is(err, ErrOwnChat) {
		t.Errorf("Saved Messages: %v", err)
	}
	if _, err := f.a.ReportSpam(context.Background(), StorePeer(me)); !errors.Is(err, ErrOwnChat) {
		t.Errorf("Saved Messages reported: %v", err)
	}
	if _, err := f.a.DeleteChat(context.Background(), StorePeer(noor)); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("a chat not saved: %v", err)
	}
	f.conn.deleteErr = errors.New("connection reset")
	if _, err := f.a.DeleteChat(context.Background(), StorePeer(sam)); err == nil {
		t.Error("a failed delete was taken for done")
	}
	if len(f.conn.deleted) != 0 {
		t.Errorf("deleted on Telegram: %v", f.conn.deleted)
	}
	if got := f.ids(sam); !slices.Equal(got, []int64{2}) {
		t.Errorf("a delete Telegram refused changed the chat here: %v", got)
	}
	if got := f.ids(me); !slices.Equal(got, []int64{1}) {
		t.Errorf("Saved Messages changed: %v", got)
	}
}

// A report blocks the person and deletes the chat; one Telegram did not
// take does too, and says so; one that could not be made does nothing.
func TestReportSpam(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[pat] = tg.Peer{PeerID: pat, Kind: tg.KindUser, FirstName: "Pat", LastName: "Okafor"}
	f.handle(newMsg(text(pat, pat, 2, "win a prize")), newMsg(text(noor, noor, 3, "click here")), newMsg(text(crew, sam, 4, "buy now")))

	f.conn.reportErr = errors.New("connection reset")
	if _, err := f.a.ReportSpam(context.Background(), StorePeer(pat)); err == nil {
		t.Error("a report that could not be made was taken for made")
	}
	if len(f.conn.blocked) != 0 || len(f.conn.deleted) != 0 || len(f.ids(pat)) != 1 {
		t.Fatalf("a report that could not be made did something: %v %v", f.conn.blocked, f.conn.deleted)
	}
	f.conn.reportErr = nil

	dir := f.chat(pat).Dir()
	s, err := f.a.ReportSpam(context.Background(), StorePeer(pat))
	if err != nil || s != (Spam{Reported: true, Blocked: true}) {
		t.Fatalf("report: %+v, %v", s, err)
	}
	f.gone(pat, dir)

	f.conn.refused = true
	dir = f.chat(noor).Dir()
	s, err = f.a.ReportSpam(context.Background(), StorePeer(noor))
	if err != nil || s != (Spam{Blocked: true}) {
		t.Fatalf("a report not taken: %+v, %v", s, err)
	}
	f.gone(noor, dir)

	f.conn.refused = false
	dir = f.chat(crew).Dir()
	s, err = f.a.ReportSpam(context.Background(), StorePeer(crew))
	if err != nil || s != (Spam{Reported: true, Left: true}) {
		t.Fatalf("a group: %+v, %v", s, err)
	}
	f.gone(crew, dir)
	if !slices.Equal(f.conn.reported, []tg.PeerID{pat, noor, crew}) || !slices.Equal(f.conn.blocked, []tg.PeerID{pat, noor}) ||
		!slices.Equal(f.conn.deleted, []tg.PeerID{pat, noor, crew}) {
		t.Errorf("reported %v, blocked %v, deleted %v", f.conn.reported, f.conn.blocked, f.conn.deleted)
	}
}

// A chat Telegram's deletes leave with nothing is asked about: gone from
// Telegram's list, it goes here too; still there (cleared, not deleted),
// it stays, empty; one that got a message meanwhile is not asked about.
func TestAChatEmptiedByDeletesIsAskedAbout(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 1, "one")), newMsg(text(sam, me, 2, "two")),
		newMsg(text(noor, noor, 3, "three")), newMsg(text(crew, noor, 4, "four")), newMsg(text(crew, sam, 5, "five")))
	samDir, noorDir := f.chat(sam).Dir(), f.chat(noor).Dir()
	f.conn.gone[sam], f.conn.gone[crew] = true, true

	f.handle(tg.DeletedMessages{IDs: []int{1}}) // not everything: not asked about
	f.a.askGone(context.Background())
	if len(f.conn.askedGone) != 0 {
		t.Fatalf("asked about %v", f.conn.askedGone)
	}

	ch, cancel := f.a.Subscribe()
	defer cancel()
	f.handle(tg.DeletedMessages{IDs: []int{2, 3, 4, 5}})
	f.handle(newMsg(text(crew, noor, 6, "anyone?"))) // the group has a message again
	f.a.askGone(context.Background())
	slices.SortFunc(f.conn.askedGone, func(a, b tg.PeerID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(f.conn.askedGone, []tg.PeerID{sam, noor}) {
		t.Errorf("asked about %v", f.conn.askedGone)
	}
	f.gone(sam, samDir)
	if m := goneFrame(ch); m.Thread != string(StorePeer(sam)) {
		t.Errorf("watch was told %+v", m)
	}
	if _, err := os.Stat(noorDir); err != nil {
		t.Errorf("a chat Telegram still has lost its folder: %v", err)
	}
	if got := f.ids(noor); len(got) != 0 {
		t.Errorf("noor: %v", got)
	}
	if got := f.ids(crew); !slices.Equal(got, []int64{6}) {
		t.Errorf("the group: %v", got)
	}

	// Through the background work, as the sync does it.
	f.conn.gone[noor] = true
	f.handle(newMsg(text(noor, noor, 7, "hm")), tg.DeletedMessages{IDs: []int{7}})
	stop := f.work()
	deadline := time.Now().Add(5 * time.Second)
	for f.a.saved(StorePeer(noor)) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	stop()
	f.gone(noor, noorDir)
}

// One Telegram would not answer about stays, and is not asked about
// again; one it could not be asked about now is asked again, once the
// connection is back or the wait Telegram asked for is over.
func TestAChatEmptiedIsKeptWithoutAnAnswer(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 1, "one")), newMsg(text(noor, noor, 2, "two")))
	f.conn.gone[sam], f.conn.gone[noor] = true, true

	f.conn.goneErr[sam] = errors.New("CHANNEL_PRIVATE")
	f.handle(tg.DeletedMessages{IDs: []int{1}})
	f.a.askGone(context.Background())
	f.a.askGone(context.Background())
	if !f.a.saved(StorePeer(sam)) || !slices.Equal(f.conn.askedGone, []tg.PeerID{sam}) {
		t.Fatalf("no answer: saved %v, asked %v", f.a.saved(StorePeer(sam)), f.conn.askedGone)
	}

	f.conn.askedGone = nil
	f.conn.goneErr[noor] = &tg.FloodWaitError{Wait: time.Hour}
	f.handle(tg.DeletedMessages{IDs: []int{2}})
	f.a.askGone(context.Background())
	f.a.askGone(context.Background()) // the wait is not over
	if !f.a.saved(StorePeer(noor)) || !slices.Equal(f.conn.askedGone, []tg.PeerID{noor}) {
		t.Fatalf("a wait: saved %v, asked %v", f.a.saved(StorePeer(noor)), f.conn.askedGone)
	}
	f.conn.goneErr[noor] = tg.ErrNotConnected
	f.a.suspected.after = time.Time{} // the wait is over
	f.a.askGone(context.Background())
	if !f.a.saved(StorePeer(noor)) || len(f.conn.askedGone) != 2 {
		t.Fatalf("no connection: saved %v, asked %v", f.a.saved(StorePeer(noor)), f.conn.askedGone)
	}
	delete(f.conn.goneErr, noor)
	f.a.suspected.after = time.Time{}
	f.a.askGone(context.Background())
	if f.a.saved(StorePeer(noor)) || len(f.conn.askedGone) != 3 {
		t.Errorf("asked again: saved %v, asked %v", f.a.saved(StorePeer(noor)), f.conn.askedGone)
	}
	if !f.a.saved(StorePeer(sam)) {
		t.Error("the chat Telegram would not answer about was removed")
	}
}

// A group or channel the account left on another device goes, with its
// messages, once Telegram no longer lists it; one the account was removed
// from, or left and still listed, stays.
func TestAGroupLeftElsewhereGoes(t *testing.T) {
	f := newFixture(t)
	cove := tg.PeerID{Type: tg.PeerChannel, ID: 304}
	f.conn.peers[cove] = tg.Peer{PeerID: cove, Kind: tg.KindSupergroup, Title: "Cove Rowing"}
	f.handle(newMsg(text(harbor, sam, 7, "lights on at eight")), newMsg(text(crew, noor, 8, "ahoy")),
		newMsg(text(cove, noor, 9, "oars at six")))
	dir := f.chat(harbor).Dir()

	leftOf := func(id tg.PeerID) tg.Peer {
		p := f.conn.peers[id]
		p.Left = true
		f.conn.peers[id] = p
		return p
	}
	f.conn.gone[harbor] = true
	f.handle(tg.PeerChanged{Peer: leftOf(harbor)})
	// Removed from the group: Telegram's record says forbidden, not left.
	f.conn.gone[crew] = true
	f.handle(tg.PeerChanged{Peer: tg.Peer{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew (old)"}})
	// Left, and still listed (archived, say).
	f.handle(tg.PeerChanged{Peer: leftOf(cove)})
	f.a.askGone(context.Background())

	f.gone(harbor, dir)
	if got := f.ids(crew); !slices.Equal(got, []int64{8}) {
		t.Errorf("a group the account was removed from: %v", got)
	}
	if !f.a.saved(StorePeer(cove)) {
		t.Error("a group still listed was removed")
	}
	slices.SortFunc(f.conn.askedGone, func(a, b tg.PeerID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(f.conn.askedGone, []tg.PeerID{harbor, cove}) {
		t.Errorf("asked about %v", f.conn.askedGone)
	}
}

// A group left long ago and kept here is not taken for one left now: it
// was not on the chat list when that was last compared.
func TestAGroupLeftLongAgoStays(t *testing.T) {
	f := newFixture(t)
	cove := tg.PeerID{Type: tg.PeerChannel, ID: 304}
	f.conn.peers[cove] = tg.Peer{PeerID: cove, Kind: tg.KindSupergroup, Title: "Cove Rowing"}
	f.handle(newMsg(text(cove, noor, 9, "oars at six")))
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 1}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	p := f.conn.peers[cove]
	p.Left = true
	f.conn.peers[cove], f.conn.gone[cove] = p, true
	f.handle(tg.PeerChanged{Peer: p})
	f.a.askGone(context.Background())
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.conn.askedGone) != 0 {
		t.Errorf("asked about %v", f.conn.askedGone)
	}
	if got := f.ids(cove); !slices.Equal(got, []int64{9}) {
		t.Errorf("a group left long ago: %v", got)
	}
}

// A chat list read whole takes away the saved chats it no longer has that
// hold nothing, and the groups it had that the account left since; any
// other that holds messages stays, and nothing goes when the list was not
// read whole.
func TestReconcileDropsOnlyEmptyChatsItNoLongerLists(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[sam], TopMessage: 1},
		{Peer: f.conn.peers[noor], TopMessage: 2},
		{Peer: f.conn.peers[crew], TopMessage: 3},
		{Peer: f.conn.peers[me], TopMessage: 4},
		{Peer: f.conn.peers[harbor], TopMessage: 5},
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.handle(newMsg(text(noor, noor, 2, "still here")), newMsg(text(harbor, sam, 5, "lights on at eight")))
	samDir, harborDir := f.chat(sam).Dir(), f.chat(harbor).Dir()
	// Left while nothing ran: the record says so, and no event did.
	p := f.conn.peers[harbor]
	p.Left = true
	f.conn.peers[harbor] = p
	for _, p := range []tg.PeerID{sam, crew, me} {
		if len(f.ids(p)) != 0 {
			t.Fatalf("%s holds messages", p)
		}
	}
	// Read short, or failing: nothing goes.
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[crew], TopMessage: 3}, {Peer: f.conn.peers[harbor], TopMessage: 5}}
	f.conn.partial = true
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.conn.partial, f.conn.listErr = false, errors.New("connection reset")
	if err := f.a.Reconcile(context.Background()); err == nil {
		t.Fatal("a failed list was taken for read")
	}
	if !f.a.saved(StorePeer(sam)) || !f.a.saved(StorePeer(harbor)) {
		t.Fatal("removed on a list not read whole")
	}

	f.conn.listErr = nil
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[crew], TopMessage: 3}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.gone(sam, samDir)
	f.gone(harbor, harborDir)
	if got := f.ids(noor); !slices.Equal(got, []int64{2}) {
		t.Errorf("a chat with messages: %v", got)
	}
	if !f.a.saved(StorePeer(crew)) || !f.a.saved(StorePeer(me)) {
		t.Errorf("crew saved %v, Saved Messages saved %v", f.a.saved(StorePeer(crew)), f.a.saved(StorePeer(me)))
	}
}

// goneFrame is the first "gone" frame watch says, past the others.
func goneFrame(ch <-chan watch.Message) watch.Message {
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-ch:
			if m.Kind == "gone" {
				return m
			}
		case <-timeout:
			return watch.Message{}
		}
	}
}
