package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/github"
)

// gh is a stand-in for the gh command: made-up notifications, and a record
// of what was asked.
type gh struct {
	mu        sync.Mutex
	asked     []string
	signedOut bool
	list      string
}

func (g *gh) run(_ context.Context, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, strings.Join(args, " "))
	if g.signedOut {
		return nil, github.ErrSignedOut
	}
	switch {
	case len(args) > 1 && args[1] == "user":
		return []byte("sam\n"), nil
	case len(args) > 3 && args[3] == "notifications":
		return []byte(g.list), nil
	case len(args) == 2 && strings.HasSuffix(args[1], "/comments/900"):
		return []byte(`{"body":"@sam it is, since the clocks changed","html_url":"https://github.com/harbour/tides/issues/7#issuecomment-900","user":{"login":"maya"}}`), nil
	case len(args) == 2:
		return nil, fmt.Errorf("gh: HTTP 404")
	}
	return nil, nil
}

const listed = `[
 {"id":"101","unread":true,"reason":"mention","updated_at":"2026-03-01T10:00:00Z",
  "subject":{"title":"Tide table is off by an hour","url":"https://api.github.com/repos/harbour/tides/issues/7",
   "latest_comment_url":"https://api.github.com/repos/harbour/tides/issues/comments/900","type":"Issue"},
  "repository":{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}},
 {"id":"103","unread":false,"reason":"author","updated_at":"2026-02-27T09:00:00Z",
  "subject":{"title":"Which harbour next?","url":null,"latest_comment_url":null,"type":"Discussion"},
  "repository":{"full_name":"harbour/tides","html_url":"https://github.com/harbour/tides"}}
]`

var printed, logged bytes.Buffer

func TestMain(m *testing.M) {
	stdout, stderr = &printed, &logged
	os.Exit(m.Run())
}

// run runs ghcli with args on g and gives what it printed and its error.
func run(t *testing.T, g *gh, args ...string) (string, error) {
	t.Helper()
	t.Setenv("GHOST_SOURCES", "")
	client = &github.Client{Run: g.run}
	printed.Reset()
	logged.Reset()
	root := newRoot()
	root.SetArgs(args)
	err := root.Execute()
	return printed.String(), err
}

