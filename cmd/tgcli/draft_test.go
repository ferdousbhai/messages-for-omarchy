package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
)

func (w *world) draftOf(p tg.PeerID) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drafts[p]
}

// phone is another device of the account writing a chat's draft, or with ""
// taking it away: Telegram has it so, and says so to the devices connected.
func (w *world) phone(p tg.PeerID, text string, at time.Time) {
	w.mu.Lock()
	if text == "" {
		delete(w.drafts, p)
	} else {
		w.drafts[p] = text
	}
	w.mu.Unlock()
	w.events <- tg.DraftChanged{Peer: p, Text: text, Date: at}
}

func (w *world) sentTo(p tg.PeerID) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, m := range w.history[p] {
		if m.Out {
			out = append(out, m.Text)
		}
	}
	return out
}

// A draft of text is the chat's draft on Telegram: written, changed, taken
// away and sent there as here. Nothing is sent before `draft send`.
func TestDraftIsTelegramsOwn(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(noorPeer, noorPeer, 6, "two")
	e.link(w)
	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)

	made := e.data("draft", "create", "--to", "Sam Lee", "--message", "Lunch at one?").(map[string]any)
	if made["id"] != "+15550100/user102" || made["chat"] != "user102" || made["name"] != "Sam Lee" || made["cloud"] != true || made["replaced"] != false {
		t.Fatalf("created %v", made)
	}
	if got := w.draftOf(samPeer); got != "Lunch at one?" {
		t.Fatalf("Telegram's draft is %q", got)
	}
	out := e.ok("draft", "create", "--to", "user102", "--message", "Lunch at two?")
	if !strings.Contains(out, "It replaced the draft the chat had.") || !strings.Contains(out, "on Telegram too") {
		t.Fatalf("printed %q", out)
	}
	e.ok("draft", "edit", "+15550100/user102", "--message", "Lunch at three?")
	if got := w.draftOf(samPeer); got != "Lunch at three?" {
		t.Fatalf("Telegram's draft after the edit is %q", got)
	}
	if _, _, err := e.run("draft", "create", "--to", "Pat Okafor", "--message", "x"); err == nil {
		t.Fatal("a draft for a chat that is not saved")
	}

	rows := e.data("draft", "list").([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["text"] != "Lunch at three?" {
		t.Fatalf("listed %v", rows)
	}
	if out := e.ok("draft", "show", "user102"); !strings.Contains(out, "Draft for Sam Lee") || !strings.Contains(out, "Lunch at three?") {
		t.Fatalf("shown %q", out)
	}
	raw, _ := os.ReadFile(src)
	if got := string(raw); strings.Count(got, "\n") != 2 || !strings.Contains(got, `"app":"tgcli","id":"+15550100/user102","how":"listed","title":"Sam Lee"`) || !strings.Contains(got, `"how":"read"`) {
		t.Fatalf("sources:\n%s", got)
	}
	if sent := w.sentTo(samPeer); len(sent) != 0 {
		t.Fatalf("a draft was sent: %v", sent)
	}

	// Sent as `send text` sends, and gone from Telegram and from here.
	sent := e.data("draft", "send", "+15550100/user102").(map[string]any)
	if sent["thread"] != "user102" || sent["chat"] != "Sam Lee" || sent["warning"] != nil {
		t.Fatalf("answered %v", sent)
	}
	if got := w.sentTo(samPeer); !slices.Equal(got, []string{"Lunch at three?"}) {
		t.Fatalf("sent %v", got)
	}
	if got := w.draftOf(samPeer); got != "" {
		t.Fatalf("Telegram still has the draft %q", got)
	}
	if !strings.Contains(e.result("+15550100", "Sam Lee"), `"text": "Lunch at three?"`) {
		t.Error("what was sent is not in the folder")
	}
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("drafts left: %v", rows)
	}

	// Deleted: taken away on Telegram too.
	e.ok("draft", "create", "--to", "Noor Haddad", "--message", "never mind")
	e.ok("draft", "delete", "user103")
	if got := w.draftOf(noorPeer); got != "" {
		t.Fatalf("Telegram still has the deleted draft %q", got)
	}
	if got := w.sentTo(noorPeer); len(got) != 0 {
		t.Fatalf("a deleted draft was sent: %v", got)
	}

	// Telegram refusing the draft leaves none here either.
	w.noDrafts = errors.New("PEER_ID_INVALID")
	if _, _, err := e.run("draft", "create", "--to", "Sam Lee", "--message", "x"); err == nil {
		t.Fatal("a draft Telegram refused was saved")
	}
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("a refused draft is listed: %v", rows)
	}
}

