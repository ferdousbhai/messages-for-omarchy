package sigarchiver

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

// Regression tests for a second review.

// What a one-to-one chat's timer is, is learned only from a message with
// something to show or from an explicit timer change: a data message with
// nothing in it (a profile key, a session reset, a call's signalling) that
// carries no timer must not be taken for "the timer is off".
func TestOnlyVisibleContentTeachesAChatsTimer(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	known := func() bool { _, _, k := e.arc.ChatTimer(direct(sam)); return k }
	empty := in(sam, direct(sam), t0+1, "") // a profile key update: no content, no timer
	end := in(sam, direct(sam), t0+2, "")
	end.EndSession = true
	unsupported := in(sam, direct(sam), t0+3, "")
	unsupported.Unsupported = true
	story := in(sam, direct(sam), t0+4, "about your story")
	story.StoryReply = true
	react := in(sam, direct(sam), t0+5, "")
	react.Reaction = &sig.Reaction{Emoji: "👍", Target: sig.Target{AuthorACI: ada, Sent: 1}}
	del := in(sam, direct(sam), t0+6, "")
	del.DeleteTarget = 1
	edit := in(sam, direct(sam), t0+7, "edited")
	edit.EditTarget = 1
	vote := in(sam, direct(sam), t0+8, "")
	vote.PollVote = &sig.PollVote{Target: sig.Target{AuthorACI: ada, Sent: 1}}
	mineEmpty := in(ada, direct(sam), t0+9, "") // the account's own, from its phone, as empty
	for _, ev := range []sig.Event{
		empty, end, unsupported, story, react, del, edit, vote, mineEmpty,
		&sig.Read{Messages: []sig.Target{{AuthorACI: sam, Sent: 1}}},
		&sig.DeleteForMe{Conversations: []sig.Chat{direct(sam)}},
		&sig.Contacts{People: []sig.Person{{ACI: sam, ProfileGiven: "Sam"}}},
		&sig.Call{Chat: direct(sam), SenderACI: sam, Ringing: true},
		&sig.QueueEmpty{}, &sig.DecryptionError{SenderACI: sam},
		in(sam, crew(), t0+10, "in a group, which says nothing of the two of us"),
	} {
		e.handle(ev)
		if known() {
			t.Fatalf("%T %+v made the chat's timer known", ev, ev)
		}
	}
	if c, ok := e.store.ChatOf(2); ok && c.ExpirationTimerMs != nil {
		t.Errorf("a timer was recorded: %v", c)
	}
	// A message with something to show does: here, that there is none.
	e.handle(in(sam, direct(sam), t0+20, "hello"))
	if s, _, k := e.arc.ChatTimer(direct(sam)); !k || s != 0 {
		t.Errorf("after a real message: %d %v", s, k)
	}
	// And so does an explicit change, in another chat.
	change := in(noor, direct(noor), t0+21, "")
	change.TimerChange, change.ExpireTimer, change.ExpireTimerVersion = true, 60, 2
	e.handle(change)
	if s, v, k := e.arc.ChatTimer(direct(noor)); !k || s != 60 || v != 2 {
		t.Errorf("after a timer change: %d %d %v", s, v, k)
	}
	// An empty message later does not turn a known timer off either.
	e.handle(in(noor, direct(noor), t0+22, ""))
	if s, _, _ := e.arc.ChatTimer(direct(noor)); s != 60 {
		t.Errorf("an empty message changed the timer to %d", s)
	}
}

