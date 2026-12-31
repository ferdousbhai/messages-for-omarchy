package sigarchiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

const (
	kai  = "0a1b2c3d-0000-4000-8000-00000000000d" // nobody the account knows
	lena = "0a1b2c3d-0000-4000-8000-00000000000e" // in the address book, never written to
	omar = "0a1b2c3d-0000-4000-8000-00000000000f" // nobody the account knows, either
)

// strangers is the people of these tests: Sam and Noor, whom the account
// accepted; Kai and Omar, whom Signal's records make strangers; Lena, whom
// they do too, but who is in the account's address book.
func strangers() map[string]sig.Person {
	return map[string]sig.Person{
		sam:  {ACI: sam, Number: "+15550101", ProfileGiven: "Sam", ProfileFamily: "Okafor", Accepted: true},
		noor: {ACI: noor, ProfileGiven: "Noor", Accepted: true},
		kai:  {ACI: kai, ProfileGiven: "Kai", ProfileFamily: "Lindqvist", Stranger: true},
		omar: {ACI: omar, ProfileGiven: "Omar", Stranger: true},
		lena: {ACI: lena, ProfileGiven: "L", ContactGiven: "Lena", ContactFamily: "Brandt", Stranger: true},
	}
}

// groupOf is a group other than the crew, by the byte its key is made of.
func groupOf(key byte) sig.Chat {
	k := bytes.Repeat([]byte{key}, 32)
	id, err := sig.GroupID(k)
	if err != nil {
		panic(err)
	}
	return sig.Chat{GroupID: id, GroupMasterKey: k}
}

// has gives the made-up Signal a group as its servers hold it.
func (c *fakeConn) has(chat sig.Chat, title string, revision uint32, members ...sig.GroupMember) {
	if c.groups == nil {
		c.groups = map[string]sig.Group{}
	}
	c.groups[chat.GroupID] = sig.Group{
		ID: chat.GroupID, MasterKey: chat.GroupMasterKey, Title: title, Revision: revision,
		AccessAttributes: "member", AccessMembers: "member", AccessInviteLink: "unsatisfiable", Members: members,
	}
}

func namesOf(list []Named) []string {
	var out []string
	for _, c := range list {
		out = append(out, c.Name)
	}
	return out
}

// key is the chat a conversation has in the file, as the Screener names it.
func (e *env) key(chat sig.Chat) string {
	e.t.Helper()
	id, ok := e.arc.findChat(chat)
	if !ok {
		e.t.Fatalf("no chat for %+v", chat)
	}
	return chatKey(id)
}

func (e *env) screen(chat sig.Chat) string { return e.arc.screen.State(e.key(chat)) }

const sec = uint64(1000)

