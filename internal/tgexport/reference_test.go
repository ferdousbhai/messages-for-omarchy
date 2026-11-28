package tgexport

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TGCLI_REFERENCE_EXPORT points at a folder holding a real single-chat
// export's result.json ("Export chat history", format JSON) to check the
// reader and the writer against. Real exports hold private data and are
// never committed. Set TZ to the zone the export was made in if any of its
// messages has reactions (their dates carry no unix time).
func TestRoundTripReferenceExport(t *testing.T) {
	dir := os.Getenv("TGCLI_REFERENCE_EXPORT")
	if dir == "" {
		t.Skip("TGCLI_REFERENCE_EXPORT not set")
	}
	want, err := os.ReadFile(filepath.Join(dir, ResultFile))
	if err != nil {
		t.Fatal(err)
	}

	// Taken in as it is: every message reads into a Message and writes back
	// the same bytes.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ChatExport"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ChatExport", ResultFile), want, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Options{Root: root, Location: time.Local, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	chats := s.Chats()
	if len(chats) != 1 {
		t.Fatalf("the export was not taken in: %v", chats)
	}
	src, err := s.Chat(chats[0].Peer)
	if err != nil {
		t.Fatal(err)
	}
	var msgs []*Message
	differ := 0
	for raw, err := range src.RawMessages() {
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeMessage(raw, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Encode(time.Local); !bytes.Equal(got, raw) {
			if differ++; differ <= 5 {
				t.Errorf("message %d reads and writes back differently\n got: %s\nwant: %s", m.ID, got, raw)
			}
		}
		msgs = append(msgs, m)
	}
	if differ > 0 {
		t.Fatalf("%d of %d messages differ", differ, len(msgs))
	}

	// Written from nothing: the same file.
	out, err := Open(Options{Root: t.TempDir(), Location: time.Local, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	hdr := src.Header()
	dst, _, err := out.EnsureChat(chats[0].Peer, hdr.Type, hdr.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) > 1 { // the newer half first, to go through both ways of writing
		if err := dst.Insert(msgs[len(msgs)/2:]...); err != nil {
			t.Fatal(err)
		}
	}
	if err := dst.Insert(msgs...); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst.Dir(), ResultFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the export written back differs: %d bytes, want %d", len(got), len(want))
	}
}