// The phone can take long over its history, and a connection can drop
// meanwhile: neither forfeits the history. Only an archive that came and
// cannot be used is counted, and only the whole wait running out ends it.
func TestConnectionTroubleDoesNotForfeitTheHistory(t *testing.T) {
	defer func(n int, d, w time.Duration) { transferTries, transferRetry, transferWait = n, d, w }(transferTries, transferRetry, transferWait)
	transferTries, transferRetry = 3, time.Millisecond
	info, frames := phoneBackup(t)
	tries := 0
	conn := &fakeConn{pending: true}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		if tries++; tries <= 10 {
			return fmt.Errorf("the phone's message history is not here yet: %w", sig.ErrNotConnected)
		}
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.connect()
	if tries != 11 || conn.skipped {
		t.Errorf("tries %d, given up %v", tries, conn.skipped)
	}
	e.arc.writeStatus()
	if st, _ := ReadStatus(e.store.Root()); st.HistoryDone != "transferred" || st.HistoryFailed != "" || st.History != "" {
		t.Errorf("status: %+v", st)
	}
	if !strings.Contains(e.file(), "from last year") {
		t.Error("the history did not come in")
	}
	for _, left := range []string{"transfer-since", "transfer-failures"} {
		if _, err := os.Stat(e.store.MetaPath(left)); err == nil {
			t.Errorf("%s was left behind", left)
		}
	}

	// The wait is counted from the first asking, across restarts, and only
	// its running out ends the waiting.
	transferWait = time.Hour
	conn2 := &fakeConn{pending: true}
	var asked atomic.Int32
	conn2.transfer = func(func([]byte, func() ([]byte, error)) error) error {
		asked.Add(1)
		return errors.New("websocket closed")
	}
	root := filepath.Join(t.TempDir(), "+15550100")
	e2 := newEnv(t, root, conn2)
	e2.handle(&sig.Connection{State: sig.Connected})
	for i := 0; asked.Load() < 5; i++ {
		if i > 500 {
			t.Fatal("the transfer was not asked for again")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if conn2.skipped || e2.arc.Ready() {
		t.Fatal("a dropped connection gave the history up")
	}
	e2.close()
	// A restart, long after: the first asking is remembered.
	os.WriteFile(filepath.Join(root, ".sigcli", "transfer-since"), []byte(fmt.Sprintln(time.Now().Add(-2*time.Hour).Unix())), 0o600)
	conn2.pending, conn2.skipped = true, false
	e3 := newEnv(t, root, conn2)
	e3.connect()
	e3.arc.writeStatus()
	if st, _ := ReadStatus(root); !conn2.skipped || !strings.Contains(st.HistoryFailed, "did not deliver it within") || st.HistoryDone != "given up" {
		t.Errorf("after the wait ran out: given up %v, %+v", conn2.skipped, st)
	}
}

// A message the account sent from another device is handed over once, so
// it is never refused: not when the spool is full either.
func TestOwnMessagesAreKeptWhenTheSpoolIsFull(t *testing.T) {
	old := maxSpool
	t.Cleanup(func() { maxSpool = old })
	oldTick := foldTick
	foldTick = time.Hour
	t.Cleanup(func() { foldTick = oldTick })
	release := make(chan struct{})
	info, frames := phoneBackup(t)
	conn := &fakeConn{pending: true}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	e.arc.mu.Lock()
	maxSpool = 0 // full
	e.arc.mu.Unlock()
	if err := e.arc.Handle(in(sam, direct(sam), t0+80, "theirs")); err == nil {
		t.Error("another's message was acknowledged though it could not be kept")
	}
	timed := in(ada, direct(sam), t0+82, "my own, timed")
	timed.ExpireTimer = 60
	e.handle(in(ada, direct(sam), t0+81, "my own, while the spool was full"))
	e.handle(timed)
	for _, h := range e.arc.held {
		if h.Body == "my own, timed" {
			t.Error("the timed text is held")
		}
	}
	e.arc.mu.Lock()
	maxSpool = old
	e.arc.mu.Unlock()
	close(release)
	e.connect()
	e.arc.retry()
	if file := e.file(); !strings.Contains(file, "my own, while the spool was full") || strings.Contains(file, "timed") {
		t.Errorf("the account's own message was lost: %s", file)
	}
}

// Once the account has left a group (or Signal otherwise answers no), what
// the file remembers of the group's administrators proves nothing: only
// when Signal cannot be reached at all does the snapshot decide. And the
// answer is asked for afresh each time.
func TestALeftGroupsOldAdminsDeleteNothing(t *testing.T) {
	conn := &fakeConn{admins: []string{sam}}
	e := newEnv(t, "", conn)
	e.connect()
	e.handle(in(noor, crew(), t0+1, "noor in the crew"))
	e.handle(in(noor, crew(), t0+2, "noor again"))
	admin := func(sent uint64) {
		del := in(sam, crew(), t0+100+sent, "")
		del.AdminDelete = &sig.Target{AuthorACI: noor, Sent: sent}
		e.handle(del)
	}
	conn.freshErr = errors.New("403: not a member of this group")
	asked := conn.fresh
	admin(t0 + 1)
	if !strings.Contains(e.file(), "noor in the crew") {
		t.Error("a delete was carried out on the word of a snapshot Signal no longer vouches for")
	}
	if conn.fresh != asked+1 {
		t.Errorf("Signal was asked afresh %d times", conn.fresh-asked)
	}
	conn.freshErr = fmt.Errorf("%w: no route to host", sig.ErrUnreachable)
	admin(t0 + 1)
	conn.freshErr = nil
	admin(t0 + 2)
	if file := e.file(); strings.Contains(file, "noor in the crew") || strings.Contains(file, "noor again") || conn.fresh != asked+3 {
		t.Errorf("unreachable (the snapshot decides) or reachable: %s", file)
	}
}

// An edit that arrives while the message it edits still waits for a
// failing disk is not applied to a file that lacks the message: it waits
// behind it.
func TestAnEditWaitsForTheMessageItEdits(t *testing.T) {
	oldTick := foldTick
	foldTick = time.Hour // the background retry stays out of it
	t.Cleanup(func() { foldTick = oldTick })
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "hello"))
	full := &fs.PathError{Op: "write", Path: "main.jsonl", Err: syscall.ENOSPC}
	e.arc.mu.Lock()
	e.arc.failApply = func(sig.Event) error { return full }
	e.arc.mu.Unlock()
	e.handle(in(ada, direct(sam), t0+2, "my own, first wording"))
	// The disk still fails when the edit comes, from the phone too.
	edit := in(ada, direct(sam), t0+3, "my own, second wording")
	edit.EditTarget = t0 + 2
	e.handle(edit)
	// Someone else's change to it is left with Signal, to come again.
	react := in(sam, direct(sam), t0+4, "")
	react.Reaction = &sig.Reaction{Emoji: "👍", Target: sig.Target{AuthorACI: ada, Sent: t0 + 2}}
	if err := e.arc.Handle(react); err == nil {
		t.Error("a reaction to a message not yet saved was acknowledged")
	}
	e.arc.mu.Lock()
	e.arc.failApply = nil
	e.arc.mu.Unlock()
	// The disk works again, and the next event finds everything in order.
	e.handle(react)
	file := e.file()
	if !strings.Contains(file, `"body":"my own, second wording"`) || !strings.Contains(file, `"revisions":[{`) || !strings.Contains(file, "first wording") || !strings.Contains(file, "👍") {
		t.Errorf("the edit, or the reaction, was lost: %s", file)
	}
	if _, err := os.Stat(e.arc.retryPath()); err == nil {
		t.Error("the retry file was left behind")
	}
}

