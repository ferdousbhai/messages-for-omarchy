package sigarchiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	ada  = "0a1b2c3d-0000-4000-8000-00000000000a" // the account
	sam  = "0a1b2c3d-0000-4000-8000-00000000000b"
	noor = "0a1b2c3d-0000-4000-8000-00000000000c"
	t0   = uint64(1764300000000)
)

var crewKey = bytes.Repeat([]byte{7}, 32)

func crew() sig.Chat {
	id, err := sig.GroupID(crewKey)
	if err != nil {
		panic(err)
	}
	return sig.Chat{GroupID: id, GroupMasterKey: crewKey}
}

// fakeConn is Signal as the archiver sees it, made up.
type fakeConn struct {
	mu         sync.Mutex
	people     map[string]sig.Person
	files      map[string][]byte // by CDN key
	offline    string            // a CDN key that can't be fetched for now
	downloads  []string
	pending    bool
	transfer   func(fn func(info []byte, next func() ([]byte, error)) error) error
	groupErr   error
	skipped    bool
	fresh      int
	freshErr   error
	onDownload func()               // called once, as a download begins
	admins     []string             // who else administers the crew
	groups     map[string]sig.Group // other groups, by id
	read       []string             // what Signal was told was read: "sender|sent,sent"
	readErr    error
	readErrFor string // a sender Signal cannot be told about, alone
	blocked    []string
	notIn      bool     // LeaveGroup: the account is in no group
	leaveErr   error    // LeaveGroup: why the account can't leave
	left       []string // the groups the account left
	deleted    []string // the chats the other devices were told to delete: "chat|author:sent,…"
	reported   []string // the messages reported as spam: "sender|guid|token"
	reportErr  error
	spam       []string // the chats the other devices were told were spam
}

func chatName(chat sig.Chat) string {
	if chat.IsGroup() {
		return chat.GroupID
	}
	return chat.ACI
}

func (c *fakeConn) LeaveGroup(_ context.Context, chat sig.Chat) (bool, error) {
	if c.leaveErr != nil {
		return false, c.leaveErr
	}
	if c.notIn {
		return false, nil
	}
	c.left = append(c.left, chat.GroupID)
	return true, nil
}

func (c *fakeConn) DeleteChat(_ context.Context, chat sig.Chat, recent []sig.Target) error {
	var named []string
	for _, t := range recent {
		named = append(named, fmt.Sprintf("%s:%d", t.AuthorACI, t.Sent))
	}
	c.deleted = append(c.deleted, chatName(chat)+"|"+strings.Join(named, ","))
	return nil
}

func (c *fakeConn) ReportSpam(_ context.Context, sender, guid string, token []byte) error {
	if c.reportErr != nil {
		return c.reportErr
	}
	c.reported = append(c.reported, sender+"|"+guid+"|"+string(token))
	return nil
}

func (c *fakeConn) Spam(_ context.Context, chat sig.Chat) error {
	c.spam = append(c.spam, chatName(chat))
	return nil
}

func (c *fakeConn) MarkRead(_ context.Context, sender string, sent []uint64) error {
	if c.readErr != nil {
		return c.readErr
	}
	if sender == c.readErrFor {
		return sig.ErrNotConnected
	}
	c.read = append(c.read, sender+"|"+strings.Trim(strings.ReplaceAll(fmt.Sprint(sent), " ", ","), "[]"))
	return nil
}

func (c *fakeConn) Block(_ context.Context, aci string) error {
	c.blocked = append(c.blocked, aci)
	return nil
}

func (c *fakeConn) Self() (sig.Self, bool) {
	return sig.Self{ACI: ada, Number: "+15550100", DeviceID: 2, ProfileKey: bytes.Repeat([]byte{1}, 32),
		MediaRootBackupKey: bytes.Repeat([]byte{9}, 32), GivenName: "Ada"}, true
}

func (c *fakeConn) Contact(_ context.Context, aci string) (sig.Person, error) {
	if p, ok := c.people[aci]; ok {
		return p, nil
	}
	return sig.Person{}, errors.New("offline")
}

func (c *fakeConn) Group(_ context.Context, chat sig.Chat) (sig.Group, error) {
	if c.groupErr != nil {
		return sig.Group{}, c.groupErr
	}
	if g, ok := c.groups[chat.GroupID]; ok {
		return g, nil
	}
	return sig.Group{
		ID: chat.GroupID, MasterKey: crewKey, Title: "Crew", Revision: 3, AccessAttributes: "member", AccessMembers: "member", AccessInviteLink: "unsatisfiable",
		Members: []sig.GroupMember{{ServiceID: ada, Admin: true}, {ServiceID: sam, JoinedAt: 1, Admin: slices.Contains(c.admins, sam)}, {ServiceID: noor, JoinedAt: 2, Admin: slices.Contains(c.admins, noor)}},
	}, nil
}

// FreshGroup asks anew: freshErr is what Signal answers then, if not the group.
func (c *fakeConn) FreshGroup(ctx context.Context, chat sig.Chat) (sig.Group, error) {
	c.fresh++
	if c.freshErr != nil {
		return sig.Group{}, c.freshErr
	}
	return c.Group(ctx, chat)
}

func (c *fakeConn) Download(_ context.Context, a sig.Attachment, into *os.File) error {
	c.mu.Lock()
	hook := c.onDownload
	c.onDownload = nil
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.downloads = append(c.downloads, a.CDNKey)
	if a.CDNKey == c.offline {
		return errors.New("offline")
	}
	data, ok := c.files[a.CDNKey]
	if !ok {
		return sig.ErrGone
	}
	_, err := into.Write(data)
	return err
}

func (c *fakeConn) TransferPending() bool { return c.pending }

func (c *fakeConn) SkipTransfer(context.Context) error {
	c.pending, c.skipped = false, true
	return nil
}

func (c *fakeConn) Transfer(_ context.Context, fn func(info []byte, next func() ([]byte, error)) error) error {
	if c.transfer == nil {
		c.pending = false
		return sig.ErrNoTransfer
	}
	if err := c.transfer(fn); err != nil {
		return err
	}
	c.pending = false
	return nil
}

// logHook, when set, gets every line an archiver logs.
var logHook func(string)

type env struct {
	t     *testing.T
	conn  *fakeConn
	store *sigexport.Store
	arc   *Archiver
	stop  context.CancelFunc
}

