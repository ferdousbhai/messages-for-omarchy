package archive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const removeChat = "1@s.whatsapp.net"

// photoChat is a chat of five entries, three of them photos with their
// files in place: a, P1, c, P3, P4.
func photoChat(t *testing.T, root string) (*Archive, *Chat) {
	t.Helper()
	a, err := Open(Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	c, _, _ := a.EnsureChat(removeChat, "Dana", "dm", "")
	for i, id := range []string{"a", "P1", "c", "P3", "P4"} {
		ts := int64(100 * (i + 1))
		if !strings.HasPrefix(id, "P") {
			c.Insert(Row{ID: id, TS: ts}, text(id))
			continue
		}
		var name string
		c.Insert(Row{ID: id, TS: ts}, func(pos int) Entry {
			name = AttachmentName(pos, "image", time.Unix(ts, 0).UTC(), "")
			return Entry{Sender: "Dana", Omitted: "image omitted"}
		})
		src := filepath.Join(t.TempDir(), "dl")
		os.WriteFile(src, []byte(id), 0o600)
		if _, err := c.PlaceAttachment(id, src, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	return a, c
}

func files(t *testing.T, dir string) string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range list {
		names = append(names, f.Name())
	}
	return strings.Join(names, " ")
}

const (
	photo1 = "00000001-PHOTO-1970-01-01-00-03-20.jpg"
	photo3 = "00000003-PHOTO-1970-01-01-00-06-40.jpg"
	photo4 = "00000004-PHOTO-1970-01-01-00-08-20.jpg"
	lineA  = "[1970-01-01, 00:01:40] Dana: a\r\n"
	lineP1 = "‎[1970-01-01, 00:03:20] Dana: ‎<attached: " + photo1 + ">\r\n"
	lineC  = "[1970-01-01, 00:05:00] Dana: c\r\n"
	lineP3 = "‎[1970-01-01, 00:06:40] Dana: ‎<attached: " + photo3 + ">\r\n"
	lineP4 = "‎[1970-01-01, 00:08:20] Dana: ‎<attached: " + photo4 + ">\r\n"
)

func TestRemoveTakesLineRowAndFileAndRenumbersNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, id, text, rows, files string
	}{
		{"first, text", "a", lineP1 + lineC + lineP3 + lineP4, "P1 c P3 P4", photo1 + " " + photo3 + " " + photo4 + " _chat.txt"},
		{"middle, media", "P1", lineA + lineC + lineP3 + lineP4, "a c P3 P4", photo3 + " " + photo4 + " _chat.txt"},
		{"middle, text", "c", lineA + lineP1 + lineP3 + lineP4, "a P1 P3 P4", photo1 + " " + photo3 + " " + photo4 + " _chat.txt"},
		{"last, media", "P4", lineA + lineP1 + lineC + lineP3, "a P1 c P3", photo1 + " " + photo3 + " _chat.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			a, c := photoChat(t, root)
			if ok, err := c.Remove(tc.id); !ok || err != nil {
				t.Fatalf("Remove: %v %v", ok, err)
			}
			check := func(c *Chat) {
				t.Helper()
				if got := chatText(t, c); got != tc.text {
					t.Errorf("_chat.txt %q\nwant      %q", got, tc.text)
				}
				if got := ids(c); got != tc.rows || c.Has(tc.id) {
					t.Errorf("rows %q, want %q", got, tc.rows)
				}
				if got := files(t, c.Dir()); got != tc.files {
					t.Errorf("files %q, want %q", got, tc.files)
				}
			}
			check(c)
			if _, err := os.Stat(a.metaPath("deleted")); !os.IsNotExist(err) {
				t.Errorf("a removed message's file was set aside: %v", err)
			}
			if info, _ := a.Info(removeChat); len(info.RemovedMedia) != 0 {
				t.Errorf("list not cleared: %v", info.RemovedMedia)
			}
			if ok, err := c.Remove(tc.id); ok || err != nil {
				t.Errorf("second Remove: %v %v", ok, err)
			}
			// The index on disk agrees: a fresh load finds nothing to repair.
			b, _ := Open(Options{Root: root, Location: time.UTC})
			c2, _ := b.Chat(removeChat)
			check(c2)
			if p := b.Problems(); len(p) != 0 {
				t.Errorf("problems after reopening: %v", p)
			}
		})
	}
}

