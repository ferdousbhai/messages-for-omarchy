package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

func said(t *testing.T, file string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if len(l) >= 8000 {
			t.Fatalf("a line of %d bytes", len(l))
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line %q: %v", l, err)
		}
		lines = append(lines, m)
	}
	return lines
}

type row struct {
	id, name, from, text string
	at                   time.Time
}

func item(r row) Item { return Chat("Personal", r.id, r.name, r.at, r.from, r.text) }

func TestEachChatACommandShowedIsALineAddedToTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(Env, file)
	Listed("wacli", []row{
		{"maya@s.whatsapp.net", "Maya", "Maya", "at one", time.UnixMilli(1700000120000)},
		{"club@g.us", "Book club", "Alex", "", time.Time{}},
		{"x@s.whatsapp.net", "", "", "a chat with no name is no item", time.Time{}},
	}, item)
	Read("wacli", []watch.Message{
		{Account: "Personal", Thread: "club@g.us", Chat: "Book club", At: 1, From: "Maya", Text: "older"},
		{Account: "Personal", Thread: "club@g.us", Chat: "Book club", At: 1700000180000, From: "Alex", Text: strings.Repeat("é", 400)},
	})
	Read("wacli", nil)
	Listed("wacli", []row{}, item)

	lines := said(t, file)
	if len(lines) != 3 {
		t.Fatalf("%d lines: %v", len(lines), lines)
	}
	want := map[string]any{"app": "wacli", "id": "Personal/maya@s.whatsapp.net", "how": "listed", "title": "Maya", "at": float64(1700000120000), "text": "at one"}
	if len(lines[0]) != len(want) {
		t.Errorf("a chat with its own newest message: %v", lines[0])
	}
	for k, v := range want {
		if lines[0][k] != v {
			t.Errorf("%s = %v, want %v", k, lines[0][k], v)
		}
	}
	// No time and no text: neither is said. A group's sender is.
	if l := lines[1]; len(l) != 5 || l["from"] != "Alex" || l["title"] != "Book club" {
		t.Errorf("a group with a file as its newest message: %v", l)
	}
	l := lines[2]
	if l["how"] != "read" || l["id"] != "Personal/club@g.us" || l["from"] != "Alex" || l["at"] != float64(1700000180000) {
		t.Errorf("a chat that was read: %v", l)
	}
	if text := l["text"].(string); utf8.RuneCountInString(text) != 300 || !utf8.ValidString(text) {
		t.Errorf("its text is %d characters", utf8.RuneCountInString(text))
	}
}

func TestAListSaysTheChatsWrittenToLast(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(Env, file)
	var rows []row
	for i := range 120 {
		rows = append(rows, row{id: strconv.Itoa(i), name: "Chat " + strconv.Itoa(i), at: time.UnixMilli(int64(1000 + i))})
	}
	Listed("tgcli", rows, item)
	lines := said(t, file)
	if len(lines) != 50 || lines[0]["title"] != "Chat 119" || lines[49]["title"] != "Chat 70" {
		t.Fatalf("%d lines, from %v to %v", len(lines), lines[0]["title"], lines[len(lines)-1]["title"])
	}
}

func TestNothingIsWrittenWhereNobodyAsked(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	msgs := []watch.Message{{Account: "Personal", Thread: "1", Chat: "Maya", At: 1, Text: "hello"}}
	t.Setenv(Env, "")
	Read("sigcli", msgs)
	Listed("sigcli", []row{{id: "1", name: "Maya"}}, item)
	// A file that cannot be written changes nothing.
	t.Setenv(Env, filepath.Join(dir, "no such folder", "sources.jsonl"))
	Read("sigcli", msgs)
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("written: %v", left)
	}
}
