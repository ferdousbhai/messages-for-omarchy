package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/tg"
)

func TestReactWithoutRunningSync(t *testing.T) {
	e := newEnv(t)
	w := ada()
	now := time.Now().Truncate(time.Second)
	theirs := tg.Message{ID: 11, Peer: samPeer, From: samPeer, Date: now.Add(-30 * time.Minute), Text: "hello"}
	service := tg.Message{ID: 12, Peer: samPeer, From: samPeer, Date: now.Add(-20 * time.Minute), Action: &tg.Action{Kind: "pin_message"}}
	w.mu.Lock()
	w.history[samPeer] = []tg.Message{theirs, service}
	w.dialogs = append(w.dialogs, tg.Dialog{Peer: w.peers[samPeer], TopMessage: 12, Last: &service})
	w.mu.Unlock()
	e.link(w)
	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)

	if printed := e.ok("react", "--chat", "Sam Lee", "--id", "11", "--emoji", "❤️"); printed != "Reacted ❤️ to 11 in user102\n" {
		t.Fatalf("human react: %q", printed)
	}
	if _, err := os.Stat(sources); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("react wrote GHOST_SOURCES: %v", err)
	}
	reactions := func() any {
		for _, raw := range e.data("messages", "--chat", "Sam Lee").([]any) {
			if m := raw.(map[string]any); m["id"] == "11" {
				return m["reactions"]
			}
		}
		t.Fatal("message 11 is not listed")
		return nil
	}
	want := []any{map[string]any{"emoji": "❤", "count": 1.0, "from": []any{"Ada Park"}, "mine": true}}
	if got := reactions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("reactions after reacting: %#v", got)
	}
	if body := e.result("+15550100", "Sam Lee"); !strings.Contains(body, `"emoji": "❤"`) || !strings.Contains(body, `"from_id": "user101"`) {
		t.Errorf("result.json:\n%s", body)
	}
	got := e.data("react", "--chat", "user102", "--id", "11", "--remove").(map[string]any)
	if got["chat"] != "user102" || got["id"] != "11" || got["emoji"] != "" {
		t.Fatalf("removed: %v", got)
	}
	if got := reactions(); got != nil {
		t.Errorf("reactions after taking them away: %#v", got)
	}
	if !slices.Equal(w.reacted, []string{"user:102:11=❤️", "user:102:11="}) {
		t.Errorf("world reacted: %v", w.reacted)
	}

	// Refused before connecting.
	w.mu.Lock()
	w.runErr = errors.New("should not connect")
	w.mu.Unlock()
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"--chat", "Nobody", "--id", "11", "--emoji", "👍"}, "not_found"},
		{[]string{"--chat", "Sam Lee", "--id", "999", "--emoji", "👍"}, "not_found"},
		{[]string{"--chat", "Sam Lee", "--id", "12", "--emoji", "👍"}, "usage"},
		{[]string{"--chat", "Sam Lee", "--id", "11", "--emoji", "yes"}, "usage"},
		{[]string{"--chat", "Sam Lee", "--id", "11"}, "usage"},
	} {
		if _, _, err := e.run(append([]string{"react"}, tc.args...)...); out.Describe(err).Code != tc.code {
			t.Errorf("%v: got %v (code %q), want %q", tc.args, err, out.Describe(err).Code, tc.code)
		}
	}

	// What Telegram refuses.
	w.mu.Lock()
	w.runErr, w.reactErr = nil, tg.ErrReactionInvalid
	w.mu.Unlock()
	if _, _, err := e.run("react", "--chat", "Sam Lee", "--id", "11", "--emoji", "🦖"); out.Describe(err).Code != "usage" {
		t.Errorf("an emoji the chat does not take: %v", err)
	}
	w.mu.Lock()
	w.reactErr = tg.ErrEditNotFound
	w.mu.Unlock()
	if _, _, err := e.run("react", "--chat", "Sam Lee", "--id", "11", "--emoji", "👍"); out.ExitCode(err) != out.ExitNotFound {
		t.Errorf("gone on Telegram: %v", err)
	}
}