func data[T any](t *testing.T, text string) T {
	t.Helper()
	var e struct {
		OK   bool `json:"ok"`
		Data T    `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &e); err != nil || !e.OK {
		t.Fatalf("not an answer: %q (%v)", text, err)
	}
	return e.Data
}

func TestChatsAreTheOtherToolsRows(t *testing.T) {
	g := &gh{list: listed}
	text, err := run(t, g, "chats", "--json")
	if err != nil {
		t.Fatal(err)
	}
	rows := data[[]map[string]any](t, text)
	if len(rows) != 2 {
		t.Fatalf("rows: %v", rows)
	}
	want := map[string]any{
		"account": "sam", "name": "tides#7: Tide table is off by an hour", "id": "101", "kind": "issue",
		"last": "2026-03-01T10:00:00Z", "unread": true, "muted": false, "archived": false, "screen": "in",
		"last_from": "maya", "last_from_me": false, "last_kind": "text", "last_text": "@sam it is, since the clocks changed",
		"url": "https://github.com/harbour/tides/issues/7#issuecomment-900", "repo": "harbour/tides", "reason": "mention",
	}
	for k, v := range want {
		if rows[0][k] != v {
			t.Errorf("%s: %v, want %v", k, rows[0][k], v)
		}
	}
	if len(rows[0]) != len(want) {
		t.Errorf("chats --json has other fields: %v", rows[0])
	}
	if rows[1]["name"] != "tides: Which harbour next?" || rows[1]["last_kind"] != "" || rows[1]["unread"] != false {
		t.Errorf("the discussion: %v", rows[1])
	}
	if text, _ = run(t, g, "chats", "--json", "--query", "HARBOUR NEXT"); len(data[[]map[string]any](t, text)) != 1 {
		t.Errorf("--query: %s", text)
	}
}

func TestMessagesGiveTheNewestComment(t *testing.T) {
	g := &gh{list: listed}
	text, err := run(t, g, "messages", "--account", "sam", "--chat", "101", "--limit", "60", "--json")
	if err != nil {
		t.Fatal(err)
	}
	msgs := data[[]map[string]any](t, text)
	if len(msgs) != 1 || msgs[0]["thread"] != "101" || msgs[0]["from"] != "maya" || msgs[0]["kind"] != "text" ||
		msgs[0]["text"] != "@sam it is, since the clocks changed" || msgs[0]["at"] != float64(1772359200000) ||
		msgs[0]["ref"] != "https://github.com/harbour/tides/issues/7#issuecomment-900" {
		t.Fatalf("messages: %v", msgs)
	}
	// One with no words to give: its title, as a system line.
	text, _ = run(t, g, "messages", "--chat", "103", "--json")
	if m := data[[]map[string]any](t, text); m[0]["kind"] != "system" || m[0]["text"] != "Which harbour next?" {
		t.Fatalf("the discussion: %v", m)
	}
	if _, err := run(t, g, "messages", "--chat", "999", "--json"); err == nil || !strings.Contains(err.Error(), "no notification") {
		t.Fatalf("an unknown one: %v", err)
	}
}

func TestMarkReadAndArchiveAskGitHub(t *testing.T) {
	g := &gh{list: listed}
	if text, err := run(t, g, "mark-read", "--account", "sam", "--chat", "101", "--json"); err != nil || data[map[string]any](t, text)["chat"] != "101" {
		t.Fatalf("mark-read: %q, %v", text, err)
	}
	if text, err := run(t, g, "archive", "--chat", "101", "--json"); err != nil || data[map[string]any](t, text)["archived"] != true {
		t.Fatalf("archive: %q, %v", text, err)
	}
	want := "api --method PATCH notifications/threads/101|api --method DELETE notifications/threads/101"
	if got := strings.Join(g.asked, "|"); got != want {
		t.Fatalf("asked %q", got)
	}
	if _, err := run(t, g, "archive", "--chat", "../user", "--json"); err == nil {
		t.Fatal("a path was taken for an ID")
	}
	// No sending, and no way back from done.
	for _, command := range []string{"send", "unarchive", "screener"} {
		if _, err := run(t, g, command); err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Errorf("%s: %v", command, err)
		}
	}
}

func TestDoctorSaysWhetherGhIsSignedIn(t *testing.T) {
	text, err := run(t, &gh{}, "doctor", "--json")
	if err != nil {
		t.Fatal(err)
	}
	d := data[map[string]any](t, text)
	account := d["accounts"].([]any)[0].(map[string]any)
	if d["sync_running"] != true || account["account"] != "sam" || account["linked"] != true || account["connected"] != true {
		t.Fatalf("signed in: %v", d)
	}
	text, _ = run(t, &gh{signedOut: true}, "doctor", "--json")
	d = data[map[string]any](t, text)
	account = d["accounts"].([]any)[0].(map[string]any)
	if d["sync_running"] != false || account["linked"] != false || !strings.Contains(fmt.Sprint(account["problems"]), "gh auth login") {
		t.Fatalf("signed out: %v", d)
	}
	if _, err := run(t, &gh{signedOut: true}, "chats", "--json"); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("chats signed out: %v", err)
	}
}

func TestWatchPrintsWhatIsUnreadAndNewer(t *testing.T) {
	client = &github.Client{Run: (&gh{list: listed}).run}
	printed.Reset()
	// Since before the issue was written in: it is printed; the read discussion never is.
	newest, err := watchOnce(context.Background(), time.UnixMilli(1772000000000), true)
	if err != nil || newest.UnixMilli() != 1772359200000 {
		t.Fatalf("newest %v, %v", newest, err)
	}
	lines := strings.Split(strings.TrimSpace(printed.String()), "\n")
	var m map[string]any
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &m) != nil || m["thread"] != "101" || m["account"] != "sam" || m["from"] != "maya" {
		t.Fatalf("watch printed %q", printed.String())
	}
	// Asked again from there, nothing is new.
	printed.Reset()
	if _, err := watchOnce(context.Background(), newest, true); err != nil || printed.Len() != 0 {
		t.Fatalf("printed %q again (%v)", printed.String(), err)
	}
	// Signed out, it ends at once and says why.
	if _, err := run(t, &gh{signedOut: true}, "watch"); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("watch signed out: %v", err)
	}
}
