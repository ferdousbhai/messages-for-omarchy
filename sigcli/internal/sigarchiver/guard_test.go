package sigarchiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// Regression tests for what a review found: who may change which message,
// what never reaches the disk, and what must not stop the saving.

func filesLeft(root string) []string {
	var left []string
	filepath.Walk(filepath.Join(root, "files"), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			left = append(left, p)
		}
		return nil
	})
	return left
}

// Deleting someone else's message is for an administrator of the group
// the message is in, sent in that group: nobody else's claim is carried out.
func TestOnlyAGroupAdminDeletesAnothersMessage(t *testing.T) {
	conn := &fakeConn{files: map[string][]byte{"p1": []byte("noor's photo")}}
	e := newEnv(t, "", conn)
	e.connect()
	m := in(noor, direct(noor), t0+1, "noor's private note to ada")
	m.Attachments = []sig.Attachment{attachment("p1", "x.jpg", "image/jpeg", 12)}
	e.handle(m)
	e.handle(in(ada, direct(noor), t0+2, "ada's own answer to noor"))
	e.handle(in(noor, crew(), t0+3, "noor in the crew"))
	e.handle(in(sam, crew(), t0+4, "sam in the crew"))
	e.fetch()
	before := e.file()
	admin := func(from string, chat sig.Chat, target sig.Target) {
		del := in(from, chat, t0+100+target.Sent, "")
		del.AdminDelete = &target
		e.handle(del)
	}
	// Sam, from his own one-to-one chat: a third party to all of them.
	admin(sam, direct(sam), sig.Target{AuthorACI: noor, Sent: t0 + 1})
	admin(sam, direct(sam), sig.Target{AuthorACI: ada, Sent: t0 + 2})
	admin(sam, direct(sam), sig.Target{AuthorACI: noor, Sent: t0 + 3})
	// Sam in the group, where he is no administrator.
	admin(sam, crew(), sig.Target{AuthorACI: noor, Sent: t0 + 3})
	// Sam in the group, naming a message of another chat.
	conn.admins = []string{sam}
	admin(sam, crew(), sig.Target{AuthorACI: noor, Sent: t0 + 1})
	if got := e.file(); got != before || len(filesLeft(e.store.Root())) != 1 {
		t.Fatalf("a delete without the right to it was carried out:\n%s", got)
	}
	// An administrator of the group, in the group: carried out.
	admin(sam, crew(), sig.Target{AuthorACI: noor, Sent: t0 + 3})
	if got := e.file(); !strings.Contains(got, `"adminDeletedMessage":{"adminId":"4"}`) || strings.Contains(got, "noor in the crew") || !strings.Contains(got, "private note") {
		t.Errorf("an administrator's delete: %s", got)
	}
	// Signal's servers cannot be asked: what the file has of the group
	// decides. It says Sam is an administrator now, and Noor is not.
	conn.freshErr = fmt.Errorf("%w: offline", sig.ErrUnreachable)
	admin(noor, crew(), sig.Target{AuthorACI: sam, Sent: t0 + 4})
	if !strings.Contains(e.file(), "sam in the crew") {
		t.Error("someone the group's snapshot does not show as administrator deleted a message")
	}
	// The account itself, from its phone, is an administrator.
	admin(ada, crew(), sig.Target{AuthorACI: sam, Sent: t0 + 4})
	if got := e.file(); strings.Contains(got, "sam in the crew") || !strings.Contains(got, `"adminDeletedMessage":{"adminId":"1"}`) {
		t.Errorf("the account's own administrator delete: %s", got)
	}
}