func newEnv(t *testing.T, root string, conn *fakeConn) *env {
	t.Helper()
	if conn == nil {
		conn = &fakeConn{}
	}
	if conn.people == nil {
		conn.people = map[string]sig.Person{
			sam:  {ACI: sam, Number: "+15550101", ProfileGiven: "Sam", ProfileFamily: "Okafor", Accepted: true, ProfileKey: bytes.Repeat([]byte{2}, 32)},
			noor: {ACI: noor, ProfileGiven: "Noor", Accepted: true},
		}
	}
	if root == "" {
		root = filepath.Join(t.TempDir(), "+15550100")
	}
	store, err := sigexport.Open(sigexport.Options{Root: root, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	arc, err := New(Options{Store: store, Conn: conn, Version: "test", Logf: func(format string, args ...any) {
		t.Logf(format, args...)
		if logHook != nil {
			logHook(fmt.Sprintf(format, args...))
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	arc.Start(ctx)
	e := &env{t: t, conn: conn, store: store, arc: arc, stop: cancel}
	t.Cleanup(e.close)
	return e
}

func (e *env) close() {
	e.stop()
	e.arc.Close()
	e.store.Close()
}

// connect brings the connection up and waits for the account's file.
func (e *env) connect() {
	e.t.Helper()
	e.handle(&sig.Connection{State: sig.Connected})
	for i := 0; !e.arc.Ready(); i++ {
		if i > 500 {
			e.t.Fatal("the account's file was not made")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) handle(ev sig.Event) {
	e.t.Helper()
	if err := e.arc.Handle(ev); err != nil {
		e.t.Fatalf("%T: %v", ev, err)
	}
}

// file folds what is queued and returns main.jsonl, checked by libsignal's
// validator.
func (e *env) file() string {
	e.t.Helper()
	if err := e.store.Flush(true); err != nil {
		e.t.Fatal(err)
	}
	problems, err := sigexport.VerifyFile(e.store.MainPath())
	if err != nil || len(problems) > 0 {
		raw, _ := os.ReadFile(e.store.MainPath())
		e.t.Fatalf("libsignal's validator: %v %v\n%s", problems, err, raw)
	}
	raw, err := os.ReadFile(e.store.MainPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return string(raw)
}

// body is the file's lines after the skeleton's: what the events made.
func (e *env) body() string {
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(e.file(), "\n"), "\n")[1:] {
		if !strings.HasPrefix(l, `{"account":`) && !strings.HasPrefix(l, `{"chatFolder":`) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func (e *env) golden(name string) {
	e.t.Helper()
	got := e.body()
	path := filepath.Join("testdata", name)
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	if got != string(want) {
		e.t.Errorf("%s differs (run with -update after checking)\n got:\n%s\nwant:\n%s", name, got, want)
	}
}

func (e *env) fetch() {
	e.t.Helper()
	e.arc.Fetch(context.Background())
}

func in(from string, chat sig.Chat, sent uint64, body string) *sig.Message {
	return &sig.Message{Chat: chat, SenderACI: from, Timestamp: sent, ServerTimestamp: sent + 5, ReceivedAt: sent + 9, Body: body}
}

func direct(aci string) sig.Chat { return sig.Chat{ACI: aci} }

func attachment(key string, name, ctype string, size int) sig.Attachment {
	return sig.Attachment{
		ContentType: ctype, FileName: name, Size: uint32(size), CDNKey: key, CDNNumber: 3,
		Key: bytes.Repeat([]byte(key[:1]), 64), Digest: bytes.Repeat([]byte{4}, 32), UploadTimestamp: t0,
	}
}

// Every kind of message, as lines libsignal's exporter wrote and its
// validator accepts.
func TestMessageKinds(t *testing.T) {
	photo := []byte("a photograph of the harbour")
	e := newEnv(t, "", &fakeConn{files: map[string][]byte{"photo": photo, "long": []byte(strings.Repeat("long ", 600)), "sticker": []byte("an octopus")}})
	e.connect()

	// Text with formatting and a mention, in a one-to-one chat.
	m := in(sam, direct(sam), t0+1, "Tide's at six, Ada")
	m.Ranges = []sig.Range{{Start: 0, Length: 4, Style: "bold"}, {Start: 15, Length: 3, MentionACI: ada}, {Start: 1, Length: 1, Style: "nonsense"}}
	e.handle(m)
	// A photo with a caption, answering the message above, with a link preview.
	m = in(sam, direct(sam), t0+2, "the harbour https://tides.example")
	m.Attachments = []sig.Attachment{attachment("photo", "IMG_1.JPG", "image/jpeg", len(photo))}
	m.Attachments[0].Width, m.Attachments[0].Height, m.Attachments[0].BlurHash = 4, 3, "LKO2"
	m.Quote = &sig.Quote{Target: sig.Target{AuthorACI: sam, Sent: t0 + 1}, Text: "Tide's at six, Ada", Attachments: []sig.QuotedAttachment{{ContentType: "image/jpeg"}}}
	m.Previews = []sig.Preview{{URL: "https://tides.example", Title: "Tides", Date: t0}}
	e.handle(m)
	// A voice message and a long text (its body's overflow travels as a file).
	m = in(sam, direct(sam), t0+3, "")
	voice := attachment("voice", "", "audio/aac", 10)
	voice.Voice = true
	m.Attachments = []sig.Attachment{voice}
	e.handle(m)
	m = in(sam, direct(sam), t0+10, "long long…")
	m.Attachments = []sig.Attachment{attachment("long", "", "text/x-signal-plain", 3000)}
	e.handle(m)
	// The account's own message, sent from its phone.
	e.handle(in(ada, direct(sam), t0+4, "See you there"))
	// A sticker, a contact card, a poll.
	m = in(sam, direct(sam), t0+5, "")
	m.Sticker = &sig.Sticker{PackID: bytes.Repeat([]byte{5}, 16), PackKey: bytes.Repeat([]byte{6}, 32), ID: 3, Emoji: "🐙", Data: &sig.Attachment{ContentType: "image/webp", CDNKey: "sticker", CDNNumber: 3, Key: bytes.Repeat([]byte{5}, 64), Digest: bytes.Repeat([]byte{4}, 32), Size: 9}}
	e.handle(m)
	m = in(sam, direct(sam), t0+6, "")
	m.Contacts = []sig.SharedContact{{Given: "Noor", Family: "Haddad", Organization: "Harbour",
		Phones: []sig.ContactValue{{Value: "+15550102", Type: "mobile"}}, Emails: []sig.ContactValue{{Value: "noor@example.org", Type: "custom", Label: "boat"}},
		Addresses: []sig.ContactAddress{{Type: "home", City: "Port Town"}}}}
	e.handle(m)
	m = in(sam, direct(sam), t0+7, "")
	m.Poll = &sig.Poll{Question: "Which day?", Options: []string{"Saturday", "Sunday"}}
	e.handle(m)
	vote := in(ada, direct(sam), t0+8, "")
	vote.PollVote = &sig.PollVote{Target: sig.Target{AuthorACI: sam, Sent: t0 + 7}, Options: []uint32{1}, Count: 1}
	e.handle(vote)
	// A payment, a message from a newer Signal. (A donation badge needs a
	// real receipt from Signal's servers, which a test cannot make.)
	m = in(sam, direct(sam), t0+9, "")
	m.Payment, m.PaymentNote = true, "ferry"
	e.handle(m)
	m = in(sam, direct(sam), t0+11, "")
	m.Unsupported = true
	e.handle(m)
	// A group: a message from someone new, then the group renamed and joined.
	e.handle(in(noor, crew(), t0+12, "ahoy"))
	m = in(sam, crew(), t0+13, "")
	title, timer := "Night crew", uint32(0)
	m.GroupChange = &sig.GroupChange{UpdaterACI: sam, Revision: 4, Title: &title, Timer: &timer, Added: []string{noor}, Removed: []string{sam}, Other: true}
	e.handle(m)
	// Reactions: set, replaced, another's, one taken away.
	react := func(from string, sent uint64, emoji string, remove bool) {
		r := in(from, direct(sam), sent, "")
		r.Reaction = &sig.Reaction{Emoji: emoji, Remove: remove, Target: sig.Target{AuthorACI: sam, Sent: t0 + 1}}
		e.handle(r)
	}
	react(ada, t0+20, "👍", false)
	react(ada, t0+21, "🌊", false)
	react(sam, t0+22, "😀", false)
	react(sam, t0+23, "", true)
	// An edit, twice: the earlier texts become revisions, oldest first.
	for i, text := range []string{"See you there at six", "See you there at seven"} {
		ed := in(ada, direct(sam), t0+30+uint64(i), text)
		ed.EditTarget = t0 + 4 + uint64(i)*26 // the first names the original, the second the first edit
		e.handle(ed)
	}
	// What only says it happened leaves no line: a reply to a story, a
	// message with nothing to show.
	story := in(sam, direct(sam), t0+40, "nice story")
	story.StoryReply = true
	e.handle(story)
	e.handle(in(sam, direct(sam), t0+41, ""))

	e.fetch()
	e.golden("kinds.jsonl")

	// The photo is in files/ under the hash of its content, and its frame
	// names it by that hash.
	sum := sha256.Sum256(photo)
	rel := filepath.Join("files", hex.EncodeToString(sum[:1]), hex.EncodeToString(sum[:])+".JPG")
	if got, err := os.ReadFile(filepath.Join(e.store.Root(), rel)); err != nil || !bytes.Equal(got, photo) {
		t.Errorf("%s: %v", rel, err)
	}
	if !strings.Contains(e.file(), `"plaintextHash":"`+base64.StdEncoding.EncodeToString(sum[:])+`"`) {
		t.Error("the photo's frame does not name its file")
	}
	// The voice message is gone from Signal's servers: no file, and the
	// frame still points at where it was.
	if e.arc.PendingMedia() != 0 || !strings.Contains(e.file(), `"transitCdnKey":"voice"`) {
		t.Errorf("pending media %d", e.arc.PendingMedia())
	}
	if e.arc.Added() != 12 {
		t.Errorf("messages saved: %d", e.arc.Added())
	}
}

// Disappearing messages and view-once media are never stored: Signal's own
// export leaves both out, and the lines are Signal's.
func TestDisappearingAndViewOnceAreNeverStored(t *testing.T) {
	e := newEnv(t, "", &fakeConn{files: map[string][]byte{"secret": []byte("a secret photo"), "once": []byte("seen once")}})
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "kept"))

	gone := in(sam, direct(sam), t0+2, "burn after reading")
	gone.ExpireTimer, gone.ExpireTimerVersion = 3600, 2
	gone.Attachments = []sig.Attachment{attachment("secret", "s.jpg", "image/jpeg", 14)}
	e.handle(gone)
	mine := in(ada, direct(sam), t0+3, "my reply, also timed")
	mine.ExpireTimer, mine.ExpireTimerVersion = 3600, 2
	e.handle(mine)

	once := in(sam, direct(sam), t0+4, "")
	once.ViewOnce = true
	once.Attachments = []sig.Attachment{attachment("once", "o.jpg", "image/jpeg", 9)}
	e.handle(once)
	e.fetch()

	file := e.file()
	for _, never := range []string{"burn after reading", "also timed", "secret", `"once"`, "o.jpg", "expiresInMs"} {
		if strings.Contains(file, never) {
			t.Errorf("the file holds %q", never)
		}
	}
	if len(e.conn.downloads) != 0 {
		t.Errorf("fetched %v", e.conn.downloads)
	}
	if _, err := os.Stat(filepath.Join(e.store.Root(), "files")); err == nil {
		t.Error("a file was saved")
	}
	// The view-once message is recorded as sent, without its media.
	if !strings.Contains(file, `"dateSent":"1764300000004","incoming":{"dateReceived":"1764300000013","dateServerSent":"1764300000009"},"viewOnceMessage":{}}}`) {
		t.Errorf("the view-once message's line: %s", file)
	}
	// The chat's timer is recorded (it is the chat's, not a message).
	if c, _ := e.store.Chat(1); c.GetExpirationTimerMs() != 3600_000 || c.ExpireTimerVersion != 2 {
		t.Errorf("chat timer: %v", c)
	}
	// A reaction to, an edit of, and a read of what was never stored
	// change nothing and fail nothing.
	r := in(ada, direct(sam), t0+5, "")
	r.Reaction = &sig.Reaction{Emoji: "👍", Target: sig.Target{AuthorACI: sam, Sent: t0 + 2}}
	e.handle(r)
	ed := in(sam, direct(sam), t0+6, "edited")
	ed.EditTarget, ed.ExpireTimer = t0+2, 3600
	e.handle(ed)
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0 + 2}}})
	if e.file() != file {
		t.Error("the file changed")
	}
	// The timer turned off again: messages are stored from then on.
	off := in(sam, direct(sam), t0+7, "")
	off.TimerChange, off.ExpireTimerVersion = true, 3
	e.handle(off)
	e.handle(in(sam, direct(sam), t0+8, "back to normal"))
	if f := e.file(); !strings.Contains(f, `"expirationTimerChange":{}`) || !strings.Contains(f, "back to normal") {
		t.Errorf("after the timer was turned off: %s", f)
	}
}

func TestDeletes(t *testing.T) {
	photo := []byte("a photograph")
	e := newEnv(t, "", &fakeConn{admins: []string{sam}, files: map[string][]byte{"p1": photo, "p2": photo, "p3": []byte("another")}})
	e.connect()
	for i, key := range []string{"p1", "p2", "p3"} {
		m := in(sam, direct(sam), t0+uint64(i)+1, "")
		m.Attachments = []sig.Attachment{attachment(key, "x.jpg", "image/jpeg", 12)}
		e.handle(m)
	}
	e.handle(in(noor, crew(), t0+4, "ahoy"))
	e.handle(in(sam, crew(), t0+5, "all aboard"))
	e.handle(in(ada, direct(sam), t0+6, "an edited one"))
	ed := in(ada, direct(sam), t0+7, "an edited one, edited")
	ed.EditTarget = t0 + 6
	e.handle(ed)
	e.fetch()
	sum := sha256.Sum256(photo)
	shared, ok := e.store.MediaFile(sum[:])
	sum3 := sha256.Sum256([]byte("another"))
	third, ok3 := e.store.MediaFile(sum3[:])
	if !ok || !ok3 {
		t.Fatal("the photos were not fetched")
	}

	// Deleted for everyone: the content goes, a line saying so stays (as
	// Signal's export has it), the earlier revisions go with it.
	del := in(sam, direct(sam), t0+10, "")
	del.DeleteTarget = t0 + 1
	e.handle(del)
	del = in(ada, direct(sam), t0+11, "")
	del.DeleteTarget = t0 + 7
	e.handle(del)
	file := e.file()
	if !strings.Contains(file, `"dateSent":"1764300000001","incoming":{"dateReceived":"1764300000010","dateServerSent":"1764300000006"},"remoteDeletedMessage":{}}}`) {
		t.Errorf("the deleted message's line: %s", file)
	}
	if strings.Contains(file, "an edited one") || strings.Contains(file, "revisions") {
		t.Error("a deleted message's earlier texts are still in the file")
	}
	// Its file stays while another message has the same picture…
	if _, err := os.Stat(shared); err != nil {
		t.Error("a file another message still has was removed")
	}
	// …and goes with the last message that had it.
	del = in(sam, direct(sam), t0+12, "")
	del.DeleteTarget = t0 + 2
	e.handle(del)
	if _, err := os.Stat(shared); err == nil {
		t.Error("the deleted messages' file is still there")
	}
	// A group admin deletes someone's message.
	adm := in(sam, crew(), t0+13, "")
	adm.AdminDelete = &sig.Target{AuthorACI: noor, Sent: t0 + 4}
	e.handle(adm)
	if !strings.Contains(e.file(), `"adminDeletedMessage":{"adminId":"2"}`) {
		t.Errorf("admin delete: %s", e.file())
	}
	// Deleted for me, on another device: the line goes, and its file.
	e.handle(&sig.DeleteForMe{Messages: []sig.ChatTarget{{Chat: direct(sam), Target: sig.Target{AuthorACI: sam, Sent: t0 + 3}}}})
	if strings.Contains(e.file(), `"dateSent":"1764300000003"`) {
		t.Error("a message deleted for me is still in the file")
	}
	if _, err := os.Stat(third); err == nil {
		t.Error("its file is still there")
	}
	// A whole conversation deleted: every line of it goes, the chat stays.
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: sig.Chat{GroupID: crew().GroupID}}}})
	file = e.file()
	if strings.Contains(file, "all aboard") || strings.Contains(file, "adminDeleted") || !strings.Contains(file, `"title":{"title":"Crew"}`) {
		t.Errorf("after the conversation was deleted: %s", file)
	}
	// Deleting what is not there is not an error.
	e.handle(&sig.DeleteForMe{Messages: []sig.ChatTarget{{Chat: direct(sam), Target: sig.Target{AuthorACI: sam, Sent: 5}}}, Conversations: []sig.ConversationDelete{{Chat: direct(noor), Full: true}}})
}