// A draft with a file is on this computer alone: Telegram is asked nothing
// for it, except to take away the draft of text it replaces.
// An edit by revision changes the draft only while it is the one read: one
// written after the edit read it (as tgcli connects to save it) stays, here
// and on Telegram. A draft Telegram refuses is not kept here either: the
// one it would have replaced is put back.
func TestDraftEditByRevisionIsOfTheDraftRead(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	made := e.data("draft", "create", "--to", "Sam Lee", "--message", "Lunch at one?").(map[string]any)
	drafts := tgarchiver.OpenDrafts(filepath.Join(e.dir, "+15550100"))
	noon := draft.Draft{Chat: "user102", Name: "Sam Lee", Text: "Lunch at noon?", At: time.Now().UnixMilli(), Cloud: true}
	e.tg.mu.Lock()
	e.tg.connecting = func() {
		if _, err := drafts.Set(noon); err != nil {
			t.Error(err)
		}
	}
	e.tg.mu.Unlock()
	_, _, err := e.run("draft", "edit", "+15550100/user102", "--rev", made["rev"].(string), "--message", "Lunch at two?")
	if out.Describe(err).Code != "changed" {
		t.Fatalf("an edit over a draft written meanwhile: %v", err)
	}
	if d, _, _ := drafts.Get("user102"); d.Text != "Lunch at noon?" {
		t.Fatalf("the draft written meanwhile became %+v", d)
	}
	if got := w.draftOf(samPeer); got != "Lunch at one?" {
		t.Fatalf("Telegram's draft is %q", got)
	}

	shown := e.data("draft", "show", "user102").(map[string]any)
	w.mu.Lock()
	w.noDrafts = errors.New("FLOOD_WAIT_X")
	w.mu.Unlock()
	if _, _, err := e.run("draft", "edit", "+15550100/user102", "--rev", shown["rev"].(string), "--message", "Lunch at two?"); err == nil {
		t.Fatal("an edit Telegram refused succeeded")
	}
	if d, _, _ := drafts.Get("user102"); d.Text != "Lunch at noon?" {
		t.Fatalf("after Telegram refused the edit, the draft is %+v", d)
	}
}

func TestDraftWithAFileStaysHere(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	file := filepath.Join(e.base, "tides.txt")
	os.WriteFile(file, []byte("high at six"), 0o600)

	made := e.data("draft", "create", "--to", "Sam Lee", "--file", file, "--caption", "the table").(map[string]any)
	if made["cloud"] != false || made["file"] != file || made["text"] != "the table" {
		t.Fatalf("created %v", made)
	}
	if len(w.drafted) != 0 {
		t.Fatalf("Telegram was asked: %v", w.drafted)
	}
	// Text in its place is Telegram's; a file again takes that away there.
	e.ok("draft", "create", "--to", "Sam Lee", "--message", "words")
	e.ok("draft", "create", "--to", "Sam Lee", "--file", file)
	if got := strings.Join(w.drafted, "; "); got != `user:102="words"; user:102=""` {
		t.Fatalf("Telegram was asked %s", got)
	}
	e.ok("draft", "edit", "user102", "--caption", "the table")
	e.ok("draft", "send", "user102")
	got := e.result("+15550100", "Sam Lee")
	if !strings.Contains(got, `"file": "files/tides.txt"`) || !strings.Contains(got, `"text": "the table"`) {
		t.Errorf("result.json:\n%s", got)
	}
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("drafts left: %v", rows)
	}
}

