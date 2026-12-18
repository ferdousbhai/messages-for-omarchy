package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/lock"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

// from is a message someone sent the account, in their chat with it.
func from(aci string, sent uint64, body string) *sig.Message {
	return &sig.Message{Chat: sig.Chat{ACI: aci}, SenderACI: aci, Timestamp: sent, ServerTimestamp: sent, ReceivedAt: sent, Body: body}
}

// inboxChat is a row of `chats --json` as an app listing the chats reads it.
type inboxChat struct {
	ID, Name, Screen string
	Unread           bool
	LastFrom         string `json:"last_from"`
	LastFromMe       bool   `json:"last_from_me"`
	LastKind         string `json:"last_kind"`
	LastText         string `json:"last_text"`
}

func (e *env) chats() []inboxChat {
	e.t.Helper()
	var rows []inboxChat
	data(e.t, e.ok("chats", "--json"), &rows)
	return rows
}

// What an app that shows the chats uses: `messages`, `mark-read`, the
// Screener, and what `chats --json` and the bar's line say of each chat,
// beside a following sync.
func TestMessagesMarkReadAndTheScreener(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	sec := uint64(1000)
	w.events <- from(samACI, t0+1*sec, "Tide's at six")
	w.events <- text(adaACI, t0+2*sec, "See you there")
	w.events <- from(samACI, t0+3*sec, "Bring the chart")
	w.events <- from(kaiACI, t0+4*sec, "hello, you don't know me")
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "sync", "--follow"})
		done <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "signal.json")
	bar := func(what string, wants ...string) {
		t.Helper()
		waitFor(t, "the bar's line saying "+what, func() bool {
			b, _ := os.ReadFile(barFile)
			return !slices.ContainsFunc(wants, func(want string) bool { return !strings.Contains(string(b), want) })
		})
	}
	// The stranger's chat is not unread: it waits. Each chat says which it is
	// and when it was last written to; the unread one also says the start
	// of its newest message, and the waiting one nothing of what was said.
	bar("who is unread and who waits", `"unread":1,"chats":[{"name":"Sam Okafor","at":1764300003,"id":"`,
		`","from":"Sam Okafor","kind":"text","text":"Bring the chart"}]`,
		`"waiting":1,"screener":[{"name":"Kai Lindqvist","at":1764300004,"id":"`)
	if b, _ := os.ReadFile(barFile); strings.Contains(string(b), "you don't know me") {
		t.Errorf("the bar's line holds what a waiting chat said: %s", b)
	}

	// chats --json, read from the folder beside the sync: what is unread
	// is on disk within a couple of seconds.
	var rows []inboxChat
	waitFor(t, "chats saying what is unread", func() bool {
		rows = e.chats()
		return len(rows) == 2 && rows[0].Unread && rows[1].Unread
	})
	if rows[0] != (inboxChat{ID: "1", Name: "Sam Okafor", Screen: screen.In, Unread: true, LastFrom: "Sam Okafor", LastKind: "text", LastText: "Bring the chart"}) {
		t.Errorf("Sam's row: %+v", rows[0])
	}
	if rows[1].ID != "2" || rows[1].Screen != screen.Waiting || rows[1].LastText != "hello, you don't know me" {
		t.Errorf("the stranger's row: %+v", rows[1])
	}

	// messages: the file's, oldest first, each as watch prints it.
	var lines []struct {
		Source, Account, ID, Thread, Chat, From, Kind, Text, Ref string
		FromMe                                                   bool `json:"from_me"`
		At                                                       int64
	}
	data(t, e.ok("messages", "--chat", "Sam Okafor", "--json"), &lines)
	if len(lines) != 3 || lines[0].Source != "signal" || lines[0].Account != "+15550100" || lines[0].ID != fmt.Sprintf("%d-2", t0+1*sec) ||
		lines[0].Thread != "1" || lines[0].Chat != "Sam Okafor" || lines[0].From != "Sam Okafor" || lines[0].Kind != "text" ||
		lines[0].Text != "Tide's at six" || lines[0].At != int64(t0+1*sec) || lines[0].Ref != filepath.Join(e.dir(), "+15550100", "main.jsonl") ||
		!lines[1].FromMe || lines[1].From != "You" || lines[2].Text != "Bring the chart" {
		t.Errorf("messages: %+v", lines)
	}
	data(t, e.ok("messages", "--chat", "1", "--limit", "1", "--before", fmt.Sprint(t0+2*sec), "--json"), &lines)
	if len(lines) != 1 || lines[0].Text != "See you there" {
		t.Errorf("messages --limit 1 --before: %+v", lines)
	}
	if out := e.ok("messages", "--chat", "1", "--limit", "0"); strings.Count(out, "\n") != 3 || !strings.Contains(out, "Sam Okafor: Tide's at six") || !strings.Contains(out, "You: See you there") {
		t.Errorf("messages for people: %s", out)
	}
	if _, err := e.run("messages", "--chat", "Nobody"); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Errorf("messages of a chat that isn't saved: %v", err)
	}
	// search reads the same file: every chat, or one, newest first.
	data(t, e.ok("search", "the", "--json"), &lines)
	if len(lines) != 2 || lines[0].Text != "Bring the chart" || lines[1].Text != "See you there" || lines[0].Source != "signal" {
		t.Errorf("search: %+v", lines)
	}
	data(t, e.ok("search", "--from", "me", "--chat", "Sam Okafor", "--json"), &lines)
	if len(lines) != 1 || lines[0].Text != "See you there" {
		t.Errorf("search --from me --chat: %+v", lines)
	}
	if out := e.ok("search", "hello", "--since", fmt.Sprint(t0), "--before", fmt.Sprint(t0+4*sec)); !strings.Contains(out, "hello, you don't know me") || !strings.Contains(out, "1 message.") {
		t.Errorf("search for people: %s", out)
	}
	if out := e.ok("search", "chart", "--chat", "2"); out != "No message matches.\n" {
		t.Errorf("search in another chat: %s", out)
	}
	if _, err := e.run("search", "x", "--chat", "Nobody"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("search in a chat that isn't saved: %v", err)
	}
	if len(w.read) != 0 {
		t.Errorf("reading the messages told Signal %v", w.read)
	}

	// mark-read, handed to the sync: Signal is told, and the chat stops
	// being unread in the bar and in chats.
	var marked struct {
		Chat     string
		Messages int
	}
	data(t, e.ok("mark-read", "--chat", "Sam Okafor", "--json"), &marked)
	if marked.Chat != "1" || marked.Messages != 2 {
		t.Errorf("mark-read: %+v", marked)
	}
	if want := []string{fmt.Sprintf("%s|[%d %d]", samACI, t0+1*sec, t0+3*sec)}; !slices.Equal(w.read, want) {
		t.Errorf("Signal was told %q, want %q", w.read, want)
	}
	bar("nothing unread", `"unread":0,"waiting":1`)
	waitFor(t, "chats saying it was read", func() bool { return !e.chats()[0].Unread })
	if out := e.ok("mark-read", "--chat", "1"); !strings.Contains(out, "Marked 1 read") {
		t.Errorf("mark-read for people: %s", out)
	}
	if _, err := e.run("mark-read", "--chat", "Nobody"); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Errorf("mark-read of a chat that isn't saved: %v", err)
	}

	// The Screener: who waits, and yes, no and block.
	var held []screen.Row
	data(t, e.ok("screener", "--json"), &held)
	if len(held) != 1 || held[0] != (screen.Row{Account: "+15550100", ID: "2", Name: "Kai Lindqvist", State: screen.Waiting}) {
		t.Errorf("screener: %+v", held)
	}
	if out := e.ok("screener", "refuse", "Kai Lindqvist"); !strings.Contains(out, "Refused Kai Lindqvist.") {
		t.Errorf("screener refuse: %s", out)
	}
	bar("nobody waiting or unread", `"unread":0}`)
	data(t, e.ok("screener", "--refused", "--json"), &held)
	if len(held) != 1 || held[0].State != screen.Out || e.chats()[1].Screen != screen.Out {
		t.Errorf("refused: %+v", held)
	}
	if out := e.ok("screener", "approve", "2"); !strings.Contains(out, "Let Kai Lindqvist in.") {
		t.Errorf("screener approve: %s", out)
	}
	bar("the chat let in, unread", `"unread":1,"chats":[{"name":"Kai Lindqvist","at":1764300004,"id":"`, `"text":"hello, you don't know me"}]}`)
	if out := e.ok("screener"); !strings.Contains(out, "Nobody is waiting.") {
		t.Errorf("screener with nobody waiting: %s", out)
	}
	if out := e.ok("screener", "block", "2"); !strings.Contains(out, "Blocked and refused Kai Lindqvist.") || !slices.Equal(w.blocked, []string{kaiACI}) {
		t.Errorf("screener block: %s; Signal was told to block %v", out, w.blocked)
	}
	if _, err := e.run("screener", "approve", "Nobody"); err == nil || !strings.Contains(err.Error(), "no saved chat") {
		t.Errorf("approving a chat that isn't saved: %v", err)
	}
	// The account answering, from any device, lets a chat in again.
	w.events <- &sig.Message{Chat: sig.Chat{ACI: kaiACI}, SenderACI: adaACI, Timestamp: t0 + 9*sec, ReceivedAt: t0 + 9*sec, Body: "who is this?"}
	waitFor(t, "the answered chat let in", func() bool { return e.chats()[1].Screen == screen.In })

	w.kick <- sig.ErrLoggedOut
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the sync did not end")
	}
	// Without a sync the folder still answers.
	if out := e.ok("messages", "--chat", "2"); !strings.Contains(out, "You: who is this?") {
		t.Errorf("messages without a sync: %s", out)
	}
}

