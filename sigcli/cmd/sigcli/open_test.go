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

// Every id a command says to GHOST_SOURCES is one `sigcli open` takes: a
// chat's, a draft's and a search hit's each open their chat in the app.
func TestOpenTakesEveryIDTheSourcesSay(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")
	links := noApp(t)
	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)
	for _, args := range [][]string{
		{"chats"},
		{"messages", "--chat", "1"},
		{"draft", "create", "--to", "1", "--message", "See you there"},
		{"draft", "list"},
		{"draft", "show", "+15550100/1"},
	} {
		e.ok(args...)
	}
	var msgs []struct{ ID string }
	data(t, e.ok("messages", "--chat", "1", "--json"), &msgs)
	if len(msgs) == 0 || msgs[0].ID == "" {
		t.Fatalf("messages --json returned no message id: %+v", msgs)
	}
	hit := msgs[0].ID
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	const sam = "messages:chat/signal/%2B15550100/1"
	opened := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		var l struct{ App, ID string }
		if err := json.Unmarshal([]byte(line), &l); err != nil || l.App != "sigcli" || l.ID == "" {
			t.Fatalf("sources line %q (%v)", line, err)
		}
		*links = nil
		if printed := e.ok("open", l.ID); len(*links) != 1 || !strings.Contains(printed, "Opened Sam Okafor in Messages.") {
			t.Fatalf("open %q: started %q, printed %q", l.ID, *links, printed)
		}
		opened[l.ID] = (*links)[0]
	}
	if len(opened) != 1 || opened["+15550100/1"] != sam {
		t.Fatalf("opened %q", opened)
	}
	if after, _ := os.ReadFile(src); string(after) != string(raw) {
		t.Fatal("open said a source")
	}

	*links = nil
	var got struct{ Account, Chat, Message, Name, Link string }
	data(t, e.ok("open", "+15550100/1#"+hit, "--json"), &got)
	if got.Account != "+15550100" || got.Chat != "1" || got.Message != hit || got.Name != "Sam Okafor" || got.Link != sam+"/"+hit {
		t.Fatalf("answered %+v", got)
	}
	*links = nil
	if printed := e.ok("open"); len(*links) != 1 || (*links)[0] != "" || printed != "Opened Messages.\n" {
		t.Fatalf("open: started %q, printed %q", *links, printed)
	}

	// What is not a saved chat's id opens nothing.
	*links = nil
	for id, exit := range map[string]int{
		"1":                    out.ExitError,
		"+15550100/Sam Okafor": out.ExitNotFound,
		"+15550100/99":         out.ExitNotFound,
		"+15550100/1#":         out.ExitError,
		"+15550100/1/extra":    out.ExitError,
		"Nobody/1":             out.ExitNotFound, // a folder that is no account's
	} {
		if _, err := e.run("open", id); out.ExitCode(err) != exit {
			t.Errorf("open %q: %v (exit %d, want %d)", id, err, out.ExitCode(err), exit)
		}
	}
	// Nor does an answer that cannot be written as it was asked for.
	for _, flag := range []string{"--count", "--ids-only"} {
		if _, err := e.run("open", "+15550100/1", flag); out.Describe(err).Code != "usage" {
			t.Errorf("open %s: %v", flag, err)
		}
	}
	if len(*links) != 0 {
		t.Fatalf("the app was started: %q", *links)
	}
}
