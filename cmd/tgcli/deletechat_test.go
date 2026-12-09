package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/screen"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgarchiver"
)

// Without a sync running, delete-chat connects by itself: a person's chat,
// a basic group (left) and a supergroup (left) are deleted on Telegram and
// here, with their bookkeeping; Saved Messages and a chat that is not
// saved are refused without connecting.
func TestDeleteChatWithoutARunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	self := tg.PeerID{Type: tg.PeerUser, ID: adaID}
	w.say(samPeer, samPeer, 5, "Tide's at six")
	w.say(crewPeer, noorPeer, 6, "ahoy")
	w.say(crew2, noorPeer, 7, "the new group")
	w.say(self, self, 8, "note to self")
	e.link(w)
	account := filepath.Join(e.dir, "+15550100")
	if _, err := tgarchiver.OpenDrafts(account).Set(draft.Draft{Chat: "user102", Name: "Sam Lee", Text: "see you"}); err != nil {
		t.Fatal(err)
	}

	got := e.data("delete-chat", "--chat", "Sam Lee").(map[string]any)
	if len(got) != 3 || got["chat"] != "user102" || got["deleted"] != true || got["left"] != false {
		t.Errorf("delete-chat printed %v", got)
	}
	if _, err := os.Stat(filepath.Join(account, "Sam Lee")); !os.IsNotExist(err) {
		t.Errorf("the folder is still there (%v)", err)
	}
	if _, ok := e.chatRows()["user102"]; ok {
		t.Error("chats still lists it")
	}
	if _, ok, _ := tgarchiver.OpenDrafts(account).Get("user102"); ok {
		t.Error("its draft is still there")
	}

	if out := e.ok("delete-chat", "--chat", "chat201"); !strings.Contains(out, "Deleted chat201") {
		t.Errorf("delete-chat printed %q", out)
	}
	got = e.data("delete-chat", "--chat", "channel301").(map[string]any)
	if got["chat"] != "channel301" || got["left"] != true {
		t.Errorf("delete-chat of a supergroup printed %v", got)
	}
	if !slices.Equal(w.deleted, []tg.PeerID{samPeer, crewPeer, crew2}) {
		t.Errorf("Telegram deleted %v", w.deleted)
	}
	for _, id := range []string{"chat201", "channel301"} {
		if _, ok := e.chatRows()[id]; ok {
			t.Errorf("chats still lists %s", id)
		}
	}

	// Refused, without asking Telegram.
	w.mu.Lock()
	w.runErr = errors.New("network is unreachable")
	w.mu.Unlock()
	_, _, err := e.run("delete-chat", "--chat", "Saved Messages")
	if err == nil || !strings.Contains(err.Error(), "Saved Messages") || out.ExitCode(err) != out.ExitError {
		t.Errorf("Saved Messages: %v", err)
	}
	if _, _, err := e.run("report-spam", "--chat", "Saved Messages"); err == nil || !strings.Contains(err.Error(), "Saved Messages") {
		t.Errorf("Saved Messages reported: %v", err)
	}
	_, _, err = e.run("delete-chat", "--chat", "Sam Lee")
	if err == nil || !strings.Contains(err.Error(), "no saved chat") || out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("a chat no longer saved: %v", err)
	}
	if len(w.deleted) != 3 || len(w.reported) != 0 {
		t.Errorf("Telegram was asked: deleted %v, reported %v", w.deleted, w.reported)
	}
	if _, ok := e.chatRows()["user101"]; !ok {
		t.Error("Saved Messages is gone")
	}
}

// report-spam reports, blocks and deletes; a report Telegram does not take
// still blocks and deletes, and says Telegram was not told.
func TestReportSpamWithoutARunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(patPeer, patPeer, 5, "you won a prize")
	w.say(noorPeer, noorPeer, 6, "click here")
	w.say(lantern, patPeer, 7, "buy now")
	e.link(w)

	got := e.data("report-spam", "--chat", "Pat Okafor").(map[string]any)
	want := map[string]any{"chat": "user104", "reported": true, "blocked": true, "deleted": true, "left": false}
	if !sameRow(got, want) {
		t.Errorf("report-spam printed %v", got)
	}
	w.mu.Lock()
	w.refuse = true
	w.mu.Unlock()
	if out := e.ok("report-spam", "--chat", "Noor Haddad"); out != "Blocked and deleted user103; Telegram was not told it was spam\n" {
		t.Errorf("report-spam not taken printed %q", out)
	}
	w.mu.Lock()
	w.refuse = false
	w.mu.Unlock()
	if out := e.ok("report-spam", "--chat", "Lantern Walk"); out != "Reported, left and deleted chat202\n" {
		t.Errorf("report-spam of a group printed %q", out)
	}
	if !slices.Equal(w.reported, []tg.PeerID{patPeer, noorPeer, lantern}) || !slices.Equal(w.blocked, []tg.PeerID{patPeer, noorPeer}) ||
		!slices.Equal(w.deleted, []tg.PeerID{patPeer, noorPeer, lantern}) {
		t.Errorf("reported %v, blocked %v, deleted %v", w.reported, w.blocked, w.deleted)
	}
	rows := e.chatRows()
	for _, id := range []string{"user104", "user103", "chat202"} {
		if _, ok := rows[id]; ok {
			t.Errorf("chats still lists %s", id)
		}
	}
}

