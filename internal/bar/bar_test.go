package bar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLineIsWrittenOnChangeAndSaidAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages", "whatsapp.json")
	w := &Writer{Path: path}
	read := func() Line {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var l Line
		if err := json.Unmarshal(data, &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	now := time.Unix(1764300000, 0)
	accts := []Account{{Name: "Personal", State: "connected"}, {Name: "+15551234567", State: "unlinked"}}
	w.Say("/home/alex/WhatsApp", accts, now)
	if l := read(); l.At != now.Unix() || l.Folder != "/home/alex/WhatsApp" || len(l.Accounts) != 2 || l.Accounts[1].State != "unlinked" {
		t.Fatalf("first line: %+v", l)
	}

	// Nothing changed: nothing is written until the line is getting old.
	w.Say("/home/alex/WhatsApp", accts, now.Add(5*time.Second))
	if l := read(); l.At != now.Unix() {
		t.Fatalf("written again with nothing new: %+v", l)
	}
	w.Say("/home/alex/WhatsApp", accts, now.Add(Again))
	if l := read(); l.At != now.Add(Again).Unix() {
		t.Fatalf("not said again: %+v", l)
	}

	// A change is written at once.
	later := now.Add(Again + time.Second)
	accts = []Account{{Name: "Personal", State: "connected", Unread: 2}, accts[1]}
	w.Say("/home/alex/WhatsApp", accts, later)
	if l := read(); l.At != later.Unix() || l.Accounts[0].Unread != 2 {
		t.Fatalf("change not written: %+v", l)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the line is readable by others: %v %v", info.Mode(), err)
	}
	w.Remove()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the line outlived its sync: %v", err)
	}
}

func TestPathNeedsARuntimeDirectory(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	if p := Path("whatsapp"); p != "" {
		t.Fatalf("a path without a runtime directory: %q", p)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	if p := Path("telegram"); p != "/run/user/1000/messages/telegram.json" {
		t.Fatalf("path: %q", p)
	}
}
