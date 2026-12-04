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

	"github.com/ferdousbhai/messages-for-omarchy/internal/sources"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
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