// Beside a running sync: delete-chat goes through it, the bar stops naming
// the chat, the Screener forgets it, Telegram's echo makes nothing again
// and a later message begins the chat anew.
func TestDeleteChatThroughTheSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	w.say(samPeer, samPeer, 5, "Tide's at six")
	e.link(w)

	ctx, stop := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stop }
	done := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		done <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "telegram.json")
	type bar struct {
		Accounts []struct {
			State    string `json:"state"`
			Unread   int    `json:"unread"`
			Waiting  int    `json:"waiting"`
			Screener []struct {
				Name string `json:"name"`
			} `json:"screener"`
		} `json:"accounts"`
	}
	waitBar := func(what string, want func(b bar) bool) {
		t.Helper()
		var b bar
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			data, err := os.ReadFile(barFile)
			b = bar{}
			if err == nil && json.Unmarshal(data, &b) == nil && len(b.Accounts) == 1 && want(b) {
				return
			}
		}
		t.Fatalf("the bar line never said %s: %+v", what, b)
	}
	waitBar("connected", func(b bar) bool { return b.Accounts[0].State == "connected" })
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}

	// A stranger writes: the chat waits in the Screener.
	w.events <- tg.NewMessage{Message: w.say(patPeer, patPeer, 200, "hello, is this Ada?")}
	waitBar("Pat waiting", func(b bar) bool { return b.Accounts[0].Waiting == 1 })
	// The chat waits before its message is written down, and a chat is
	// deleted once it was seen with it: its echo is then known as one.
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(e.result("+15550100", "Pat Okafor"), "is this Ada"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("Pat's message was never written down")
		}
	}
	account := filepath.Join(e.dir, "+15550100")
	if st := screen.Open(filepath.Join(account, ".tgcli")).State("user104"); st != screen.Waiting {
		t.Fatalf("Pat is %s", st)
	}

	got := e.data("delete-chat", "--chat", "Pat Okafor").(map[string]any)
	if got["chat"] != "user104" || got["deleted"] != true {
		t.Errorf("delete-chat printed %v", got)
	}
	waitBar("nobody waiting", func(b bar) bool { return b.Accounts[0].Waiting == 0 && len(b.Accounts[0].Screener) == 0 })
	if st := screen.Open(filepath.Join(account, ".tgcli")).State("user104"); st != screen.In {
		t.Errorf("Pat is still %s", st)
	}
	if _, err := os.Stat(filepath.Join(account, "Pat Okafor")); !os.IsNotExist(err) {
		t.Errorf("the folder is still there (%v)", err)
	}

	// Telegram's echo: the delete of its messages. Nothing is made again.
	w.events <- tg.DeletedMessages{IDs: []int{200}}
	w.events <- tg.NewMessage{Message: tg.Message{ID: 200, Peer: patPeer, From: patPeer, Date: time.Now(), Text: "hello, is this Ada?"}}
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(account, "Pat Okafor")); !os.IsNotExist(err) {
		t.Errorf("the echo made the folder again (%v)", err)
	}
	// A later message begins the chat anew.
	w.events <- tg.NewMessage{Message: w.say(patPeer, patPeer, 210, "it's Pat, from the dock")}
	waitBar("Pat waiting again", func(b bar) bool { return b.Accounts[0].Waiting == 1 })
	// The chat waits before its message is written down.
	anew := e.result("+15550100", "Pat Okafor")
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(anew, "from the dock") && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		anew = e.result("+15550100", "Pat Okafor")
	}
	if strings.Contains(anew, "is this Ada") || !strings.Contains(anew, "from the dock") {
		t.Errorf("begun anew:\n%s", anew)
	}

	stop()
	if err := <-done; err != nil {
		t.Errorf("the sync stopped with %v", err)
	}
}
