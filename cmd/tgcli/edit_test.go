package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tgexport"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

func TestEditableValidation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	me := &tgexport.Peer{ID: string(tgexport.UserPeer(adaID)), Name: "Ada"}
	other := &tgexport.Peer{ID: string(tgexport.UserPeer(samID)), Name: "Sam"}
	dm := tgexport.ChatInfo{Peer: "user102", Type: tgexport.ChatPersonal}
	saved := tgexport.ChatInfo{Peer: "user101", Type: tgexport.ChatSavedMessages}

	okMsg := &tgexport.Message{ID: 1, Type: tgexport.TypeMessage, Date: now.Add(-time.Hour), From: me, Text: tgexport.Plain("hi")}
	if err := editable(okMsg, dm, adaID, now); err != nil {
		t.Errorf("recent own message: %v", err)
	}
	// Saved Messages has no 48-hour limit.
	oldSaved := &tgexport.Message{ID: 2, Type: tgexport.TypeMessage, Date: now.Add(-100 * time.Hour), From: me, Text: tgexport.Plain("note")}
	if err := editable(oldSaved, saved, adaID, now); err != nil {
		t.Errorf("old Saved Messages: %v", err)
	}

	for _, tc := range []struct {
		name string
		msg  *tgexport.Message
		want string
	}{
		{"nil", nil, "can't be edited"},
		{"service", &tgexport.Message{ID: 3, Type: tgexport.TypeService, Date: now, Actor: me}, "not a message"},
		{"theirs", &tgexport.Message{ID: 4, Type: tgexport.TypeMessage, Date: now, From: other, Text: tgexport.Plain("hi")}, "only your own"},
		{"forwarded", &tgexport.Message{ID: 5, Type: tgexport.TypeMessage, Date: now, From: me, ForwardedFrom: other, Text: tgexport.Plain("fwd")}, "forwarded"},
		{"photo", &tgexport.Message{ID: 6, Type: tgexport.TypeMessage, Date: now, From: me, Photo: &tgexport.Photo{Path: "p.jpg"}}, "file or attachment"},
		{"file", &tgexport.Message{ID: 7, Type: tgexport.TypeMessage, Date: now, From: me, File: &tgexport.File{Path: "f.pdf"}}, "file or attachment"},
		{"old", &tgexport.Message{ID: 8, Type: tgexport.TypeMessage, Date: now.Add(-49 * time.Hour), From: me, Text: tgexport.Plain("old")}, "no longer takes an edit"},
	} {
		err := editable(tc.msg, dm, adaID, now)
		if out.Describe(err).Code != "usage" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want usage containing %q", tc.name, err, tc.want)
		}
	}
}

func TestEditWithoutRunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	now := time.Now().Truncate(time.Second)
	oldNow := editNow
	t.Cleanup(func() { editNow = oldNow })
	editNow = func() time.Time { return now }

	self := tg.PeerID{Type: tg.PeerUser, ID: adaID}
	recent := tg.Message{ID: 10, Peer: samPeer, From: self, Out: true, Date: now.Add(-time.Hour), Text: "typo"}
	theirs := tg.Message{ID: 11, Peer: samPeer, From: samPeer, Out: false, Date: now.Add(-30 * time.Minute), Text: "hello"}
	expired := tg.Message{ID: 9, Peer: samPeer, From: self, Out: true, Date: now.Add(-72 * time.Hour), Text: "ancient"}
	oldNote := tg.Message{ID: 20, Peer: self, From: self, Out: true, Date: now.Add(-200 * time.Hour), Text: "old note"}
	w.mu.Lock()
	w.history[samPeer] = []tg.Message{expired, recent, theirs}
	w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[samPeer], TopMessage: 11, Last: &theirs})
	w.history[self] = []tg.Message{oldNote}
	w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[self], TopMessage: 20, Last: &oldNote})
	w.mu.Unlock()
	e.link(w)

	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)

	// Human output + --message-escapes.
	printed := e.ok("edit", "--chat", "Sam Lee", "--id", "10", "--message", `line 1\nline 2`, "--message-escapes")
	if printed != "Edited 10 in user102\n" {
		t.Fatalf("human edit: %q", printed)
	}
	// JSON output + Saved Messages older than 48h succeeds.
	got := e.data("edit", "--chat", "user101", "--id", "20", "--message", "new note").(map[string]any)
	if got["chat"] != "user101" || got["id"] != "20" || got["edited"] != true {
		t.Fatalf("saved messages edit: %v", got)
	}
	if !slices.Equal(w.edited, []string{"user:102:10=line 1\nline 2", "user:101:20=new note"}) {
		t.Fatalf("world edited: %v", w.edited)
	}
	if _, err := os.Stat(sources); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("edit wrote GHOST_SOURCES: %v", err)
	}
	// Reloading messages shows the updated text and edited: true.
	msgs := e.data("messages", "--chat", "Sam Lee").([]any)
	found := false
	for _, raw := range msgs {
		m := raw.(map[string]any)
		if m["id"] == "10" {
			found = true
			if m["text"] != "line 1\nline 2" || m["edited"] != true {
				t.Fatalf("reloaded message 10: %v", m)
			}
		}
	}
	if !found {
		t.Fatalf("message 10 missing from messages: %v", msgs)
	}

	// Pre-connect refusals don't connect at all.
	w.mu.Lock()
	w.runErr = errors.New("should not connect")
	w.mu.Unlock()
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"edit", "--chat", "Sam Lee", "--id", "10", "--message", "   "}, "usage"},
		{[]string{"edit", "--chat", "Nobody", "--id", "10", "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Lee", "--id", "999", "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Lee", "--id", "not-a-number", "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Lee", "--id", "11", "--message", "x"}, "usage"},
		{[]string{"edit", "--chat", "Sam Lee", "--id", "9", "--message", "x"}, "usage"},
	} {
		_, _, err := e.run(tc.args...)
		if out.Describe(err).Code != tc.code {
			t.Errorf("%v: got %v (code %q), want %q", tc.args, err, out.Describe(err).Code, tc.code)
		}
	}

	// Server error mapping.
	w.mu.Lock()
	w.runErr = nil
	w.editErr = tg.ErrNotModified
	w.mu.Unlock()
	if _, _, err := e.run("edit", "--chat", "Sam Lee", "--id", "10", "--message", "same"); out.Describe(err).Code != "usage" {
		t.Errorf("not modified: %v", err)
	}
	w.mu.Lock()
	w.editErr = tg.ErrEditNotFound
	w.mu.Unlock()
	if _, _, err := e.run("edit", "--chat", "Sam Lee", "--id", "10", "--message", "gone"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("not found: %v", err)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestEditAndReactThroughRunningSyncNotifyWatch(t *testing.T) {
	e := newEnv(t)
	w := ada()
	now := time.Now().Truncate(time.Second)
	self := tg.PeerID{Type: tg.PeerUser, ID: adaID}
	msg := tg.Message{ID: 50, Peer: samPeer, From: self, Out: true, Date: now.Add(-10 * time.Minute), Text: "before"}
	w.mu.Lock()
	w.history[samPeer] = []tg.Message{msg}
	w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[samPeer], TopMessage: 50, Last: &msg})
	w.mu.Unlock()
	e.link(w)

	ctx, stopSync := context.WithCancel(context.Background())
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stopSync }
	syncDone := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"sync", "--follow"})
		syncDone <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "telegram.json")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(barFile); err == nil && strings.Contains(string(data), `"state":"connected"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}

	// One watch with your own messages, and one without, which still has the reactions to yours.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	var wbuf, others lockedBuffer
	watchDone := make(chan error, 2)
	for _, mine := range []bool{true, false} {
		out := map[bool]*lockedBuffer{true: &wbuf, false: &others}[mine]
		ready := make(chan struct{})
		var readyOnce sync.Once
		go func() {
			watchDone <- watch.Client{
				Tool:        "tgcli",
				Source:      "telegram",
				Request:     request{Op: "watch"},
				NoSync:      errors.New("no sync"),
				IncludeMine: mine,
				Logf: func(string, ...any) {
					readyOnce.Do(func() { close(ready) })
				},
			}.Follow(watchCtx, e.store, out)
		}()
		<-ready
	}

	got := e.data("edit", "--chat", "user102", "--id", "50", "--message", "after").(map[string]any)
	if got["id"] != "50" || got["edited"] != true {
		t.Fatalf("ipc edit: %v", got)
	}
	got = e.data("react", "--chat", "user102", "--id", "50", "--emoji", "👍").(map[string]any)
	if got["id"] != "50" || got["emoji"] != "👍" {
		t.Fatalf("ipc react: %v", got)
	}
	// Wait for the edit and reaction lines on watch.
	var edits, reacts []map[string]any
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		edits, reacts = nil, nil
		for _, l := range strings.Split(strings.TrimSpace(wbuf.String()), "\n") {
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err == nil && m["kind"] == "edit" {
				edits = append(edits, m)
			} else if err == nil && m["kind"] == "react" {
				reacts = append(reacts, m)
			}
		}
		if len(edits) >= 1 && len(reacts) >= 1 && strings.Contains(others.String(), `"kind":"react"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopWatch()
	for range 2 {
		if err := <-watchDone; err != nil {
			t.Fatalf("watch: %v", err)
		}
	}
	stopSync()
	if err := <-syncDone; err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(edits) != 1 {
		t.Fatalf("got %d watch edit frames, want 1: %v", len(edits), edits)
	}
	if !strings.HasPrefix(edits[0]["id"].(string), "50:edit-") || edits[0]["text"] != "after" || edits[0]["edited"] != true {
		t.Fatalf("watch edit frame: %v", edits[0])
	}
	if len(reacts) != 1 || !strings.HasPrefix(reacts[0]["id"].(string), "50:react-") || reacts[0]["text"] != "after" ||
		fmt.Sprint(reacts[0]["reactions"]) != "[map[count:1 emoji:👍 from:[Ada Park] mine:true]]" {
		t.Fatalf("watch react frames: %v", reacts)
	}
	if got := others.String(); !strings.Contains(got, `"kind":"react"`) || strings.Contains(got, `"kind":"edit"`) {
		t.Fatalf("watch without --include-mine printed:\n%s\nwant the reaction to your message, not your edit", got)
	}
}