// A reaction, a delete, an edit, a vote or a poll's end counts only in the
// chat its message is in, and a delete or edit only for the sender's own.
func TestChangesCountOnlyInTheirOwnChat(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(noor, direct(noor), t0+1, "hello from noor"))
	e.handle(in(sam, crew(), t0+2, "sam in the crew"))
	poll := in(noor, direct(noor), t0+3, "")
	poll.Poll = &sig.Poll{Question: "Which day?", Options: []string{"Sat", "Sun"}}
	e.handle(poll)
	before := e.file()

	r := in(sam, direct(sam), t0+10, "")
	r.Reaction = &sig.Reaction{Emoji: "X", Target: sig.Target{AuthorACI: noor, Sent: t0 + 1}}
	e.handle(r)
	v := in(sam, direct(sam), t0+11, "")
	v.PollVote = &sig.PollVote{Target: sig.Target{AuthorACI: noor, Sent: t0 + 3}, Options: []uint32{0}}
	e.handle(v)
	// Sam's own message of the group, named from his one-to-one chat.
	del := in(sam, direct(sam), t0+12, "")
	del.DeleteTarget = t0 + 2
	e.handle(del)
	ed := in(sam, direct(sam), t0+13, "rewritten from elsewhere")
	ed.EditTarget = t0 + 2
	e.handle(ed)
	end := in(noor, crew(), t0+14, "")
	end.PollEnd = t0 + 3
	e.handle(end)
	// Someone who has no message at all "deleting their own".
	del = in("0a1b2c3d-0000-4000-8000-0000000000ff", direct(noor), t0+15, "")
	del.DeleteTarget = t0 + 1
	e.handle(del)
	if got := e.file(); got != before {
		t.Errorf("a change from another chat was applied:\n%s\nbefore:\n%s", got, before)
	}
	if n := len(e.store.Recipients()); n != 4 { // self, noor, sam, the crew: nobody was added for nothing
		t.Errorf("recipients: %d", n)
	}
	// In the right chat each of them works.
	r.Chat = direct(noor)
	r.SenderACI = noor
	e.handle(r)
	del = in(sam, crew(), t0+16, "")
	del.DeleteTarget = t0 + 2
	e.handle(del)
	end.Chat = direct(noor)
	e.handle(end)
	if got := e.file(); !strings.Contains(got, `"reactions":[{"emoji":"X","authorId":"2"`) || strings.Contains(got, "sam in the crew") || !strings.Contains(got, `"hasEnded":true`) {
		t.Errorf("the same changes in their own chats: %s", got)
	}
}

// Someone who never wrote before reacts to, or votes on, an older message:
// their recipient line must come before the line that now names them.
func TestAFirstTimeReactorKeepsTheFileValid(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, crew(), t0+1, "sam in the crew"))
	poll := in(sam, crew(), t0+2, "")
	poll.Poll = &sig.Poll{Question: "Which day?", Options: []string{"Sat", "Sun"}}
	e.handle(poll)
	r := in(noor, crew(), t0+10, "")
	r.Reaction = &sig.Reaction{Emoji: "🌊", Target: sig.Target{AuthorACI: sam, Sent: t0 + 1}}
	e.handle(r)
	file := e.file() // checked by libsignal's validator
	if !strings.Contains(file, `"reactions":[{"emoji":"🌊","authorId":"4"`) || strings.Index(file, `"profileGivenName":"Noor"`) > strings.Index(file, "sam in the crew") {
		t.Errorf("the reactor's line is not ahead of the message:\n%s", file)
	}
	third := "0a1b2c3d-0000-4000-8000-0000000000dd"
	v := in(third, crew(), t0+11, "")
	v.PollVote = &sig.PollVote{Target: sig.Target{AuthorACI: sam, Sent: t0 + 2}, Options: []uint32{1}}
	e.handle(v)
	if file = e.file(); !strings.Contains(file, `"votes":[{"voterId":"5","voteCount":1}]`) {
		t.Errorf("the vote: %s", file)
	}
	// And the file is still the same after a restart.
	root := e.store.Root()
	e.close()
	if e2 := newEnv(t, root, nil); e2.file() != file {
		t.Error("the file changed on reopening")
	}
}