// What another device drafts shows here: with the chat list when a sync
// starts, and as it happens while one runs; and a draft that went there
// (sent, or dropped) goes here.
func TestDraftsOfOtherDevicesAreFollowed(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(noorPeer, noorPeer, 6, "two")
	e.link(w)

	texts := func() map[string]string {
		got := map[string]string{}
		for _, r := range e.data("draft", "list").([]any) {
			row := r.(map[string]any)
			if row["cloud"] != true {
				t.Fatalf("a draft of Telegram's is not said to be: %v", row)
			}
			got[row["chat"].(string)] = row["text"].(string)
		}
		return got
	}
	w.mu.Lock()
	w.drafts[samPeer] = "typed on the phone"
	w.mu.Unlock()
	e.ok("sync", "--idle-exit", "30ms")
	if got := texts(); len(got) != 1 || got["user102"] != "typed on the phone" {
		t.Fatalf("after a sync: %v", got)
	}
	// Sent from the phone while nothing ran.
	w.mu.Lock()
	delete(w.drafts, samPeer)
	w.mu.Unlock()
	e.ok("sync", "--idle-exit", "30ms")
	if got := texts(); len(got) != 0 {
		t.Fatalf("a draft that went on the phone is still here: %v", got)
	}

	ctx, stop := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	defer func() { stop(); <-done }()
	wait := func(want func(map[string]string) bool) {
		t.Helper()
		var got map[string]string
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if got = texts(); want(got) {
				return
			}
		}
		t.Fatalf("the drafts never were so: %v\n%s", got, e.err.take())
	}
	w.phone(noorPeer, "see you there", time.Now())
	wait(func(got map[string]string) bool { return got["user103"] == "see you there" })
	e.following()
	// A draft written here goes through the running sync (the command with
	// its own Ctrl+C from here on).
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	e.ok("draft", "create", "--to", "Sam Lee", "--message", "from the computer")
	if got := w.draftOf(samPeer); got != "from the computer" {
		t.Fatalf("Telegram's draft is %q", got)
	}
	w.phone(noorPeer, "", time.Time{})
	wait(func(got map[string]string) bool { return len(got) == 1 && got["user102"] == "from the computer" })
	// A chat that is not saved has no draft here.
	w.phone(patPeer, "to a stranger", time.Now())
	w.phone(samPeer, "changed on the phone", time.Now().Add(time.Second))
	wait(func(got map[string]string) bool { return len(got) == 1 && got["user102"] == "changed on the phone" })
}

// The account's file is only as new as the last sync. A draft the phone
// rewrote since is not sent as it was: nothing goes out, the phone's draft
// stays on Telegram and is the draft here, to be read and then sent. One
// that went on the phone (sent there, or deleted) is not sent at all.
func TestDraftSendGoesByWhatTelegramHasNow(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(noorPeer, noorPeer, 6, "two")
	e.link(w)
	e.ok("draft", "create", "--to", "Sam Lee", "--message", "Lunch at one?")
	e.ok("draft", "create", "--to", "Noor Haddad", "--message", "See you there")

	// No sync runs: the phone's change is not in the file.
	w.mu.Lock()
	w.drafts[samPeer] = "Sorry, have to cancel"
	delete(w.drafts, noorPeer)
	w.mu.Unlock()

	_, _, err := e.run("draft", "send", "+15550100/user102")
	if err == nil || !strings.Contains(err.Error(), "still a draft") || !strings.Contains(err.Error(), "changed on another device") {
		t.Fatalf("a draft the phone rewrote: %v", err)
	}
	if got := w.sentTo(samPeer); len(got) != 0 {
		t.Fatalf("the draft as it was went out: %v", got)
	}
	if got := w.draftOf(samPeer); got != "Sorry, have to cancel" {
		t.Fatalf("the phone's draft is %q on Telegram", got)
	}
	shown := e.data("draft", "show", "+15550100/user102").(map[string]any)
	if shown["text"] != "Sorry, have to cancel" || shown["cloud"] != true {
		t.Fatalf("the draft here is %v", shown)
	}
	// Read, it is sent as it is now.
	e.ok("draft", "send", "+15550100/user102")
	if got := w.sentTo(samPeer); !slices.Equal(got, []string{"Sorry, have to cancel"}) {
		t.Fatalf("sent %v", got)
	}

	_, _, err = e.run("draft", "send", "+15550100/user103")
	if out.ExitCode(err) != out.ExitNotFound || !strings.Contains(err.Error(), "no longer a draft") {
		t.Fatalf("a draft that went on the phone: %v", err)
	}
	if got := w.sentTo(noorPeer); len(got) != 0 {
		t.Fatalf("a draft that went on the phone was sent: %v", got)
	}
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("drafts left: %v", rows)
	}

	// Telegram not answering what the draft is now sends nothing either,
	// and the draft stays.
	e.ok("draft", "create", "--to", "Noor Haddad", "--message", "Tomorrow, then")
	w.noDrafts = errors.New("TIMEOUT")
	if _, _, err := e.run("draft", "send", "+15550100/user103"); err == nil || !strings.Contains(err.Error(), "still a draft") {
		t.Fatalf("with no answer about the draft: %v", err)
	}
	if got, rows := w.sentTo(noorPeer), e.data("draft", "list").([]any); len(got) != 0 || len(rows) != 1 {
		t.Fatalf("sent %v, drafts %v", got, rows)
	}
}

