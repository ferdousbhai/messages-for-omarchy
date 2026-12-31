package tgarchiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// Everything here is driven by made-up events and pages: no test talks to
// Telegram. The names are fictional.

const selfID = 101

var (
	me      = tg.PeerID{Type: tg.PeerUser, ID: selfID}
	sam     = tg.PeerID{Type: tg.PeerUser, ID: 102}
	noor    = tg.PeerID{Type: tg.PeerUser, ID: 103}
	crew    = tg.PeerID{Type: tg.PeerChat, ID: 201}
	harbor  = tg.PeerID{Type: tg.PeerChannel, ID: 301} // a private supergroup
	gazette = tg.PeerID{Type: tg.PeerChannel, ID: 302} // a broadcast channel
	square  = tg.PeerID{Type: tg.PeerChannel, ID: 303} // a public supergroup
)

func testPeers() []tg.Peer {
	return []tg.Peer{
		{PeerID: me, Kind: tg.KindUser, FirstName: "Ada", LastName: "Park", Phone: "15550100"},
		{PeerID: sam, Kind: tg.KindUser, FirstName: "Sam", LastName: "Lee", Username: "samlee"},
		{PeerID: noor, Kind: tg.KindUser, FirstName: "Noor", LastName: "Haddad"},
		{PeerID: crew, Kind: tg.KindGroup, Title: "Dock Crew"},
		{PeerID: harbor, Kind: tg.KindSupergroup, Title: "Harbor Lights"},
		{PeerID: gazette, Kind: tg.KindChannel, Title: "Tide Gazette", Username: "tidegazette", Public: true},
		{PeerID: square, Kind: tg.KindSupergroup, Title: "Town Square", Username: "townsquare", Public: true},
	}
}

// fakeConn stands in for the account's connection.
type fakeConn struct {
	mu        sync.Mutex
	peers     map[tg.PeerID]tg.Peer
	dialogs   []tg.Dialog
	history   map[tg.PeerID][]tg.Message
	files     map[int64][]byte // by file id; one not here fails to download
	fileErr   map[int64]error
	pages     []string // the history requests made
	downloads []int64
	asked     []string            // the requests for messages by id
	histErr   map[tg.PeerID]error // what a chat's history fails with
	read      []string            // the chats marked read, and up to which message
	blocked   []tg.PeerID
	archived  []string

	partial   bool                // the chat list is read short
	listErr   error               // what reading the chat list fails with, after it
	gone      map[tg.PeerID]bool  // chats Telegram has no dialog for
	goneErr   map[tg.PeerID]error // what asking about a chat fails with
	askedGone []tg.PeerID         // the chats asked about
	deleted   []tg.PeerID         // the chats deleted on Telegram
	deleteErr error               // what deleting fails with
	reported  []tg.PeerID         // the chats reported
	refused   bool                // Telegram takes no report
	reportErr error               // what reporting fails with
	during    func()              // runs while a file downloads
	listing   func()              // runs once the chat list is read, before the archiver is told it
	onSelf    func()              // runs once, at the next question of whose account this is
}

func newFakeConn() *fakeConn {
	c := &fakeConn{
		peers: map[tg.PeerID]tg.Peer{}, history: map[tg.PeerID][]tg.Message{},
		files: map[int64][]byte{}, fileErr: map[int64]error{},
		gone: map[tg.PeerID]bool{}, goneErr: map[tg.PeerID]error{},
	}
	for _, p := range testPeers() {
		c.peers[p.PeerID] = p
	}
	return c
}

func (c *fakeConn) Self() (tg.Self, bool) {
	c.mu.Lock()
	hook := c.onSelf
	c.onSelf = nil
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	return tg.Self{ID: selfID, FirstName: "Ada"}, true
}

func (c *fakeConn) Peer(id tg.PeerID) (tg.Peer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.peers[id]
	return p, ok
}

func (c *fakeConn) Dialogs(_ context.Context, yield func(tg.Dialog) error) (bool, error) {
	c.mu.Lock()
	list, partial, err, listing := slices.Clone(c.dialogs), c.partial, c.listErr, c.listing
	c.mu.Unlock()
	if listing != nil {
		listing()
	}
	for _, d := range list {
		if err := yield(d); err != nil {
			return false, err
		}
	}
	return !partial && err == nil, err
}

func (c *fakeConn) HasDialog(_ context.Context, chat tg.PeerID) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.askedGone = append(c.askedGone, chat)
	if err := c.goneErr[chat]; err != nil {
		return false, err
	}
	return !c.gone[chat], nil
}

func (c *fakeConn) DeleteChat(_ context.Context, chat tg.PeerID) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deleteErr != nil {
		return false, c.deleteErr
	}
	c.deleted = append(c.deleted, chat)
	c.gone[chat] = true
	return chat.Type != tg.PeerUser, nil
}

func (c *fakeConn) ReportSpam(_ context.Context, chat tg.PeerID) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reportErr != nil {
		return false, c.reportErr
	}
	c.reported = append(c.reported, chat)
	return !c.refused, nil
}

func (c *fakeConn) History(_ context.Context, peer tg.PeerID, beforeID, limit int) (tg.Page, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages = append(c.pages, fmt.Sprintf("%s<%d", peer, beforeID))
	if err := c.histErr[peer]; err != nil {
		return tg.Page{}, err
	}
	all := slices.Clone(c.history[peer])
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	var page tg.Page
	for _, m := range all {
		if (beforeID == 0 || m.ID < beforeID) && len(page.Messages) < limit {
			page.Messages = append(page.Messages, m)
		}
	}
	return page, nil
}

func (c *fakeConn) Messages(_ context.Context, peer tg.PeerID, ids []int) (tg.Found, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, fmt.Sprintf("%s:%d", peer, len(ids)))
	// As Telegram answers: each id asked about is a message, or an
	// explicit "no such message".
	var found tg.Found
	for _, id := range ids {
		i := slices.IndexFunc(c.history[peer], func(m tg.Message) bool { return m.ID == id })
		if i < 0 {
			found.Gone = append(found.Gone, id)
		} else {
			found.Messages = append(found.Messages, c.history[peer][i])
		}
	}
	return found, nil
}

func (c *fakeConn) MarkRead(_ context.Context, peer tg.PeerID, maxID int, unmark bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = append(c.read, fmt.Sprintf("%s<=%d unmark=%v", peer, maxID, unmark))
	return nil
}

func (c *fakeConn) SetArchived(_ context.Context, chat tg.PeerID, archived bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.archived = append(c.archived, fmt.Sprintf("%s %v", chat, archived))
	return nil
}

func (c *fakeConn) Block(_ context.Context, user tg.PeerID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.blocked = append(c.blocked, user)
	return nil
}

func (c *fakeConn) DownloadFile(_ context.Context, ref tg.FileRef, path string) error {
	c.mu.Lock()
	during := c.during
	c.mu.Unlock()
	if during != nil {
		during()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.downloads = append(c.downloads, ref.ID)
	if err := c.fileErr[ref.ID]; err != nil {
		if errors.Is(err, tg.ErrFileReferenceExpired) && string(ref.FileReference) == "fresh" {
			return os.WriteFile(path, c.files[ref.ID], 0o600)
		}
		return err
	}
	data, ok := c.files[ref.ID]
	if !ok {
		return errors.New("no such file")
	}
	return os.WriteFile(path, data, 0o600)
}

type fixture struct {
	t     *testing.T
	a     *Archiver
	conn  *fakeConn
	store *tgexport.Store
	root  string
	opts  Options
}

func newFixture(t *testing.T, change ...func(*Options)) *fixture {
	t.Helper()
	f := &fixture{t: t, conn: newFakeConn(), root: filepath.Join(t.TempDir(), "+15550100")}
	f.opts = Options{PagePause: time.Millisecond, FlushEvery: 20 * time.Millisecond, Logf: t.Logf}
	for _, c := range change {
		c(&f.opts)
	}
	f.open()
	return f
}

// open opens the folder as a start of the tool does.
func (f *fixture) open() {
	f.t.Helper()
	store, err := tgexport.Open(tgexport.Options{Root: f.root, Location: time.UTC})
	if err != nil {
		f.t.Fatal(err)
	}
	opts := f.opts
	opts.Store, opts.Conn = store, f.conn
	a, err := New(opts)
	if err != nil {
		f.t.Fatal(err)
	}
	f.a, f.store = a, store
}

func (f *fixture) restart() {
	f.t.Helper()
	f.a.Close()
	f.open()
}

func (f *fixture) handle(evs ...tg.Event) {
	f.t.Helper()
	for _, ev := range evs {
		if err := f.a.Handle(context.Background(), ev); err != nil {
			f.t.Fatalf("%T: %v", ev, err)
		}
	}
}

// work runs the background work until stop is called.
func (f *fixture) work() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	a := f.a
	wg.Go(func() { a.Work(ctx) })
	// As a started archiver does: waiting changes are written in time.
	wg.Go(func() { a.keepCurrent(ctx) })
	return func() { cancel(); wg.Wait() }
}