// A chat someone the account doesn't know begins waits in the Screener
// instead of counting as unread; someone it accepted or has in its address
// book, and a group it was in before, never do.
func TestStrangersWaitInTheScreener(t *testing.T) {
	conn := &fakeConn{people: strangers()}
	club := groupOf(5)
	conn.has(club, "Chess Club", 4, sig.GroupMember{ServiceID: kai, Admin: true}, sig.GroupMember{ServiceID: ada, JoinedAt: 4})
	e := newEnv(t, "", conn)
	e.connect()

	e.handle(in(sam, direct(sam), t0+10*sec, "Hi"))          // accepted
	e.handle(in(lena, direct(lena), t0+20*sec, "it's Lena")) // in the address book
	e.handle(in(noor, crew(), t0+25*sec, "anyone?"))         // a group the account was in before
	e.handle(in(kai, direct(kai), t0+30*sec, "hello"))       // nobody it knows
	added := in(kai, club, t0+40*sec, "")                    // a group it is added to
	added.GroupRevision, added.GroupChange = 4, &sig.GroupChange{UpdaterACI: kai, Revision: 4, Added: []string{ada}}
	e.handle(added)
	e.handle(in(kai, club, t0+41*sec, "welcome"))

	if got := namesOf(e.arc.UnreadChats()); !slices.Equal(got, []string{"Crew", "Lena Brandt", "Sam Okafor"}) {
		t.Fatalf("unread chats %q: only the three the account knows count", got)
	}
	if n := e.arc.Unread(); n != 3 {
		t.Fatalf("unread %d, want 3", n)
	}
	// Each says when it was last written to, for the bar.
	if got := e.arc.UnreadChats(); got[0].At != int64(t0/1000+25) || got[2].At != int64(t0/1000+10) {
		t.Errorf("when the unread chats were written to: %+v", got)
	}
	// And which chat it is, with what its newest message says.
	for _, chat := range e.arc.UnreadChats() {
		m, ok := e.arc.NewestMessage(chat.ID)
		if chat.ID == "" || !ok || m.FromMe || m.Text == "" || m.At/1000 != chat.At {
			t.Errorf("%s (%q): newest %+v (%v)", chat.Name, chat.ID, m, ok)
		}
	}
	if _, ok := e.arc.NewestMessage("nobody"); ok {
		t.Error("a chat that is none has a newest message")
	}
	waiting := e.arc.WaitingChats()
	if len(waiting) != 2 || waiting[0].Name != "Chess Club" || waiting[0].At != int64(t0/1000+41) || waiting[1].Name != "Kai Lindqvist" || waiting[1].At != int64(t0/1000+30) {
		t.Fatalf("waiting %+v: the group and the stranger, the one written to last first", waiting)
	}
	// It is saved like any other chat.
	if f := e.file(); !strings.Contains(f, `"body":"hello"`) || !strings.Contains(f, `"body":"welcome"`) {
		t.Fatalf("the waiting chats were not saved: %s", f)
	}

	// Yes: it counts from now on. No: never.
	if err := e.arc.screen.Set(e.key(direct(kai)), screen.In); err != nil {
		t.Fatal(err)
	}
	if err := e.arc.screen.Set(e.key(club), screen.Out); err != nil {
		t.Fatal(err)
	}
	if n := e.arc.Unread(); n != 4 {
		t.Fatalf("unread %d after letting one in and refusing one, want 4", n)
	}
	e.handle(in(kai, club, t0+50*sec, "still here"))
	if n, w := e.arc.Unread(), e.arc.WaitingChats(); n != 4 || len(w) != 0 {
		t.Fatalf("a refused chat came back: unread %d, waiting %+v", n, w)
	}
	// The list is the account's: a restart, and a new session, keep it.
	root, refused := e.store.Root(), e.key(club)
	e.close()
	if err := ResetSession(root); err != nil {
		t.Fatal(err)
	}
	if st := OpenScreener(root).State(refused); st != screen.Out {
		t.Errorf("after a new session the refused chat is %s", st)
	}
}

// Writing in a chat, from any of the account's devices, is a yes.
func TestAnsweringLetsAChatIn(t *testing.T) {
	e := newEnv(t, "", &fakeConn{people: strangers()})
	e.connect()
	e.handle(in(kai, direct(kai), t0, "hello"))
	if st := e.screen(direct(kai)); st != screen.Waiting {
		t.Fatalf("a stranger's chat is %s, want waiting", st)
	}
	e.handle(in(ada, direct(kai), t0+10, "who is this?")) // from the phone
	if st := e.screen(direct(kai)); st != screen.In {
		t.Fatalf("after answering it is %s, want in", st)
	}
	// A chat the account begins itself never waits.
	e.handle(in(ada, direct(omar), t0+20, "hi"))
	e.handle(in(omar, direct(omar), t0+30, "hi!"))
	if st := e.screen(direct(omar)); st != screen.In {
		t.Fatalf("a chat the account began is %s, want in", st)
	}
	// What `sigcli send` sends is the account writing, too.
	e.handle(in(kai, direct(kai), t0+40, "still here"))
	if err := e.arc.RecordSent(direct(kai), sig.Outgoing{Text: "hello back"}, sig.Sent{Timestamp: t0 + 50}); err != nil {
		t.Fatal(err)
	}
	if st := e.screen(direct(kai)); st != screen.In {
		t.Fatalf("after `send` it is %s, want in", st)
	}
	// Nobody is held back on a guess when Signal can't be asked who someone is.
	unknown := "0a1b2c3d-0000-4000-8000-000000000099"
	e.handle(in(unknown, direct(unknown), t0+60, "hello"))
	if st := e.screen(direct(unknown)); st != screen.In {
		t.Fatalf("unknown contact chat is %s, want in", st)
	}
	if n := e.arc.Unread(); n != 2 {
		t.Errorf("unread %d, want Omar and unknown", n)
	}
}

