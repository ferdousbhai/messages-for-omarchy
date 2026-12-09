package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

// spam is a message from a stranger as Signal's server delivers it, with
// what reports it.
func spam(aci string, sent uint64, body, guid string) *sig.Message {
	m := from(aci, sent, body)
	m.ServerGUID, m.ReportingToken = guid, []byte("token-"+guid)
	return m
}

type deleted struct {
	Chat                             string
	Reported, Blocked, Deleted, Left bool
}

// Without a sync running, delete-chat and report-spam connect for the one
// request: Signal is told, and the chat goes from the folder.
func TestDeleteChatAndReportSpamWithoutASync(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1, "Tide's at six")
	w.events <- text(adaACI, t0+2, "See you there")
	w.events <- spam(kaiACI, t0+3, "a prize for you", "g1")
	w.events <- spam(kaiACI, t0+4, "claim it now", "g2")
	w.events <- from(boACI, t0+5, "crypto?")
	w.events <- &sig.Message{Chat: sig.Chat{ACI: adaACI}, SenderACI: adaACI, Timestamp: t0 + 6, ReceivedAt: t0 + 6, Body: "milk, eggs"}
	e.ok("sync", "--idle-exit", "30ms")
	if rows := e.chats(); len(rows) != 4 {
		t.Fatalf("before: %+v", rows)
	}

	var res deleted
	data(t, e.ok("delete-chat", "--chat", "Sam Okafor", "--json"), &res)
	if res != (deleted{Chat: "1", Deleted: true}) {
		t.Errorf("delete-chat: %+v", res)
	}
	if want := fmt.Sprintf("%s|[{%s %d} {%s %d}]", samACI, adaACI, t0+2, samACI, t0+1); !slices.Equal(w.deleted, []string{want}) {
		t.Errorf("Signal was told %v, want %s", w.deleted, want)
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir(), "+15550100", "main.jsonl"))
	if strings.Contains(string(raw), "Tide's at six") || !strings.Contains(string(raw), `"profileGivenName":"Sam"`) {
		t.Errorf("the file after delete-chat: %s", raw)
	}
	if _, err := e.run("delete-chat", "--chat", "Sam Okafor"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("deleted twice: %v", err)
	}

	data(t, e.ok("report-spam", "--chat", "Kai Lindqvist", "--json"), &res)
	if res != (deleted{Chat: "2", Reported: true, Blocked: true, Deleted: true}) {
		t.Errorf("report-spam: %+v", res)
	}
	if !slices.Equal(w.reported, []string{kaiACI + "|g2", kaiACI + "|g1"}) || !slices.Equal(w.spam, []string{kaiACI}) {
		t.Errorf("Signal was told: reported %v, spam %v", w.reported, w.spam)
	}
	// Nothing to report it by: blocked and deleted, and a person is told so.
	if got := e.ok("report-spam", "--chat", "Noor"); got != "Blocked and deleted 3; Signal was not told it was spam\n" {
		t.Errorf("report-spam without a token: %q", got)
	}
	if len(w.reported) != 2 || len(w.deleted) != 3 {
		t.Errorf("reported %v, deleted %v", w.reported, w.deleted)
	}

	// Note to Self stays.
	rows := e.chats()
	if len(rows) != 1 || rows[0].Name != "Note to Self" {
		t.Fatalf("after: %+v", rows)
	}
	for _, cmd := range []string{"delete-chat", "report-spam"} {
		if _, err := e.run(cmd, "--chat", rows[0].ID); err == nil || !strings.Contains(err.Error(), "Note to Self") {
			t.Errorf("%s of Note to Self: %v", cmd, err)
		}
	}
	if len(w.deleted) != 3 || len(w.spam) != 2 {
		t.Errorf("Note to Self reached Signal: %v %v", w.deleted, w.spam)
	}
}

// Beside a following sync: delete-chat is handed to it, and the bar stops
// naming the chat; a chat deleted on the phone goes too.
func TestDeleteChatInTheSync(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	e.link(w)
	w.events <- from(samACI, t0+1000, "Tide's at six")
	w.events <- from(kaiACI, t0+2000, "hello, you don't know me")
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "sync", "--follow"})
		done <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "signal.json")
	bar := func(what string, want string) {
		t.Helper()
		waitFor(t, "the bar's line saying "+what, func() bool {
			b, _ := os.ReadFile(barFile)
			return strings.Contains(string(b), want)
		})
	}
	bar("Sam is unread and Kai waits", `"unread":1,"chats":[{"name":"Sam Okafor"`)
	var res deleted
	data(t, e.ok("delete-chat", "--chat", "Sam Okafor", "--json"), &res)
	if res != (deleted{Chat: "1", Deleted: true}) || len(w.deleted) != 1 {
		t.Errorf("delete-chat: %+v; Signal was told %v", res, w.deleted)
	}
	bar("nothing unread", `"unread":0,"waiting":1`)
	if rows := e.chats(); len(rows) != 1 || rows[0].Name != "Kai Lindqvist" {
		t.Errorf("chats: %+v", rows)
	}

	// The message request deleted on the phone.
	w.events <- &sig.DeleteForMe{Conversations: []sig.ConversationDelete{{Chat: sig.Chat{ACI: kaiACI}, UpTo: t0 + 3000, Full: true}}}
	bar("nobody waiting", `"unread":0}`)
	waitFor(t, "chats without Kai", func() bool { return len(e.chats()) == 0 })

	w.kick <- sig.ErrLoggedOut
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the sync did not end")
	}
}