// settle runs the background work until the chat list was compared, all
// history is paged and every file that can be fetched is.
func (f *fixture) settle() {
	f.t.Helper()
	stop := f.work()
	defer stop()
	deadline := time.Now().Add(10 * time.Second)
	for !f.a.Listed() || f.a.HistoryLeft() > 0 {
		if time.Now().After(deadline) {
			f.t.Fatalf("history did not finish: %d chats left", f.a.HistoryLeft())
		}
		time.Sleep(2 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f.a.WaitMedia(ctx)
}

func (f *fixture) chat(peer tg.PeerID) *tgexport.Chat {
	f.t.Helper()
	c, err := f.store.Chat(StorePeer(peer))
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) message(peer tg.PeerID, id int) *tgexport.Message {
	f.t.Helper()
	f.a.Flush()
	m, err := f.chat(peer).Message(int64(id))
	if err != nil {
		f.t.Fatalf("message %d of %s: %v", id, peer, err)
	}
	return m
}

func (f *fixture) ids(peer tg.PeerID) []int64 {
	f.t.Helper()
	f.a.Flush()
	var out []int64
	for m, err := range f.chat(peer).Messages() {
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, m.ID)
	}
	return out
}

// header is the chat's name and type as its result.json has them.
func (f *fixture) header(peer tg.PeerID) (h struct{ Name, Type string }) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.chat(peer).Dir(), tgexport.ResultFile))
	if err == nil {
		err = json.Unmarshal(data, &h)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

func (f *fixture) result(peer tg.PeerID) string {
	f.t.Helper()
	f.a.Flush()
	data, err := os.ReadFile(filepath.Join(f.chat(peer).Dir(), tgexport.ResultFile))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

// pageOnce fetches and saves one page of a chat's history.
func (a *Archiver) pageOnce(ctx context.Context, peer tgexport.PeerID) (added int, more bool, err error) {
	added, _, more, err = a.pageRound(ctx, peer, 1)
	return added, more, err
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

var day = time.Date(2025, 3, 1, 9, 0, 0, 0, time.UTC)

func at(minute int) time.Time { return day.Add(time.Duration(minute) * time.Minute) }

func text(peer, from tg.PeerID, id int, body string) tg.Message {
	return tg.Message{ID: id, Peer: peer, From: from, Out: from == me, Date: at(id), Text: body}
}

func newMsg(m tg.Message) tg.NewMessage { return tg.NewMessage{Message: m} }

func photo(id int, fileID, size int64) *tg.Media {
	return &tg.Media{Kind: tg.MediaPhoto, Photo: &tg.Photo{
		ID: fileID, Width: 800, Height: 600, Size: size,
		File: tg.FileRef{Photo: true, ID: fileID, AccessHash: 9, FileReference: []byte("ref"), Size: "y"},
	}}
}

func document(fileID, size int64, name, mime, kind string) *tg.Media {
	return &tg.Media{Kind: tg.MediaDocument, Document: &tg.Document{
		ID: fileID, Kind: kind, FileName: name, MimeType: mime, Size: size,
		File: tg.FileRef{ID: fileID, AccessHash: 9, FileReference: []byte("ref")},
	}}
}

func TestNewMessageIsWrittenAsAnExportWould(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 5, "Tide's at six")
	m.ReplyTo = &tg.Reply{MessageID: 4}
	f.handle(newMsg(text(sam, me, 4, "When?")), newMsg(m))

	want := `{
 "name": "Sam Lee",
 "type": "personal_chat",
 "id": 102,
 "messages": [
  {
   "id": 4,
   "type": "message",
   "date": "2025-03-01T09:04:00",
   "date_unixtime": "1740819840",
   "from": "Ada Park",
   "from_id": "user101",
   "text": "When?",
   "text_entities": [
    {
     "type": "plain",
     "text": "When?"
    }
   ]
  },
  {
   "id": 5,
   "type": "message",
   "date": "2025-03-01T09:05:00",
   "date_unixtime": "1740819900",
   "from": "Sam Lee",
   "from_id": "user102",
   "reply_to_message_id": 4,
   "text": "Tide's at six",
   "text_entities": [
    {
     "type": "plain",
     "text": "Tide's at six"
    }
   ]
  }
 ]
}`
	if got := f.result(sam); got != want {
		t.Errorf("result.json:\n%s\nwant:\n%s", got, want)
	}
	if got := filepath.Base(f.chat(sam).Dir()); got != "Sam Lee" {
		t.Errorf("folder %q", got)
	}
	if f.a.Added() != 2 {
		t.Errorf("added %d", f.a.Added())
	}
}

func TestChatTypes(t *testing.T) {
	f := newFixture(t)
	f.conn.peers[tg.PeerID{Type: tg.PeerUser, ID: 104}] = tg.Peer{
		PeerID: tg.PeerID{Type: tg.PeerUser, ID: 104}, Kind: tg.KindBot, FirstName: "Tide Bot", Username: "tidebot",
	}
	bot := tg.PeerID{Type: tg.PeerUser, ID: 104}
	f.handle(
		newMsg(text(me, me, 1, "note to self")),
		newMsg(text(bot, bot, 2, "beep")),
		newMsg(text(crew, sam, 3, "ahoy")),
		newMsg(text(harbor, sam, 1, "lights on")),
	)
	for peer, want := range map[tg.PeerID]string{
		me: tgexport.ChatSavedMessages, bot: tgexport.ChatBot, crew: tgexport.ChatPrivateGroup, harbor: tgexport.ChatPrivateSupergroup,
	} {
		if got := f.header(peer).Type; got != want {
			t.Errorf("%s is a %s, want %s", peer, got, want)
		}
	}
	if got := filepath.Base(f.chat(me).Dir()); got != "Saved Messages" {
		t.Errorf("Saved Messages is in %q", got)
	}
	if strings.Contains(f.result(me), `"name"`) {
		t.Error("Saved Messages has a name in its header; an export has none")
	}
}

func TestChannelsAndPublicGroupsAreLeftOutUnlessAsked(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(gazette, gazette, 1, "High water")), newMsg(text(square, sam, 1, "hello all")),
		tg.EditedMessage{Message: text(gazette, gazette, 1, "High water at six")},
		tg.DeletedMessages{ChannelID: gazette.ID, IDs: []int{1}})
	// Private groups are saved; a public group and a channel are not.
	f.handle(newMsg(text(harbor, sam, 1, "lights on")))
	if chats := f.store.Chats(); len(chats) != 1 || f.header(harbor).Type != tgexport.ChatPrivateSupergroup {
		t.Fatalf("saved %v", chats)
	}
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[gazette], TopMessage: 2, UnreadCount: 3},
		{Peer: f.conn.peers[square], TopMessage: 1},
	}
	f.conn.history[gazette] = []tg.Message{text(gazette, gazette, 1, "High water"), text(gazette, gazette, 2, "Low water")}
	f.conn.history[square] = []tg.Message{text(square, sam, 1, "hello all")}
	f.settle()
	if chats := f.store.Chats(); len(chats) != 1 || f.a.Unread() != 0 {
		t.Fatalf("the chat list brought %v, unread %d", chats, f.a.Unread())
	}

	// Turned on later, both come in with their history, by the chat list
	// and the paging every start does.
	f.opts.IncludeChannels = true
	f.restart()
	f.settle()
	if got := f.header(gazette).Type; got != tgexport.ChatPublicChannel {
		t.Errorf("channel saved as %s", got)
	}
	if got := f.header(square).Type; got != tgexport.ChatPublicSupergroup || len(f.ids(square)) != 1 {
		t.Errorf("public group saved as %s", got)
	}
	if got := f.ids(gazette); !slices.Equal(got, []int64{1, 2}) || f.a.Unread() != 1 {
		t.Errorf("the channel's messages %v, unread %d", got, f.a.Unread())
	}

	// Turned off again: nothing new is saved, and the folder is left alone.
	f.opts.IncludeChannels = false
	f.restart()
	f.conn.history[gazette] = append(f.conn.history[gazette], text(gazette, gazette, 3, "Storm"))
	f.conn.dialogs[0].TopMessage = 3
	f.handle(newMsg(text(gazette, gazette, 3, "Storm")), newMsg(text(square, sam, 2, "more")), tg.DeletedMessages{ChannelID: gazette.ID, IDs: []int{1}},
		tg.EditedMessage{Message: text(gazette, gazette, 2, "changed")})
	f.settle()
	if got := f.ids(gazette); !slices.Equal(got, []int64{1, 2}) || f.message(gazette, 2).PlainText() != "Low water" || len(f.ids(square)) != 1 {
		t.Errorf("after turning it off: %v", got)
	}
	if f.a.Unread() != 0 || f.a.HistoryLeft() != 0 {
		t.Errorf("a channel no longer saved counts: unread %d, history left %d", f.a.Unread(), f.a.HistoryLeft())
	}
}

