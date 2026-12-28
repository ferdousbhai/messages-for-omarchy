package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func TestQuotedReplySendDraftAndVerifyExport(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	w.events <- text(samACI, t0+1, "Can we move to Thursday?")
	e.link(w)

	hers := fmt.Sprintf("%d-2", t0+1)
	// Invalid message ID is refused on send and draft create.
	if _, err := e.run("send", "text", "--to", "Sam Okafor", "--message", "hi", "--reply-to", "99999-2"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("unknown reply-to on send: %v", err)
	}
	if _, err := e.run("draft", "create", "--to", "Sam Okafor", "--message", "hi", "--reply-to", "99999-2"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("unknown reply-to on draft create: %v", err)
	}

	// Send text with --reply-to sends Signal quote, records backuppb.Quote, and surfaces quote in `messages --json`.
	var sentData map[string]any
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "Thursday works", "--reply-to", hers, "--json"), &sentData)
	if sentData["reply_to"] != hers {
		t.Fatalf("sent result = %#v", sentData)
	}
	sentID := sentData["id"].(string)

	var msgs []map[string]any
	data(t, e.ok("messages", "--chat", "Sam Okafor", "--json"), &msgs)
	var gotQuote map[string]any
	for _, m := range msgs {
		if m["id"] == sentID {
			gotQuote, _ = m["quote"].(map[string]any)
		}
	}
	if gotQuote == nil || gotQuote["id"] != hers || gotQuote["from"] != "Sam Okafor" || gotQuote["text"] != "Can we move to Thursday?" {
		t.Fatalf("quote = %#v", gotQuote)
	}

	// Draft with --reply-to edits, clears, re-applies, and sends with Quote.
	var created map[string]any
	data(t, e.ok("draft", "create", "--to", "Sam Okafor", "--message", "One more thing", "--reply-to", hers, "--json"), &created)
	if created["reply_to"] != hers {
		t.Fatalf("created draft = %#v", created)
	}
	draftID, rev := created["id"].(string), created["rev"].(string)
	var edited map[string]any
	data(t, e.ok("draft", "edit", draftID, "--rev", rev, "--reply-to", sentID, "--json"), &edited)
	if edited["reply_to"] != sentID {
		t.Fatalf("edited draft = %#v", edited)
	}
	var draftSent map[string]any
	data(t, e.ok("draft", "send", draftID, "--rev", edited["rev"].(string), "--json"), &draftSent)
	if draftSent["reply_to"] != sentID {
		t.Fatalf("draft send = %#v", draftSent)
	}

	// Markdown draft with reply_to frontmatter works for --dry-run and send.
	md := filepath.Join(t.TempDir(), "sam.md")
	if err := os.WriteFile(md, []byte(fmt.Sprintf("---\nto: Sam Okafor\nreply_to: %s\n---\nConfirmed\n", hers)), 0o600); err != nil {
		t.Fatal(err)
	}
	var dry map[string]any
	data(t, e.ok("send", "draft", md, "--dry-run", "--json"), &dry)
	if dry["reply_to"] != hers {
		t.Fatalf("dry-run = %#v", dry)
	}
	var mdSent map[string]any
	data(t, e.ok("send", "draft", md, "--json"), &mdSent)
	if mdSent["reply_to"] != hers {
		t.Fatalf("md send = %#v", mdSent)
	}

	wantQuoted := []string{
		fmt.Sprintf("%s|%s|%d|Can we move to Thursday?", samACI, samACI, t0+1),
		fmt.Sprintf("%s|%s|%s|Thursday works", samACI, adaACI, sentID[:len(sentID)-2]),
		fmt.Sprintf("%s|%s|%d|Can we move to Thursday?", samACI, samACI, t0+1),
	}
	if !slices.Equal(w.quoted, wantQuoted) {
		t.Fatalf("quoted sends:\n%v\nwant:\n%v", w.quoted, wantQuoted)
	}

	// send text --message-escapes expands \n, \r and \t consistently with wacli and edit.
	var escapedData map[string]any
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", `Line 1\nLine 2\t3`, "--message-escapes", "--json"), &escapedData)
	escapedID := escapedData["id"].(string)
	var allMsgs []map[string]any
	data(t, e.ok("messages", "--chat", "Sam Okafor", "--json"), &allMsgs)
	var escapedText string
	for _, m := range allMsgs {
		if m["id"] == escapedID {
			escapedText, _ = m["text"].(string)
		}
	}
	if escapedText != "Line 1\nLine 2\t3" {
		t.Fatalf("escaped text = %q, want %q", escapedText, "Line 1\nLine 2\t3")
	}

	// Verify the resulting main.jsonl still passes libsignal's TakeoutExport validator!
	var doc map[string]any
	data(t, e.ok("doctor", "--verify", "--json"), &doc)
	accts := doc["accounts"].([]any)
	if accts[0].(map[string]any)["valid_export"] != true {
		t.Fatalf("doctor --verify failed: %#v", doc)
	}
}
