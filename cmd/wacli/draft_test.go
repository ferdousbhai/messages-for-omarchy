package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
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

func TestSendMarkdownDraft(t *testing.T) {
	f := savedAccount(t)
	src := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv(sources.Env, src)
	dir := t.TempDir()
	attach := filepath.Join(dir, "invoice.pdf")
	if err := os.WriteFile(attach, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run validates recipient without sending or deleting the file.
	md := filepath.Join(dir, "maya.md")
	if err := os.WriteFile(md, []byte("---\nto: Maya\nfile: ./invoice.pdf\n---\n\nSee attached.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := noSend(t, nil)
	printed, err := run(t, f, "send", "draft", md, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	dry := decode[draft.DryRunResult](t, printed)
	if !dry.DryRun || dry.Account != "+15551234567" || dry.Chat != maya || dry.Name != "Maya" || dry.File != attach || dry.Text != "See attached." {
		t.Fatalf("dry-run %+v", dry)
	}
	if len(*asked) != 0 {
		t.Fatalf("dry-run sent: %+v", *asked)
	}
	if _, err := os.Stat(md); err != nil {
		t.Fatalf("dry-run removed file: %v", err)
	}

	// Normal failure preserves draft file.
	noSend(t, errors.New("offline"))
	if _, err := run(t, f, "send", "draft", md); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := os.Stat(md); err != nil {
		t.Fatalf("failure removed file: %v", err)
	}

	// Confirmed send dispatches as file + caption and removes draft file.
	asked = noSend(t, nil)
	if printed, err := run(t, f, "send", "draft", md); err != nil || !strings.Contains(printed, "Sent SENT1") {
		t.Fatalf("send draft: %q (%v)", printed, err)
	}
	if want := (request{Op: "send", Account: "", To: "Maya", File: attach, Caption: "See attached."}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v, want %+v", *asked, want)
	}
	if _, err := os.Stat(md); !os.IsNotExist(err) {
		t.Fatalf("draft file remained after send: %v", err)
	}

	// --keep preserves file on confirmed send, and frontmatter account passes through.
	mdKeep := filepath.Join(dir, "keep.md")
	if err := os.WriteFile(mdKeep, []byte("---\nto: Maya\naccount: +15551234567\n---\nHello again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked = noSend(t, nil)
	if _, err := run(t, f, "send", "draft", mdKeep, "--keep"); err != nil {
		t.Fatal(err)
	}
	if want := (request{Op: "send", Account: "+15551234567", To: "Maya", Text: "Hello again"}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v, want %+v", *asked, want)
	}
	if _, err := os.Stat(mdKeep); err != nil {
		t.Fatalf("--keep removed file: %v", err)
	}

	// Point-of-no-return draft.Sent deletes file so it can never be double-sent.
	mdSent := filepath.Join(dir, "sent.md")
	if err := os.WriteFile(mdSent, []byte("---\nto: Maya\n---\nOnce only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noSend(t, draft.Sent(errors.New("disk full")))
	if _, err := run(t, f, "send", "draft", mdSent); err == nil || !strings.Contains(err.Error(), "sent") {
		t.Fatalf("draft.Sent: %v", err)
	}
	if _, err := os.Stat(mdSent); !os.IsNotExist(err) {
		t.Fatalf("draft.Sent did not delete file: %v", err)
	}

	// Never writes to GHOST_SOURCES.
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("send draft wrote GHOST_SOURCES: %v", err)
	}
}

// A brand-new phone number or JID with no saved chat yet can be drafted,
// edited, listed, and sent; with multiple linked accounts, --account is required.
func TestDraftToUnsavedPhoneNumberAndJID(t *testing.T) {
	f := savedAccount(t)
	asked := noSend(t, nil)
	const newNum = "+655550199"
	const newJID = "655550199@s.whatsapp.net"

	printed, err := run(t, f, "draft", "create", "--to", newNum, "--message", "Hi there", "--json")
	if err != nil {
		t.Fatal(err)
	}
	made := decode[struct {
		draft.Row
		Replaced bool
	}](t, printed)
	if made.ID != "+15551234567/"+newJID || made.Chat != newJID || made.Name != newNum || made.Text != "Hi there" || made.Cloud || made.Replaced {
		t.Fatalf("created %+v", made)
	}
	// Formatting differences normalize to the same JID and replace the draft.
	printed, err = run(t, f, "draft", "create", "--to", "+65 555-0199", "--message", "Hi again", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !decode[struct{ Replaced bool }](t, printed).Replaced {
		t.Fatalf("expected replaced=true: %s", printed)
	}
	// Editing and sending by draft ID dispatches to the JID.
	if _, err := run(t, f, "draft", "edit", "+15551234567/"+newJID, "--message", "Ready to meet?"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "draft", "send", "+15551234567/"+newJID); err != nil {
		t.Fatal(err)
	}
	if want := (request{Op: "send", Account: "+15551234567", To: newJID, Text: "Ready to meet?"}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v", *asked)
	}

	// Malformed JIDs with / or # or empty user are rejected.
	for _, bad := range []string{"a/b@s.whatsapp.net", "a#b@s.whatsapp.net", "@s.whatsapp.net", "Nobody"} {
		if _, err := run(t, f, "draft", "create", "--to", bad, "--message", "x"); err == nil {
			t.Errorf("accepted invalid target %q", bad)
		}
	}

	// With two linked accounts, drafting to an unsaved number requires --account.
	reg, err := accounts.Load(f.storeDir, f.archiveDir)
	if err != nil {
		t.Fatal(err)
	}
	work := reg.Add("15559990000@s.whatsapp.net", "+15559990000")
	work.Folder = "Work"
	fakeSession(t, reg.SessionPath(*work), "15559990000:1@s.whatsapp.net")
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, f, "draft", "create", "--to", newNum, "--message", "which account?"); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Fatalf("expected --account prompt with two linked accounts, got %v", err)
	}
	printed, err = run(t, f, "draft", "create", "--account", "Work", "--to", newJID, "--message", "From work", "--json")
	if err != nil {
		t.Fatal(err)
	}
	workDraft := decode[draft.Row](t, printed)
	if workDraft.ID != "Work/"+newJID || workDraft.Account != "Work" || workDraft.Name != newNum {
		t.Fatalf("work draft %+v", workDraft)
	}
}

func TestDraftWithReplyTo(t *testing.T) {
	f := savedAccount(t)
	asked := noSend(t, nil)

	// Invalid message ID is refused on create.
	if _, err := run(t, f, "draft", "create", "--to", "Maya", "--message", "hi", "--reply-to", "NOPE"); err == nil {
		t.Fatal("accepted unknown reply-to id")
	}

	// Create draft quoting M2.
	printed, err := run(t, f, "draft", "create", "--to", "Maya", "--message", "See you then", "--reply-to", "M2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	made := decode[draft.Row](t, printed)
	if made.ReplyTo != "M2" || made.Rev == "" {
		t.Fatalf("created %+v", made)
	}

	// Show prints Reply to on TTY.
	shown, err := run(t, f, "draft", "show", made.ID)
	if err != nil || !strings.Contains(shown, "Reply to: M2") {
		t.Fatalf("show %q (%v)", shown, err)
	}

	// Edit only --reply-to updates revision and preserves text.
	printed, err = run(t, f, "draft", "edit", made.ID, "--rev", made.Rev, "--reply-to", "M3", "--json")
	if err != nil {
		t.Fatal(err)
	}
	edited := decode[draft.Row](t, printed)
	if edited.ReplyTo != "M3" || edited.Text != "See you then" || edited.Rev == made.Rev {
		t.Fatalf("edited %+v (prev rev %s)", edited, made.Rev)
	}

	// Send forwards ReplyTo to sendDraft.
	if _, err := run(t, f, "draft", "send", edited.ID, "--rev", edited.Rev); err != nil {
		t.Fatal(err)
	}
	if want := (request{Op: "send", Account: "+15551234567", To: maya, Text: "See you then", ReplyTo: "M3"}); len(*asked) != 1 || (*asked)[0] != want {
		t.Fatalf("asked %+v, want %+v", *asked, want)
	}

	// Edit with --reply-to "" clears the quote.
	printed, err = run(t, f, "draft", "create", "--to", "Maya", "--message", "Again", "--reply-to", "M1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	d2 := decode[draft.Row](t, printed)
	printed, err = run(t, f, "draft", "edit", d2.ID, "--rev", d2.Rev, "--reply-to", "", "--json")
	if err != nil {
		t.Fatal(err)
	}
	cleared := decode[draft.Row](t, printed)
	if cleared.ReplyTo != "" || cleared.Rev == d2.Rev {
		t.Fatalf("cleared %+v", cleared)
	}

	// Markdown draft with reply_to frontmatter validates on --dry-run and sends with ReplyTo.
	md := filepath.Join(t.TempDir(), "reply.md")
	if err := os.WriteFile(md, []byte("---\nto: Maya\nreply_to: M2\n---\n\nGot it\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dry, err := run(t, f, "send", "draft", md, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if d := decode[draft.DryRunResult](t, dry); d.ReplyTo != "M2" {
		t.Fatalf("dry run %+v", d)
	}
	if _, err := run(t, f, "send", "draft", md); err != nil {
		t.Fatal(err)
	}
	if want := (request{Op: "send", To: "Maya", Text: "Got it", ReplyTo: "M2"}); len(*asked) != 2 || (*asked)[1] != want {
		t.Fatalf("markdown asked %+v, want %+v", *asked, want)
	}
}
