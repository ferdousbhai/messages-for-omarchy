package tgarchiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A download that waits keeps the path chosen for it across a restart, and
// the chat must go on knowing that the name is taken: another message with
// the same file name gets one of its own. (Every sticker is
// "sticker.webp".)
func TestQueuedPathIsNotGivenToAnotherMessageAfterARestart(t *testing.T) {
	old := retryAfter
	retryAfter = []time.Duration{300 * time.Millisecond, time.Hour, time.Hour}
	defer func() { retryAfter = old }()
	f := newFixture(t)
	a := text(sam, sam, 5, "")
	a.Media = document(7001, 4, "report.pdf", "application/pdf", tg.DocFile)
	f.handle(newMsg(a))
	stop := f.work()
	waitFor(t, "the first, failing try", func() bool {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.downloads) >= 1
	})
	waitFor(t, "its path to be kept", func() bool {
		data, _ := os.ReadFile(filepath.Join(f.root, ".tgcli", "pending-media.jsonl"))
		return strings.Contains(string(data), `"path":"files/report.pdf"`)
	})
	stop()
	f.restart()
	f.conn.mu.Lock()
	f.conn.files[7001], f.conn.files[7002] = []byte("AAAA"), []byte("BBBB")
	f.conn.mu.Unlock()
	b := text(sam, sam, 6, "")
	b.Media = document(7002, 4, "report.pdf", "application/pdf", tg.DocFile)
	f.handle(newMsg(b))
	stop = f.work()
	waitFor(t, "both files", func() bool { return f.a.PendingMedia() == 0 })
	stop()
	dir := f.chat(sam).Dir()
	pa, pb := f.message(sam, 5).File.Path, f.message(sam, 6).File.Path
	da, _ := os.ReadFile(filepath.Join(dir, pa))
	db, _ := os.ReadFile(filepath.Join(dir, pb))
	if pa == pb || string(da) != "AAAA" || string(db) != "BBBB" {
		t.Fatalf("message 5 has %q (%q), message 6 has %q (%q)", pa, da, pb, db)
	}
	f.handle(tg.DeletedMessages{IDs: []int{5}})
	if exists(filepath.Join(dir, pa)) || !exists(filepath.Join(dir, pb)) {
		t.Errorf("after deleting message 5: its file there %v, message 6's there %v", exists(filepath.Join(dir, pa)), exists(filepath.Join(dir, pb)))
	}
}

// sharedFolder is an account folder as a version before the fix could
// leave it: messages 5 and 6 pointing to one file.
func sharedFolder(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	a, b := text(sam, sam, 5, ""), text(sam, sam, 6, "")
	a.Media = document(7001, 4, "sticker.webp", "image/webp", tg.DocSticker)
	b.Media = document(7002, 4, "sticker.webp", "image/webp", tg.DocSticker)
	f.conn.files[7001], f.conn.files[7002] = []byte("AAAA"), []byte("BBBB")
	f.conn.history[sam] = []tg.Message{a, b}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 6}}
	f.settle()
	six := f.message(sam, 6)
	os.Remove(filepath.Join(f.chat(sam).Dir(), six.File.Path))
	six.File.Path = f.message(sam, 5).File.Path
	if err := f.chat(sam).Replace(six); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(f.root, ".tgcli", sharedChecked))
	f.restart()
	return f, filepath.Join(f.chat(sam).Dir(), six.File.Path)
}

// Deleting one of two messages that point to one file leaves the file to
// the other.
func TestAFileTwoMessagesPointToStaysWhenOneGoes(t *testing.T) {
	f, shared := sharedFolder(t)
	f.handle(tg.DeletedMessages{IDs: []int{5}})
	if !exists(shared) {
		t.Fatal("message 6's file went with message 5")
	}
	f.handle(tg.DeletedMessages{IDs: []int{6}})
	if exists(shared) {
		t.Error("the file stayed after the last message pointing to it went")
	}
}

// What the older version left is put right at the next start, once: each
// message gets its own file again.
func TestSharedFilesAreFetchedApartOnce(t *testing.T) {
	f, _ := sharedFolder(t)
	stop := f.work()
	waitFor(t, "the folder to be looked through", func() bool { return exists(filepath.Join(f.root, ".tgcli", sharedChecked)) })
	f.a.WaitMedia(context.Background())
	stop()
	dir := f.chat(sam).Dir()
	pa, pb := f.message(sam, 5).File.Path, f.message(sam, 6).File.Path
	da, _ := os.ReadFile(filepath.Join(dir, pa))
	db, _ := os.ReadFile(filepath.Join(dir, pb))
	if pa == pb || string(da) != "AAAA" || string(db) != "BBBB" {
		t.Fatalf("message 5 has %q (%q), message 6 has %q (%q)", pa, da, pb, db)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "stickers")); len(entries) != 2 {
		t.Errorf("stickers: %v", entries)
	}
	asked := len(f.conn.asked)
	f.restart()
	f.settle()
	if len(f.conn.asked) != asked {
		t.Errorf("looked through again: %v", f.conn.asked[asked:])
	}
}

