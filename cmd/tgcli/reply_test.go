package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

func TestQuotedReplySendDraftAndMessagesQuote(t *testing.T) {
	e := newEnv(t)
	w := ada()
	now := time.Now().Truncate(time.Second)
	theirs := tg.Message{ID: 42, Peer: samPeer, From: samPeer, Date: now.Add(-30 * time.Minute), Text: "Can we move to Thursday?"}
	service := tg.Message{ID: 43, Peer: samPeer, From: samPeer, Date: now.Add(-20 * time.Minute), Action: &tg.Action{Kind: "pin_message"}}
	w.mu.Lock()
	w.history[samPeer] = []tg.Message{theirs, service}
	w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[samPeer], TopMessage: 43, Last: &service})
	w.mu.Unlock()
	e.link(w)

	// Invalid or non-message targets are refused on send and draft create.
	if _, _, err := e.run("send", "text", "--to", "Sam Lee", "--message", "hi", "--reply-to", "9999"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("unknown reply-to on send: %v", err)
	}
	if _, _, err := e.run("send", "text", "--to", "Sam Lee", "--message", "hi", "--reply-to", "43"); err == nil {
		t.Fatal("service message accepted as reply-to")
	}
	if _, _, err := e.run("draft", "create", "--to", "Sam Lee", "--message", "hi", "--reply-to", "9999"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("unknown reply-to on draft create: %v", err)
	}

	// Send text with --reply-to saves reply_to_message_id and surfaces quote in `messages --json`.
	sent := e.data("send", "text", "--to", "Sam Lee", "--message", "Thursday works", "--reply-to", "42").(map[string]any)
	if sent["reply_to"] != "42" {
		t.Fatalf("sent result = %v", sent)
	}
	if body := e.result("+15550100", "Sam Lee"); !strings.Contains(body, `"reply_to_message_id": 42`) {
		t.Fatalf("result.json missing reply_to_message_id:\n%s", body)
	}
	sentID := strconv.Itoa(int(sent["id"].(float64)))
	var gotQuote map[string]any
	for _, raw := range e.data("messages", "--chat", "Sam Lee").([]any) {
		if m := raw.(map[string]any); m["id"] == sentID {
			gotQuote, _ = m["quote"].(map[string]any)
		}
	}
	if gotQuote == nil || gotQuote["id"] != "42" || gotQuote["from"] != "Sam Lee" || gotQuote["text"] != "Can we move to Thursday?" {
		t.Fatalf("quote = %#v", gotQuote)
	}

	// Cloud draft with --reply-to syncs reply_to to Telegram, edits it, and sends as quoted reply.
	created := e.data("draft", "create", "--to", "Sam Lee", "--message", "One more thing", "--reply-to", "42").(map[string]any)
	if created["reply_to"] != "42" || created["cloud"] != true {
		t.Fatalf("created draft = %#v", created)
	}
	if w.draftReplies[samPeer] != 42 {
		t.Fatalf("telegram cloud draft reply_to = %d, want 42", w.draftReplies[samPeer])
	}
	draftID := created["id"].(string)
	rev := created["rev"].(string)
	edited := e.data("draft", "edit", draftID, "--rev", rev, "--reply-to", sentID).(map[string]any)
	if edited["reply_to"] != sentID || w.draftReplies[samPeer] != int(sent["id"].(float64)) {
		t.Fatalf("edited draft = %#v (cloud reply=%d)", edited, w.draftReplies[samPeer])
	}
	draftSent := e.data("draft", "send", draftID, "--rev", edited["rev"].(string)).(map[string]any)
	if draftSent["reply_to"] != sentID {
		t.Fatalf("draft send result = %#v", draftSent)
	}

	// Markdown draft with reply_to frontmatter works for --dry-run and send.
	md := filepath.Join(t.TempDir(), "sam.md")
	if err := os.WriteFile(md, []byte("---\nto: Sam Lee\nreply_to: 42\n---\nConfirmed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dry := e.data("send", "draft", md, "--dry-run").(map[string]any)
	if dry["reply_to"] != "42" {
		t.Fatalf("dry-run = %#v", dry)
	}
	mdSent := e.data("send", "draft", md).(map[string]any)
	if mdSent["reply_to"] != "42" {
		t.Fatalf("md send = %#v", mdSent)
	}

	// send text --message-escapes expands \n, \r and \t consistently with wacli and edit.
	escaped := e.data("send", "text", "--to", "Sam Lee", "--message", `Line 1\nLine 2\t3`, "--message-escapes").(map[string]any)
	escapedID := strconv.Itoa(int(escaped["id"].(float64)))
	var escapedText string
	for _, raw := range e.data("messages", "--chat", "Sam Lee").([]any) {
		if m := raw.(map[string]any); m["id"] == escapedID {
			escapedText, _ = m["text"].(string)
		}
	}
	if escapedText != "Line 1\nLine 2\t3" {
		t.Fatalf("escaped text = %q, want %q", escapedText, "Line 1\nLine 2\t3")
	}
}