// Entries after a removed one move up, so a new message can be given a
// position an older attachment was named after: both files must survive.
func TestMessageAfterARemovalNeverTakesAnothersFile(t *testing.T) {
	_, c := photoChat(t, t.TempDir())
	c.Remove("a")
	var name string
	c.Insert(Row{ID: "P5", TS: 500}, func(pos int) Entry { // same second as P4, now at position 4
		name = AttachmentName(pos, "image", time.Unix(500, 0).UTC(), "")
		return Entry{Sender: "Dana", Omitted: "image omitted"}
	})
	if name != photo4 {
		t.Fatalf("expected the clash this test is about, got %s", name)
	}
	src := filepath.Join(t.TempDir(), "dl")
	os.WriteFile(src, []byte("P5"), 0o600)
	placed, err := c.PlaceAttachment("P5", src, name)
	if err != nil || placed == photo4 {
		t.Fatalf("placed %q, %v", placed, err)
	}
	c.Flush()
	if data, _ := os.ReadFile(filepath.Join(c.Dir(), photo4)); string(data) != "P4" {
		t.Errorf("P4's file now holds %q", data)
	}
	if e, _ := c.Get("P4"); e.Attachment != photo4 {
		t.Errorf("P4 points at %q", e.Attachment)
	}
	// Removing the newcomer deletes its file only.
	c.Remove("P5")
	if got := files(t, c.Dir()); got != photo1+" "+photo3+" "+photo4+" _chat.txt" {
		t.Errorf("files %q", got)
	}
}

func TestRemoveDuringAHoldIsWrittenAtOnceWithWhatWasPending(t *testing.T) {
	_, c := photoChat(t, t.TempDir())
	c.HoldOlder()
	c.InsertOlder(Row{ID: "h", TS: 250}, text("h")) // waits for the Release
	if ok, err := c.Remove("P1"); !ok || err != nil {
		t.Fatalf("Remove: %v %v", ok, err)
	}
	want := lineA + "[1970-01-01, 00:04:10] Dana: h\r\n" + lineC + lineP3 + lineP4
	if got := chatText(t, c); got != want {
		t.Errorf("before Release %q", got)
	}
	if ok, _ := c.Remove("h"); !ok { // one still pending when asked for
		t.Error("held entry not removed")
	}
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}
	if got := chatText(t, c); got != lineA+lineC+lineP3+lineP4 || ids(c) != "a c P3 P4" {
		t.Errorf("after Release %q rows %q", got, ids(c))
	}
}

