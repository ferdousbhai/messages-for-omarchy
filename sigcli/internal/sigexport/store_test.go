package sigexport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigjson"
)

const t0 = uint64(1764300000000)

func testInfo() *backuppb.BackupInfo {
	return &backuppb.BackupInfo{Version: 1, BackupTimeMs: t0, MediaRootBackupKey: bytes.Repeat([]byte{9}, 32), CurrentAppVersion: "sigcli test"}
}

// head is the least a valid export has (account data, the account itself,
// the "all chats" folder), a contact and a chat with them.
func head() []*backuppb.Frame {
	contact := &backuppb.Contact{
		Aci: bytes.Repeat([]byte{2}, 16), ProfileGivenName: new("Sam"), ProfileSharing: true,
		Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
	}
	sk := Skeleton(bytes.Repeat([]byte{1}, 32), "Ada", "")
	sk[2].GetChatFolder().Id = bytes.Repeat([]byte{3}, 16)
	return []*backuppb.Frame{
		sk[0], sk[1],
		{Item: &backuppb.Frame_Recipient{Recipient: &backuppb.Recipient{Id: 2, Destination: &backuppb.Recipient_Contact{Contact: contact}}}},
		{Item: &backuppb.Frame_Chat{Chat: &backuppb.Chat{Id: 1, RecipientId: 2}}},
		sk[2],
	}
}

func msg(sent uint64, body string) *backuppb.ChatItem {
	return &backuppb.ChatItem{
		ChatId: 1, AuthorId: 2, DateSent: sent,
		DirectionalDetails: &backuppb.ChatItem_Incoming{Incoming: &backuppb.ChatItem_IncomingMessageDetails{DateReceived: sent + 1, DateServerSent: new(sent)}},
		Item:               &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{Text: &backuppb.Text{Body: body}}},
	}
}