// The same through a running sync: what its answer says of the draft
// reaches the command, which does not put the draft back.
func TestDraftSendThroughTheSyncSaysTheDraftWent(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	w.say(noorPeer, noorPeer, 6, "two")
	e.link(w)
	e.ok("draft", "create", "--to", "Noor Haddad", "--message", "See you there")

	ctx, stop := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	defer func() { stop(); <-done }()
	// The sync follows once it writes down what the phone drafts.
	w.phone(samPeer, "typed on the phone", time.Now())
	for deadline := time.Now().Add(10 * time.Second); len(e.data("draft", "list").([]any)) != 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the sync never followed\n%s", e.err.take())
		}
	}
	e.following()
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	// Telegram has none any more, and has not said so to the sync: its chat
	// list, which says each chat's draft, is not read until the send is done
	// (a read after this would tell the sync, which then has none to send;
	// one from before it, taken in after the send, would put it back).
	release := w.holdList()
	defer release()
	w.mu.Lock()
	delete(w.drafts, noorPeer)
	w.mu.Unlock()
	_, _, err := e.run("draft", "send", "+15550100/user103")
	if out.ExitCode(err) != out.ExitNotFound || !strings.Contains(err.Error(), "no longer a draft") {
		t.Fatalf("answered %v", err)
	}
	// Only the phone's draft for the other chat is left.
	if got, rows := w.sentTo(noorPeer), e.data("draft", "list").([]any); len(got) != 0 || len(rows) != 1 || rows[0].(map[string]any)["chat"] != "user102" {
		t.Fatalf("sent %v, drafts %v", got, rows)
	}
}

// A message that went out and could not be saved is not a draft again:
// sent a second time it would arrive twice. The failure says it was sent,
// and Telegram's draft is taken away as after any send.
func TestDraftSentButNotSavedIsNotADraftAgain(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	e.ok("draft", "create", "--to", "Sam Lee", "--message", "Lunch at one?")
	// The chat's folder cannot be written to.
	folder := filepath.Join(e.dir, "+15550100", "Sam Lee")
	for path, mode := range map[string]os.FileMode{folder: 0o500, filepath.Join(folder, "result.json"): 0o400} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })

	_, stderr, err := e.run("draft", "send", "+15550100/user102", "--json")
	if d := out.Describe(err); err == nil || d.Code != "sent" || !strings.HasPrefix(err.Error(), "sent, and no longer a draft: sent as message ") {
		t.Fatalf("answered %v\n%s", err, stderr)
	}
	if got := w.sentTo(samPeer); !slices.Equal(got, []string{"Lunch at one?"}) {
		t.Fatalf("sent %v", got)
	}
	if got := w.draftOf(samPeer); got != "" {
		t.Fatalf("Telegram still has the draft %q", got)
	}
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("what was sent is a draft again: %v", rows)
	}
	if _, _, err := e.run("draft", "send", "+15550100/user102"); out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("a second send: %v", err)
	}
	if got := w.sentTo(samPeer); len(got) != 1 {
		t.Fatalf("delivered twice: %v", got)
	}
}

