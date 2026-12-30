package tgexport

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// put adds or replaces messages, as Change does.
func put(c *Chat, ms ...*Message) error {
	_, err := c.Change(ms, nil)
	return err
}

func textMsg(id int64, text string) *Message {
	return &Message{ID: id, Date: at(id), From: sam, Text: Plain(text)}
}

func newChat(t *testing.T, s *Store, peer PeerID, chatType, name string) *Chat {
	t.Helper()
	c, _, err := s.EnsureChat(peer, chatType, name, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ids(t *testing.T, c *Chat) []int64 {
	t.Helper()
	var out []int64
	for m, err := range c.Messages() {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m.ID)
	}
	return out
}

// reopened is the chat as a new process finds it.
func reopened(t *testing.T, c *Chat) *Chat {
	t.Helper()
	again, err := openStore(t, c.s.Root()).Chat(c.Peer())
	if err != nil {
		t.Fatal(err)
	}
	return again
}

// checkWhole reads result.json from scratch and compares it with what the
// chat has in memory: every write must leave a complete, readable file.
func checkWhole(t *testing.T, c *Chat, want ...int64) {
	t.Helper()
	if _, err := ParseValue(resultFile(t, c), 0); err != nil {
		t.Fatalf("result.json is not valid JSON: %v", err)
	}
	if got := ids(t, c); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("messages %v, want %v", got, want)
	}
	again := reopened(t, c)
	if got := ids(t, again); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after reopening: messages %v, want %v", got, want)
	}
	os.Remove(c.s.indexPath(c.Peer())) // and without the index
	if got := ids(t, reopened(t, c)); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("read without the index: messages %v, want %v", got, want)
	}
	c.mu.Lock()
	c.loaded = false // the index file changed under it
	c.mu.Unlock()
}

func TestWrites(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir())
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	checkWhole(t, c)

	// Append: newest only.
	for _, id := range []int64{10, 20, 30} {
		if err := put(c, textMsg(id, "live")); err != nil {
			t.Fatal(err)
		}
	}
	checkWhole(t, c, 10, 20, 30)

	// Insert: older pages, a batch out of order, one id twice, one already
	// there (replaced).
	if err := put(c, textMsg(15, "page"), textMsg(5, "page"), textMsg(15, "page again"), textMsg(20, "resent")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, 5, 10, 15, 20, 30)
	for id, want := range map[int64]string{15: "page again", 20: "resent", 10: "live"} {
		if m, err := c.Message(id); err != nil || m.PlainText() != want {
			t.Errorf("message %d: %v %v", id, m, err)
		}
	}
	// Insert of newer messages only appends.
	if err := put(c, textMsg(50, "new"), textMsg(40, "new")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, 5, 10, 15, 20, 30, 40, 50)

	// Replace: an edit; first, middle and last.
	for _, id := range []int64{5, 20, 50} {
		m, err := c.Message(id)
		if err != nil {
			t.Fatal(err)
		}
		m.Text = Plain(fmt.Sprintf("edited %d, now much longer than it was before", id))
		m.Edited = at(id + 1)
		if err := put(c, m); err != nil {
			t.Fatal(err)
		}
	}
	checkWhole(t, c, 5, 10, 15, 20, 30, 40, 50)
	if m, _ := c.Message(20); m.PlainText() != "edited 20, now much longer than it was before" || !m.Edited.Equal(at(21)) {
		t.Errorf("edit not kept: %+v", m)
	}

	// Remove: first, last, several, missing.
	removed, err := c.Change(nil, []int64{5, 50, 30, 77, 30})
	if err != nil || fmt.Sprint(removed) != "[5 50 30]" {
		t.Fatal(removed, err)
	}
	checkWhole(t, c, 10, 15, 20, 40)
	if _, err := c.Message(30); !errors.Is(err, ErrNotFound) {
		t.Errorf("a removed message: %v", err)
	}
	// A removed id can come back (and the last may be removed and appended).
	if err := put(c, textMsg(50, "again")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Change(nil, []int64{10, 15, 20, 40, 50}); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c)
	sameBytes(t, resultFile(t, c), []byte("{\n \"name\": \"Sam Lee\",\n \"type\": \"personal_chat\",\n \"id\": 102,\n \"messages\": [\n ]\n}"))
	if err := put(c, textMsg(1, "first again")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, 1)

	// A loop over the messages sees the chat as it was, and may change it.
	seen := 0
	for m, err := range c.Messages() {
		if err != nil {
			t.Fatal(err)
		}
		seen++
		if err := put(c, textMsg(m.ID+1, "added in the loop"), textMsg(m.ID-1, "and before")); err != nil {
			t.Fatal(err)
		}
	}
	if seen != 1 {
		t.Errorf("the loop saw %d messages", seen)
	}
	checkWhole(t, c, 0, 1, 2)
	if _, err := c.Change(nil, []int64{0, 2}); err != nil {
		t.Fatal(err)
	}

	if first, last, ok := c.Bounds(); !ok || first != 1 || last != 1 || c.Len() != 1 || !c.Has(1) || c.Has(2) {
		t.Error("bounds", first, last, ok)
	}
}