// Unread chats follow the account's own devices. Saving marks nothing.
func TestUnreadFollowsTheAccountsOwnReadState(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	if e.arc.Unread() != 0 {
		t.Fatal("unread before anything arrived")
	}
	e.handle(in(sam, direct(sam), t0+1, "one"))
	e.handle(in(sam, direct(sam), t0+2, "two"))
	e.handle(in(noor, crew(), t0+3, "ahoy"))
	if got := e.arc.Unread(); got != 2 {
		t.Errorf("two chats with unread messages: %d", got)
	}
	// They are named for the bar, the one written to last first.
	if got := namesOf(e.arc.UnreadChats()); !slices.Equal(got, []string{"Crew", "Sam Okafor"}) {
		t.Errorf("the unread chats are named %q", got)
	}
	// Read on the phone, but only the first of two.
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0 + 1}}})
	if got := e.arc.Unread(); got != 2 {
		t.Errorf("one of two read: %d", got)
	}
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0 + 2}}})
	if got := e.arc.Unread(); got != 1 {
		t.Errorf("Sam's chat read: %d", got)
	}
	if f := e.file(); strings.Count(f, `"read":true`) != 2 {
		t.Errorf("the read flags: %s", f)
	}
	// The account answering from its phone reads the chat.
	e.handle(in(ada, crew(), t0+4, "ahoy back"))
	if got := e.arc.Unread(); got != 0 {
		t.Errorf("after answering: %d", got)
	}
	// Muted and archived chats are left out; a chat marked unread counts.
	e.handle(in(sam, direct(sam), t0+5, "three"))
	e.handle(in(noor, crew(), t0+6, "anyone?"))
	samChat, _ := e.store.ChatOf(2)
	crewChat, _ := e.store.ChatOf(4)
	mute := uint64(time.Now().Add(time.Hour).UnixMilli())
	e.store.UpdateChat(samChat.Id, func(c *backuppb.Chat) bool { c.MuteUntilMs = &mute; return true })
	e.store.UpdateChat(crewChat.Id, func(c *backuppb.Chat) bool { c.Archived = true; return true })
	if got := e.arc.Unread(); got != 0 {
		t.Errorf("muted and archived: %d", got)
	}
	// `sigcli chats` says so of each, which is why the bar does not count them.
	if quiet := QuietChats(e.store, time.Now()); !quiet[samChat.Id] || !quiet[crewChat.Id] || len(quiet) != 2 {
		t.Errorf("quiet %v, want the muted chat and the archived one", quiet)
	}
	past := uint64(time.Now().Add(-time.Hour).UnixMilli())
	e.store.UpdateChat(samChat.Id, func(c *backuppb.Chat) bool { c.MuteUntilMs = &past; return true })
	e.store.UpdateChat(crewChat.Id, func(c *backuppb.Chat) bool { c.Archived, c.MarkedUnread = false, true; return true })
	if quiet := QuietChats(e.store, time.Now()); len(quiet) != 0 {
		t.Errorf("quiet after the mute ran out: %v", quiet)
	}
	if got := e.arc.Unread(); got != 2 {
		t.Errorf("mute over, and marked unread: %d", got)
	}
	if got := namesOf(e.arc.UnreadChats()); !slices.Equal(got, []string{"Crew", "Sam Okafor"}) {
		t.Errorf("with one only marked unread they are named %q", got)
	}
	// It survives a restart.
	root := e.store.Root()
	e.close()
	e2 := newEnv(t, root, nil)
	if got := e2.arc.Unread(); got != 2 || !e2.arc.Ready() {
		t.Errorf("after a restart: %d", got)
	}
}

