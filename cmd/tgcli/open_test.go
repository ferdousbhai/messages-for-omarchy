package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/open"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
)

// No test starts the Messages app: one that reaches it without noApp fails.
func init() {
	open.Start = func(string) error { panic("a test started the Messages app") }
}

// noApp has `open` hand its link to the test in place of the Messages app,
// and returns what it was handed.
func noApp(t *testing.T) *[]string {
	t.Helper()
	var links []string
	old := open.Start
	open.Start = func(link string) error {
		links = append(links, link)
		return nil
	}
	t.Cleanup(func() { open.Start = old })
	return &links
}

// Every id a command says to GHOST_SOURCES is one `tgcli open` takes: a
// chat's, a draft's and a search hit's each open their chat in the app.
func TestOpenTakesEveryIDTheSourcesSay(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(noorPeer, noorPeer, 6, "two")
	e.link(w)
	links := noApp(t)
	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)
	for _, args := range [][]string{
		{"chats"},
		{"messages", "--chat", "Sam Lee"},
		{"search", "one"},
		{"draft", "create", "--to", "Sam Lee", "--message", "Lunch at one?"},
		{"draft", "create", "--to", "@patokafor", "--message", "Hello Pat"},
		{"draft", "list"},
		{"draft", "show", "+15550100/user102"},
		{"draft", "show", "+15550100/@patokafor"},
	} {
		e.ok(args...)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	const sam = "messages:chat/telegram/%2B15550100/user102"
	const pat = "messages:chat/telegram/%2B15550100/%40patokafor"
	opened := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		var l struct{ App, ID string }
		if err := json.Unmarshal([]byte(line), &l); err != nil || l.App != "tgcli" || l.ID == "" {
			t.Fatalf("sources line %q (%v)", line, err)
		}
		*links = nil
		if printed := e.ok("open", l.ID); len(*links) != 1 || !strings.Contains(printed, " in Messages.") {
			t.Fatalf("open %q: started %q, printed %q", l.ID, *links, printed)
		}
		opened[l.ID] = (*links)[0]
	}
	if len(opened) != 4 || opened["+15550100/user102"] != sam || opened["+15550100/user102#5"] != sam+"/5" ||
		opened["+15550100/user103"] == "" || opened["+15550100/@patokafor"] != pat {
		t.Fatalf("opened %q", opened)
	}
	if after, _ := os.ReadFile(src); string(after) != string(raw) {
		t.Fatal("open said a source")
	}

	*links = nil
	got := e.data("open", "+15550100/user102#5").(map[string]any)
	if got["account"] != "+15550100" || got["chat"] != "user102" || got["message"] != "5" || got["name"] != "Sam Lee" || got["link"] != sam+"/5" {
		t.Fatalf("answered %v", got)
	}
	*links = nil
	if printed := e.ok("open"); len(*links) != 1 || (*links)[0] != "" || printed != "Opened Messages.\n" {
		t.Fatalf("open: started %q, printed %q", *links, printed)
	}

	// What is not a saved chat's id opens nothing.
	*links = nil
	for id, exit := range map[string]int{
		"user102":                 out.ExitError,
		"+15550100/Sam Lee":       out.ExitNotFound,
		"+15550100/user999":       out.ExitNotFound,
		"+15550100/user102#":      out.ExitError,
		"+15550100/user102/extra": out.ExitError,
		"Nobody/user102":          out.ExitNotFound, // a folder that is no account's
	} {
		if _, _, err := e.run("open", id); out.ExitCode(err) != exit {
			t.Errorf("open %q: %v (exit %d, want %d)", id, err, out.ExitCode(err), exit)
		}
	}
	// Nor does an answer that cannot be written as it was asked for.
	for _, flag := range []string{"--count", "--ids-only"} {
		if _, _, err := e.run("open", "+15550100/user102", flag); out.Describe(err).Code != "usage" {
			t.Errorf("open %s: %v", flag, err)
		}
	}
	if len(*links) != 0 {
		t.Fatalf("the app was started: %q", *links)
	}
}