// What a phone's history brings is never screened: linking screens nobody,
// and a chat the phone had stays in whoever it is with. Only what Signal
// delivers, in a chat the file does not have, can wait.
func TestHistoryScreensNobody(t *testing.T) {
	people := strangers()
	p := people[sam]
	p.Accepted, p.Stranger = false, true // Signal's records know nothing good of Sam
	people[sam] = p
	info, frames := phoneBackup(t)
	release := make(chan struct{})
	conn := &fakeConn{pending: true, people: people}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	e.handle(in(kai, direct(kai), t0+60*sec, "hello")) // delivered while the phone prepares its history
	close(release)
	e.connect()
	if w := e.arc.screen.Waiting(); !slices.Equal(w, []string{e.key(direct(kai))}) {
		t.Fatalf("after linking %v wait: only the chat Signal delivered", w)
	}
	e.handle(in(sam, direct(sam), t0+70*sec, "still me"))
	if st := e.screen(direct(sam)); st != screen.In {
		t.Fatalf("a chat the phone had is %s, want in", st)
	}
	if got := namesOf(e.arc.UnreadChats()); !slices.Equal(got, []string{"Sam"}) {
		t.Errorf("unread chats %q", got)
	}
}

// A group waits only when the message that makes its chat shows the account
// was just added or invited: one it was in before is not new to it.
func TestOnlyAGroupJustJoinedWaits(t *testing.T) {
	me := func(joined uint32) sig.GroupMember { return sig.GroupMember{ServiceID: ada, JoinedAt: joined} }
	host := sig.GroupMember{ServiceID: kai, Admin: true}
	for i, c := range []struct {
		name  string
		group func(conn *fakeConn, chat sig.Chat)
		first func(chat sig.Chat) *sig.Message
		want  string
	}{
		{"a change that adds the account", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "A", 2, host, me(2)) }, func(chat sig.Chat) *sig.Message {
			m := in(kai, chat, t0, "")
			m.GroupRevision, m.GroupChange = 2, &sig.GroupChange{UpdaterACI: kai, Revision: 2, Added: []string{strings.ToUpper(ada)}}
			return m
		}, screen.Waiting},
		{"a change that could not be read, at the revision the account joined", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "B", 6, host, me(6)) }, func(chat sig.Chat) *sig.Message {
			m := in(kai, chat, t0, "")
			m.GroupRevision, m.GroupChange = 6, &sig.GroupChange{UpdaterACI: kai, Revision: 6, Other: true}
			return m
		}, screen.Waiting},
		{"an invitation", func(conn *fakeConn, chat sig.Chat) {
			conn.has(chat, "C", 3, host)
			g := conn.groups[chat.GroupID]
			g.Pending = []sig.GroupMember{{ServiceID: ada, AddedByACI: kai, Timestamp: t0}}
			conn.groups[chat.GroupID] = g
		}, func(chat sig.Chat) *sig.Message { return in(kai, chat, t0, "join us") }, screen.Waiting},
		{"the notice of a new group", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "D", 0, host, me(0)) }, func(chat sig.Chat) *sig.Message {
			return in(kai, chat, t0, "") // nothing but the group it is about
		}, screen.Waiting},
		{"a message in a group that never changed", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "E", 0, host, me(0)) }, func(chat sig.Chat) *sig.Message {
			return in(kai, chat, t0, "as every week")
		}, screen.In},
		{"a change that is not about the account", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "F", 7, host, me(2)) }, func(chat sig.Chat) *sig.Message {
			m := in(kai, chat, t0, "")
			m.GroupRevision, m.GroupChange = 7, &sig.GroupChange{UpdaterACI: kai, Revision: 7, Added: []string{omar}}
			return m
		}, screen.In},
		{"a group the account made on its phone", func(conn *fakeConn, chat sig.Chat) { conn.has(chat, "G", 0, me(0), host) }, func(chat sig.Chat) *sig.Message {
			return in(ada, chat, t0, "")
		}, screen.In},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn := &fakeConn{people: strangers()}
			chat := groupOf(byte(20 + i))
			c.group(conn, chat)
			e := newEnv(t, "", conn)
			e.connect()
			e.handle(c.first(chat))
			if st := e.screen(chat); st != c.want {
				t.Fatalf("the group is %s, want %s", st, c.want)
			}
			// What follows in it changes nothing.
			e.handle(in(kai, chat, t0+10, "ahoy"))
			if st := e.screen(chat); st != c.want {
				t.Fatalf("after its next message the group is %s, want %s", st, c.want)
			}
		})
	}
	// A group Signal could not be asked about is not held back on a guess.
	e := newEnv(t, "", &fakeConn{people: strangers(), groupErr: errors.New("offline")})
	e.connect()
	e.handle(in(kai, crew(), t0, "ahoy"))
	if st := e.screen(crew()); st != screen.In {
		t.Fatalf("a group that could not be read is %s, want in", st)
	}
}

