package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// request is a unit of work a command can run itself or hand to a running
// `tgcli sync --follow`, which owns the Telegram connections.
type request struct {
	Op      string `json:"op"`                // send | edit | react | draft | undraft | backfill | read | block | archive | delete-chat | report-spam | watch
	Account string `json:"account,omitempty"` // --account: a number or account folder; "" with one account (all, for watch)

	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Caption string `json:"caption,omitempty"`
	Undraft bool   `json:"undraft,omitempty"` // send: what is sent is the chat's draft on Telegram, which goes with it
	Name    string `json:"name,omitempty"`    // draft: the chat's name
	Rev     string `json:"rev,omitempty"`     // draft: change only this revision of the chat's draft (draft.Draft.Rev)

	Chat     string `json:"chat,omitempty"`
	ID       string `json:"id,omitempty"`    // edit, react: the message's id
	Emoji    string `json:"emoji,omitempty"` // react: the emoji; "" takes yours away
	Undo     bool   `json:"undo,omitempty"`  // archive: take the chat out of the archive
	All      bool   `json:"all,omitempty"`
	Requests int    `json:"requests,omitempty"`

	Since int64 `json:"since,omitempty"` // watch: unix ms to catch up from
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "send", "edit", "react", "draft", "undraft", "backfill", "read", "block", "archive", "delete-chat", "report-spam":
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
	case "draft", "undraft":
		return doDraft(ctx, a, r)
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	case "archive":
		return doArchive(ctx, a, r)
	case "delete-chat", "report-spam":
		return doDeleteChat(ctx, a, r)
	}
	return doBackfill(ctx, a, r)
}

// execute runs r in this process under the store lock, or in the running
// sync if it holds the store, so the two never write at once.
func execute(f *rootFlags, r request) (any, error) {
	ctx, cancel := signalContext()
	defer cancel()
	s, err := openSession(f, one(r.Account), nil)
	if errors.Is(err, errBusy) {
		return cli.Forward(ctx, f.storeDir, "tgcli", r.Op, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if !a.tg.IsAuthed() {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	switch r.Op {
	case "read", "block", "archive", "draft", "undraft":
		// A chat that isn't saved is told without connecting to Telegram.
		if _, err := resolveChat(a.store, r.Chat); err != nil {
			return nil, err
		}
	case "delete-chat", "report-spam":
		// And one that can't be deleted.
		if _, err := deletable(a.store, r.Chat); err != nil {
			return nil, err
		}
	case "edit":
		if _, _, _, _, err := editTarget(a, r, editNow()); err != nil {
			return nil, err
		}
	case "react":
		if _, _, _, err := reactTarget(a, r); err != nil {
			return nil, err
		}
	}
	// Connected for this one request, without following updates: what
	// arrives meanwhile is left for the sync, which then sees all of it.
	var res any
	err = a.tg.Run(ctx, nil, func(ctx context.Context) error {
		if r.Op == "backfill" || (r.Op == "send" && r.File != "") {
			fetching, stop := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); a.arc.Fetch(fetching) }()
			defer func() { stop(); <-done }()
		}
		var err error
		res, err = r.run(ctx, s)
		return err
	})
	return res, err
}

// serveIPC takes requests on the store's socket. The stop it returns lets
// requests in flight finish (they end with ctx) before the session shuts
// down.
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
			_ = json.NewEncoder(conn).Encode(watch.Frame{Error: redact(err.Error())})
			return
		}
		watch.Serve(ctx, quit, src, conn, r.Since)
		return
	}
	resp := cli.Respond(r.run(ctx, s))
	resp.Error = redact(resp.Error)
	_ = json.NewEncoder(conn).Encode(resp)
}
