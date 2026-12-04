package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sigexport"
)

// A draft is a file in the account's bookkeeping folder: main.jsonl, which
// is Signal's export, gets nothing of it, and Signal is told nothing until
// `draft send`, which sends as `send` does.
func TestDraftWaitsUntilItIsSent(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")
	main := filepath.Join(e.dir(), "+15550100", "main.jsonl")
	before, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)

	var made struct {
		draft.Row
		Replaced bool
	}
	data(t, e.ok("draft", "create", "--to", "sam okafor", "--message", "See you there", "--json"), &made)
	if made.ID != "+15550100/1" || made.Chat != "1" || made.Name != "Sam Okafor" || made.Text != "See you there" || made.Cloud || made.Replaced {
		t.Fatalf("created %+v", made)
	}
	if _, err := os.Stat(filepath.Join(e.dir(), "+15550100", sigexport.MetaDir, draft.File)); err != nil {
		t.Fatalf("the draft is not in the bookkeeping folder: %v", err)
	}
	if out := e.ok("draft", "create", "--to", "1", "--message", "See you at six"); !strings.Contains(out, "It replaced the draft the chat had.") || !strings.Contains(out, "on this computer only") {
		t.Fatalf("printed %q", out)
	}
	if _, err := e.run("draft", "create", "--to", "Nobody", "--message", "x"); err == nil {
		t.Fatal("a draft for a chat that is not saved")
	}
	var rows []draft.Row
	data(t, e.ok("draft", "list", "--json"), &rows)
	if len(rows) != 1 || rows[0].Text != "See you at six" {
		t.Fatalf("listed %+v", rows)
	}
	if out := e.ok("draft", "show", "+15550100/1"); !strings.Contains(out, "Draft for Sam Okafor") || !strings.Contains(out, "See you at six") {
		t.Fatalf("shown %q", out)
	}
	raw, _ := os.ReadFile(src)
	if got := string(raw); strings.Count(got, "\n") != 2 || !strings.Contains(got, `"app":"sigcli","id":"+15550100/1","how":"listed","title":"Sam Okafor"`) || !strings.Contains(got, `"how":"read"`) {
		t.Fatalf("sources:\n%s", got)
	}
	if after, _ := os.ReadFile(main); string(after) != string(before) {
		t.Fatal("a draft changed main.jsonl")
	}
	if len(w.sent) != 0 {
		t.Fatalf("a draft was sent: %v", w.sent)
	}

	e.ok("draft", "edit", "1", "--message", "See you at seven")
	if out := e.ok("draft", "send", "+15550100/1"); !strings.Contains(out, "Sent the draft for Sam Okafor.") {
		t.Fatalf("printed %q", out)
	}
	if got := strings.Join(w.sent, "\n"); got != samACI+"|See you at seven|.|0" {
		t.Fatalf("sent to Signal:\n%s", got)
	}
	if out := e.ok("draft", "list", "--count"); out != "0\n" {
		t.Fatalf("drafts left: %q", out)
	}

	// A file with its caption, as `send file` sends it; a deleted draft is
	// never sent.
	file := filepath.Join(e.base, "chart.pdf")
	os.WriteFile(file, []byte("%PDF"), 0o600)
	e.ok("draft", "create", "--to", "Sam Okafor", "--file", file, "--caption", "the chart")
	e.ok("draft", "send", "1")
	e.ok("draft", "create", "--to", "Sam Okafor", "--message", "never mind")
	e.ok("draft", "delete", "1")
	if got := strings.Join(w.sent[1:], "\n"); got != samACI+"|the chart|chart.pdf|0" {
		t.Fatalf("sent to Signal after:\n%s", got)
	}
}
