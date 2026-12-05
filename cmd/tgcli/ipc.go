package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/watch"
)

// request is a unit of work a command can run itself or hand to a running
// `tgcli sync --follow`, which owns the Telegram connections.
type request struct {
	Op      string `json:"op"`                // send | draft | undraft | backfill | read | block | archive | watch
	Account string `json:"account,omitempty"` // --account: a number or account folder; "" with one account (all, for watch)

	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Caption string `json:"caption,omitempty"`
	Undraft bool   `json:"undraft,omitempty"` // send: what is sent is the chat's draft on Telegram, which goes with it
	Name    string `json:"name,omitempty"`    // draft: the chat's name

	Chat     string `json:"chat,omitempty"`
	Undo     bool   `json:"undo,omitempty"` // archive: take the chat out of the archive
	All      bool   `json:"all,omitempty"`
	Requests int    `json:"requests,omitempty"`

	Since int64 `json:"since,omitempty"` // watch: unix ms to catch up from
}

type response struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
	// Draft is what a send's failure means for the draft that was sent
	// (draft.Mark): "sent" or "gone", where it must not be put back.
	Draft string `json:"draft,omitempty"`
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "send", "draft", "undraft", "backfill", "read", "block", "archive":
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
	case "draft", "undraft":
		return doDraft(ctx, a, r)
	case "read":
		return doMarkRead(ctx, a, r)
	case "block":
		return doBlock(ctx, a, r)
	case "archive":
		return doArchive(ctx, a, r)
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
		return forward(ctx, f, r)
	}
	if err != nil {
		return nil, err
	}
	defer s.close()
	a := s.accounts[0]
	if !a.tg.IsAuthed() {
		return nil, fmt.Errorf("%s: %w", a.Label(), errUnlinked)
	}
	if r.Op == "read" || r.Op == "block" || r.Op == "archive" || r.Op == "draft" || r.Op == "undraft" {
		// A chat that isn't saved is told without connecting to Telegram.
		if _, err := resolveChat(a.store, r.Chat); err != nil {
			return nil, err
		}
	}
	// Connected for this one request, without following updates: what
	// arrives meanwhile is left for the sync, which then sees all of it.
	var res any
	err = a.tg.Run(ctx, nil, func(ctx context.Context) error {
		fetching, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.arc.Fetch(fetching) }()
		defer func() { stop(); <-done }()
		var err error
		res, err = r.run(ctx, s)
		return err
	})
	return res, err
}

func forward(ctx context.Context, f *rootFlags, r request) (any, error) {
	conn, err := delegate.Dial(ctx, f.storeDir)
	if err != nil {
		return nil, fmt.Errorf("another tgcli is running and is not accepting requests (only `tgcli sync --follow` does): %v", err)
	}
	defer conn.Close()
	// Ctrl+C closes the connection, which tells the sync to stop the work.
	var resp response
	if err := delegate.Call(ctx, conn, r, &resp); err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, draft.Marked(resp.Draft, olderSync(r.Op, errors.New(resp.Error)))
	}
	return resp.Result, nil
}

// olderSync is the answer of a running sync, put in words where it only
// says that it is a tgcli from before the request existed: the package was
// updated and the service not restarted.
func olderSync(op string, err error) error {
	if !strings.HasPrefix(err.Error(), "unknown op") {
		return err
	}
	what := map[string]string{"read": "mark-read", "block": "screener block", "archive": "archive", "draft": "draft", "undraft": "draft"}[op]
	if what == "" {
		what = op
	}
	return fmt.Errorf("the running sync is an older tgcli without %s; update the tgcli it runs, then systemctl --user restart tgcli-sync", what)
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
	res, err := r.run(ctx, s)
	resp := response{Result: res}
	if err != nil {
		resp.Error, resp.Draft = redact(err.Error()), draft.Mark(err)
	}
	_ = json.NewEncoder(conn).Encode(resp)
}