// phoneBackup is what a phone transfers: its own frames, with its own ids.
func phoneBackup(t *testing.T, extra ...*backuppb.ChatItem) (info []byte, frames [][]byte) {
	t.Helper()
	info, _ = proto.Marshal(&backuppb.BackupInfo{Version: 1, BackupTimeMs: t0, MediaRootBackupKey: bytes.Repeat([]byte{9}, 32), CurrentAppVersion: "Phone 8"})
	sk := sigexport.Skeleton(bytes.Repeat([]byte{1}, 32), "Ada", "")
	samID, _ := uuid.Parse(sam)
	n := uint64(15550101)
	list := []*backuppb.Frame{sk[0], sk[1],
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 40, Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
			Aci: samID[:], E164: &n, ProfileGivenName: new("Sam"), Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
		}}}}},
		{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 70, RecipientId: 40}}},
		sk[2],
	}
	recent := uint64(time.Now().Add(-24 * time.Hour).UnixMilli())
	old := uint64(time.Now().Add(-90 * 24 * time.Hour).UnixMilli())
	ptr := func(key string, uploaded uint64, content string) *backuppb.MessageAttachment {
		sum := sha256.Sum256([]byte(content))
		return &backuppb.MessageAttachment{WasDownloaded: true, Pointer: &backuppb.FilePointer{ContentType: new("image/jpeg"), LocatorInfo: &backuppb.FilePointer_LocatorInfo{
			Key: bytes.Repeat([]byte{3}, 64), Size: uint32(len(content)), IntegrityCheck: &backuppb.FilePointer_LocatorInfo_PlaintextHash{PlaintextHash: sum[:]},
			TransitCdnKey: &key, TransitCdnNumber: new(uint32(3)), TransitTierUploadTimestamp: &uploaded,
		}}}
	}
	item := func(sent uint64, author uint64, body string, read bool, at ...*backuppb.MessageAttachment) *backuppb.ChatItem {
		it := &backuppb.ChatItem{ChatId: 70, AuthorId: author, DateSent: sent,
			Item: &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{Text: &backuppb.Text{Body: body}, Attachments: at}}}
		if author == 1 {
			it.DirectionalDetails = &backuppb.ChatItem_Outgoing{Outgoing: &backuppb.ChatItem_OutgoingMessageDetails{}}
		} else {
			it.DirectionalDetails = &backuppb.ChatItem_Incoming{Incoming: &backuppb.ChatItem_IncomingMessageDetails{DateReceived: sent, Read: read}}
		}
		return it
	}
	timed := item(t0+3, 40, "the phone still has this timed message", true)
	timed.ExpiresInMs = new(uint64(86400_000))
	items := append([]*backuppb.ChatItem{
		item(t0+1, 40, "from last year", true, ptr("oldphoto", old, "old photo")),
		item(t0+2, 1, "my answer", false),
		timed,
		item(t0+4, 40, "yesterday's", false, ptr("newphoto", recent, "new photo")),
	}, extra...)
	for _, it := range items {
		list = append(list, &backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: it}})
	}
	for _, f := range list {
		b, err := proto.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, b)
	}
	return info, frames
}