func timed(peer, from tg.PeerID, id int, body string, left time.Duration) tg.Message {
	m := text(peer, from, id, body)
	m.Date = time.Now().Add(-time.Hour).Truncate(time.Second)
	m.TTLPeriod = int((time.Hour + left) / time.Second)
	return m
}

// A message under an auto-delete timer is kept only while it exists: it is
// removed, file included, when its time is up, whether or not Telegram's
// delete arrives, and does not come back.
func TestAutoDeleteTimer(t *testing.T) {
	f := newFixture(t)
	soon := timed(harbor, sam, 5, "gone soon", 2*time.Second)
	soon.Media = photo(5, 5001, 5)
	f.conn.files[5001] = []byte("pixel")
	later := timed(harbor, sam, 6, "gone tomorrow", 24*time.Hour)
	late := timed(harbor, sam, 4, "already gone", -time.Minute)
	f.handle(newMsg(late), newMsg(soon), newMsg(later), newMsg(text(harbor, sam, 7, "stays")))
	stop := f.work()
	f.a.WaitMedia(context.Background())
	stop()
	// One whose time was up when it arrived is not saved at all.
	if got := f.ids(harbor); !slices.Equal(got, []int64{5, 6, 7}) {
		t.Fatalf("saved %v", got)
	}
	file := filepath.Join(f.chat(harbor).Dir(), f.message(harbor, 5).Photo.Path)
	if !exists(file) {
		t.Fatal("the photo was not saved while its message exists")
	}
	f.a.expire()
	if got := f.ids(harbor); len(got) != 3 {
		t.Fatalf("removed before its time: %v", got)
	}
	// The computer is off when the time comes; the next start removes it.
	f.a.Close()
	time.Sleep(time.Until(soon.Date.Add(time.Duration(soon.TTLPeriod)*time.Second)) + 1100*time.Millisecond)
	f.open()
	if got := f.ids(harbor); !slices.Equal(got, []int64{6, 7}) {
		t.Fatalf("after its time: %v", got)
	}
	if exists(file) || strings.Contains(f.result(harbor), "gone soon") {
		t.Error("its file or text is still there")
	}
	// Delivered again, or in a page of history fetched a moment before
	// Telegram removed it: it does not come back.
	f.conn.history[harbor] = []tg.Message{soon, later}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 7}}
	f.handle(newMsg(soon), tg.EditedMessage{Message: soon})
	f.settle()
	if got := f.ids(harbor); !slices.Equal(got, []int64{6, 7}) {
		t.Errorf("it came back: %v", got)
	}
	// And Telegram's own delete of it, arriving late, is nothing new.
	f.handle(tg.DeletedMessages{ChannelID: harbor.ID, IDs: []int{5}})
}