func TestRename(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir())
	c := newChat(t, s, ChannelPeer(77), ChatPublicChannel, "Tide Tables")
	post := &Message{ID: 1, Date: at(1), From: &Peer{Name: "Tide Tables", ID: "channel77"}, Text: Plain("High water 06:12")}
	if err := put(c, post); err != nil {
		t.Fatal(err)
	}
	before := resultFile(t, c)
	if err := c.Rename("Tide Tables \"Daily\""); err != nil {
		t.Fatal(err)
	}
	// Only the header's name changes; the post keeps the name it was
	// written with, and the folder its place.
	want := bytes.Replace(before, []byte(`"name": "Tide Tables"`), []byte(`"name": "Tide Tables \"Daily\""`), 1)
	sameBytes(t, resultFile(t, c), want)
	checkWhole(t, c, 1)
	if info, _ := s.Info(c.Peer()); info.Name != "Tide Tables \"Daily\"" || info.Folder != "Tide Tables" {
		t.Errorf("record: %+v", info)
	}
	if got := reopened(t, c).hdr; got.Name != "Tide Tables \"Daily\"" || got.Type != ChatPublicChannel || got.ID != 77 {
		t.Errorf("header: %+v", got)
	}
}

func TestFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := openStore(t, root)
	folder := func(c *Chat) string { return filepath.Base(c.Dir()) }

	a := newChat(t, s, UserPeer(1), ChatPersonal, "Sam Lee")
	b, _, err := s.EnsureChat(UserPeer(2), ChatPersonal, "Sam Lee", "sam_l")
	if err != nil {
		t.Fatal(err)
	}
	c := newChat(t, s, UserPeer(3), ChatPersonal, "sam lee") // same name on a file system that ignores case
	d := newChat(t, s, GroupPeer(1), ChatPrivateGroup, "../Deck/Crew:\n .night")
	e := newChat(t, s, UserPeer(4), ChatPersonal, strings.Repeat("é", 200))
	for chat, want := range map[*Chat]string{a: "Sam Lee", b: "Sam Lee (sam_l)", c: "sam lee (2)", d: "_Deck_Crew: .night", e: strings.Repeat("é", 90)} {
		if got := folder(chat); got != want {
			t.Errorf("folder %q, want %q", got, want)
		}
	}
	if _, _, err := s.EnsureChat(UserPeer(9), ChatPublicChannel, "x", ""); err == nil {
		t.Error("a user id was taken for a channel")
	}
	if _, _, err := s.EnsureChat("someone", ChatPersonal, "x", ""); err == nil {
		t.Error("a chat id of no known kind was taken")
	}

	// Renamed in Telegram: the folder stays.
	if err := put(a, textMsg(1, "hello")); err != nil {
		t.Fatal(err)
	}
	if err := a.Rename("Samuel Lee"); err != nil {
		t.Fatal(err)
	}
	if got := folder(a); got != "Sam Lee" {
		t.Errorf("folder moved to %q", got)
	}
	again := openStore(t, root)
	if info, ok := again.Info(UserPeer(1)); !ok || info.Folder != "Sam Lee" || info.Name != "Samuel Lee" {
		t.Errorf("record: %+v", info)
	}
}

