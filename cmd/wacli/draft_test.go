package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
)

// noSend has `draft send` hand its request to the test in place of
// WhatsApp, and returns what it was handed.
func noSend(t *testing.T, fail error) *[]request {
	t.Helper()
	var asked []request
	old := sendDraft
	sendDraft = func(_ *rootFlags, r request) (any, error) {
		asked = append(asked, r)
		if fail != nil {
			return nil, fail
		}
		return map[string]any{"id": "SENT1", "chat": r.To}, nil
	}
	t.Cleanup(func() { sendDraft = old })
	return &asked
}

// A draft is a file in the account's bookkeeping folder: nothing is added
// to a chat's folder, and nothing is sent until `draft send`.
func TestDraftWaitsInTheBookkeepingFolder(t *testing.T) {
	f := savedAccount(t)
	asked := noSend(t, nil)
	chat := filepath.Join(f.archiveDir, "+15551234567", "WhatsApp Chat - Maya", "_chat.txt")
	before, err := os.ReadFile(chat)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(sources.Env, src)

	printed, err := run(t, f, "draft", "create", "--to", "maya", "--message", "At one, then", "--json")
	if err != nil {
		t.Fatal(err)
	}
	made := decode[struct {
		draft.Row
		Replaced bool
	}](t, printed)
	if made.ID != "+15551234567/"+maya || made.Name != "Maya" || made.Text != "At one, then" || made.Cloud || made.Replaced {
		t.Fatalf("created %+v", made)
	}
	if _, err := os.Stat(filepath.Join(f.archiveDir, "+15551234567", ".wacli", draft.File)); err != nil {
		t.Fatalf("the draft is not in the bookkeeping folder: %v", err)
	}
	if after, _ := os.ReadFile(chat); string(after) != string(before) {
		t.Fatal("a draft changed the chat's folder")
	}
	// By the JID too, and the second replaces the first.
	if printed, err = run(t, f, "draft", "create", "--to", maya, "--message", "At two, then"); err != nil || !strings.Contains(printed, "It replaced the draft the chat had.") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	if _, err := run(t, f, "draft", "create", "--to", "Nobody", "--message", "x"); err == nil {
		t.Fatal("a draft for a chat that is not saved")
	}

	printed, _ = run(t, f, "draft", "list", "--json")
	if rows := decode[[]draft.Row](t, printed); len(rows) != 1 || rows[0].Text != "At two, then" || rows[0].Account != "+15551234567" || rows[0].Chat != maya {
		t.Fatalf("listed %+v", rows)
	}
	if printed, _ = run(t, f, "draft", "show", "+15551234567/"+maya); !strings.Contains(printed, "Draft for Maya") || !strings.Contains(printed, "At two, then") {
		t.Fatalf("shown %q", printed)
	}
	raw, _ := os.ReadFile(src)
	if got := string(raw); strings.Count(got, "\n") != 2 || !strings.Contains(got, `"app":"wacli","id":"+15551234567/`+maya+`","how":"listed","title":"Maya"`) ||
		!strings.Contains(got, `"how":"read","title":"Maya"`) || !strings.Contains(got, `"text":"At two, then"`) {
		t.Fatalf("sources:\n%s", got)
	}
	if len(*asked) != 0 {
		t.Fatalf("something was sent: %+v", *asked)
	}

	// Sent as `send text` sends: the same request, to the chat's JID, from
	// the account's folder.
	if printed, err = run(t, f, "draft", "send", "+15551234567/"+maya); err != nil || !strings.Contains(printed, "Sent the draft for Maya.") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	if want := (request{Op: "send", Account: "+15551234567", To: maya, Text: "At two, then"}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v", *asked)
	}
	if printed, _ = run(t, f, "draft", "list", "--count"); printed != "0\n" {
		t.Fatalf("drafts left: %q", printed)
	}
}

// A file with its caption goes as `send file` sends it, and a send that
// fails leaves the draft a draft.
func TestDraftWithAFile(t *testing.T) {
	f := savedAccount(t)
	file := filepath.Join(t.TempDir(), "minutes.pdf")
	if err := os.WriteFile(file, []byte("minutes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "draft", "create", "--to", "Book club", "--file", file, "--caption", "Minutes"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "draft", "edit", bookClub, "--caption", "The minutes"); err != nil {
		t.Fatal(err)
	}
	noSend(t, errors.New("not connected to WhatsApp"))
	if _, err := run(t, f, "draft", "send", bookClub); err == nil || !strings.Contains(err.Error(), "still a draft") {
		t.Fatalf("a send that failed: %v", err)
	}
	asked := noSend(t, nil)
	if _, err := run(t, f, "draft", "send", bookClub); err != nil {
		t.Fatal(err)
	}
	if want := (request{Op: "send", Account: "+15551234567", To: bookClub, File: file, Caption: "The minutes"}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v", *asked)
	}
	// Deleting sends nothing.
	run(t, f, "draft", "create", "--to", "Maya", "--message", "never mind")
	if printed, err := run(t, f, "draft", "delete", maya); err != nil || !strings.Contains(printed, "Deleted the draft for Maya.") {
		t.Fatalf("printed %q (%v)", printed, err)
	}
	if len(*asked) != 1 {
		t.Fatalf("a deleted draft was sent: %+v", *asked)
	}
}