func TestSendMarkdownDraft(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)
	src := filepath.Join(e.base, "sources.jsonl")
	t.Setenv(sources.Env, src)

	draftDir := filepath.Join(e.base, "Drafts")
	if err := os.MkdirAll(draftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(draftDir, "sam.md")
	if err := os.WriteFile(md, []byte("---\nto: Sam Lee\n---\n\nAre you free at 3pm?\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run validates recipient without sending or deleting.
	dry := e.data("send", "draft", md, "--dry-run").(map[string]any)
	if dry["dry_run"] != true || dry["account"] != "+15550100" || dry["chat"] != "user102" || dry["name"] != "Sam Lee" || dry["text"] != "Are you free at 3pm?" {
		t.Fatalf("dry-run %v", dry)
	}
	if len(w.sentTo(samPeer)) != 0 {
		t.Fatalf("dry-run sent: %v", w.sentTo(samPeer))
	}
	if _, err := os.Stat(md); err != nil {
		t.Fatalf("dry-run removed file: %v", err)
	}

	// Confirmed send dispatches through doSend and removes the file.
	sent := e.data("send", "draft", md).(map[string]any)
	if sent["thread"] != "user102" || sent["draft_removed"] != true {
		t.Fatalf("send draft %v", sent)
	}
	if got := w.sentTo(samPeer); !slices.Equal(got, []string{"Are you free at 3pm?"}) {
		t.Fatalf("sent %v", got)
	}
	if _, err := os.Stat(md); !os.IsNotExist(err) {
		t.Fatalf("draft file remained after send: %v", err)
	}

	// --keep preserves file and file+caption works.
	attach := filepath.Join(draftDir, "tides.txt")
	if err := os.WriteFile(attach, []byte("high at six"), 0o600); err != nil {
		t.Fatal(err)
	}
	mdFile := filepath.Join(draftDir, "file.md")
	if err := os.WriteFile(mdFile, []byte("---\nto: Sam Lee\nfile: ./tides.txt\n---\n\nThe table\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ok("send", "draft", mdFile, "--keep")
	if _, err := os.Stat(mdFile); err != nil {
		t.Fatalf("--keep removed file: %v", err)
	}
	if got := e.result("+15550100", "Sam Lee"); !strings.Contains(got, `"file": "files/tides.txt"`) || !strings.Contains(got, `"text": "The table"`) {
		t.Errorf("result.json:\n%s", got)
	}

	// Normal failure (unknown recipient) leaves draft untouched.
	mdBad := filepath.Join(draftDir, "bad.md")
	if err := os.WriteFile(mdBad, []byte("---\nto: Nobody Unknown\n---\nhi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("send", "draft", mdBad); err == nil {
		t.Fatal("expected error for unknown recipient")
	}
	if _, err := os.Stat(mdBad); err != nil {
		t.Fatalf("failure removed file: %v", err)
	}

	// Point-of-no-return (sent on wire, local save fails) removes draft file with code "sent".
	mdSent := filepath.Join(draftDir, "sent.md")
	if err := os.WriteFile(mdSent, []byte("---\nto: Sam Lee\n---\nDo not double send\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(e.dir, "+15550100", "Sam Lee")
	for path, mode := range map[string]os.FileMode{folder: 0o500, filepath.Join(folder, "result.json"): 0o400} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	_, _, err := e.run("send", "draft", mdSent, "--json")
	if err == nil || out.Describe(err).Code != "sent" {
		t.Fatalf("point-of-no-return error: %v", err)
	}
	if _, serr := os.Stat(mdSent); !os.IsNotExist(serr) {
		t.Fatalf("draft.Sent did not delete file: %v", serr)
	}

	// Never writes to GHOST_SOURCES.
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("send draft wrote GHOST_SOURCES: %v", err)
	}
}

// An unsaved @username or +phone target creates a local-only draft offline
// (without touching Telegram's SaveDraft) and resolves on `draft send`.
func TestDraftToUnsavedUsernameAndPhone(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.mu.Lock()
	pat := w.peers[patPeer]
	pat.Username = "patokafor"
	pat.Phone = "655550199"
	w.peers[patPeer] = pat
	w.mu.Unlock()
	w.say(samPeer, samPeer, 5, "one")
	e.link(w)

	// Unsaved @username stays local-only and offline.
	made := e.data("draft", "create", "--to", "@patokafor", "--message", "Hi Pat").(map[string]any)
	if made["id"] != "+15550100/@patokafor" || made["chat"] != "@patokafor" || made["name"] != "@patokafor" || made["cloud"] != false {
		t.Fatalf("created @username draft %v", made)
	}
	if len(w.drafted) != 0 {
		t.Fatalf("Telegram SaveDraft was called for unsaved target: %v", w.drafted)
	}
	// Editing and deleting stay local-only too.
	e.ok("draft", "edit", "+15550100/@patokafor", "--message", "Hello Pat")
	if len(w.drafted) != 0 {
		t.Fatalf("Telegram SaveDraft was called on edit: %v", w.drafted)
	}
	sent := e.data("draft", "send", "+15550100/@patokafor").(map[string]any)
	if sent["thread"] != "user104" {
		t.Fatalf("sent %v", sent)
	}
	if got := w.sentTo(patPeer); !slices.Equal(got, []string{"Hello Pat"}) {
		t.Fatalf("sent to Pat: %v", got)
	}

	// Unsaved +phone normalizes punctuation and sends cleanly.
	madePhone := e.data("draft", "create", "--to", "+65 555-0199", "--message", "Phone draft").(map[string]any)
	if madePhone["id"] != "+15550100/+655550199" || madePhone["chat"] != "+655550199" || madePhone["cloud"] != false {
		t.Fatalf("created +phone draft %v", madePhone)
	}
	e.ok("draft", "delete", "+15550100/+655550199")
	if rows := e.data("draft", "list").([]any); len(rows) != 0 {
		t.Fatalf("drafts left: %v", rows)
	}
	// Targets with # or / are rejected.
	for _, bad := range []string{"@bad#name", "@bad/name", "Unknown Person"} {
		if _, _, err := e.run("draft", "create", "--to", bad, "--message", "x"); err == nil {
			t.Errorf("accepted invalid target %q", bad)
		}
	}
}