// Accepting a message request on the phone, or saving the person to the
// address book, is a yes too; a chat refused here stays refused.
func TestComingToKnowSomeoneLetsTheirChatIn(t *testing.T) {
	e := newEnv(t, "", &fakeConn{people: strangers()})
	e.connect()
	e.handle(in(kai, direct(kai), t0, "hello"))
	e.handle(in(omar, direct(omar), t0+1, "hello"))
	if err := e.arc.screen.Set(e.key(direct(omar)), screen.Out); err != nil {
		t.Fatal(err)
	}
	// Still strangers: nothing changes.
	e.handle(&sig.Contacts{People: []sig.Person{strangers()[kai], strangers()[omar]}})
	if st := e.screen(direct(kai)); st != screen.Waiting {
		t.Fatalf("still a stranger, and the chat is %s", st)
	}
	accepted := func(aci string) sig.Person {
		p := strangers()[aci]
		p.Accepted, p.Stranger = true, false
		return p
	}
	e.handle(&sig.Contacts{People: []sig.Person{accepted(kai), accepted(omar)}})
	if st := e.screen(direct(kai)); st != screen.In {
		t.Errorf("after the request was accepted the chat is %s, want in", st)
	}
	if st := e.screen(direct(omar)); st != screen.Out {
		t.Errorf("a refused chat is %s after its request was accepted elsewhere, want out", st)
	}
}