// A deleted chat leaves nothing: not its folder, its record, its index or
// its journal; whoever still holds it writes nothing, and the same id
// later is a new chat in a folder of its own.
func TestDeleteChat(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := openStore(t, root)
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	if err := put(c, textMsg(1, "hello"), textMsg(2, "spam, spam")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(c.Dir(), "photos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Dir(), "photos", "photo_1.jpg"), []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := newChat(t, s, UserPeer(103), ChatPersonal, "Noor Haddad")
	if err := put(other, textMsg(5, "hi")); err != nil {
		t.Fatal(err)
	}
	dir := c.Dir()
	if err := s.DeleteChat(c.Peer()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, s.indexPath(c.Peer()), c.journalPath()} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there (%v)", p, err)
		}
	}
	if left, _ := os.ReadDir(s.metaPath(tmpDir)); len(left) != 0 {
		t.Errorf("tmp holds %d entries after the delete", len(left))
	}
	if _, ok := s.Info(c.Peer()); ok {
		t.Error("the chat is still known")
	}
	if _, err := s.Chat(c.Peer()); err == nil {
		t.Error("the deleted chat can still be had")
	}
	// The one still held writes nothing, and makes no folder again.
	if err := put(c, textMsg(3, "late")); !errors.Is(err, ErrChatGone) {
		t.Errorf("a write to the deleted chat: %v", err)
	}
	if _, err := c.Message(1); !errors.Is(err, ErrChatGone) {
		t.Errorf("a read of the deleted chat: %v", err)
	}
	if !c.ReferencedByOthers("photos/photo_1.jpg", 1) {
		t.Error("a deleted chat says a file is free to remove")
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder came back: %v", err)
	}
	if err := s.DeleteChat(c.Peer()); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	// Another process, or the next start, knows nothing of it either.
	again := openStore(t, root)
	if _, ok := again.Info(c.Peer()); ok {
		t.Error("the chat is known after a restart")
	}
	if got := ids(t, reopened(t, other)); len(got) != 1 || got[0] != 5 {
		t.Errorf("the other chat: %v", got)
	}
	// The same id later is a new chat: the name is free again.
	fresh, made, err := s.EnsureChat(c.Peer(), ChatPersonal, "Sam Lee", "")
	if err != nil || !made {
		t.Fatalf("the chat made again: %v, made %v", err, made)
	}
	if fresh.Dir() != dir || fresh.Len() != 0 {
		t.Errorf("made again in %s with %d messages", fresh.Dir(), fresh.Len())
	}
	if err := put(fresh, textMsg(9, "a new start")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, fresh, 9)

	ro, err := Open(Options{Root: root, Location: utc, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := ro.DeleteChat(fresh.Peer()); !errors.Is(err, ErrReadOnly) {
		t.Errorf("a read-only store deleted a chat: %v", err)
	}
}

// TestBookkeepingLost removes .tgcli: the folders alone bring everything
// back, each chat under its id.
func TestBookkeepingLost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := openStore(t, root)
	dm := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	group := newChat(t, s, GroupPeer(5), ChatPrivateGroup, "Deck Crew")
	channel := newChat(t, s, ChannelPeer(77), ChatPublicChannel, "Tide Tables")
	saved := newChat(t, s, UserPeer(101), ChatSavedMessages, "Saved Messages")
	for i, c := range []*Chat{dm, group, channel, saved} {
		if err := put(c, textMsg(int64(100+i), "a"), textMsg(int64(200+i), "b")); err != nil {
			t.Fatal(err)
		}
	}
	// The same id in a channel as in a private chat: separate sequences.
	if err := put(channel, textMsg(100, "channel's own 100")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, metaDir)); err != nil {
		t.Fatal(err)
	}

	s = openStore(t, root)
	if got := len(s.Chats()); got != 4 {
		t.Fatalf("%d chats found", got)
	}
	for peer, folder := range map[PeerID]string{UserPeer(102): "Sam Lee", GroupPeer(5): "Deck Crew", ChannelPeer(77): "Tide Tables", UserPeer(101): "Saved Messages"} {
		if info, ok := s.Info(peer); !ok || info.Folder != folder {
			t.Errorf("%s: %+v", peer, info)
		}
	}
	// Which chat holds message N, among those that share the account's ids.
	for id, want := range map[int64]PeerID{100: UserPeer(102), 201: GroupPeer(5), 203: UserPeer(101), 202: "", 999: ""} {
		got, ok := s.FindMessage(id)
		if got != want || ok != (want != "") {
			t.Errorf("FindMessage(%d) = %q, %v; want %q", id, got, ok, want)
		}
	}
	// The index is back on disk, and is what the next open uses.
	for _, peer := range []PeerID{UserPeer(102), GroupPeer(5), UserPeer(101)} {
		if !exists(s.indexPath(peer)) {
			t.Errorf("no index for %s", peer)
		}
	}
	if UserPeer(1).OwnSequence() || !ChannelPeer(1).OwnSequence() || GroupPeer(1).OwnSequence() {
		t.Error("only channels number their own messages")
	}
	if _, err := messageID([]byte(`{"id": 12.5}`)); err == nil {
		t.Error("messageID accepted non-integer 12.5")
	}
	if _, err := messageID([]byte(`{"id": 12e3}`)); err == nil {
		t.Error("messageID accepted float 12e3")
	}
}

