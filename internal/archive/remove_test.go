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

// A removal writes _chat.txt first: a crash before the index follows leaves
// a row without an entry, which loading drops, and the other entries keep
// their IDs.
func TestCrashBetweenChatAndIndexWriteOfARemoval(t *testing.T) {
	root := t.TempDir()
	_, c := photoChat(t, root)
	before, _ := os.ReadFile(c.indexPath())
	c.Remove("P1")
	os.WriteFile(c.indexPath(), before, 0o600) // crash before the index rename

	b, _ := Open(Options{Root: root, Location: time.UTC})
	c2, _ := b.Chat(removeChat)
	if got := ids(c2); got != "a c P3 P4" {
		t.Errorf("rows %q", got)
	}
	if e, ok := c2.Get("P3"); !ok || e.Attachment != photo3 {
		t.Errorf("P3 after the repair: %+v", e)
	}
	if ok, err := c2.Remove("P1"); ok || err != nil { // the second try finds it gone
		t.Errorf("Remove after the crash: %v %v", ok, err)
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

// A removal whose write fails is out of memory but still on disk. Asking
// again writes it: "not there, no error" always means off the disk.
func TestRemoveFailingToWriteIsFinishedByTheNextTry(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	a, c := photoChat(t, t.TempDir())
	os.Chmod(a.TmpDir(), 0o500) // no temp file: every rewrite fails
	if ok, err := c.Remove("c"); !ok || err == nil {
		t.Fatalf("Remove with nothing writable: %v %v", ok, err)
	}
	if ok, err := c.Remove("c"); ok || err == nil {
		t.Fatalf("second try, still nothing writable: %v %v", ok, err)
	}
	if got := chatText(t, c); got != lineA+lineP1+lineC+lineP3+lineP4 {
		t.Errorf("disk changed by a failed write: %q", got)
	}
	// With a file to delete, the record of it can't be saved: nothing changes.
	if ok, err := c.Remove("P1"); ok || err == nil || !c.Has("P1") {
		t.Fatalf("Remove of a photo with nothing writable: %v %v", ok, err)
	}
	os.Chmod(a.TmpDir(), 0o700)
	if ok, err := c.Remove("c"); ok || err != nil {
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

func TestUnreadableNoFileListDoesNotStopTheArchive(t *testing.T) {
	root := t.TempDir()
	a, _ := Open(Options{Root: root, Location: time.UTC})
	os.WriteFile(a.metaPath(noFileFile), []byte("{"), 0o600)
	b, err := Open(Options{Root: root, Location: time.UTC})
	if err != nil || len(b.Problems()) != 1 {
		t.Fatalf("Open: %v, problems %v", err, b.Problems())
	}
	c, _, _ := b.EnsureChat(removeChat, "Dana", "dm", "")
	if err := c.MarkNoFile("V"); err != nil || !c.NoFile("V") {
		t.Errorf("marking afterwards: %v", err)
	}
}