func open(t testing.TB, root string, noClone bool) *Store {
	t.Helper()
	s, err := Open(Options{Root: root, NoClone: noClone, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// testDir is a scratch folder: under SIGCLI_TEST_DIR when that is set (to
// run the tests on a filesystem with reflinks, which /tmp often is not).
func testDir(t testing.TB) string {
	t.Helper()
	base := os.Getenv("SIGCLI_TEST_DIR")
	if base == "" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp(base, "sigexport-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newStore(t testing.TB, noClone bool) *Store {
	t.Helper()
	s := open(t, filepath.Join(testDir(t), "+15550100"), noClone)
	if err := s.Create(testInfo(), head()); err != nil {
		t.Fatal(err)
	}
	return s
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t testing.TB, s *Store) string {
	t.Helper()
	b, err := os.ReadFile(s.MainPath())
	must(t, err)
	return string(b)
}

// rendered is the file libsignal's exporter writes for these frames in one
// go: what the store's file must equal, however it got there.
func rendered(t testing.TB, frames []*backuppb.Frame) string {
	t.Helper()
	first, err := sigjson.InfoLine(testInfo())
	must(t, err)
	lines, err := sigjson.Lines(frames)
	must(t, err)
	out := first + "\n"
	for _, l := range lines {
		if l != "" {
			out += l + "\n"
		}
	}
	return out
}

func items(its ...*backuppb.ChatItem) []*backuppb.Frame {
	var out []*backuppb.Frame
	for _, it := range its {
		out = append(out, &backuppb.Frame{Item: &backuppb.Frame_ChatItem{ChatItem: it}})
	}
	return out
}

func valid(t testing.TB, path string) {
	t.Helper()
	problems, err := VerifyFile(path)
	if err != nil || len(problems) > 0 {
		t.Fatalf("libsignal's validator: %v %v", problems, err)
	}
}

func TestCreateAppendReopen(t *testing.T) {
	s := newStore(t, false)
	a, b := msg(t0+1, "Tide's at six"), msg(t0+2, "Bring the lamp 🏮")
	for _, it := range []*backuppb.ChatItem{a, b} {
		if ok, err := s.Append(it); err != nil || !ok {
			t.Fatalf("append: %v %v", ok, err)
		}
	}
	// Delivered twice: written once.
	if ok, err := s.Append(msg(t0+2, "Bring the lamp 🏮")); err != nil || ok {
		t.Errorf("a repeated message was written again: %v %v", ok, err)
	}
	// A disappearing message is never written, started or not.
	gone := msg(t0+3, "burn after reading")
	gone.ExpiresInMs = new(uint64(60_000))
	if ok, err := s.Append(gone); err != nil || ok || s.Has(ItemKey{2, t0 + 3}) {
		t.Errorf("a disappearing message was stored: %v %v", ok, err)
	}
	want := rendered(t, append(head(), items(a, b)...))
	if got := read(t, s); got != want {
		t.Errorf("file\n got: %s\nwant: %s", got, want)
	}
	if strings.Contains(read(t, s), "burn after reading") {
		t.Error("the disappearing message's text is in the file")
	}
	if meta, _ := os.ReadFile(filepath.Join(s.Root(), MetadataFile)); string(meta) != `{"version":1}` {
		t.Errorf("metadata.json: %q", meta)
	}
	valid(t, s.MainPath())
	must(t, s.Close())

	r := open(t, s.Root(), false)
	if !r.Has(ItemKey{2, t0 + 1}) || !r.Has(ItemKey{2, t0 + 2}) || r.SelfID() != 1 {
		t.Error("the index was not rebuilt from the file")
	}
	chats := r.Chats()
	if len(chats) != 1 || chats[0].Items != 2 || chats[0].Last != t0+2 {
		t.Errorf("chats: %+v", chats)
	}
	if got, ok := r.ChatOf(2); !ok || got.Id != 1 {
		t.Errorf("the contact's chat: %v %v", got, ok)
	}
	// What comes late may be appended: a new contact, their chat, a message.
	id, err := r.AddRecipient(&backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
		Aci: bytes.Repeat([]byte{4}, 16), Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
	}}})
	must(t, err)
	chat, err := r.AddChat(&backuppb.Chat{RecipientId: id})
	must(t, err)
	if id != 3 || chat != 2 {
		t.Errorf("new ids %d, %d", id, chat)
	}
	late := msg(t0+9, "ahoy")
	late.ChatId, late.AuthorId = chat, id
	if ok, err := r.Append(late); err != nil || !ok {
		t.Fatal(ok, err)
	}
	valid(t, r.MainPath())
}

func TestFilesAndFoldersArePrivate(t *testing.T) {
	s := newStore(t, false)
	s.Append(msg(t0+1, "x"))
	s.UpdateItem(ItemKey{2, t0 + 1}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		it.GetIncoming().Read = true
		return it, nil
	})
	must(t, s.Flush(true))
	tmp, _ := s.TempDir()
	f := filepath.Join(tmp, "dl")
	os.WriteFile(f, []byte("data"), 0o644)
	if _, err := s.PutMedia(f, bytes.Repeat([]byte{0xab}, 32), "jpeg"); err != nil {
		t.Fatal(err)
	}
	filepath.WalkDir(s.Root(), func(path string, d fs.DirEntry, err error) error {
		must(t, err)
		st, _ := d.Info()
		want := fs.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s is %04o, want %04o", path, st.Mode().Perm(), want)
		}
		return nil
	})
}