func feed(info []byte, frames [][]byte) func(fn func([]byte, func() ([]byte, error)) error) error {
	return func(fn func([]byte, func() ([]byte, error)) error) error {
		i := 0
		return fn(info, func() ([]byte, error) {
			if i == len(frames) {
				return nil, io.EOF
			}
			i++
			return frames[i-1], nil
		})
	}
}

// With "Transfer message history" chosen on the phone, its frames go into
// the file as they are; what arrives while the phone prepares them waits
// and is applied after; attachments recent enough are fetched.
func TestHistoryTransfer(t *testing.T) {
	info, frames := phoneBackup(t)
	release := make(chan struct{})
	conn := &fakeConn{pending: true, files: map[string][]byte{"newphoto": []byte("new photo"), "oldphoto": []byte("old photo")}}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release // the phone takes its time
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	// Messages arrive meanwhile: one the transfer will also hold, one new.
	e.handle(in(sam, direct(sam), t0+4, "yesterday's"))
	e.handle(in(sam, direct(sam), t0+50, "while you were linking"))
	e.handle(&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: t0 + 4}}})
	if e.arc.Ready() || e.store.Exists() {
		t.Fatal("the file was made before the history came")
	}
	for i := 0; ; i++ {
		e.arc.writeStatus()
		if st, _ := ReadStatus(e.store.Root()); strings.Contains(st.History, "waiting") {
			break
		} else if i > 200 {
			t.Fatalf("status while waiting: %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	e.connect()
	e.fetch()

	file := e.file()
	lines := strings.Split(strings.TrimSuffix(file, "\n"), "\n")
	// The phone's lines, byte for byte as libsignal renders its frames…
	var raw []byte
	for _, f := range frames {
		raw = protowire.AppendBytes(raw, f)
	}
	want, err := sigjson.RawLines(raw, len(frames))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lines[0], `"currentAppVersion":"Phone 8"`) {
		t.Errorf("line 1: %s", lines[0])
	}
	// …except the two that changed since: the read flag, the fetched file.
	for i, w := range want {
		switch {
		case w == "": // the timed message: never written
		case strings.Contains(w, "yesterday's"):
			if !strings.Contains(file, strings.Replace(w, `"incoming":{"dateReceived":"1764300000004"}`, `"incoming":{"dateReceived":"1764300000004","read":true}`, 1)) {
				t.Errorf("the message read meanwhile: want %s in\n%s", w, file)
			}
		case !strings.Contains(file, w+"\n"):
			t.Errorf("frame %d did not go in as it was:\n%s", i, w)
		}
	}
	if strings.Contains(file, "timed message") {
		t.Error("the phone's disappearing message was stored")
	}
	if strings.Count(file, "yesterday's") != 1 || !strings.Contains(lines[len(lines)-1], "while you were linking") {
		t.Errorf("what arrived meanwhile: %s", file)
	}
	// Only the attachment Signal's servers still have was asked for.
	if fmt.Sprint(conn.downloads) != "[newphoto]" {
		t.Errorf("downloads: %v", conn.downloads)
	}
	sum := sha256.Sum256([]byte("new photo"))
	if _, ok := e.store.MediaFile(sum[:]); !ok {
		t.Error("the recent photo was not saved")
	}
	// Unread as the phone had it: everything from Sam is read by now but
	// the newest.
	if got := e.arc.Unread(); got != 1 {
		t.Errorf("unread: %d", got)
	}
	if _, err := os.Stat(e.arc.spoolPath()); err == nil {
		t.Error("the spool was left behind")
	}
}

// Linked again into a folder that has a file: only what the file lacks is
// added, under the file's ids.
func TestHistoryTransferIntoAnExistingFile(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(noor, crew(), t0+1, "ahoy"))
	e.handle(in(sam, direct(sam), t0+4, "yesterday's"))
	root := e.store.Root()
	e.close()

	info, frames := phoneBackup(t)
	conn := &fakeConn{pending: true, transfer: feed(info, frames)}
	e2 := newEnv(t, root, conn)
	e2.connect()
	file := e2.file()
	if strings.Count(file, "yesterday's") != 1 || strings.Count(file, `"self":{}`) != 1 || strings.Count(file, `"account":`) != 1 {
		t.Errorf("something is in the file twice: %s", file)
	}
	// Sam is recipient 4 here (40 on the phone), the chat with Sam 2 (70).
	for _, want := range []string{
		`{"chatItem":{"chatId":"2","authorId":"4","dateSent":"1764300000001","incoming":{"dateReceived":"1764300000001","read":true},"standardMessage":{"text":{"body":"from last year"}`,
		`{"chatItem":{"chatId":"2","authorId":"1","dateSent":"1764300000002","outgoing":{},"standardMessage":{"text":{"body":"my answer"}}}}`,
	} {
		if !strings.Contains(file, want) {
			t.Errorf("missing %s in\n%s", want, file)
		}
	}
	if strings.Contains(file, `"id":"40"`) || strings.Contains(file, `"chatId":"70"`) || strings.Contains(file, "timed message") {
		t.Errorf("the phone's ids, or its timed message, are in the file: %s", file)
	}
}

