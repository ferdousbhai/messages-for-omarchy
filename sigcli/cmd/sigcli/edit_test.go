package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/backuppb"
	"github.com/ferdousbhai/messages-for-omarchy/sigcli/internal/sig"
)

func TestEditableValidation(t *testing.T) {
	now := time.UnixMilli(int64(t0) + int64(time.Hour/time.Millisecond))
	std := func(body string) *backuppb.ChatItem {
		return &backuppb.ChatItem{
			ChatId: 1, AuthorId: 1, DateSent: t0,
			Item: &backuppb.ChatItem_StandardMessage{StandardMessage: &backuppb.StandardMessage{Text: &backuppb.Text{Body: body}}},
		}
	}
	if err := editable(std("hi"), 1, false, false, now); err != nil {
		t.Errorf("recent own message: %v", err)
	}
	// Note to Self has no time limit or 10-edit cap.
	oldSelf := std("note")
	for range sig.MaxEdits {
		oldSelf.Revisions = append(oldSelf.Revisions, &backuppb.ChatItem{DateSent: t0})
	}
	if err := editable(oldSelf, 1, true, false, now.Add(72*time.Hour)); err != nil {
		t.Errorf("old Note to Self with 10+ edits: %v", err)
	}

	att := std("cap")
	att.GetStandardMessage().Attachments = []*backuppb.MessageAttachment{{}}
	ten := std("many")
	for range sig.MaxEdits {
		ten.Revisions = append(ten.Revisions, &backuppb.ChatItem{DateSent: t0})
	}

	for _, tc := range []struct {
		name    string
		it      *backuppb.ChatItem
		timerOn bool
		at      time.Time
		want    string
	}{
		{"nil", nil, false, now, "can't be edited"},
		{"theirs", &backuppb.ChatItem{ChatId: 1, AuthorId: 2, DateSent: t0, Item: std("hi").Item}, false, now, "only your own"},
		{"deleted", &backuppb.ChatItem{ChatId: 1, AuthorId: 1, DateSent: t0, Item: &backuppb.ChatItem_RemoteDeletedMessage{RemoteDeletedMessage: &backuppb.RemoteDeletedMessage{}}}, false, now, "deleted"},
		{"update", &backuppb.ChatItem{ChatId: 1, AuthorId: 1, DateSent: t0, Item: &backuppb.ChatItem_UpdateMessage{UpdateMessage: &backuppb.ChatUpdateMessage{}}}, false, now, "not a message"},
		{"sticker", &backuppb.ChatItem{ChatId: 1, AuthorId: 1, DateSent: t0, Item: &backuppb.ChatItem_StickerMessage{StickerMessage: &backuppb.StickerMessage{}}}, false, now, "only a text message"},
		{"attachment", att, false, now, "has a file"},
		{"disappearing", std("hi"), true, now, "disappearing"},
		{"expired", std("old"), false, now.Add(25 * time.Hour), "no longer takes an edit"},
		{"max-edits", ten, false, now, "at most 10 edits"},
	} {
		err := editable(tc.it, 1, false, tc.timerOn, tc.at)
		if out.Describe(err).Code != "usage" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want usage containing %q", tc.name, err, tc.want)
		}
	}
}