// edits applies one of each kind of change to five messages and returns
// the frames the file must then equal.
func edits(t testing.TB, s *Store) []*backuppb.Frame {
	t.Helper()
	orig := []*backuppb.ChatItem{msg(t0+1, "one"), msg(t0+2, "two"), msg(t0+3, "three"), msg(t0+4, "four"), msg(t0+5, "five")}
	for _, it := range orig {
		if ok, err := s.Append(it); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	upd := func(sent uint64, fn func(it *backuppb.ChatItem) *backuppb.ChatItem) {
		t.Helper()
		found, err := s.UpdateItem(ItemKey{2, sent}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) { return fn(it), nil })
		if err != nil || !found {
			t.Fatalf("update %d: %v %v", sent, found, err)
		}
	}
	react := func(it *backuppb.ChatItem) *backuppb.ChatItem {
		std := it.GetStandardMessage()
		std.Reactions = append(std.Reactions, &backuppb.Reaction{Emoji: "🌊", AuthorId: 1, SentTimestamp: t0 + 50})
		return it
	}
	edit := func(it *backuppb.ChatItem) *backuppb.ChatItem {
		old := msg(it.DateSent, it.GetStandardMessage().GetText().GetBody())
		it.Revisions = append(it.Revisions, old)
		it.DateSent = t0 + 60
		it.GetStandardMessage().Text.Body = "two, corrected at some length so that the line grows"
		return it
	}
	del := func(it *backuppb.ChatItem) *backuppb.ChatItem {
		it.Item = &backuppb.ChatItem_RemoteDeletedMessage{RemoteDeletedMessage: &backuppb.RemoteDeletedMessage{}}
		return it
	}
	readIt := func(it *backuppb.ChatItem) *backuppb.ChatItem { it.GetIncoming().Read = true; return it }
	upd(t0+1, react)
	upd(t0+2, edit)
	upd(t0+3, del)
	upd(t0+4, func(*backuppb.ChatItem) *backuppb.ChatItem { return nil }) // deleted for me
	upd(t0+5, readIt)
	// A second change to a line still queued builds on the first, and an
	// edited message answers to its new time as well as its old.
	upd(t0+60, react)
	upd(t0+2, readIt)
	return items(react(orig[0]), readIt(react(edit(orig[1]))), del(orig[2]), readIt(orig[4]))
}

func TestChangesAreFoldedIn(t *testing.T) {
	for _, noClone := range []bool{false, true} {
		t.Run(fmt.Sprintf("noClone=%v", noClone), func(t *testing.T) {
			s := newStore(t, noClone)
			before := read(t, s)
			final := edits(t, s)
			// Queued and durable, but main.jsonl is still as it was (plus
			// the five appends), whole and valid.
			if s.Pending() != 5 {
				t.Errorf("pending %d", s.Pending())
			}
			if !strings.HasPrefix(read(t, s), before) {
				t.Error("the head of the file changed before the fold")
			}
			valid(t, s.MainPath())
			if it, ok, err := s.Item(ItemKey{2, t0 + 60}); err != nil || !ok || len(it.Revisions) != 1 || !it.GetIncoming().Read {
				t.Errorf("the store does not answer with the queued version: %v %v %v", it, ok, err)
			}
			if _, ok, _ := s.Item(ItemKey{2, t0 + 4}); ok {
				t.Error("a message to be removed is still answered")
			}

			must(t, s.MaybeFold(time.Now()))
			if s.Pending() != 5 {
				t.Error("folded before the queue was quiet")
			}
			must(t, s.MaybeFold(time.Now().Add(FoldQuiet+time.Second)))
			want := rendered(t, append(head(), final...))
			if got := read(t, s); got != want {
				t.Errorf("after the fold\n got: %s\nwant: %s", got, want)
			}
			if s.Pending() != 0 {
				t.Errorf("pending after the fold: %d", s.Pending())
			}
			if noClone && s.cloned {
				t.Error("cloned though told not to")
			}
			t.Logf("the fold cloned the file: %v", s.cloned)
			if q, _ := os.ReadFile(s.MetaPath(pendingFile)); len(q) != 0 {
				t.Errorf("the queue was not emptied: %s", q)
			}
			valid(t, s.MainPath())
			if s.Has(ItemKey{2, t0 + 4}) || !s.Has(ItemKey{2, t0 + 5}) || s.Chats()[0].Items != 4 {
				t.Error("the index does not match the folded file")
			}
			// The index still finds every line where it now is.
			found, err := s.UpdateItem(ItemKey{2, t0 + 5}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
				if it.GetStandardMessage().GetText().GetBody() != "five" {
					t.Errorf("offset of the last line is off: got %v", it)
				}
				return it, nil
			})
			if err != nil || !found {
				t.Fatal(found, err)
			}
			if ok, err := s.Append(msg(t0+70, "six")); err != nil || !ok {
				t.Fatal(ok, err)
			}
			must(t, s.Close())
			if got := read(t, s); got != want+rendered(t, items(msg(t0+70, "six")))[len(rendered(t, nil)):] {
				t.Errorf("after an append and close: %s", got)
			}
			r := open(t, s.Root(), noClone)
			if !r.Has(ItemKey{2, t0 + 2}) || !r.Has(ItemKey{2, t0 + 60}) {
				t.Error("an edited message is not found by both its times after reopening")
			}
		})
	}
}

