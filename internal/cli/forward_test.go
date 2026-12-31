package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
)

// answering is a sync that answers every request with what answer gives
// for its op.
func answering(t *testing.T, answer func(op string) Response) string {
	t.Helper()
	dir := t.TempDir()
	stop, err := delegate.Serve(dir, func(conn net.Conn, _ <-chan struct{}) {
		var r struct{ Op string }
		if json.NewDecoder(conn).Decode(&r) == nil {
			_ = json.NewEncoder(conn).Encode(answer(r.Op))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return dir
}

// A command that fails in the running sync fails as it would have by
// itself: the same code, hint and exit status, and the same word for a
// draft.
func TestAFailureInTheSyncKeepsItsKind(t *testing.T) {
	dir := answering(t, func(op string) Response {
		switch op {
		case "read":
			return Respond(nil, out.NotFound(errors.New(`no saved chat "Nobody"`)))
		case "send":
			return Respond(nil, draft.Sent(out.NotLinked(errors.New("logged out"), "link it again")))
		case "plain":
			return Respond(nil, errors.New("network is unreachable"))
		}
		return Respond(map[string]any{"ok": true}, nil)
	})
	ask := func(op string) (any, error) {
		return Forward(context.Background(), dir, "wacli", op, map[string]string{"op": op})
	}
	_, err := ask("read")
	if e := out.Describe(err); e.Code != "not_found" || e.Kind != "not_found" || out.ExitCode(err) != out.ExitNotFound || err.Error() != `no saved chat "Nobody"` {
		t.Errorf("a chat that isn't there: %+v", e)
	}
	_, err = ask("send")
	if e := out.Describe(err); e.Code != "not_linked" || e.Hint != "link it again" || out.ExitCode(err) != out.ExitNotLinked || !draft.WasSent(err) {
		t.Errorf("an account that is not linked, after the message went: %+v, sent %v", e, draft.WasSent(err))
	}
	_, err = ask("plain")
	if e := out.Describe(err); e.Code != "error" || out.ExitCode(err) != out.ExitError || err.Error() != "network is unreachable" {
		t.Errorf("any other failure: %+v", e)
	}
	if res, err := ask("archive"); err != nil || res.(map[string]any)["ok"] != true {
		t.Errorf("a result: %v, %v", res, err)
	}
}

// A sync from before a request existed is named as that, by the command
// that made the request.
func TestAnOlderSyncIsNamed(t *testing.T) {
	dir := answering(t, func(op string) Response { return Response{Error: `unknown op "` + op + `"`} })
	for op, command := range map[string]string{"read": "mark-read", "block": "screener block", "undraft": "draft", "archive": "archive"} {
		_, err := Forward(context.Background(), dir, "tgcli", op, map[string]string{"op": op})
		if err == nil || !strings.Contains(err.Error(), "older tgcli without "+command+";") || !strings.Contains(err.Error(), "systemctl --user restart tgcli-sync") {
			t.Errorf("%s: %v", op, err)
		}
	}
	// With no sync taking requests, that is what is said.
	if _, err := Forward(context.Background(), t.TempDir(), "sigcli", "send", nil); err == nil || !strings.Contains(err.Error(), "only `sigcli sync --follow` does") {
		t.Errorf("nothing listening: %v", err)
	}
}

func TestForwardStopsOnCancel(t *testing.T) {
	dir := t.TempDir()
	accepted := make(chan struct{})
	release := make(chan struct{})
	stop, err := delegate.Serve(dir, func(conn net.Conn, quit <-chan struct{}) {
		close(accepted)
		select {
		case <-release:
		case <-quit:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		close(release)
		stop()
	}()
	// Cancelled before it connects: that is said, not that the sync turned the request away.
	gone, never := context.WithCancel(context.Background())
	never()
	if _, err := Forward(gone, dir, "wacli", "backfill", map[string]string{"op": "backfill"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Forward cancelled first = %v, want context.Canceled", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-accepted
		cancel()
	}()
	start := time.Now()
	if _, err := Forward(ctx, dir, "wacli", "backfill", map[string]string{"op": "backfill"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Forward = %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("forward returned after %v", d)
	}
}

func TestTryReadHandlesSuccessEmptyFallbackAndErrors(t *testing.T) {
	dir := answering(t, func(op string) Response {
		switch op {
		case "chats":
			return Respond([]string{"chat-1"}, nil)
		case "empty":
			return Respond([]string{}, nil)
		case "mismatch":
			return Respond(nil, ErrDirMismatch)
		case "old":
			return Response{Error: `unknown op "old"`}
		case "missing":
			return Respond(nil, out.NotFound(errors.New("no saved chat")))
		}
		return Respond(nil, nil)
	})
	ctx := context.Background()

	var rows []string
	handled, err := TryRead(ctx, dir, map[string]string{"op": "chats"}, &rows)
	if !handled || err != nil || len(rows) != 1 || rows[0] != "chat-1" {
		t.Fatalf("chats: handled=%v err=%v rows=%v", handled, err, rows)
	}

	// Empty slice result must still be treated as handled (not omitted by json omitempty).
	rows = nil
	handled, err = TryRead(ctx, dir, map[string]string{"op": "empty"}, &rows)
	if !handled || err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty: handled=%v err=%v rows=%#v", handled, err, rows)
	}

	// Only another folder and no sync leave it to the disk.
	handled, err = TryRead(ctx, dir, map[string]string{"op": "mismatch"}, &rows)
	if handled || err != nil {
		t.Fatalf("mismatch: handled=%v err=%v, want fallback", handled, err)
	}
	var number int
	for op, dst := range map[string]any{"old": &rows, "chats": &number} { // an older sync; an answer that can't be read
		handled, err = TryRead(ctx, dir, map[string]string{"op": op}, dst)
		if !handled || err == nil || !strings.Contains(err.Error(), "restart") {
			t.Fatalf("%s: handled=%v err=%v, want an error", op, handled, err)
		}
	}
	handled, err = TryRead(ctx, t.TempDir(), map[string]string{"op": "chats"}, &rows)
	if handled || err != nil {
		t.Fatalf("no socket: handled=%v err=%v, want fallback", handled, err)
	}
	// The socket of a sync that was killed; macOS takes no path as long as t.TempDir's.
	crashed, err := os.MkdirTemp("", "cli-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(crashed) })
	l, err := net.Listen("unix", filepath.Join(crashed, ".send.sock"))
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	if handled, err = TryRead(ctx, crashed, map[string]string{"op": "chats"}, &rows); handled || err != nil {
		t.Fatalf("socket nobody listens on: handled=%v err=%v, want fallback", handled, err)
	}

	// Real structured error propagates with handled=true.
	handled, err = TryRead(ctx, dir, map[string]string{"op": "missing"}, &rows)
	if !handled || err == nil || out.ExitCode(err) != out.ExitNotFound {
		t.Fatalf("missing: handled=%v err=%v", handled, err)
	}
}
