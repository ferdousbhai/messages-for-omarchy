package archive

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReplaceAttachmentAndMatches(t *testing.T) {
	ar, err := Open(Options{Root: t.TempDir(), Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := ar.EnsureChat("dana@s.whatsapp.net", "Dana", "dm", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Insert(Row{ID: "P1", TS: 1700000000, FromMe: true}, func(int) Entry {
		return Entry{Sender: "Alex", Omitted: "image omitted"}
	}); err != nil {
		t.Fatal(err)
	}

	writeTmp := func(body string) string {
		p := filepath.Join(ar.TmpDir(), "part")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sha := func(body string) []byte {
		s := sha256.Sum256([]byte(body))
		return s[:]
	}

	// Place SD attachment first.
	name, err := c.PlaceAttachment("P1", writeTmp("sd-bytes"), "00000000-PHOTO-2023-11-14-22-13-20.jpg")
	if err != nil || name == "" {
		t.Fatalf("PlaceAttachment: %q %v", name, err)
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	beforeChat, _ := os.ReadFile(filepath.Join(c.Dir(), ChatFile))

	if !c.AttachmentMatches("P1", sha("sd-bytes")) || c.AttachmentMatches("P1", sha("hd-bytes")) || c.AttachmentMatches("P1", nil) {
		t.Fatalf("AttachmentMatches mismatch on SD")
	}

	// ReplaceAttachment swaps bytes in place without dirtying _chat.txt.
	placed, err := c.ReplaceAttachment("P1", writeTmp("hd-bytes-larger"), name)
	if err != nil || placed {
		t.Fatalf("ReplaceAttachment: placed=%v err=%v", placed, err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(c.Dir(), name))
	if err != nil || string(gotBytes) != "hd-bytes-larger" {
		t.Fatalf("replaced bytes = %q err=%v", gotBytes, err)
	}
	if !c.AttachmentMatches("P1", sha("hd-bytes-larger")) {
		t.Fatalf("AttachmentMatches false after replace")
	}
	afterChat, _ := os.ReadFile(filepath.Join(c.Dir(), ChatFile))
	if string(afterChat) != string(beforeChat) {
		t.Fatalf("_chat.txt changed unexpectedly:\nbefore: %q\nafter:  %q", beforeChat, afterChat)
	}

	// ReplaceAttachment on an omitted entry places a new attachment (placed=true).
	if _, err := c.Insert(Row{ID: "P2", TS: 1700000010, FromMe: true}, func(int) Entry {
		return Entry{Sender: "Alex", Omitted: "image omitted"}
	}); err != nil {
		t.Fatal(err)
	}
	placed, err = c.ReplaceAttachment("P2", writeTmp("hd-only"), "00000001-PHOTO-2023-11-14-22-13-30.jpg")
	if err != nil || !placed {
		t.Fatalf("ReplaceAttachment on omitted: placed=%v err=%v", placed, err)
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	e2, _ := c.Get("P2")
	if e2.Attachment == "" || !c.AttachmentMatches("P2", sha("hd-only")) {
		t.Fatalf("omitted upgrade failed: %+v", e2)
	}

	// Deleted and NoFile entries drop src instead of replacing.
	if _, err := c.MarkDeleted("P1", DeletedByMe); err != nil {
		t.Fatal(err)
	}
	tmp := writeTmp("late-hd")
	if placed, err := c.ReplaceAttachment("P1", tmp, name); err != nil || placed {
		t.Fatalf("ReplaceAttachment on deleted: placed=%v err=%v", placed, err)
	}
	if exists(tmp) {
		t.Fatalf("temp file not dropped for deleted entry")
	}
	if err := c.MarkNoFile("P2"); err != nil {
		t.Fatal(err)
	}
	tmp = writeTmp("view-once-hd")
	if placed, err := c.ReplaceAttachment("P2", tmp, e2.Attachment); err != nil || placed {
		t.Fatalf("ReplaceAttachment on NoFile: placed=%v err=%v", placed, err)
	}
	if exists(tmp) || !c.AttachmentMatches("P2", sha("hd-only")) {
		t.Fatalf("NoFile entry modified")
	}
}

func TestMediaTypeOfRecognizesCollisionSuffix(t *testing.T) {
	for name, want := range map[string]string{
		"00000335-PHOTO-2026-12-15-10-05-42.jpg":   "image",
		"00000335-PHOTO-2026-12-15-10-05-42-2.jpg": "image",
		"00000010-VIDEO-2026-12-15-10-05-42-3.mp4": "video",
		"00000010-report.pdf":                      "document",
	} {
		if got := MediaTypeOf(name); got != want {
			t.Errorf("MediaTypeOf(%q) = %q, want %q", name, got, want)
		}
	}
}
