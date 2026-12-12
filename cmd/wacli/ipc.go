package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// request is a unit of work any command can run itself or hand to a running
// `wacli sync --follow`, which owns the WhatsApp connection.
type request struct {
	Op      string `json:"op"`                // send | edit | react | backfill | refetch | import | read | block | archive | delete-chat | report-spam | watch
	Account string `json:"account,omitempty"` // --account: a number or account folder; "" with one account (all, for watch)

	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Caption string `json:"caption,omitempty"`

	Chat     string        `json:"chat,omitempty"`
	ID       string        `json:"id,omitempty"`    // edit, react: the message's id
	Emoji    string        `json:"emoji,omitempty"` // react: the emoji; "" takes yours away
	Undo     bool          `json:"undo,omitempty"`  // archive: take the chat out of the archive
	All      bool          `json:"all,omitempty"`
	Again    bool          `json:"again,omitempty"`
	Count    int           `json:"count,omitempty"`
	Requests int           `json:"requests,omitempty"`
	Wait     time.Duration `json:"wait,omitempty"`

	Since int64 `json:"since,omitempty"` // watch: unix ms to catch up from
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "send", "edit", "react", "backfill", "refetch", "import", "read", "block", "archive", "delete-chat", "report-spam":
	default:
		return nil, fmt.Errorf("unknown op %q", r.Op)
	}
	a, err := s.account(r.Account)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "send":
		return doSend(ctx, a, r)
	case "edit":
		return doEdit(ctx, a, r)
	case "react":
		return doReact(ctx, a, r)
	case "backfill":
		return doBackfill(ctx, a, r)
	case "refetch":
		return doRefetch(ctx, a, r)
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	case "archive":
		return doArchive(ctx, a, r)
	case "delete-chat", "report-spam":
		return doDeleteChat(ctx, a, r)
	}
	return doImport(ctx, a.ar, r, a.lidOf(ctx))
}

// execute runs r in this process under the store lock, or in the running
// sync if it holds the store, so the two never write at once. Import needs
// the archive but not WhatsApp.
func execute(f *rootFlags, r request) (any, error) {
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(r.Account))
	if errors.Is(err, errBusy) {
		return cli.Forward(ctx, f.storeDir, "wacli", r.Op, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	if r.Op != "import" {
		a := s.accounts[0]
		if !a.wa.IsAuthed() {
			return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
		}
		if err := a.checkChat(ctx, r); err != nil {
			return nil, err // told without connecting to WhatsApp
		}
		if err := a.start(ctx, wa.ConnectOptions{}); err != nil {
			return nil, err
		}
	}
	return r.run(ctx, s)
}

// checkChat refuses a request for a chat that isn't saved, or that may not
// be deleted, before anything connects: what each op asks again once
// connected.
func (a *account) checkChat(ctx context.Context, r request) error {
	switch r.Op {
	case "read", "block", "archive":
		_, err := savedJID(ctx, a, r.Chat)
		return err
	case "delete-chat", "report-spam":
		_, err := deletable(ctx, a, r.Chat)
		return err
	case "edit":
		_, _, err := editTarget(ctx, a, r, time.Now())
		return err
	case "react":
		_, _, err := reactTarget(ctx, a, r)
		return err
	}
	return nil
}

// serveIPC takes requests on the store's socket. The stop it returns lets
// requests in flight finish (they end with ctx) before the session shuts
// down, so an import isn't cut off halfway.
func serveIPC(ctx context.Context, f *rootFlags, s *session) (func(), error) {
	stop, err := delegate.Serve(f.storeDir, func(conn net.Conn, quit <-chan struct{}) {
		handleConn(ctx, s, conn, quit)
	})
	if err != nil {
		return nil, fmt.Errorf("listen for send requests: %w", err)
	}
	return stop, nil
}

func handleConn(ctx context.Context, s *session, conn net.Conn, quit <-chan struct{}) {
	var r request
	// If the client goes away (Ctrl+C), stop the work it asked for.
	ctx, cancel, err := delegate.Receive(ctx, conn, &r)
	if err != nil {
		return
	}
	defer cancel()
	if r.Op == "watch" {
		src, err := s.watchSource(r.Account)
		if err != nil {
			_ = json.NewEncoder(conn).Encode(watchpkg.Frame{Error: err.Error()})
			return
		}
		watchpkg.Serve(ctx, quit, src, conn, r.Since)
		return
	}
	_ = json.NewEncoder(conn).Encode(cli.Respond(r.run(ctx, s)))
}