// A crash at any step of a fold leaves main.jsonl whole and valid (the file
// before the changes, or after them), and opening the folder again finishes
// the job.
func TestFoldSurvivesACrashAtEveryStep(t *testing.T) {
	for _, noClone := range []bool{false, true} {
		for _, step := range []string{"clone", "write", "sync", "rename", "queue"} {
			t.Run(fmt.Sprintf("%s/noClone=%v", step, noClone), func(t *testing.T) {
				s := newStore(t, noClone)
				final := edits(t, s)
				must(t, s.UpdateRecipient(2, func(r *backuppb.Recipient) bool { r.GetContact().ProfileGivenName = new("Samira"); return true }))
				before := read(t, s)
				h := head()
				h[2].GetRecipient().GetContact().ProfileGivenName = new("Samira")
				after := rendered(t, append(h, final...))

				crash := errors.New("power cut")
				s.fail = func(at string) error {
					if at == step {
						return crash
					}
					return nil
				}
				if err := s.Flush(true); !errors.Is(err, crash) {
					t.Fatalf("flush: %v", err)
				}
				got := read(t, s)
				if step == "queue" {
					if got != after {
						t.Errorf("after the rename the file is not the new one:\n%s", got)
					}
				} else if got != before {
					t.Errorf("before the rename the file is not the old one:\n%s", got)
				}
				valid(t, s.MainPath())
				// The process is gone; the files stay as they are.
				s.f.Close()
				s.f = nil

				r := open(t, s.Root(), noClone)
				if got := read(t, r); got != after {
					t.Errorf("after reopening\n got: %s\nwant: %s", got, after)
				}
				if r.Pending() != 0 {
					t.Errorf("pending %d", r.Pending())
				}
				valid(t, r.MainPath())
				if _, err := os.Stat(r.MetaPath(foldFile)); err == nil {
					t.Error("the fold's half-made file was left behind")
				}
			})
		}
	}
}

func TestTornWritesAreDropped(t *testing.T) {
	s := newStore(t, false)
	s.Append(msg(t0+1, "one"))
	found, err := s.UpdateItem(ItemKey{2, t0 + 1}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		it.GetIncoming().Read = true
		return it, nil
	})
	if !found || err != nil {
		t.Fatal(found, err)
	}
	s.f.Close() // crash
	s.f = nil
	whole := read(t, s)
	for path, torn := range map[string]string{s.MainPath(): `{"chatItem":{"chatId":"1","auth`, s.MetaPath(pendingFile): `{"t":"item","a":2,"s":17643`} {
		f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		f.WriteString(torn)
		f.Close()
	}
	r := open(t, s.Root(), false)
	read1 := msg(t0+1, "one")
	read1.GetIncoming().Read = true
	if got, want := read(t, r), rendered(t, append(head(), items(read1)...)); got != want {
		t.Errorf("got: %s\nwant: %s (whole before: %s)", got, want, whole)
	}
	valid(t, r.MainPath())
}

// A queued change in the middle that can't be read is not a torn write: the
// queue is kept and the account does not open without it.
func TestAnUnreadableQueuedChangeIsNotDropped(t *testing.T) {
	s := newStore(t, false)
	if _, err := s.Append(msg(t0+1, "one")); err != nil {
		t.Fatal(err)
	}
	s.f.Close() // crash
	s.f = nil
	queue := s.MetaPath(pendingFile)
	const content = "{\"t\":\"item\",\n{\"t\":\"item\",\"a\":2"
	must(t, os.WriteFile(queue, []byte(content), 0o600))
	if _, err := Open(Options{Root: s.Root()}); err == nil || !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), queue) {
		t.Errorf("err = %v, want one naming the file and the line", err)
	}
	if got, _ := os.ReadFile(queue); string(got) != content {
		t.Errorf("the queue was changed to %q", got)
	}
}

