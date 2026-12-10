package archive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// DeleteChat takes the folder away with everything kept beside it, and the
// Chat anyone held answers ErrChatGone; a message that comes later begins
// the chat anew under its old name, with nothing of before.
func TestDeleteChatTakesTheFolderAndItsBookkeeping(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, c := photoChat(t, root)
	other, _, _ := a.EnsureChat("2@s.whatsapp.net", "Kim", "dm", "")
	other.Insert(Row{ID: "k", TS: 50}, text("hi"))
	dir, index := c.Dir(), c.indexPath()
	// What else is kept of it: media of a message deleted for everyone set
	// aside, an index set aside by a repair, a view-once mark.
	if _, err := c.MarkDeleted("P3", DeletedByThem); err != nil {
		t.Fatal(err)
	}
	if err := c.MarkNoFile("c"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index+".orphaned-1", []byte("x\t1\t0\t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if files(t, a.metaPath("deleted", "WhatsApp Chat - Dana")) != photo3 {
		t.Fatal("the deleted message's photo was not set aside")
	}
	c.Hold() // a history batch is collecting writes for it
	c.Insert(Row{ID: "held", TS: 900}, text("held"))

	info, ok, err := a.DeleteChat(removeChat)
	if !ok || err != nil || info.Folder != "WhatsApp Chat - Dana" || info.Deleting {
		t.Fatalf("DeleteChat: %+v %v %v", info, ok, err)
	}
	for _, p := range []string{dir, index, index + ".orphaned-1", a.metaPath("deleted", "WhatsApp Chat - Dana")} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	if _, ok := a.Info(removeChat); ok {
		t.Error("the chat is still recorded")
	}
	if a.isNoFile(removeChat, "c") {
		t.Error("its view-once mark is still kept")
	}
	if err := c.Release(); err != nil { // the batch ends: nothing is written for it
		t.Fatal(err)
	}
	if _, err := c.Insert(Row{ID: "late", TS: 1000}, text("late")); !errors.Is(err, ErrChatGone) {
		t.Errorf("a write to the deleted chat: %v", err)
	}
	if _, err := a.Rename(removeChat, "Dana P", ""); err == nil {
		t.Error("the deleted chat was renamed")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("the folder came back")
	}
	if _, ok, err := a.DeleteChat(removeChat); ok || err != nil {
		t.Errorf("deleting it again: %v %v", ok, err)
	}

	// A message afterwards begins the chat anew.
	fresh, created, err := a.EnsureChat(removeChat, "Dana", "dm", "")
	if err != nil || !created || fresh == c || fresh.Dir() != dir {
		t.Fatalf("new chat: %v %v %s", created, err, fresh.Dir())
	}
	if _, err := fresh.Insert(Row{ID: "new", TS: 2000}, text("again")); err != nil {
		t.Fatal(err)
	}
	if got := chatText(t, fresh); got != "[1970-01-01, 00:33:20] Dana: again\r\n" {
		t.Errorf("_chat.txt %q", got)
	}
	if files(t, dir) != ChatFile {
		t.Errorf("files %q", files(t, dir))
	}

	// The other chat is untouched, and the record on disk agrees.
	b, err := Open(Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(b.Chats()); got != 2 {
		t.Errorf("%d chats after reopening", got)
	}
	c2, _ := b.Chat(removeChat)
	if got := ids(c2); got != "new" {
		t.Errorf("rows %q", got)
	}
	if k, _ := b.Chat("2@s.whatsapp.net"); ids(k) != "k" {
		t.Errorf("the other chat: %q", ids(k))
	}
}

// A deletion a crash interrupted is finished when the archive opens: what
// is left of the folder goes, and its record; a reader only leaves it out.
func TestCrashInADeletionIsFinishedOnOpen(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, c := photoChat(t, root)
	dir := c.Dir()
	if err := a.UpdateInfo(removeChat, func(ci *ChatInfo) { ci.Deleting = true }); err != nil {
		t.Fatal(err)
	}
	ro, err := Open(Options{Root: root, Location: time.UTC, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ro.Info(removeChat); ok || len(ro.Chats()) != 0 {
		t.Error("a reader sees the chat being deleted")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("a reader removed the folder: %v", err)
	}
	b, err := Open(Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Info(removeChat); ok {
		t.Error("the chat is still recorded")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
	if _, err := os.Stat(b.metaPath(indexDir, indexFileName(removeChat))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the index is still there: %v", err)
	}
	data, _ := os.ReadFile(b.metaPath(chatsFile))
	if string(data) != "{}\n" {
		t.Errorf("chats.json %q", data)
	}
}

// A record naming a folder that is no plain name is never followed out of
// the account folder.
func TestDeleteChatRemovesOnlyPlainNames(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "keep")
	if err := os.MkdirAll(keep, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := Open(Options{Root: root, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	a.meta["x@s.whatsapp.net"] = &ChatInfo{JID: "x@s.whatsapp.net", Folder: "..", PrevFolder: "../keep", Name: "X", Kind: "dm"}
	if _, ok, err := a.DeleteChat("x@s.whatsapp.net"); !ok || err != nil {
		t.Fatalf("DeleteChat: %v %v", ok, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a folder outside was removed: %v", err)
	}
}

// Cut takes out what was sent up to a time, with its files, and keeps the
// rest; the files on disk agree.
func TestCutKeepsWhatCameAfter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, c := photoChat(t, root)
	if _, err := c.MarkDeleted("P1", DeletedByThem); err != nil { // its photo is set aside
		t.Fatal(err)
	}
	if err := c.MarkNoFile("a"); err != nil {
		t.Fatal(err)
	}
	gone, err := c.Cut(300) // a, P1, c
	if err != nil || len(gone) != 3 || gone[0].ID != "a" || gone[2].ID != "c" {
		t.Fatalf("Cut: %v %v", gone, err)
	}
	check := func(c *Chat) {
		t.Helper()
		if got := chatText(t, c); got != lineP3+lineP4 {
			t.Errorf("_chat.txt %q", got)
		}
		if got := ids(c); got != "P3 P4" {
			t.Errorf("rows %q", got)
		}
		if got := files(t, c.Dir()); got != photo3+" "+photo4+" _chat.txt" {
			t.Errorf("files %q", got)
		}
	}
	check(c)
	if _, err := os.Stat(a.metaPath("deleted", "WhatsApp Chat - Dana")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("media set aside is still there: %v", err)
	}
	if a.isNoFile(removeChat, "a") {
		t.Error("the mark of a message cut is still kept")
	}
	if info, _ := a.Info(removeChat); info.Cutting != 0 || len(info.RemovedMedia) != 0 {
		t.Errorf("record not cleared: %+v", info)
	}
	if gone, err := c.Cut(300); len(gone) != 0 || err != nil {
		t.Errorf("a second cut: %v %v", gone, err)
	}
	b, _ := Open(Options{Root: root, Location: time.UTC})
	c2, _ := b.Chat(removeChat)
	check(c2)
	if p := b.Problems(); len(p) != 0 {
		t.Errorf("problems after reopening: %v", p)
	}
}

// A crash at any point of a cut is finished when the chat loads.
func TestCrashAtAnyStepOfACutIsFinishedOnLoad(t *testing.T) {
	t.Parallel()
	read := func(p string) []byte { data, _ := os.ReadFile(p); return data }
	_, c := photoChat(t, t.TempDir())
	chat0, index0 := read(c.chatPath()), read(c.indexPath())
	if _, err := c.Cut(300); err != nil {
		t.Fatal(err)
	}
	chat1, index1 := read(c.chatPath()), read(c.indexPath())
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
			a, c := photoChat(t, root)
			os.WriteFile(c.chatPath(), step.chat, 0o600)
			os.WriteFile(c.indexPath(), step.index, 0o600)
			a.UpdateInfo(removeChat, func(ci *ChatInfo) { ci.Cutting = 300 })

			ro, _ := Open(Options{Root: root, Location: time.UTC, ReadOnly: true})
			if c, _ := ro.Chat(removeChat); ids(c) != "P3 P4" {
				t.Errorf("read-only rows %q", ids(c))
			}
			b, _ := Open(Options{Root: root, Location: time.UTC})
			c2, _ := b.Chat(removeChat)
			if got := ids(c2); got != "P3 P4" {
				t.Errorf("rows %q", got)
			}
			if got := chatText(t, c2); got != string(chat1) {
				t.Errorf("_chat.txt %q", got)
			}
			if string(read(c2.indexPath())) != string(index1) {
				t.Errorf("index %q", read(c2.indexPath()))
			}
			if info, _ := b.Info(removeChat); info.Cutting != 0 {
				t.Errorf("record not cleared: %+v", info)
			}
			if p := b.Problems(); len(p) != 0 {
				t.Errorf("problems: %v", p)
			}
		})
	}
}