// mark-read tells Signal, sender by sender, about the messages the file has
// as unread, and the chat stops being unread: here, in the file, and in
// what is saved for `chats`.
func TestMarkReadNamesWhatWasUnread(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	ctx := context.Background()
	e.handle(in(ada, crew(), t0+10, "mine"))
	e.handle(in(sam, crew(), t0+20, "one"))
	e.handle(in(noor, crew(), t0+30, "two"))
	e.handle(in(sam, crew(), t0+40, "three"))
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0 + 20}}}) // read on the phone already
	e.handle(in(sam, crew(), t0+50, "four"))
	chat, _ := e.arc.findChat(crew())
	if n := e.arc.Unread(); n != 1 {
		t.Fatalf("unread %d before, want 1", n)
	}
	// Signal can't be told: nothing changes.
	e.conn.readErr = sig.ErrNotConnected
	if _, err := e.arc.MarkRead(ctx, chat); !errors.Is(err, sig.ErrNotConnected) || e.arc.Unread() != 1 {
		t.Fatalf("MarkRead without a connection: %v, unread %d", err, e.arc.Unread())
	}
	e.conn.readErr = nil
	n, err := e.arc.MarkRead(ctx, chat)
	if err != nil || n != 3 {
		t.Fatalf("MarkRead = %d, %v; want 3 messages", n, err)
	}
	// The sender of the newest first; each one's messages oldest first.
	want := []string{fmt.Sprintf("%s|%d,%d", sam, t0+40, t0+50), fmt.Sprintf("%s|%d", noor, t0+30)}
	if !slices.Equal(e.conn.read, want) {
		t.Fatalf("Signal was told %q, want %q", e.conn.read, want)
	}
	if n := e.arc.Unread(); n != 0 {
		t.Fatalf("unread %d after, want 0", n)
	}
	if f := e.file(); strings.Count(f, `"read":true`) != 4 {
		t.Errorf("the read flags: %s", f)
	}
	if must(UnreadSaved(e.store))[chat] {
		t.Error("the chat is still saved as unread")
	}
	// Again: there is nothing left to tell.
	if n, err := e.arc.MarkRead(ctx, chat); err != nil || n != 0 || len(e.conn.read) != 2 {
		t.Errorf("a second MarkRead = %d, %v; Signal was told %q", n, err, e.conn.read)
	}
	if _, err := e.arc.MarkRead(ctx, 99); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("a chat that isn't saved: %v", err)
	}

	// A chat only marked unread on the phone stops counting, too.
	if err := e.store.UpdateChat(chat, func(c *backuppb.Chat) bool { c.MarkedUnread = true; return true }); err != nil {
		t.Fatal(err)
	}
	if n, err := e.arc.MarkRead(ctx, chat); err != nil || n != 0 || e.arc.Unread() != 0 {
		t.Errorf("a chat marked unread: %d, %v, unread %d", n, err, e.arc.Unread())
	}

	// A disappearing message is not in the file; in a one-to-one chat the
	// newest is named all the same.
	e.conn.read = nil
	gone := in(sam, direct(sam), t0+60, "burn after reading")
	gone.ExpireTimer, gone.ExpireTimerVersion = 60, 1
	e.handle(gone)
	if strings.Contains(e.file(), "burn after reading") || e.arc.Unread() != 1 {
		t.Fatalf("the disappearing message: unread %d", e.arc.Unread())
	}
	samChat, _ := e.arc.findChat(direct(sam))
	if n, err := e.arc.MarkRead(ctx, samChat); err != nil || n != 1 || !slices.Equal(e.conn.read, []string{fmt.Sprintf("%s|%d", sam, t0+60)}) || e.arc.Unread() != 0 {
		t.Errorf("MarkRead of a chat whose newest disappears = %d, %v; Signal was told %q; unread %d", n, err, e.conn.read, e.arc.Unread())
	}
}

// A person can be blocked; a group has nobody to block.
func TestBlockIsForPeople(t *testing.T) {
	e := newEnv(t, "", &fakeConn{people: strangers()})
	e.connect()
	ctx := context.Background()
	e.handle(in(kai, direct(kai), t0, "hello"))
	e.handle(in(noor, crew(), t0+10, "ahoy"))
	person, _ := e.arc.findChat(direct(kai))
	group, _ := e.arc.findChat(crew())
	if err := e.arc.Block(ctx, person); err != nil || !slices.Equal(e.conn.blocked, []string{kai}) {
		t.Fatalf("Block = %v, blocked %v", err, e.conn.blocked)
	}
	if f := e.file(); !strings.Contains(f, `"blocked":true`) {
		t.Errorf("their frame does not say blocked: %s", f)
	}
	if err := e.arc.Block(ctx, group); err == nil || len(e.conn.blocked) != 1 {
		t.Fatalf("a group was blocked: %v, %v", err, e.conn.blocked)
	}
	if err := e.arc.Block(ctx, 99); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("a chat that isn't saved: %v", err)
	}
}

// What is unread is on disk within seconds of a change, for a command that
// reads the folder beside the sync.
func TestUnreadIsSavedSoon(t *testing.T) {
	old := unreadSoon
	unreadSoon = 10 * time.Millisecond
	t.Cleanup(func() { unreadSoon = old })
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0, "hello"))
	chat, _ := e.arc.findChat(direct(sam))
	saved := func(want bool) {
		t.Helper()
		for i := 0; must(UnreadSaved(e.store))[chat] != want; i++ {
			if i > 500 {
				t.Fatalf("unread.json never said unread=%v while the sync ran", want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	saved(true)
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0}}})
	saved(false)
}