// A read-only look beside a running sync changes nothing, and takes a line
// still being written for not there yet.
func TestReadOnly(t *testing.T) {
	s := newStore(t, false)
	s.Append(msg(t0+1, "one"))
	s.f.WriteString(`{"chatItem":{"chatId":"1"`)
	before := read(t, s)
	r, err := Open(Options{Root: s.Root(), ReadOnly: true})
	must(t, err)
	defer r.Close()
	if !r.Has(ItemKey{2, t0 + 1}) || len(r.Recipients()) != 2 {
		t.Error("did not read the file")
	}
	if ok, err := r.Append(msg(t0+2, "two")); err == nil || ok {
		t.Error("appended through a read-only store")
	}
	must(t, r.Close())
	if read(t, s) != before {
		t.Error("a read-only open changed the file")
	}
	ro, err := Open(Options{Root: filepath.Join(t.TempDir(), "none"), ReadOnly: true})
	must(t, err)
	if ro.Exists() {
		t.Error("a folder that is not there exists")
	}
	if _, err := os.Stat(ro.Root()); err == nil {
		t.Error("a read-only open made the folder")
	}
}

func TestHeadChangesWait(t *testing.T) {
	s := newStore(t, false)
	s.Append(msg(t0+1, "one"))
	before := read(t, s)
	must(t, s.UpdateRecipient(2, func(r *backuppb.Recipient) bool { r.GetContact().ProfileGivenName = new("Samira"); return true }))
	must(t, s.UpdateChat(1, func(c *backuppb.Chat) bool { c.MuteUntilMs = new(t0 * 2); c.Archived = true; return true }))
	must(t, s.UpdateAccount(func(a *backuppb.AccountData) bool { a.GivenName = "Ada L."; return true }))
	// Unchanged is not a change.
	must(t, s.UpdateChat(1, func(c *backuppb.Chat) bool { c.Archived = true; return true }))
	if s.Pending() != 3 {
		t.Fatalf("pending %d", s.Pending())
	}
	if r, _ := s.Recipient(2); r.GetContact().GetProfileGivenName() != "Samira" {
		t.Error("the store does not answer with the new name at once")
	}
	if c, _ := s.Chat(1); !c.Archived || s.Account().GivenName != "Ada L." {
		t.Error("the store does not answer with the new chat and account at once")
	}
	now := time.Now()
	must(t, s.MaybeFold(now.Add(FoldLatest+time.Minute)))
	if read(t, s) != before || s.Pending() != 3 {
		t.Error("head changes were folded before their time")
	}
	// A message's change is folded meanwhile; the head changes stay queued.
	s.UpdateItem(ItemKey{2, t0 + 1}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) { it.GetIncoming().Read = true; return it, nil })
	must(t, s.MaybeFold(now.Add(FoldQuiet+time.Second)))
	if s.Pending() != 3 || !strings.Contains(read(t, s), `"read":true`) || strings.Contains(read(t, s), "Samira") {
		t.Errorf("pending %d; file: %s", s.Pending(), read(t, s))
	}
	if q, _ := os.ReadFile(s.MetaPath(pendingFile)); bytes.Count(q, []byte("\n")) != 3 {
		t.Errorf("the queue should keep the three head changes: %s", q)
	}
	must(t, s.MaybeFold(now.Add(HeadEvery+time.Second)))
	h := head()
	h[0].GetAccount().GivenName = "Ada L."
	h[2].GetRecipient().GetContact().ProfileGivenName = new("Samira")
	h[3].GetChat().MuteUntilMs, h[3].GetChat().Archived = new(t0*2), true
	one := msg(t0+1, "one")
	one.GetIncoming().Read = true
	if got, want := read(t, s), rendered(t, append(h, items(one)...)); got != want {
		t.Errorf("got: %s\nwant: %s", got, want)
	}
	valid(t, s.MainPath())
	// And a message is still found after every line before it moved.
	if it, ok, err := s.Item(ItemKey{2, t0 + 1}); err != nil || !ok || it.GetStandardMessage().GetText().GetBody() != "one" {
		t.Errorf("%v %v %v", it, ok, err)
	}
}