// Without a network the group and the sender cannot be looked up: the
// message is saved all the same, and their names follow.
func TestSavesWithoutNames(t *testing.T) {
	conn := &fakeConn{people: map[string]sig.Person{}, groupErr: errors.New("offline")}
	e := newEnv(t, "", conn)
	e.connect()
	e.handle(in(noor, crew(), t0+1, "ahoy"))
	file := e.file()
	if !strings.Contains(file, `"body":"ahoy"`) || strings.Contains(file, base64.StdEncoding.EncodeToString(crewKey)) {
		t.Fatalf("unexpected main.jsonl: %s", file)
	}
	r, ok := e.store.Recipient(3)
	if !ok {
		t.Fatal("group recipient not created")
	}
	if ch, ok := Target(e.store, r, ada); !ok || ch.GroupID != crew().GroupID || !bytes.Equal(ch.GroupMasterKey, crewKey) {
		t.Fatalf("Target without inline masterKey: %+v, %v", ch, ok)
	}
	conn.groupErr = nil
	e.handle(&sig.Contacts{People: []sig.Person{{ACI: noor, ProfileGiven: "Noor", ContactGiven: "Noor", ContactFamily: "H.", Number: "+15550102", Accepted: true}, {ACI: sam, ProfileGiven: "Sam"}}})
	e.handle(in(noor, crew(), t0+2, "anyone?"))
	file = e.file()
	if !strings.Contains(file, `"title":{"title":"Crew"}`) || !strings.Contains(file, `"systemGivenName":"Noor","systemFamilyName":"H."`) || !strings.Contains(file, `"e164":"15550102"`) {
		t.Errorf("names did not follow: %s", file)
	}
	if strings.Contains(file, `"profileGivenName":"Sam"`) {
		t.Error("someone who never wrote was added from the contact list")
	}
	if r, _ := e.store.Recipient(2); Name(r) != "Noor H." || Kind(r) != "contact" {
		t.Errorf("name %q", Name(r))
	}
}