// Without a sync running, mark-read connects for the one request.
func TestMarkReadWithoutASync(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")
	if rows := e.chats(); len(rows) != 1 || !rows[0].Unread {
		t.Fatalf("before: %+v", rows)
	}
	if out := e.ok("mark-read", "--chat", "Sam Okafor"); !strings.Contains(out, "Marked 1 read") || len(w.read) != 1 {
		t.Errorf("mark-read: %s; Signal was told %v", out, w.read)
	}
	if rows := e.chats(); rows[0].Unread {
		t.Errorf("after: %+v", rows)
	}
}

// `watch --chat` refuses a name several chats have, as every other command
// does: it does not watch the first of them.
func TestWatchRefusesANameSeveralChatsHave(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from("0a1b2c3d-0000-4000-8000-0000000000e1", t0+1, "one Noor")
	w.events <- from("0a1b2c3d-0000-4000-8000-0000000000e2", t0+2, "another Noor")
	w.events <- from(samACI, t0+3, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")
	if _, err := e.run("watch", "--chat", "Noor"); out.Describe(err).Code != "ambiguous" || !strings.Contains(err.Error(), "matches several") {
		t.Errorf("a name two chats have: %v", err)
	}
	// One chat has the name: all that is missing is a sync to watch.
	if _, err := e.run("watch", "--chat", "sam okafor"); !errors.Is(err, errNoSync) {
		t.Errorf("a name one chat has: %v", err)
	}
}

// A sync started by an older sigcli does not know the new requests: the
// command says what to do about it.
func TestAnOlderSyncIsToldApart(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	e.ok("sync", "--idle-exit", "30ms")

	store := filepath.Join(e.base, "store")
	l, err := lock.Acquire(store)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	stop, err := delegate.Serve(store, func(conn net.Conn, _ <-chan struct{}) {
		var r request
		if json.NewDecoder(conn).Decode(&r) == nil {
			json.NewEncoder(conn).Encode(cli.Response{Error: fmt.Sprintf("unknown op %q", r.Op)}) // as 0.29 answers
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for cmd, args := range map[string][]string{"mark-read": {"mark-read", "--chat", "1"}, "screener block": {"screener", "block", "1"}} {
		_, err := e.run(args...)
		if err == nil || !strings.Contains(err.Error(), "the running sync is an older sigcli without "+cmd) || !strings.Contains(err.Error(), "systemctl --user restart sigcli-sync") {
			t.Errorf("%s beside an older sync: %v", cmd, err)
		}
	}
	// Nothing was decided for a block that did not happen.
	if st := screen.Open(filepath.Join(e.dir(), "+15550100", ".sigcli")).State("1"); st != screen.In {
		t.Errorf("after a block that failed the chat is %s", st)
	}
}

// Without a sync running, mark-read first takes what Signal held for the
// device: a message the phone read meanwhile is not named again. A backlog
// that never ends holds it up only for a while.
func TestMarkReadWithoutASyncWaitsForTheBacklog(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	w.events <- from(samACI, t0+2, "Bring the chart")
	e.ok("sync", "--idle-exit", "30ms")
	// Read on the phone while the computer was off; Signal hands it over a
	// moment after the connection is up.
	w.events <- &sig.Read{Messages: []sig.Target{{AuthorACI: samACI, Sent: t0 + 1}, {AuthorACI: samACI, Sent: t0 + 2}}}
	w.hold = make(chan struct{})
	go func() { time.Sleep(60 * time.Millisecond); close(w.hold) }()
	var marked struct{ Messages int }
	data(t, e.ok("mark-read", "--chat", "Sam Okafor", "--json"), &marked)
	if marked.Messages != 0 || len(w.read) != 0 {
		t.Errorf("mark-read named %d; Signal was told %v", marked.Messages, w.read)
	}

	old := markReadCatchUp
	markReadCatchUp = 200 * time.Millisecond
	t.Cleanup(func() { markReadCatchUp = old })
	w.events <- from(samACI, t0+3, "Low tide")
	e.ok("sync", "--idle-exit", "30ms")
	w.hold = make(chan struct{}) // never closes: nothing more is delivered
	data(t, e.ok("mark-read", "--chat", "Sam Okafor", "--json"), &marked)
	if marked.Messages != 1 || len(w.read) != 1 {
		t.Errorf("mark-read with a backlog that does not end named %d; Signal was told %v", marked.Messages, w.read)
	}
}

func TestReadRPCsServeLiveSyncAndFallbackOnDirMismatch(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1000, "hello signal ipc")
	e.ok("sync", "--idle-exit", "30ms")
	e.ok("draft", "create", "--to", "Sam Okafor", "--message", "reply later")

	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "sync", "--follow"})
		done <- root.Execute()
	}()
	waitFor(t, ".send.sock listening", func() bool {
		_, err := os.Stat(filepath.Join(e.base, "store", ".send.sock"))
		return err == nil
	})

	if rows := e.chats(); len(rows) != 1 || rows[0].Name != "Sam Okafor" {
		t.Fatalf("chats over IPC: %+v", rows)
	}
	if out := e.ok("messages", "--chat", "Sam Okafor", "--json"); !strings.Contains(out, "hello signal ipc") {
		t.Fatalf("messages over IPC: %s", out)
	}
	if out := e.ok("draft", "list", "--json"); !strings.Contains(out, "reply later") {
		t.Fatalf("drafts over IPC: %s", out)
	}
	// Mismatched --dir gets dir_mismatch from sync and falls back to caller's empty dir.
	otherOut := e.ok("--dir", t.TempDir(), "chats", "--json")
	if strings.Contains(otherOut, "Sam Okafor") {
		t.Fatalf("dir mismatch fallback leaked sync chats: %s", otherOut)
	}

	w.kick <- sig.ErrLoggedOut
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("sync --follow did not exit")
	}
}