// The frames a phone sends at link time go into the file as they are:
// libsignal's own vector comes out as libsignal's own expected export.
func TestImportWritesThePhonesFramesUntouched(t *testing.T) {
	bin, err := os.ReadFile("../sigjson/testdata/canonical-backup.binproto")
	must(t, err)
	want, err := os.ReadFile("../sigjson/testdata/canonical-backup.takeout-export.expected.jsonl")
	must(t, err)
	next := func() []byte {
		n, w := binary.Uvarint(bin)
		chunk := bin[w : w+int(n)]
		bin = bin[w+int(n):]
		return chunk
	}
	info, err := sigjson.ParseInfo(bytes.SplitN(want, []byte("\n"), 2)[0])
	must(t, err)
	next() // the vector's BackupInfo
	s := open(t, filepath.Join(t.TempDir(), "acct"), false)
	must(t, s.Import(info, func() ([]byte, error) {
		if len(bin) == 0 {
			return nil, io.EOF
		}
		return next(), nil
	}))
	// (libsignal's fixture has no newline after its last line; the apps,
	// and sigcli, write one after every line.)
	if got := read(t, s); got != string(want)+"\n" {
		t.Errorf("got: %s\nwant: %s", got, want)
	}
	if s.SelfID() == 0 || len(s.Recipients()) != 7 {
		t.Errorf("the imported file was not indexed (self=%d recipients=%d)", s.SelfID(), len(s.Recipients()))
	}
	if err := s.Import(info, func() ([]byte, error) { return nil, io.EOF }); err == nil {
		t.Error("a second import replaced the file")
	}
	// An import that fails part way leaves no file.
	s2 := open(t, filepath.Join(t.TempDir(), "acct"), false)
	if err := s2.Import(info, func() ([]byte, error) { return nil, errors.New("cut off") }); err == nil || s2.Exists() {
		t.Error("a failed import left a file")
	}
	if _, err := os.Stat(s2.MainPath()); err == nil {
		t.Error("a failed import left a main.jsonl")
	}
}

func TestMedia(t *testing.T) {
	for _, c := range []struct{ name, ctype, want string }{
		{"IMG_0001.JPG", "image/jpeg", "JPG"}, {"", "image/jpeg", "jpeg"}, {"notes", "text/x-signal-plain", "txt"},
		{"a.tar.gz", "application/gzip", "gz"}, {"", "application/x-tar", "tar"}, {"", "audio/aac", "aac"},
		{"", "text/plain", ""}, {"weird.", "video/mp4", "mp4"}, {"", "", ""},
		// As Desktop: a dangerous type is never an extension, and a name
		// that only starts with a dot has none.
		{"setup.exe", "application/x-msdownload", "msdownload"}, {"run.JS", "text/javascript", ""},
		{"", "application/x-msi", ""}, {".bashrc", "text/plain", ""}, {"..x", "", "x"},
	} {
		if got := Extension(c.name, c.ctype); got != c.want {
			t.Errorf("Extension(%q, %q) = %q, want %q", c.name, c.ctype, got, c.want)
		}
	}
	s := newStore(t, false)
	hash := append([]byte{0xab, 0xcd}, bytes.Repeat([]byte{1}, 30)...)
	if _, ok := s.MediaFile(hash); ok {
		t.Error("found a file that is not there")
	}
	tmp, err := s.TempDir()
	must(t, err)
	f := filepath.Join(tmp, "x")
	os.WriteFile(f, []byte("photo"), 0o600)
	path, err := s.PutMedia(f, hash, "jpeg")
	must(t, err)
	if rel, _ := filepath.Rel(s.Root(), path); rel != "files/ab/abcd"+strings.Repeat("01", 30)+".jpeg" {
		t.Errorf("path %s", rel)
	}
	if got, ok := s.MediaFile(hash); !ok || got != path {
		t.Errorf("MediaFile: %s %v", got, ok)
	}
	// The same content again (another app's extension): the first is kept.
	os.WriteFile(f, []byte("photo"), 0o600)
	if again, err := s.PutMedia(f, hash, "jpg"); err != nil || again != path {
		t.Errorf("%s %v", again, err)
	}
}