// A crash at any point of a removal is finished when the chat loads: the
// entry is gone, and no neighbour of the same second takes its ID (which
// the sync's retry would then remove in its place).
func TestCrashAtAnyStepOfARemovalNeverCostsANeighbour(t *testing.T) {
	t.Parallel()
	const jid = "g@g.us"
	build := func(root string) (*Archive, *Chat) {
		a, err := Open(Options{Root: root, Location: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		c, _, _ := a.EnsureChat(jid, "Maya", "group", "")
		// Same sender, same second, same text: nothing but the IDs tells them apart.
		for _, id := range []string{"before", "D", "after"} {
			c.Insert(Row{ID: id, TS: 100, Sender: "1@s.whatsapp.net"}, text("ok"))
		}
		c.Insert(Row{ID: "later", TS: 200}, text("later"))
		return a, c
	}
	// The files and the record as they are before, between and after the
	// writes of Remove("D").
	a, c := build(t.TempDir())
	read := func(p string) []byte { data, _ := os.ReadFile(p); return data }
	chat0, index0 := read(c.chatPath()), read(c.indexPath())
	journal := Removal{ID: "D", Line: lineSum(c.entries[1])}
	if ok, err := c.Remove("D"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	chat1, index1 := read(c.chatPath()), read(c.indexPath())
	if info, _ := a.Info(jid); info.Removing != nil {
		t.Fatalf("record not cleared after a finished removal: %+v", info.Removing)
	}
	for _, step := range []struct {
		name        string
		chat, index []byte
	}{
		{"recorded, nothing written", chat0, index0},
		{"_chat.txt written, index not", chat1, index0},
		{"both written, record not cleared", chat1, index1},
	} {
		t.Run(step.name, func(t *testing.T) {
			root := t.TempDir()
			a, c := build(root)
			os.WriteFile(c.chatPath(), step.chat, 0o600)
			os.WriteFile(c.indexPath(), step.index, 0o600)
			a.UpdateInfo(jid, func(ci *ChatInfo) { ci.Removing = &journal })

			ro, _ := Open(Options{Root: root, Location: time.UTC, ReadOnly: true}) // a reader sees it finished, and writes nothing
			if c, _ := ro.Chat(jid); ids(c) != "before after later" {
				t.Errorf("read-only rows %q", ids(c))
			}
			if string(read(c.indexPath())) != string(step.index) {
				t.Error("a read-only open wrote the index")
			}

			b, _ := Open(Options{Root: root, Location: time.UTC})
			c2, _ := b.Chat(jid)
			if got := ids(c2); got != "before after later" {
				t.Errorf("rows %q", got)
			}
			if got := chatText(t, c2); got != string(chat1) {
				t.Errorf("_chat.txt %q", got)
			}
			if string(read(c2.indexPath())) != string(index1) {
				t.Errorf("index %q", read(c2.indexPath()))
			}
			if info, _ := b.Info(jid); info.Removing != nil {
				t.Errorf("record not cleared: %+v", info.Removing)
			}
			if ok, err := c2.Remove("D"); ok || err != nil { // the sync's second try
				t.Errorf("Remove after the crash: %v %v", ok, err)
			}
			if got := ids(c2); got != "before after later" || len(b.Problems()) != 0 {
				t.Errorf("after the retry: rows %q problems %v", got, b.Problems())
			}
		})
	}
}

// A crash after the line went but before its file did: the file is deleted
// when the chat loads.
func TestRemovedMediaLeftByACrashIsDeletedOnLoad(t *testing.T) {
	root := t.TempDir()
	a, c := photoChat(t, root)
	c.Update("P1", func(e *Entry) bool { e.Attachment, e.Omitted = "", "image omitted"; return true })
	a.UpdateInfo(removeChat, func(ci *ChatInfo) { ci.RemovedMedia = []string{photo1, photo3, "../x", ChatFile} })

	b, _ := Open(Options{Root: root, Location: time.UTC})
	c2, _ := b.Chat(removeChat)
	// photo3 still belongs to an entry: it is that entry's, and stays.
	if got := files(t, c2.Dir()); got != photo3+" "+photo4+" _chat.txt" {
		t.Errorf("files %q", got)
	}
	if info, _ := b.Info(removeChat); len(info.RemovedMedia) != 0 {
		t.Errorf("list not cleared: %v", info.RemovedMedia)
	}
}

// A removal that can't be recorded changes nothing, and works once it can.
func TestRemoveWithNothingWritableChangesNothing(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	a, c := photoChat(t, t.TempDir())
	os.Chmod(a.TmpDir(), 0o500) // no temp file: every rewrite fails
	for _, id := range []string{"c", "P1"} {
		if ok, err := c.Remove(id); ok || err == nil || !c.Has(id) {
			t.Fatalf("Remove(%s) with nothing writable: %v %v", id, ok, err)
		}
	}
	if got := chatText(t, c); got != lineA+lineP1+lineC+lineP3+lineP4 {
		t.Errorf("disk changed by a failed removal: %q", got)
	}
	os.Chmod(a.TmpDir(), 0o700)
	if ok, err := c.Remove("c"); !ok || err != nil {
		t.Fatalf("Remove once writable: %v %v", ok, err)
	}
	if got := chatText(t, c); got != lineA+lineP1+lineP3+lineP4 || ids(c) != "a P1 P3 P4" {
		t.Errorf("got %q rows %q", got, ids(c))
	}
}

func TestReadOnlyArchiveRemovesAndMarksNothing(t *testing.T) {
	root := t.TempDir()
	photoChat(t, root)
	ro, _ := Open(Options{Root: root, Location: time.UTC, ReadOnly: true})
	c, _ := ro.Chat(removeChat)
	if _, err := c.Remove("a"); err != ErrReadOnly {
		t.Errorf("Remove: %v", err)
	}
	if err := c.MarkNoFile("a"); err != ErrReadOnly {
		t.Errorf("MarkNoFile: %v", err)
	}
}

// A message marked as never having a file (view-once) stays "omitted"
// whatever arrives for it later, across restarts.
func TestNoFileMarkKeepsDownloadsAndImportsOut(t *testing.T) {
	root := t.TempDir()
	a, _ := Open(Options{Root: root, Location: time.UTC})
	c, _, _ := a.EnsureChat("g@g.us", "Maya", "group", "")
	if err := c.MarkNoFile("V"); err != nil {
		t.Fatal(err)
	}
	c.Insert(Row{ID: "V", TS: 300}, func(int) Entry { return Entry{Sender: "Alex", Omitted: "image omitted"} })
	want := "‎[1970-01-01, 00:05:00] Alex: ‎image omitted\r\n"

	a, _ = Open(Options{Root: root, Location: time.UTC}) // a restart
	c, _ = a.Chat("g@g.us")
	if !c.NoFile("V") || c.NoFile("other") {
		t.Fatal("mark lost on restart")
	}
	src := filepath.Join(t.TempDir(), "dl")
	os.WriteFile(src, []byte("jpg"), 0o600)
	if name, err := c.PlaceAttachment("V", src, "00000000-PHOTO-1970-01-01-00-05-00.jpg"); name != "" || err != nil {
		t.Errorf("PlaceAttachment: %q %v", name, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Error("the download was not dropped")
	}
	// A phone export that happens to hold a file for that line.
	export := t.TempDir()
	os.WriteFile(filepath.Join(export, "00000007-PHOTO-1970-01-01-00-05-00.jpg"), []byte("jpg"), 0o600)
	in := []Entry{{Time: time.Unix(300, 0).UTC(), Sender: "Alex", Attachment: "00000007-PHOTO-1970-01-01-00-05-00.jpg"}}
	res, err := c.Merge(context.Background(), in, export, false)
	if err != nil || res != (MergeResult{Matched: 1}) {
		t.Errorf("Merge: %+v %v", res, err)
	}
	c.Flush()
	if got := chatText(t, c); got != want {
		t.Errorf("got %q", got)
	}
	if got := files(t, c.Dir()); got != "_chat.txt" {
		t.Errorf("files %q", got)
	}
	// Removing the entry forgets the mark.
	c.Remove("V")
	b, _ := Open(Options{Root: root, Location: time.UTC})
	c2, _ := b.Chat("g@g.us")
	if c2.NoFile("V") {
		t.Error("mark outlived its entry")
	}
}

// A message marked so that already has a file (a disappearing message
// deleted for everyone) loses it for good: nothing goes to .wacli/deleted.
func TestDeletingAMessageMarkedNoFileDeletesItsFile(t *testing.T) {
	a, c := photoChat(t, t.TempDir())
	c.MarkNoFile("P1")
	if ok, err := c.MarkDeleted("P1", DeletedByThem); !ok || err != nil {
		t.Fatalf("MarkDeleted: %v %v", ok, err)
	}
	if got := files(t, c.Dir()); got != photo3+" "+photo4+" _chat.txt" {
		t.Errorf("files %q", got)
	}
	if _, err := os.Stat(a.metaPath("deleted")); !os.IsNotExist(err) {
		t.Errorf("set aside: %v", err)
	}
	// One without the mark is set aside as before.
	c.MarkDeleted("P3", DeletedByThem)
	if got := files(t, a.metaPath("deleted", filepath.Base(c.Dir()))); got != photo3 {
		t.Errorf("deleted folder %q", got)
	}
}

// With the marks unreadable the archive still opens, says so for as long as
// the set-aside list is there, and fails safe: a line from before that reads
// like a view-once placeholder never gets a file.
func TestUnreadableNoFileListFailsSafe(t *testing.T) {
	root := t.TempDir()
	a, _ := Open(Options{Root: root, Location: time.UTC})
	c, _, _ := a.EnsureChat(removeChat, "Dana", "dm", "")
	c.MarkNoFile("V")
	omitted := func(caption, kind string) func(int) Entry {
		return func(int) Entry { return Entry{Sender: "Dana", Text: caption, Omitted: kind} }
	}
	c.Insert(Row{ID: "V", TS: 100}, omitted("", "image omitted"))       // view-once
	c.Insert(Row{ID: "cap", TS: 200}, omitted("look", "image omitted")) // a caption: never view-once
	c.Insert(Row{ID: "doc", TS: 300}, omitted("", "document omitted"))  // not a view-once kind
	os.WriteFile(a.metaPath(noFileFile), []byte("{"), 0o600)

	place := func(c *Chat, id string) string {
		src := filepath.Join(t.TempDir(), "dl")
		os.WriteFile(src, []byte(id), 0o600)
		name, err := c.PlaceAttachment(id, src, "0000000"+id+".bin")
		if err != nil {
			t.Fatal(err)
		}
		return name
	}
	for range 2 { // and again after a restart
		b, err := Open(Options{Root: root, Location: time.UTC})
		if err != nil || len(b.Problems()) != 1 || !strings.Contains(b.Problems()[0], "set aside as") {
			t.Fatalf("Open: %v, problems %v", err, b.Problems())
		}
		if kept, _ := filepath.Glob(b.metaPath(noFileFile) + ".corrupt-*"); len(kept) != 1 {
			t.Fatalf("set-aside copies: %v", kept)
		}
		c, _ = b.Chat(removeChat)
		if !c.NoFile("V") || c.NoFile("cap") || c.NoFile("doc") {
			t.Fatalf("NoFile: V=%v cap=%v doc=%v", c.NoFile("V"), c.NoFile("cap"), c.NoFile("doc"))
		}
		if name := place(c, "V"); name != "" {
			t.Errorf("a file was attached to the placeholder: %s", name)
		}
		in := []Entry{{Time: time.Unix(100, 0).UTC(), Sender: "Dana", Attachment: "00000007-PHOTO-1970-01-01-00-01-40.jpg"}}
		export := t.TempDir()
		os.WriteFile(filepath.Join(export, in[0].Attachment), []byte("jpg"), 0o600)
		if res, err := c.Merge(context.Background(), in, export, false); err != nil || res.MediaRestored != 0 {
			t.Errorf("Merge: %+v %v", res, err)
		}
	}
	if place(c, "cap") == "" || place(c, "doc") == "" {
		t.Error("ordinary attachments were refused")
	}
	// A photo arriving after the loss downloads as ever, and marking works.
	c.Insert(Row{ID: "new", TS: time.Now().Unix() + 5}, omitted("", "image omitted"))
	if place(c, "new") == "" {
		t.Error("a photo from after the loss was refused")
	}
	if err := c.MarkNoFile("W"); err != nil || !c.NoFile("W") {
		t.Errorf("marking afterwards: %v", err)
	}
}

func TestBeforeWriteRunsFirstAndCanStopAWrite(t *testing.T) {
	a := openTest(t)
	c, _, _ := a.EnsureChat(removeChat, "Dana", "dm", "")
	var seen []string // what was on disk each time it ran
	fail := false
	a.SetBeforeWrite(func() error {
		data, _ := os.ReadFile(c.chatPath())
		seen = append(seen, string(data))
		if fail {
			return os.ErrPermission
		}
		return nil
	})
	c.Insert(Row{ID: "a", TS: 100}, text("a")) // an append
	c.Insert(Row{ID: "0", TS: 50}, text("0"))  // a rewrite
	if len(seen) != 2 || seen[0] != "" || seen[1] != "[1970-01-01, 00:01:40] Dana: a\r\n" {
		t.Fatalf("ran %q", seen)
	}
	fail = true
	before := chatText(t, c)
	if _, err := c.Insert(Row{ID: "b", TS: 200}, text("b")); err == nil {
		t.Error("written although the hook failed")
	}
	if got := chatText(t, c); got != before {
		t.Errorf("disk changed: %q", got)
	}
	fail = false
	if err := c.Flush(); err != nil || !strings.Contains(chatText(t, c), "Dana: b") {
		t.Errorf("not written once the hook succeeds: %v", err)
	}
}

// An import leaves out lines of messages removed for good, and counts them.
func TestMergeLeavesOutRemovedMessages(t *testing.T) {
	a := openTest(t)
	c, _, _ := a.EnsureChat(removeChat, "Dana", "dm", "")
	c.Insert(Row{ID: "a", TS: 100}, text("stays"))
	gone := Entry{Time: time.Unix(200, 0).UTC(), Sender: "Dana", Text: "gone"}
	a.SetRemoved(func(chat string, e Entry) bool {
		return chat == removeChat && e.Time.Unix() == 200 && e.Signature() == gone.Signature()
	})
	in := []Entry{
		{Time: time.Unix(100, 0).UTC(), Sender: "Dana", Text: "stays"},
		gone,
		{Time: time.Unix(200, 0).UTC(), Sender: "Dana", Text: "another, same second"},
	}
	res, err := c.Merge(context.Background(), in, t.TempDir(), false)
	if err != nil || res != (MergeResult{Matched: 1, Added: 1, Removed: 1}) {
		t.Fatalf("Merge: %+v %v", res, err)
	}
	if got := chatText(t, c); strings.Contains(got, "gone") || !strings.Contains(got, "another, same second") {
		t.Errorf("got %q", got)
	}
	// What tells entries apart: sender, kind and text, not mention names.
	for _, other := range []Entry{
		{Sender: "Alex", Text: "gone"}, {Sender: "Dana", Text: "gone."}, {Sender: "Dana", Text: "gone", Omitted: "image omitted"},
		{Sender: "Dana", Text: "gone", System: true}, {Sender: "Dana", Deleted: DeletedByThem},
	} {
		if other.Signature() == gone.Signature() {
			t.Errorf("%+v has the same signature", other)
		}
	}
}

// Loading a chat whose index and _chat.txt are out of step records the
// seconds it had to pair again by time, for good: the files agree
// afterwards, and nothing else would tell.
func TestRepairedSecondsStayAmbiguous(t *testing.T) {
	root := t.TempDir()
	a, _ := Open(Options{Root: root, Location: time.UTC})
	c, _, _ := a.EnsureChat(removeChat, "Dana", "dm", "")
	for i, id := range []string{"a", "b1", "b2", "c"} {
		c.Insert(Row{ID: id, TS: []int64{100, 200, 200, 300}[i]}, text(id))
	}
	if c.Ambiguous("b1") {
		t.Fatal("ambiguous before anything happened")
	}
	data, _ := os.ReadFile(c.chatPath())
	lines := strings.SplitAfter(string(data), "\r\n")
	os.WriteFile(c.chatPath(), []byte(lines[0]+lines[2]+lines[3]), 0o600) // b1's line never reached the disk

	ro, _ := Open(Options{Root: root, Location: time.UTC, ReadOnly: true})
	if c, _ := ro.Chat(removeChat); !c.Ambiguous("b1") || c.Ambiguous("a") {
		t.Error("a read-only open doesn't know the second is ambiguous")
	}
	for range 2 { // known after the repair, and after the next start
		b, _ := Open(Options{Root: root, Location: time.UTC})
		c, _ = b.Chat(removeChat)
		if ids(c) != "a b1 c" { // b1's row now names b2's line
			t.Fatalf("rows %q", ids(c))
		}
		if !c.Ambiguous("b1") || c.Ambiguous("a") || c.Ambiguous("c") || c.Ambiguous("nope") {
			t.Errorf("ambiguous: b1=%v a=%v c=%v", c.Ambiguous("b1"), c.Ambiguous("a"), c.Ambiguous("c"))
		}
		if info, _ := b.Info(removeChat); len(info.Ambiguous) != 1 || info.Ambiguous[0] != 200 {
			t.Errorf("recorded %v", info.Ambiguous)
		}
	}
}