// TestIndexDistrusted damages the index in every way a crash or another
// program could; the chat reads right each time.
func TestIndexDistrusted(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir())
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	for id := int64(1); id <= 5; id++ {
		if err := put(c, textMsg(id, strings.Repeat("x", int(id)))); err != nil {
			t.Fatal(err)
		}
	}
	index := s.indexPath(c.Peer())
	good, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	rows := bytes.SplitAfter(good, []byte("\n"))
	header := bytes.Split(bytes.TrimSuffix(rows[0], []byte("\n")), []byte("\t"))
	header[3] = []byte("999999999") // the index magic has a tab of its own
	pastEnd := append(bytes.Join(header, []byte("\t")), '\n')
	for name, damaged := range map[string][]byte{
		"garbage":          []byte("not an index\n"),
		"empty":            nil,
		"last row missing": bytes.Join(rows[:len(rows)-2], nil),
		"last row cut":     good[:len(good)-3],
		"trailing partial": append(append([]byte{}, good...), "99\t"...),
		"rows shifted":     bytes.ReplaceAll(good, []byte("\t"), []byte("\t1")),
		"other file":       bytes.Replace(good, []byte("\t1\t"), []byte("\t1\t9"), 1),
		"start past end":   pastEnd, // an inode given again to a smaller file
	} {
		if err := os.WriteFile(index, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		again := reopened(t, c)
		if got := fmt.Sprint(ids(t, again)); got != "[1 2 3 4 5]" {
			t.Errorf("%s: messages %s", name, got)
		}
		if m, err := again.Message(4); err != nil || m.PlainText() != "xxxx" {
			t.Errorf("%s: message 4: %v %v", name, m, err)
		}
		if fixed, _ := os.ReadFile(index); !bytes.Equal(fixed, good) {
			t.Errorf("%s: the index was not put right:\n%s", name, fixed)
		}
	}

	// Another program rewrites result.json in place (same file, other
	// content) while the chat is loaded: found out on the next use.
	data := resultFile(t, c)
	data = bytes.ReplaceAll(data, []byte(`"text": "xx"`), []byte(`"text": "xx and more"`))
	if err := os.WriteFile(filepath.Join(c.Dir(), ResultFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := c.Message(5); err != nil || m.PlainText() != "xxxxx" {
		t.Errorf("after a change from outside: %v %v", m, err)
	}
	if err := put(c, textMsg(6, "six")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, 1, 2, 3, 4, 5, 6)
	if m, _ := c.Message(2); m.PlainText() != "xx and more" {
		t.Errorf("the outside change was lost: %q", m.PlainText())
	}
}

// TestAppendCrash cuts an append short at every byte it writes, as a power
// cut or a kill could, and opens the chat as the next start would: the file
// is exactly as it was before the append, and takes the message again.
func TestAppendCrash(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"empty chat", "chat with messages"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			s := openStore(t, root)
			c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
			var want []int64
			if start != "empty chat" {
				if err := put(c, textMsg(1, "one"), textMsg(2, "two")); err != nil {
					t.Fatal(err)
				}
				want = []int64{1, 2}
			}
			before := resultFile(t, c)
			m := textMsg(3, "three \"quoted\" {[")
			var payload []byte
			s.crashAppend = func(f *os.File, data []byte, off int64) error {
				payload = append([]byte(nil), data...)
				return errCrash
			}
			if err := put(c, m); !errors.Is(err, errCrash) {
				t.Fatal(err)
			}
			total := len(payload)
			cutSet := map[int]bool{0: true, total: true, total / 2: true}
			for _, k := range []int{1, 2, 3, 4, 8, total - 8, total - 4, total - 3, total - 2, total - 1} {
				if k >= 0 && k <= total {
					cutSet[k] = true
				}
			}
			for i, b := range payload {
				switch b {
				case '{', '}', '[', ']', '"', '\n':
					cutSet[i] = true
					if i+1 <= total {
						cutSet[i+1] = true
					}
				}
			}
			cuts := make([]int, 0, len(cutSet))
			for k := range cutSet {
				cuts = append(cuts, k)
			}
			slices.Sort(cuts)
			for _, cut := range cuts {
				s := openStore(t, root)
				c, err := s.Chat(UserPeer(102))
				if err != nil {
					t.Fatal(err)
				}
				s.crashAppend = func(f *os.File, data []byte, off int64) error {
					if _, err := f.WriteAt(data[:cut], off); err != nil {
						t.Fatal(err)
					}
					return errCrash
				}
				if err := put(c, m); !errors.Is(err, errCrash) {
					t.Fatal(err)
				}
				// The next start.
				s = openStore(t, root)
				if c, err = s.Chat(UserPeer(102)); err != nil {
					t.Fatalf("cut at byte %d: %v", cut, err)
				}
				after := resultFile(t, c)
				if cut == total {
					// All of it was written: the message is kept.
					if !c.Has(3) {
						t.Fatalf("a complete append was undone")
					}
					checkWhole(t, c, append(want, 3)...)
					if _, err := c.Change(nil, []int64{3}); err != nil {
						t.Fatal(err)
					}
					after = resultFile(t, c)
				}
				if !bytes.Equal(after, before) {
					t.Fatalf("cut at byte %d of %d: the file is not as it was:\n%s", cut, total, after)
				}
				if got := fmt.Sprint(ids(t, c)); got != fmt.Sprint(want) {
					t.Fatalf("cut at byte %d: messages %s", cut, got)
				}
			}
			// And the message goes in after all.
			c = reopened(t, c)
			if err := put(c, m); err != nil {
				t.Fatal(err)
			}
			checkWhole(t, c, append(want, 3)...)
		})
	}
}