// What the sender made disappear is never on disk, not even for the while
// a history transfer is awaited.
func TestTheSpoolNeverHoldsWhatDisappears(t *testing.T) {
	release := make(chan struct{})
	info, frames := phoneBackup(t)
	conn := &fakeConn{pending: true, files: map[string][]byte{"once": []byte("seen once"), "secret": []byte("s")}}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	gone := in(sam, direct(sam), t0+60, "burn after reading")
	gone.ExpireTimer, gone.ExpireTimerVersion = 30, 2
	gone.Attachments = []sig.Attachment{attachment("secret", "s.jpg", "image/jpeg", 1)}
	gone.Quote = &sig.Quote{Target: sig.Target{AuthorACI: sam, Sent: t0 + 4}, Text: "quoted secret"}
	e.handle(gone)
	react := in(sam, direct(sam), t0+61, "")
	react.ExpireTimer = 30
	react.Reaction = &sig.Reaction{Emoji: "🔥", Target: sig.Target{AuthorACI: sam, Sent: t0 + 4}}
	e.handle(react)
	once := in(sam, direct(sam), t0+62, "a caption")
	once.ViewOnce = true
	once.Attachments = []sig.Attachment{attachment("once", "o.jpg", "image/jpeg", 9)}
	e.handle(once)
	e.handle(in(sam, direct(sam), t0+63, "an ordinary one"))
	spool, err := os.ReadFile(e.arc.spoolPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{"burn after reading", "quoted secret", "secret", `"once"`, "o.jpg", "a caption", attachment("once", "", "", 0).CDNKey + `","CDNNumber`} {
		if bytes.Contains(spool, []byte(never)) {
			t.Errorf("the spool holds %q:\n%s", never, spool)
		}
	}
	if !bytes.Contains(spool, []byte("an ordinary one")) || bytes.Count(spool, []byte("\n")) != 4 {
		t.Errorf("the spool: %s", spool)
	}
	close(release)
	e.connect()
	e.fetch()
	file := e.file()
	if strings.Contains(file, "burn after reading") || !strings.Contains(file, "🔥") || len(conn.downloads) != 1 || conn.downloads[0] != "newphoto" {
		t.Errorf("after the replay: downloads %v\n%s", conn.downloads, file)
	}
	if !strings.Contains(file, `"dateSent":"1764300000062"`) || !strings.Contains(file, `"viewOnceMessage":{}`) || !strings.Contains(file, "an ordinary one") {
		t.Errorf("what should have been kept: %s", file)
	}
	// Of the timed message only what it says of its chat was kept: the
	// timer, and that something unread arrived.
	if c, _ := e.store.ChatOf(40); c.GetExpirationTimerMs() != 30_000 || e.arc.Unread() != 1 {
		t.Errorf("chat %v, unread %d", c, e.arc.Unread())
	}
	if _, err := os.Stat(e.arc.spoolPath()); err == nil {
		t.Error("the spool was left behind")
	}
}

// An edit that carries a timer, or arrives in a chat whose messages
// disappear, is disappearing content, whatever it edits.
func TestATimedEditIsNotStored(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	e.handle(in(sam, direct(sam), t0+1, "sent before the timer"))
	ed := in(sam, direct(sam), t0+2, "the edit, timed")
	ed.EditTarget, ed.ExpireTimer, ed.ExpireTimerVersion = t0+1, 60, 2
	e.handle(ed)
	// The chat's timer is on (a message said so); an edit without one of its own.
	timed := in(sam, direct(sam), t0+3, "timed")
	timed.ExpireTimer, timed.ExpireTimerVersion = 60, 2
	e.handle(timed)
	ed = in(sam, direct(sam), t0+4, "the edit, in a timed chat")
	ed.EditTarget = t0 + 1
	e.handle(ed)
	if file := e.file(); strings.Contains(file, "the edit") || strings.Contains(file, "revisions") || !strings.Contains(file, "sent before the timer") {
		t.Errorf("a timed edit was stored: %s", file)
	}
}

// A message deleted while its attachment is on the way leaves no file.
func TestADeleteDuringTheDownloadLeavesNoFile(t *testing.T) {
	for _, forMe := range []bool{false, true} {
		conn := &fakeConn{files: map[string][]byte{"p1": []byte("a private photograph")}}
		e := newEnv(t, "", conn)
		e.connect()
		e.arc.fetching.Lock() // the background fetch stays out of the way
		m := in(sam, direct(sam), t0+1, "")
		m.Attachments = []sig.Attachment{attachment("p1", "x.jpg", "image/jpeg", 20)}
		conn.onDownload = func() {
			if forMe {
				e.handle(&sig.DeleteForMe{Messages: []sig.ChatTarget{{Chat: direct(sam), Target: sig.Target{AuthorACI: sam, Sent: t0 + 1}}}})
				return
			}
			del := in(sam, direct(sam), t0+10, "")
			del.DeleteTarget = t0 + 1
			e.handle(del)
		}
		e.handle(m)
		e.arc.fetching.Unlock()
		e.fetch()
		file := e.file()
		if left := filesLeft(e.store.Root()); len(left) != 0 || len(conn.downloads) != 1 || strings.Contains(file, "plaintextHash") {
			t.Errorf("forMe=%v: files left %v, downloads %v\n%s", forMe, left, conn.downloads, file)
		}
		if forMe == strings.Contains(file, "remoteDeletedMessage") {
			t.Errorf("forMe=%v: %s", forMe, file)
		}
	}
}

// The size a sender declares is only a claim.
func TestTheSizeLimitIsOnWhatWasFetched(t *testing.T) {
	conn := &fakeConn{files: map[string][]byte{"big": bytes.Repeat([]byte("x"), 100)}}
	e := newEnv(t, "", conn)
	e.arc.opts.MaxFileBytes = 50
	e.connect()
	m := in(sam, direct(sam), t0+1, "")
	m.Attachments = []sig.Attachment{attachment("big", "x.bin", "application/octet-stream", 10)} // says 10 bytes
	e.handle(m)
	e.fetch()
	if left := filesLeft(e.store.Root()); len(left) != 0 || e.arc.PendingMedia() != 0 || len(conn.downloads) != 1 {
		t.Errorf("files %v, pending %d, downloads %v", left, e.arc.PendingMedia(), conn.downloads)
	}
}

// One event that can never be applied does not hold up the rest.
func TestABadSpooledEventDoesNotWedgeTheAccount(t *testing.T) {
	release := make(chan struct{})
	info, frames := phoneBackup(t)
	conn := &fakeConn{pending: true}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		<-release
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	// What signalmeow hands over for a message the account sent to someone
	// it knows by number only: no ACI to file it under.
	e.handle(in(ada, sig.Chat{ACI: "pni:0a1b2c3d-0000-4000-8000-0000000000bb"}, t0+70, "to someone known by number only"))
	e.handle(in(sam, direct(sam), t0+71, "a perfectly good message"))
	close(release)
	e.connect()
	if file := e.file(); !strings.Contains(file, "a perfectly good message") {
		t.Errorf("the good message was not saved: %s", file)
	}
	if _, err := os.Stat(e.arc.spoolPath()); err == nil {
		t.Error("the spool was left behind")
	}
	// The spool has a limit; past it an event is refused, not acknowledged.
	defer func(n int64) { maxSpool = n }(maxSpool)
	maxSpool = 2000
	full := filepath.Join(t.TempDir(), "spool.jsonl")
	taken := 0
	for ; taken < 100 && appendSpool(full, in(sam, direct(sam), t0+72, "x")) == nil; taken++ {
	}
	if st, _ := os.Stat(full); taken == 0 || taken == 100 || st.Size() > maxSpool {
		t.Errorf("a spool limited to %d bytes took %d events, %d bytes", maxSpool, taken, st.Size())
	}
}

// A disk that fails while the transferred history is read or saved says
// nothing of the history: it is not counted toward giving the history up,
// and the history is taken once the disk is back.
func TestADiskFailureDoesNotGiveTheTransferUp(t *testing.T) {
	defer func(n int, d time.Duration) { transferTries, transferRetry = n, d }(transferTries, transferRetry)
	transferTries, transferRetry = 3, time.Millisecond
	info, frames := phoneBackup(t)
	tries := 0
	conn := &fakeConn{pending: true}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		if tries++; tries <= 8 { // each way more often than a bad archive is tried
			if tries%2 == 0 { // as the archive's own reading meets it, and as saving its frames does
				return fmt.Errorf("%w: %w", sig.ErrBadArchive, &os.PathError{Op: "read", Path: "transfer-archive", Err: syscall.EIO})
			}
			return fn(info, func() ([]byte, error) {
				return nil, &os.PathError{Op: "write", Path: "main.jsonl", Err: syscall.ENOSPC}
			})
		}
		return feed(info, frames)(fn)
	}
	e := newEnv(t, "", conn)
	e.connect()
	if tries != 9 || conn.skipped {
		t.Errorf("tries %d, given up %v", tries, conn.skipped)
	}
	e.arc.writeStatus()
	if st, _ := ReadStatus(e.store.Root()); st.HistoryFailed != "" || st.HistoryDone != "transferred" {
		t.Errorf("status: %+v", st)
	}
}