func TestWatchAndSend(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "chart.pdf")
	os.WriteFile(doc, []byte("%PDF tide chart"), 0o600)
	e := newEnv(t, "", &fakeConn{files: map[string][]byte{"photo": []byte("a photo")}})
	e.connect()
	ch, cancel := e.arc.Subscribe()
	defer cancel()
	next := func() string {
		t.Helper()
		select {
		case m := <-ch:
			return fmt.Sprintf("%s|%s|%s|%s|%v|%s|%s|%s", m.ID, m.Thread, m.Chat, m.From, m.FromMe, m.Kind, m.Text, filepath.Base(m.Media))
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was published")
			return ""
		}
	}
	e.handle(in(sam, direct(sam), t0+1, "Tide's at six"))
	if got := next(); got != "1764300000001-2|1|Sam Okafor|Sam Okafor|false|text|Tide's at six|." {
		t.Errorf("text: %s", got)
	}
	// A message with a file is published once its file is in the folder.
	m := in(sam, direct(sam), t0+2, "look")
	m.Attachments = []sig.Attachment{attachment("photo", "p.jpg", "image/jpeg", 7)}
	e.handle(m)
	sum := sha256.Sum256([]byte("a photo"))
	if got := next(); got != "1764300000002-2|1|Sam Okafor|Sam Okafor|false|media|look|"+hex.EncodeToString(sum[:])+".jpg" {
		t.Errorf("media: %s", got)
	}
	ed := in(sam, direct(sam), t0+3, "Tide's at seven")
	ed.EditTarget = t0 + 1
	e.handle(ed)
	if got := next(); got != "1764300000001-2:edit-1764300000003|1|Sam Okafor|Sam Okafor|false|edit|Tide's at seven|." {
		t.Errorf("edit: %s", got)
	}
	del := in(sam, direct(sam), t0+4, "")
	del.DeleteTarget = t0 + 3
	e.handle(del)
	if got := next(); got != "1764300000001-2:delete-1764300000004|1|Sam Okafor|Sam Okafor|false|delete||." {
		t.Errorf("delete: %s", got)
	}
	// Reactions, theirs and this device's, each with the message's whole new
	// list: one per emoji, in the order they came, with who chose it.
	r := in(sam, direct(sam), t0+5, "")
	r.Reaction = &sig.Reaction{Emoji: "🌊", Target: sig.Target{AuthorACI: sam, Sent: t0 + 2}}
	e.handle(r)
	if got := <-ch; got.ID != "1764300000002-2:react-1764300000005" || got.Kind != "react" || got.Text != "look" ||
		!reflect.DeepEqual(got.Reactions, []watch.Reaction{{Emoji: "🌊", Count: 1, From: []string{"Sam Okafor"}}}) {
		t.Errorf("their reaction: %+v", got)
	}
	if err := e.arc.RecordReaction(direct(sam), sig.Target{AuthorACI: sam, Sent: t0 + 2}, "🌊", false, sig.Sent{Timestamp: t0 + 6}); err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got.Kind != "react" || !reflect.DeepEqual(got.Reactions, []watch.Reaction{{Emoji: "🌊", Count: 2, From: []string{"Sam Okafor", "You"}, Mine: true}}) {
		t.Errorf("both reactions: %+v", got)
	}
	if err := e.arc.RecordReaction(direct(sam), sig.Target{AuthorACI: sam, Sent: t0 + 2}, "🌊", true, sig.Sent{Timestamp: t0 + 7}); err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got.Kind != "react" || !reflect.DeepEqual(got.Reactions, []watch.Reaction{{Emoji: "🌊", Count: 1, From: []string{"Sam Okafor"}}}) {
		t.Errorf("yours taken away: %+v", got)
	}

	// What this device sends is saved as its other devices have it, the
	// file copied into the folder.
	docSum := sha256.Sum256([]byte("%PDF tide chart"))
	sent := sig.Sent{Timestamp: t0 + 10, Attachment: &sig.Attachment{ContentType: "application/pdf", FileName: "chart.pdf", Size: 15,
		CDNKey: "up", CDNNumber: 3, Key: bytes.Repeat([]byte{8}, 64), Digest: bytes.Repeat([]byte{4}, 32), PlaintextHash: docSum[:]}}
	if err := e.arc.RecordSent(direct(sam), sig.Outgoing{Text: "the chart", File: doc}, sent); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != "1764300000010-1|1|Sam Okafor|You|true|media|the chart|"+hex.EncodeToString(docSum[:])+".pdf" {
		t.Errorf("sent: %s", got)
	}
	if f := e.file(); !strings.Contains(f, `"outgoing":{"sendStatus":[{"recipientId":"2","timestamp":"1764300000010","sent":{}}],"dateReceived":"1764300000010"}`) || !strings.Contains(f, `"wasDownloaded":true`) {
		t.Errorf("the sent message's line: %s", f)
	}
	if len(e.conn.downloads) != 1 {
		t.Errorf("the sent file was fetched back: %v", e.conn.downloads)
	}
	since := e.arc.MessagesSince(int64(t0 + 2))
	if len(since) != 3 || since[0].Text != "look" || since[2].Text != "the chart" || since[0].Ref != e.store.MainPath() {
		t.Errorf("catch-up: %+v", since)
	}
	if s, v, known := e.arc.ChatTimer(direct(sam)); s != 0 || v != 0 || !known {
		t.Errorf("timer %d %d %v", s, v, known)
	}
}

func TestStatusAndStanding(t *testing.T) {
	e := newEnv(t, "", nil)
	if e.arc.Standing() != "connecting" {
		t.Errorf("before connecting: %s", e.arc.Standing())
	}
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "one"))
	e.arc.writeStatus()
	st, err := ReadStatus(e.store.Root())
	if err != nil || !st.Connected || st.NewMessages != 1 || st.PID != os.Getpid() || st.LastSaved.IsZero() || st.History != "" {
		t.Errorf("status: %+v %v", st, err)
	}
	e.handle(&sig.Connection{State: sig.Disconnected, Err: io.EOF})
	if e.arc.Standing() != "connecting" {
		t.Errorf("reconnecting: %s", e.arc.Standing())
	}
	e.arc.Halt("Signal's servers refuse this version")
	if e.arc.Standing() != "stopped" {
		t.Errorf("halted: %s", e.arc.Standing())
	}
	e.arc.MarkLoggedOut()
	if e.arc.Standing() != "unlinked" {
		t.Errorf("logged out: %s", e.arc.Standing())
	}
	root := e.store.Root()
	e.close()
	if st, _ := ReadStatus(root); !st.Stopped || !st.LoggedOut || st.Halted == "" {
		t.Errorf("after the sync ended: %+v", st)
	}
}