func TestAutoDeleteTimerWhileRunning(t *testing.T) {
	old := expireEvery
	expireEvery = 20 * time.Millisecond
	defer func() { expireEvery = old }()
	f := newFixture(t)
	f.handle(newMsg(timed(sam, sam, 5, "gone soon", time.Second)), newMsg(text(sam, sam, 6, "stays")))
	ch, cancel := f.a.Subscribe()
	defer cancel()
	stop := f.work()
	defer stop()
	select {
	case m := <-ch:
		if m.Kind != "delete" || !strings.HasPrefix(m.ID, "5:delete-") {
			t.Errorf("published %+v", m)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the message stayed past its time")
	}
	if got := f.ids(sam); !slices.Equal(got, []int64{6}) {
		t.Errorf("messages %v", got)
	}
}

// After Telegram could not replay a channel, deletes may be among what was
// missed: the chat's saved messages are compared with what Telegram still
// has, in batches, and only that chat's.
func TestDeletesLostInAChannelGapAreFound(t *testing.T) {
	f := newFixture(t)
	var all []tg.Message
	for id := 1; id <= 250; id++ {
		all = append(all, text(harbor, sam, id, fmt.Sprintf("message %d", id)))
	}
	f.conn.history[harbor] = all
	f.conn.history[sam] = []tg.Message{text(sam, sam, 1000, "another chat")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 250}, {Peer: f.conn.peers[sam], TopMessage: 1000}}
	f.settle()
	if len(f.conn.asked) != 0 {
		t.Fatalf("saved messages were asked about without a gap: %v", f.conn.asked)
	}
	// Away: 7 and 200 are deleted, 251 arrives; channelDifferenceTooLong.
	m251 := text(harbor, sam, 251, "new")
	f.conn.history[harbor] = append(slices.DeleteFunc(all, func(m tg.Message) bool { return m.ID == 7 || m.ID == 200 }), m251)
	f.conn.dialogs[0].TopMessage = 251
	f.handle(tg.ChannelGap{Channel: harbor, TopMessage: 251, Messages: []tg.Message{m251}})
	// What is to be done is on disk at once: Telegram tells of a gap once.
	if data := string(mustRead(t, filepath.Join(f.root, ".tgcli", "history.json"))); !strings.Contains(data, `"recheck":251`) {
		t.Fatalf("history.json: %s", data)
	}
	if HistoryComplete(f.root)[StorePeer(harbor)] {
		t.Error("the chat counts as complete while its messages are unchecked")
	}
	f.restart()
	f.settle()
	got := f.ids(harbor)
	if len(got) != 249 || slices.Contains(got, 7) || slices.Contains(got, 200) || !slices.Contains(got, 251) {
		t.Fatalf("after the comparison: %d messages", len(got))
	}
	if want := []string{"channel:301:100", "channel:301:100", "channel:301:50"}; !slices.Equal(f.conn.asked, want) {
		t.Errorf("asked %v, want %v", f.conn.asked, want)
	}
	if !HistoryComplete(f.root)[StorePeer(harbor)] {
		t.Error("the chat is not complete after the comparison")
	}
}

// An account gap: the chats that share the account's ids are compared, and
// a live message saved before the chat list is read does not hide the
// stretch that was missed.
func TestAccountGapIsNotHiddenByALiveMessage(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 2}}
	f.conn.history[sam] = []tg.Message{text(sam, sam, 1, "one"), text(sam, sam, 2, "two")}
	f.settle()
	// Away: 1 is deleted, 3 and 4 arrive; Telegram cannot replay them.
	f.conn.history[sam] = []tg.Message{text(sam, sam, 2, "two")}
	for id := 3; id <= 5; id++ {
		f.conn.history[sam] = append(f.conn.history[sam], text(sam, sam, id, "later"))
	}
	f.conn.dialogs[0].TopMessage = 5
	f.handle(tg.AccountGap{}, newMsg(text(sam, sam, 5, "later"))) // 5 arrives live first
	f.settle()
	if got := f.ids(sam); !slices.Equal(got, []int64{2, 3, 4, 5}) {
		t.Errorf("messages %v, want [2 3 4 5]", got)
	}
}

// The same at a start: what was missed while the tool was not running is
// measured from what was saved then, not from what is saved by the time
// the chat list is read.
func TestStartIsNotHiddenByALiveMessage(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 2}}
	f.conn.history[sam] = []tg.Message{text(sam, sam, 1, "one"), text(sam, sam, 2, "two")}
	f.settle()
	for id := 3; id <= 5; id++ {
		f.conn.history[sam] = append(f.conn.history[sam], text(sam, sam, id, "later"))
	}
	f.conn.dialogs[0].TopMessage = 5
	f.restart()
	f.handle(newMsg(text(sam, sam, 5, "later")))
	f.settle()
	if got := f.ids(sam); len(got) != 5 {
		t.Errorf("messages %v", got)
	}
}

// Each connection compares the chat list again: what a failed handler left
// untold does not wait for the process to be started again.
func TestEachConnectionComparesTheChatList(t *testing.T) {
	f := newFixture(t)
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 1}}
	f.conn.history[harbor] = []tg.Message{text(harbor, sam, 1, "one")}
	f.settle()
	f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, sam, 2, "missed"))
	f.conn.dialogs[0].TopMessage = 2
	stop := f.work() // the connection made again, in the same process
	waitFor(t, "the missed message", func() bool { return len(f.ids(harbor)) == 2 })
	stop()
}

func TestMessagesNoLongerAvailableAreRemoved(t *testing.T) {
	f := newFixture(t)
	for id := 1; id <= 5; id++ {
		f.handle(newMsg(text(harbor, sam, id, "m")))
	}
	f.handle(newMsg(text(sam, sam, 2, "another chat")))
	f.handle(tg.MessagesUnavailable{Channel: harbor, AvailableMinID: 3}, tg.MessagesUnavailable{Channel: gazette, AvailableMinID: 9})
	if got := f.ids(harbor); !slices.Equal(got, []int64{4, 5}) {
		t.Errorf("messages %v", got)
	}
	if got := f.ids(sam); len(got) != 1 {
		t.Errorf("another chat lost messages: %v", got)
	}
}