// A history whose frames cannot be saved cannot be the next time either:
// it is given up after a few tries, as one that cannot be opened is.
func TestAHistoryThatCannotBeSavedIsGivenUp(t *testing.T) {
	defer func(n int, d time.Duration) { transferTries, transferRetry = n, d }(transferTries, transferRetry)
	transferTries, transferRetry = 3, time.Millisecond
	tries := 0
	conn := &fakeConn{pending: true}
	conn.transfer = func(fn func([]byte, func() ([]byte, error)) error) error {
		if tries++; tries > 10 {
			return sig.ErrNoTransfer // not given up: end the test
		}
		return fn([]byte{0xff}, func() ([]byte, error) { return nil, io.EOF })
	}
	e := newEnv(t, "", conn)
	e.connect()
	if tries != 3 || !conn.skipped {
		t.Errorf("tries %d, given up %v", tries, conn.skipped)
	}
}

// A history transfer that keeps failing is given up after a few tries,
// said, and saving starts without it.
func TestAFailingTransferIsGivenUp(t *testing.T) {
	defer func(n int, d time.Duration) { transferTries, transferRetry = n, d }(transferTries, transferRetry)
	transferTries, transferRetry = 3, time.Millisecond
	tries := 0
	conn := &fakeConn{pending: true}
	conn.transfer = func(func([]byte, func() ([]byte, error)) error) error {
		tries++
		return fmt.Errorf("%w: the history archive is of version 2, which this sigcli does not read", sig.ErrBadArchive)
	}
	e := newEnv(t, "", conn)
	e.handle(&sig.Connection{State: sig.Connected})
	e.handle(in(sam, direct(sam), t0+1, "arrived meanwhile"))
	e.connect()
	if tries != 3 || !conn.skipped || conn.pending {
		t.Errorf("tries %d, given up %v", tries, conn.skipped)
	}
	if file := e.file(); !strings.Contains(file, "arrived meanwhile") || !strings.Contains(file, `"currentAppVersion":"sigcli test"`) {
		t.Errorf("saving did not start from an empty export: %s", file)
	}
	e.arc.writeStatus()
	st, _ := ReadStatus(e.store.Root())
	if !strings.Contains(st.HistoryFailed, "history was not transferred") || !strings.Contains(st.HistoryFailed, "version 2") || !strings.Contains(st.HistoryFailed, "link again and choose Transfer") {
		t.Errorf("status: %+v", st)
	}
	// It stays said after a restart.
	root := e.store.Root()
	e.close()
	e2 := newEnv(t, root, &fakeConn{})
	e2.arc.writeStatus()
	if st, _ := ReadStatus(root); st.HistoryFailed == "" || !e2.arc.Ready() {
		t.Errorf("after a restart: %+v", st)
	}
}