// A chat's messages as `sigcli messages` prints them, and each chat's
// newest as `sigcli chats` does: read from the file alone.
func TestChatMessagesAreReadFromTheFile(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "Tide's at six"))
	photo := in(sam, direct(sam), t0+2, "")
	photo.Attachments = []sig.Attachment{attachment("photo", "p.jpg", "image/jpeg", 7)}
	e.handle(photo)
	e.handle(in(ada, direct(sam), t0+3, "See you there"))
	e.handle(in(sam, direct(sam), t0+4, "oops"))
	del := in(sam, direct(sam), t0+5, "")
	del.DeleteTarget = t0 + 4
	e.handle(del)
	timer := in(sam, direct(sam), t0+6, "")
	timer.TimerChange = true
	e.handle(timer)
	e.handle(in(noor, crew(), t0+7, "ahoy"))
	e.file() // what is queued is folded in

	chat, _ := e.arc.findChat(direct(sam))
	msgs, err := ChatMessages(e.store, chat)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, fmt.Sprintf("%s|%s|%s|%v|%s|%s", m.ID, m.Thread, m.From, m.FromMe, m.Kind, m.Text))
	}
	want := []string{
		"1764300000001-2|1|Sam Okafor|false|text|Tide's at six",
		"1764300000002-2|1|Sam Okafor|false|media|",
		"1764300000003-1|1|You|true|text|See you there",
		"1764300000004-2|1|Sam Okafor|false|delete|",
		"1764300000006-2|1|Sam Okafor|false|system|",
	}
	if !slices.Equal(got, want) {
		t.Errorf("messages:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if msgs[0].Account != "+15550100" || msgs[0].Chat != "Sam Okafor" || msgs[0].At != int64(t0+1) || msgs[0].Ref != e.store.MainPath() {
		t.Errorf("a message: %+v", msgs[0])
	}
	last, err := LastMessages(e.store)
	group, _ := e.arc.findChat(crew())
	if err != nil || len(last) != 2 || last[chat].Kind != "system" || last[group].Text != "ahoy" || last[group].From != "Noor" {
		t.Errorf("the newest of each chat: %+v, %v", last, err)
	}
	if msgs, err := ChatMessages(e.store, 99); err != nil || len(msgs) != 0 {
		t.Errorf("a chat that isn't there: %v, %v", msgs, err)
	}
}