// Nothing a sender made disappear is ever written to disk before the
// exporter, by any path: the spool (a history transfer is awaited), the
// retry file (the disk failed), the change queue, the file itself, the
// bookkeeping, or a log line. Every shape a timed or a view-once message
// can have goes down every path, and every byte under the folder and every
// log line is searched for what it carried. A new way of keeping an event
// has to pass through here.
func TestNothingTheSenderMadeDisappearReachesTheDisk(t *testing.T) {
	const secret = "ZZSECRET"
	oldTick := foldTick
	foldTick = time.Hour
	t.Cleanup(func() { foldTick = oldTick })
	var logMu sync.Mutex
	var logs []string
	logHook = func(l string) { logMu.Lock(); logs = append(logs, l); logMu.Unlock() }
	t.Cleanup(func() { logHook = nil })

	att := func(name string) sig.Attachment {
		a := attachment(secret+"cdn"+name, secret+name+".jpg", "image/jpeg", 9)
		a.Caption, a.BlurHash = secret+"caption", secret+"blur"
		a.Key = bytes.Repeat([]byte(secret), 8)
		return a
	}
	// shapes are the forms a message's content can take.
	shapes := map[string]func(m *sig.Message){
		"text":       func(m *sig.Message) {},
		"attachment": func(m *sig.Message) { m.Attachments = []sig.Attachment{att("a")} },
		"quote": func(m *sig.Message) {
			m.Quote = &sig.Quote{Target: sig.Target{AuthorACI: sam, Sent: t0 + 1}, Text: secret + "quote", Attachments: []sig.QuotedAttachment{{FileName: secret + "q.jpg"}}}
		},
		"preview": func(m *sig.Message) {
			m.Previews = []sig.Preview{{URL: "https://" + secret + ".example", Title: secret + "title", Description: secret + "desc"}}
		},
		"sticker": func(m *sig.Message) {
			d := att("s")
			m.Body, m.Sticker = "", &sig.Sticker{PackID: []byte(secret), PackKey: []byte(secret), Emoji: secret + "emoji", Data: &d}
		},
		"contact": func(m *sig.Message) {
			m.Body, m.Contacts = "", []sig.SharedContact{{Given: secret + "given", Phones: []sig.ContactValue{{Value: secret + "phone"}}}}
		},
		"poll": func(m *sig.Message) {
			m.Body, m.Poll = "", &sig.Poll{Question: secret + "question", Options: []string{secret + "option"}}
		},
		"payment": func(m *sig.Message) { m.Body, m.Payment, m.PaymentNote = "", true, secret+"note" },
		"edit":    func(m *sig.Message) { m.EditTarget = t0 + 1 },
		"timer":   func(m *sig.Message) { m.TimerChange = true }, // with a body that should not be there
		"end":     func(m *sig.Message) { m.EndSession = true },
		"long":    func(m *sig.Message) { a := att("l"); a.ContentType = longTextType; m.Attachments = []sig.Attachment{a} },
		"groupchange": func(m *sig.Message) {
			title := "a new name" // a group's name is not a message
			m.Chat, m.GroupChange = crew(), &sig.GroupChange{UpdaterACI: m.SenderACI, Title: &title}
		},
		"group": func(m *sig.Message) { m.Chat = crew() },
	}
	var events []sig.Event
	n := uint64(100)
	for _, kind := range []string{"timed", "view-once"} {
		for name, shape := range shapes {
			for _, from := range []string{sam, ada} {
				n++
				m := in(from, direct(sam), t0+n, secret+"body")
				m.Ranges = []sig.Range{{Start: 0, Length: 3, Style: "bold"}}
				if kind == "timed" {
					m.ExpireTimer, m.ExpireTimerVersion = 3600, 2
				} else {
					if name == "edit" || name == "timer" || name == "groupchange" || name == "end" {
						continue // a view-once message is media, once: these are not forms of it
					}
					m.ViewOnce = true
					m.Attachments = []sig.Attachment{att("v")}
				}
				shape(m)
				events = append(events, m)
			}
		}
	}

	search := func(e *env, where string) {
		t.Helper()
		filepath.WalkDir(e.store.Root(), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.Contains(filepath.Base(path), secret) {
				t.Errorf("%s: a file is named %s", where, path)
			}
			data, _ := os.ReadFile(path)
			if i := bytes.Index(data, []byte(secret)); i >= 0 {
				t.Errorf("%s: %s holds %q", where, path, data[max(0, i-80):min(len(data), i+80)])
			}
			return nil
		})
		logMu.Lock()
		defer logMu.Unlock()
		for _, l := range logs {
			if strings.Contains(l, secret) {
				t.Errorf("%s: logged %q", where, l)
			}
		}
	}
	files := map[string][]byte{}
	for _, name := range []string{"a", "s", "l", "v"} {
		files[secret+"cdn"+name] = []byte(secret + "file")
	}

	// 1. The account's file exists: handled as they come.
	e := newEnv(t, "", &fakeConn{files: files})
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "an ordinary message, from before the timer"))
	for _, ev := range events {
		e.handle(ev)
		search(e, "handled")
	}
	e.fetch()
	e.file() // folded
	search(e, "handled, fetched and folded")
	if n := len(e.conn.downloads); n != 0 {
		t.Errorf("%d files were fetched: %v", n, e.conn.downloads)
	}

	// 2. A history transfer is awaited: everything goes to the spool, and
	// is applied when the history has come.
	release := make(chan struct{})
	info, frames := phoneBackup(t)
	conn := &fakeConn{pending: true, files: files}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release
		return feed(info, frames)(fn)
	}
	e = newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	for _, ev := range events {
		e.handle(ev)
	}
	search(e, "spooled")
	if st, err := os.Stat(e.arc.spoolPath()); err != nil || st.Size() == 0 {
		t.Fatal("nothing was spooled: the path was not walked")
	}
	close(release)
	e.connect()
	e.fetch()
	e.file()
	search(e, "spooled and replayed")

	// 3. The disk fails: the account's own go to the retry file, or are
	// held in memory when not even that can be written.
	for _, heldToo := range []bool{false, true} {
		e = newEnv(t, "", &fakeConn{files: files})
		e.connect()
		e.handle(in(sam, direct(sam), t0+1, "an ordinary message, from before the timer"))
		full := &fs.PathError{Op: "write", Path: "main.jsonl", Err: syscall.ENOSPC}
		oldSpool := maxSpool
		e.arc.mu.Lock()
		e.arc.failApply = func(sig.Event) error { return full }
		if heldToo {
			maxSpool = 0
		}
		e.arc.mu.Unlock()
		for _, ev := range events {
			_ = e.arc.Handle(ev)
		}
		search(e, "kept for retry")
		for _, h := range e.arc.held {
			if strings.Contains(fmt.Sprintf("%+v", *h), secret) {
				t.Errorf("held in memory beyond its handling: %+v", *h)
			}
		}
		if heldToo == (countLines(e.arc.retryPath()) > 0) || (heldToo && len(e.arc.held) == 0) {
			t.Fatalf("heldToo=%v: the path was not walked (retry file %d, held %d)", heldToo, countLines(e.arc.retryPath()), len(e.arc.held))
		}
		e.arc.mu.Lock()
		e.arc.failApply, maxSpool = nil, oldSpool
		e.arc.mu.Unlock()
		e.arc.retry()
		e.fetch()
		e.file()
		search(e, "retried")
	}
}

