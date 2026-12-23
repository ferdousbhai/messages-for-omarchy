package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

type testSource struct {
	ch    chan Message
	since []Message
}

func (s *testSource) Subscribe() (<-chan Message, func()) { return s.ch, func() {} }
func (s *testSource) MessagesSince(int64) []Message       { return s.since }

func startTestServer(t *testing.T, src Source) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	rawStop, err := delegate.Serve(dir, func(conn net.Conn, quit <-chan struct{}) {
		var req struct {
			Since int64 `json:"since"`
		}
		ctx, cancel, err := delegate.Receive(context.Background(), conn, &req)
		if err != nil {
			return
		}
		defer cancel()
		Serve(ctx, quit, src, conn, req.Since)
	})
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	stop := func() { once.Do(rawStop) }
	t.Cleanup(stop)
	return dir, stop
}

func decodeLines(t *testing.T, raw string) []Line {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var outLines []Line
	for _, l := range strings.Split(trimmed, "\n") {
		var line Line
		if err := json.Unmarshal([]byte(l), &line); err != nil {
			t.Fatalf("invalid JSON line %q: %v", l, err)
		}
		outLines = append(outLines, line)
	}
	return outLines
}

func TestFollowExitOnFirstIgnoresNoiseAndExitsOnIncomingText(t *testing.T) {
	src := &testSource{ch: make(chan Message, 16)}
	// Non-triggering frames: own text, other thread, system, edit, react, delete, gone.
	src.ch <- Message{ID: "mine", Thread: "chat-a", At: 1000, From: "Me", FromMe: true, Kind: "text", Text: "ping"}
	src.ch <- Message{ID: "other", Thread: "chat-b", At: 1100, From: "Other", Kind: "text", Text: "wrong chat"}
	src.ch <- Message{ID: "sys", Thread: "chat-a", At: 1200, From: "Maya", Kind: "system", Text: "timer changed"}
	src.ch <- Message{ID: "ed:edit-1", Thread: "chat-a", At: 1300, From: "Maya", Kind: "edit", Text: "edited"}
	src.ch <- Message{ID: "mine:react-1", Thread: "chat-a", At: 1400, From: "Me", FromMe: true, Kind: "react"}
	src.ch <- Message{ID: "del:delete-1", Thread: "chat-a", At: 1500, From: "Maya", Kind: "delete"}
	src.ch <- Gone("Personal", "chat-a", "Maya", "/a", time.UnixMilli(1600))
	// First matching incoming text message -> must exit here.
	src.ch <- Message{ID: "reply1", Thread: "chat-a", At: 1700, From: "Maya", Kind: "text", Text: "on my way"}
	// Subsequent message -> must NOT be emitted after exit-on-first.
	src.ch <- Message{ID: "reply2", Thread: "chat-a", At: 1800, From: "Maya", Kind: "text", Text: "second"}

	dir, _ := startTestServer(t, src)
	var buf bytes.Buffer
	err := Client{
		Tool:        "wacli",
		Source:      "whatsapp",
		Request:     map[string]any{"op": "watch"},
		NoSync:      errors.New("no sync"),
		Thread:      "chat-a",
		ExitOnFirst: true,
		Timeout:     5 * time.Second,
	}.Follow(context.Background(), dir, &buf)
	if err != nil {
		t.Fatalf("Follow returned %v, want nil", err)
	}
	lines := decodeLines(t, buf.String())
	if len(lines) == 0 {
		t.Fatal("expected emitted lines, got none")
	}
	if last := lines[len(lines)-1]; last.ID != "reply1" || last.Kind != "text" || last.Text != "on my way" {
		t.Fatalf("last line = %+v, want reply1", last)
	}
	for _, l := range lines {
		if l.ID == "mine" || l.ID == "other" || l.ID == "reply2" {
			t.Errorf("unexpected line emitted: %+v", l)
		}
	}
}

func TestFollowExitOnFirstMatchesIncomingMedia(t *testing.T) {
	src := &testSource{ch: make(chan Message, 4)}
	src.ch <- Message{ID: "photo1", Thread: "chat-a", At: 2000, From: "Maya", Kind: "media", Media: "/tmp/a.jpg"}
	src.ch <- Message{ID: "later", Thread: "chat-a", At: 2100, From: "Maya", Kind: "text", Text: "after"}

	dir, _ := startTestServer(t, src)
	var buf bytes.Buffer
	err := Client{
		Tool:        "wacli",
		Source:      "whatsapp",
		Request:     map[string]any{"op": "watch"},
		NoSync:      errors.New("no sync"),
		Thread:      "chat-a",
		ExitOnFirst: true,
		Timeout:     5 * time.Second,
	}.Follow(context.Background(), dir, &buf)
	if err != nil {
		t.Fatalf("Follow returned %v, want nil", err)
	}
	lines := decodeLines(t, buf.String())
	if len(lines) != 1 || lines[0].ID != "photo1" || lines[0].Kind != "media" {
		t.Fatalf("got %+v, want single photo1 media line", lines)
	}
}