// A chat's newest message is the line sent last, whatever happened to it,
// and never one older than the chat's newest time (the bar keeps what it is
// given for that time): after a new message, an edit of the newest, and
// the newest deleted on another device, the bar has the right one to show,
// or none, without reading the file again every second.
func TestTheNewestMessageAfterAnEditAndADeleteForMe(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "one"))
	e.handle(in(sam, direct(sam), t0+2, "two"))
	chat, _ := e.arc.findChat(direct(sam))
	id := chatKey(chat)
	newest := func(want string) {
		t.Helper()
		e.file() // folds what is queued
		if last, err := LastMessages(e.store); err != nil || (want != "" && last[chat].Text != want) {
			t.Errorf("LastMessages: %+v, %v; want %q", last[chat], err, want)
		}
		m, ok := e.arc.NewestMessage(id)
		if want == "" && ok {
			t.Errorf("NewestMessage: %+v; want none", m)
		} else if want != "" && (!ok || m.Text != want) {
			t.Errorf("NewestMessage: %+v, %v; want %q", m, ok, want)
		}
	}
	newest("two")

	// A new message, asked for within the moment a pass is kept: the new
	// one, never the one before it.
	e.handle(in(sam, direct(sam), t0+3, "three"))
	// (A new line is on disk as it is saved: the pass made again finds it.)
	if m, ok := e.arc.NewestMessage(id); !ok || m.Text != "three" {
		t.Errorf("right after a new message: %+v, %v", m, ok)
	}
	newest("three")

	// An edit of it: not folded yet, the old text is not given for the new
	// time; folded, the new text is.
	ed := in(sam, direct(sam), t0+4, "three, edited")
	ed.EditTarget = t0 + 3
	e.handle(ed)
	if m, ok := e.arc.NewestMessage(id); ok && m.Text != "three, edited" {
		t.Errorf("right after an edit: %+v", m)
	}
	e.arc.newestMu.Lock()
	e.arc.newestAt = time.Time{} // as after the moment a pass is kept
	e.arc.newestMu.Unlock()
	newest("three, edited")

	// The account's own message, deleted for it on the phone: the one
	// before it is the newest again.
	e.handle(in(ada, direct(sam), t0+5, "mine"))
	newest("mine")
	e.handle(&sig.DeleteForMe{Messages: []sig.ChatTarget{{Chat: direct(sam), Target: sig.Target{AuthorACI: ada, Sent: t0 + 5}}}})
	newest("three, edited")

	// Sam's newest, deleted: what is left is older than the newest message
	// from Sam, which is what the chat's time says; none is given.
	e.handle(&sig.DeleteForMe{Messages: []sig.ChatTarget{{Chat: direct(sam), Target: sig.Target{AuthorACI: sam, Sent: t0 + 4}}}})
	newest("")
	if last, _ := LastMessages(e.store); last[chat].Text != "two" {
		t.Errorf("the newest line left: %+v", last[chat])
	}
	e.arc.newestMu.Lock()
	at := e.arc.newestAt
	e.arc.newestMu.Unlock()
	for range 3 {
		e.arc.NewestMessage(id)
	}
	e.arc.newestMu.Lock()
	defer e.arc.newestMu.Unlock()
	if !e.arc.newestAt.Equal(at) {
		t.Error("the file was read again within the moment a pass is kept")
	}
}

// A group's invitation accepted on the phone lets its chat in; a group
// refused here stays refused.
func TestAcceptingAGroupOnThePhoneLetsItIn(t *testing.T) {
	conn := &fakeConn{people: strangers()}
	me := sig.GroupMember{ServiceID: ada, JoinedAt: 2}
	host := sig.GroupMember{ServiceID: kai, Admin: true}
	club, band := groupOf(40), groupOf(41)
	conn.has(club, "Club", 2, host, me)
	conn.has(band, "Band", 2, host, me)
	e := newEnv(t, "", conn)
	e.connect()
	for _, chat := range []sig.Chat{club, band} {
		m := in(kai, chat, t0, "")
		m.GroupRevision, m.GroupChange = 2, &sig.GroupChange{UpdaterACI: kai, Revision: 2, Added: []string{ada}}
		e.handle(m)
		if st := e.screen(chat); st != screen.Waiting {
			t.Fatalf("the group is %s, want waiting", st)
		}
	}
	if err := e.arc.screen.Set(e.key(band), screen.Out); err != nil {
		t.Fatal(err)
	}
	e.handle(&sig.GroupAccepted{GroupID: club.GroupID})
	e.handle(&sig.GroupAccepted{GroupID: band.GroupID})
	e.handle(&sig.GroupAccepted{GroupID: groupOf(42).GroupID}) // one the file does not have
	if st := e.screen(club); st != screen.In {
		t.Errorf("the accepted group is %s, want in", st)
	}
	if st := e.screen(band); st != screen.Out {
		t.Errorf("a refused group is %s after it was accepted elsewhere, want out", st)
	}
}

// An invitation from a stranger waits even though the group cannot be
// read: an account only invited is not let fetch it, so the change that
// invites it is what says so.
func TestAnInvitationWaitsWhenTheGroupCannotBeRead(t *testing.T) {
	const myPNI = "0a1b2c3d-0000-4000-8000-0000000000aa"
	e := newEnv(t, "", &fakeConn{people: strangers(), groupErr: errors.New("not a member")})
	e.connect()
	e.arc.self.PNI = myPNI
	for i, c := range []struct {
		invited string
		want    string
	}{
		{strings.ToUpper(ada), screen.Waiting},
		{"PNI:" + myPNI, screen.Waiting},
		{omar, screen.In},
	} {
		chat := groupOf(byte(50 + i))
		m := in(kai, chat, t0+uint64(i), "")
		m.GroupRevision, m.GroupChange = 3, &sig.GroupChange{UpdaterACI: kai, Revision: 3, Invited: []string{c.invited}, Other: true}
		e.handle(m)
		if st := e.screen(chat); st != c.want {
			t.Errorf("a group inviting %s is %s, want %s", c.invited, st, c.want)
		}
	}
}