func TestALargeChatDoesNotKeepTheOthersWaiting(t *testing.T) {
	f := newFixture(t)
	for id := 1; id <= 100*(roundPages+2); id++ {
		f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, sam, id, "m"))
	}
	f.conn.history[crew] = []tg.Message{text(crew, noor, 5, "ahoy")}
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[harbor], TopMessage: 100 * (roundPages + 2)}, // the most recent, so the first
		{Peer: f.conn.peers[crew], TopMessage: 5},
	}
	f.settle()
	first := slices.Index(f.conn.pages, "chat:201<0")
	if first != roundPages {
		t.Errorf("the small chat's first page was request %d, want %d: after one round of the large one", first, roundPages)
	}
	if got := len(f.ids(harbor)); got != 100*(roundPages+2) {
		t.Errorf("the large chat has %d messages", got)
	}
}

func TestAChannelNobodyNamedIsNotGuessedAt(t *testing.T) {
	f := newFixture(t)
	unknown := tg.PeerID{Type: tg.PeerChannel, ID: 999}
	f.handle(newMsg(text(unknown, sam, 1, "?")))
	if chats := f.store.Chats(); len(chats) != 0 {
		t.Fatalf("saved %v", chats)
	}
}

func TestEditReplacesAndKeepsOnlyTheLatestText(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 5, "at six")))
	edited := text(sam, sam, 5, "at seven")
	edited.EditDate = at(9)
	f.handle(tg.EditedMessage{Message: edited})
	m := f.message(sam, 5)
	if m.PlainText() != "at seven" || !m.Edited.Equal(at(9)) {
		t.Errorf("after the edit: %q edited %v", m.PlainText(), m.Edited)
	}
	if strings.Contains(f.result(sam), "at six") {
		t.Error("the old text is still in result.json")
	}
	if f.a.Added() != 1 {
		t.Errorf("an edit counted as new: %d", f.a.Added())
	}
}

func TestEditOfAMessageNotSavedYetIsSaved(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 9, "newest")))
	f.handle(tg.EditedMessage{Message: text(sam, sam, 5, "older, edited")})
	if got := f.ids(sam); !slices.Equal(got, []int64{5, 9}) {
		t.Errorf("messages %v", got)
	}
}

func TestDeleteRemovesTheMessageAndItsFile(t *testing.T) {
	f := newFixture(t)
	m := text(harbor, sam, 7, "look")
	m.Media = photo(7, 7001, 5)
	f.conn.files[7001] = []byte("pixel")
	f.handle(newMsg(text(harbor, sam, 6, "stays")), newMsg(m))
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()
	saved := f.message(harbor, 7)
	file := filepath.Join(f.chat(harbor).Dir(), saved.Photo.Path)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the photo was not downloaded: %v", err)
	}
	// With a channel id: the chat is named.
	f.handle(tg.DeletedMessages{ChannelID: harbor.ID, IDs: []int{7, 55}})
	if got := f.ids(harbor); !slices.Equal(got, []int64{6}) {
		t.Errorf("after the delete: %v", got)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the deleted message's photo is still there (%v)", err)
	}
	if strings.Contains(f.result(harbor), "look") {
		t.Error("the deleted text is still in result.json")
	}
	// Again, as a redelivered batch would: nothing to do, no error.
	f.handle(tg.DeletedMessages{ChannelID: harbor.ID, IDs: []int{7}})
}

func TestDeleteWithoutAChannelFindsTheChat(t *testing.T) {
	f := newFixture(t)
	// Private chats and basic groups share one sequence of ids; a channel
	// numbers its own, and its message 11 is another message.
	f.handle(newMsg(text(sam, sam, 10, "one")), newMsg(text(crew, noor, 11, "two")), newMsg(text(sam, me, 12, "three")),
		newMsg(text(harbor, sam, 11, "not this one")))
	f.handle(tg.DeletedMessages{IDs: []int{11, 12, 400}})
	if got := f.ids(sam); !slices.Equal(got, []int64{10}) {
		t.Errorf("private chat: %v", got)
	}
	if got := f.ids(crew); len(got) != 0 {
		t.Errorf("group: %v", got)
	}
	if got := f.ids(harbor); !slices.Equal(got, []int64{11}) {
		t.Errorf("the supergroup lost a message of its own: %v", got)
	}
}

func TestDeleteOfAMessageStillDownloading(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 7, "")
	m.Media = photo(7, 7001, 5)
	f.handle(newMsg(m))
	if f.a.PendingMedia() != 1 {
		t.Fatalf("pending %d", f.a.PendingMedia())
	}
	f.handle(tg.DeletedMessages{IDs: []int{7}})
	if f.a.PendingMedia() != 0 {
		t.Errorf("the deleted message's file is still queued")
	}
}

func TestReactionsReplace(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(crew, sam, 3, "ahoy")))
	f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 3, Reactions: []tg.Reaction{
		{Emoji: "👍", Count: 2}, {CustomEmojiID: 77, Count: 1}, {Paid: true, Count: 3},
	}})
	m := f.message(crew, 3)
	if len(m.Reactions) != 3 || m.Reactions[0].Emoji != "👍" || m.Reactions[0].Count != 2 ||
		m.Reactions[1].Type != "custom_emoji" || m.Reactions[1].DocumentID != UnavailableEmoji || m.Reactions[2].Type != "paid" {
		t.Errorf("reactions %+v", m.Reactions)
	}
	f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 3})
	if m := f.message(crew, 3); len(m.Reactions) != 0 || strings.Contains(f.result(crew), "reactions") {
		t.Errorf("reactions taken back are still there: %+v", m.Reactions)
	}
	// Of a message that is not saved, or a chat that is not: nothing.
	f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 99, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}},
		tg.ReactionsChanged{Peer: gazette, MessageID: 1, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}})
}

func TestServiceMessages(t *testing.T) {
	f := newFixture(t)
	service := func(id int, from tg.PeerID, a tg.Action) tg.NewMessage {
		return newMsg(tg.Message{ID: id, Peer: crew, From: from, Date: at(id), Action: &a})
	}
	pin := tg.Message{ID: 4, Peer: crew, From: sam, Date: at(4), Action: &tg.Action{Kind: "pin_message"}, ReplyTo: &tg.Reply{MessageID: 2}}
	f.handle(
		service(1, me, tg.Action{Kind: "chat_create", Title: "Dock Crew", UserIDs: []int64{101, 102, 555}}),
		service(2, sam, tg.Action{Kind: "chat_edit_title", Title: "Dock Crew II"}),
		service(3, sam, tg.Action{Kind: "phone_call", Duration: 42, DiscardReason: "hangup"}),
		newMsg(pin),
		service(5, noor, tg.Action{Kind: "custom_action", Text: "The harbor master was here"}),
		service(6, noor, tg.Action{Kind: "something_new"}),
	)
	got := f.result(crew)
	for _, want := range []string{
		`"actor": "Ada Park",
   "actor_id": "user101",
   "action": "create_group",
   "title": "Dock Crew",
   "members": [
    "Ada Park",
    "Sam Lee",
    null
   ],
   "text": "",
   "text_entities": []`,
		`"action": "edit_group_title",
   "title": "Dock Crew II",`,
		`"action": "phone_call",
   "duration_seconds": 42,
   "discard_reason": "hangup",`,
		`"action": "pin_message",
   "message_id": 2,`,
		`"actor_id": "user103",
   "information_text": "The harbor master was here",`,
		`"action": "something_new",`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("result.json lacks:\n%s\nin:\n%s", want, got)
		}
	}
	if m := f.message(crew, 1); m.Type != tgexport.TypeService {
		t.Errorf("type %q", m.Type)
	}
}

func TestFormattedText(t *testing.T) {
	// Offsets count UTF-16 units: the emoji is two.
	body := "🚢 Read this at the site now"
	parts := textParts(body, []tg.Entity{
		{Kind: "bold", Offset: 8, Length: 4},
		{Kind: "text_url", Offset: 16, Length: 8, URL: "https://example.com/"},
		{Kind: "made_up", Offset: 25, Length: 3},
	})
	var got []string
	for _, p := range parts {
		got = append(got, p.Type+":"+p.Text)
	}
	want := []string{"plain:🚢 Read ", "bold:this", "plain: at ", "text_link:the site", "plain: ", "unknown:now"}
	if !slices.Equal(got, want) {
		t.Errorf("parts %q, want %q", got, want)
	}
	if parts[3].Href != "https://example.com/" {
		t.Errorf("href %q", parts[3].Href)
	}
}

