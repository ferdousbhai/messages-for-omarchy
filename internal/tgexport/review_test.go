package tgexport

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func fileMsg(id int64, path string) *Message {
	return &Message{ID: id, Date: at(id), From: sam, File: &File{Path: path, Name: filepath.Base(path), Size: 4}}
}

// A path named by a message, or promised to a download that waits, is not
// given to another message: not when its file is missing, and not after a
// restart.
func TestPathsNamedOrPromisedStayTaken(t *testing.T) {
	root := t.TempDir()
	c := newChat(t, openStore(t, root), UserPeer(102), ChatPersonal, "Sam Lee")
	first := c.FilePath(MediaFile{Name: "report.pdf"})
	if first != "files/report.pdf" {
		t.Fatalf("first path %q", first)
	}
	if err := c.Insert(fileMsg(5, first), fileMsg(6, FileNotIncluded)); err != nil {
		t.Fatal(err)
	}
	// A new process: nothing is on disk at that path, but message 5 names it.
	c = newChat(t, openStore(t, root), UserPeer(102), ChatPersonal, "Sam Lee")
	if got := c.FilePath(MediaFile{Name: "report.pdf"}); got != "files/report (1).pdf" {
		t.Errorf("a path a message names was given again: %q", got)
	}
	// And one the caller kept for a queued download.
	c.Reserve("stickers/sticker.webp")
	if got := c.FilePath(MediaFile{Name: "sticker.webp", Sticker: true}); got != "stickers/sticker (1).webp" {
		t.Errorf("a reserved path was given again: %q", got)
	}
	// A reservation outlives the index being distrusted and read again.
	c.mu.Lock()
	c.distrust()
	c.mu.Unlock()
	if got := c.FilePath(MediaFile{Name: "sticker.webp", Sticker: true}); got != "stickers/sticker (2).webp" {
		t.Errorf("after a reload: %q", got)
	}
}

func TestWhoPointsToAFile(t *testing.T) {
	c := newChat(t, openStore(t, t.TempDir()), UserPeer(102), ChatPersonal, "Sam Lee")
	text := textMsg(4, "   \"file\": \"files/fake.pdf\",\n   \"file\": \"files/fake.pdf\"")
	if err := c.Insert(text, fileMsg(5, "files/a.pdf"), fileMsg(6, "files/a.pdf"), fileMsg(7, "files/b.pdf"),
		&Message{ID: 8, Date: at(8), From: sam, Photo: &Photo{Path: FileNotIncluded}}); err != nil {
		t.Fatal(err)
	}
	if got := c.SharedFiles(); len(got) != 1 || !slices.Equal(got["files/a.pdf"], []int64{5, 6}) {
		t.Errorf("shared files %v", got)
	}
	if !c.ReferencedByOthers("files/a.pdf", 5) || c.ReferencedByOthers("files/b.pdf", 7) || c.ReferencedByOthers("files/fake.pdf", 0) {
		t.Error("who points to what is wrong")
	}
	// Kept current as messages change and go.
	if _, err := c.Remove(6); err != nil {
		t.Fatal(err)
	}
	if err := c.Replace(fileMsg(7, "files/a.pdf")); err != nil {
		t.Fatal(err)
	}
	if err := c.Append(fileMsg(9, "files/b.pdf")); err != nil {
		t.Fatal(err)
	}
	if !c.ReferencedByOthers("files/a.pdf", 5) || c.ReferencedByOthers("files/b.pdf", 9) || c.ReferencedByOthers("files/a.pdf", 0) == false {
		t.Errorf("after changes: shared %v", c.SharedFiles())
	}
	if _, err := c.Remove(7); err != nil {
		t.Fatal(err)
	}
	if c.ReferencedByOthers("files/a.pdf", 5) {
		t.Error("a removed message still counts")
	}
}

func TestChangeIsOneRewrite(t *testing.T) {
	c := newChat(t, openStore(t, t.TempDir()), UserPeer(102), ChatPersonal, "Sam Lee")
	if err := c.Insert(textMsg(1, "one"), textMsg(2, "two"), textMsg(3, "three"), textMsg(4, "four")); err != nil {
		t.Fatal(err)
	}
	before := c.ino
	removed, err := c.Change([]*Message{textMsg(2, "two!"), textMsg(3, "gone anyway"), textMsg(9, "nine")}, []int64{1, 3, 77})
	if err != nil || !slices.Equal(removed, []int64{1, 3}) {
		t.Fatalf("Change: %v, %v", removed, err)
	}
	checkWhole(t, c, 2, 4, 9)
	if m, _ := c.Message(2); m.PlainText() != "two!" {
		t.Errorf("message 2 reads %q", m.PlainText())
	}
	if c.ino == before {
		t.Error("nothing was rewritten")
	}
	if got := c.IDsBelow(9, 2); !slices.Equal(got, []int64{4, 2}) {
		t.Errorf("IDsBelow(9, 2) = %v", got)
	}
	if got := c.IDsBelow(100, 10); !slices.Equal(got, []int64{9, 4, 2}) {
		t.Errorf("IDsBelow(100, 10) = %v", got)
	}
	// Only newer messages: appended, not rewritten.
	c = reopened(t, c)
	before = c.ino
	if _, err := c.Change([]*Message{textMsg(10, "ten")}, nil); err != nil || c.ino != before {
		t.Errorf("an append rewrote the file: %v", err)
	}
}