// raceConn runs something between a page of history being fetched and it
// being saved.
type raceConn struct {
	*fakeConn
	onHistory func()
}

func (c raceConn) History(ctx context.Context, peer tg.PeerID, beforeID, limit int) (tg.Page, error) {
	p, err := c.fakeConn.History(ctx, peer, beforeID, limit)
	if c.onHistory != nil {
		c.onHistory()
	}
	return p, err
}

// A delete handled while a page holding the message is on its way is not
// undone when the page is saved.
func TestDeleteDuringAHistoryPage(t *testing.T) {
	for name, del := range map[string]tg.Event{
		"in a private chat": tg.DeletedMessages{IDs: []int{2}},
		"in a supergroup":   tg.DeletedMessages{ChannelID: harbor.ID, IDs: []int{2}},
		"no more available": tg.MessagesUnavailable{Channel: harbor, AvailableMinID: 2},
	} {
		t.Run(name, func(t *testing.T) {
			peer, want := sam, 2
			if name != "in a private chat" {
				peer = harbor
			}
			if name == "no more available" {
				want = 1
			}
			f := newFixture(t)
			f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[peer], TopMessage: 3}}
			f.conn.history[peer] = []tg.Message{text(peer, sam, 1, "one"), text(peer, sam, 2, "secret"), text(peer, sam, 3, "three")}
			done := false
			f.a.conn = raceConn{f.conn, func() {
				if !done {
					done = true
					f.handle(del)
				}
			}}
			f.settle()
			if got := f.ids(peer); len(got) != want || slices.Contains(got, 2) {
				t.Errorf("message 2 was saved after its delete: %v", got)
			}
		})
	}
}

// A file that is downloaded but cannot be recorded stays queued, and is
// recorded later: it is not dropped, with its message left saying "not
// included" for good.
func TestAFileThatCannotBeRecordedStaysQueued(t *testing.T) {
	old := recordAgainAfter
	recordAgainAfter = 20 * time.Millisecond
	defer func() { recordAgainAfter = old }()
	f := newFixture(t)
	f.conn.files[7001] = []byte("AAAA")
	m := text(sam, sam, 5, "")
	m.Media = document(7001, 4, "report.pdf", "application/pdf", tg.DocFile)
	f.handle(newMsg(m))
	// The record of changes cannot be written for a while.
	tmp := filepath.Join(f.root, ".tgcli", "changes.jsonl")
	if err := os.Mkdir(tmp, 0o700); err != nil { // a folder in its place
		t.Fatal(err)
	}
	stop := f.work()
	waitFor(t, "a try", func() bool {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.downloads) >= 1
	})
	time.Sleep(30 * time.Millisecond)
	if f.a.PendingMedia() != 1 {
		t.Fatalf("the file left the queue unrecorded: pending %d", f.a.PendingMedia())
	}
	os.Remove(tmp)
	waitFor(t, "the file to be recorded", func() bool { return f.a.PendingMedia() == 0 })
	stop()
	if got := f.message(sam, 5).File.Path; got != "files/report.pdf" || !exists(filepath.Join(f.chat(sam).Dir(), got)) {
		t.Errorf("message 5 has %q", got)
	}
}