func TestFollowExitOnFirstWithIncludeMineSkipsOwnMessages(t *testing.T) {
	src := &testSource{ch: make(chan Message, 8)}
	src.ch <- Message{ID: "own-text", Thread: "chat-a", At: 1000, From: "Me", FromMe: true, Kind: "text", Text: "hello"}
	src.ch <- Message{ID: "own-media", Thread: "chat-a", At: 1100, From: "Me", FromMe: true, Kind: "media", Media: "/tmp/b.jpg"}
	src.ch <- Message{ID: "reply", Thread: "chat-a", At: 1200, From: "Maya", Kind: "text", Text: "hi"}
	src.ch <- Message{ID: "after", Thread: "chat-a", At: 1300, From: "Maya", Kind: "text", Text: "ignored"}

	dir, _ := startTestServer(t, src)
	var buf bytes.Buffer
	err := Client{
		Tool:        "tgcli",
		Source:      "telegram",
		Request:     map[string]any{"op": "watch"},
		NoSync:      errors.New("no sync"),
		Thread:      "chat-a",
		IncludeMine: true,
		ExitOnFirst: true,
		Timeout:     5 * time.Second,
	}.Follow(context.Background(), dir, &buf)
	if err != nil {
		t.Fatalf("Follow returned %v, want nil", err)
	}
	lines := decodeLines(t, buf.String())
	if len(lines) != 3 || lines[0].ID != "own-text" || lines[1].ID != "own-media" || lines[2].ID != "reply" {
		t.Fatalf("got %+v, want [own-text, own-media, reply]", lines)
	}
}

func TestFollowExitOnFirstDuringSinceCatchUp(t *testing.T) {
	src := &testSource{
		ch: make(chan Message, 4),
		since: []Message{
			{ID: "own", Thread: "chat-a", At: 1000, From: "Me", FromMe: true, Kind: "text", Text: "sent"},
			{ID: "reply1", Thread: "chat-a", At: 1100, From: "Maya", Kind: "text", Text: "fast reply"},
			{ID: "reply2", Thread: "chat-a", At: 1200, From: "Maya", Kind: "text", Text: "second reply"},
		},
	}

	dir, _ := startTestServer(t, src)
	var buf bytes.Buffer
	err := Client{
		Tool:        "sigcli",
		Source:      "signal",
		Request:     map[string]any{"op": "watch", "since": 900},
		NoSync:      errors.New("no sync"),
		Thread:      "chat-a",
		ExitOnFirst: true,
		Timeout:     5 * time.Second,
	}.Follow(context.Background(), dir, &buf)
	if err != nil {
		t.Fatalf("Follow returned %v, want nil", err)
	}
	lines := decodeLines(t, buf.String())
	if len(lines) != 1 || lines[0].ID != "reply1" {
		t.Fatalf("got %+v, want single reply1 from catch-up", lines)
	}
}

func TestFollowTimeoutExitsCleanly(t *testing.T) {
	src := &testSource{ch: make(chan Message, 4)}
	// Noise frames must not cause early exit; timeout must still end cleanly with exit 0.
	src.ch <- Message{ID: "sys", Thread: "chat-a", At: 1000, From: "Maya", Kind: "system", Text: "joined"}
	src.ch <- Message{ID: "r:react-1", Thread: "chat-a", At: 1100, From: "Me", FromMe: true, Kind: "react"}

	dir, _ := startTestServer(t, src)
	var buf bytes.Buffer
	start := time.Now()
	err := Client{
		Tool:        "wacli",
		Source:      "whatsapp",
		Request:     map[string]any{"op": "watch"},
		NoSync:      errors.New("no sync"),
		Thread:      "chat-a",
		ExitOnFirst: true,
		Timeout:     80 * time.Millisecond,
	}.Follow(context.Background(), dir, &buf)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Follow returned %v on timeout, want nil", err)
	}
	if elapsed < 50*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("timeout elapsed = %v, want ~80ms", elapsed)
	}
	lines := decodeLines(t, buf.String())
	if len(lines) != 2 {
		t.Fatalf("got %d noise lines before timeout, want 2: %+v", len(lines), lines)
	}
}

func TestFollowTimeoutWithoutSyncReturnsNoSync(t *testing.T) {
	noSync := out.NoSync(errors.New("no sync"), "start sync")
	err := Client{
		Tool:    "wacli",
		Source:  "whatsapp",
		Request: map[string]any{"op": "watch"},
		NoSync:  noSync,
		Timeout: 100 * time.Millisecond,
	}.Follow(context.Background(), t.TempDir(), &bytes.Buffer{})
	if !errors.Is(err, noSync) || out.ExitCode(err) != out.ExitUnavailable {
		t.Fatalf("got err=%v (exit %d), want noSync (exit %d)", err, out.ExitCode(err), out.ExitUnavailable)
	}
}

func TestFollowTimeoutStillReportsSyncStop(t *testing.T) {
	src := &testSource{ch: make(chan Message)}
	dir, stop := startTestServer(t, src)

	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Client{
			Tool:    "wacli",
			Source:  "whatsapp",
			Request: map[string]any{"op": "watch"},
			NoSync:  errors.New("no sync"),
			Timeout: 5 * time.Second,
			Logf:    func(string, ...any) { close(ready) },
		}.Follow(context.Background(), dir, &bytes.Buffer{})
	}()
	<-ready
	stop()
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "sync stopped") {
		t.Fatalf("got %v, want sync stopped error before timeout", err)
	}
}

func TestCheckTimeoutAndNegativeTimeout(t *testing.T) {
	if err := CheckTimeout(0); err != nil {
		t.Fatalf("CheckTimeout(0) = %v, want nil", err)
	}
	if err := CheckTimeout(time.Second); err != nil {
		t.Fatalf("CheckTimeout(1s) = %v, want nil", err)
	}
	err := Client{
		Tool:    "wacli",
		Source:  "whatsapp",
		Request: map[string]any{"op": "watch"},
		NoSync:  errors.New("no sync"),
		Timeout: -time.Second,
	}.Follow(context.Background(), t.TempDir(), &bytes.Buffer{})
	if err == nil || out.Describe(err).Code != "usage" || out.ExitCode(err) != out.ExitError {
		t.Fatalf("negative timeout err=%v, want usage error (exit 1)", err)
	}
}
