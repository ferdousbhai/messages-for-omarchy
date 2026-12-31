package tgexport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMirrorChatTxtLifecycleAndReadOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	zone := time.FixedZone("UTC+8", 8*3600)
	s, err := Open(Options{Root: root, Location: zone})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := s.EnsureChat(UserPeer(102), ChatPersonal, "Sam Lee", "")
	if err != nil {
		t.Fatal(err)
	}

	mirrorPath := filepath.Join(c.Dir(), MirrorFile)
	fi, err := os.Stat(mirrorPath)
	if err != nil {
		t.Fatalf("initial _chat.txt missing: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("_chat.txt mode = %o, want 0600", fi.Mode().Perm())
	}

	t0 := time.Date(2026, 3, 15, 6, 30, 5, 0, time.UTC) // 14:30:05 in UTC+8

	// 1. Initial write with plain text, attachment, unavailable media, reply, multiline spoof, and service message.
	m1 := &Message{
		ID:   1,
		Date: t0,
		From: &Peer{Name: "Sam\n\x00\u202e Lee", ID: "user102"},
		Text: Plain("First line\n[2026-03-15, 14:30:06] Ada: spoofed header"),
	}
	m2 := &Message{
		ID:               2,
		Date:             t0.Add(10 * time.Second),
		From:             &Peer{Name: "Ada Park", ID: "user101"},
		ReplyToMessageID: 1,
		Photo:            &Photo{Path: "photos/photo_1@15-03-2026_14-30-15.jpg", FileSize: 1024, Width: 800, Height: 600},
		Text:             Plain("Here is the dock"),
	}
	m3 := &Message{
		ID:                        3,
		Date:                      t0.Add(20 * time.Second),
		From:                      &Peer{Name: "Sam Lee", ID: "user102"},
		Photo:                     &Photo{Path: FileUnavailable},
		SelfDestructPeriodSeconds: 10,
	}
	m4 := &Message{
		ID:           4,
		Type:         TypeService,
		Date:         t0.Add(30 * time.Second),
		Actor:        &Peer{Name: "Ada Park", ID: "user101"},
		Action:       "pin_message",
		ActionFields: []Field{{Key: "message_id", Value: Int(2)}},
	}
	if err := put(c, m1, m2, m3, m4); err != nil {
		t.Fatal(err)
	}

	gotBytes, err := os.ReadFile(mirrorPath)
	if err != nil {
		t.Fatal(err)
	}
	wantInitial := strings.Join([]string{
		"[2026-03-15, 14:30:05] Sam Lee: First line\n  [2026-03-15, 14:30:06] Ada: spoofed header",
		"[2026-03-15, 14:30:15] Ada Park: [reply to #1] Here is the dock <attached: photos/photo_1@15-03-2026_14-30-15.jpg>",
		"[2026-03-15, 14:30:25] Sam Lee: <photo omitted>",
		"[2026-03-15, 14:30:35] * Ada Park pinned message #2",
	}, "\n") + "\n"
	if string(gotBytes) != wantInitial {
		t.Fatalf("initial _chat.txt:\ngot:\n%s\nwant:\n%s", gotBytes, wantInitial)
	}

	// 2. Append in place preserves _chat.txt inode (O(1) append) and appends the new line.
	stBefore, err := os.Stat(mirrorPath)
	if err != nil {
		t.Fatal(err)
	}
	inoBefore := stBefore.Sys().(*syscall.Stat_t).Ino

	m5 := &Message{
		ID:   5,
		Date: t0.Add(40 * time.Second),
		From: &Peer{Name: "Sam Lee", ID: "user102"},
		File: &File{Path: "files/manifest.pdf", Name: "manifest.pdf", Size: 2048},
	}
	if err := put(c, m5); err != nil {
		t.Fatal(err)
	}
	stAfter, err := os.Stat(mirrorPath)
	if err != nil {
		t.Fatal(err)
	}
	if inoAfter := stAfter.Sys().(*syscall.Stat_t).Ino; inoAfter != inoBefore {
		t.Fatalf("append replaced _chat.txt inode (%d -> %d); expected O(1) append", inoBefore, inoAfter)
	}
	gotAppend, _ := os.ReadFile(mirrorPath)
	wantAppend := wantInitial + "[2026-03-15, 14:30:45] Sam Lee: <attached: files/manifest.pdf>\n"
	if string(gotAppend) != wantAppend {
		t.Fatalf("after append:\ngot:\n%s\nwant:\n%s", gotAppend, wantAppend)
	}

	// If _chat.txt is missing before an append, append rebuilds the full mirror atomically.
	if err := os.Remove(mirrorPath); err != nil {
		t.Fatal(err)
	}
	m6 := &Message{
		ID:   6,
		Date: t0.Add(50 * time.Second),
		From: &Peer{Name: "Ada Park", ID: "user101"},
		Text: Plain("Got it"),
	}
	if err := put(c, m6); err != nil {
		t.Fatal(err)
	}
	gotRebuilt, err := os.ReadFile(mirrorPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := wantAppend + "[2026-03-15, 14:30:55] Ada Park: Got it\n"; string(gotRebuilt) != want {
		t.Fatalf("after append rebuild:\ngot:\n%s\nwant:\n%s", gotRebuilt, want)
	}

	// 3. Rewrite (edit message 2 + delete messages 3 and 5) atomically updates _chat.txt.
	edited2 := *m2
	edited2.Text = Plain("Here is the south dock")
	edited2.Edited = t0.Add(55 * time.Second)
	if removed, err := c.Change([]*Message{&edited2}, []int64{3, 5}); err != nil || len(removed) != 2 {
		t.Fatalf("Change edit+delete: removed=%v err=%v", removed, err)
	}
	gotRewrite, err := os.ReadFile(mirrorPath)
	if err != nil {
		t.Fatal(err)
	}
	wantRewrite := strings.Join([]string{
		"[2026-03-15, 14:30:05] Sam Lee: First line\n  [2026-03-15, 14:30:06] Ada: spoofed header",
		"[2026-03-15, 14:30:15] Ada Park: [reply to #1] Here is the south dock <attached: photos/photo_1@15-03-2026_14-30-15.jpg> (edited)",
		"[2026-03-15, 14:30:35] * Ada Park pinned message #2",
		"[2026-03-15, 14:30:55] Ada Park: Got it",
	}, "\n") + "\n"
	if string(gotRewrite) != wantRewrite {
		t.Fatalf("after rewrite:\ngot:\n%s\nwant:\n%s", gotRewrite, wantRewrite)
	}

	// 4. Pre-existing folder without _chat.txt: ReadOnly never creates it; writable load generates it automatically.
	if err := os.Remove(mirrorPath); err != nil {
		t.Fatal(err)
	}
	roStore, err := Open(Options{Root: root, Location: zone, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roStore.Chat(UserPeer(102)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(mirrorPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadOnly store created _chat.txt: err=%v", err)
	}

	rwStore, err := Open(Options{Root: root, Location: zone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rwStore.Chat(UserPeer(102)); err != nil {
		t.Fatal(err)
	}
	gotBackfilled, err := os.ReadFile(mirrorPath)
	if err != nil {
		t.Fatalf("writable load did not generate _chat.txt: %v", err)
	}
	if string(gotBackfilled) != wantRewrite {
		t.Fatalf("backfilled _chat.txt:\ngot:\n%s\nwant:\n%s", gotBackfilled, wantRewrite)
	}
}
