package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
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
	if _, err := e.run("draft", "create", "--to", "+655550199", "--message", "x"); out.ExitCode(err) != out.ExitNotFound || !strings.Contains(err.Error(), "disappearing-messages timer") {
		t.Fatalf("expected clear Signal phone-number explanation, got %v", err)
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

// A message that went out and could not be saved is not a draft again:
// sent a second time it would arrive twice, and the failure says it went.
func TestDraftNamesTheAccountThatIsNotThere(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	_, err := e.run("draft", "create", "--account", "nope", "--to", "+15550199", "--message", "Hi")
	if d := out.Describe(err); err == nil || d.Code != "not_found" || d.Hint == "" || !strings.Contains(err.Error(), `no account "nope"; the accounts are +15550100`) {
		t.Fatalf("answered %v", err)
	}
}

func TestDraftSentButNotSavedIsNotADraftAgain(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")
	e.ok("draft", "create", "--to", "Sam Okafor", "--message", "See you there")
	// The message goes out, and saving it fails.
	save := recordSent
	recordSent = func(*account, sig.Chat, sig.Outgoing, sig.Sent) error { return errors.New("no space left on device") }
	t.Cleanup(func() { recordSent = save })

	_, err := e.run("draft", "send", "+15550100/1")
	if d := out.Describe(err); err == nil || d.Code != "sent" || !strings.HasPrefix(err.Error(), "sent, and no longer a draft: sent at ") {
		t.Fatalf("answered %v", err)
	}
	if len(w.sent) != 1 {
		t.Fatalf("sent to Signal: %v", w.sent)
	}
	recordSent = save
	if got := e.ok("draft", "list", "--count"); got != "0\n" {
		t.Fatalf("what was sent is a draft again: %q", got)
	}
	if _, err := e.run("draft", "send", "+15550100/1"); out.ExitCode(err) != out.ExitNotFound || len(w.sent) != 1 {
		t.Fatalf("a second send: %v, sent %v", err, w.sent)
	}
}

func TestSendMarkdownDraftAndMirrorPath(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")

	// chats --json exposes mirror_path pointing to the key-free _chat.txt alongside path = main.jsonl.
	var chats []chatRow
	data(t, e.ok("chats", "--json"), &chats)
	wantMirror := filepath.Join(e.dir(), "+15550100", "chats", "Sam Okafor", "_chat.txt")
	if len(chats) != 1 || chats[0].Path != filepath.Join(e.dir(), "+15550100", "main.jsonl") || chats[0].MirrorPath != wantMirror {
		t.Fatalf("chats: %+v", chats)
	}
	if raw, err := os.ReadFile(wantMirror); err != nil || !strings.Contains(string(raw), "Sam Okafor: Tide's at six") {
		t.Fatalf("mirror %s: %v\n%s", wantMirror, err, raw)
	}

	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)
	draftDir := filepath.Join(e.base, "Drafts")
	if err := os.MkdirAll(draftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	attach := filepath.Join(draftDir, "chart.pdf")
	if err := os.WriteFile(attach, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(draftDir, "sam.md")
	if err := os.WriteFile(md, []byte("---\nto: Sam Okafor\nfile: ./chart.pdf\n---\n\nSee the chart\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run validates recipient without sending or deleting.
	var dry draft.DryRunResult
	data(t, e.ok("send", "draft", md, "--dry-run", "--json"), &dry)
	if !dry.DryRun || dry.Account != "+15550100" || dry.Chat != "1" || dry.Name != "Sam Okafor" || dry.File != attach || dry.Text != "See the chart" {
		t.Fatalf("dry-run: %+v", dry)
	}
	if len(w.sent) != 0 {
		t.Fatalf("dry-run sent: %v", w.sent)
	}
	if _, err := os.Stat(md); err != nil {
		t.Fatalf("dry-run removed file: %v", err)
	}

	// Disappearing-timer send guard refuses send to unseen contact and preserves draft file.
	mdGuarded := filepath.Join(draftDir, "guarded.md")
	if err := os.WriteFile(mdGuarded, []byte("---\nto: "+boACI+"\n---\nHello Bo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run("send", "draft", mdGuarded); err == nil || !strings.Contains(err.Error(), "disappearing messages") {
		t.Fatalf("expected timer guard refusal, got %v", err)
	}
	if _, err := os.Stat(mdGuarded); err != nil {
		t.Fatalf("refused send removed draft file: %v", err)
	}

	// Confirmed send dispatches through doSend, deletes draft file, and updates the mirror.
	e.ok("send", "draft", md)
	if got := strings.Join(w.sent, "\n"); got != samACI+"|See the chart|chart.pdf|0" {
		t.Fatalf("sent to Signal: %s", got)
	}
	if _, err := os.Stat(md); !os.IsNotExist(err) {
		t.Fatalf("draft file remained after send: %v", err)
	}
	if raw, err := os.ReadFile(wantMirror); err != nil || !strings.Contains(string(raw), "You: See the chart") {
		t.Fatalf("mirror after send: %v\n%s", err, raw)
	}

	// --keep keeps the draft file.
	mdKeep := filepath.Join(draftDir, "keep.md")
	if err := os.WriteFile(mdKeep, []byte("---\nto: 1\n---\nOn my way\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ok("send", "draft", mdKeep, "--keep")
	if _, err := os.Stat(mdKeep); err != nil {
		t.Fatalf("--keep removed file: %v", err)
	}

	// Point-of-no-return draft.Sent deletes the file and returns code "sent".
	mdSent := filepath.Join(draftDir, "sent.md")
	if err := os.WriteFile(mdSent, []byte("---\nto: Sam Okafor\n---\nOnce only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	save := recordSent
	recordSent = func(*account, sig.Chat, sig.Outgoing, sig.Sent) error { return errors.New("no space left on device") }
	t.Cleanup(func() { recordSent = save })
	_, err := e.run("send", "draft", mdSent)
	if d := out.Describe(err); err == nil || d.Code != "sent" {
		t.Fatalf("draft.Sent error = %v", err)
	}
	if _, serr := os.Stat(mdSent); !os.IsNotExist(serr) {
		t.Fatalf("draft.Sent did not delete file: %v", serr)
	}

	// Never writes to GHOST_SOURCES.
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("send draft wrote GHOST_SOURCES: %v", err)
	}
}