func TestEditWithoutRunningSync(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	// Seed a chat with Sam (so TimerSeen is known and 0) and a message from Sam.
	w.events <- text(samACI, t0+1, "hey")
	e.link(w)

	now := time.UnixMilli(int64(t0 + 2000))
	oldNow := editNow
	t.Cleanup(func() { editNow = oldNow })
	editNow = func() time.Time { return now }

	// Send an own message to Sam so we have a saved own message.
	var sentData map[string]any
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "typo", "--json"), &sentData)
	msgID := sentData["id"].(string)
	threadID := sentData["thread"].(string)

	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)

	// 1st edit: human output + --message-escapes.
	printed := e.ok("edit", "--chat", "Sam Okafor", "--id", msgID, "--message", `line 1\nline 2`, "--message-escapes")
	if printed != fmt.Sprintf("Edited %s in %s\n", msgID, threadID) {
		t.Fatalf("human edit: %q", printed)
	}
	if _, err := os.Stat(sources); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("edit wrote GHOST_SOURCES: %v", err)
	}
	// Reload messages: stable ID kept, text updated, edited: true.
	var msgs []map[string]any
	data(t, e.ok("messages", "--chat", "Sam Okafor", "--json"), &msgs)
	var gotMsg map[string]any
	for _, m := range msgs {
		if m["id"] == msgID {
			gotMsg = m
		}
	}
	if gotMsg == nil || gotMsg["text"] != "line 1\nline 2" || gotMsg["edited"] != true {
		t.Fatalf("reloaded edited message: %v (all: %v)", gotMsg, msgs)
	}

	// 2nd edit using the SAME stable ID targets the 1st edit's wire timestamp.
	firstEditTS := w.sendTime
	var got map[string]any
	data(t, e.ok("edit", "--chat", threadID, "--id", msgID, "--message", "final", "--json"), &got)
	if got["chat"] != threadID || got["id"] != msgID || got["edited"] != true {
		t.Fatalf("second edit json: %v", got)
	}
	if len(w.edited) != 2 || w.edited[1] != fmt.Sprintf("%s|%d|final", samACI, firstEditTS) {
		t.Fatalf("world edited: %v (want second targeting %d)", w.edited, firstEditTS)
	}

	// Refusals: blank text, bad chat, bad id, missing id, someone else's message, expired.
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"edit", "--chat", "Sam Okafor", "--id", msgID, "--message", "   "}, "usage"},
		{[]string{"edit", "--chat", "Nobody", "--id", msgID, "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Okafor", "--id", "bad", "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Okafor", "--id", "99999-1", "--message", "x"}, "not_found"},
		{[]string{"edit", "--chat", "Sam Okafor", "--id", fmt.Sprintf("%d-2", t0+1), "--message", "x"}, "usage"},
	} {
		_, err := e.run(tc.args...)
		if out.Describe(err).Code != tc.code {
			t.Errorf("%v: got %v (code %q), want %q", tc.args, err, out.Describe(err).Code, tc.code)
		}
	}
	editNow = func() time.Time { return now.Add(25 * time.Hour) }
	if _, err := e.run("edit", "--chat", "Sam Okafor", "--id", msgID, "--message", "too late"); out.Describe(err).Code != "usage" {
		t.Errorf("expired edit: %v", err)
	}
}

func TestEditAndReactThroughRunningSyncNotifyWatch(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	w.events <- text(samACI, t0+1, "hey")
	e.link(w)

	now := time.UnixMilli(int64(t0 + 2000))
	oldNow := editNow
	t.Cleanup(func() { editNow = oldNow })
	editNow = func() time.Time { return now }

	var sentData map[string]any
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "before", "--json"), &sentData)
	msgID := sentData["id"].(string)
	threadID := sentData["thread"].(string)

	ctx, stopSync := context.WithCancel(context.Background())
	oldSigCtx := signalContext
	t.Cleanup(func() { signalContext = oldSigCtx })
	signalContext = func() (context.Context, context.CancelFunc) { return ctx, stopSync }
	syncDone := make(chan error, 1)
	go func() {
		root := newRoot()
		root.SetArgs([]string{"--store", filepath.Join(e.base, "store"), "--dir", e.dir(), "sync", "--follow"})
		syncDone <- root.Execute()
	}()
	barFile := filepath.Join(e.base, "run", "messages", "signal.json")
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

	watchCtx, stopWatch := context.WithCancel(context.Background())
	var wbuf lockedBuffer
	ready := make(chan struct{})
	var readyOnce sync.Once
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- watch.Client{
			Tool:        "sigcli",
			Source:      "signal",
			Request:     request{Op: "watch"},
			NoSync:      errors.New("no sync"),
			IncludeMine: true,
			Logf: func(string, ...any) {
				readyOnce.Do(func() { close(ready) })
			},
		}.Follow(watchCtx, filepath.Join(e.base, "store"), &wbuf)
	}()
	<-ready

	var got map[string]any
	data(t, e.ok("edit", "--chat", threadID, "--id", msgID, "--message", "after", "--json"), &got)
	if got["id"] != msgID || got["edited"] != true {
		t.Fatalf("ipc edit: %v", got)
	}
	data(t, e.ok("react", "--chat", threadID, "--id", msgID, "--emoji", "👍", "--json"), &got)
	if got["id"] != msgID || got["emoji"] != "👍" {
		t.Fatalf("ipc react: %v", got)
	}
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
		if len(edits) >= 1 && len(reacts) >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopWatch()
	if err := <-watchDone; err != nil {
		t.Fatalf("watch: %v", err)
	}
	stopSync()
	if err := <-syncDone; err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(edits) != 1 {
		t.Fatalf("got %d watch edit frames, want 1: %v", len(edits), edits)
	}
	if !strings.HasPrefix(edits[0]["id"].(string), msgID+":edit-") || edits[0]["text"] != "after" || edits[0]["edited"] != true {
		t.Fatalf("watch edit frame: %v", edits[0])
	}
	if len(reacts) != 1 || !strings.HasPrefix(reacts[0]["id"].(string), msgID+":react-") || reacts[0]["text"] != "after" ||
		fmt.Sprint(reacts[0]["reactions"]) != "[map[count:1 emoji:👍 from:[You] mine:true]]" {
		t.Fatalf("watch react frames: %v", reacts)
	}
}
