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
func noApp(t *testing.T, fail error) *[]string {
	t.Helper()
	var links []string
	old := open.Start
	open.Start = func(link string) error {
		links = append(links, link)
		return fail
	}
	t.Cleanup(func() { open.Start = old })
	return &links
}

// said is the ids the commands run so far said to GHOST_SOURCES, in order.
func said(t *testing.T, file string) []string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for line := range strings.Lines(string(raw)) {
		var l struct{ App, ID string }
		if err := json.Unmarshal([]byte(line), &l); err != nil || l.App != "wacli" || l.ID == "" {
			t.Fatalf("sources line %q (%v)", line, err)
		}
		ids = append(ids, l.ID)
	}
	return ids
}

// Every id a command says to GHOST_SOURCES is one `wacli open` takes: a
// chat's, a draft's and a search hit's each open their chat in the app.
func TestOpenTakesEveryIDTheSourcesSay(t *testing.T) {
	f := savedAccount(t)
	links := noApp(t, nil)
	src := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(sources.Env, src)
	for _, args := range [][]string{
		{"chats"},
		{"messages", "--chat", "maya"},
		{"search", "at", "one"},
		{"screener"},
		{"draft", "create", "--to", "maya", "--message", "At two, then"},
		{"draft", "create", "--to", "+655550199", "--message", "Hello new contact"},
		{"draft", "list"},
		{"draft", "show", "+15551234567/" + maya},
		{"draft", "show", "+15551234567/655550199@s.whatsapp.net"},
	} {
		if _, err := run(t, f, args...); err != nil {
			t.Fatalf("wacli %v: %v", args, err)
		}
	}
	ids := said(t, src)
	chat := "messages:chat/whatsapp/%2B15551234567/14155550100%40s.whatsapp.net"
	club := "messages:chat/whatsapp/%2B15551234567/120363000000000009%40g.us"
	unsaved := "messages:chat/whatsapp/%2B15551234567/655550199%40s.whatsapp.net"
	want := map[string]string{
		"+15551234567/" + maya:                  chat,
		"+15551234567/" + bookClub:              club,
		"+15551234567/" + maya + "#M3":          chat + "/M3",
		"+15551234567/655550199@s.whatsapp.net": unsaved,
	}
	if len(ids) != 9 {
		t.Fatalf("the sources say %q", ids)
	}
	for _, id := range ids {
		link, ok := want[id]
		if !ok {
			t.Fatalf("the sources say an id of no known shape: %q", id)
		}
		*links = nil
		if printed, err := run(t, f, "open", id); err != nil || len(*links) != 1 || (*links)[0] != link || !strings.Contains(printed, " in Messages.") {
			t.Fatalf("open %q: started %q, printed %q (%v)", id, *links, printed, err)
		}
	}
	if got := said(t, src); len(got) != len(ids) {
		t.Fatalf("open said a source: %q", got[len(ids):])
	}

	// For a program, what was opened.
	*links = nil
	printed, err := run(t, f, "open", "+15551234567/"+maya+"#M3", "--json")
	if err != nil {
		t.Fatal(err)
	}
	got := decode[struct{ ID, Account, Chat, Message, Name, Link string }](t, printed)
	if got.ID != "+15551234567/"+maya+"#M3" || got.Account != "+15551234567" || got.Chat != maya || got.Message != "M3" || got.Name != "Maya" || got.Link != chat+"/M3" {
		t.Fatalf("answered %+v", got)
	}
	// Without an id, the app as it was.
	*links = nil
	if printed, err := run(t, f, "open"); err != nil || len(*links) != 1 || (*links)[0] != "" || printed != "Opened Messages.\n" {
		t.Fatalf("open: started %q, printed %q (%v)", *links, printed, err)
	}
}

// An id that is not a saved chat's opens nothing, and says why.
func TestOpenRefusesWhatIsNotItsOwn(t *testing.T) {
	f := savedAccount(t)
	links := noApp(t, nil)
	for id, exit := range map[string]int{
		maya:                            out.ExitError, // no account folder
		"+15551234567":                  out.ExitError,
		"+15551234567/" + maya + "#":    out.ExitError,
		"+15551234567/Maya":             out.ExitNotFound, // a name is not an id
		"+15551234567/1@s.whatsapp.net": out.ExitNotFound,
		"Nobody/" + maya:                out.ExitNotFound, // a folder that is no account's
		"15551234567/" + maya:           out.ExitNotFound, // the account by its number is not its folder
		"-x/" + maya:                    out.ExitError,
		"a/b/c":                         out.ExitError,
	} {
		if _, err := run(t, f, "open", id); out.ExitCode(err) != exit {
			t.Errorf("open %q: %v (exit %d, want %d)", id, err, out.ExitCode(err), exit)
		}
	}
	// Nor does an answer that cannot be written as it was asked for.
	for _, flag := range []string{"--count", "--ids-only"} {
		if _, err := run(t, f, "open", "+15551234567/"+maya, flag); out.Describe(err).Code != "usage" {
			t.Errorf("open %s: %v", flag, err)
		}
	}
	if _, err := run(t, f, "open", "+15551234567/"+maya, "+15551234567/"+bookClub); err == nil {
		t.Error("open took two ids")
	}
	if len(*links) != 0 {
		t.Fatalf("the app was started: %q", *links)
	}
}

// Without the Messages app, `open` fails and says so.
func TestOpenWithoutTheApp(t *testing.T) {
	f := savedAccount(t)
	noApp(t, open.ErrNotInstalled)
	if printed, err := run(t, f, "open", "+15551234567/"+maya); err == nil || !strings.Contains(err.Error(), "not installed") || printed != "" {
		t.Fatalf("printed %q (%v)", printed, err)
	}
}