// A line may only name recipients that come before it. Someone who appears
// in the file only after a message (they never wrote before) and then
// reacts to that message has their recipient line moved up in front of it,
// whether or not that line has a change of its own waiting.
func TestALateRecipientIsMovedAheadOfTheLineThatNamesIt(t *testing.T) {
	for _, noClone := range []bool{false, true} {
		for _, renamed := range []bool{false, true} {
			s := newStore(t, noClone)
			one, two, three := msg(t0+1, "one"), msg(t0+2, "two"), msg(t0+3, "three")
			for _, it := range []*backuppb.ChatItem{one, two} {
				s.Append(it)
			}
			late := &backuppb.Recipient{Destination: &backuppb.Recipient_Contact{Contact: &backuppb.Contact{
				Aci: bytes.Repeat([]byte{5}, 16), ProfileGivenName: new("Noor"), Registration: &backuppb.Contact_Registered_{Registered: &backuppb.Contact_Registered{}},
			}}}
			id, err := s.AddRecipient(late)
			must(t, err)
			s.Append(three)
			if renamed {
				must(t, s.UpdateRecipient(id, func(r *backuppb.Recipient) bool { r.GetContact().ProfileGivenName = new("Noor H."); return true }))
				late.GetContact().ProfileGivenName = new("Noor H.")
			}
			react := func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
				std := it.GetStandardMessage()
				std.Reactions = append(std.Reactions, &backuppb.Reaction{Emoji: "🌊", AuthorId: id, SentTimestamp: t0 + 9})
				return it, nil
			}
			for _, sent := range []uint64{t0 + 2, t0 + 3} { // one before the recipient's line, one after
				if found, err := s.UpdateItem(ItemKey{2, sent}, react); err != nil || !found {
					t.Fatal(found, err)
				}
			}
			must(t, s.Flush(false))
			react(two)
			react(three)
			want := rendered(t, append(head(), append(items(one), append([]*backuppb.Frame{{Item: &backuppb.Frame_Recipient{Recipient: late}}}, items(two, three)...)...)...))
			if got := read(t, s); got != want {
				t.Errorf("noClone=%v renamed=%v\n got: %s\nwant: %s", noClone, renamed, got, want)
			}
			valid(t, s.MainPath())
			if s.Pending() != 0 {
				t.Errorf("pending %d", s.Pending())
			}
			// The index knows where everything is now.
			must(t, s.UpdateRecipient(id, func(r *backuppb.Recipient) bool { r.GetContact().ProfileFamilyName = new("Haddad"); return true }))
			if found, err := s.UpdateItem(ItemKey{2, t0 + 3}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
				if it.GetStandardMessage().GetText().GetBody() != "three" {
					t.Errorf("the last line is not where the index says: %v", it)
				}
				return nil, ErrUnchanged
			}); err != nil || !found || s.Pending() != 1 {
				t.Errorf("%v %v, pending %d", found, err, s.Pending())
			}
			must(t, s.Close())
			valid(t, s.MainPath())
			r := open(t, s.Root(), noClone)
			if got, _ := r.Recipient(id); got.GetContact().GetProfileFamilyName() != "Haddad" {
				t.Errorf("after reopening: %v", got)
			}
		}
	}
}

