package bar

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

// The unread chats are named within bounds: a bar reads the line, and other
// people choose the names.
func TestChatsAreNamedWithinBounds(t *testing.T) {
	if got := named(nil); got != nil {
		t.Fatalf("no chats: %v", got)
	}
	if got := named([]string{"", " \n "}); got != nil {
		t.Fatalf("chats without a name: %v", got)
	}
	long := strings.Repeat("é", 3*MaxName)
	got := named([]string{"Dana Lee", "", "Book\nclub\t <img src=x>", long})
	if len(got) != 3 || got[0].Name != "Dana Lee" || got[1].Name != "Book club <img src=x>" {
		t.Fatalf("names: %+v", got)
	}
	if n := utf8.RuneCountInString(got[2].Name); n != MaxName || !strings.HasSuffix(got[2].Name, "…") || !utf8.ValidString(got[2].Name) {
		t.Fatalf("a long name is %d characters: %q", n, got[2].Name)
	}
	var many []string
	for i := range 3 * MaxChats {
		many = append(many, fmt.Sprintf("Chat %d", i))
	}
	if got := named(many); len(got) != MaxChats || got[0].Name != "Chat 0" || got[MaxChats-1].Name != fmt.Sprintf("Chat %d", MaxChats-1) {
		t.Fatalf("%d chats named, from %q", len(got), got[0].Name)
	}
}

// The names are a field added to the line: an account without unread chats
// is written as it always was, and one with them only gains "chats".
func TestLineOnlyGainsTheChats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages", "signal.json")
	w := &Writer{Path: path}
	now := time.Unix(1764300000, 0)
	w.Say("/home/alex/Signal", []Account{
		{Name: "Personal", State: "connected", Unread: 2, Chats: named([]string{"Dana Lee", "Book club"})},
		{Name: "Work", State: "connected"},
	}, now)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":1764300000,"folder":"/home/alex/Signal","accounts":[` +
		`{"name":"Personal","state":"connected","unread":2,"chats":[{"name":"Dana Lee"},{"name":"Book club"}]},` +
		`{"name":"Work","state":"connected","unread":0}]}`
	if string(data) != want {
		t.Fatalf("the line:\n%s\nwant:\n%s", data, want)
	}
	// The same chats in another order are news; the same again are not.
	w.Say("/home/alex/Signal", []Account{
		{Name: "Personal", State: "connected", Unread: 2, Chats: named([]string{"Book club", "Dana Lee"})},
		{Name: "Work", State: "connected"},
	}, now.Add(time.Second))
	var l Line
	if data, _ = os.ReadFile(path); json.Unmarshal(data, &l) != nil || l.At != now.Unix()+1 || l.Accounts[0].Chats[0].Name != "Book club" {
		t.Fatalf("a new order was not written: %s", data)
	}
	w.Say("/home/alex/Signal", []Account{
		{Name: "Personal", State: "connected", Unread: 2, Chats: named([]string{"Book club", "Dana Lee"})},
		{Name: "Work", State: "connected"},
	}, now.Add(2*time.Second))
	if data, _ = os.ReadFile(path); json.Unmarshal(data, &l) != nil || l.At != now.Unix()+1 {
		t.Fatalf("written again with nothing new: %s", data)
	}
}

// named is chats by name alone, as a line carries them.
func named(names []string) []Chat {
	chats := make([]Chat, len(names))
	for i, name := range names {
		chats[i].Name = name
	}
	return Clean(chats)
}

// A line from 0.30.0 says who waits in the Screener and when each chat was
// last written to; one without them reads as before.
func TestLineGainsTheScreenerAndTimes(t *testing.T) {
	line := Line{At: 1, Folder: "/f", Accounts: []Account{{
		Name: "Personal", State: "connected", Unread: 1,
		Chats:   Clean([]Chat{{Name: "Dana Lee", At: 1764299940}}),
		Waiting: 1, Screener: Clean([]Chat{{Name: "Sam\nRivera", At: 1764298000}}),
	}}}
	data, err := json.Marshal(line)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":1,"folder":"/f","accounts":[{"name":"Personal","state":"connected","unread":1,"chats":[{"name":"Dana Lee","at":1764299940}],"waiting":1,"screener":[{"name":"Sam Rivera","at":1764298000}]}]}`
	if string(data) != want {
		t.Fatalf("line %s\nwant %s", data, want)
	}
	quiet, _ := json.Marshal(Account{Name: "Work", State: "connected", Chats: named([]string{"Book club"})})
	if got := string(quiet); got != `{"name":"Work","state":"connected","unread":0,"chats":[{"name":"Book club"}]}` {
		t.Fatalf("an account nobody waits for: %s", got)
	}
}