func TestMediaArrivesLater(t *testing.T) {
	f := newFixture(t)
	p := text(sam, sam, 5, "the harbor")
	p.Media = photo(5, 5001, 5)
	d := text(sam, sam, 6, "")
	d.Media = document(6001, 3, "tides.pdf", "application/pdf", tg.DocFile)
	v := text(sam, sam, 7, "")
	v.Media = document(7001, 4, "", "audio/ogg", tg.DocVoice)
	f.conn.files[5001], f.conn.files[6001], f.conn.files[7001] = []byte("pixel"), []byte("pdf"), []byte("opus")
	f.handle(newMsg(p), newMsg(d), newMsg(v))

	// On disk at once, with the export's own words for a file not there.
	if m := f.message(sam, 5); m.Photo.Path != tgexport.FileNotIncluded || m.Photo.FileSize != 5 || m.Photo.Width != 800 {
		t.Fatalf("before the download: %+v", m.Photo)
	}
	if m := f.message(sam, 6); m.File.Path != tgexport.FileNotIncluded || m.File.Name != "tides.pdf" {
		t.Fatalf("before the download: %+v", m.File)
	}
	if f.a.PendingMedia() != 3 {
		t.Fatalf("pending %d", f.a.PendingMedia())
	}
	// The queue survives a restart.
	f.restart()
	if f.a.PendingMedia() != 3 {
		t.Fatalf("pending after a restart %d", f.a.PendingMedia())
	}
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()

	dir := f.chat(sam).Dir()
	for id, want := range map[int]struct{ path, data string }{
		5: {"photos/photo_1@01-03-2025_09-05-00.jpg", "pixel"},
		6: {"files/tides.pdf", "pdf"},
		7: {"voice_messages/audio_1@01-03-2025_09-07-00.ogg", "opus"},
	} {
		m := f.message(sam, id)
		got := ""
		if m.Photo != nil {
			got = m.Photo.Path
		} else {
			got = m.File.Path
		}
		if got != want.path {
			t.Errorf("message %d points to %q, want %q", id, got, want.path)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, got)); string(data) != want.data {
			t.Errorf("%s holds %q", got, data)
		}
	}
	if m := f.message(sam, 7); m.File.MediaType != "voice_message" {
		t.Errorf("media_type %q", m.File.MediaType)
	}
	if f.a.PendingMedia() != 0 {
		t.Errorf("pending %d", f.a.PendingMedia())
	}

	// Seen again (a redelivery, a page of history): the file stays, and is
	// not fetched twice.
	before := len(f.conn.downloads)
	f.handle(newMsg(p))
	if m := f.message(sam, 5); m.Photo.Path != "photos/photo_1@01-03-2025_09-05-00.jpg" || f.a.PendingMedia() != 0 {
		t.Errorf("seen again: %+v, pending %d", m.Photo, f.a.PendingMedia())
	}
	if len(f.conn.downloads) != before {
		t.Error("downloaded twice")
	}
}

func TestMediaReplacedByAnEdit(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 5, "")
	m.Media = photo(5, 5001, 5)
	f.conn.files[5001], f.conn.files[5002] = []byte("pixel"), []byte("another")
	f.handle(newMsg(m))
	stop := f.work()
	f.a.WaitMedia(context.Background())
	old := filepath.Join(f.chat(sam).Dir(), f.message(sam, 5).Photo.Path)
	m.Media, m.EditDate = photo(5, 5002, 7), at(8)
	f.handle(tg.EditedMessage{Message: m})
	f.a.WaitMedia(context.Background())
	stop()
	f.a.Flush()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the replaced photo is still there (%v)", err)
	}
	got := f.message(sam, 5).Photo
	if data, _ := os.ReadFile(filepath.Join(f.chat(sam).Dir(), got.Path)); string(data) != "another" || got.FileSize != 7 {
		t.Errorf("the new photo: %+v holds %q", got, data)
	}
}

func TestExpiredFileReferenceIsRefreshed(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 5, "")
	m.Media = photo(5, 5001, 5)
	f.conn.files[5001] = []byte("pixel")
	f.conn.fileErr[5001] = tg.ErrFileReferenceExpired
	fresh := m
	fresh.Media = photo(5, 5001, 5)
	fresh.Media.Photo.File.FileReference = []byte("fresh")
	f.conn.history[sam] = []tg.Message{fresh}
	f.handle(newMsg(m))
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()
	if got := f.message(sam, 5).Photo.Path; !isFile(got) {
		t.Errorf("photo %q", got)
	}
}

func TestExpiredFileReferenceRefreshBatchesPerPeer(t *testing.T) {
	f := newFixture(t)
	// Queue 120 expired photos in sam and 5 in noor: sam should refresh in
	// two batched Messages calls (100 + 20), never 120 individual RPCs, and
	// never mixing noor's message IDs into sam's batch.
	const samCount = 120
	const noorCount = 5
	queueExpired := func(peer tg.PeerID, baseFileID int64, count int) {
		for i := 1; i <= count; i++ {
			fileID := baseFileID + int64(i)
			m := text(peer, peer, i, "")
			m.Media = photo(i, fileID, 5)
			f.conn.files[fileID] = []byte("pixel")
			f.conn.fileErr[fileID] = tg.ErrFileReferenceExpired
			fresh := m
			fresh.Media = photo(i, fileID, 5)
			fresh.Media.Photo.File.FileReference = []byte("fresh")
			f.conn.history[peer] = append(f.conn.history[peer], fresh)
			f.handle(newMsg(m))
		}
	}
	queueExpired(sam, 10000, samCount)
	queueExpired(noor, 20000, noorCount)

	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()

	for i := 1; i <= samCount; i++ {
		if got := f.message(sam, i).Photo.Path; !isFile(got) {
			t.Fatalf("sam message %d photo = %q, want downloaded file", i, got)
		}
	}
	for i := 1; i <= noorCount; i++ {
		if got := f.message(noor, i).Photo.Path; !isFile(got) {
			t.Fatalf("noor message %d photo = %q, want downloaded file", i, got)
		}
	}

	f.conn.mu.Lock()
	asked := slices.Clone(f.conn.asked)
	f.conn.mu.Unlock()
	var samAsked, noorAsked []string
	for _, a := range asked {
		if strings.HasPrefix(a, sam.String()+":") {
			samAsked = append(samAsked, a)
		} else if strings.HasPrefix(a, noor.String()+":") {
			noorAsked = append(noorAsked, a)
		}
	}
	if len(samAsked) != 2 || samAsked[0] != fmt.Sprintf("%s:100", sam) || samAsked[1] != fmt.Sprintf("%s:20", sam) {
		t.Errorf("sam Messages batches = %v, want [%s:100 %s:20]", samAsked, sam, sam)
	}
	if len(noorAsked) != 1 || noorAsked[0] != fmt.Sprintf("%s:5", noor) {
		t.Errorf("noor Messages batches = %v, want [%s:5]", noorAsked, noor)
	}
}

func TestFailedDownloadIsRetriedThenGivenUp(t *testing.T) {
	old := retryAfter
	retryAfter = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { retryAfter = old }()
	f := newFixture(t)
	m := text(sam, sam, 5, "")
	m.Media = photo(5, 5001, 5) // the connection has no such file
	f.handle(newMsg(m))
	stop := f.work()
	deadline := time.Now().Add(10 * time.Second)
	for f.a.PendingMedia() > 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	stop()
	if got := f.message(sam, 5).Photo.Path; got != tgexport.FileUnavailable {
		t.Errorf("photo %q, want the export's unavailable", got)
	}
	if n := len(f.conn.downloads); n != 3 {
		t.Errorf("tried %d times, want 3", n)
	}
	// Seen again, it is not queued again.
	f.handle(newMsg(m))
	if f.a.PendingMedia() != 0 || f.message(sam, 5).Photo.Path != tgexport.FileUnavailable {
		t.Errorf("queued again: %d, %q", f.a.PendingMedia(), f.message(sam, 5).Photo.Path)
	}
}

func TestOversizedMediaIsNotDownloaded(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.MaxFileBytes = 10 })
	big := text(sam, sam, 5, "")
	big.Media = document(5001, 11, "film.mkv", "video/x-matroska", tg.DocVideo)
	small := text(sam, sam, 6, "")
	small.Media = document(6001, 10, "note.txt", "text/plain", tg.DocFile)
	f.conn.files[5001], f.conn.files[6001] = []byte("0123456789a"), []byte("0123456789")
	f.handle(newMsg(big), newMsg(small))
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()
	if m := f.message(sam, 5); m.File.Path != tgexport.FileTooLarge || m.File.Size != 11 {
		t.Errorf("the big file: %+v", m.File)
	}
	if m := f.message(sam, 6); m.File.Path != "files/note.txt" {
		t.Errorf("the small file: %+v", m.File)
	}
	if slices.Contains(f.conn.downloads, 5001) {
		t.Error("the big file was downloaded")
	}
}