// A link made again starts as a first one: what the old session knew of a
// chat's timer is forgotten, and a transferred history's chat frames are
// taken over the file's (the phone is the authority at link time).
func TestLinkingAgainTakesThePhonesTimersAndForgetsOldKnowledge(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+4, "yesterday's")) // no timer: known, off
	e.handle(in(ada, direct(noor), t0+5, "to noor, whom the phone's history will not carry"))
	if s, _, known := e.arc.ChatTimer(direct(sam)); !known || s != 0 {
		t.Fatalf("before: %d %v", s, known)
	}
	root := e.store.Root()
	e.close()
	for _, stale := range []string{"transfer-since", "transfer-failures", "spool.jsonl", "retry.jsonl"} {
		os.WriteFile(filepath.Join(root, ".sigcli", stale), []byte("1\n"), 0o600)
	}
	if err := ResetSession(root); err != nil { // a new session is adopted
		t.Fatal(err)
	}
	for _, gone := range []string{"transfer-since", "transfer-failures", "spool.jsonl", "retry.jsonl", "status.json"} {
		if _, err := os.Stat(filepath.Join(root, ".sigcli", gone)); err == nil {
			t.Errorf("%s outlived its session", gone)
		}
	}
	// Linked again without a transfer: the timer has to be seen again.
	e2 := newEnv(t, root, nil)
	if _, _, known := e2.arc.ChatTimer(direct(sam)); known {
		t.Error("what an earlier session saw of the timer is still taken for known")
	}
	if e2.arc.Unread() != 1 {
		t.Errorf("the account's read state was lost with the session: %d", e2.arc.Unread())
	}
	e2.close()

	// Linked again with a transfer: meanwhile, on the phone, the chat's
	// timer was turned on, the chat muted, and Sam renamed.
	info, frames := phoneBackup(t)
	for i, raw := range frames {
		f := &backuppb.Frame{}
		if err := proto.Unmarshal(raw, f); err != nil {
			t.Fatal(err)
		}
		if c := f.GetChat(); c != nil {
			c.ExpirationTimerMs, c.ExpireTimerVersion, c.MuteUntilMs = new(uint64(3600_000)), 4, new(uint64(time.Now().Add(time.Hour).UnixMilli()))
		} else if c := f.GetRecipient().GetContact(); c != nil {
			c.SystemGivenName = "Skipper"
		} else {
			continue
		}
		frames[i], _ = proto.Marshal(f)
	}
	e3 := newEnv(t, root, &fakeConn{pending: true, transfer: feed(info, frames)})
	e3.connect()
	if s, v, known := e3.arc.ChatTimer(direct(sam)); !known || s != 3600 || v != 4 {
		t.Errorf("after the transfer: %d %d %v, want the phone's 3600 4 true", s, v, known)
	}
	// A chat the file has from before, which the phone did not send: the
	// history says nothing of its timer.
	if _, _, known := e3.arc.ChatTimer(direct(noor)); known {
		t.Error("a chat the transferred history did not carry has a known timer")
	}
	file := e3.file()
	if !strings.Contains(file, `"expirationTimerMs":"3600000"`) || !strings.Contains(file, `"systemGivenName":"Skipper"`) || strings.Count(file, "yesterday's") != 1 {
		t.Errorf("the phone's chat and names were not taken: %s", file)
	}
	if e3.arc.Unread() != 0 {
		t.Errorf("a chat the phone has muted counts as unread: %d", e3.arc.Unread())
	}
}
