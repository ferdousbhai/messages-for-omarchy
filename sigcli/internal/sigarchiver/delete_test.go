package sigarchiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

// reportable is a message from someone else as Signal's server delivers
// it, with what reports it as spam.
func reportable(from string, chat sig.Chat, sent uint64, body string) *sig.Message {
	m := in(from, chat, sent, body)
	m.ServerGUID = fmt.Sprintf("guid-%d", sent)
	m.ReportingToken = []byte(fmt.Sprintf("token-%d", sent))
	return m
}

// gone waits for the frame `watch` prints for a chat that went.
func gone(t *testing.T, ch <-chan watch.Message) watch.Message {
	t.Helper()
	for {
		select {
		case m := <-ch:
			if m.Kind == "gone" {
				return m
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no gone frame")
			return watch.Message{}
		}
	}
}

// What reports a chat as spam is kept beside the file for its newest three
// messages from others, and goes with the chat.
func TestReportTokensKeepThreePerChat(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	for _, sent := range []uint64{t0 + 2, t0 + 5, t0 + 1, t0 + 4, t0 + 3} {
		e.handle(reportable(sam, direct(sam), sent, "buy now"))
	}
	e.handle(reportable(sam, direct(sam), t0+5, "buy now")) // delivered twice
	mine := reportable(ada, direct(sam), t0+9, "no thanks") // the account's own, from its phone
	e.handle(mine)
	e.handle(in(sam, direct(sam), t0+8, "nothing attached")) // a message the server gave nothing to report it by
	e.handle(reportable(noor, crew(), t0+6, "ahoy"))
	chat, _ := e.arc.findChat(direct(sam))
	group, _ := e.arc.findChat(crew())
	var guids []string
	for _, tok := range e.arc.tokens.of(chat) {
		guids = append(guids, tok.GUID)
	}
	if !slices.Equal(guids, []string{"guid-1764300000005", "guid-1764300000004", "guid-1764300000003"}) {
		t.Errorf("Sam's chat keeps %v", guids)
	}
	if got := e.arc.tokens.of(group); len(got) != 1 || got[0].ACI != noor || string(got[0].Token) != "token-1764300000006" {
		t.Errorf("the group keeps %+v", got)
	}
	if strings.Contains(e.file(), "guid-") {
		t.Error("a report token is in main.jsonl")
	}
	// On disk, nobody else's to read, and read back as it was.
	e.arc.tokens.save()
	path := e.store.MetaPath(tokensFile)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v %v", path, st, err)
	}
	if again := must(loadTokens(path)); !slices.EqualFunc(again.of(chat), e.arc.tokens.of(chat), func(a, b reportToken) bool {
		return a.GUID == b.GUID && string(a.Token) == string(b.Token) && a.ACI == b.ACI && a.Sent == b.Sent
	}) {
		t.Errorf("read back: %+v", again.of(chat))
	}
}