func TestSelfDestructingMediaIsNeverDownloaded(t *testing.T) {
	f := newFixture(t)
	// As internal/tg hands it over: the timer, and no file location.
	once := text(sam, sam, 5, "")
	once.Media = &tg.Media{Kind: tg.MediaPhoto, SelfDestruct: true, TTLSeconds: 10, Spoiler: true,
		Photo: &tg.Photo{ID: 5001, Width: 800, Height: 600, Size: 5}}
	// And even if a location slipped through, it is not used.
	timed := text(sam, sam, 6, "")
	timed.Media = document(6001, 3, "clip.mp4", "video/mp4", tg.DocVideo)
	timed.Media.SelfDestruct, timed.Media.TTLSeconds = true, 30
	f.conn.files[5001], f.conn.files[6001] = []byte("pixel"), []byte("mp4")
	f.handle(newMsg(once), newMsg(timed))
	if f.a.PendingMedia() != 0 {
		t.Fatalf("queued %d", f.a.PendingMedia())
	}
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()
	if len(f.conn.downloads) != 0 {
		t.Fatalf("downloaded %v", f.conn.downloads)
	}
	// Telegram Desktop's words for a file it cannot have; the photo keeps
	// its size on screen.
	if !strings.Contains(f.result(sam), `"photo": "(File unavailable, please try again later)",
   "photo_file_size": 0,
   "width": 800,
   "height": 600,
   "media_spoiler": true,
   "self_destruct_period_seconds": 10,`) {
		t.Errorf("result.json:\n%s", f.result(sam))
	}
	if m := f.message(sam, 6); m.File.Path != tgexport.FileUnavailable || m.SelfDestructPeriodSeconds != 30 || m.File.Size != 0 {
		t.Errorf("the timed video: %+v, period %d", m.File, m.SelfDestructPeriodSeconds)
	}
	entries, _ := os.ReadDir(f.chat(sam).Dir())
	for _, e := range entries {
		if e.Name() != tgexport.ResultFile && e.Name() != tgexport.MirrorFile {
			t.Errorf("the folder holds unexpected entry %q: %v", e.Name(), entries)
		}
	}
	if len(entries) != 2 {
		t.Errorf("the folder should hold result.json and _chat.txt only: %v", entries)
	}
}

func TestSharedContactAndPlaces(t *testing.T) {
	f := newFixture(t)
	c := text(sam, sam, 5, "")
	c.Media = &tg.Media{Kind: tg.MediaContact, Contact: &tg.Contact{Phone: "15550123", FirstName: "Noor", VCard: "BEGIN:VCARD\nEND:VCARD\n"}}
	v := text(sam, sam, 6, "")
	v.Media = &tg.Media{Kind: tg.MediaVenue, Geo: &tg.Geo{Lat: 1.5, Long: 2.25}, Venue: &tg.Venue{Title: "The Quay", Address: "1 Dock Rd"}}
	f.handle(newMsg(c), newMsg(v), newMsg(c)) // the contact twice: one card
	m := f.message(sam, 5)
	if m.Contact.PhoneNumber != "+15550123" || m.Contact.VCard != "contacts/contact_1.vcard" {
		t.Errorf("contact %+v", m.Contact)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.chat(sam).Dir(), "contacts")); len(entries) != 1 {
		t.Errorf("cards: %v", entries)
	}
	if m := f.message(sam, 6); m.PlaceName != "The Quay" || m.Location == nil || m.Location.Latitude != 1.5 {
		t.Errorf("venue %+v %+v", m.PlaceName, m.Location)
	}
}

// Points as Telegram Desktop takes them: (0, 0) is a place, a venue that
// has none writes no location_information, a location without one null.
func TestPlacesWithoutAPoint(t *testing.T) {
	f := newFixture(t)
	null := text(sam, sam, 5, "")
	null.Media = &tg.Media{Kind: tg.MediaGeo, Geo: &tg.Geo{}}
	venue := text(sam, sam, 6, "")
	venue.Media = &tg.Media{Kind: tg.MediaVenue, Venue: &tg.Venue{Title: "The Quay"}}
	live := text(sam, sam, 7, "")
	live.Media = &tg.Media{Kind: tg.MediaGeoLive, Geo: &tg.Geo{NoPoint: true, LivePeriod: 900}}
	far := text(sam, sam, 8, "")
	far.Media = &tg.Media{Kind: tg.MediaGeo, Geo: &tg.Geo{Lat: 91}}
	f.handle(newMsg(null), newMsg(venue), newMsg(live), newMsg(far))
	if l := f.message(sam, 5).Location; l == nil || l.NoPoint || l.Latitude != 0 {
		t.Errorf("(0, 0): %+v", l)
	}
	if l := f.message(sam, 6).Location; l != nil {
		t.Errorf("venue without a point: %+v", l)
	}
	for _, id := range []int{7, 8} {
		if l := f.message(sam, id).Location; l == nil || !l.NoPoint {
			t.Errorf("message %d: %+v", id, l)
		}
	}
}

// The service actions Telegram Desktop writes without an "actor".
func TestActionsWithoutActor(t *testing.T) {
	f := newFixture(t)
	f.handle(
		newMsg(tg.Message{ID: 5, Peer: sam, From: sam, Date: at(5), Action: &tg.Action{Kind: "payment_sent", Currency: "EUR", Amount: 500}}),
		newMsg(tg.Message{ID: 6, Peer: sam, From: sam, Date: at(6), Action: &tg.Action{Kind: "screenshot_taken"}}),
	)
	if m := f.message(sam, 5); m.Actor != nil || m.Action != "send_payment" {
		t.Errorf("payment: actor %+v, action %q", m.Actor, m.Action)
	}
	if m := f.message(sam, 6); m.Actor == nil {
		t.Error("screenshot: no actor")
	}
}

// Same Telegram file sent repeatedly in one chat is downloaded once and
// shared across messages (matching Telegram Desktop's _fileCache), survives
// restarts, stays on disk while any message references it, and re-downloads
// once every referencing message is gone.
func TestRepeatedFileIsDeduplicatedPerChat(t *testing.T) {
	f := newFixture(t)
	sticker := func(peer tg.PeerID, id int) tg.Message {
		m := text(peer, peer, id, "")
		m.Media = document(88001, 4, "sticker.webp", "image/webp", tg.DocSticker)
		return m
	}
	f.conn.files[88001] = []byte("webp")
	// Two copies in the same batch: only one download, one file on disk.
	f.handle(newMsg(sticker(sam, 10)), newMsg(sticker(sam, 11)))
	f.settle()
	p10, p11 := f.message(sam, 10).File.Path, f.message(sam, 11).File.Path
	if p10 != "stickers/sticker.webp" || p11 != p10 {
		t.Fatalf("paths: %q and %q", p10, p11)
	}
	if got := len(f.conn.downloads); got != 1 {
		t.Fatalf("downloads = %d, want 1", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.chat(sam).Dir(), "stickers")); len(entries) != 1 {
		t.Fatalf("sticker files: %v", entries)
	}
	// After restart, a third copy reuses the cached path immediately with no download.
	f.open()
	f.handle(newMsg(sticker(sam, 12)))
	if got := f.message(sam, 12).File.Path; got != p10 {
		t.Fatalf("after restart: %q, want %q", got, p10)
	}
	if f.a.PendingMedia() != 0 || len(f.conn.downloads) != 1 {
		t.Fatalf("pending=%d downloads=%d", f.a.PendingMedia(), len(f.conn.downloads))
	}
	// Same file in another chat gets its own copy there.
	f.handle(newMsg(sticker(crew, 20)))
	f.settle()
	if got := f.message(crew, 20).File.Path; got != "stickers/sticker.webp" || len(f.conn.downloads) != 2 {
		t.Fatalf("other chat: %q downloads=%d", got, len(f.conn.downloads))
	}
	// Deleting one copy keeps the file on disk; deleting all copies removes it
	// and evicts the cache so a future message downloads it again.
	f.handle(tg.DeletedMessages{IDs: []int{10}})
	if _, err := os.Stat(filepath.Join(f.chat(sam).Dir(), p10)); err != nil {
		t.Fatalf("shared file deleted while still referenced: %v", err)
	}
	f.handle(tg.DeletedMessages{IDs: []int{11, 12}})
	if _, err := os.Stat(filepath.Join(f.chat(sam).Dir(), p10)); !os.IsNotExist(err) {
		t.Fatalf("file kept after all references deleted: %v", err)
	}
	f.handle(newMsg(sticker(sam, 13)))
	f.settle()
	if got := f.message(sam, 13).File.Path; !isFile(got) || len(f.conn.downloads) != 3 {
		t.Fatalf("re-download after eviction: %q downloads=%d", got, len(f.conn.downloads))
	}
}