// When Signal can be told about the first sender and not the second, the
// first sender's messages are read here: trying again tells only the
// second, and nobody twice.
func TestMarkReadKeepsWhatWasToldWhenASenderFails(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	ctx := context.Background()
	e.handle(in(noor, crew(), t0+10, "one"))
	e.handle(in(sam, crew(), t0+20, "two"))
	chat, _ := e.arc.findChat(crew())
	e.conn.readErrFor = noor
	n, err := e.arc.MarkRead(ctx, chat)
	if !errors.Is(err, sig.ErrNotConnected) || n != 1 {
		t.Fatalf("MarkRead = %d, %v; want 1 and the failure", n, err)
	}
	if e.arc.Unread() != 1 {
		t.Errorf("the chat is no longer unread, with a sender not told")
	}
	e.conn.readErrFor = ""
	if n, err := e.arc.MarkRead(ctx, chat); err != nil || n != 1 {
		t.Fatalf("again: %d, %v", n, err)
	}
	want := []string{fmt.Sprintf("%s|%d", sam, t0+20), fmt.Sprintf("%s|%d", noor, t0+10)}
	if !slices.Equal(e.conn.read, want) || e.arc.Unread() != 0 {
		t.Errorf("Signal was told %q, want %q; unread %d", e.conn.read, want, e.arc.Unread())
	}
}

// A chat with more than 200 unread messages marks every one of them read in
// Signal and in main.jsonl, so none stay unread or resurface on a later call.
func TestMarkReadMarksAllUnreadPast200(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	ctx := context.Background()
	const samN, noorN = 150, 100
	var samWant, noorWant []string
	for i := range samN + noorN {
		ts := t0 + uint64(i+1)
		sender := sam
		if i < noorN {
			sender = noor
			noorWant = append(noorWant, fmt.Sprint(ts))
		} else {
			samWant = append(samWant, fmt.Sprint(ts))
		}
		e.handle(in(sender, crew(), ts, fmt.Sprintf("msg %d", i)))
	}
	chat, _ := e.arc.findChat(crew())
	n, err := e.arc.MarkRead(ctx, chat)
	if err != nil || n != samN+noorN {
		t.Fatalf("MarkRead = %d, %v; want %d", n, err, samN+noorN)
	}
	want := []string{sam + "|" + strings.Join(samWant, ","), noor + "|" + strings.Join(noorWant, ",")}
	if !slices.Equal(e.conn.read, want) {
		t.Fatalf("Signal was told %d calls, want exact 2 senders with all %d timestamps", len(e.conn.read), samN+noorN)
	}
	if e.arc.Unread() != 0 || must(UnreadSaved(e.store))[chat] {
		t.Fatalf("chat still unread after MarkRead: live=%d saved=%v", e.arc.Unread(), must(UnreadSaved(e.store))[chat])
	}
	if got := strings.Count(e.file(), `"read":true`); got != samN+noorN {
		t.Fatalf("main.jsonl has %d read items, want %d", got, samN+noorN)
	}
	// A second MarkRead sends nothing; a later message names only that message.
	e.conn.read = nil
	if n, err := e.arc.MarkRead(ctx, chat); err != nil || n != 0 || len(e.conn.read) != 0 {
		t.Fatalf("second MarkRead = %d, %v, told %q", n, err, e.conn.read)
	}
	later := t0 + samN + noorN + 10
	e.handle(in(noor, crew(), later, "after"))
	if n, err := e.arc.MarkRead(ctx, chat); err != nil || n != 1 || !slices.Equal(e.conn.read, []string{fmt.Sprintf("%s|%d", noor, later)}) {
		t.Fatalf("MarkRead after one new message = %d, %v, told %q", n, err, e.conn.read)
	}
}