// Someone the transferred history knows by number only, then a message
// from their ACI: the same recipient, not a second one with the same number.
func TestAPersonKnownByNumberIsNotAddedTwice(t *testing.T) {
	info, _ := proto.Marshal(&backuppb.BackupInfo{Version: 1, BackupTimeMs: t0, MediaRootBackupKey: bytes.Repeat([]byte{9}, 32)})
	sk := sigexport.Skeleton(bytes.Repeat([]byte{1}, 32), "Ada", "")
	n, n2 := uint64(15550101), uint64(15550102)
	pni := uuid.MustParse("0a1b2c3d-0000-4000-8000-0000000000bb")
	noorID := uuid.MustParse(noor)
	registered := &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}}
	list := []*backuppb.Frame{sk[0], sk[1],
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 40, Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{Pni: pni[:], E164: &n, Registration: registered}}}}},
		{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 70, RecipientId: 40}}},
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 41, Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{Aci: noorID[:], E164: &n2, Registration: registered}}}}},
		sk[2],
	}
	var frames [][]byte
	for _, f := range list {
		b, _ := proto.Marshal(f)
		frames = append(frames, b)
	}
	third := "0a1b2c3d-0000-4000-8000-0000000000dd"
	conn := &fakeConn{pending: true, transfer: feed(info, frames), people: map[string]sig.Person{
		sam: {ACI: sam, PNI: pni.String(), Number: "+15550101", ProfileGiven: "Sam", Accepted: true},
		// A number the file has for someone else (it changed hands).
		third: {ACI: third, Number: "+15550102", ProfileGiven: "Tess", Accepted: true},
	}}
	e := newEnv(t, "", conn)
	e.connect()
	e.handle(in(sam, direct(sam), t0+5, "hello from my ACI"))
	file := e.file() // valid, says libsignal
	if len(e.store.Chats()) != 1 || len(e.store.Recipients()) != 3 {
		t.Errorf("recipients %d, chats %d\n%s", len(e.store.Recipients()), len(e.store.Chats()), file)
	}
	if !strings.Contains(file, `{"recipient":{"id":"40","contact":{"aci":"ChssPQAAQACAAAAAAAAACw==","pni":"ChssPQAAQACAAAAAAAAAuw==","e164":"15550101"`) ||
		!strings.Contains(file, `{"chatItem":{"chatId":"70","authorId":"40","dateSent":"1764300000005"`) {
		t.Errorf("the recipient was not taken up in place: %s", file)
	}
	e.handle(in(third, direct(third), t0+6, "new owner of an old number"))
	e.handle(&sig.Contacts{People: []sig.Person{conn.people[third]}})
	if file = e.file(); strings.Count(file, `"e164":"15550102"`) != 1 || !strings.Contains(file, "Tess") {
		t.Errorf("a number in the file twice, or the message lost: %s", file)
	}
}

