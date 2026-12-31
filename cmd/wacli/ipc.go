package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/ferdousbhai/messages-for-omarchy/internal/accounts"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archive"
	"github.com/ferdousbhai/messages-for-omarchy/internal/archiver"
	"github.com/ferdousbhai/messages-for-omarchy/internal/chatfile"
	"github.com/ferdousbhai/messages-for-omarchy/internal/cli"
	"github.com/ferdousbhai/messages-for-omarchy/internal/delegate"
	"github.com/ferdousbhai/messages-for-omarchy/internal/draft"
	"github.com/ferdousbhai/messages-for-omarchy/internal/out"
	"github.com/ferdousbhai/messages-for-omarchy/internal/wa"
	watchpkg "github.com/ferdousbhai/messages-for-omarchy/internal/watch"

	"go.mau.fi/whatsmeow/types"
)

// request is a unit of work any command can run itself or hand to a running
// `wacli sync --follow`, which owns the WhatsApp connection.
type request struct {
	Op      string `json:"op"`                // send | edit | react | backfill | refetch | import | read | block | archive | delete-chat | report-spam | watch | chats | messages | drafts
	Account string `json:"account,omitempty"` // --account: a number or account folder; "" with one account (all, for watch/chats/messages/drafts)
	Dir     string `json:"dir,omitempty"`     // chats, messages, drafts: archive folder the caller expects

	To      string `json:"to,omitempty"`
	Text    string `json:"text,omitempty"`
	File    string `json:"file,omitempty"`
	Caption string `json:"caption,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"` // send: message id to quote/reply to

	Chat     string        `json:"chat,omitempty"`
	ID       string        `json:"id,omitempty"`    // edit, react: the message's id
	Emoji    string        `json:"emoji,omitempty"` // react: the emoji; "" takes yours away
	Undo     bool          `json:"undo,omitempty"`  // archive: take the chat out of the archive
	All      bool          `json:"all,omitempty"`
	Again    bool          `json:"again,omitempty"`
	Count    int           `json:"count,omitempty"`
	Requests int           `json:"requests,omitempty"`
	Wait     time.Duration `json:"wait,omitempty"`

	Query  string `json:"query,omitempty"`  // chats: filter by name, folder or JID
	Before int64  `json:"before,omitempty"` // messages: only messages sent at or before this time (unix ms)
	Limit  int    `json:"limit,omitempty"`  // messages: how many messages at most (0: all)
	Since  int64  `json:"since,omitempty"`  // watch: unix ms to catch up from
}

func (r request) run(ctx context.Context, s *session) (any, error) {
	switch r.Op {
	case "chats", "messages", "drafts":
		if r.Dir != "" && s.f != nil && filepath.Clean(r.Dir) != filepath.Clean(s.f.archiveDir) {
			return nil, cli.ErrDirMismatch
		}
		switch r.Op {
		case "chats":
			return doChats(ctx, s, r)
		case "messages":
			return doMessages(s, r)
		case "drafts":
			return doDrafts(s, r)
		}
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

// selectAccounts returns the open accounts sel names (all for ""), matching
// savedAccounts for read-only IPC operations.
func (s *session) selectAccounts(sel string) ([]*account, error) {
	list, err := s.reg.Filter(sel)
	if errors.Is(err, accounts.ErrNone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	byJID := make(map[string]*account, len(s.accounts))
	for _, a := range s.accounts {
		byJID[a.JID] = a
	}
	accts := make([]*account, 0, len(list))
	for _, a := range list {
		if acct, ok := byJID[a.JID]; ok {
			accts = append(accts, acct)
		}
	}
	return accts, nil
}

func doChats(ctx context.Context, s *session, r request) ([]chatRow, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	rows := []chatRow{}
	for _, a := range accts {
		var unread, quiet, archived map[string]bool
		if a.arc != nil {
			unread, quiet, archived, err = a.arc.ReadState(ctx)
		} else {
			unread, quiet, archived, err = archiver.SavedReadState(a.ar.Root())
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Label(), err)
		}
		rows = appendChatRows(rows, a.Folder, a.ar, unread, quiet, archived, r.Query)
	}
	return rows, nil
}

func doMessages(s *session, r request) ([]watchpkg.Line, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	type hit struct {
		ar  *archive.Archive
		jid types.JID
	}
	var found []hit
	var names []string
	var ambiguous, firstErr error
	for _, a := range accts {
		jid, err := resolveChat(a.ar, r.Chat, nil)
		switch {
		case errors.Is(err, errAmbiguousChat):
			ambiguous = errors.Join(ambiguous, fmt.Errorf("%s: %w", a.Folder, err))
			names = append(names, a.Folder)
			continue
		case err != nil:
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if _, ok := a.ar.Info(jid.String()); ok {
			found = append(found, hit{a.ar, jid})
			names = append(names, a.Folder)
		}
	}
	switch {
	case len(names) > 1:
		return nil, out.WithHint(
			out.Ambiguous(fmt.Errorf("%q is a chat in several accounts (%s): pass --account", r.Chat, strings.Join(names, ", "))),
			"pass --account <account> (Try: wacli chats --json)",
		)
	case ambiguous != nil:
		return nil, ambiguous
	case len(found) == 1:
	case firstErr != nil:
		return nil, firstErr
	default:
		return nil, out.WithHint(out.NotFound(fmt.Errorf("no saved chat is %q (see `wacli chats`)", r.Chat)), "Try: wacli chats")
	}
	msgs, err := chatfile.PageFast(found[0].ar, found[0].jid.String(), r.Before, r.Limit)
	if err != nil {
		return nil, err
	}
	lines := make([]watchpkg.Line, len(msgs))
	for i, m := range msgs {
		lines[i] = watchpkg.Line{Source: "whatsapp", Message: m}
	}
	return lines, nil
}

func doDrafts(s *session, r request) ([]draft.Row, error) {
	accts, err := s.selectAccounts(r.Account)
	if err != nil {
		return nil, err
	}
	list := make([]draft.Account, 0, len(accts))
	for _, a := range accts {
		list = append(list, draft.Account{Name: a.Folder, Store: archiver.OpenDrafts(a.ar.Root())})
	}
	return draft.ListRows(list)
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
	case "send":
		if strings.TrimSpace(r.ReplyTo) != "" {
			to, err := resolveChat(a.ar, r.To, nil)
			if err != nil {
				return err
			}
			_, err = quoteFor(a.ar, to, r.ReplyTo, a.wa.LinkedJID(), a.wa.LinkedLID())
			return err
		}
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