// A file whose chat cannot be read (a damaged result.json) waits like one
// the disk has no room for: nothing is wrong with the file, so it is not
// given up, and giving it up had the sync fall over the chat it never got.
func TestAFileOfAChatThatCannotBeReadWaits(t *testing.T) {
	oldRetry, oldAgain := retryAfter, recordAgainAfter
	retryAfter, recordAgainAfter = []time.Duration{time.Millisecond, time.Millisecond}, 2*time.Millisecond
	defer func() { retryAfter, recordAgainAfter = oldRetry, oldAgain }()
	f := newFixture(t)
	f.conn.files[7001] = []byte("AAAA")
	m := text(sam, sam, 5, "")
	m.Media = document(7001, 4, "report.pdf", "application/pdf", tg.DocFile)
	f.handle(newMsg(m))
	file := filepath.Join(f.chat(sam).Dir(), "result.json")
	whole := mustRead(t, file)
	f.a.Close()
	if err := os.WriteFile(file, []byte("{ not a chat"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.open() // the chat is read again, and cannot be
	stop := f.work()
	time.Sleep(80 * time.Millisecond) // more tries than a failing file gets
	if f.a.PendingMedia() != 1 {
		t.Fatalf("the file left the queue: pending %d", f.a.PendingMedia())
	}
	if err := os.WriteFile(file, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the file to be fetched", func() bool { return f.a.PendingMedia() == 0 })
	stop()
	if got := f.message(sam, 5).File.Path; got != "files/report.pdf" {
		t.Errorf("message 5 has %q", got)
	}
}

// And when it is result.json that cannot be written: the change waits,
// recorded, over a restart, until it can.
func TestAChangeThatCannotBeWrittenWaits(t *testing.T) {
	f := newFixture(t)
	f.conn.files[7001] = []byte("AAAA")
	m := text(sam, sam, 5, "")
	m.Media = document(7001, 4, "report.pdf", "application/pdf", tg.DocFile)
	f.handle(newMsg(m))
	dir := f.chat(sam).Dir()
	conn := f.conn
	f.a.conn = afterDownload{conn, func() { os.Chmod(dir, 0o500) }}
	defer os.Chmod(dir, 0o700)
	stop := f.work()
	waitFor(t, "the download", func() bool { return f.a.PendingMedia() == 0 })
	time.Sleep(60 * time.Millisecond) // flushes fail meanwhile
	stop()
	f.a.Close() // and at shutdown
	if got := string(mustRead(t, filepath.Join(dir, "result.json"))); strings.Contains(got, "files/report.pdf") {
		t.Fatal("result.json was written after all")
	}
	os.Chmod(dir, 0o700)
	f.open() // the next start writes what waited
	if got := string(mustRead(t, filepath.Join(dir, "result.json"))); !strings.Contains(got, `"file": "files/report.pdf"`) {
		t.Errorf("the file is not recorded after the restart:\n%s", got)
	}
	if exists(filepath.Join(f.root, ".tgcli", "changes.jsonl")) {
		t.Error("changes.jsonl is left after everything was written")
	}
}

type afterDownload struct {
	*fakeConn
	after func()
}

func (c afterDownload) DownloadFile(ctx context.Context, ref tg.FileRef, path string) error {
	err := c.fakeConn.DownloadFile(ctx, ref, path)
	c.after()
	return err
}

// inode tells one writing of result.json from the next: a rewrite replaces
// the file, an append does not.
func inode(t *testing.T, path string) uint64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Sys().(*syscall.Stat_t).Ino
}

// Files arriving, reactions and edits for one chat within the window are
// written together: one rewrite of result.json, not one each.
func TestChangesToOneChatAreOneRewrite(t *testing.T) {
	const n = 60
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	var batch []tg.Event
	for id := 1; id <= n; id++ {
		m := text(sam, sam, id, "look")
		m.Media = photo(id, int64(5000+id), 5)
		f.conn.files[int64(5000+id)] = []byte("pixel")
		batch = append(batch, newMsg(m))
	}
	f.handle(batch...)
	path := filepath.Join(f.chat(sam).Dir(), "result.json")
	before := inode(t, path)
	stop := f.work()
	waitFor(t, "every file", func() bool { return f.a.PendingMedia() == 0 })
	for id := 1; id <= n; id += 3 {
		edited := text(sam, sam, id, "look again")
		edited.Media, edited.EditDate = photo(id, int64(5000+id), 5), at(id+1)
		f.handle(tg.EditedMessage{Message: edited}, tg.ReactionsChanged{Peer: sam, MessageID: id + 1, Reactions: []tg.Reaction{{Emoji: "👍", Count: 1}}})
	}
	stop()
	if inode(t, path) != before || strings.Contains(string(mustRead(t, path)), "photos/") {
		t.Fatal("result.json was rewritten before the window was over")
	}
	// Every change is recorded meanwhile, and survives the process.
	f.a.media.commit()
	f.open() // as after a crash: nothing was closed
	rewrites := 0
	if inode(t, path) != before {
		rewrites++
	}
	got := string(mustRead(t, path))
	if rewrites != 1 || strings.Count(got, `"photo": "photos/photo_`) != n || strings.Count(got, `"text": "look again"`) != 2*n/3 || strings.Count(got, `"emoji": "👍"`) != n/3 {
		t.Errorf("%d rewrites; %d files, %d edits, %d reactions recorded", rewrites, strings.Count(got, `"photo": "photos/photo_`),
			strings.Count(got, `"text": "look again"`), strings.Count(got, `"emoji": "👍"`))
	}
	// A reader inside the tool sees a change at once, written or not.
	f.handle(tg.ReactionsChanged{Peer: sam, MessageID: 1, Reactions: []tg.Reaction{{Emoji: "🔥", Count: 2}}})
	f.a.mu.Lock()
	m, _, err := f.a.current(f.chat(sam), 1)
	f.a.mu.Unlock()
	if err != nil || len(m.Reactions) != 1 || m.Reactions[0].Emoji != "🔥" {
		t.Errorf("the waiting change is not seen: %+v, %v", m, err)
	}
	// A delete does not wait, and takes the waiting change with it.
	f.handle(tg.DeletedMessages{IDs: []int{1}})
	if strings.Contains(string(mustRead(t, path)), `"id": 1,`) {
		t.Error("a deleted message waited to be removed")
	}
	f.a.Flush()
	if strings.Contains(string(mustRead(t, path)), "🔥") {
		t.Error("a change to a deleted message was written after it")
	}
}

// A window grows with the chat's file, so that a large chat is not
// rewritten every few seconds for hours of downloads.
func TestALargeChatWaitsLonger(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.FlushEvery = 3 * time.Second })
	f.handle(newMsg(text(sam, sam, 1, "small")))
	chat := f.chat(sam)
	if got := f.a.window(chat); got != 3*time.Second {
		t.Errorf("a small chat waits %s", got)
	}
	path := filepath.Join(chat.Dir(), "result.json")
	if err := os.Truncate(path, 20<<20); err != nil {
		t.Fatal(err)
	}
	if got := f.a.window(chat); got != 20*time.Second {
		t.Errorf("a 20 MB chat waits %s", got)
	}
	os.Truncate(path, 500<<20)
	if got := f.a.window(chat); got != maxWindow {
		t.Errorf("a 500 MB chat waits %s", got)
	}
}