// Mapped service actions write Telegram Desktop's action fields.
func TestMappedServiceActionFields(t *testing.T) {
	f := newFixture(t)
	f.handle(
		newMsg(tg.Message{ID: 1, Peer: sam, From: sam, Date: at(1), Action: &tg.Action{Kind: "requested_peer", ButtonID: 7, Peers: []tg.PeerID{crew}}}),
		newMsg(tg.Message{ID: 2, Peer: sam, From: sam, Date: at(2), Action: &tg.Action{Kind: "conference_call", Duration: 30, Active: false, Missed: true}}),
		newMsg(tg.Message{ID: 3, Peer: sam, From: sam, Date: at(3), Action: &tg.Action{Kind: "bot_allowed", AppID: 9, AppName: "Mini"}}),
		newMsg(tg.Message{ID: 4, Peer: sam, From: sam, Date: at(4), Action: &tg.Action{Kind: "bot_allowed", AttachMenu: true}}),
		newMsg(tg.Message{ID: 5, Peer: sam, From: sam, Date: at(5), Action: &tg.Action{Kind: "set_chat_theme", Text: "🔥"}}),
		newMsg(tg.Message{ID: 6, Peer: sam, From: sam, Date: at(6), Action: &tg.Action{Kind: "payment_refunded", Currency: "XTR", Amount: 50, Peer: sam, TransactionID: "ch_1"}}),
		newMsg(tg.Message{ID: 7, Peer: sam, From: sam, Date: at(7), Action: &tg.Action{Kind: "topic_edit", Title: "Dock", IconEmojiID: 555, HasIconEmojiID: true}}),
		newMsg(tg.Message{ID: 8, Peer: sam, From: sam, Date: at(8), Action: &tg.Action{Kind: "secure_values_sent", Values: []string{"passport", "email"}}}),
		newMsg(tg.Message{ID: 9, Peer: sam, From: sam, Date: at(9), Action: &tg.Action{Kind: "gift_code", Slug: "xyz", Days: 90, Unclaimed: true, ViaGiveaway: true, Peer: crew}}),
		newMsg(tg.Message{ID: 10, Peer: sam, From: sam, Date: at(10), Action: &tg.Action{Kind: "giveaway_results", Winners: 2, UnclaimedCount: 1, StarsOnly: true}}),
		newMsg(tg.Message{ID: 11, Peer: sam, From: sam, Date: at(11), Action: &tg.Action{Kind: "gift_stars", Stars: 250}}),
		newMsg(tg.Message{ID: 12, Peer: sam, From: sam, Date: at(12), Action: &tg.Action{Kind: "prize_stars", Stars: 100, Unclaimed: true, Peer: crew, GiveawayMsgID: 40, TransactionID: "tx_9"}}),
	)
	field := func(id int, key string) (tgexport.Value, bool) {
		for _, fl := range f.message(sam, id).ActionFields {
			if fl.Key == key {
				return fl.Value, true
			}
		}
		return tgexport.Value{}, false
	}
	if v, ok := field(1, "button_id"); !ok || v.Kind() != tgexport.KindNumber {
		t.Errorf("requested_peer button_id: %v %v", v, ok)
	}
	if v, ok := field(2, "is_missed"); !ok || func() bool { b, _ := v.Bool(); return !b }() {
		t.Errorf("conference_call is_missed: %v %v", v, ok)
	}
	if v, ok := field(3, "reason_app_name"); !ok || func() bool { s, _ := v.Str(); return s != "Mini" }() {
		t.Errorf("bot_allowed reason_app_name: %v %v", v, ok)
	}
	if m := f.message(sam, 4); m.Action != "attach_menu_bot_allowed" || m.Actor != nil {
		t.Errorf("attach_menu_bot_allowed: action=%q actor=%+v", m.Action, m.Actor)
	}
	if v, ok := field(5, "emoticon"); !ok || func() bool { s, _ := v.Str(); return s != "🔥" }() {
		t.Errorf("edit_chat_theme emoticon: %v %v", v, ok)
	}
	if v, ok := field(6, "charge_id"); !ok || func() bool { s, _ := v.Str(); return s != "ch_1" }() {
		t.Errorf("refunded_payment charge_id: %v %v", v, ok)
	}
	if v, ok := field(7, "new_icon_emoji_id"); !ok || func() bool { n, _ := v.Int(); return n != 555 }() {
		t.Errorf("topic_edit new_icon_emoji_id: %v %v", v, ok)
	}
	if v, ok := field(8, "values"); !ok || len(v.Items()) != 2 {
		t.Errorf("send_passport_values values: %v %v", v, ok)
	}
	if v, ok := field(9, "gift_code"); !ok || func() bool { s, _ := v.Str(); return s != "xyz" }() {
		t.Errorf("gift_code_prize gift_code: %v %v", v, ok)
	}
	if v, ok := field(10, "winners"); !ok || func() bool { n, _ := v.Int(); return n != 2 }() {
		t.Errorf("giveaway_results winners: %v %v", v, ok)
	}
	if v, ok := field(11, "amount_whole"); !ok || func() bool { n, _ := v.Int(); return n != 250 }() {
		t.Errorf("send_stars_gift amount_whole: %v %v", v, ok)
	}
	if v, ok := field(12, "transaction_id"); !ok || func() bool { s, _ := v.Str(); return s != "tx_9" }() {
		t.Errorf("stars_prize transaction_id: %v %v", v, ok)
	}
}

func TestRedeliveredBatchChangesNothing(t *testing.T) {
	f := newFixture(t)
	m := text(sam, sam, 7, "")
	m.Media = photo(7, 7001, 5)
	batch := []tg.Event{
		newMsg(text(sam, sam, 5, "one")),
		newMsg(text(sam, me, 6, "two")),
		newMsg(m),
		tg.EditedMessage{Message: func() tg.Message { e := text(sam, sam, 5, "one!"); e.EditDate = at(8); return e }()},
		tg.ReactionsChanged{Peer: sam, MessageID: 6, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}},
		tg.DeletedMessages{IDs: []int{6}},
		tg.ReadInbox{Peer: sam, MaxID: 5, StillUnread: 1},
	}
	ch, cancel := f.a.Subscribe()
	defer cancel()
	f.handle(batch...)
	first := f.result(sam)
	added, unread, pending := f.a.Added(), f.a.Unread(), f.a.PendingMedia()
	info, _ := os.Stat(filepath.Join(f.chat(sam).Dir(), tgexport.ResultFile))
	lines := len(ch)

	f.handle(batch...) // the whole batch again
	if got := f.result(sam); got != first {
		t.Errorf("the second delivery changed result.json:\n%s\nwas:\n%s", got, first)
	}
	if f.a.Added() != added+1 { // message 6 was deleted, so it is new again, and deleted again
		t.Errorf("added %d, was %d", f.a.Added(), added)
	}
	if f.a.Unread() != unread || f.a.PendingMedia() != pending {
		t.Errorf("unread %d (was %d), pending %d (was %d)", f.a.Unread(), unread, f.a.PendingMedia(), pending)
	}
	if got := f.ids(sam); !slices.Equal(got, []int64{5, 7}) {
		t.Errorf("messages %v", got)
	}
	_ = info
	// The edit, already applied, is not announced again.
	edits := 0
	for range len(ch) - lines {
		if m := <-ch; m.Kind == "edit" {
			edits++
		}
	}
	for range lines {
		<-ch
	}
	if edits != 0 {
		t.Errorf("the edit was announced again %d times", edits)
	}
}

func TestHistoryIsPagedNewestFirstAndResumes(t *testing.T) {
	f := newFixture(t)
	for id := 1; id <= 250; id++ {
		f.conn.history[sam] = append(f.conn.history[sam], text(sam, sam, id, fmt.Sprintf("message %d", id)))
	}
	f.conn.history[crew] = []tg.Message{text(crew, noor, 300, "ahoy")}
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[crew], TopMessage: 300},
		{Peer: f.conn.peers[sam], TopMessage: 250},
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	// One page of the first chat by the list's order, then stopped.
	if _, more, err := f.a.pageOnce(context.Background(), StorePeer(crew)); err != nil || !more {
		t.Fatalf("first page: more %v, err %v", more, err)
	}
	if _, _, err := f.a.pageOnce(context.Background(), StorePeer(sam)); err != nil {
		t.Fatal(err)
	}
	if got := f.ids(sam); len(got) != 100 || got[0] != 151 || got[99] != 250 {
		t.Fatalf("after one page: %d messages, %d…%d", len(got), got[0], got[len(got)-1])
	}
	f.restart() // how far each chat got is remembered
	f.settle()
	if got := f.ids(sam); len(got) != 250 || got[0] != 1 {
		t.Fatalf("after the rest: %d messages from %d", len(got), got[0])
	}
	want := []string{"chat:201<0", "user:102<0", "chat:201<300", "user:102<151", "user:102<51", "user:102<1"}
	if !slices.Equal(f.conn.pages, want) {
		t.Errorf("requests %v, want %v", f.conn.pages, want)
	}
	if left := f.a.HistoryLeft(); left != 0 {
		t.Errorf("%d chats left", left)
	}
	done := HistoryComplete(f.root)
	if !done[StorePeer(sam)] || !done[StorePeer(crew)] {
		t.Errorf("complete: %v", done)
	}
	// Complete chats are not asked about again.
	n := len(f.conn.pages)
	f.restart()
	f.settle()
	if len(f.conn.pages) != n {
		t.Errorf("a complete chat was paged again: %v", f.conn.pages[n:])
	}
}

