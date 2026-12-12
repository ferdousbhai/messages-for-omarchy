package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

func TestReactWithoutRunningSync(t *testing.T) {
	e := newEnv(t)
	w := newWorld(adaACI, "+15550100")
	w.events <- text(samACI, t0+1, "hey")
	e.link(w)
	var sentData map[string]any
	data(t, e.ok("send", "text", "--to", "Sam Okafor", "--message", "mine", "--json"), &sentData)
	mine, thread := sentData["id"].(string), sentData["thread"].(string)
	hers := fmt.Sprintf("%d-2", t0+1) // Sam's message
	sources := filepath.Join(t.TempDir(), "sources.jsonl")
	t.Setenv("GHOST_SOURCES", sources)

	if printed := e.ok("react", "--chat", "Sam Okafor", "--id", hers, "--emoji", "👍"); printed != fmt.Sprintf("Reacted 👍 to %s in %s\n", hers, thread) {
		t.Fatalf("human react: %q", printed)
	}
	if _, err := os.Stat(sources); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("react wrote GHOST_SOURCES: %v", err)
	}
	reactions := func(id string) any {
		var msgs []map[string]any
		data(t, e.ok("messages", "--chat", "Sam Okafor", "--json"), &msgs)
		for _, m := range msgs {
			if m["id"] == id {
				return m["reactions"]
			}
		}
		t.Fatalf("message %s is not listed: %v", id, msgs)
		return nil
	}
	mineOnly := func(emoji string) []any {
		return []any{map[string]any{"emoji": emoji, "count": 1.0, "from": []any{"You"}, "mine": true}}
	}
	if got := reactions(hers); !reflect.DeepEqual(got, mineOnly("👍")) {
		t.Fatalf("reactions: %#v", got)
	}
	// A new one takes the place of the old.
	e.ok("react", "--chat", thread, "--id", hers, "--emoji", "❤️")
	if got := reactions(hers); !reflect.DeepEqual(got, mineOnly("❤️")) {
		t.Fatalf("reactions after another: %#v", got)
	}
	// Taking it away names it, as Signal wants; with none, nothing is sent.
	var got map[string]any
	data(t, e.ok("react", "--chat", thread, "--id", hers, "--remove", "--json"), &got)
	if got["chat"] != thread || got["id"] != hers || got["emoji"] != "" {
		t.Fatalf("removed: %v", got)
	}
	if got := reactions(hers); got != nil {
		t.Fatalf("reactions after taking it away: %#v", got)
	}
	e.ok("react", "--chat", thread, "--id", hers, "--remove")
	// Your own message, with yourself as its author.
	e.ok("react", "--chat", thread, "--id", mine, "--emoji", "😂")
	want := []string{
		fmt.Sprintf("%s|%s|%d|👍|false", samACI, samACI, t0+1),
		fmt.Sprintf("%s|%s|%d|❤️|false", samACI, samACI, t0+1),
		fmt.Sprintf("%s|%s|%d|❤️|true", samACI, samACI, t0+1),
		fmt.Sprintf("%s|%s|%s|😂|false", samACI, adaACI, mine[:len(mine)-2]),
	}
	if !slices.Equal(w.reacted, want) {
		t.Errorf("world reacted:\n%v\nwant\n%v", w.reacted, want)
	}

	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"--chat", "Nobody", "--id", hers, "--emoji", "👍"}, "not_found"},
		{[]string{"--chat", thread, "--id", "99999-1", "--emoji", "👍"}, "not_found"},
		{[]string{"--chat", thread, "--id", hers, "--emoji", "yes"}, "usage"},
	} {
		if _, err := e.run(append([]string{"react"}, tc.args...)...); out.Describe(err).Code != tc.code {
			t.Errorf("%v: got %v (code %q), want %q", tc.args, err, out.Describe(err).Code, tc.code)
		}
	}
	w.mu.Lock()
	w.reactErr = errors.New("sending failed")
	w.mu.Unlock()
	if _, err := e.run("react", "--chat", thread, "--id", hers, "--emoji", "👍"); err == nil {
		t.Error("a reaction Signal did not take was said to be sent")
	}
	if got := reactions(hers); got != nil {
		t.Errorf("a reaction that was not sent was saved: %#v", got)
	}
}
