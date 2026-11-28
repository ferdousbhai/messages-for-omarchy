package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBarLineIsWrittenOnChangeAndSaidAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages", "whatsapp.json")
	b := &bar{path: path}
	read := func() barLine {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var l barLine
		if err := json.Unmarshal(data, &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	now := time.Unix(1764300000, 0)
	accts := []barAccount{{Name: "Personal", State: "connected"}, {Name: "+15551234567", State: "unlinked"}}
	b.say("/home/alex/WhatsApp", accts, now)
	if l := read(); l.At != now.Unix() || l.Folder != "/home/alex/WhatsApp" || len(l.Accounts) != 2 || l.Accounts[1].State != "unlinked" {
		t.Fatalf("first line: %+v", l)
	}

	// Nothing changed: nothing is written until the line is getting old.
	b.say("/home/alex/WhatsApp", accts, now.Add(5*time.Second))
	if l := read(); l.At != now.Unix() {
		t.Fatalf("written again with nothing new: %+v", l)
	}
	b.say("/home/alex/WhatsApp", accts, now.Add(barAgain))
	if l := read(); l.At != now.Add(barAgain).Unix() {
		t.Fatalf("not said again: %+v", l)
	}

	// A change is written at once.
	later := now.Add(barAgain + time.Second)
	accts = []barAccount{{Name: "Personal", State: "connected", Unread: 2}, accts[1]}
	b.say("/home/alex/WhatsApp", accts, later)
	if l := read(); l.At != later.Unix() || l.Accounts[0].Unread != 2 {
		t.Fatalf("change not written: %+v", l)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the line is readable by others: %v %v", info.Mode(), err)
	}
}