func TestRestartFindsTheGap(t *testing.T) {
	f := newFixture(t)
	for id := 1; id <= 5; id++ {
		f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, sam, id, fmt.Sprintf("old %d", id)))
	}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 5}}
	f.settle()
	if got := f.ids(harbor); len(got) != 5 {
		t.Fatalf("saved %v", got)
	}
	// While the tool was away the chat went on, far past one page, and a
	// message already saved was deleted; no event told any of it.
	for id := 6; id <= 230; id++ {
		f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, noor, id, fmt.Sprintf("missed %d", id)))
	}
	f.conn.dialogs[0].TopMessage = 230
	f.conn.pages = nil
	f.restart()
	f.settle()
	got := f.ids(harbor)
	if len(got) != 230 || got[0] != 1 || got[229] != 230 {
		t.Fatalf("after the restart: %d messages", len(got))
	}
	want := []string{"channel:301<231", "channel:301<131", "channel:301<31"}
	if !slices.Equal(f.conn.pages, want) {
		t.Errorf("requests %v, want %v", f.conn.pages, want)
	}
}

func TestChannelGapIsPaged(t *testing.T) {
	f := newFixture(t)
	f.conn.history[harbor] = []tg.Message{text(harbor, sam, 1, "old")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 1}}
	f.settle()
	for id := 2; id <= 150; id++ {
		f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, noor, id, "missed"))
	}
	f.conn.dialogs[0].TopMessage = 150
	stop := f.work()
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 150, Messages: []tg.Message{text(harbor, noor, 150, "missed")}})
	deadline := time.Now().Add(10 * time.Second)
	for (len(f.ids(harbor)) != 150 || f.a.HistoryLeft() != 0) && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	stop()
	if got := f.ids(harbor); len(got) != 150 {
		t.Fatalf("after the gap: %d messages", len(got))
	}
	if f.a.HistoryLeft() != 0 {
		t.Errorf("the gap is still open")
	}
}

func TestAccountGapComparesTheChatListAgain(t *testing.T) {
	f := newFixture(t)
	f.conn.history[sam] = []tg.Message{text(sam, sam, 1, "old")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 1}}
	f.settle()
	f.conn.history[sam] = append(f.conn.history[sam], text(sam, sam, 2, "missed"))
	f.conn.dialogs[0].TopMessage = 2
	f.handle(tg.AccountGap{})
	f.settle()
	if got := f.ids(sam); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("messages %v", got)
	}
}

func TestChatRenameChangesTheHeaderNotTheFolder(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(crew, sam, 3, "ahoy")))
	renamed := f.conn.peers[crew]
	renamed.Title = "Dock Crew II"
	f.handle(tg.PeerChanged{Peer: renamed})
	c := f.chat(crew)
	if f.header(crew).Name != "Dock Crew II" || filepath.Base(c.Dir()) != "Dock Crew" {
		t.Errorf("header %q in folder %q", f.header(crew).Name, filepath.Base(c.Dir()))
	}
	// The chat list tells of a rename too.
	renamed.Title = "Dock Crew III"
	f.conn.peers[crew] = renamed
	f.conn.dialogs = []tg.Dialog{{Peer: renamed, TopMessage: 3}}
	f.conn.history[crew] = []tg.Message{text(crew, sam, 3, "ahoy")}
	f.settle()
	if got := f.header(crew).Name; got != "Dock Crew III" {
		t.Errorf("header %q", got)
	}
}

func TestSenderNamesAreAsKnownWhenSaved(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(crew, sam, 3, "ahoy")))
	later := f.conn.peers[sam]
	later.FirstName, later.LastName = "Samuel", "Lee"
	f.conn.peers[sam] = later
	f.handle(tg.NewMessage{Message: text(crew, sam, 4, "again"), Peers: []tg.Peer{later}})
	if a, b := f.message(crew, 3).From.Name, f.message(crew, 4).From.Name; a != "Sam Lee" || b != "Samuel Lee" {
		t.Errorf("names %q, %q", a, b)
	}
	gone := tg.PeerID{Type: tg.PeerUser, ID: 555}
	f.handle(tg.NewMessage{Message: text(crew, gone, 5, "…"), Peers: []tg.Peer{{PeerID: gone, Kind: tg.KindUser, Deleted: true}}})
	if m := f.message(crew, 5); m.From.Name != "" || m.From.ID != "user555" {
		t.Errorf("a deleted account: %+v", m.From)
	}
}

// A message that comes while the chat list is read is newer than what the
// list says of its chat: the chat stays unread, until a list read after it
// says otherwise.
func TestAMessageWhileTheChatListIsReadStaysUnread(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 5, ReadInboxMaxID: 5}}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.a.Unread(); got != 0 {
		t.Fatalf("unread %d before the message", got)
	}
	f.conn.listing = func() { f.handle(newMsg(text(sam, sam, 6, "lunch?"))) }
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Sam Lee"}) {
		t.Errorf("the list read before the message took it in after: unread %q", got)
	}
	// Read on the phone, and the next list says so.
	f.conn.listing = nil
	f.conn.dialogs[0].TopMessage, f.conn.dialogs[0].ReadInboxMaxID = 6, 6
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.a.Unread(); got != 0 {
		t.Errorf("the next list's word is not taken: unread %d", got)
	}
}

func TestUnreadSeedingAndUpdates(t *testing.T) {
	f := newFixture(t)
	forever := time.Now().Add(100 * 365 * 24 * time.Hour)
	f.conn.dialogs = []tg.Dialog{
		{Peer: f.conn.peers[sam], TopMessage: 5, UnreadCount: 2, ReadInboxMaxID: 3},
		{Peer: f.conn.peers[noor], TopMessage: 6},
		{Peer: f.conn.peers[crew], TopMessage: 7, UnreadMark: true},
		{Peer: f.conn.peers[harbor], TopMessage: 8, UnreadCount: 9, MuteUntil: forever},               // muted
		{Peer: tg.Peer{PeerID: me, Kind: tg.KindUser}, TopMessage: 9, UnreadCount: 1, Archived: true}, // archived
		{Peer: f.conn.peers[gazette], TopMessage: 1, UnreadCount: 4},                                  // not saved
	}
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.a.Unread(); got != 2 {
		t.Fatalf("seeded unread %d, want 2 (one with messages, one marked)", got)
	}
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Dock Crew", "Sam Lee"}) {
		t.Errorf("the seeded unread chats are named %q", got)
	}
	// Read on some device: Telegram says so, and nothing here ever does.
	f.handle(tg.ReadInbox{Peer: sam, MaxID: 5, StillUnread: 0})
	if got := f.a.Unread(); got != 1 {
		t.Errorf("after reading: %d", got)
	}
	f.handle(tg.DialogUnreadMark{Peer: crew, Unread: false})
	if got := f.a.Unread(); got != 0 {
		t.Errorf("after the mark went: %d", got)
	}
	// A message from someone else makes its chat unread; one's own, or one
	// already read past, does not.
	f.handle(newMsg(text(noor, noor, 10, "hello")), newMsg(text(sam, me, 11, "mine")), newMsg(text(sam, sam, 4, "old")))
	if got := f.a.Unread(); got != 1 {
		t.Errorf("after an incoming message: %d", got)
	}
	// They are named for the bar, the one written to last first.
	f.handle(newMsg(text(sam, sam, 13, "and me")))
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Sam Lee", "Noor Haddad"}) {
		t.Errorf("the unread chats are named %q", got)
	}
	f.handle(newMsg(text(noor, noor, 14, "hello again")))
	if got := namesOf(f.a.UnreadChats()); !slices.Equal(got, []string{"Noor Haddad", "Sam Lee"}) {
		t.Errorf("after the first wrote again they are named %q", got)
	}
	f.handle(tg.ReadInbox{Peer: sam, MaxID: 13, StillUnread: 0})
	// Muted and archived chats are not counted, whatever arrives.
	f.handle(newMsg(text(harbor, sam, 12, "muted")), tg.NotifySettingsChanged{Peer: noor, MuteUntil: forever})
	if got := f.a.Unread(); got != 0 {
		t.Errorf("after muting: %d", got)
	}
	f.handle(tg.NotifySettingsChanged{Peer: noor}, tg.NotifySettingsChanged{Peer: harbor})
	if got := f.a.Unread(); got != 2 {
		t.Errorf("after unmuting both: %d", got)
	}
	f.handle(tg.FolderChanged{Peer: harbor, Archived: true})
	if got := f.a.Unread(); got != 1 {
		t.Errorf("after archiving: %d", got)
	}
	f.handle(tg.FolderChanged{Peer: me}, tg.DialogUnreadMark{Peer: crew, Unread: true})
	if got := f.a.Unread(); got != 3 {
		t.Errorf("out of the archive, and a mark: %d", got)
	}
	// Kept over a restart, until the chat list says otherwise.
	f.restart()
	if got := f.a.Unread(); got != 3 {
		t.Errorf("after a restart: %d", got)
	}
	f.conn.dialogs = f.conn.dialogs[:1]
	f.conn.dialogs[0].UnreadCount = 0
	if err := f.a.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.a.Unread(); got != 0 {
		t.Errorf("after the chat list said all is read: %d", got)
	}
}