// TestAppendFails has the write fail without the process dying (a full
// disk): the chat puts the file back itself and carries on.
func TestAppendFails(t *testing.T) {
	s := openStore(t, t.TempDir())
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	if err := put(c, textMsg(1, "one")); err != nil {
		t.Fatal(err)
	}
	before := resultFile(t, c)
	full := errors.New("no space left on device")
	s.crashAppend = func(f *os.File, data []byte, off int64) error {
		f.WriteAt(data[:len(data)/2], off)
		return full
	}
	if err := put(c, textMsg(2, "two")); !errors.Is(err, full) {
		t.Fatal(err)
	}
	sameBytes(t, resultFile(t, c), before)
	s.crashAppend = nil
	if err := put(c, textMsg(2, "two")); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, 1, 2)
}

// TestRewriteFails has a rewrite fail before its new file is in place: the
// old file stays, whole. And a journal left by an earlier append never
// touches a file written since.
func TestRewriteFails(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	for id := int64(1); id <= 3; id++ {
		if err := put(c, textMsg(id, "live")); err != nil {
			t.Fatal(err)
		}
	}
	before := resultFile(t, c)
	tmp := filepath.Join(root, metaDir, tmpDir)
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, nil, 0o600); err != nil { // no temp file can be made
		t.Fatal(err)
	}
	if err := put(c, textMsg(2, "edited")); err == nil {
		t.Fatal("the rewrite did not fail")
	}
	if _, err := c.Change(nil, []int64{1}); err == nil {
		t.Fatal("the rewrite did not fail")
	}
	sameBytes(t, resultFile(t, c), before)
	if m, err := c.Message(2); err != nil || m.PlainText() != "live" {
		t.Errorf("message 2: %v %v", m, err)
	}
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}

	c = reopened(t, c)
	if err := put(c, textMsg(2, "edited, and longer than the tail the journal remembers")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Change(nil, []int64{3}); err != nil {
		t.Fatal(err)
	}
	after := resultFile(t, c)
	sameBytes(t, resultFile(t, reopened(t, c)), after)
	checkWhole(t, c, 1, 2)
}