// delete-chat: Signal's other devices are told, and the chat goes from the
// folder with its files and everything kept of it beside the file; whoever
// it was with stays a recipient. A group is left first.
func TestDeleteChat(t *testing.T) {
	photo, waiting := []byte("a photograph of the harbour"), "never-arrives"
	e := newEnv(t, "", &fakeConn{files: map[string][]byte{"photo": photo}, offline: waiting})
	e.connect()
	ctx := context.Background()
	b := uint64(time.Now().UnixMilli()) - 60_000 // recent: a file that can't be fetched now is tried again
	m := reportable(sam, direct(sam), b+1, "look")
	m.Attachments = []sig.Attachment{attachment("photo", "p.jpg", "image/jpeg", len(photo))}
	e.handle(m)
	e.handle(in(ada, direct(sam), b+2, "nice"))
	m = reportable(sam, direct(sam), b+3, "and this")
	m.Attachments = []sig.Attachment{attachment(waiting, "q.jpg", "image/jpeg", 5)}
	e.handle(m)
	e.handle(in(noor, crew(), b+4, "ahoy"))
	e.handle(in(sam, crew(), b+5, "all aboard"))
	e.fetch()
	sum := sha256.Sum256(photo)
	file, ok := e.store.MediaFile(sum[:])
	if !ok || e.arc.media.len() != 1 {
		t.Fatalf("the photo was not fetched, or the other is not waiting: %v %d", ok, e.arc.media.len())
	}
	person, _ := e.arc.findChat(direct(sam))
	group, _ := e.arc.findChat(crew())
	personMirrorDir := filepath.Dir(e.store.ChatMirrorPath(person))
	groupMirrorFile := e.store.ChatMirrorPath(group)
	if b, err := os.ReadFile(filepath.Join(personMirrorDir, "_chat.txt")); err != nil || !strings.Contains(string(b), "look") || !strings.Contains(string(b), "files/") {
		t.Fatalf("person mirror before delete: %v\n%s", err, b)
	}
	key := chatKey(person)
	drafts := OpenDrafts(e.store.Root())
	if _, err := drafts.Set(draft.Draft{Chat: key, Name: "Sam Okafor", Text: "see you"}); err != nil {
		t.Fatal(err)
	}
	if _, err := drafts.Set(draft.Draft{Chat: chatKey(group), Name: "Crew", Text: "aye"}); err != nil {
		t.Fatal(err)
	}
	if err := e.arc.screen.Set(key, screen.Out); err != nil {
		t.Fatal(err)
	}
	ch, cancel := e.arc.Subscribe()
	defer cancel()

	left, err := e.arc.DeleteChat(ctx, person)
	if err != nil || left {
		t.Fatalf("DeleteChat = %v, %v", left, err)
	}
	// The newest messages named, the account's own among them.
	if want := fmt.Sprintf("%s|%s:%d,%s:%d,%s:%d", sam, sam, b+3, ada, b+2, sam, b+1); !slices.Equal(e.conn.deleted, []string{want}) {
		t.Errorf("Signal was told %v, want %s", e.conn.deleted, want)
	}
	if g := gone(t, ch); g.Thread != key || g.Chat != "Sam Okafor" || g.Ref != e.store.MainPath() || g.Account != filepath.Base(e.store.Root()) {
		t.Errorf("gone: %+v", g)
	}
	f := e.file()
	if strings.Contains(f, "look") || strings.Contains(f, "nice") || strings.Contains(f, fmt.Sprintf(`{"chat":{"id":"%d"`, person)) {
		t.Errorf("the chat is still in the file: %s", f)
	}
	if !strings.Contains(f, `"profileGivenName":"Sam"`) || !strings.Contains(f, "all aboard") {
		t.Errorf("Sam, or the group, went with it: %s", f)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("the chat's photo is still there")
	}
	if _, err := os.Stat(personMirrorDir); !os.IsNotExist(err) {
		t.Errorf("the deleted chat's mirror folder %s is still there: %v", personMirrorDir, err)
	}
	if b, err := os.ReadFile(groupMirrorFile); err != nil || !strings.Contains(string(b), "all aboard") {
		t.Errorf("the group's mirror was damaged: %v\n%s", err, b)
	}
	if e.arc.media.len() != 0 {
		t.Error("its file still waits to be fetched")
	}
	if list, _ := drafts.List(); len(list) != 1 || list[0].Chat != chatKey(group) {
		t.Errorf("drafts: %+v", list)
	}
	if e.arc.screen.State(key) != screen.In || len(e.arc.screen.Refused()) != 0 {
		t.Error("the Screener still names the chat")
	}
	if len(e.arc.tokens.of(person)) != 0 {
		t.Error("its report tokens are kept")
	}
	if n, chats := e.arc.UnreadBoth(); n != 1 || len(chats) != 1 || chats[0].Name != "Crew" {
		t.Errorf("unread: %d %+v", n, chats)
	}
	if _, err := e.arc.DeleteChat(ctx, person); !errors.Is(err, ErrUnknownChat) {
		t.Errorf("deleted twice: %v", err)
	}

	// A new message from Sam begins a chat of its own, which nothing of the
	// old one's follows.
	e.handle(in(sam, direct(sam), b+50_000, "hello again"))
	again, _ := e.arc.findChat(direct(sam))
	if e.arc.screen.State(chatKey(again)) != screen.In || len(e.arc.tokens.of(again)) != 0 {
		t.Error("the new chat is the old one")
	}

	// A group: left first, then deleted.
	left, err = e.arc.DeleteChat(ctx, group)
	if err != nil || !left || len(e.conn.left) != 1 || e.conn.left[0] != crew().GroupID {
		t.Fatalf("the group: %v, %v, left %v", left, err, e.conn.left)
	}
	if !strings.HasPrefix(e.conn.deleted[1], crew().GroupID+"|") {
		t.Errorf("Signal was told %v", e.conn.deleted)
	}
	if f := e.file(); strings.Contains(f, "all aboard") || !strings.Contains(f, `"title":{"title":"Crew"}`) {
		t.Errorf("after the group was deleted: %s", f)
	}
	if list, _ := drafts.List(); len(list) != 0 {
		t.Errorf("drafts: %+v", list)
	}
	// One the account is no longer in is deleted all the same.
	e.handle(in(noor, groupOf(3), b+6, "elsewhere"))
	e.conn.notIn = true
	other, _ := e.arc.findChat(groupOf(3))
	if left, err := e.arc.DeleteChat(ctx, other); err != nil || left {
		t.Errorf("a group the account was not in: %v %v", left, err)
	}
}