func TestStatusAndStanding(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.a.Start(ctx)
	if got := f.a.Standing(); got != "connecting" {
		t.Errorf("standing %q", got)
	}
	f.handle(tg.ConnectionState{State: tg.Connected}, newMsg(text(sam, sam, 1, "hi")))
	if got := f.a.Standing(); got != "connected" {
		t.Errorf("standing %q", got)
	}
	f.handle(tg.ConnectionState{State: tg.Disconnected})
	st, err := ReadStatus(f.root)
	if err != nil || st.Connected || st.PID != os.Getpid() || st.LastConnected.IsZero() {
		t.Errorf("status %+v, %v", st, err)
	}
	f.a.Halt("the app key was refused")
	if got := f.a.Standing(); got != "stopped" {
		t.Errorf("standing %q", got)
	}
	f.handle(tg.ConnectionState{State: tg.LoggedOut})
	if got := f.a.Standing(); got != "unlinked" {
		t.Errorf("standing %q", got)
	}
	cancel()
	f.a.Close()
	st, _ = ReadStatus(f.root)
	if !st.Stopped || !st.LoggedOut || st.NewMessages != 1 || st.LastSaved.IsZero() {
		t.Errorf("final status %+v", st)
	}
	// Why it stopped stays on show for the next start.
	f.open()
	if got := f.a.Standing(); got != "unlinked" {
		t.Errorf("standing after a restart %q", got)
	}
}

func TestWatchLines(t *testing.T) {
	old := mediaWait
	mediaWait = time.Minute
	defer func() { mediaWait = old }()
	f := newFixture(t)
	ch, cancel := f.a.Subscribe()
	defer cancel()
	next := func() watch.Message {
		t.Helper()
		select {
		case m := <-ch:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("nothing published")
			return watch.Message{}
		}
	}
	f.handle(newMsg(text(crew, sam, 3, "ahoy")))
	ref := filepath.Join(f.root, "Dock Crew", "result.json")
	want := watch.Message{
		Account: "+15550100", ID: "3", Thread: "chat201", Chat: "Dock Crew", At: at(3).UnixMilli(),
		From: "Sam Lee", Kind: "text", Text: "ahoy", Ref: ref,
	}
	if got := next(); !reflect.DeepEqual(got, want) {
		t.Errorf("new message:\n%+v\nwant\n%+v", got, want)
	}
	f.handle(newMsg(text(crew, me, 4, "mine")))
	if got := next(); !got.FromMe || got.From != "Ada Park" {
		t.Errorf("own message: %+v", got)
	}
	edited := text(crew, sam, 3, "ahoy there")
	edited.EditDate = at(9)
	f.handle(tg.EditedMessage{Message: edited})
	select {
	case got := <-ch:
		t.Fatalf("an edit was announced before it was in result.json: %+v", got)
	case <-time.After(30 * time.Millisecond):
	}
	if strings.Contains(string(mustRead(t, ref)), "ahoy there") {
		t.Fatal("the edit was written at once, not with the chat's other changes")
	}
	f.a.Flush()
	if !strings.Contains(string(mustRead(t, ref)), "ahoy there") {
		t.Fatal("the edit is not in result.json after the flush")
	}
	if got := next(); got.Kind != "edit" || got.Text != "ahoy there" || got.ID != fmt.Sprintf("3:edit-%d", at(9).UnixMilli()) || got.At != at(9).UnixMilli() {
		t.Errorf("edit: %+v", got)
	}
	// An edit that changes no text (Telegram sends one for a poll's votes)
	// is saved, not announced; changed reactions are announced once
	// written, with the message's whole new list.
	f.handle(tg.EditedMessage{Message: edited})
	f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 3, Reactions: []tg.Reaction{{Emoji: "👍", Count: 2, Recent: []tg.Reactor{{From: sam, Date: at(10)}, {From: me, Date: at(11)}}}}})
	select {
	case got := <-ch:
		t.Fatalf("reactions were announced before they were in result.json: %+v", got)
	case <-time.After(30 * time.Millisecond):
	}
	f.a.Flush()
	if got := next(); got.Kind != "react" || !strings.HasPrefix(got.ID, "3:react-") || got.Text != "ahoy there" ||
		!reflect.DeepEqual(got.Reactions, []watch.Reaction{{Emoji: "👍", Count: 2, From: []string{"Sam Lee", "Ada Park"}, Mine: true}}) {
		t.Errorf("reactions: %+v", got)
	}
	if body := string(mustRead(t, ref)); !strings.Contains(body, `"from_id": "user102"`) || !strings.Contains(body, `"recent"`) {
		t.Errorf("who reacted is not in result.json:\n%s", body)
	}
	f.handle(tg.ReactionsChanged{Peer: crew, MessageID: 3})
	f.a.Flush()
	if got := next(); got.Kind != "react" || got.Reactions != nil {
		t.Errorf("the last reaction taken away: %+v", got)
	}
	service := tg.Message{ID: 5, Peer: crew, From: sam, Date: at(5), Action: &tg.Action{Kind: "chat_edit_title", Title: "Dock Crew II"}}
	f.handle(newMsg(service))
	if got := next(); got.Kind != "system" || got.Text != "edit_group_title" || got.ID != "5" {
		t.Errorf("service message: %+v", got)
	}
	// A message with a file waits for the file.
	m := text(crew, sam, 6, "look")
	m.Media = photo(6, 6001, 5)
	f.conn.files[6001] = []byte("pixel")
	f.handle(newMsg(m))
	select {
	case got := <-ch:
		t.Fatalf("published before its file: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
	stop := f.work()
	got := next()
	stop()
	if got.Kind != "media" || got.Text != "look" || got.Media != filepath.Join(f.root, "Dock Crew", "photos", "photo_1@01-03-2025_09-06-00.jpg") {
		t.Errorf("media message: %+v", got)
	}
	if _, err := os.Stat(got.Media); err != nil {
		t.Errorf("its file is not there: %v", err)
	}
	f.handle(tg.DeletedMessages{IDs: []int{6}})
	if got := next(); got.Kind != "delete" || !strings.HasPrefix(got.ID, "6:delete-") || got.Text != "" || got.Media != "" || got.From != "Sam Lee" {
		t.Errorf("delete: %+v", got)
	}
	// History is not announced.
	f.conn.history[crew] = []tg.Message{text(crew, noor, 1, "long ago")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[crew], TopMessage: 5}}
	f.settle()
	select {
	case got := <-ch:
		t.Errorf("history was announced: %+v", got)
	default:
	}
	// Catching up: what is saved now, oldest first.
	since := f.a.MessagesSince(at(3).UnixMilli())
	var ids []string
	for _, m := range since {
		ids = append(ids, m.ID+":"+m.Kind)
	}
	if !slices.Equal(ids, []string{"3:text", "4:text", "5:system"}) {
		t.Errorf("since: %v", ids)
	}
}

func TestSettingsAreKeptInTheAccountFolder(t *testing.T) {
	root := t.TempDir()
	if must(LoadSettings(root)).IncludeChannels {
		t.Fatal("channels are included by default")
	}
	if err := SaveSettings(root, Settings{IncludeChannels: true}); err != nil {
		t.Fatal(err)
	}
	if !must(LoadSettings(root)).IncludeChannels {
		t.Error("the choice was not kept")
	}
}

func TestBackfillOneChat(t *testing.T) {
	f := newFixture(t)
	for id := 1; id <= 250; id++ {
		f.conn.history[sam] = append(f.conn.history[sam], text(sam, sam, id, "m"))
	}
	f.handle(newMsg(text(sam, sam, 250, "m")))
	res, err := f.a.Backfill(context.Background(), StorePeer(sam), 2)
	if err != nil || res.Done || res.Pages != 2 || res.Added != 199 || !res.Oldest.Equal(at(51)) {
		t.Fatalf("two pages: %+v, %v", res, err)
	}
	res, err = f.a.Backfill(context.Background(), StorePeer(sam), 0)
	if err != nil || !res.Done || res.Added != 50 || res.Folder != "Sam Lee" || !res.Oldest.Equal(at(1)) {
		t.Fatalf("the rest: %+v, %v", res, err)
	}
	if _, err := f.a.Backfill(context.Background(), StorePeer(noor), 0); err == nil {
		t.Error("backfilled a chat that is not saved")
	}
}