// The queue's file is added to, not written whole for each change, and a
// queue as older versions kept it is taken over.
func TestTheQueueIsALog(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.root, ".tgcli", "pending-media.jsonl")
	var batch []tg.Event
	for id := 1; id <= 50; id++ {
		m := text(sam, sam, id, "")
		m.Media = photo(id, int64(5000+id), 5)
		batch = append(batch, newMsg(m))
	}
	f.handle(batch...)
	before, node := len(mustRead(t, path)), inode(t, path)
	m := text(sam, sam, 51, "")
	m.Media = photo(51, 5051, 5)
	f.handle(newMsg(m))
	if grew := len(mustRead(t, path)) - before; grew <= 0 || grew > 600 || inode(t, path) != node {
		t.Errorf("one more file grew the queue's file by %d bytes (rewritten: %v)", grew, inode(t, path) != node)
	}
	f.restart()
	if f.a.PendingMedia() != 51 {
		t.Fatalf("pending after a restart: %d", f.a.PendingMedia())
	}
	// The older form: one JSON list.
	f.a.Close()
	var items []*pendingMedia
	for _, p := range f.a.media.items {
		items = append(items, p)
	}
	data, _ := json.Marshal(items[:20])
	os.Remove(path)
	old := filepath.Join(f.root, ".tgcli", "pending-media.json")
	if err := os.WriteFile(old, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.open()
	if f.a.PendingMedia() != 20 || exists(old) || !exists(path) {
		t.Errorf("taken over: pending %d, old file there %v, log there %v", f.a.PendingMedia(), exists(old), exists(path))
	}
}

// A chat whose history cannot be read is tried again after a while, not
// set aside until the process is started again.
func TestHistoryThatFailsIsTriedAgain(t *testing.T) {
	oldFirst, oldLook := firstSetback, idleLook
	firstSetback, idleLook = 30*time.Millisecond, 5*time.Millisecond
	defer func() { firstSetback, idleLook = oldFirst, oldLook }()
	f := newFixture(t)
	f.conn.history[harbor] = []tg.Message{text(harbor, sam, 1, "one")}
	f.conn.history[sam] = []tg.Message{text(sam, sam, 2, "two")}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 1}, {Peer: f.conn.peers[sam], TopMessage: 2}}
	f.conn.histErr = map[tg.PeerID]error{harbor: errors.New("CHANNEL_PRIVATE for a moment")}
	stop := f.work()
	defer stop()
	saved := func(peer tg.PeerID) int {
		if _, ok := f.store.Info(StorePeer(peer)); !ok {
			return 0
		}
		return len(f.ids(peer))
	}
	waitFor(t, "the other chat", func() bool { return saved(sam) == 1 })
	waitFor(t, "a second try", func() bool {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.pages) >= 3
	})
	if f.a.HistoryLeft() != 0 {
		t.Errorf("a chat set back counts as work to wait for: %d", f.a.HistoryLeft())
	}
	f.conn.mu.Lock()
	f.conn.histErr = nil
	f.conn.mu.Unlock()
	waitFor(t, "the chat's history", func() bool { return saved(harbor) == 1 })
}