// TestReadOnlyWhileWriting is the app or a read command, a ReadOnly store of
// its own, loading a chat while sync appends to it: no lock is shared, so the
// file can grow while it is read. A load then may fail, to be tried again,
// but never takes more than the size it measured.
func TestReadOnlyWhileWriting(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := openStore(t, root)
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	ro, err := Open(Options{Root: root, Location: utc, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	const n = 60
	done := make(chan struct{})
	go func() {
		defer close(done)
		for id := int64(1); id <= n; id++ {
			if err := put(c, textMsg(id, strings.Repeat("words ", 2000))); err != nil {
				t.Error(err)
				return
			}
			if id%3 == 0 {
				os.Remove(s.indexPath(c.Peer())) // so the reader reads the file through
			}
		}
	}()
	for writing := true; writing; {
		select {
		case <-done:
			writing = false
		default:
		}
		ro.Chat(UserPeer(102)) // an error here is a file caught mid-write
	}
	rc, err := ro.Chat(UserPeer(102))
	if err != nil {
		t.Fatal(err)
	}
	if rc.Len() != n {
		t.Errorf("%d messages, want %d", rc.Len(), n)
	}
}

func TestReadOnly(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	if err := put(c, textMsg(1, "one")); err != nil {
		t.Fatal(err)
	}
	os.Remove(s.indexPath(c.Peer()))

	ro, err := Open(Options{Root: root, Location: utc, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	rc, err := ro.Chat(UserPeer(102))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := rc.Message(1); err != nil || m.PlainText() != "one" {
		t.Error(m, err)
	}
	if exists(s.indexPath(c.Peer())) {
		t.Error("a read-only store wrote the index")
	}
	if err := put(rc, textMsg(2, "two")); !errors.Is(err, ErrReadOnly) {
		t.Error(err)
	}
	// It follows what the writer does: an append, then a rewrite.
	if err := put(c, textMsg(2, "two")); err != nil {
		t.Fatal(err)
	}
	if m, err := rc.Message(2); err != nil || m.PlainText() != "two" {
		t.Error(m, err)
	}
	if err := put(c, textMsg(1, "one, edited")); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(ids(t, rc)); got != "[1 2]" {
		t.Error(got)
	}
	if m, err := rc.Message(1); err != nil || m.PlainText() != "one, edited" {
		t.Error(m, err)
	}
	if _, _, err := ro.EnsureChat(UserPeer(5), ChatPersonal, "New", ""); !errors.Is(err, ErrReadOnly) {
		t.Error(err)
	}
}

func TestMediaPaths(t *testing.T) {
	s := openStore(t, t.TempDir())
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	date := time.Unix(1735151405, 0) // 2024-12-25 18:30:05 UTC
	touch := func(rel string) {
		t.Helper()
		path := filepath.Join(c.Dir(), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	touch("photos/photo_7@01-01-2024_00-00-00.jpg") // from an earlier run
	touch("files/report.final.pdf")

	for _, tc := range []struct{ got, want string }{
		{c.PhotoPath(date), "photos/photo_8@25-12-2024_18-30-05.jpg"},
		{c.PhotoPath(date), "photos/photo_9@25-12-2024_18-30-05.jpg"},
		{c.FilePath(MediaFile{Name: "report.final.pdf"}), "files/report (1).final.pdf"},
		{c.FilePath(MediaFile{Name: "report.final.pdf"}), "files/report (2).final.pdf"},
		{c.FilePath(MediaFile{Name: "README"}), "files/README"},
		{c.FilePath(MediaFile{Name: "README"}), "files/README (1)"},
		{c.FilePath(MediaFile{Name: "a/b:c?.txt"}), "files/a_b_c_.txt"},
		{c.FilePath(MediaFile{Name: "sticker.webp", Sticker: true}), "stickers/sticker.webp"},
		{c.FilePath(MediaFile{Name: "sticker.webp", Sticker: true}), "stickers/sticker (1).webp"},
		{c.FilePath(MediaFile{Voice: true, Date: date}), "voice_messages/audio_1@25-12-2024_18-30-05.ogg"},
		{c.FilePath(MediaFile{Voice: true, Date: date, Ext: ".mp3"}), "voice_messages/audio_2@25-12-2024_18-30-05.mp3"},
		{c.FilePath(MediaFile{Video: true, Date: date, Ext: ".mp4"}), "video_files/video_1@25-12-2024_18-30-05.mp4"},
		{c.FilePath(MediaFile{Video: true, Date: date}), "video_files/video_2@25-12-2024_18-30-05.mov"},
		{c.FilePath(MediaFile{Video: true, Animated: true, Name: "tide.mp4"}), "animations/tide.mp4"},
		{c.FilePath(MediaFile{Video: true, Animated: true, Date: date, Ext: ".mp4"}), "animations/video_3@25-12-2024_18-30-05.mp4"},
		{c.FilePath(MediaFile{Video: true, Sticker: true, Date: date, Ext: ".webm"}), "stickers/video_4@25-12-2024_18-30-05.webm"},
		{c.FilePath(MediaFile{Animated: true, Name: "tide.gif"}), "animations/tide.gif"},
		{c.FilePath(MediaFile{Round: true, Date: date, Ext: ".mp4"}), "round_video_messages/file_1@25-12-2024_18-30-05.mp4"},
		{c.FilePath(MediaFile{Date: date}), "files/file_2@25-12-2024_18-30-05.unknown"},
		{c.ContactPath(), "contacts/contact_1.vcard"},
		{c.ContactPath(), "contacts/contact_2.vcard"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

// TestConcurrent runs a writer per chat with readers beside them; the race
// detector and the final contents are the check.
func TestConcurrent(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir())
	a := newChat(t, s, UserPeer(1), ChatPersonal, "Ada Park")
	b := newChat(t, s, UserPeer(2), ChatPersonal, "Sam Lee")
	const n = 30
	var wg sync.WaitGroup
	for _, c := range []*Chat{a, b} {
		wg.Go(func() {
			for id := int64(1); id <= n; id++ {
				if err := put(c, textMsg(id, "live")); err != nil {
					t.Error(err)
					return
				}
				switch {
				case id%10 == 0:
					if err := put(c, textMsg(id/2, "edited")); err != nil {
						t.Error(err)
					}
				case id%15 == 7:
					if _, err := c.Change(nil, []int64{id - 1}); err != nil {
						t.Error(err)
					}
					if err := put(c, textMsg(id-1, "back")); err != nil {
						t.Error(err)
					}
				}
			}
		})
		for range 3 {
			wg.Go(func() {
				for range 15 {
					last := int64(0)
					for m, err := range c.Messages() {
						if err != nil {
							t.Error(err)
							return
						}
						if m.ID <= last {
							t.Errorf("message %d after %d", m.ID, last)
						}
						last = m.ID
					}
					if _, upper, ok := c.Bounds(); ok {
						if _, err := c.Message(upper); err != nil && !errors.Is(err, ErrNotFound) {
							t.Error(err)
						}
					}
					s.FindMessage(n + 1)
				}
			})
		}
	}
	wg.Wait()
	for _, c := range []*Chat{a, b} {
		if c.Len() != n {
			t.Errorf("%d messages, want %d", c.Len(), n)
		}
		if _, err := ParseValue(resultFile(t, c), 0); err != nil {
			t.Error(err)
		}
	}
}

// TestBigMessageAndBuffers reads a file whose messages are larger than the
// scanner's buffer and whose strings end exactly where a read does.
func TestBigMessageAndBuffers(t *testing.T) {
	t.Parallel()
	s := openStore(t, t.TempDir())
	c := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	var want []int64
	var batch []*Message
	for id := int64(1); id <= 40; id++ {
		// Backslashes and quotes at every offset relative to the buffer.
		text := strings.Repeat(`\"`, 3000+int(id)) + strings.Repeat("é", 20000*int(id%3))
		batch = append(batch, textMsg(id, text))
		want = append(want, id)
	}
	batch = append(batch, textMsg(41, strings.Repeat("big ", 300000)))
	if err := put(c, batch...); err != nil {
		t.Fatal(err)
	}
	checkWhole(t, c, append(want, 41)...)
	if m, err := reopened(t, c).Message(41); err != nil || len(m.PlainText()) != 1200000 {
		t.Error(err)
	}
}

func TestValueRoundTrip(t *testing.T) {
	for _, in := range []string{
		`"a\/b é é 🚢 \b\f"`, // read; written the export's way
		`{"a":1,"b":[true,null,-1.5e3]}`,
		"[\n]",
		"{\n \"k\": [\n  1,\n  {\n   \"x\": \"y\"\n  }\n ]\n}",
	} {
		v, err := ParseValue([]byte(in), 0)
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		want := in
		if strings.HasPrefix(in, `"a\/b`) {
			want = "\"a/b é é 🚢 \\u0008\\u000C\""
		}
		if got := string(v.AppendJSON(nil, 0)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	for _, bad := range []string{``, `{`, `{"a":}`, `[1,]x`, `"abc`, `{"a":1}}`, `nul`, `"\x"`, strings.Repeat("[", 1000)} {
		if _, err := ParseValue([]byte(bad), 0); err == nil {
			t.Errorf("%q was read as JSON", bad)
		}
	}
}

// TestDecodeRefusesWrongShapes: a key holding another kind of value than
// Telegram Desktop writes is an error, not a silent loss; the chat keeps
// such a message as it is and still reads the others.
func TestDecodeRefusesWrongShapes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Sam Lee")
	os.MkdirAll(dir, 0o700)
	odd := "{\n \"name\": \"Sam Lee\",\n \"type\": \"personal_chat\",\n \"id\": 102,\n \"messages\": [\n" +
		"  {\n   \"id\": 1,\n   \"type\": \"message\",\n   \"date\": \"2024-12-25T00:01:00\",\n   \"date_unixtime\": \"1735084860\",\n   \"file_size\": \"large\",\n   \"file\": \"files/a.txt\",\n   \"text\": \"\",\n   \"text_entities\": []\n  },\n" +
		"  {\n   \"id\": 2,\n   \"type\": \"message\",\n   \"date\": \"2024-12-25T00:02:00\",\n   \"date_unixtime\": \"1735084920\",\n   \"text\": \"fine\",\n   \"text_entities\": [\n    {\n     \"type\": \"plain\",\n     \"text\": \"fine\"\n    }\n   ]\n  }\n ]\n}"
	if err := os.WriteFile(filepath.Join(dir, ResultFile), []byte(odd), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := openStore(t, root).Chat(UserPeer(102))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Message(1); err == nil || !strings.Contains(err.Error(), "file_size") {
		t.Errorf("message 1: %v", err)
	}
	var good, bad int
	for m, err := range c.Messages() {
		if err != nil {
			bad++
		} else if m.PlainText() == "fine" {
			good++
		}
	}
	if good != 1 || bad != 1 {
		t.Errorf("%d read, %d refused", good, bad)
	}
	if err := put(c, textMsg(3, "three")); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(resultFile(t, c), []byte(odd[:len(odd)-len(closeTail)])) {
		t.Error("the odd message was changed")
	}

	// A file out of order is refused whole, with the reason.
	if err := os.WriteFile(filepath.Join(dir, ResultFile), []byte("{\n \"name\": \"Sam Lee\",\n \"type\": \"personal_chat\",\n \"id\": 102,\n \"messages\": [\n  {\n   \"id\": 2\n  },\n  {\n   \"id\": 1\n  }\n ]\n}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openStore(t, root).Chat(UserPeer(102)); err == nil || !strings.Contains(err.Error(), "ascending") {
		t.Errorf("out of order: %v", err)
	}
}

// TestOldExportKeepsItsShape: exports from before "date_unixtime",
// "text_entities" and the file sizes existed read fine, and a changed
// message does not grow the keys it never had.
func TestOldExportKeepsItsShape(t *testing.T) {
	old := "{\n   \"id\": 9,\n   \"type\": \"message\",\n   \"date\": \"2019-07-12T16:55:32\",\n   \"from\": \"Sam Lee\",\n   \"from_id\": 102,\n   \"photo\": \"photos/photo_1@12-07-2019_16-55-32.jpg\",\n   \"width\": 10,\n   \"height\": 20,\n   \"text\": [\n    \"See \",\n    {\n     \"type\": \"pre\",\n     \"text\": \"this\"\n    }\n   ]\n  }"
	if _, err := DecodeMessage([]byte(old), utc); err == nil {
		t.Fatal("a numeric from_id was read as a peer")
	}
	old = strings.Replace(old, `"from_id": 102`, `"from_id": "user102"`, 1)
	m, err := DecodeMessage([]byte(old), utc)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Date.Equal(time.Date(2019, 7, 12, 16, 55, 32, 0, utc)) || m.PlainText() != "See this" {
		t.Errorf("read wrongly: %+v", m)
	}
	if got := string(m.Encode(utc)); got != old {
		t.Errorf("got %s", got)
	}
	m.Reactions = []Reaction{{Type: "emoji", Count: 1, Emoji: "⚓"}}
	want := strings.TrimSuffix(old, "\n  }") + ",\n   \"reactions\": [\n     {\n      \"type\": \"emoji\",\n      \"count\": 1,\n      \"emoji\": \"⚓\"\n     }\n    ]\n  }"
	if got := string(m.Encode(utc)); got != want {
		t.Errorf("got %s", got)
	}
}

// TestDatesKeepTheirZone: a message written in one zone and touched in
// another keeps the local time it was written with; a new date is written
// in the zone of the day.
func TestDatesKeepTheirZone(t *testing.T) {
	lisbon, err := time.LoadLocation("Europe/Lisbon")
	if err != nil {
		t.Skip(err)
	}
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Skip(err)
	}
	summer := time.Date(2024, 7, 1, 12, 0, 0, 0, time.UTC)
	raw := textMsg(1, "hi")
	raw.Date = summer
	written := raw.Encode(lisbon)
	if !bytes.Contains(written, []byte(`"date": "2024-07-01T13:00:00"`)) {
		t.Fatalf("%s", written)
	}
	m, err := DecodeMessage(written, tokyo)
	if err != nil || !m.Date.Equal(summer) {
		t.Fatal(m, err)
	}
	m.Edited = summer.Add(time.Hour)
	got := m.Encode(tokyo)
	for _, want := range []string{`"date": "2024-07-01T13:00:00"`, `"edited": "2024-07-01T22:00:00"`, `"edited_unixtime": "1719838800"`} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestRawDateUnix(t *testing.T) {
	m := textMsg(7, `"date_unixtime": "9999999999"`)
	m.Date = time.Unix(1719838800, 0).UTC()
	if got, ok := RawDateUnix(m.Encode(utc)); !ok || got != 1719838800 {
		t.Fatalf("got (%d, %v), want (1719838800, true)", got, ok)
	}
	// Legacy export without date_unixtime falls back (ok=false).
	legacy := `{"id": 9, "type": "message", "date": "2019-07-12T16:55:32", "text": "\"date_unixtime\": \"123\""}`
	if _, ok := RawDateUnix([]byte(legacy)); ok {
		t.Fatalf("legacy export without top-level date_unixtime returned ok=true")
	}
	// Nested object containing date_unixtime must not match top-level.
	nested := `{"id": 1, "meta": {"date": "2024-01-01T00:00:00", "date_unixtime": "1704067200"}, "text": "x"}`
	if _, ok := RawDateUnix([]byte(nested)); ok {
		t.Fatalf("nested date_unixtime returned ok=true")
	}
	// Reversed key order still works.
	reversed := `{"id": 1, "date_unixtime": "1719838800", "date": "2024-07-01T12:00:00"}`
	if got, ok := RawDateUnix([]byte(reversed)); !ok || got != 1719838800 {
		t.Fatalf("reversed keys: got (%d, %v), want (1719838800, true)", got, ok)
	}
}

func TestScannerBufferCappedToHint(t *testing.T) {
	for _, tc := range []struct {
		hint int64
		want int
	}{
		{0, minScannerBuf},
		{int64(len(closeTail)), minScannerBuf},
		{5000, 5001},
		{maxScannerBuf, maxScannerBuf},
		{1 << 20, maxScannerBuf},
		{-1, maxScannerBuf},
	} {
		s := newScanner(strings.NewReader(""), 0, tc.hint)
		if len(s.buf) != tc.want {
			t.Errorf("newScanner(hint=%d): buf len = %d, want %d", tc.hint, len(s.buf), tc.want)
		}
	}
	// A scanner with a small initial hint still grows seamlessly when the value
	// exceeds it (for example a header longer than 4 KiB).
	longName := strings.Repeat("a", 8192)
	doc := fmt.Sprintf("{\n \"name\": %q,\n \"type\": \"personal_chat\",\n \"id\": 102,\n \"messages\": [\n ]\n}", longName)
	s := newScanner(strings.NewReader(doc), 0, minScannerBuf)
	end, err := s.header()
	if err != nil {
		t.Fatalf("header with small hint: %v", err)
	}
	if hdr, err := parseHead([]byte(doc[:end])); err != nil || hdr.Name != longName {
		t.Fatalf("parseHead: %+v %v", hdr, err)
	}
}
