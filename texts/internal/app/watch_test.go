package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

type stubWatchSource struct {
	ch chan watch.Message
}

func (s *stubWatchSource) Subscribe() (<-chan watch.Message, func()) { return s.ch, func() {} }
func (s *stubWatchSource) MessagesSince(int64) []watch.Message       { return nil }

func startStubWatchSync(t *testing.T, storeDir string, src watch.Source) {
	t.Helper()
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stop, err := delegate.Serve(storeDir, func(conn net.Conn, quit <-chan struct{}) {
		var r request
		ctx, cancel, err := delegate.Receive(context.Background(), conn, &r)
		if err != nil || r.Op != "watch" {
			return
		}
		defer cancel()
		watch.Serve(ctx, quit, src, conn, r.Since)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
}

func TestWatchCLIExitOnFirstAndTimeout(t *testing.T) {
	oldSig := signalContext
	signalContext = func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 20*time.Second)
	}
	t.Cleanup(func() { signalContext = oldSig })

	t.Run("exit-on-first returns on first incoming text", func(t *testing.T) {
		e := newEnv(t)
		src := &stubWatchSource{ch: make(chan watch.Message, 8)}
		src.ch <- watch.Message{ID: "1-1", Thread: "3", At: 1000, From: "You", FromMe: true, Kind: "text", Text: "hello"}
		src.ch <- watch.Message{ID: "2-2", Thread: "3", At: 1100, From: "Sam", Kind: "system", Text: "notice"}
		src.ch <- watch.Message{ID: "3-2", Thread: "3", At: 1200, From: "Sam", Kind: "text", Text: "got it"}
		src.ch <- watch.Message{ID: "4-2", Thread: "3", At: 1300, From: "Sam", Kind: "text", Text: "later"}
		startStubWatchSync(t, filepath.Join(e.base, "store"), src)

		got := e.ok("watch", "--exit-on-first", "--timeout", "5s")
		lines := strings.Split(strings.TrimSpace(got), "\n")
		if len(lines) != 2 {
			t.Fatalf("printed %d lines: %q, want 2 ([system, reply])", len(lines), got)
		}
		var last watch.Line
		if err := json.Unmarshal([]byte(lines[1]), &last); err != nil || last.ID != "3-2" || last.Source != "google-messages" {
			t.Fatalf("last line = %q (%v), want sms id 3-2", lines[1], err)
		}
	})

	t.Run("timeout exits cleanly with no output", func(t *testing.T) {
		e := newEnv(t)
		src := &stubWatchSource{ch: make(chan watch.Message)}
		startStubWatchSync(t, filepath.Join(e.base, "store"), src)

		got := e.ok("watch", "--exit-on-first", "--timeout", "60ms")
		if strings.TrimSpace(got) != "" {
			t.Fatalf("unexpected output on quiet timeout: %q", got)
		}
	})

	t.Run("negative timeout is a usage error", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.run("watch", "--timeout", "-2s")
		if err == nil || out.Describe(err).Code != "usage" {
			t.Fatalf("got %v, want usage error", err)
		}
	})
}