// One chat that cannot be read does not make every delete fail (and the
// connection be made again and again): it is passed over, and told.
func TestAnUnreadableChatDoesNotStopDeletes(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 5, "one")), newMsg(text(noor, noor, 6, "two")))
	f.a.Close()
	bad := filepath.Join(f.root, "Noor Haddad", "result.json")
	os.Remove(filepath.Join(f.root, ".tgcli", "index", "user103.tsv"))
	if err := os.WriteFile(bad, []byte("{ not an export"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.handle(tg.DeletedMessages{IDs: []int{5, 6}})
	if got := f.ids(sam); len(got) != 0 {
		t.Errorf("the readable chat kept %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.a.Start(ctx)
	cancel()
	f.a.Close()
	st, err := ReadStatus(f.root)
	if err != nil || len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "Noor Haddad") {
		t.Errorf("status problems %v, %v", st.Problems, err)
	}
}

// What a killed download or copy left behind is cleared at the start: the
// tool's own temporary files, in the chats' media folders, and nothing
// else.
func TestPartFilesAreCleanedAtTheStart(t *testing.T) {
	f := newFixture(t)
	f.handle(newMsg(text(sam, sam, 5, "one")))
	dir := f.chat(sam).Dir()
	os.MkdirAll(filepath.Join(dir, "files"), 0o700)
	left := filepath.Join(dir, "files", ".report.pdf.123456.part")
	keep := []string{
		filepath.Join(dir, "files", "notes.part"),   // someone's file
		filepath.Join(dir, ".hidden.part"),          // not in a media folder
		filepath.Join(f.root, ".stray.123456.part"), // not in a chat
		filepath.Join(dir, "files", "report.pdf"),
	}
	for _, p := range append(keep, left) {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.restart()
	if exists(left) {
		t.Error("a leftover download is still there")
	}
	for _, p := range keep {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

// A folder saved into by a version before the fixes is compared with
// Telegram once: a message that timed out or was deleted unseen goes, a
// timer is recorded, a file left unfetched for good is fetched.
func TestAFolderOfAnOlderVersionIsComparedOnce(t *testing.T) {
	f := newFixture(t)
	lost := text(sam, sam, 5, "")
	lost.Media = photo(5, 5001, 5)
	f.conn.files[5001] = []byte("pixel")
	gone := text(sam, sam, 6, "deleted while away, unseen")
	timer := timed(sam, sam, 7, "under a timer", time.Hour)
	f.conn.history[sam] = []tg.Message{lost, gone, timer}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[sam], TopMessage: 7}}
	f.settle()
	// As the older version left it: the photo's download dropped from the
	// queue with the message still saying "not included", no timers, and
	// no mark that the folder was looked through.
	f.a.Close()
	m := f.message(sam, 5)
	os.Remove(filepath.Join(f.chat(sam).Dir(), m.Photo.Path))
	m.Photo.Path = "(File not included. Change data exporting settings to download.)"
	if err := f.chat(sam).Replace(m); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{timersChecked, "expiring.json"} {
		os.Remove(filepath.Join(f.root, ".tgcli", name))
	}
	f.conn.history[sam] = []tg.Message{lost, timer}
	f.conn.asked = nil
	f.open()
	stop := f.work()
	askedNow := func() int {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.asked)
	}
	waitFor(t, "the comparison", func() bool { return f.a.Listed() && f.a.HistoryLeft() == 0 && askedNow() > 0 })
	f.a.WaitMedia(context.Background())
	stop()
	if got := f.ids(sam); !slices.Equal(got, []int64{5, 7}) {
		t.Errorf("messages %v", got)
	}
	if got := f.message(sam, 5).Photo.Path; !isFile(got) || !exists(filepath.Join(f.chat(sam).Dir(), got)) {
		t.Errorf("the photo left behind: %q", got)
	}
	if data := string(mustRead(t, filepath.Join(f.root, ".tgcli", "expiring.json"))); !strings.Contains(data, `"id":7`) {
		t.Errorf("the timer was not recorded: %s", data)
	}
	asked := askedNow()
	f.restart()
	f.settle()
	if askedNow() != asked {
		t.Errorf("compared again: %d more requests", askedNow()-asked)
	}
}

// slowConn is a connection whose downloads take until they are cancelled,
// as a real one's do when the process is told to stop mid-file.
type slowConn struct{ *fakeConn }

func (c slowConn) DownloadFile(ctx context.Context, ref tg.FileRef, path string) error {
	c.mu.Lock()
	c.downloads = append(c.downloads, ref.ID)
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20 * time.Millisecond):
		return os.WriteFile(path, []byte("pixel"), 0o600)
	}
}