// A conversation deleted on the phone is read up to what it held, not for
// good: when the person writes again, the chat is unread again.
func TestADeletedConversationIsUnreadWhenWrittenToAgain(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "one"))
	e.handle(&sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: direct(sam)}}})
	if n := e.arc.Unread(); n != 0 {
		t.Fatalf("unread after the conversation was deleted: %d", n)
	}
	e.handle(in(sam, direct(sam), uint64(time.Now().UnixMilli())+1000, "two"))
	if n := e.arc.Unread(); n != 1 {
		t.Errorf("unread after the person wrote again: %d", n)
	}
}

// A folder whose deleted conversation was read to the end of time is
// repaired as it is read.
func TestAReadMarkFarAheadIsBroughtBackToNow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unread.json")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"2":{"last_in":%d,"read_to":%d}}`, t0, ^uint64(0)>>1)), 0o600); err != nil {
		t.Fatal(err)
	}
	u := must(loadUnread(path))
	now := uint64(time.Now().UnixMilli())
	if r := u.chats[2].ReadTo; r < t0 || r > now+1000 {
		t.Errorf("read_to %d, now %d", r, now)
	}
	if !u.dirty {
		t.Error("the repair is not saved")
	}
}

// Operational group master keys and transferred attachment keys live under
// .sigcli/ (mode 0600) while main.jsonl stays sanitized, so restarting sigcli
// still resolves group targets and downloads transferred media.
func TestKeysPersistInDotSigcliAcrossRestart(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	attKey := bytes.Repeat([]byte{0x44}, 64)
	attDigest := bytes.Repeat([]byte{0x55}, 32)
	cdn := "transferred-photo"
	cdnNum := uint32(3)
	samUUID := uuid.MustParse(sam)
	info, err := proto.Marshal(&backuppb.BackupInfo{Version: 1, BackupTimeMs: now, MediaRootBackupKey: bytes.Repeat([]byte{0x11}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	frameMsgs := append(sigexport.Skeleton(bytes.Repeat([]byte{0x22}, 32), "Ada", ""),
		&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{
			Id: 2, Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
				Aci: samUUID[:], ProfileKey: bytes.Repeat([]byte{0x33}, 32), ProfileGivenName: new("Sam"),
				Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
			}},
		}}},
		&backuppb.Frame{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{
			Id: 3, Destination: &backuppb.Recipient_Group{Group: &backuppb.Group{
				MasterKey: crewKey, Whitelisted: true,
				Snapshot: &backuppb.Group_GroupSnapshot{
					Title: &backuppb.Group_GroupAttributeBlob{Content: &backuppb.Group_GroupAttributeBlob_Title{Title: "Crew"}},
				},
			}},
		}}},
		&backuppb.Frame{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 1, RecipientId: 3}}},
		&backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: &backuppb.ChatItem{
			ChatId: 1, AuthorId: 2, DateSent: now - 5000,
			DirectionalDetails: &backuppb.ChatItem_Incoming{Incoming: &backuppb.ChatItem_IncomingMessageDetails{DateReceived: now - 4000}},
			Item: &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{
				Attachments: []*backuppb.MessageAttachment{{
					Flag: backuppb.MessageAttachment_NONE,
					Pointer: &backuppb.FilePointer{
						ContentType: new("image/jpeg"), FileName: new("harbour.jpg"),
						LocatorInfo: &backuppb.FilePointer_LocatorInfo{
							Key: attKey, Size: 5, TransitCdnKey: &cdn, TransitCdnNumber: &cdnNum,
							TransitTierUploadTimestamp: new(now - 5000),
							IntegrityCheck:             &backuppb.FilePointer_LocatorInfo_EncryptedDigest{EncryptedDigest: attDigest},
						},
					},
				}},
			}},
		}}},
	)
	var frames [][]byte
	for _, f := range frameMsgs {
		b, err := proto.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, b)
	}
	conn := &fakeConn{
		pending: true, transfer: feed(info, frames),
		files: map[string][]byte{"transferred-photo": []byte("photo")},
	}
	root := filepath.Join(t.TempDir(), "acct")
	e := newEnv(t, root, conn)
	e.connect()
	if e.arc.PendingMedia() != 1 {
		t.Fatalf("pending media after sanitized transfer = %d, want 1", e.arc.PendingMedia())
	}
	mainRaw := e.file()
	for _, secret := range []string{
		"mediaRootBackupKey", "profileKey", "masterKey", `"key":`,
		base64.StdEncoding.EncodeToString(crewKey),
		base64.StdEncoding.EncodeToString(attKey),
	} {
		if strings.Contains(mainRaw, secret) {
			t.Fatalf("main.jsonl leaked %q", secret)
		}
	}
	st, err := os.Stat(e.store.MetaPath(keysFile))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("keys.json stat: %v, mode %v", err, st)
	}
	e.fetch()
	if e.arc.PendingMedia() != 0 {
		t.Fatalf("pending media after fetch = %d, want 0", e.arc.PendingMedia())
	}
	e.close()

	// Reopen from scratch: group Target and incoming messages route via .sigcli/keys.json.
	conn2 := &fakeConn{people: map[string]sig.Person{}, groups: map[string]sig.Group{
		crew().GroupID: {MasterKey: crewKey, Title: "Crew"},
	}}
	e2 := newEnv(t, root, conn2)
	e2.connect()
	defer e2.close()
	r, ok := e2.store.Recipient(3)
	if !ok {
		t.Fatal("group recipient missing after reopen")
	}
	if ch, ok := Target(e2.store, r, ada); !ok || ch.GroupID != crew().GroupID || !bytes.Equal(ch.GroupMasterKey, crewKey) {
		t.Fatalf("Target after reopen: %+v, %v", ch, ok)
	}
	e2.handle(in(sam, crew(), now+1000, "still here"))
	if len(e2.store.Chats()) != 1 {
		t.Fatalf("reopened group created duplicate chat: %d chats", len(e2.store.Chats()))
	}
	_ = e2.file()
}

// Unread is how many chats UnreadBoth counts, and UnreadChats those chats.
func (a *Archiver) Unread() int {
	n, _ := a.UnreadBoth()
	return n
}

func (a *Archiver) UnreadChats() []Named {
	_, chats := a.UnreadBoth()
	return chats
}