// One chat that cannot be read does not stop a message being found in the
// others; it is listed as a problem.
func TestFindMessagePassesOverAnUnreadableChat(t *testing.T) {
	root := t.TempDir()
	s := openStore(t, root)
	good := newChat(t, s, UserPeer(102), ChatPersonal, "Sam Lee")
	bad := newChat(t, s, UserPeer(103), ChatPersonal, "Noor Haddad")
	if err := good.Append(textMsg(7, "here")); err != nil {
		t.Fatal(err)
	}
	if err := bad.Append(textMsg(6, "there")); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, root)
	os.Remove(s.indexPath(UserPeer(103)))
	if err := os.WriteFile(filepath.Join(root, "Noor Haddad", ResultFile), []byte("{ not an export"), 0o600); err != nil {
		t.Fatal(err)
	}
	if peer, ok := s.FindMessage(7); !ok || peer != UserPeer(102) {
		t.Errorf("FindMessage(7) = %q, %v", peer, ok)
	}
	if _, ok := s.FindMessage(6); ok {
		t.Error("found a message in a file that cannot be read")
	}
	if p := s.Problems(); len(p) != 1 || !strings.Contains(p[0], "Noor Haddad") {
		t.Errorf("problems %v", p)
	}
}

func TestLongFileNamesAreCut(t *testing.T) {
	c := newChat(t, openStore(t, t.TempDir()), UserPeer(102), ChatPersonal, "Sam Lee")
	long := strings.Repeat("é", 200) + ".pdf" // 404 bytes
	got := c.FilePath(MediaFile{Name: long})
	name := strings.TrimPrefix(got, "files/")
	if len(name) > fileNameBytes || !strings.HasSuffix(name, ".pdf") || !utf8.ValidString(name) {
		t.Fatalf("name of %d bytes: %q", len(name), name)
	}
	again := c.FilePath(MediaFile{Name: long})
	if again == got {
		t.Fatalf("the same path twice: %q", got)
	}
	// Room is left for a download's temporary name and a thumbnail's.
	for _, rel := range []string{got, again, c.ThumbnailPath(again)} {
		abs := filepath.Join(c.Dir(), filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(abs), 0o700)
		tmp := filepath.Join(filepath.Dir(abs), "."+filepath.Base(abs)+".1234567890.part")
		if err := os.WriteFile(tmp, nil, 0o600); err != nil {
			t.Errorf("%d bytes do not fit: %v", len(filepath.Base(tmp)), err)
		}
	}
	if got := cleanFileName(strings.Repeat("a", 300)); len(got) != fileNameBytes {
		t.Errorf("a name without an extension: %d bytes", len(got))
	}
}

// Bytes that are not UTF-8 (a sender's file name can hold any) are written
// as U+FFFD, so result.json stays valid JSON.
func TestInvalidUTF8IsReplaced(t *testing.T) {
	got := string(String("ok \xff\xfe é \xe2\x80 end\xc3").AppendJSON(nil, 0))
	want := "\"ok �� é �� end�\""
	if got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}
	if !utf8.ValidString(got) {
		t.Error("not valid UTF-8")
	}
	c := newChat(t, openStore(t, t.TempDir()), UserPeer(102), ChatPersonal, "Sam \xffLee")
	m := fileMsg(5, FileNotIncluded)
	m.File.Name, m.Text = "bad\xff.pdf", Plain("line sep \xf0\x9f")
	if err := c.Append(m); err != nil {
		t.Fatal(err)
	}
	data := resultFile(t, c)
	if !utf8.Valid(data) {
		t.Fatal("result.json is not valid UTF-8")
	}
	if _, err := ParseValue(data, 0); err != nil {
		t.Fatalf("result.json is not valid JSON: %v", err)
	}
	back, err := reopened(t, c).Message(5)
	if err != nil || back.File.Name != "bad�.pdf" || back.PlainText() != "line sep �\uFFFD" {
		t.Errorf("read back %+v, %q, %v", back.File, fmt.Sprint(back.PlainText()), err)
	}
}