// Told to stop with thousands of downloads queued, some under way and a
// large chat's history being paged, the work ends at once. (It did not: a
// download worker that was handed a cancelled context took the next file
// of the queue, failed at once, and took the next, for ever, and everything
// that waits for the workers waited with it. Observed on a real account:
// Ctrl+C after an hour of `auth` left the process alive until it was
// killed.)
func TestWorkStopsWithDownloadsQueued(t *testing.T) {
	f := newFixture(t)
	var batch []tg.Event
	for id := 1; id <= 400; id++ {
		m := text(sam, sam, id, "look")
		m.Media = photo(id, int64(5000+id), 5)
		batch = append(batch, newMsg(m))
	}
	f.handle(batch...)
	for id := 1; id <= 5000; id++ {
		f.conn.history[harbor] = append(f.conn.history[harbor], text(harbor, sam, id, "old"))
	}
	f.conn.dialogs = []tg.Dialog{{Peer: f.conn.peers[harbor], TopMessage: 5000}, {Peer: f.conn.peers[sam], TopMessage: 400}}
	f.a.conn = slowConn{f.conn}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.a.Work(ctx) }()
	waitFor(t, "downloads and paging under way", func() bool {
		f.conn.mu.Lock()
		defer f.conn.mu.Unlock()
		return len(f.conn.downloads) >= 4 && len(f.conn.pages) >= 2
	})
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the work did not stop: downloads were queued")
	}
	if f.a.PendingMedia() == 0 {
		t.Fatal("the test stopped nothing: the queue was empty")
	}
	f.conn.mu.Lock()
	tried := len(f.conn.downloads)
	f.conn.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	f.conn.mu.Lock()
	defer f.conn.mu.Unlock()
	if len(f.conn.downloads) != tried {
		t.Errorf("downloads went on after the stop: %d more", len(f.conn.downloads)-tried)
	}
}

// A process ended by force (a second Ctrl+C, the stop's deadline, a kill)
// closes nothing. What it had done is on disk all the same: files fetched
// but not yet written into result.json are recorded, the queue holds the
// rest, a download cut off leaves only a ".part" file, and the next start
// carries on from there with nothing lost or fetched for nothing.
func TestNothingIsLostWhenEndedByForce(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.FlushEvery = time.Hour })
	var batch []tg.Event
	for id := 1; id <= 40; id++ {
		m := text(sam, sam, id, "look")
		m.Media = document(int64(7000+id), 5, "note.txt", "text/plain", tg.DocFile)
		f.conn.files[int64(7000+id)] = []byte(fmt.Sprintf("no %02d", id))
		batch = append(batch, newMsg(m))
	}
	f.handle(batch...)
	f.a.conn = slowConn{f.conn}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.a.Work(ctx) }()
	waitFor(t, "some files", func() bool { return f.a.PendingMedia() <= 30 })
	cancel()
	<-done // no Close, no Flush: the process is gone
	fetched := 40 - f.a.PendingMedia()
	dir := f.chat(sam).Dir()
	if got := string(mustRead(t, filepath.Join(dir, "result.json"))); strings.Contains(got, `"file": "files/`) {
		t.Fatal("the test proves nothing: the changes were already written")
	}
	os.WriteFile(filepath.Join(dir, "files", ".note.txt.123.part"), []byte("half"), 0o600)
	f.conn.mu.Lock()
	before := len(f.conn.downloads)
	f.conn.mu.Unlock()

	f.open()
	if got := strings.Count(string(mustRead(t, filepath.Join(dir, "result.json"))), `"file": "files/note`); got != fetched {
		t.Errorf("%d files were fetched before the end, %d are recorded after the start", fetched, got)
	}
	f.settle()
	f.conn.mu.Lock()
	again := len(f.conn.downloads) - before
	f.conn.mu.Unlock()
	if again > 40-fetched+2 { // the two under way when it ended may be fetched again
		t.Errorf("%d downloads after the start for %d files left", again, 40-fetched)
	}
	seen := map[string]bool{}
	for id := 1; id <= 40; id++ {
		rel := f.message(sam, id).File.Path
		data, _ := os.ReadFile(filepath.Join(dir, rel))
		if seen[rel] || !isFile(rel) || len(data) != 5 {
			t.Fatalf("message %d has %q holding %q", id, rel, data)
		}
		seen[rel] = true
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "files")); len(entries) != 40 {
		t.Errorf("%d files in the folder for 40 messages", len(entries))
	}
}