// Note to Self is the account's own: never deleted or reported here.
func TestNoteToSelfIsNotDeleted(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(ada, direct(ada), t0+1, "milk, eggs"))
	note, ok := e.arc.findChat(direct(ada))
	if !ok {
		t.Fatal("no Note to Self")
	}
	if _, err := e.arc.DeleteChat(context.Background(), note); !errors.Is(err, ErrOwnChat) {
		t.Errorf("DeleteChat: %v", err)
	}
	if _, err := e.arc.ReportSpam(context.Background(), note); !errors.Is(err, ErrOwnChat) {
		t.Errorf("ReportSpam: %v", err)
	}
	if len(e.conn.deleted)+len(e.conn.spam)+len(e.conn.reported) != 0 || !strings.Contains(e.file(), "milk, eggs") {
		t.Error("Note to Self was touched")
	}
}

// report-spam: Signal is told of the newest messages it can be, the other
// devices that the chat was reported, the person is blocked, and the chat
// is deleted; with nothing to report it by, blocked and deleted unreported.
func TestReportSpam(t *testing.T) {
	e := newEnv(t, "", &fakeConn{people: strangers()})
	e.connect()
	ctx := context.Background()
	for i := range uint64(4) {
		e.handle(reportable(kai, direct(kai), t0+i, "a prize for you"))
	}
	e.handle(in(omar, direct(omar), t0+10, "crypto?")) // nothing to report it by
	e.handle(reportable(omar, crew(), t0+11, "join my channel"))

	kaiChat, _ := e.arc.findChat(direct(kai))
	kaiMirrorDir := filepath.Dir(e.store.ChatMirrorPath(kaiChat))
	did, err := e.arc.ReportSpam(ctx, kaiChat)
	if err != nil || !did.Reported || !did.Blocked || did.Left {
		t.Fatalf("ReportSpam = %+v, %v", did, err)
	}
	if _, err := os.Stat(kaiMirrorDir); !os.IsNotExist(err) {
		t.Errorf("reported spam chat mirror %s still exists: %v", kaiMirrorDir, err)
	}
	if want := []string{kai + "|guid-1764300000003|token-1764300000003", kai + "|guid-1764300000002|token-1764300000002", kai + "|guid-1764300000001|token-1764300000001"}; !slices.Equal(e.conn.reported, want) {
		t.Errorf("reported %v", e.conn.reported)
	}
	if !slices.Equal(e.conn.spam, []string{kai}) || len(e.conn.deleted) != 1 {
		t.Errorf("other devices told: spam %v, deleted %v", e.conn.spam, e.conn.deleted)
	}
	f := e.file()
	if strings.Contains(f, "a prize") || !strings.Contains(f, `"profileGivenName":"Kai","profileFamilyName":"Lindqvist"`) {
		t.Errorf("after the report: %s", f)
	}
	if !strings.Contains(f, `"blocked":true`) {
		t.Error("Kai's frame does not say blocked")
	}

	omarChat, _ := e.arc.findChat(direct(omar))
	did, err = e.arc.ReportSpam(ctx, omarChat)
	if err != nil || did.Reported || !did.Blocked || len(e.conn.reported) != 3 {
		t.Errorf("without a token: %+v, %v, reported %v", did, err, e.conn.reported)
	}
	if _, ok := e.arc.findChat(direct(omar)); ok {
		t.Error("Omar's chat is still there")
	}

	// A group its only administrator can't leave: nothing is reported, and
	// nothing deleted.
	group, _ := e.arc.findChat(crew())
	e.conn.leaveErr = sig.ErrLastAdmin
	if did, err := e.arc.ReportSpam(ctx, group); !errors.Is(err, sig.ErrLastAdmin) || did != (Spammed{}) || len(e.conn.reported) != 3 || len(e.conn.spam) != 2 {
		t.Errorf("a group that can't be left: %+v, %v", did, err)
	}
	if !strings.Contains(e.file(), "join my channel") {
		t.Error("the group was deleted")
	}
	e.conn.leaveErr = nil
	// A group: left, reported and deleted; nobody is blocked. A report
	// Signal refuses does not stop the rest.
	e.conn.reportErr = errors.New("rate limited")
	did, err = e.arc.ReportSpam(ctx, group)
	if err != nil || did.Reported || did.Blocked || !did.Left {
		t.Errorf("the group: %+v, %v", did, err)
	}
	if !slices.Equal(e.conn.spam, []string{kai, omar, crew().GroupID}) {
		t.Errorf("spam told: %v", e.conn.spam)
	}
	if _, ok := e.arc.findChat(crew()); ok {
		t.Error("the group's chat is still there")
	}
}