// A message the account sent from another device is handed over once:
// when the disk refuses it, it is kept and saved when the disk allows.
func TestOwnMessagesSurviveAFailingDisk(t *testing.T) {
	// Retries are made by hand here: the background's are kept away (set
	// before any archiver starts, put back after the last has stopped).
	oldTick, oldSpool := foldTick, maxSpool
	foldTick = time.Hour
	t.Cleanup(func() { foldTick, maxSpool = oldTick, oldSpool })
	for _, spoolToo := range []bool{false, true} {
		e := newEnv(t, "", nil)
		e.connect()
		e.handle(in(sam, direct(sam), t0+1, "hello"))
		full := &fs.PathError{Op: "write", Path: "main.jsonl", Err: syscall.ENOSPC}
		e.arc.failApply = func(sig.Event) error { return full }
		if spoolToo {
			maxSpool = 0 // not even the retry spool can be written
		}
		mine := in(ada, direct(sam), t0+2, "my own, from the phone")
		timed := in(ada, direct(sam), t0+3, "my own, timed")
		timed.ExpireTimer, timed.ExpireTimerVersion = 60, 1
		e.handle(mine)  // acknowledged: Signal would not send it again
		e.handle(timed) // kept too, without its text
		// Someone else's message is refused instead: Signal delivers it again.
		if err := e.arc.Handle(in(sam, direct(sam), t0+4, "theirs")); !errors.Is(err, full) {
			t.Errorf("another's message on a full disk: %v", err)
		}
		if raw, _ := os.ReadFile(e.arc.retryPath()); bytes.Contains(raw, []byte("timed")) || bytes.Contains(raw, []byte("my own, from")) == spoolToo {
			t.Errorf("spoolToo=%v: retry spool: %s", spoolToo, raw)
		}
		for _, h := range e.arc.held {
			if h.Body == "my own, timed" {
				t.Error("timed text is held in memory beyond its handling")
			}
		}
		e.arc.retry() // the disk still fails
		maxSpool = oldSpool
		e.arc.failApply = nil
		e.arc.retry()
		file := e.file()
		if !strings.Contains(file, "my own, from the phone") || strings.Contains(file, "timed") || strings.Contains(file, "theirs") {
			t.Errorf("spoolToo=%v: %s", spoolToo, file)
		}
		if c, _ := e.store.ChatOf(2); c.GetExpirationTimerMs() != 60_000 {
			t.Errorf("the chat's timer was lost with the kept message: %v", c)
		}
		if _, err := os.Stat(e.arc.retryPath()); err == nil || len(e.arc.held) != 0 {
			t.Error("the retry spool was left behind")
		}
	}
}

// What to send into a one-to-one chat with is known only once Signal has
// shown that chat's timer.
func TestChatTimerIsKnownOnlyOnceSeen(t *testing.T) {
	e := newEnv(t, "", nil)
	e.connect()
	if _, _, known := e.arc.ChatTimer(direct(sam)); known {
		t.Error("the timer of a chat never seen is known")
	}
	// Sending there (if it were allowed) teaches nothing.
	if err := e.arc.RecordSent(direct(sam), sig.Outgoing{Text: "hi"}, sig.Sent{Timestamp: t0 + 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, known := e.arc.ChatTimer(direct(sam)); known {
		t.Error("sigcli's own message made the timer known")
	}
	m := in(sam, direct(sam), t0+2, "timed")
	m.ExpireTimer, m.ExpireTimerVersion = 3600, 4
	e.handle(m)
	if s, v, known := e.arc.ChatTimer(direct(sam)); !known || s != 3600 || v != 4 {
		t.Errorf("after a message in the chat: %d %d %v", s, v, known)
	}
	if _, _, known := e.arc.ChatTimer(crew()); known {
		t.Error("a group's timer is answered from the file")
	}
	// A transferred history brings every chat's timer.
	info, frames := phoneBackup(t)
	e2 := newEnv(t, "", &fakeConn{pending: true, transfer: feed(info, frames)})
	e2.connect()
	if _, _, known := e2.arc.ChatTimer(direct(sam)); !known {
		t.Error("a chat of the transferred history has no known timer")
	}
	_ = context.Background
}