// An append whose sync to disk fails is taken back, so the index never
// falls behind the file; if it cannot be taken back, the file is read
// again before the next write.
func TestAFailedSyncDoesNotLeaveTheIndexBehindTheFile(t *testing.T) {
	for _, truncFails := range []bool{false, true} {
		s := newStore(t, false)
		s.Append(msg(t0+1, "one"))
		disk := errors.New("disk trouble")
		s.fail = func(at string) error {
			if at == "append-sync" || (truncFails && at == "append-truncate") {
				return disk
			}
			return nil
		}
		if ok, err := s.Append(msg(t0+2, "two")); !errors.Is(err, disk) || ok {
			t.Fatalf("append: %v %v", ok, err)
		}
		s.fail = nil
		if strings.Contains(read(t, s), `"two"`) != truncFails {
			t.Errorf("truncFails=%v: the unacknowledged line: %s", truncFails, read(t, s))
		}
		// Delivered again, and then more: every line whole, each once.
		for i, body := range []string{"two", "three"} {
			if _, err := s.Append(msg(t0+2+uint64(i), body)); err != nil {
				t.Fatal(err)
			}
		}
		found, err := s.UpdateItem(ItemKey{2, t0 + 3}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
			it.GetIncoming().Read = true
			return it, nil
		})
		if err != nil || !found {
			t.Fatal(found, err)
		}
		must(t, s.Flush(true))
		three := msg(t0+3, "three")
		three.GetIncoming().Read = true
		if got, want := read(t, s), rendered(t, append(head(), items(msg(t0+1, "one"), msg(t0+2, "two"), three)...)); got != want {
			t.Errorf("truncFails=%v\n got: %s\nwant: %s", truncFails, got, want)
		}
		valid(t, s.MainPath())
	}
}

// A queue that cannot be read is not taken for an empty one: opening the
// folder fails, and the queue is left for when it can be read.
func TestAnUnreadableQueueIsNotAnEmptyOne(t *testing.T) {
	s := newStore(t, false)
	root := s.Root()
	queue := s.MetaPath(pendingFile)
	must(t, s.Close())
	must(t, os.RemoveAll(queue))
	must(t, os.Mkdir(queue, 0o700)) // reading it fails, with nothing read
	if r, err := Open(Options{Root: root}); err == nil {
		r.Close()
		t.Fatal("the folder opened over a queue that cannot be read")
	}
	if st, err := os.Stat(queue); err != nil || !st.IsDir() {
		t.Errorf("the queue was replaced: %v", err)
	}
}

// A change that leaves a message as it is queues nothing: the file is not
// rewritten for it.
func TestAChangeThatChangesNothingIsNotQueued(t *testing.T) {
	s := newStore(t, false)
	_, err := s.Append(msg(t0+1, "one"))
	must(t, err)
	found, err := s.UpdateItem(ItemKey{2, t0 + 1}, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) { return it, nil })
	if err != nil || !found || s.Pending() != 0 {
		t.Errorf("found %v, pending %d: %v", found, s.Pending(), err)
	}
	if q, _ := os.ReadFile(s.MetaPath(pendingFile)); len(q) != 0 {
		t.Errorf("the queue holds: %s", q)
	}
}

// UpdateItems updates several messages with one sync, skipping missing and
// unchanged ones.
func TestUpdateItemsBatchesChangesAndSkipsMissing(t *testing.T) {
	s := newStore(t, false)
	for i := uint64(1); i <= 3; i++ {
		if _, err := s.Append(msg(t0+i, fmt.Sprintf("m%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	keys := []ItemKey{{2, t0 + 1}, {2, t0 + 999}, {2, t0 + 2}, {2, t0 + 3}}
	err := s.UpdateItems(keys, func(it *backuppb.ChatItem) (*backuppb.ChatItem, error) {
		if it.DateSent == t0+2 {
			return nil, ErrUnchanged
		}
		it.GetIncoming().Read = true
		return it, nil
	})
	must(t, err)
	if got := s.Pending(); got != 2 {
		t.Fatalf("pending %d, want 2", got)
	}
	must(t, s.Flush(true))
	for _, tc := range []struct {
		sent uint64
		want bool
	}{{t0 + 1, true}, {t0 + 2, false}, {t0 + 3, true}} {
		it, ok, err := s.Item(ItemKey{2, tc.sent})
		if err != nil || !ok || it.GetIncoming().GetRead() != tc.want {
			t.Errorf("sent %d: read=%v ok=%v err=%v; want read=%v", tc.sent, it.GetIncoming().GetRead(), ok, err, tc.want)
		}
	}
	valid(t, s.MainPath())
}