// A chat deleted on another device goes as far as the newest messages that
// device named: what came after stays. A full delete that leaves nothing
// takes the chat too, as does a message request answered there with
// delete or spam.
func TestAChatDeletedElsewhere(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	ch, cancel := e.arc.Subscribe()
	defer cancel()
	for i := range uint64(3) {
		e.handle(in(sam, direct(sam), t0+i+1, fmt.Sprintf("message %d", i+1)))
	}
	chat, _ := e.arc.findChat(direct(sam))
	chatMirrorDir := filepath.Dir(e.store.ChatMirrorPath(chat))
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: direct(sam), UpTo: t0 + 2, Full: true}}})
	f := e.file()
	if strings.Contains(f, "message 1") || strings.Contains(f, "message 2") || !strings.Contains(f, "message 3") {
		t.Errorf("after a delete up to the second: %s", f)
	}
	if _, ok := e.arc.findChat(direct(sam)); !ok {
		t.Fatal("the chat went with a message still in it")
	}
	if n := e.arc.Unread(); n != 1 {
		t.Errorf("unread: %d, want the one that stayed", n)
	}
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: direct(sam), UpTo: t0 + 3, Full: true}}})
	if _, ok := e.arc.findChat(direct(sam)); ok {
		t.Error("a full delete left the chat")
	}
	if _, err := os.Stat(chatMirrorDir); !os.IsNotExist(err) {
		t.Errorf("remotely deleted chat mirror %s still exists: %v", chatMirrorDir, err)
	}
	if g := gone(t, ch); g.Thread != chatKey(chat) || g.Chat != "Sam Okafor" {
		t.Errorf("gone: %+v", g)
	}
	if f := e.file(); strings.Contains(f, fmt.Sprintf(`{"chat":{"id":"%d"`, chat)) || !strings.Contains(f, `"profileGivenName":"Sam"`) {
		t.Errorf("after the full delete: %s", f)
	}
	if n := e.arc.Unread(); n != 0 {
		t.Errorf("unread: %d", n)
	}

	// A message request deleted on the phone (sig turns it into this).
	e.handle(in(noor, direct(noor), t0+5, "hi"))
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: direct(noor), UpTo: t0 + 6, Full: true}}})
	if _, ok := e.arc.findChat(direct(noor)); ok {
		t.Error("the declined request's chat is still there")
	}
	// Emptied, not deleted: the chat stays.
	e.handle(in(noor, crew(), t0+7, "ahoy"))
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: crew(), UpTo: t0 + 7}}})
	if _, ok := e.arc.findChat(crew()); !ok || strings.Contains(e.file(), "ahoy") {
		t.Error("an emptied group was not just emptied")
	}
}
